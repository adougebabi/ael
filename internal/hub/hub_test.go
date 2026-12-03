package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

func init() { passwordRounds = 1000 }

type env struct {
	t    *testing.T
	h    *Hub
	srv  *httptest.Server
	now  time.Time
	csrf string
	web  *http.Client // logged-in person
}

func newEnv(t *testing.T) *env {
	t.Helper()
	h, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, h: h, now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	h.Now = func() time.Time { return e.now }
	e.srv = httptest.NewServer(h.Handler(nil))
	t.Cleanup(func() { e.srv.Close(); h.Close() })
	if err := h.AddUser("lin", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	e.web = &http.Client{Jar: jar}
	var s Session
	e.call(e.web, "", "POST", "/api/login", map[string]string{"username": "lin", "password": "correct horse battery"}, 200, &s)
	e.csrf = s.CSRF
	return e
}

// call sends a JSON request. token "" uses the client's cookie session.
func (e *env) call(c *http.Client, token, method, path string, body any, want int, out any) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else if e.csrf != "" {
		req.Header.Set(csrfHeader, e.csrf)
	}
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
}

func (e *env) person(method, path string, body any, want int, out any) {
	e.t.Helper()
	e.call(e.web, "", method, path, body, want, out)
}

func (e *env) agent(token, method, path string, body any, want int, out any) {
	e.t.Helper()
	e.call(nil, token, method, path, body, want, out)
}

func (e *env) token(project, label string) string {
	e.t.Helper()
	var out struct{ Token string }
	e.person("POST", "/api/projects/"+project+"/tokens", map[string]string{"kind": "agent", "label": label}, 200, &out)
	return out.Token
}

const direction = `# 方向

## 近期重点
- F1 批量验证
- F2 规范审阅

## 不做
- N1 远程多人协作
`

const spec = "---\npaths: [web]\n---\n# 表单\n\n提交时禁用按钮。\n"

func files(m map[string]string) []File {
	out := []File{}
	for p, c := range m {
		out = append(out, File{Path: p, Content: c})
	}
	return out
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	e.call(nil, "", "GET", "/api/projects", nil, 401, nil)
	e.call(nil, "", "POST", "/api/login", map[string]string{"username": "lin", "password": "wrong password!"}, 401, nil)
	e.call(nil, "", "POST", "/api/login", map[string]string{"username": "nobody", "password": "wrong password!"}, 401, nil)

	// A logged-in person must echo the CSRF token on writes.
	csrf := e.csrf
	e.csrf = ""
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 403, nil)
	e.csrf = csrf
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 200, nil)
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 409, nil)
	e.person("POST", "/api/projects", map[string]string{"id": "Bad ID"}, 400, nil)
	e.person("POST", "/api/projects", map[string]string{"id": "other"}, 200, nil)

	tok := e.token("ael", "agent-b")
	var me struct {
		Actor   task.Actor
		Project string
	}
	e.agent(tok, "GET", "/api/me", nil, 200, &me)
	if me.Actor.Kind != task.Agent || me.Actor.Name != "agent-b" || me.Project != "ael" {
		t.Fatalf("token principal: %+v", me)
	}
	e.agent(tok, "GET", "/api/projects/other/tasks", nil, 403, nil)
	e.agent(tok, "POST", "/api/projects", map[string]string{"id": "x"}, 403, nil)
	e.agent(tok, "POST", "/api/projects/ael/tokens", map[string]string{"kind": "agent", "label": "x"}, 403, nil)
	var projects []Project
	e.agent(tok, "GET", "/api/projects", nil, 200, &projects)
	if len(projects) != 1 || projects[0].ID != "ael" {
		t.Fatalf("agent sees only its project: %+v", projects)
	}

	var list []TokenInfo
	e.person("GET", "/api/projects/ael/tokens", nil, 200, &list)
	e.person("DELETE", fmt.Sprintf("/api/projects/ael/tokens/%d", list[0].ID), nil, 200, nil)
	e.agent(tok, "GET", "/api/me", nil, 401, nil)

	// Human tokens act as the person, for the CLI.
	var ht struct{ Token string }
	e.person("POST", "/api/projects/ael/tokens", map[string]string{"kind": "human"}, 200, &ht)
	e.agent(ht.Token, "GET", "/api/me", nil, 200, &me)
	if me.Actor.Kind != task.Human || me.Actor.Name != "lin" {
		t.Fatalf("human token: %+v", me)
	}
}

