package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ael/internal/kb"
	"ael/internal/migrate"
)

func spec(p string, paths []string, size int) kb.Doc {
	return kb.Doc{Meta: kb.Meta{ID: "spec/" + p, Title: p, Kind: kb.KindSpec, Paths: paths}, Path: kb.SpecsDir + "/" + p + ".md", Body: strings.Repeat("x", size)}
}

func rankIDs(rs []rankedSpec) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.ID)
	}
	return out
}

// Many migrated specs share one broad scope. The spec that names the touched
// file must outrank short unrelated ones, and when it is too long to include
// it is required reading instead of a line among dozens.
func TestFitSpecsIdenticalScopes(t *testing.T) {
	broad := []string{"apps/core-go", "infra"}
	specs := []kb.Doc{
		spec("backend/directory-structure", broad, 500),
		spec("backend/owner-promise", broad, 600),
		spec("backend/fluctlight-autonomy-contract", broad, 48000),
		spec("backend/workflow-contract", broad, 58000),
		spec("global", nil, 100),
	}
	fit := fitSpecs(specs, []string{"apps/core-go/internal/core/autonomy.go"}, 2000)
	if got := rankIDs(fit.Full); strings.Join(got, ",") != "spec/backend/directory-structure,spec/backend/owner-promise,spec/global" {
		t.Fatalf("full: %v", got)
	}
	if got := rankIDs(fit.MustRead); len(got) != 1 || got[0] != "spec/backend/fluctlight-autonomy-contract" {
		t.Fatalf("must read: %v", got)
	}
	if got := rankIDs(fit.Listed); len(got) != 1 || got[0] != "spec/backend/workflow-contract" {
		t.Fatalf("listed: %v", got)
	}
	if r := fit.MustRead[0].reason; r != "apps/core-go 覆盖 apps/core-go/internal/core/autonomy.go" {
		t.Fatalf("reason: %q", r)
	}
	if r := fit.Full[2].reason; r != "全局规范" {
		t.Fatalf("global reason: %q", r)
	}
}

func TestFitSpecsCloseness(t *testing.T) {
	specs := []kb.Doc{
		spec("web", []string{"web"}, 10),
		spec("login", []string{"web/src/forms/Login.vue"}, 10),
		spec("forms", []string{"web/src/forms"}, 10),
		spec("focused", []string{"web/src"}, 10),
		spec("wide", []string{"web/src", "infra", "docs"}, 10),
		spec("inside", []string{"web/src/forms/Login.vue"}, 10),
	}
	specs[5].Paths = []string{"web/src/forms/parts"}
	fit := fitSpecs(specs, []string{"web/src/forms"}, 1000)
	want := "spec/forms,spec/login,spec/focused,spec/inside,spec/wide,spec/web" // equal distance keeps input order
	if got := strings.Join(rankIDs(fit.Full), ","); got != want {
		t.Fatalf("order\n got %s\nwant %s", got, want)
	}
	if r := fit.Full[0].reason; r != "精确命中 web/src/forms" {
		t.Fatalf("exact: %q", r)
	}
	if r := fit.Full[3].reason; r != "web/src/forms/parts 在 web/src/forms 之内" {
		t.Fatalf("inside: %q", r)
	}
}

func TestFitSpecsGlob(t *testing.T) {
	specs := []kb.Doc{
		spec("dir", []string{"core"}, 10),
		spec("glob", []string{"core/wake*"}, 10),
		spec("exact", []string{"core/wakeup.go"}, 10),
	}
	fit := fitSpecs(specs, []string{"core/wakeup.go"}, 1000)
	if got := strings.Join(rankIDs(fit.Full), ","); got != "spec/exact,spec/glob,spec/dir" {
		t.Fatalf("exact, then glob, then directory: %s", got)
	}
	if r := fit.Full[1].reason; r != "core/wake* 匹配 core/wakeup.go" {
		t.Fatalf("glob reason: %q", r)
	}
}

