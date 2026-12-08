package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ael/internal/hub"
	"ael/internal/kb"
	"ael/internal/task"
)

type world struct {
	t         *testing.T
	h         *hub.Hub
	repo      string
	tokens    map[string]string
	cfg       string
	serverURL string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	h, err := hub.Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(func() { srv.Close(); h.Close() })
	if _, err := h.CreateProject("demo", "Demo"); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, h: h, repo: t.TempDir(), tokens: map[string]string{}, cfg: t.TempDir(), serverURL: srv.URL}
	person := task.Actor{Name: "lin", Kind: task.Human}
	for _, who := range []string{"dev", "verifier"} {
		secret, _, err := h.IssueToken("demo", hub.TokenAgent, "agent-"+who, person)
		if err != nil {
			t.Fatal(err)
		}
		w.tokens[who] = secret
	}
	secret, _, err := h.IssueToken("demo", hub.TokenHuman, "", person)
	if err != nil {
		t.Fatal(err)
	}
	w.tokens["person"] = secret
	return w
}

// run executes ael as the given actor ("" uses stored credentials).
func (w *world) run(as string, stdin string, args ...string) (string, string, int) {
	w.t.Helper()
	var out, errb bytes.Buffer
	env := &Env{Dir: w.repo, ConfigDir: w.cfg, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errb, Getenv: func(k string) string {
		if k == "AEL_TOKEN" && as != "" {
			return w.tokens[as]
		}
		return ""
	}}
	code := Run(env, args)
	return out.String(), errb.String(), code
}

func (w *world) ok(as string, args ...string) string {
	w.t.Helper()
	out, errs, code := w.run(as, "", args...)
	if code != 0 {
		w.t.Fatalf("ael %s: exit %d: %s%s", strings.Join(args, " "), code, out, errs)
	}
	return out
}

func (w *world) okJSON(as string, v any, args ...string) {
	w.t.Helper()
	out := w.ok(as, append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		w.t.Fatalf("ael %s: %v: %s", strings.Join(args, " "), err, out)
	}
}

func (w *world) file(rel string) string {
	b, _ := os.ReadFile(filepath.Join(w.repo, filepath.FromSlash(rel)))
	return string(b)
}