func TestProjectLoop(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael", "name": "AEL"}, 200, nil)
	dev, verifier := e.token("ael", "agent-b"), e.token("ael", "agent-c")
	base := "/api/projects/ael"

	// Before any sync, agent tasks cannot be anchored.
	var tk task.Task
	e.agent(dev, "POST", base+"/tasks", map[string]any{"title": "早到的任务", "direction": []string{"F1"}}, 200, &tk)
	if tk.Status != task.Draft || !strings.Contains(tk.DraftReason, "还没有同步方向") {
		t.Fatalf("no direction yet: %+v", tk)
	}

	repo := map[string]string{kb.DirectionFile: direction, ".ael/specs/forms.md": spec}
	var sr SyncResponse
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c1", Files: files(repo)}, 200, &sr)
	if sr.Snapshot == 0 || len(sr.Pending) != 0 || sr.GuidanceVersion == "" {
		t.Fatalf("first sync: %+v", sr)
	}
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c1", Files: files(repo)}, 200, &sr)
	if sr.Snapshot != 1 {
		t.Fatalf("unchanged push must not add a snapshot: %+v", sr)
	}
	e.agent(dev, "POST", base+"/sync", SyncRequest{Files: []File{{Path: "../etc/passwd", Content: "x"}}}, 400, nil)

	e.agent(dev, "POST", base+"/tasks", map[string]any{"title": "批量验证接口", "direction": []string{"F1"}, "human_verify": true, "paths": []string{"internal/hub"}}, 200, &tk)
	if tk.Status != task.Ready {
		t.Fatalf("anchored task: %+v", tk)
	}
	var draft task.Task
	e.agent(dev, "POST", base+"/tasks", map[string]any{"title": "远程协作", "direction": []string{"N1"}}, 200, &draft)
	if draft.Status != task.Draft || !strings.Contains(draft.DraftReason, "不做") {
		t.Fatalf("excluded direction: %+v", draft)
	}

	// Agents propose spec changes but may not touch the direction.
	e.agent(dev, "POST", base+"/proposals", map[string]any{"path": kb.DirectionFile, "content": direction + "- F3 x\n", "title": "加一条"}, 403, nil)
	e.agent(dev, "POST", base+"/proposals", map[string]any{"path": ".ael/specs/forms.md", "content": "---\nstatus: nope\n---\n", "title": "坏"}, 400, nil)
	var prop Proposal
	newSpec := spec + "\n错误提示放在字段下方。\n"
	e.agent(dev, "POST", base+"/proposals", map[string]any{"path": ".ael/specs/forms.md", "content": newSpec, "title": "补充错误提示位置", "reason": "做 F1 时发现规范没写"}, 200, &prop)
	if prop.Status != ProposalOpen || prop.BaseHash != kb.Hash([]byte(spec)) || prop.Source != SourceAgent {
		t.Fatalf("agent proposal: %+v", prop)
	}

	var inbox Inbox
	e.person("GET", base+"/inbox", nil, 200, &inbox)
	if len(inbox.Proposals) != 1 || len(inbox.Drafts) != 2 {
		t.Fatalf("inbox: %+v", inbox)
	}
	var withBase struct {
		Proposal Proposal
		Base     string
	}
	e.person("GET", base+"/proposals/"+prop.ID, nil, 200, &withBase)
	if withBase.Base != spec {
		t.Fatalf("base content for diff: %q", withBase.Base)
	}

	// The person tightens the wording before approving.
	e.agent(dev, "POST", base+"/proposals/"+prop.ID+"/review", map[string]any{"approve": true}, 403, nil)
	final := spec + "\n错误提示紧贴在字段下方。\n"
	e.person("POST", base+"/proposals/"+prop.ID+"/review", map[string]any{"approve": true, "note": "措辞调整", "content": final}, 200, &prop)
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c1", Files: files(repo)}, 200, &sr)
	if len(sr.Pending) != 1 || sr.Pending[0].Content != final {
		t.Fatalf("pending after approval: %+v", sr.Pending)
	}

	// sync writes it, reports applied and pushes the new state.
	repo[".ael/specs/forms.md"] = final
	e.now = e.now.Add(time.Hour)
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c2", Files: files(repo), Applied: []struct {
		ID string `json:"id"`
	}{{prop.ID}}}, 200, &sr)
	if len(sr.Pending) != 0 || sr.Snapshot != 2 {
		t.Fatalf("after applying: %+v", sr)
	}

	// Work, a persisted decision, verification and the human inbox.
	e.agent(dev, "POST", base+"/tasks/"+tk.ID+"/take", map[string]any{"role": "dev"}, 200, nil)
	var d task.Decision
	e.agent(dev, "POST", base+"/decisions", map[string]any{"task": tk.ID, "question": "批量接口一次最多多少项？", "options": []task.Option{{Key: "50", Title: "50 项"}, {Key: "all", Title: "不限"}}, "suggest_persist": true}, 200, &d)
	e.agent(dev, "POST", base+"/decisions/"+d.ID+"/decide", map[string]any{"choice": "50"}, 403, nil)
	var decided struct {
		Decision task.Decision
		Proposal *Proposal
	}
	e.person("POST", base+"/decisions/"+d.ID+"/decide", map[string]any{"choice": "50", "reason": "避免一次误点太多", "persist": true}, 200, &decided)
	if decided.Proposal == nil || decided.Proposal.Status != ProposalApproved || !strings.HasPrefix(decided.Proposal.Path, ".ael/decisions/2026-12-01-d-1") {
		t.Fatalf("persisted decision: %+v", decided.Proposal)
	}
	doc, err := kb.Parse(decided.Proposal.Path, []byte(decided.Proposal.Content))
	if err != nil || doc.Kind != kb.KindDecision || doc.Summary != "50 项" || doc.Paths[0] != "internal/hub" || doc.Tasks[0] != tk.ID {
		t.Fatalf("decision file: %+v %v", doc, err)
	}

	e.agent(dev, "POST", base+"/tasks/"+tk.ID+"/take", map[string]any{"role": "dev"}, 200, nil)
	e.agent(dev, "POST", base+"/tasks/"+tk.ID+"/done", map[string]any{"summary": "加了 /reviews，上限 50", "commits": []string{"c3"}}, 200, nil)
	var next struct{ Task *task.Task }
	e.agent(verifier, "GET", base+"/next?role=verify", nil, 200, &next)
	if next.Task == nil || next.Task.ID != tk.ID {
		t.Fatalf("verify queue: %+v", next)
	}
	e.agent(verifier, "POST", base+"/tasks/"+tk.ID+"/take", map[string]any{"role": "verify"}, 200, nil)
	e.agent(verifier, "POST", base+"/tasks/"+tk.ID+"/pass", map[string]any{"note": "ok"}, 400, nil)
	e.agent(verifier, "POST", base+"/tasks/"+tk.ID+"/pass", map[string]any{"brief": task.Brief{What: "勾三项一起通过", How: "收件箱全选后点通过", Where: "/inbox"}}, 200, nil)

	e.person("GET", base+"/inbox", nil, 200, &inbox)
	if len(inbox.Verify) != 1 || len(inbox.Decisions) != 0 || len(inbox.Proposals) != 0 {
		t.Fatalf("inbox before verification: %+v", inbox)
	}
	e.agent(dev, "POST", base+"/reviews", map[string]any{"reviews": []task.Review{{Task: tk.ID, Pass: true}}}, 403, nil)
	var rv struct{ Results []task.ReviewResult }
	e.person("POST", base+"/reviews", map[string]any{"reviews": []task.Review{{Task: tk.ID, Pass: true}, {Task: "T-99", Pass: true}}}, 200, &rv)
	if rv.Results[0].Status != task.Done || rv.Results[1].Error == "" {
		t.Fatalf("batch review: %+v", rv)
	}

	var detail struct {
		Task      task.Task
		Events    []task.Event
		Decisions []task.Decision
	}
	e.person("GET", base+"/tasks/"+tk.ID, nil, 200, &detail)
	if detail.Task.Status != task.Done || len(detail.Decisions) != 1 || len(detail.Events) < 6 {
		t.Fatalf("task detail: %+v", detail)
	}

	// Knowledge evolution comes from file changes only.
	var evo []Evolution
	e.person("GET", base+"/evolution", nil, 200, &evo)
	if len(evo) != 2 || !evo[1].Baseline || evo[0].Changes[0].Change != "modified" || evo[0].Changes[0].Proposal != prop.ID || evo[0].Changes[0].ID != "spec/forms" {
		t.Fatalf("evolution: %+v", evo)
	}

	// A correction, then a report.
	var cor Proposal
	e.person("POST", base+"/corrections", Correction{Title: "提前做了远程协作", Drift: "T-3 被建出来", Cause: "分发没看不做列表", Lesson: "分发前先读不做", Rule: "已写进规则"}, 200, &cor)
	if c, err := kb.Parse(cor.Path, []byte(cor.Content)); err != nil || c.Kind != kb.KindCorrection {
		t.Fatalf("correction: %+v %v", c, err)
	}
	e.agent(dev, "POST", base+"/corrections", Correction{Title: "x", Drift: "x", Cause: "x"}, 403, nil)

	var rep Report
	e.person("POST", base+"/reports", map[string]any{"since": "2026-12-01T00:00:00Z"}, 200, &rep)
	if rep.ID != "R-1" || len(rep.Direction) != 3 || len(rep.Direction[0].Done) != 1 || rep.Loop.HumanPassed != 1 || len(rep.Decided) != 1 || len(rep.Knowledge) != 2 {
		t.Fatalf("report: %+v", rep)
	}
	joined := strings.Join(rep.Signals, "\n")
	if !strings.Contains(joined, "F2") || !strings.Contains(joined, "对不上方向") {
		t.Fatalf("signals: %s", joined)
	}
	var reps []Report
	e.person("GET", base+"/reports", nil, 200, &reps)
	if len(reps) != 1 {
		t.Fatalf("reports: %d", len(reps))
	}
}

