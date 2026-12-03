package kb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func codes(issues []Issue) []string {
	out := []string{}
	for _, i := range issues {
		out = append(out, i.Code)
	}
	return out
}

func TestLoadEmptyProject(t *testing.T) {
	b, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if b.Direction != nil || len(b.Docs) != 0 || len(b.Issues) != 0 {
		t.Fatalf("expected empty base, got %+v", b)
	}
}

func TestDefaultsFromLocation(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".ael/specs/web/forms.md", "# 表单规范\n\n提交按钮在请求中禁用。")
	write(t, root, ".ael/decisions/2026-12-01-store-tasks-on-server.md", "---\nsummary: 任务放 Server\n---\n# 任务存储\n\n正文")
	write(t, root, ".ael/decisions/2026-12-02-drift.md", "---\nkind: correction\npaths: [internal/]\n---\n# 跑偏：扫盘")
	b, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Issues) != 0 {
		t.Fatalf("issues: %v", b.Issues)
	}
	spec, ok := b.Get("spec/web/forms")
	if !ok || spec.Kind != KindSpec || spec.Status != StatusCurrent || spec.Title != "表单规范" {
		t.Fatalf("spec defaults: %+v", spec)
	}
	dec, ok := b.Get("decision/2026-12-01-store-tasks-on-server")
	if !ok || dec.Kind != KindDecision || dec.Status != StatusAccepted || dec.Date != "2026-12-01" || dec.Summary != "任务放 Server" {
		t.Fatalf("decision defaults: %+v", dec)
	}
	cor, ok := b.Get("decision/2026-12-02-drift")
	if !ok || cor.Kind != KindCorrection || cor.Paths[0] != "internal" {
		t.Fatalf("correction: %+v", cor)
	}
}