func (w *world) write(rel, content string) {
	p := filepath.Join(w.repo, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func TestInitAndLogin(t *testing.T) {
	w := newWorld(t)
	w.write("CLAUDE.md", "# 项目说明\n\n已有内容。\n<!-- AEL:BEGIN -->\nv2 的旧入口\n<!-- AEL:END -->\n")
	w.ok("", "init", "--server", w.serverURL+"/", "--project", "demo")

	var pc ProjectConfig
	json.Unmarshal([]byte(w.file(ProjectFile)), &pc)
	if pc.Server != w.serverURL || pc.Project != "demo" {
		t.Fatalf("project.json: %+v", pc)
	}
	claude := w.file("CLAUDE.md")
	if !strings.Contains(claude, "已有内容") || strings.Contains(claude, "v2 的旧入口") || !strings.Contains(claude, "ael context") {
		t.Fatalf("entry replaced in place: %s", claude)
	}
	if _, err := os.Stat(filepath.Join(w.repo, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("AGENTS.md must not be created when CLAUDE.md exists")
	}
	if !strings.Contains(w.file(kb.DirectionFile), "## 近期重点") {
		t.Fatal("direction template missing")
	}
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	if strings.Count(w.file("CLAUDE.md"), "<!-- AEL:BEGIN -->") != 1 {
		t.Fatal("init must be idempotent")
	}

	_, errs, code := w.run("", "", "task", "list")
	if code != 1 || !strings.Contains(errs, "ael login") {
		t.Fatalf("no token yet: %d %s", code, errs)
	}
	_, errs, code = w.run("", "bogus\n", "login")
	if code != 1 || !strings.Contains(errs, "UNAUTHORIZED") {
		t.Fatalf("bad token: %d %s", code, errs)
	}
	_, _, code = w.run("", w.tokens["dev"]+"\n", "login")
	if code != 0 {
		t.Fatal("login failed")
	}
	if info, err := os.Stat(filepath.Join(w.cfg, "credentials.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", info, err)
	}
	if out := w.ok("", "task", "list"); !strings.Contains(out, "共 0 个") {
		t.Fatalf("stored token works: %s", out)
	}
	// Commands work from a subdirectory too.
	os.MkdirAll(filepath.Join(w.repo, "web", "src"), 0o755)
	w.repo = filepath.Join(w.repo, "web", "src")
	w.ok("", "task", "list")
}

const testDirection = `# 方向

## 近期重点
- F1 表单体验

## 不做
- N1 移动端
`

func TestAgentLoop(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	w.write(kb.DirectionFile, testDirection)
	w.write(".ael/specs/web/forms.md", "---\npaths: [web]\n---\n# 表单\n\n提交时禁用按钮。\n")
	w.write(".ael/specs/go.md", "---\npaths: [internal]\n---\n# Go\n\n错误要带上下文。\n")
	w.write("web/src/Form.vue", "<template></template>\n")

	ctx := w.ok("dev", "context", "--paths", "web/src/Form.vue")
	for _, want := range []string{"AEL 工作规则", "F1 表单体验", "N1 移动端", "提交时禁用按钮", "知识已同步"} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("context misses %q:\n%s", want, ctx)
		}
	}
	if strings.Contains(ctx, "错误要带上下文") {
		t.Fatal("context must only include applicable specs")
	}

	var tk task.Task
	w.okJSON("dev", &tk, "task", "create", "--title", "错误提示", "--direction", "F1", "--paths", "web", "--accept", "错误在字段下方", "--accept", "提交时按钮禁用", "--human-verify")
	if tk.Status != task.Ready || len(tk.Acceptance) != 2 {
		t.Fatalf("created: %+v", tk)
	}
	var draft task.Task
	w.okJSON("dev", &draft, "task", "create", "--title", "做个 App", "--direction", "N1")
	if draft.Status != task.Draft {
		t.Fatalf("excluded direction must be a draft: %+v", draft)
	}
	w.okJSON("dev", &tk, "task", "next", "--role", "dev", "--take")
	if tk.Status != task.Developing || tk.Claim == nil {
		t.Fatalf("taken: %+v", tk)
	}

	// The developer finds a gap in the spec, edits it in place and proposes it.
	w.write(".ael/specs/web/forms.md", "---\npaths: [web]\n---\n# 表单\n\n提交时禁用按钮。\n\n错误提示放在字段下方。\n")
	out := w.ok("dev", "spec", "propose", ".ael/specs/web/forms.md", "--title", "错误提示位置", "--reason", "规范没写", "--task", tk.ID)
	if !strings.Contains(out, "等人审阅") {
		t.Fatalf("propose: %s", out)
	}
	_, errs, code := w.run("dev", "", "spec", "review", "P-1", "--approve")
	if code == 0 || !strings.Contains(errs, "FORBIDDEN") {
		t.Fatalf("agents cannot approve: %s", errs)
	}
	if out := w.ok("person", "spec", "review", "P-1"); !strings.Contains(out, "错误提示放在字段下方") {
		t.Fatalf("review shows the change: %s", out)
	}
	w.ok("person", "spec", "review", "P-1", "--approve", "--note", "好")
	if out := w.ok("dev", "sync"); !strings.Contains(out, "没有待写入") {
		t.Fatalf("an in-place edit equal to the approved content counts as applied: %s", out)
	}

	// A decision with persist ends up as a file in the checkout.
	w.ok("dev", "decide", "ask", "--task", tk.ID, "--question", "错误提示用红色还是图标？", "--option", "red=红色文字", "--option", "icon=图标: 带说明的图标", "--recommend", "red", "--persist")
	_, errs, code = w.run("dev", "", "decide", "D-1", "--choice", "red")
	if code == 0 || !strings.Contains(errs, "FORBIDDEN") {
		t.Fatalf("agents cannot decide: %s", errs)
	}
	if out := w.ok("person", "decide", "list"); !strings.Contains(out, "* red = 红色文字") {
		t.Fatalf("decision list: %s", out)
	}
	if out := w.ok("person", "decide", "D-1", "--choice", "red", "--reason", "跟现有风格一致", "--persist"); !strings.Contains(out, ".ael/decisions/") {
		t.Fatalf("decide: %s", out)
	}
	out = w.ok("dev", "sync")
	if !strings.Contains(out, "已写入 1 个") {
		t.Fatalf("sync writes the decision: %s", out)
	}
	base, err := kb.Load(w.repo)
	if err != nil || len(base.Issues) != 0 {
		t.Fatalf("knowledge after sync: %v %v", err, base.Issues)
	}
	found := false
	for _, d := range base.Docs {
		if d.Kind == kb.KindDecision && d.Summary == "红色文字" {
			found = true
		}
	}
	if !found {
		t.Fatalf("decision file not written: %+v", base.Docs)
	}
	if ctx := w.ok("dev", "context", "--paths", "web"); !strings.Contains(ctx, "错误提示用红色还是图标") {
		t.Fatalf("context lists the new decision: %s", ctx)
	}

	// Development, agent verification, then the person verifies in a batch.
	w.ok("dev", "task", "take", tk.ID)
	w.ok("dev", "task", "done", tk.ID, "--summary", "加了错误提示；手动看过", "--commit", "abc123")
	w.okJSON("verifier", &tk, "task", "next", "--role", "verify", "--take")
	w.ok("verifier", "task", "pass", tk.ID, "--what", "错误提示的位置和颜色", "--how", "空提交表单", "--where", "/signup")
	inbox := w.ok("person", "inbox")
	if !strings.Contains(inbox, "人工验证 1") || !strings.Contains(inbox, "草稿 1") || !strings.Contains(inbox, "空提交表单") {
		t.Fatalf("inbox: %s", inbox)
	}
	out, _, code = w.run("person", "", "task", "verify", tk.ID, draft.ID)
	if code != 1 || !strings.Contains(out, tk.ID+" → 完成") || !strings.Contains(out, draft.ID+" 失败") {
		t.Fatalf("batch verify reports each item: %d %s", code, out)
	}
	if show := w.ok("person", "task", "show", tk.ID); !strings.Contains(show, "完成") || !strings.Contains(show, "D-1 [decided]") || !strings.Contains(show, "abc123") {
		t.Fatalf("task show: %s", show)
	}

	rep := w.ok("person", "report", "--since", "2020-01-01")
	for _, want := range []string{"F1 表单体验：完成 1", "人工通过 1"} {
		if !strings.Contains(rep, want) {
			t.Fatalf("report misses %q:\n%s", want, rep)
		}
	}
	if out := w.ok("person", "report", "list"); !strings.Contains(out, "R-1") {
		t.Fatalf("report list: %s", out)
	}
	if out := w.ok("dev", "task", "next", "--role", "dev"); !strings.Contains(out, "没有可做的任务") {
		t.Fatalf("idle loop stops: %s", out)
	}
}

func TestSyncStale(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	w.write(".ael/specs/a.md", "# A\n")
	w.ok("dev", "sync")
	w.write(".ael/specs/edit.md", "# A 改\n")
	w.ok("person", "spec", "propose", ".ael/specs/a.md", "--from", filepath.Join(w.repo, ".ael/specs/edit.md"), "--title", "改 A")
	os.Remove(filepath.Join(w.repo, ".ael/specs/edit.md"))
	w.write(".ael/specs/a.md", "# A 本地也改了\n")
	out := w.ok("dev", "sync")
	if !strings.Contains(out, "无法写入") || w.file(".ael/specs/a.md") != "# A 本地也改了\n" {
		t.Fatalf("local edits are never overwritten: %s", out)
	}
	if inbox := w.ok("person", "inbox"); !strings.Contains(inbox, "过期提案 1") {
		t.Fatalf("stale shows up for the person: %s", inbox)
	}
	_, errs, code := w.run("dev", "", "spec", "propose", "src/main.go", "--title", "x")
	if code == 0 || !strings.Contains(errs, "not a knowledge file") {
		t.Fatalf("only knowledge paths: %s", errs)
	}
}

func TestServerCommands(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	var out, errb bytes.Buffer
	env := &Env{Dir: t.TempDir(), Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }}
	run := func(stdin string, args ...string) int {
		env.Stdin = strings.NewReader(stdin)
		out.Reset()
		errb.Reset()
		return Run(env, args)
	}
	if code := run("", "server", "project", "add", "demo", "--data", data); code != 0 {
		t.Fatal(errb.String())
	}
	if code := run("", "server", "token", "--data", data, "--project", "demo", "--user", "lin", "--label", "agent-a"); code != 0 || !strings.HasPrefix(out.String(), "ael_") {
		t.Fatalf("token: %s %s", out.String(), errb.String())
	}
	if code := run("short\n", "server", "user", "add", "lin", "--data", data); code == 0 {
		t.Fatal("short password must be refused")
	}
	if code := run("", "server", "backup", "--data", data, "--out", filepath.Join(t.TempDir(), "b")); code != 0 {
		t.Fatal(errb.String())
	}
	if code := run("", "server", "start"); code == 0 || !strings.Contains(errb.String(), "AEL_DATA_DIR") {
		t.Fatal("start without data dir must fail")
	}
	if code := run("", "nope"); code != 2 {
		t.Fatal("unknown command exit code")
	}
}

