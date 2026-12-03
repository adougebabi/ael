package migrate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

func put(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func v2Knowledge(meta map[string]any, body string) string {
	b, _ := json.Marshal(meta)
	return "---\n" + string(b) + "\n---\n" + body + "\n"
}

// fixture builds a small v2 project shaped like a real one.
func fixture(t *testing.T) string {
	root := t.TempDir()
	put(t, root, ".ael/project.yaml", `{"schema":1,"mode":"active"}`)
	put(t, root, ".ael/knowledge/spec/legacy-a.md", v2Knowledge(map[string]any{"id": "legacy-a", "title": "studio-contract.md", "kind": "spec", "status": "current", "paths": []string{"apps/core-go"}, "source": ".trellis/spec/backend/studio-contract.md#sha256=x", "critical": false, "tasks": nil, "path": "", "hash": "", "body": "", "reason": ""}, "# Studio 契约\n\n只用正式接口。"))
	put(t, root, ".ael/knowledge/spec/legacy-b.md", v2Knowledge(map[string]any{"id": "lac-project-entry", "title": "Project entry", "kind": "spec", "status": "current", "paths": []string{"apps"}, "source": "AGENTS.md; CONTEXT.md; reviewed migration proposal", "critical": true}, "# 项目入口\n\n全局规则，见 [Studio](legacy-a.md#接口)、[调研](../research/legacy-e.md)、[入口](../../../AGENTS.md)。"))
	put(t, root, ".ael/knowledge/spec/legacy-c.md", v2Knowledge(map[string]any{"id": "legacy-c", "title": "dup.md", "kind": "spec", "status": "conflict", "source": ".trellis/spec/backend/dup.md#sha256=y"}, "# 冲突规范"))
	put(t, root, ".ael/knowledge/decision/legacy-d.md", v2Knowledge(map[string]any{"id": "legacy-d", "title": "0001-shared-world.md", "kind": "decision", "status": "current", "source": "docs/adr/0001-shared-world.md#sha256=z", "occurred_at": "2026-10-30T00:00:00Z"}, "# 共享世界\n\n决定。"))
	put(t, root, ".ael/knowledge/research/legacy-e.md", v2Knowledge(map[string]any{"id": "legacy-e", "title": "notes.md", "kind": "research", "status": "historical"}, "调研"))
	put(t, root, ".ael/knowledge-sources.json", `{"schema":1,"sources":[{"path":"README.md","action":"historical","record":{"kind":"reference","status":"historical"}}]}`)
	put(t, root, ".ael/records/t-exec.json", `{"id":"t-exec","status":"open","current_step":"execute","created":"2026-11-01T00:00:00Z"}`)
	put(t, root, ".ael/work-items/t-exec.md", "---\n"+`{"id":"t-exec","title":"修登录","original_request":"登录失败要提示","acceptance":["提示可见"],"scope":["登录页"],"priority":2,"ui":true}`+"\n---\n")
	put(t, root, ".ael/records/t-def.json", `{"id":"t-def","status":"open","current_step":"define","created":"2026-11-02T00:00:00Z"}`)
	put(t, root, ".ael/work-items/t-def.md", "---\n"+`{"id":"t-def","title":"想法","parent":"t-exec"}`+"\n---\n")
	put(t, root, ".ael/records/t-done.json", `{"id":"t-done","status":"completed","current_step":"verify","result":"merged","created":"2026-10-01T00:00:00Z","completed":"2026-10-05T00:00:00Z"}`)
	put(t, root, ".ael/work-items/t-done.md", "---\n"+`{"id":"t-done","title":"旧活"}`+"\n---\n")
	put(t, root, ".ael/records/t-ver.json", `{"id":"t-ver","status":"open","current_step":"verify","failure":"测试挂了","created":"2026-11-03T00:00:00Z"}`)
	put(t, root, ".ael/work-items/t-ver.md", "---\n"+`{"id":"t-ver","title":"待验"}`+"\n---\n")
	put(t, root, ".ael/bin/linux-arm64/ael", "binary")
	put(t, root, ".ael/clone-runtime/abc/ael", "binary")
	put(t, root, ".ael/toolchain.lock", "{}")
	put(t, root, "ael", "#!/bin/sh\nexec .ael/bin/x\n")
	put(t, root, ".agents/skills/ael-work/SKILL.md", "v2")
	put(t, root, ".claude/skills/ael-work/SKILL.md", "v2")
	put(t, root, ".claude/skills/other/SKILL.md", "keep me")
	put(t, root, "AGENTS.md", "# 说明\n\n<!-- AEL:BEGIN -->\nv2\n<!-- AEL:END -->\n")
	return root
}

func TestPlan(t *testing.T) {
	root := fixture(t)
	tasks, err := LoadLocalTasks(root)
	if err != nil || len(tasks) != 4 {
		t.Fatalf("tasks: %v %v", tasks, err)
	}
	p, err := MakePlan(root, tasks, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	byFrom := map[string]KnowledgeItem{}
	for _, k := range p.Knowledge {
		byFrom[k.From] = k
	}
	a := byFrom[".ael/knowledge/spec/legacy-a.md"]
	if a.Action != ActWrite || a.To != ".ael/specs/backend/studio-contract.md" {
		t.Fatalf("trellis spec keeps its place: %+v", a)
	}
	doc, err := kb.Parse(a.To, []byte(a.Content))
	if err != nil || doc.Title != "Studio 契约" || doc.Paths[0] != "apps/core-go" || strings.Contains(a.Content, "legacy") || strings.Contains(a.Content, "critical") {
		t.Fatalf("converted spec: %+v %v\n%s", doc, err, a.Content)
	}
	b := byFrom[".ael/knowledge/spec/legacy-b.md"]
	if doc, _ := kb.Parse(b.To, []byte(b.Content)); b.To != ".ael/specs/lac-project-entry.md" || len(doc.Paths) != 0 {
		t.Fatalf("critical spec applies everywhere: %+v", b)
	}
	if want := "见 [Studio](backend/studio-contract.md#接口)、调研、[入口](../../AGENTS.md)。"; !strings.Contains(b.Content, want) || !strings.Contains(b.Reason, "改写 3 处链接") {
		t.Fatalf("links follow the move:\n%s\n%s", b.Content, b.Reason)
	}
	if c := byFrom[".ael/knowledge/spec/legacy-c.md"]; c.Action != ActPropose {
		t.Fatalf("conflict goes to the inbox: %+v", c)
	}
	d := byFrom[".ael/knowledge/decision/legacy-d.md"]
	if doc, _ := kb.Parse(d.To, []byte(d.Content)); d.To != ".ael/decisions/2026-10-30-0001-shared-world.md" || doc.Status != kb.StatusAccepted || doc.Date != "2026-10-30" {
		t.Fatalf("decision: %+v", d)
	}
	if e := byFrom[".ael/knowledge/research/legacy-e.md"]; e.Action != ActSkip {
		t.Fatalf("research is skipped: %+v", e)
	}

	st := map[string]TaskItem{}
	for _, ti := range p.Tasks {
		st[ti.V2ID] = ti
	}
	if x := st["t-exec"]; x.Status != task.Ready || !x.Import.HumanVerify || !strings.Contains(x.Import.Goal, "登录失败要提示") || !strings.Contains(x.Import.Goal, "范围：登录页") || x.Import.Ref != "v2:t-exec" {
		t.Fatalf("executing task: %+v", x)
	}
	if x := st["t-def"]; x.Status != task.Draft || x.V2Parent != "t-exec" || strings.Contains(x.Import.Goal, "父任务") {
		t.Fatalf("defining task: %+v", x)
	}
	if x := st["t-done"]; x.Status != task.Done || x.Import.Summary != "merged" || x.Import.DoneAt == nil {
		t.Fatalf("done task: %+v", x)
	}
	if x := st["t-ver"]; x.Status != task.Verifying || !strings.Contains(x.Import.Goal, "测试挂了") {
		t.Fatalf("verifying task: %+v", x)
	}

	removed := []string{}
	for _, r := range p.Remove {
		removed = append(removed, r.Path)
	}
	got := strings.Join(removed, ",")
	for _, want := range []string{".ael/bin", ".ael/clone-runtime", ".ael/knowledge", ".ael/records", "ael", ".agents/skills/ael-work", ".claude/skills/ael-work"} {
		if !strings.Contains(","+got+",", ","+want+",") {
			t.Errorf("missing removal %s in %s", want, got)
		}
	}
	if strings.Contains(got, "other") {
		t.Error("unrelated skills must stay")
	}
	if len(p.Entries) != 1 || p.Entries[0] != "AGENTS.md" || len(p.External) != 1 {
		t.Fatalf("entries/external: %+v %+v", p.Entries, p.External)
	}
	md := p.Markdown()
	for _, want := range []string{p.Digest, "studio-contract.md", "进收件箱", "修登录", "删除"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown misses %q", want)
		}
	}
}

type fakeTarget struct {
	tasks     map[string]task.Imported
	proposals []string
	parents   map[string]string
	fail      bool
}

func (f *fakeTarget) SetParent(id, parent string) error {
	if f.parents == nil {
		f.parents = map[string]string{}
	}
	f.parents[id] = parent
	return nil
}

func (f *fakeTarget) ImportTask(in task.Imported) (string, bool, error) {
	if _, ok := f.tasks[in.Ref]; ok {
		return in.Ref, false, nil
	}
	f.tasks[in.Ref] = in
	return in.Ref, true, nil
}

func (f *fakeTarget) ProposeForReview(path, _, title, _ string) (string, error) {
	for _, p := range f.proposals {
		if p == path+title {
			return "P", nil
		}
	}
	f.proposals = append(f.proposals, path+title)
	return "P", nil
}

func TestApply(t *testing.T) {
	root := fixture(t)
	tasks, _ := LoadLocalTasks(root)
	p, err := MakePlan(root, tasks, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	entry := func(path string) error {
		b, _ := os.ReadFile(path)
		return os.WriteFile(path, []byte(strings.Replace(string(b), "v2", "v3", 1)), 0o644)
	}
	target := &fakeTarget{tasks: map[string]task.Imported{}}

	if _, err := Apply(p, p.Digest, target, entry); err == nil || !strings.Contains(err.Error(), "ael init") {
		t.Fatalf("needs a v3 connection first: %v", err)
	}
	put(t, root, ".ael/project.json", `{"server":"http://x","project":"demo"}`)
	if _, err := Apply(p, "wrong", target, entry); err == nil {
		t.Fatal("wrong digest must be refused")
	}
	tampered := *p
	tampered.Remove = append(tampered.Remove, Removal{Path: "src"})
	if _, err := Apply(&tampered, p.Digest, target, entry); err == nil {
		t.Fatal("a modified plan must be refused")
	}

	res, err := Apply(p, p.Digest, target, entry)
	if err != nil {
		t.Fatal(err)
	}
	if res.TasksCreated != 4 || len(res.Written) != 3 || len(res.Proposed) != 1 {
		t.Fatalf("result: %+v", res)
	}
	if res.TasksLinked != 1 || target.parents["v2:t-def"] != "v2:t-exec" || strings.Contains(target.tasks["v2:t-def"].Goal, "父任务") {
		t.Fatalf("hierarchy: %+v %+v", res, target.parents)
	}
	base, err := kb.Load(root)
	if err != nil || len(base.Issues) != 0 || len(base.Docs) != 3 {
		t.Fatalf("v3 knowledge: %+v %v", base, err)
	}
	for _, gone := range []string{".ael/bin", ".ael/knowledge", ".ael/records", "ael", ".claude/skills/ael-work"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s should be removed", gone)
		}
	}
	for _, kept := range []string{".ael/project.json", ".claude/skills/other/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s must stay", kept)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); !strings.Contains(string(b), "v3") {
		t.Fatalf("entry: %s", b)
	}

	// Running again is harmless.
	res, err = Apply(p, p.Digest, target, entry)
	if err != nil || res.TasksCreated != 0 || res.TasksExisting != 4 || len(res.Written) != 0 || len(target.proposals) != 1 {
		t.Fatalf("re-run: %+v %v", res, err)
	}
}