func TestStaleProposalAndBackup(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 200, nil)
	dev := e.token("ael", "agent-b")
	base := "/api/projects/ael"
	e.agent(dev, "POST", base+"/sync", SyncRequest{Files: []File{{Path: ".ael/specs/a.md", Content: "# A\n"}}}, 200, nil)

	var p Proposal
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/a.md", "content": "# A2\n", "title": "改 A"}, 200, &p)
	if p.Status != ProposalApproved || p.Source != SourceHuman {
		t.Fatalf("a person's edit is approved at once: %+v", p)
	}
	e.agent(dev, "POST", base+"/sync", SyncRequest{Stale: []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}{{p.ID, "file changed locally"}}, Files: []File{{Path: ".ael/specs/a.md", Content: "# A local\n"}}}, 200, nil)
	var inbox Inbox
	e.person("GET", base+"/inbox", nil, 200, &inbox)
	if len(inbox.Stale) != 1 || inbox.Stale[0].Note != "file changed locally" {
		t.Fatalf("stale shows in inbox: %+v", inbox.Stale)
	}
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/missing.md", "delete": true, "title": "删"}, 400, nil)

	out := filepath.Join(t.TempDir(), "backup")
	if err := e.h.Backup(out); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if ps, _ := restored.Projects(); len(ps) != 1 {
		t.Fatalf("restored projects: %+v", ps)
	}
	if err := e.h.Backup(out); err == nil {
		t.Fatal("backup into a non-empty directory must fail")
	}
}