func TestContextBudget(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	big := strings.Repeat("长", 3000)
	w.write(".ael/specs/global.md", "# 全局\n\n"+big)
	w.write(".ael/specs/web.md", "---\npaths: [web]\n---\n# Web\n\n"+big)
	w.write(".ael/specs/forms.md", "---\nsummary: 表单的规则\npaths: [web/src/forms]\n---\n# 表单\n\n"+big)
	var out struct {
		Specs  []kb.Doc `json:"specs"`
		Listed []kb.Doc `json:"specs_listed"`
	}
	w.okJSON("dev", &out, "context", "--paths", "web/src/forms/Login.vue", "--budget", "7000")
	if len(out.Specs) != 2 || out.Specs[0].ID != "spec/forms" || out.Specs[1].ID != "spec/web" || len(out.Listed) != 1 || out.Listed[0].ID != "spec/global" {
		t.Fatalf("closest specs first within budget: %+v / %+v", ids(out.Specs), ids(out.Listed))
	}
	text := w.ok("dev", "context", "--paths", "web/src/forms/Login.vue", "--budget", "4000")
	if !strings.Contains(text, "全文 1 条") || !strings.Contains(text, "web.md") || len(text) > 15000 { // guidance (~3.7 KB) plus one spec within the budget
		t.Fatalf("listed specs only show title and path (%d bytes)", len(text))
	}
}