// When nothing fits, the closest spec is still named as required reading.
func TestFitSpecsNothingFits(t *testing.T) {
	fit := fitSpecs([]kb.Doc{spec("a", []string{"web"}, 900), spec("b", []string{"web/src"}, 900), spec("g", nil, 900)}, []string{"web/src/x.vue"}, 100)
	if len(fit.Full) != 0 || len(fit.MustRead) != 1 || fit.MustRead[0].ID != "spec/b" || len(fit.Listed) != 2 {
		t.Fatalf("%v / %v / %v", rankIDs(fit.Full), rankIDs(fit.MustRead), rankIDs(fit.Listed))
	}
}

func TestContextMustReadAndSpec(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	big := strings.Repeat("长", 3000)
	w.write(".ael/specs/backend/tiny.md", "---\npaths: [apps/core]\n---\n# 目录结构\n\n短规则")
	w.write(".ael/specs/backend/autonomy-contract.md", "---\nsummary: 自主行为的契约\npaths: [apps/core]\n---\n# 自主契约\n\n"+big+"自主规则末尾")
	text := w.ok("dev", "context", "--paths", "apps/core/internal/autonomy.go", "--budget", "1000")
	for _, want := range []string{"全文 1 条", "命中：apps/core 覆盖 apps/core/internal/autonomy.go", "## 开工前必读（1 条", "自主契约（.ael/specs/backend/autonomy-contract.md）[apps/core 覆盖", "ael context --spec .ael/specs/backend/autonomy-contract.md"} {
		if !strings.Contains(text, want) {
			t.Fatalf("context misses %q:\n%s", want, text)
		}
	}
	var out struct {
		MustRead []string          `json:"specs_must_read"`
		Match    map[string]string `json:"spec_match"`
		Listed   []kb.Doc          `json:"specs_listed"`
	}
	w.okJSON("dev", &out, "context", "--paths", "apps/core/internal/autonomy.go", "--budget", "1000")
	if len(out.MustRead) != 1 || len(out.Listed) != 1 || out.Match[".ael/specs/backend/tiny.md"] == "" {
		t.Fatalf("json: %+v", out)
	}
	for _, name := range []string{".ael/specs/backend/autonomy-contract.md", "backend/autonomy-contract", "spec/backend/autonomy-contract"} {
		if got := w.ok("dev", "context", "--spec", name); !strings.Contains(got, "自主规则末尾") || strings.Contains(got, "AEL 工作规则") {
			t.Fatalf("--spec %s:\n%.300s", name, got)
		}
	}
	if _, errOut, code := w.run("dev", "", "context", "--spec", "backend/nope"); code == 0 || !strings.Contains(errOut, "找不到规范") {
		t.Fatalf("unknown spec: %d %s", code, errOut)
	}
}

func TestSpecLintAndPropose(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	w.write("core/autonomy.go", "package core\n")
	w.write(".ael/specs/ok.md", "---\nsummary: 好的\npaths: [core]\n---\n# 好\n\n规则。\n")
	w.write(".ael/specs/bad.md", "---\nsummary: 坏的\npaths: [core/autonomy]\n---\n# 坏\n\n见 [旧](legacy-0123456789ab.md)。\n")

	out, _, code := w.run("dev", "", "spec", "lint")
	if code == 0 || !strings.Contains(out, "PATH_MISSING") || !strings.Contains(out, "core/autonomy*") || !strings.Contains(out, "LINK_BROKEN") || strings.Contains(out, "ok.md") {
		t.Fatalf("lint (%d):\n%s", code, out)
	}
	if out := w.ok("dev", "spec", "lint", ".ael/specs/ok.md"); !strings.Contains(out, "0 个错误") {
		t.Fatalf("lint one file:\n%s", out)
	}
	if ctx := w.ok("dev", "context", "--paths", "core"); !strings.Contains(ctx, "规范检查：2 个错误") {
		t.Fatalf("sync summary missing:\n%s", ctx)
	}

	_, errOut, code := w.run("dev", "", "spec", "propose", ".ael/specs/bad.md", "--title", "补规则")
	if code == 0 || !strings.Contains(errOut, "2 个规范检查错误") {
		t.Fatalf("propose must refuse errors (%d): %s", code, errOut)
	}
	var p struct {
		Reason string `json:"reason"`
	}
	w.okJSON("dev", &p, "spec", "propose", ".ael/specs/bad.md", "--title", "补规则", "--reason", "代码马上就有", "--force")
	if !strings.HasPrefix(p.Reason, "代码马上就有\n\n规范检查：") || !strings.Contains(p.Reason, "[error] PATH_MISSING") {
		t.Fatalf("findings go to the reviewer: %q", p.Reason)
	}
}

