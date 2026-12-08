package hub

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

//go:embed guidance.md
var guidance string

// GuidanceVersion changes whenever the agent rules change, so clients can
// tell a session that its rules moved on.
var GuidanceVersion = kb.Hash([]byte(guidance))[:12]

const (
	sessionCookie = "ael_session"
	csrfHeader    = "X-AEL-CSRF"
	maxBody       = 4 << 20
	maxSyncBody   = maxSnapshotBytes + (8 << 20)
)

type handler func(w http.ResponseWriter, r *http.Request, p *Principal) (any, error)

// Handler serves the API, and the dashboard from ui when it is not nil.
func (h *Hub) Handler(ui fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"server": h.Version, "recommended_client": h.recommended(), "guidance": GuidanceVersion})
	})
	mux.HandleFunc("POST /api/login", h.login)
	mux.Handle("POST /api/logout", h.auth(h.logout))
	mux.Handle("GET /api/me", h.auth(func(_ http.ResponseWriter, _ *http.Request, p *Principal) (any, error) {
		return map[string]any{"actor": p.Actor, "project": p.Project, "csrf": p.CSRF}, nil
	}))
	mux.Handle("GET /api/guidance", h.auth(func(http.ResponseWriter, *http.Request, *Principal) (any, error) {
		return map[string]any{"version": GuidanceVersion, "body": guidance}, nil
	}))
	mux.Handle("GET /api/projects", h.auth(h.listProjects))
	mux.Handle("POST /api/projects", h.auth(h.createProject))

	p := func(pattern string, fn handler) { mux.Handle(pattern, h.auth(h.inProject(fn))) }
	p("GET /api/projects/{p}/tokens", h.listTokens)
	p("POST /api/projects/{p}/tokens", h.issueToken)
	p("DELETE /api/projects/{p}/tokens/{id}", h.revokeToken)

	p("GET /api/projects/{p}/tasks", h.listTasks)
	p("POST /api/projects/{p}/tasks", h.createTask)
	p("POST /api/projects/{p}/tasks/import", h.importTask)
	p("GET /api/projects/{p}/tasks/{id}", h.getTask)
	p("PUT /api/projects/{p}/tasks/{id}", h.editTask)
	p("POST /api/projects/{p}/tasks/{id}/{action}", h.taskAction)
	p("GET /api/projects/{p}/next", h.next)
	p("POST /api/projects/{p}/reviews", h.reviews)

	p("GET /api/projects/{p}/decisions", h.listDecisions)
	p("POST /api/projects/{p}/decisions", h.ask)
	p("POST /api/projects/{p}/decisions/{id}/decide", h.decide)

	p("GET /api/projects/{p}/inbox", h.inbox)
	p("POST /api/projects/{p}/sync", h.sync)
	p("GET /api/projects/{p}/knowledge", h.knowledge)
	p("GET /api/projects/{p}/knowledge/file", h.knowledgeFile)
	p("GET /api/projects/{p}/evolution", h.evolution)
	p("GET /api/projects/{p}/proposals", h.listProposals)
	p("POST /api/projects/{p}/proposals", h.propose)
	p("GET /api/projects/{p}/proposals/{id}", h.getProposal)
	p("POST /api/projects/{p}/proposals/{id}/review", h.reviewProposal)
	p("POST /api/projects/{p}/corrections", h.correct)
	p("GET /api/projects/{p}/reports", h.listReports)
	p("POST /api/projects/{p}/reports", h.makeReport)
	p("GET /api/projects/{p}/reports/{id}", h.getReport)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, fail(404, "NOT_FOUND", "no such endpoint"))
	})
	if ui != nil {
		mux.Handle("/", http.FileServerFS(ui))
	}
	return h.versionHeaders(secureHeaders(mux))
}

func (h *Hub) recommended() string {
	if h.RecommendedClient != "" {
		return h.RecommendedClient
	}
	return h.Version
}