func ids(docs []kb.Doc) []string {
	out := []string{}
	for _, d := range docs {
		out = append(out, d.ID)
	}
	return out
}

func TestMigrateLinkParents(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	b := w.h.Board("demo")
	lin := task.Actor{Name: "lin", Kind: task.Human}
	for _, ref := range []string{"v2:epic", "v2:part-a", "v2:part-b", "v2:alone"} {
		status := task.Done
		if ref == "v2:epic" || ref == "v2:part-b" {
			status = task.Ready
		}
		if _, _, err := b.Import(task.Imported{Definition: task.Definition{Title: ref, Ref: ref}, Status: status}, lin); err != nil {
			t.Fatal(err)
		}
	}
	item := func(id, parent string) string {
		return `{"task":{"definition":{"id":"` + id + `","title":"` + id + `","parent":"` + parent + `"},"status":"open"}}`
	}
	w.write("export.json", `{"server":"x","project":"p","items":[`+item("epic", "")+`,`+item("part-a", "epic")+`,`+item("part-b", "epic")+`,`+item("alone", "gone")+`]}`)
	export := filepath.Join(w.repo, "export.json")

	if out := w.ok("person", "migrate", "v2", "link-parents", "--tasks", export); !strings.Contains(out, "待建立 2 条") {
		t.Fatalf("dry run: %s", out)
	}
	if p, _ := b.Get("T-1"); p.Children != nil {
		t.Fatal("dry run must not change anything")
	}
	if _, errs, code := w.run("dev", "", "migrate", "v2", "link-parents", "--tasks", export, "--apply"); code == 0 || !strings.Contains(errs, "FORBIDDEN") {
		t.Fatalf("agents cannot restructure: %s", errs)
	}
	w.ok("person", "migrate", "v2", "link-parents", "--tasks", export, "--apply")
	if p, _ := b.Get("T-1"); p.Children == nil || p.Children.Total != 2 || p.Children.Open != 1 || p.Status != task.Ready {
		t.Fatalf("parent: %+v", p)
	}
	if out := w.ok("person", "migrate", "v2", "link-parents", "--tasks", export); !strings.Contains(out, "已存在 2 条") {
		t.Fatalf("re-run: %s", out)
	}
}