func TestDismissStale(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 200, nil)
	dev := e.token("ael", "agent-b")
	base := "/api/projects/ael"
	e.agent(dev, "POST", base+"/sync", SyncRequest{Files: []File{{Path: ".ael/specs/a.md", Content: "# A\n"}}}, 200, nil)
	var p Proposal
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/a.md", "content": "# A2\n", "title": "改"}, 200, &p)
	e.agent(dev, "POST", base+"/sync", SyncRequest{Stale: []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}{{p.ID, "changed"}}, Files: []File{{Path: ".ael/specs/a.md", Content: "# A local\n"}}}, 200, nil)
	e.person("POST", base+"/proposals/"+p.ID+"/review", map[string]any{"approve": true}, 409, nil)
	e.person("POST", base+"/proposals/"+p.ID+"/review", map[string]any{"approve": false, "note": "不要了"}, 200, &p)
	if p.Status != ProposalRejected {
		t.Fatalf("dismissed: %+v", p)
	}
	var f struct {
		Content string
		Exists  bool
	}
	e.person("GET", base+"/knowledge/file?path=.ael/specs/a.md", nil, 200, &f)
	if !f.Exists || f.Content != "# A local\n" {
		t.Fatalf("raw file: %+v", f)
	}
	e.person("GET", base+"/knowledge/file?path=../x.md", nil, 400, nil)
}