// versionHeaders lets clients notice, on any call, that an upgrade is due.
func (h *Hub) versionHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Version != "" {
			w.Header().Set("X-AEL-Server-Version", h.Version)
		}
		if v := h.recommended(); v != "" {
			w.Header().Set("X-AEL-Recommended-Client", v)
		}
		next.ServeHTTP(w, r)
	})
}

func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	var he *Error
	var te *task.Error
	switch {
	case errors.As(err, &he):
		writeJSON(w, he.Status, map[string]any{"error": he})
	case errors.As(err, &te):
		status := map[string]int{
			task.ErrNotFound: 404, task.ErrInvalid: 400, task.ErrState: 409,
			task.ErrClaimed: 409, task.ErrNotHolder: 409, task.ErrForbidden: 403,
		}[te.Code]
		if status == 0 {
			status = 400
		}
		writeJSON(w, status, map[string]any{"error": te})
	default:
		log.Printf("internal error: %v", err)
		writeJSON(w, 500, map[string]any{"error": Error{Code: "INTERNAL", Message: "internal error"}})
	}
}

func decode(r *http.Request, v any, limit int64) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return fail(400, "INVALID_JSON", "%v", err)
	}
	return nil
}

func (h *Hub) auth(fn handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p *Principal
		var err error
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			p, err = h.token(strings.TrimSpace(bearer))
		} else if c, cerr := r.Cookie(sessionCookie); cerr == nil {
			p, err = h.session(c.Value)
			if err == nil && r.Method != http.MethodGet && r.Header.Get(csrfHeader) != p.CSRF {
				err = fail(403, "CSRF", "missing or wrong %s header", csrfHeader)
			}
		} else {
			err = fail(401, "UNAUTHORIZED", "log in or send a bearer token")
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		out, err := fn(w, r, p)
		if err != nil {
			writeErr(w, err)
			return
		}
		if out != nil {
			writeJSON(w, http.StatusOK, out)
		}
	})
}

func (h *Hub) inProject(fn handler) handler {
	return func(w http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
		id := r.PathValue("p")
		if p.Project != "" && p.Project != id {
			return nil, fail(403, "FORBIDDEN", "this token belongs to project %s", p.Project)
		}
		if _, err := h.project(id); err != nil {
			return nil, err
		}
		return fn(w, r, p)
	}
}

func human(p *Principal) error {
	if p.Actor.Kind != task.Human {
		return fail(403, "FORBIDDEN", "only a person can do this")
	}
	return nil
}