// TestPMRails drives the pieces a dispatcher and a remote verifier rely on:
// dependencies, a verification place, the dispatch overview and checks
// reported from a script's JSON.
func TestPMRails(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	w.write(kb.DirectionFile, testDirection)
	w.ok("dev", "sync")

	var api, page task.Task
	w.okJSON("dev", &api, "task", "create", "--title", "聊天接口", "--direction", "F1", "--verify-on", "mac")
	w.okJSON("dev", &page, "task", "create", "--title", "聊天页面", "--direction", "F1", "--depends", api.ID, "--priority", "9")
	if page.DependsOn[0] != api.ID || api.VerifyOn != "mac" {
		t.Fatalf("created: %+v %+v", api, page)
	}

	var got task.Task
	w.okJSON("dev", &got, "task", "next", "--role", "dev", "--take")
	if got.ID != api.ID {
		t.Fatalf("the page waits for the interface: %+v", got)
	}
	_, errs, code := w.run("dev", "", "task", "done", api.ID, "--summary", "接口好了")
	if code == 0 || !strings.Contains(errs, "commit is required") {
		t.Fatalf("done without a commit: %d %s", code, errs)
	}
	w.ok("dev", "task", "done", api.ID, "--summary", "接口好了", "--commit", "abc123", "--branch", "ael/"+api.ID)

	if out := w.ok("verifier", "task", "next", "--role", "verify"); !strings.Contains(out, "没有可做的任务") {
		t.Fatalf("a verifier elsewhere does not get the mac task: %s", out)
	}
	dispatch := w.ok("dev", "task", "next", "--role", "dispatch")
	for _, want := range []string{"待验证 1 / 上限 5", "需在 mac 验证 1 个", "等依赖", page.ID} {
		if !strings.Contains(dispatch, want) {
			t.Fatalf("dispatch misses %q:\n%s", want, dispatch)
		}
	}

	w.okJSON("verifier", &got, "task", "next", "--role", "verify", "--on", "mac", "--take")
	if got.ID != api.ID || got.Branch != "ael/"+api.ID {
		t.Fatalf("mac verifier takes it: %+v", got)
	}
	w.write("report.json", `{"checks":[{"name":"L01 初始化","result":"pass"},{"name":"L02 回复","result":"fail","detail":"超时"}],"uncovered":["真机"],"evidence":["run/L02.json"]}`)
	_, errs, code = w.run("verifier", "", "task", "pass", api.ID, "--checks-file", "report.json")
	if code == 0 || !strings.Contains(errs, "send the task back") {
		t.Fatalf("a failed check cannot pass: %s", errs)
	}
	w.ok("verifier", "task", "back", api.ID, "--reason", "L02 超时", "--checks-file", "report.json", "--check", "skip|L03 动态|模型没起")
	show := w.ok("dev", "task", "show", api.ID)
	for _, want := range []string{"验证结果：退回", "[失败] L02 回复：超时", "[跳过] L03 动态", "[未验证] 真机", "证据：run/L02.json", "分支：ael/" + api.ID} {
		if !strings.Contains(show, want) {
			t.Fatalf("show misses %q:\n%s", want, show)
		}
	}
	if out := w.ok("dev", "task", "next", "--role", "dispatch"); !strings.Contains(out, "L02 超时") {
		t.Fatalf("dispatch shows the rework reason:\n%s", out)
	}
}