func TestVersionEndpoint(t *testing.T) {
	e := newEnv(t)
	e.h.Version, e.h.RecommendedClient = "0.3.0", "0.3.1"
	var v map[string]string
	e.call(nil, "", "GET", "/api/version", nil, 200, &v)
	if v["server"] != "0.3.0" || v["recommended_client"] != "0.3.1" || v["guidance"] == "" {
		t.Fatalf("version: %+v", v)
	}
	resp, err := http.Get(e.srv.URL + "/healthz")
	if err != nil || resp.Header.Get("X-AEL-Recommended-Client") != "0.3.1" {
		t.Fatalf("header: %v %v", resp.Header, err)
	}
}

// The init template names F1 but says nothing; work must not be planned
// against it, and the inbox tells a person to fill it in.
func TestTemplateDirection(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael", "name": "AEL"}, 200, nil)
	dev := e.token("ael", "agent-b")
	base := "/api/projects/ael"
	var in Inbox
	e.person("GET", base+"/inbox", nil, 200, &in)
	if !strings.Contains(in.Direction, "还没有方向") {
		t.Fatalf("no direction: %q", in.Direction)
	}
	template := "# 方向\n\n## 目标\n\n- G1 （项目要达成的结果）\n\n## 近期重点\n\n- F1 （当前优先做的事）\n\n## 不做\n\n- N1 （明确不做的事）\n"
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c1", Files: files(map[string]string{kb.DirectionFile: template})}, 200, nil)
	var tk task.Task
	e.agent(dev, "POST", base+"/tasks", map[string]any{"title": "按模板建的任务", "direction": []string{"F1"}}, 200, &tk)
	if tk.Status != task.Draft || !strings.Contains(tk.DraftReason, "模板") {
		t.Fatalf("template direction: %+v", tk)
	}
	e.person("GET", base+"/inbox", nil, 200, &in)
	if !strings.Contains(in.Direction, "还是模板") {
		t.Fatalf("inbox notice: %q", in.Direction)
	}
	e.agent(dev, "POST", base+"/sync", SyncRequest{Commit: "c2", Files: files(map[string]string{kb.DirectionFile: direction})}, 200, nil)
	in = Inbox{} // decoding keeps fields the response omits
	e.person("GET", base+"/inbox", nil, 200, &in)
	if in.Direction != "" {
		t.Fatalf("filled direction: %q", in.Direction)
	}
}

// A person saving a file again takes over the earlier approved change that
// sync has not written yet, so sync writes one change instead of marking the
// second stale. An agent's open proposal is left alone.
func TestSaveAgainReplacesPending(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 200, nil)
	dev := e.token("ael", "agent-b")
	base := "/api/projects/ael"
	e.agent(dev, "POST", base+"/sync", SyncRequest{Files: []File{{Path: ".ael/specs/a.md", Content: "# A\n"}}}, 200, nil)

	var agentP, first, second Proposal
	e.agent(dev, "POST", base+"/proposals", map[string]any{"path": ".ael/specs/a.md", "content": "# A agent\n", "title": "agent"}, 200, &agentP)
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/a.md", "content": "# A2\n", "title": "第一次"}, 200, &first)
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/a.md", "content": "# A2\n\n补一句\n", "title": "第二次"}, 200, &second)

	var approved, replaced, open []Proposal
	e.person("GET", base+"/proposals?status=approved", nil, 200, &approved)
	e.person("GET", base+"/proposals?status=replaced", nil, 200, &replaced)
	e.person("GET", base+"/proposals?status=open", nil, 200, &open)
	if len(approved) != 1 || approved[0].ID != second.ID {
		t.Fatalf("only the latest save waits for sync: %+v", approved)
	}
	if len(replaced) != 1 || replaced[0].ID != first.ID || !strings.Contains(replaced[0].Note, second.ID) {
		t.Fatalf("the first save is replaced: %+v", replaced)
	}
	if len(open) != 1 || open[0].ID != agentP.ID {
		t.Fatalf("agent proposal stays open: %+v", open)
	}
}

