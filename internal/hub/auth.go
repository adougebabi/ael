package hub

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"

	"ael/internal/task"
)

const sessionTTL = 7 * 24 * time.Hour

// passwordRounds is the PBKDF2 cost for new passwords; tests lower it.
var passwordRounds = 600_000

// Token kinds. An agent token acts as an agent in one project; a human
// token lets a person use the CLI for the actions only people may take.
const (
	TokenAgent = "agent"
	TokenHuman = "human"
)

var username = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

func randomSecret(prefix string) string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(raw[:])
}

func secretHash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// AddUser creates a person who can log in. It is an operator action run on
// the server host, not exposed over HTTP.
func (h *Hub) AddUser(name, password string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if !username.MatchString(name) {
		return fail(400, "INVALID", "username must be lowercase letters, digits, dot, dash or underscore")
	}
	if len(password) < 12 || len(password) > 1024 {
		return fail(400, "INVALID", "password must be 12 to 1024 characters")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := pbkdf2.Key(sha256.New, password, salt, passwordRounds, 32)
	if err != nil {
		return err
	}
	return h.write(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO users(username,salt,hash,rounds,created) VALUES(?,?,?,?,?)", name, salt, hash, passwordRounds, h.stamp())
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return fail(409, "EXISTS", "user %s already exists", name)
		}
		return err
	})
}

// Session is a logged-in person.
type Session struct {
	Secret string `json:"-"`
	CSRF   string `json:"csrf"`
	User   string `json:"user"`
}

// Login checks a password and opens a session.
func (h *Hub) Login(name, password string) (*Session, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	var id, rounds int
	var salt, want []byte
	err := h.db.QueryRow("SELECT id, salt, hash, rounds FROM users WHERE username=?", name).Scan(&id, &salt, &want, &rounds)
	if errors.Is(err, sql.ErrNoRows) {
		// Spend the same time as a real check so usernames cannot be probed.
		pbkdf2.Key(sha256.New, password, make([]byte, 16), passwordRounds, 32)
		return nil, fail(401, "UNAUTHORIZED", "wrong username or password")
	}
	if err != nil {
		return nil, err
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return nil, fail(401, "UNAUTHORIZED", "wrong username or password")
	}
	s := &Session{Secret: randomSecret("ses_"), CSRF: randomSecret(""), User: name}
	err = h.write(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO sessions(secret_hash,user_id,csrf,expires) VALUES(?,?,?,?)", secretHash(s.Secret), id, s.CSRF, h.Now().Add(sessionTTL).Format(stamp))
		return err
	})
	return s, err
}

// Logout ends a session.
func (h *Hub) Logout(secret string) error {
	return h.write(func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM sessions WHERE secret_hash=?", secretHash(secret))
		return err
	})
}

// Principal is an authenticated caller.
type Principal struct {
	Actor task.Actor
	// Project limits a token to one project; empty for logged-in people.
	Project string
	// CSRF is set for cookie sessions; state-changing requests must echo it.
	CSRF string
}

func (h *Hub) session(secret string) (*Principal, error) {
	var name, csrf, expires string
	err := h.db.QueryRow("SELECT u.username, s.csrf, s.expires FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.secret_hash=?", secretHash(secret)).Scan(&name, &csrf, &expires)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !parseStamp(expires).After(h.Now())) {
		return nil, fail(401, "UNAUTHORIZED", "session expired; log in again")
	}
	if err != nil {
		return nil, err
	}
	return &Principal{Actor: task.Actor{Name: name, Kind: task.Human}, CSRF: csrf}, nil
}

func (h *Hub) token(secret string) (*Principal, error) {
	var project, kind, label string
	err := h.db.QueryRow("SELECT project, kind, label FROM tokens WHERE secret_hash=? AND revoked=0", secretHash(secret)).Scan(&project, &kind, &label)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(401, "UNAUTHORIZED", "unknown or revoked token")
	}
	if err != nil {
		return nil, err
	}
	k := task.Agent
	if kind == TokenHuman {
		k = task.Human
	}
	return &Principal{Actor: task.Actor{Name: label, Kind: k}, Project: project}, nil
}

// TokenInfo describes an issued token without its secret.
type TokenInfo struct {
	ID        int64     `json:"id"`
	Project   string    `json:"project"`
	Kind      string    `json:"kind"`
	Label     string    `json:"label"`
	CreatedBy string    `json:"created_by"`
	Created   time.Time `json:"created"`
	Revoked   bool      `json:"revoked"`
}

var tokenLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// IssueToken creates a project token. For agent tokens the label becomes the
// agent's name in task history; human tokens act as the person who made them.
func (h *Hub) IssueToken(project, kind, label string, by task.Actor) (string, *TokenInfo, error) {
	if by.Kind != task.Human {
		return "", nil, fail(403, "FORBIDDEN", "only a person can issue tokens")
	}
	if _, err := h.project(project); err != nil {
		return "", nil, err
	}
	switch kind {
	case TokenAgent:
		if !tokenLabel.MatchString(label) {
			return "", nil, fail(400, "INVALID", "agent label must be letters, digits, dot, dash or underscore")
		}
	case TokenHuman:
		label = by.Name
	default:
		return "", nil, fail(400, "INVALID", "kind must be agent or human")
	}
	secret := randomSecret("ael_")
	info := &TokenInfo{Project: project, Kind: kind, Label: label, CreatedBy: by.Name, Created: h.Now()}
	err := h.write(func(tx *sql.Tx) error {
		r, err := tx.Exec("INSERT INTO tokens(secret_hash,project,kind,label,created_by,created) VALUES(?,?,?,?,?,?)", secretHash(secret), project, kind, label, by.Name, info.Created.Format(stamp))
		if err == nil {
			info.ID, err = r.LastInsertId()
		}
		return err
	})
	return secret, info, err
}

// Tokens lists a project's tokens.
func (h *Hub) TokenList(project string) ([]TokenInfo, error) {
	rows, err := h.db.Query("SELECT id, project, kind, label, created_by, created, revoked FROM tokens WHERE project=? ORDER BY id", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenInfo{}
	for rows.Next() {
		var t TokenInfo
		var created string
		if err := rows.Scan(&t.ID, &t.Project, &t.Kind, &t.Label, &t.CreatedBy, &created, &t.Revoked); err != nil {
			return nil, err
		}
		t.Created = parseStamp(created)
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken disables a token.
func (h *Hub) RevokeToken(project string, id int64) error {
	return h.write(func(tx *sql.Tx) error {
		r, err := tx.Exec("UPDATE tokens SET revoked=1 WHERE project=? AND id=?", project, id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return fail(404, "NOT_FOUND", "token %d", id)
		}
		return nil
	})
}
