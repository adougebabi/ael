package task

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store keeps tasks, decisions and events for any number of projects in one
// SQLite file. Writes are serialized; the server is the only writer.
type Store struct {
	db  *sql.DB
	mu  sync.Mutex
	Now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS tasks(project TEXT NOT NULL, id TEXT NOT NULL, status TEXT NOT NULL, priority INTEGER NOT NULL, created TEXT NOT NULL, updated TEXT NOT NULL, body TEXT NOT NULL, PRIMARY KEY(project, id));
CREATE INDEX IF NOT EXISTS tasks_status ON tasks(project, status);
CREATE TABLE IF NOT EXISTS decisions(project TEXT NOT NULL, id TEXT NOT NULL, task TEXT NOT NULL, status TEXT NOT NULL, asked TEXT NOT NULL, body TEXT NOT NULL, PRIMARY KEY(project, id));
CREATE INDEX IF NOT EXISTS decisions_status ON decisions(project, status);
CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY AUTOINCREMENT, project TEXT NOT NULL, task TEXT NOT NULL, at TEXT NOT NULL, body TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS events_task ON events(project, task, seq);
CREATE TABLE IF NOT EXISTS counters(project TEXT NOT NULL, name TEXT NOT NULL, n INTEGER NOT NULL, PRIMARY KEY(project, name));
`

// Open opens or creates the store at path.
func Open(path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, Now: func() time.Time { return time.Now().UTC() }}, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Project returns the board of one project.
func (s *Store) Project(id string) *Board { return &Board{store: s, project: id} }

func (s *Store) write(fn func(tx *sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// stamp is fixed-width so stored times sort correctly as text.
const stamp = "2006-01-02T15:04:05.000000000Z"

type queryer interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

func getTask(q queryer, project, id string) (*Task, error) {
	var body string
	err := q.QueryRow("SELECT body FROM tasks WHERE project=? AND id=?", project, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(ErrNotFound, "task %s", id)
	}
	if err != nil {
		return nil, err
	}
	var t Task
	return &t, json.Unmarshal([]byte(body), &t)
}

func putTask(tx *sql.Tx, project string, t *Task) error {
	stored := *t
	stored.Children = nil // derived when read
	body, err := json.Marshal(&stored)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO tasks(project,id,status,priority,created,updated,body) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(project,id) DO UPDATE SET status=excluded.status, priority=excluded.priority, updated=excluded.updated, body=excluded.body`,
		project, t.ID, string(t.Status), t.Priority, t.CreatedAt.UTC().Format(stamp), t.UpdatedAt.UTC().Format(stamp), string(body))
	return err
}

func getDecision(q queryer, project, id string) (*Decision, error) {
	var body string
	err := q.QueryRow("SELECT body FROM decisions WHERE project=? AND id=?", project, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(ErrNotFound, "decision %s", id)
	}
	if err != nil {
		return nil, err
	}
	var d Decision
	return &d, json.Unmarshal([]byte(body), &d)
}

func putDecision(tx *sql.Tx, project string, d *Decision) error {
	body, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO decisions(project,id,task,status,asked,body) VALUES(?,?,?,?,?,?)
ON CONFLICT(project,id) DO UPDATE SET status=excluded.status, body=excluded.body`,
		project, d.ID, d.Task, d.Status, d.AskedAt.UTC().Format(stamp), string(body))
	return err
}

func addEvent(tx *sql.Tx, project string, e Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO events(project,task,at,body) VALUES(?,?,?,?)", project, e.Task, e.At.UTC().Format(stamp), string(body))
	return err
}

func nextID(tx *sql.Tx, project, name, prefix string) (string, error) {
	var n int
	err := tx.QueryRow(`INSERT INTO counters(project,name,n) VALUES(?,?,1)
ON CONFLICT(project,name) DO UPDATE SET n=n+1 RETURNING n`, project, name).Scan(&n)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%d", prefix, n), nil
}

func scanTasks(rows *sql.Rows) ([]Task, error) {
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var t Task
		if err := json.Unmarshal([]byte(body), &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// BackupTo writes a consistent copy of the store to a new file.
func (s *Store) BackupTo(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("VACUUM INTO ?", path)
	return err
}