// Several checkouts sync one project. A change written by one is written
// again into the others instead of being pushed back out of the mirror by
// their older files.
func TestLaggingCheckoutCatchesUp(t *testing.T) {
	e := newEnv(t)
	e.person("POST", "/api/projects", map[string]string{"id": "ael"}, 200, nil)
	dev := e.token("ael", "agent-b")
	base := "/api/projects/ael"
	tmpl := "# 方向\n\n## 近期重点\n\n- F1 （当前优先做的事）\n"
	filled := "# 方向\n\n## 近期重点\n\n- F1 接口稳定\n"
	old := []File{{Path: kb.DirectionFile, Content: tmpl}, {Path: ".ael/specs/a.md", Content: "# A\n"}}
	sync := func(files []File, applied ...string) SyncResponse {
		t.Helper()
		req := SyncRequest{Files: append([]File(nil), files...)}
		for _, id := range applied {
			req.Applied = append(req.Applied, struct {
				ID string `json:"id"`
			}{id})
		}
		var r SyncResponse
		e.agent(dev, "POST", base+"/sync", req, 200, &r)
		return r
	}
	mirror := func(path string) string {
		t.Helper()
		var f struct{ Content string }
		e.person("GET", base+"/knowledge/file?path="+path, nil, 200, &f)
		return f.Content
	}
	sync(old)
	var dir, spec Proposal
	e.person("POST", base+"/proposals", map[string]any{"path": kb.DirectionFile, "content": filled, "title": "初始化"}, 200, &dir)
	e.person("POST", base+"/proposals", map[string]any{"path": ".ael/specs/b.md", "content": "# B\n", "title": "新规范"}, 200, &spec)

	// Checkout 1 writes both changes.
	if r := sync(old); len(r.Pending) != 2 {
		t.Fatalf("pending: %+v", r.Pending)
	}
	now := []File{{Path: kb.DirectionFile, Content: filled}, {Path: ".ael/specs/a.md", Content: "# A\n"}, {Path: ".ael/specs/b.md", Content: "# B\n"}}
	sync(now, dir.ID, spec.ID)

	// Checkout 2 still has the old files: the mirror keeps the new ones and
	// checkout 2 is told to write them.
	r := sync(old)
	if mirror(kb.DirectionFile) != filled || mirror(".ael/specs/b.md") != "# B\n" {
		t.Fatalf("mirror went back: %q", mirror(kb.DirectionFile))
	}
	if len(r.Pending) != 2 || r.Pending[0].ID != dir.ID || r.Pending[0].BaseHash != kb.Hash([]byte(tmpl)) || r.Pending[1].ID != spec.ID || r.Pending[1].BaseHash != "" {
		t.Fatalf("catch-up writes: %+v", r.Pending)
	}
	if r = sync(now, dir.ID, spec.ID); len(r.Pending) != 0 {
		t.Fatalf("caught up: %+v", r.Pending)
	}
	var applied []Proposal
	e.person("GET", base+"/proposals?status=applied", nil, 200, &applied)
	if len(applied) != 2 {
		t.Fatalf("still applied once: %+v", applied)
	}

	// A mirror an older client already pushed back is restored.
	if _, err := e.h.Push("ael", "", old, task.Actor{Name: "old-client", Kind: task.Agent}); err != nil {
		t.Fatal(err)
	}
	if r = sync(old); len(r.Pending) != 2 || mirror(kb.DirectionFile) != filled {
		t.Fatalf("restored: %+v %q", r.Pending, mirror(kb.DirectionFile))
	}

	// A direction changed outside proposals is not overridden.
	direct := "# 方向\n\n## 近期重点\n\n- F1 直接提交的版本\n"
	sync([]File{{Path: kb.DirectionFile, Content: direct}, {Path: ".ael/specs/a.md", Content: "# A\n"}, {Path: ".ael/specs/b.md", Content: "# B\n"}})
	r = sync([]File{{Path: kb.DirectionFile, Content: tmpl}, {Path: ".ael/specs/a.md", Content: "# A\n"}, {Path: ".ael/specs/b.md", Content: "# B\n"}})
	if len(r.Pending) != 0 || mirror(kb.DirectionFile) != tmpl {
		t.Fatalf("last sync wins outside proposals: %+v", r.Pending)
	}
}
