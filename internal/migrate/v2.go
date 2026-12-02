// Package migrate moves an AEL v2 project to v3. It only reads v2 file and
// API formats and does not depend on the v2 code, so it keeps working after
// that code is gone.
//
// Migration is two steps: Plan reads everything and writes nothing; a person
// reviews the plan; Apply carries out exactly that plan, identified by its
// digest.
package migrate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// V2Task is the part of a v2 task the migration needs, from either the local
// snapshot (.ael/records + .ael/work-items) or a v2 server export.
type V2Task struct {
	ID              string     `json:"id"`
	Title           string     `json:"title"`
	OriginalRequest string     `json:"original_request,omitempty"`
	Acceptance      []string   `json:"acceptance,omitempty"`
	Scope           []string   `json:"scope,omitempty"`
	NonGoals        []string   `json:"non_goals,omitempty"`
	Priority        int        `json:"priority,omitempty"`
	Parent          string     `json:"parent,omitempty"`
	FeedbackOf      string     `json:"feedback_of,omitempty"`
	UI              bool       `json:"ui,omitempty"`
	UX              bool       `json:"ux,omitempty"`
	Status          string     `json:"status"`
	Step            string     `json:"step"`
	Board           string     `json:"board,omitempty"`
	Paused          bool       `json:"paused,omitempty"`
	Confirmation    bool       `json:"confirmation,omitempty"`
	Blocking        []string   `json:"blocking,omitempty"`
	Result          string     `json:"result,omitempty"`
	Failure         string     `json:"failure,omitempty"`
	Created         time.Time  `json:"created"`
	Completed       *time.Time `json:"completed,omitempty"`
}

// v2Definition and v2Record mirror the v2 JSON fields that are read.
type v2Definition struct {
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	OriginalRequest string   `json:"original_request"`
	Acceptance      []string `json:"acceptance"`
	Scope           []string `json:"scope"`
	NonGoals        []string `json:"non_goals"`
	Priority        int      `json:"priority"`
	Parent          string   `json:"parent"`
	FeedbackOf      string   `json:"feedback_of"`
	UI              bool     `json:"ui"`
	UX              bool     `json:"ux"`
}

type v2Record struct {
	ID           string          `json:"id"`
	Definition   *v2Definition   `json:"definition"`
	Status       string          `json:"status"`
	Step         string          `json:"current_step"`
	Paused       bool            `json:"paused"`
	Confirmation json.RawMessage `json:"confirmation"`
	Result       string          `json:"result"`
	Failure      string          `json:"failure"`
	Created      time.Time       `json:"created"`
	Completed    *time.Time      `json:"completed"`
}

func (r v2Record) task(def v2Definition) V2Task {
	confirm := len(r.Confirmation) > 0 && string(r.Confirmation) != "null"
	return V2Task{
		ID: r.ID, Title: def.Title, OriginalRequest: def.OriginalRequest, Acceptance: def.Acceptance,
		Scope: def.Scope, NonGoals: def.NonGoals, Priority: def.Priority, Parent: def.Parent,
		FeedbackOf: def.FeedbackOf, UI: def.UI, UX: def.UX, Status: r.Status, Step: r.Step,
		Paused: r.Paused, Confirmation: confirm, Result: r.Result, Failure: r.Failure,
		Created: r.Created, Completed: r.Completed,
	}
}

// LoadLocalTasks reads the v2 task snapshot committed in the checkout.
func LoadLocalTasks(root string) ([]V2Task, error) {
	fsys := os.DirFS(root)
	names, err := fs.Glob(fsys, ".ael/records/*.json")
	if err != nil {
		return nil, err
	}
	out := []V2Task{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		var r v2Record
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		def := v2Definition{ID: r.ID, Title: r.ID}
		if r.Definition != nil {
			def = *r.Definition
		} else if wi, err := fs.ReadFile(fsys, ".ael/work-items/"+r.ID+".md"); err == nil {
			front, _, ok := splitFront(string(wi))
			if !ok || json.Unmarshal([]byte(front), &def) != nil {
				return nil, fmt.Errorf(".ael/work-items/%s.md: unreadable definition", r.ID)
			}
		}
		out = append(out, r.task(def))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Export is a v2 server's task list saved to a file.
type Export struct {
	Server  string            `json:"server"`
	Project string            `json:"project"`
	At      time.Time         `json:"exported_at"`
	Items   []json.RawMessage `json:"items"`
}

var v2Boards = []string{"active", "pending", "confirmation", "completed", "cancelled"}

// ExportTasks reads every task of a v2 project through its read-only list
// API. It sends only GET requests.
func ExportTasks(c *http.Client, server, project, token string) (*Export, error) {
	server = strings.TrimRight(server, "/")
	ex := &Export{Server: server, Project: project, At: time.Now().UTC(), Items: []json.RawMessage{}}
	for _, board := range v2Boards {
		for offset := 0; ; {
			q := url.Values{"board": {board}, "limit": {"200"}, "offset": {fmt.Sprint(offset)}}
			req, err := http.NewRequest(http.MethodGet, server+"/api/v1/projects/"+url.PathEscape(project)+"/tasks?"+q.Encode(), nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := c.Do(req)
			if err != nil {
				return nil, err
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
			resp.Body.Close()
			if err != nil {
				return nil, err
			}
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("v2 server: %s board %s: HTTP %d: %.200s", project, board, resp.StatusCode, raw)
			}
			var page struct {
				Items      []json.RawMessage `json:"items"`
				Projection string            `json:"projection_status"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return nil, err
			}
			ex.Items = append(ex.Items, page.Items...)
			if len(page.Items) < 200 {
				break
			}
			offset += len(page.Items)
		}
	}
	return ex, nil
}

// LoadExport reads tasks from a file written by ExportTasks.
func LoadExport(path string) ([]V2Task, *Export, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var ex Export
	if err := json.Unmarshal(raw, &ex); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	out := []V2Task{}
	seen := map[string]bool{}
	for _, item := range ex.Items {
		var next struct {
			Board   string    `json:"board"`
			Reasons []string  `json:"blocking_reasons"`
			Task    *v2Record `json:"task"`
		}
		if err := json.Unmarshal(item, &next); err != nil {
			return nil, nil, err
		}
		if next.Task == nil || next.Task.Definition == nil || seen[next.Task.Definition.ID] {
			continue
		}
		seen[next.Task.Definition.ID] = true
		next.Task.ID = next.Task.Definition.ID
		t := next.Task.task(*next.Task.Definition)
		t.Board, t.Blocking = next.Board, next.Reasons
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, &ex, nil
}

func splitFront(text string) (string, string, bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return "", text, false
	}
	front, body, found := strings.Cut(rest, "\n---\n")
	if !found {
		return "", text, false
	}
	return front, body, true
}

// IsRemote reports whether the checkout was connected to a v2 server; its
// committed task snapshot is then older than the server.
func IsRemote(root string) bool {
	_, err := os.Stat(filepath.Join(root, ".ael", "remote.json"))
	return err == nil
}

// IsV2 reports whether root holds an AEL v2 project.
func IsV2(root string) bool {
	for _, p := range []string{".ael/project.yaml", ".ael/knowledge", ".ael/records", ".ael/remote.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			return true
		}
	}
	return false
}

var errNotV2 = errors.New("this checkout has no AEL v2 files")