func (h *Hub) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if err := decode(r, &in, 64<<10); err != nil {
		writeErr(w, err)
		return
	}
	s, err := h.Login(in.Username, in.Password)
	if err != nil {
		writeErr(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: s.Secret, Path: "/", HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	writeJSON(w, 200, s)
}

func (h *Hub) logout(w http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := h.Logout(c.Value); err != nil {
			return nil, err
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	return map[string]bool{"ok": true}, nil
}

func (h *Hub) listProjects(_ http.ResponseWriter, _ *http.Request, p *Principal) (any, error) {
	all, err := h.Projects()
	if err != nil || p.Project == "" {
		return all, err
	}
	for _, x := range all {
		if x.ID == p.Project {
			return []Project{x}, nil
		}
	}
	return []Project{}, nil
}

func (h *Hub) createProject(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	if err := human(p); err != nil || p.Project != "" {
		return nil, fail(403, "FORBIDDEN", "log in to the dashboard to create projects")
	}
	var in struct{ ID, Name string }
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.CreateProject(in.ID, in.Name)
}

func (h *Hub) listTokens(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	if err := human(p); err != nil {
		return nil, err
	}
	return h.TokenList(r.PathValue("p"))
}

func (h *Hub) issueToken(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct{ Kind, Label string }
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	secret, info, err := h.IssueToken(r.PathValue("p"), in.Kind, in.Label, p.Actor)
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": secret, "info": info}, nil
}

func (h *Hub) revokeToken(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	if err := human(p); err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, fail(400, "INVALID", "token id")
	}
	return map[string]bool{"ok": true}, h.RevokeToken(r.PathValue("p"), id)
}

func intParam(r *http.Request, name string) int {
	n, _ := strconv.Atoi(r.URL.Query().Get(name))
	return n
}

func (h *Hub) listTasks(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	q := r.URL.Query()
	f := task.Filter{Direction: q.Get("direction"), Parent: q.Get("parent"), Text: q.Get("q"), Limit: intParam(r, "limit"), Offset: intParam(r, "offset")}
	for _, s := range strings.Split(q.Get("status"), ",") {
		if s != "" {
			f.Status = append(f.Status, task.Status(s))
		}
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	items, total, err := h.Board(r.PathValue("p")).List(f)
	return map[string]any{"items": items, "total": total, "limit": f.Limit, "offset": f.Offset}, err
}

func (h *Hub) createTask(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		task.Definition
		Draft bool `json:"draft"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Board(r.PathValue("p")).Create(in.Definition, p.Actor, in.Draft)
}

func (h *Hub) importTask(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in task.Imported
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	t, created, err := h.Board(r.PathValue("p")).Import(in, p.Actor)
	return map[string]any{"task": t, "created": created}, err
}

func (h *Hub) getTask(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	b := h.Board(r.PathValue("p"))
	t, err := b.Get(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	events, err := b.Events(t.ID, time.Time{})
	if err != nil {
		return nil, err
	}
	all, err := b.Decisions("")
	if err != nil {
		return nil, err
	}
	decisions := []task.Decision{}
	for _, d := range all {
		if d.Task == t.ID {
			decisions = append(decisions, d)
		}
	}
	children, err := b.Children(t.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"task": t, "events": events, "decisions": decisions, "children": children}, nil
}

func (h *Hub) editTask(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Definition task.Definition `json:"definition"`
		Reason     string          `json:"reason"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Board(r.PathValue("p")).Edit(r.PathValue("id"), in.Definition, p.Actor, in.Reason)
}

func (h *Hub) taskAction(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Role        task.Role    `json:"role"`
		HoldSeconds int          `json:"hold_seconds"`
		Note        string       `json:"note"`
		Reason      string       `json:"reason"`
		Summary     string       `json:"summary"`
		Commits     []string     `json:"commits"`
		Branch      string       `json:"branch"`
		NoCommit    bool         `json:"no_commit"`
		Brief       *task.Brief  `json:"brief"`
		Parent      string       `json:"parent"`
		Checks      []task.Check `json:"checks"`
		Uncovered   []string     `json:"uncovered"`
		Evidence    []string     `json:"evidence"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	b, id, a := h.Board(r.PathValue("p")), r.PathValue("id"), p.Actor
	switch r.PathValue("action") {
	case "take":
		return b.Take(id, a, in.Role, time.Duration(in.HoldSeconds)*time.Second)
	case "release":
		return b.Release(id, a, in.Note)
	case "done":
		return b.DoneWith(id, a, task.Finish{Summary: in.Summary, Commits: in.Commits, Branch: in.Branch, NoCommit: in.NoCommit, Brief: in.Brief})
	case "pass":
		return b.PassWith(id, a, task.Verdict{Note: in.Note, Brief: in.Brief, Checks: in.Checks, Uncovered: in.Uncovered, Evidence: in.Evidence})
	case "back":
		return b.BackWith(id, a, in.Reason, task.Verdict{Checks: in.Checks, Uncovered: in.Uncovered, Evidence: in.Evidence})
	case "confirm":
		return b.Confirm(id, a, in.Note)
	case "cancel":
		return b.Cancel(id, a, in.Reason)
	case "parent":
		return b.SetParent(id, in.Parent, a)
	}
	return nil, fail(404, "NOT_FOUND", "unknown task action %s", r.PathValue("action"))
}

func (h *Hub) next(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	b, q := h.Board(r.PathValue("p")), r.URL.Query()
	if task.Role(q.Get("role")) == task.RoleDispatch {
		o, err := b.Dispatch()
		return map[string]any{"dispatch": o}, err
	}
	res, err := b.NextFor(p.Actor, task.Role(q.Get("role")), q.Get("on"))
	return res, err
}

func (h *Hub) reviews(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Reviews []task.Review `json:"reviews"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	res, err := h.Board(r.PathValue("p")).HumanReview(in.Reviews, p.Actor)
	return map[string]any{"results": res}, err
}

func (h *Hub) listDecisions(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	return h.Board(r.PathValue("p")).Decisions(r.URL.Query().Get("status"))
}

func (h *Hub) ask(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in task.Decision
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Board(r.PathValue("p")).Ask(in, p.Actor)
}

func (h *Hub) decide(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Choice  string `json:"choice"`
		Reason  string `json:"reason"`
		Persist bool   `json:"persist"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	project := r.PathValue("p")
	d, err := h.Board(project).Decide(r.PathValue("id"), p.Actor, in.Choice, in.Reason, in.Persist)
	if err != nil {
		return nil, err
	}
	prop, err := h.PersistDecision(project, d)
	if err != nil {
		return nil, err
	}
	return map[string]any{"decision": d, "proposal": prop}, nil
}

// Inbox is everything that waits for a person.
type Inbox struct {
	Proposals []Proposal      `json:"proposals"`
	Decisions []task.Decision `json:"decisions"`
	Verify    []task.Task     `json:"verify"`
	Drafts    []task.Task     `json:"drafts"`
	Stale     []Proposal      `json:"stale"`
	// Direction is set when the direction anchor is missing or still the
	// template: until a person writes it, planned work becomes drafts.
	Direction string `json:"direction_notice,omitempty"`
}

func (h *Hub) inbox(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	project := r.PathValue("p")
	b := h.Board(project)
	var in Inbox
	var err error
	if in.Proposals, err = h.Proposals(project, ProposalOpen); err != nil {
		return nil, err
	}
	if in.Stale, err = h.Proposals(project, ProposalStale); err != nil {
		return nil, err
	}
	if in.Decisions, err = b.Decisions(task.DecisionOpen); err != nil {
		return nil, err
	}
	if in.Verify, _, err = b.List(task.Filter{Status: []task.Status{task.HumanVerify}}); err != nil {
		return nil, err
	}
	if in.Drafts, _, err = b.List(task.Filter{Status: []task.Status{task.Draft}}); err != nil {
		return nil, err
	}
	m, err := h.Knowledge(project)
	if err != nil {
		return nil, err
	}
	in.Direction = m.Direction.Notice()
	if in.Direction != "" {
		saved, err := h.Proposals(project, ProposalApproved)
		if err != nil {
			return nil, err
		}
		for _, p := range saved {
			if p.Path == kb.DirectionFile {
				in.Direction = fmt.Sprintf("方向已在看板保存（%s「%s」），在项目仓库运行 ael sync 写入并提交后生效", p.ID, p.Title)
			}
		}
	}
	return in, nil
}

// SyncRequest is sent by `ael sync`: the results of applying the previously
// pending proposals, then the checkout's current knowledge files.
type SyncRequest struct {
	Commit  string `json:"commit"`
	Files   []File `json:"files"`
	Applied []struct {
		ID string `json:"id"`
	} `json:"applied"`
	Stale []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	} `json:"stale"`
}

// SyncResponse lists approved changes the checkout should write next,
// including changes another checkout already wrote that this one lacks.
type SyncResponse struct {
	Snapshot        int64      `json:"snapshot"`
	Pending         []Proposal `json:"pending"`
	GuidanceVersion string     `json:"guidance_version"`
}

func (h *Hub) sync(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in SyncRequest
	if err := decode(r, &in, maxSyncBody); err != nil {
		return nil, err
	}
	project := r.PathValue("p")
	for _, a := range in.Applied {
		if _, err := h.Applied(project, a.ID, in.Commit); err != nil {
			return nil, err
		}
	}
	files, writes, err := h.catchUp(project, in.Files)
	if err != nil {
		return nil, err
	}
	in.Files = files
	for _, s := range in.Stale {
		if _, err := h.MarkStale(project, s.ID, s.Reason); err != nil {
			return nil, err
		}
	}
	snap, err := h.Push(project, in.Commit, in.Files, p.Actor)
	if err != nil {
		return nil, err
	}
	pending, err := h.Proposals(project, ProposalApproved)
	if err != nil {
		return nil, err
	}
	// Changes another checkout already wrote come first: approved changes
	// may build on them.
	return SyncResponse{Snapshot: snap.Seq, Pending: append(writes, pending...), GuidanceVersion: GuidanceVersion}, nil
}

func (h *Hub) knowledge(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	return h.Knowledge(r.PathValue("p"))
}

// knowledgeFile returns the mirrored raw content of one knowledge file, for
// editing, with any approved changes that sync has not written yet.
func (h *Hub) knowledgeFile(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	project, path := r.PathValue("p"), r.URL.Query().Get("path")
	if !kb.IsKnowledgePath(path) {
		return nil, fail(400, "INVALID", "%s is not a knowledge file", path)
	}
	out := map[string]any{"path": path, "exists": false, "content": "", "hash": "", "pending": []Proposal{}}
	snap, err := h.latestSnapshot(project)
	if err != nil {
		return nil, err
	}
	if snap != nil && snap.Files[path] != "" {
		b, err := h.blob(snap.Files[path])
		if err != nil {
			return nil, err
		}
		out["exists"], out["content"], out["hash"] = true, string(b), snap.Files[path]
	}
	approved, err := h.Proposals(project, ProposalApproved, ProposalOpen)
	if err != nil {
		return nil, err
	}
	pending := []Proposal{}
	for _, p := range approved {
		if p.Path == path {
			pending = append(pending, p)
		}
	}
	out["pending"] = pending
	return out, nil
}

func timeParam(r *http.Request, name string) time.Time {
	v := r.URL.Query().Get(name)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t
	}
	t, _ := time.Parse("2006-01-02", v)
	return t
}

func (h *Hub) evolution(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	return h.EvolutionSince(r.PathValue("p"), timeParam(r, "since"))
}

func (h *Hub) listProposals(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	var statuses []string
	for _, s := range strings.Split(r.URL.Query().Get("status"), ",") {
		if s != "" {
			statuses = append(statuses, s)
		}
	}
	return h.Proposals(r.PathValue("p"), statuses...)
}

func (h *Hub) propose(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Path     string `json:"path"`
		Delete   bool   `json:"delete"`
		Content  string `json:"content"`
		BaseHash string `json:"base_hash"`
		Title    string `json:"title"`
		Reason   string `json:"reason"`
		Task     string `json:"task"`
		Review   bool   `json:"review"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Propose(r.PathValue("p"), Proposal{Path: in.Path, Delete: in.Delete, Content: in.Content, BaseHash: in.BaseHash, Title: in.Title, Reason: in.Reason, Task: in.Task, Review: in.Review}, p.Actor)
}

func (h *Hub) getProposal(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	prop, err := h.Proposal(r.PathValue("p"), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	base, err := h.BaseContent(prop)
	if err != nil {
		return nil, err
	}
	return map[string]any{"proposal": prop, "base": base}, nil
}

func (h *Hub) reviewProposal(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Approve bool    `json:"approve"`
		Note    string  `json:"note"`
		Content *string `json:"content"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Review(r.PathValue("p"), r.PathValue("id"), in.Approve, in.Note, in.Content, p.Actor)
}

func (h *Hub) correct(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in Correction
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.Correct(r.PathValue("p"), in, p.Actor)
}

func (h *Hub) listReports(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	return h.Reports(r.PathValue("p"))
}

func (h *Hub) makeReport(_ http.ResponseWriter, r *http.Request, p *Principal) (any, error) {
	var in struct {
		Since time.Time `json:"since"`
	}
	if err := decode(r, &in, maxBody); err != nil {
		return nil, err
	}
	return h.MakeReport(r.PathValue("p"), in.Since, p.Actor)
}

func (h *Hub) getReport(_ http.ResponseWriter, r *http.Request, _ *Principal) (any, error) {
	return h.GetReport(r.PathValue("p"), r.PathValue("id"))
}
