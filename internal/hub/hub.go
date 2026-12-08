// Package hub is the AEL v3 server: it keeps the process side of projects
// (tasks, decisions, verification, reports), mirrors the knowledge files
// projects push, holds proposed knowledge changes until a person approves
// them, and serves the API used by the CLI and the dashboard.
//
// It is deliberately not a collaboration platform: people log in, agents use
// project tokens, and every logged-in person can see every project.
package hub

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"ael/internal/task"

	_ "modernc.org/sqlite"
)

// Hub is an open server data directory.
type Hub struct {
	dir   string
	db    *sql.DB
	mu    sync.Mutex
	Tasks *task.Store
	Now   func() time.Time
	// Version is the running server's version; RecommendedClient is the
	// client version people and agents should run (empty: same as Version).
	Version           string
	RecommendedClient string
	// VerifyBacklog caps tasks waiting for agent verification before
	// developers stop starting new work (0: task.DefaultVerifyBacklog).
	VerifyBacklog int
}

const schema = `
CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE, salt BLOB NOT NULL, hash BLOB NOT NULL, rounds INTEGER NOT NULL, created TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(secret_hash BLOB PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id), csrf TEXT NOT NULL, expires TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY, name TEXT NOT NULL, created TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS tokens(id INTEGER PRIMARY KEY, secret_hash BLOB NOT NULL UNIQUE, project TEXT NOT NULL REFERENCES projects(id), kind TEXT NOT NULL, label TEXT NOT NULL, created_by TEXT NOT NULL, created TEXT NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS blobs(hash TEXT PRIMARY KEY, body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS snapshots(seq INTEGER PRIMARY KEY AUTOINCREMENT, project TEXT NOT NULL, commit_id TEXT NOT NULL, pushed_by TEXT NOT NULL, at TEXT NOT NULL, files TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS snapshots_project ON snapshots(project, seq);
CREATE TABLE IF NOT EXISTS proposals(project TEXT NOT NULL, id TEXT NOT NULL, status TEXT NOT NULL, decision TEXT NOT NULL DEFAULT '', created TEXT NOT NULL, body TEXT NOT NULL, PRIMARY KEY(project, id));
CREATE INDEX IF NOT EXISTS proposals_status ON proposals(project, status);
CREATE TABLE IF NOT EXISTS reports(project TEXT NOT NULL, id TEXT NOT NULL, created TEXT NOT NULL, body TEXT NOT NULL, PRIMARY KEY(project, id));
CREATE TABLE IF NOT EXISTS counters(project TEXT NOT NULL, name TEXT NOT NULL, n INTEGER NOT NULL, PRIMARY KEY(project, name));
`

// Open opens or creates a data directory. It holds two SQLite files:
// hub.db for accounts, knowledge and reports, tasks.db for the task kernel.
func Open(dir string) (*Hub, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("data directory must be an absolute path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(dir); err != nil {
		return nil, err
	} else if info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("data directory %s must not be writable by group or others", dir)
	}
	db, err := openDB(filepath.Join(dir, "hub.db"))
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	tasks, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		db.Close()
		return nil, err
	}
	h := &Hub{dir: dir, db: db, Tasks: tasks, Now: func() time.Time { return time.Now().UTC() }}
	tasks.Now = func() time.Time { return h.Now() }
	return h, nil
}

func openDB(path string) (*sql.DB, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Close releases both databases.
func (h *Hub) Close() error {
	return errors.Join(h.Tasks.Close(), h.db.Close())
}

// Backup writes consistent copies of both databases into an empty or new
// directory. It is safe while the server runs.
func (h *Hub) Backup(out string) error {
	if err := os.MkdirAll(out, 0o700); err != nil {
		return err
	}
	if entries, err := os.ReadDir(out); err != nil {
		return err
	} else if len(entries) > 0 {
		return fmt.Errorf("backup directory %s is not empty", out)
	}
	if _, err := h.db.Exec("VACUUM INTO ?", filepath.Join(out, "hub.db")); err != nil {
		return err
	}
	return h.Tasks.BackupTo(filepath.Join(out, "tasks.db"))
}

func (h *Hub) write(fn func(tx *sql.Tx) error) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

const stamp = "2006-01-02T15:04:05.000000000Z"

func (h *Hub) stamp() string { return h.Now().UTC().Format(stamp) }

func parseStamp(s string) time.Time {
	t, _ := time.Parse(stamp, s)
	return t
}

func nextID(tx *sql.Tx, project, name, prefix string) (string, error) {
	var n int
	err := tx.QueryRow(`INSERT INTO counters(project,name,n) VALUES(?,?,1)
ON CONFLICT(project,name) DO UPDATE SET n=n+1 RETURNING n`, project, name).Scan(&n)
	return fmt.Sprintf("%s-%d", prefix, n), err
}

// Error is an API error with a stable code and an HTTP status.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func fail(status int, code, format string, args ...any) error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

var projectID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Project is a registered project.
type Project struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// CreateProject registers a project with a short id used in URLs.
func (h *Hub) CreateProject(id, name string) (*Project, error) {
	id = strings.TrimSpace(id)
	if !projectID.MatchString(id) {
		return nil, fail(400, "INVALID", "project id must be lowercase letters, digits and dashes")
	}
	if strings.TrimSpace(name) == "" {
		name = id
	}
	p := &Project{ID: id, Name: strings.TrimSpace(name), Created: h.Now()}
	err := h.write(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO projects(id,name,created) VALUES(?,?,?)", p.ID, p.Name, p.Created.Format(stamp))
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return fail(409, "EXISTS", "project %s already exists", id)
		}
		return err
	})
	return p, err
}

// Projects lists all projects.
func (h *Hub) Projects() ([]Project, error) {
	rows, err := h.db.Query("SELECT id, name, created FROM projects ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		var p Project
		var created string
		if err := rows.Scan(&p.ID, &p.Name, &created); err != nil {
			return nil, err
		}
		p.Created = parseStamp(created)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (h *Hub) project(id string) (*Project, error) {
	var p Project
	var created string
	err := h.db.QueryRow("SELECT id, name, created FROM projects WHERE id=?", id).Scan(&p.ID, &p.Name, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(404, "NOT_FOUND", "project %s", id)
	}
	p.Created = parseStamp(created)
	return &p, err
}

// Board returns the task board of a project, wired to its synced direction.
func (h *Hub) Board(project string) *task.Board {
	b := h.Tasks.Project(project)
	b.Direction = func(ids []string) string { return h.checkDirection(project, ids) }
	b.VerifyBacklog = h.VerifyBacklog
	return b
}