func TestMigrateRelink(t *testing.T) {
	w := newWorld(t)
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	w.write(".ael/specs/index.md", "---\nsummary: 索引\n---\n# 索引\n\n- [A](legacy-aaaaaaaaaaaa.md)\n- [根](../../../README.md)\n")
	w.write(".ael/specs/backend/a.md", "---\nsummary: A\n---\n# A\n\n回到 [索引](../index.md)。\n")
	w.write("README.md", "hi\n")
	plan := migrate.Plan{Root: w.repo, Knowledge: []migrate.KnowledgeItem{
		{From: ".ael/knowledge/spec/legacy-index.md", Action: migrate.ActWrite, To: ".ael/specs/index.md"},
		{From: ".ael/knowledge/spec/legacy-aaaaaaaaaaaa.md", Action: migrate.ActWrite, To: ".ael/specs/backend/a.md"},
		{From: ".ael/knowledge/research/legacy-r.md", Action: migrate.ActSkip},
	}}
	raw, _ := json.Marshal(plan)
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := w.ok("person", "migrate", "v2", "relink", "--plan", file)
	for _, want := range []string{".ael/specs/index.md（2 处）", "legacy-aaaaaaaaaaaa.md → backend/a.md", "../../../README.md → ../../README.md", "1 个文件、2 处链接需要改写（未提交）"} {
		if !strings.Contains(out, want) {
			t.Fatalf("dry run misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "backend/a.md（") {
		t.Fatalf("a link already right is left alone:\n%s", out)
	}
	w.ok("person", "migrate", "v2", "relink", "--plan", file, "--apply")
	w.ok("person", "sync")
	got, _ := os.ReadFile(filepath.Join(w.repo, ".ael/specs/index.md"))
	if !strings.Contains(string(got), "- [A](backend/a.md)\n- [根](../../README.md)") {
		t.Fatalf("relinked file:\n%s", got)
	}
	if out := w.ok("person", "migrate", "v2", "relink", "--plan", file); !strings.Contains(out, "没有需要改写的链接") {
		t.Fatalf("second run: %s", out)
	}
}

func TestContextNotices(t *testing.T) {
	w := newWorld(t)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", w.repo, "-c", "user.name=t", "-c", "user.email=t@example.org"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	w.ok("", "init", "--server", w.serverURL, "--project", "demo")
	ctx := w.ok("dev", "context")
	if !strings.Contains(ctx, "注意：方向还是模板") {
		t.Fatalf("template direction notice missing:\n%s", ctx)
	}
	if !strings.Contains(ctx, "个知识文件有未提交的改动：.ael/direction.md") {
		t.Fatalf("uncommitted reminder missing:\n%s", ctx)
	}
	if in := w.ok("person", "inbox"); !strings.Contains(in, "注意：方向还是模板") {
		t.Fatalf("inbox notice missing:\n%s", in)
	}
	w.write(kb.DirectionFile, testDirection)
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	ctx = w.ok("dev", "context")
	if strings.Contains(ctx, "注意：") || strings.Contains(ctx, "未提交的改动") {
		t.Fatalf("no notices once filled and committed:\n%s", ctx)
	}
}