func TestApplyRefusesChangedSource(t *testing.T) {
	root := fixture(t)
	p, _ := MakePlan(root, nil, "test", time.Now())
	put(t, root, ".ael/project.json", `{}`)
	put(t, root, ".ael/knowledge/spec/legacy-a.md", "---\n{}\n---\nchanged")
	if _, err := Apply(p, p.Digest, &fakeTarget{tasks: map[string]task.Imported{}}, func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "changed after the plan") {
		t.Fatalf("changed source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".ael/bin")); err != nil {
		t.Fatal("nothing may be removed when apply refuses")
	}
}

func TestExportFormat(t *testing.T) {
	ex := Export{Server: "http://v2", Project: "p", Items: []json.RawMessage{
		json.RawMessage(`{"board":"confirmation","blocking_reasons":[],"task":{"definition":{"id":"a","title":"等确认"},"status":"open","current_step":"verify"}}`),
		json.RawMessage(`{"board":"pending","blocking_reasons":["依赖 b"],"task":{"definition":{"id":"c","title":"阻塞"},"status":"open","current_step":"execute"}}`),
		json.RawMessage(`{"board":"active","task":{"definition":{"id":"a","title":"重复"},"status":"open"}}`),
		json.RawMessage(`{"board":"pending","blocking_reasons":[],"task":{"definition":{"id":"d","title":"排队","acceptance":["能用"]},"status":"open","current_step":"define"}}`),
		json.RawMessage(`{"board":"pending","blocking_reasons":[],"task":{"definition":{"id":"e","title":"待验"},"status":"open","current_step":"verify"}}`),
	}}
	raw, _ := json.Marshal(ex)
	path := filepath.Join(t.TempDir(), "export.json")
	os.WriteFile(path, raw, 0o600)
	tasks, _, err := LoadExport(path)
	if err != nil || len(tasks) != 4 {
		t.Fatalf("export: %+v %v", tasks, err)
	}
	p := &Plan{}
	p.planTasks(tasks)
	if p.Tasks[0].Status != task.Draft || !strings.Contains(p.Tasks[0].Import.DraftReason, "人工确认") {
		t.Fatalf("confirmation board: %+v", p.Tasks[0])
	}
	if p.Tasks[1].Status != task.Draft || !strings.Contains(p.Tasks[1].Import.DraftReason, "依赖 b") {
		t.Fatalf("pending board: %+v", p.Tasks[1])
	}
	if p.Tasks[2].Status != task.Ready || p.Tasks[3].Status != task.Verifying {
		t.Fatalf("queued, unblocked tasks follow their step: %+v %+v", p.Tasks[2], p.Tasks[3])
	}
}