func TestInvalidFilesAreReportedNotFatal(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".ael/specs/ok.md", "# ok")
	write(t, root, ".ael/specs/bad-status.md", "---\nstatus: accepted\n---\nx")
	write(t, root, ".ael/specs/bad-kind.md", "---\nkind: decision\n---\nx")
	write(t, root, ".ael/specs/open.md", "---\nid: x\nno end")
	write(t, root, ".ael/specs/unknown-field.md", "---\nowner: me\n---\nx")
	write(t, root, ".ael/decisions/half.md", "---\nstatus: superseded\n---\nx")
	b, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Docs) != 1 || b.Docs[0].ID != "spec/ok" {
		t.Fatalf("only the valid file should load: %+v", b.Docs)
	}
	got := strings.Join(codes(b.Issues), ",")
	for _, want := range []string{"INVALID_STATUS", "KIND_LOCATION_MISMATCH", "UNTERMINATED_FRONT_MATTER", "INVALID_FRONT_MATTER", "SUPERSESSION_STATUS"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

func TestSupersession(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".ael/specs/a.md", "---\nsuperseded_by: spec/b\n---\nold")
	write(t, root, ".ael/specs/b.md", "new")
	write(t, root, ".ael/specs/c.md", "---\nsuperseded_by: spec/missing\n---\nx")
	write(t, root, ".ael/specs/d.md", "---\nid: spec/d\nsuperseded_by: spec/e\n---\nx")
	write(t, root, ".ael/specs/e.md", "---\nid: spec/e\nsuperseded_by: spec/d\n---\nx")
	write(t, root, ".ael/specs/dup.md", "---\nid: spec/b\n---\nx")
	b, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := b.Get("spec/a")
	if a.Status != StatusSuperseded || a.Effective() {
		t.Fatalf("a should be superseded: %+v", a)
	}
	got := strings.Join(codes(b.Issues), ",")
	for _, want := range []string{"SUPERSEDED_BY_MISSING", "SUPERSESSION_CYCLE", "DUPLICATE_ID"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

func TestApplicable(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".ael/specs/global.md", "everywhere")
	write(t, root, ".ael/specs/web.md", "---\npaths: [web]\n---\nweb")
	write(t, root, ".ael/specs/web-src.md", "---\npaths: [./web/src/]\n---\nsrc")
	write(t, root, ".ael/specs/go.md", "---\npaths: [internal]\n---\ngo")
	write(t, root, ".ael/specs/old.md", "---\nsuperseded_by: spec/web\n---\nold")
	write(t, root, ".ael/decisions/2026-01-01-no.md", "---\nstatus: rejected\n---\nno")
	b, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(docs []Doc) string {
		out := []string{}
		for _, d := range docs {
			out = append(out, d.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(b.Applicable([]string{"web/src/App.vue"})); got != "spec/global,spec/web-src,spec/web" {
		t.Errorf("file in web/src: %s", got)
	}
	if got := ids(b.Applicable([]string{"web"})); got != "spec/global,spec/web-src,spec/web" {
		t.Errorf("work scoped to web: %s", got)
	}
	if got := ids(b.Applicable([]string{"internal/kb"})); got != "spec/global,spec/go" {
		t.Errorf("internal: %s", got)
	}
	if got := ids(b.Applicable(nil)); got != "spec/global,spec/go,spec/web-src,spec/web" {
		t.Errorf("no paths: %s", got)
	}
	if got := ids(b.Search("SRC")); got != "spec/web-src" {
		t.Errorf("search: %s", got)
	}
}

func TestOverlapsGlob(t *testing.T) {
	for _, c := range []struct {
		spec, work string
		want       bool
	}{
		{"core/wake*", "core/wakeup.go", true},
		{"core/wake*", "core", true},                // work on the directory sees the spec for some of its files
		{"core/wake*", "core/wake_test/x.go", true}, // a matching directory covers what is below it
		{"core/wake*", "core/autonomy.go", false},
		{"core/*.go", "core/sub/x.go", false},
		{"core/autonomy", "core/autonomy.go", false}, // plain names stay whole segments
		{"web/*/forms", "web/src/forms/Login.vue", true},
		{"[", "[", true}, // a malformed pattern still matches itself
	} {
		if got := Overlaps([]string{c.spec}, []string{c.work}); got != c.want {
			t.Errorf("Overlaps(%q, %q) = %v", c.spec, c.work, got)
		}
	}
}

func TestFormatRoundTrip(t *testing.T) {
	d, err := Parse(".ael/specs/x.md", []byte("---\ntitle: X\npaths: [a]\n---\n\n# X\n\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(".ael/specs/x.md", Format(d))
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != d.ID || again.Title != "X" || again.Body != d.Body || again.Paths[0] != "a" || again.Status != StatusCurrent {
		t.Fatalf("round trip: %+v vs %+v", again, d)
	}
}

func TestDirectionUnfilled(t *testing.T) {
	parse := func(body string) *Direction {
		d, err := Parse(DirectionFile, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		return ParseDirection(d)
	}
	for body, want := range map[string]bool{
		"# 方向\n\n## 目标\n- G1 （项目要达成的结果）\n## 近期重点\n- F1 (当前优先做的事)\n## 不做\n- N1 移动端\n": true,
		"# 方向\n\n## 不做\n- N1 移动端\n":               true, // only exclusions
		"# 方向\n\n## 近期重点\n- F1\n":                 true,
		"# 方向\n\n## 近期重点\n- F1 （占位）\n- F2 批量验证\n": false,
		"# 方向\n\n## 目标\n- G1 规范由人审阅（含决策）\n":       false,
	} {
		d := parse(body)
		if d.Unfilled() != want || (d.Notice() != "") != want {
			t.Errorf("Unfilled = %v, want %v for\n%s", d.Unfilled(), want, body)
		}
	}
	var none *Direction
	if !none.Unfilled() || !strings.Contains(none.Notice(), "还没有方向") {
		t.Error("missing direction")
	}
}

func TestDirection(t *testing.T) {
	root := t.TempDir()
	write(t, root, ".ael/direction.md", `# 方向

## 目标
- G1 规范由人审阅
  说明不是条目

## 近期重点
### F1：批量验证
- [ ] F2 方向报告
- 普通列表项不是条目

`+"```"+`
- F9 代码块里的不算
`+"```"+`

## 不做
- N1 远程多人协作
- F1 重复的编号只取第一次
`)
	b, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	d := b.Direction
	if d == nil || len(d.Items) != 4 {
		t.Fatalf("items: %+v", d)
	}
	want := []DirectionItem{
		{"G1", "规范由人审阅", "目标", false},
		{"F1", "批量验证", "近期重点", false},
		{"F2", "方向报告", "近期重点", false},
		{"N1", "远程多人协作", "不做", true},
	}
	for i, w := range want {
		if d.Items[i] != w {
			t.Errorf("item %d = %+v, want %+v", i, d.Items[i], w)
		}
	}
	if _, ok := d.Item("F9"); ok {
		t.Error("fenced item must be ignored")
	}
}

// AEL's own knowledge must always load cleanly.
func TestRepositoryKnowledge(t *testing.T) {
	b, err := Load("../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Issues) != 0 {
		t.Fatalf("issues in .ael: %v", b.Issues)
	}
	if b.Direction == nil || len(b.Direction.Items) == 0 {
		t.Fatal("direction anchor missing or has no items")
	}
	if len(b.Docs) == 0 {
		t.Fatal("no specs or decisions loaded")
	}
}
