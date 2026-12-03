package migrate

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"ael/internal/kb"
	"ael/internal/task"
)

// Knowledge actions.
const (
	ActWrite   = "write"   // becomes a file under .ael/specs or .ael/decisions
	ActPropose = "propose" // goes to the inbox for a person to settle
	ActSkip    = "skip"    // not carried over; stays in Git history
)

// KnowledgeItem maps one v2 knowledge file.
type KnowledgeItem struct {
	From    string `json:"from"`
	FromSum string `json:"from_hash"`
	V2ID    string `json:"v2_id"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Action  string `json:"action"`
	To      string `json:"to,omitempty"`
	Reason  string `json:"reason"`
	Content string `json:"content,omitempty"`
}

// TaskItem maps one v2 task.
type TaskItem struct {
	V2ID    string `json:"v2_id"`
	Title   string `json:"title"`
	V2State string `json:"v2_state"`
	// V2Parent is the v2 id of the larger task; apply links them after import.
	V2Parent string        `json:"v2_parent,omitempty"`
	Status   task.Status   `json:"status"`
	Note     string        `json:"note,omitempty"`
	Import   task.Imported `json:"import"`
}

// Removal is a v2 file or directory deleted on apply.
type Removal struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Why   string `json:"why"`
}

// Plan is everything apply will do, for a person to read first.
type Plan struct {
	Schema     int             `json:"schema"`
	Root       string          `json:"root"`
	Made       time.Time       `json:"made"`
	TaskSource string          `json:"task_source"`
	Knowledge  []KnowledgeItem `json:"knowledge"`
	External   []string        `json:"external_sources"`
	Tasks      []TaskItem      `json:"tasks"`
	Remove     []Removal       `json:"remove"`
	Entries    []string        `json:"entries"`
	Warnings   []string        `json:"warnings"`
	Digest     string          `json:"digest,omitempty"`
}

// Digest identifies the plan's content; apply runs only the reviewed plan.
func (p *Plan) digest() string {
	c := *p
	c.Digest = ""
	raw, _ := json.Marshal(c)
	return kb.Hash(raw)[:16]
}

type v2Meta struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Paths        []string `json:"paths"`
	Source       string   `json:"source"`
	SupersededBy string   `json:"superseded_by"`
	Critical     bool     `json:"critical"`
	Summary      string   `json:"summary"`
	OccurredAt   string   `json:"occurred_at"`
}

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

func slug(s string) string {
	s = strings.Trim(unsafeName.ReplaceAllString(strings.ToLower(strings.TrimSuffix(s, ".md")), "-"), "-.")
	if s == "" {
		s = "untitled"
	}
	return s
}

// target picks the v3 location for a v2 knowledge record.
func target(m v2Meta) string {
	src := strings.SplitN(m.Source, "#", 2)[0]
	dir := kb.SpecsDir
	if m.Kind == "decision" {
		dir = kb.DecisionsDir
	}
	switch {
	case m.Kind == "spec" && strings.HasPrefix(src, ".trellis/spec/") && strings.HasSuffix(src, ".md"):
		rest := strings.TrimPrefix(src, ".trellis/spec/")
		parts := strings.Split(rest, "/")
		for i := range parts {
			parts[i] = slug(parts[i])
		}
		return dir + "/" + strings.Join(parts, "/") + ".md"
	case strings.HasSuffix(src, ".md") && !strings.Contains(src, ";"):
		name := slug(path.Base(src))
		if m.Kind == "decision" && len(m.OccurredAt) >= 10 && !datePrefix.MatchString(name) {
			name = m.OccurredAt[:10] + "-" + name
		}
		return dir + "/" + name + ".md"
	}
	return dir + "/" + slug(strings.TrimPrefix(m.ID, "legacy-")) + ".md"
}

var datePrefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-`)

func cleanTitle(m v2Meta) string {
	t := strings.TrimSpace(m.Title)
	if t == "" || strings.HasSuffix(t, ".md") || t == path.Base(strings.SplitN(m.Source, "#", 2)[0]) {
		return "" // let the heading name it
	}
	return t
}

// MakePlan reads the v2 project at root and decides what happens to each part.
func MakePlan(root string, tasks []V2Task, taskSource string, now time.Time) (*Plan, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if !IsV2(root) {
		return nil, errNotV2
	}
	p := &Plan{Schema: 1, Root: root, Made: now.UTC(), TaskSource: taskSource, Knowledge: []KnowledgeItem{}, External: []string{}, Tasks: []TaskItem{}, Remove: []Removal{}, Entries: []string{}, Warnings: []string{}}
	if err := p.planKnowledge(root); err != nil {
		return nil, err
	}
	p.planTasks(tasks)
	if err := p.planRemovals(root); err != nil {
		return nil, err
	}
	for _, n := range []string{"AGENTS.md", "CLAUDE.md"} {
		if b, err := os.ReadFile(filepath.Join(root, n)); err == nil && strings.Contains(string(b), "<!-- AEL:BEGIN -->") {
			p.Entries = append(p.Entries, n)
		}
	}
	p.Digest = p.digest()
	return p, nil
}

func (p *Plan) planKnowledge(root string) error {
	fsys := os.DirFS(root)
	type rec struct {
		item KnowledgeItem
		meta v2Meta
		body string
	}
	var recs []*rec
	err := fs.WalkDir(fsys, ".ael/knowledge", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if name == ".ael/knowledge" && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(name, ".md") {
			return nil
		}
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		r := &rec{item: KnowledgeItem{From: name, FromSum: kb.Hash(raw)}}
		front, body, ok := splitFront(string(raw))
		if !ok || json.Unmarshal([]byte(front), &r.meta) != nil {
			r.item.Action, r.item.Reason = ActSkip, "front matter unreadable"
			p.Warnings = append(p.Warnings, name+": front matter unreadable, not migrated")
		}
		r.body = strings.TrimSpace(body)
		r.item.V2ID, r.item.Title, r.item.Kind, r.item.Status = r.meta.ID, r.meta.Title, r.meta.Kind, r.meta.Status
		recs = append(recs, r)
		return nil
	})
	if err != nil {
		return err
	}

	// First pass: decide actions and targets, so supersession can be mapped.
	newID := map[string]string{}
	taken := map[string]bool{}
	for _, r := range recs {
		if r.item.Action == ActSkip {
			continue
		}
		m := r.meta
		effective := m.Status == "current" || m.Status == "accepted"
		switch {
		case (m.Kind == "spec" || m.Kind == "decision") && effective:
			r.item.Action, r.item.Reason = ActWrite, "现行"+map[string]string{"spec": "规范", "decision": "决策"}[m.Kind]
		case m.Kind == "decision" && m.Status == "rejected":
			r.item.Action, r.item.Reason = ActWrite, "被否决的决策，保留取舍记录"
		case (m.Kind == "spec" || m.Kind == "decision") && (m.Status == "proposed" || m.Status == "conflict"):
			r.item.Action, r.item.Reason = ActPropose, "v2 中为 "+m.Status+"，进收件箱由人决定"
		case (m.Kind == "spec" || m.Kind == "decision") && m.Status == "superseded" && m.SupersededBy != "":
			r.item.Action, r.item.Reason = ActWrite, "已被取代，保留取代关系"
		default:
			r.item.Action, r.item.Reason = ActSkip, fmt.Sprintf("%s/%s 不属于约束后续编码的知识；原文保留在 Git 历史中", m.Kind, m.Status)
			continue
		}
		to := target(m)
		for i := 2; taken[to]; i++ {
			to = strings.TrimSuffix(target(m), ".md") + fmt.Sprintf("-%d.md", i)
		}
		taken[to] = true
		r.item.To = to
		if r.item.Action == ActWrite {
			newID[m.ID] = defaultID(to)
		}
	}
	moved := map[string]string{}
	for _, r := range recs {
		if r.item.To != "" {
			moved[r.item.From] = r.item.To
		}
	}
	// Second pass: render v3 files.
	for _, r := range recs {
		if r.item.To == "" {
			p.Knowledge = append(p.Knowledge, r.item)
			continue
		}
		m := r.meta
		body, notes := Relink(r.body, r.item.From, r.item.To, moved, nil)
		if len(notes) > 0 {
			r.item.Reason += fmt.Sprintf("；改写 %d 处链接", len(notes))
		}
		doc := kb.Doc{Meta: kb.Meta{Title: cleanTitle(m), Summary: m.Summary, Paths: m.Paths}, Body: body}
		if m.Critical {
			doc.Paths = nil // v2 critical knowledge applied everywhere
		}
		if m.Kind == "decision" {
			doc.Kind = kb.KindDecision
			if len(m.OccurredAt) >= 10 {
				doc.Date = m.OccurredAt[:10]
			}
		}
		switch m.Status {
		case "rejected":
			doc.Status = kb.StatusRejected
		case "superseded":
			if to, ok := newID[m.SupersededBy]; ok {
				doc.Status, doc.SupersededBy = kb.StatusSuperseded, to
			} else {
				r.item.Action, r.item.Reason, r.item.To = ActSkip, "取代它的 "+m.SupersededBy+" 没有迁移，旧版本不再保留", ""
				p.Knowledge = append(p.Knowledge, r.item)
				continue
			}
		}
		content := kb.Format(doc)
		if _, err := kb.Parse(r.item.To, content); err != nil {
			return fmt.Errorf("%s → %s: %w", r.item.From, r.item.To, err)
		}
		r.item.Content = string(content)
		p.Knowledge = append(p.Knowledge, r.item)
	}
	sort.Slice(p.Knowledge, func(i, j int) bool { return p.Knowledge[i].From < p.Knowledge[j].From })

	if raw, err := fs.ReadFile(fsys, ".ael/knowledge-sources.json"); err == nil {
		var idx struct {
			Sources []struct {
				Path   string `json:"path"`
				Action string `json:"action"`
				Record struct {
					Kind   string `json:"kind"`
					Status string `json:"status"`
				} `json:"record"`
			} `json:"sources"`
		}
		if json.Unmarshal(raw, &idx) == nil {
			for _, s := range idx.Sources {
				p.External = append(p.External, fmt.Sprintf("%s（v2：%s，%s/%s）", s.Path, s.Action, s.Record.Kind, s.Record.Status))
			}
		}
	}
	return nil
}

func defaultID(to string) string {
	rel := strings.TrimSuffix(to, ".md")
	if r, ok := strings.CutPrefix(rel, kb.SpecsDir+"/"); ok {
		return "spec/" + r
	}
	return "decision/" + strings.TrimPrefix(rel, kb.DecisionsDir+"/")
}

var stepText = map[string]string{"define": "定义", "analysis": "分析", "analyze": "分析", "execute": "开发", "verify": "验证", "deliver": "交付"}

func (p *Plan) planTasks(tasks []V2Task) {
	known := map[string]bool{}
	for _, t := range tasks {
		known[t.ID] = true
	}
	for _, t := range tasks {
		var goal []string
		if t.OriginalRequest != "" {
			goal = append(goal, t.OriginalRequest)
		}
		if len(t.Scope) > 0 {
			goal = append(goal, "范围："+strings.Join(t.Scope, "；"))
		}
		if len(t.NonGoals) > 0 {
			goal = append(goal, "不做："+strings.Join(t.NonGoals, "；"))
		}
		if t.Parent != "" && !known[t.Parent] {
			goal = append(goal, "v2 父任务："+t.Parent)
		}
		if t.FeedbackOf != "" {
			goal = append(goal, "v2 反馈自："+t.FeedbackOf)
		}
		title := t.Title
		if strings.TrimSpace(title) == "" {
			title = t.ID
		}
		in := task.Imported{
			Definition: task.Definition{Title: title, Goal: strings.Join(goal, "\n\n"), Acceptance: t.Acceptance, Priority: t.Priority, HumanVerify: t.UI || t.UX, Ref: "v2:" + t.ID},
			CreatedAt:  t.Created,
		}
		state := t.Status + "/" + t.Step
		if t.Board != "" {
			state += "（" + t.Board + "）"
		}
		item := TaskItem{V2ID: t.ID, Title: title, V2State: state}
		if t.Parent != "" && known[t.Parent] && t.Parent != t.ID {
			item.V2Parent = t.Parent
		}
		switch {
		case t.Status == "completed":
			in.Status, in.Summary, in.DoneAt = task.Done, t.Result, t.Completed
			item.Note = "历史完成，只保留标题、结果和完成时间"
		case t.Status == "cancelled":
			in.Status, in.Summary, in.DoneAt = task.Cancelled, t.Result, t.Completed
		case t.Paused:
			in.Status, in.DraftReason = task.Draft, "v2 中已暂缓"
		case t.Confirmation || t.Board == "confirmation":
			in.Status, in.DraftReason = task.Draft, "v2 中等待人工确认"
		case t.Board == "pending" && len(t.Blocking) > 0:
			in.Status, in.DraftReason = task.Draft, "v2 中被阻塞："+strings.Join(t.Blocking, "；")
		case t.Step == "execute":
			in.Status = task.Ready
			item.Note = "v2 中正在开发；领取关系不迁移，需重新领取"
		case t.Step == "verify" || t.Step == "deliver":
			in.Status = task.Verifying
			item.Note = "v2 中已开发完，进入验证队列"
		case len(t.Acceptance) > 0:
			in.Status = task.Ready
			item.Note = "v2 中尚未开始（" + stepText[t.Step] + "阶段），定义含验收条件"
		default:
			in.Status, in.DraftReason = task.Draft, "v2 中仍在"+stepText[t.Step]+"阶段且没有验收条件，请补充后确认"
		}
		if t.Failure != "" && in.Status != task.Done && in.Status != task.Cancelled {
			in.Goal += "\n\nv2 最近一次失败：" + t.Failure
		}
		item.Status = in.Status
		item.Import = in
		p.Tasks = append(p.Tasks, item)
	}
}

// keep lists what stays under .ael after migration.
var keep = map[string]bool{"project.json": true, "direction.md": true, "specs": true, "decisions": true}

func (p *Plan) planRemovals(root string) error {
	entries, err := os.ReadDir(filepath.Join(root, ".ael"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	why := map[string]string{
		"bin": "项目内携带的运行时", "clone-runtime": "项目内携带的运行时", "toolchain.lock": "运行时锁",
		"knowledge": "已转换到 specs/decisions", "knowledge-sources.json": "v2 外部资料索引",
		"records": "任务快照，已导入 Server", "work-items": "任务定义，已导入 Server", "outcomes": "任务结果，已导入 Server",
	}
	for _, e := range entries {
		if keep[e.Name()] {
			continue
		}
		rel := ".ael/" + e.Name()
		size, _ := dirSize(filepath.Join(root, ".ael", e.Name()))
		w := why[e.Name()]
		if w == "" {
			w = "v2 配置或运行资料"
		}
		p.Remove = append(p.Remove, Removal{Path: rel, Bytes: size, Why: w})
	}
	if raw, err := os.ReadFile(filepath.Join(root, "ael")); err == nil && strings.Contains(string(raw), ".ael/") && strings.HasPrefix(string(raw), "#!") {
		p.Remove = append(p.Remove, Removal{Path: "ael", Bytes: int64(len(raw)), Why: "v2 项目启动器；v3 使用机器上安装的 ael"})
	}
	for _, pattern := range []string{".agents/skills/ael-*", ".claude/skills/ael-*", ".codex/skills/ael-*"} {
		matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		for _, m := range matches {
			rel, _ := filepath.Rel(root, m)
			size, _ := dirSize(m)
			p.Remove = append(p.Remove, Removal{Path: filepath.ToSlash(rel), Bytes: size, Why: "v2 Skill；v3 规则由 Server 下发"})
		}
	}
	return nil
}

func dirSize(p string) (int64, error) {
	var n int64
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n, err
}

// Markdown renders the plan for a person to review.
func (p *Plan) Markdown() string {
	var b strings.Builder
	count := func(act string) int {
		n := 0
		for _, k := range p.Knowledge {
			if k.Action == act {
				n++
			}
		}
		return n
	}
	fmt.Fprintf(&b, "# AEL v2 → v3 迁移计划\n\n- 项目：`%s`\n- 生成时间：%s\n- 任务来源：%s\n- 计划摘要：`%s`（执行时需要提供）\n\n", p.Root, p.Made.Local().Format("2006-01-02 15:04"), p.TaskSource, p.Digest)
	if len(p.Warnings) > 0 {
		b.WriteString("## 需要注意\n\n")
		for _, w := range p.Warnings {
			fmt.Fprintf(&b, "- %s\n", w)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## 知识（%d 份 v2 文件）\n\n- 写入 `.ael/specs`、`.ael/decisions`：%d\n- 进收件箱由人决定：%d\n- 不迁移（保留在 Git 历史中）：%d\n\n", len(p.Knowledge), count(ActWrite), count(ActPropose), count(ActSkip))
	b.WriteString("| 动作 | v2 文件 | 类型/状态 | v3 位置 | 说明 |\n|---|---|---|---|---|\n")
	skipped := map[string]int{}
	for _, k := range p.Knowledge {
		if k.Action == ActSkip && !strings.Contains(k.Reason, "取代") && !strings.Contains(k.Reason, "unreadable") {
			skipped[k.Kind+"/"+k.Status]++
			continue
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s/%s | `%s` | %s |\n", map[string]string{ActWrite: "写入", ActPropose: "待审", ActSkip: "跳过"}[k.Action], k.From, k.Kind, k.Status, k.To, k.Reason)
	}
	for kind, n := range skipped {
		fmt.Fprintf(&b, "| 跳过 | %d 份 | %s | — | 不属于约束后续编码的知识；原文保留在 Git 历史中 |\n", n, kind)
	}
	if len(p.External) > 0 {
		fmt.Fprintf(&b, "\n### v2 外部资料索引（%d 项，v3 不再索引）\n\n这些文件留在仓库原处。需要作为规范的，请之后用 `ael spec propose` 迁入。\n\n", len(p.External))
		for _, e := range p.External {
			fmt.Fprintf(&b, "- %s\n", e)
		}
	}
	byStatus := map[task.Status]int{}
	for _, t := range p.Tasks {
		byStatus[t.Status]++
	}
	fmt.Fprintf(&b, "\n## 任务（%d 个）\n\n", len(p.Tasks))
	for _, s := range []task.Status{task.Ready, task.Verifying, task.Draft, task.Done, task.Cancelled} {
		if byStatus[s] > 0 {
			fmt.Fprintf(&b, "- %s：%d\n", s, byStatus[s])
		}
	}
	links, parents := 0, map[string]bool{}
	for _, t := range p.Tasks {
		if t.V2Parent != "" {
			links++
			parents[t.V2Parent] = true
		}
	}
	if links > 0 {
		fmt.Fprintf(&b, "- 恢复大任务与子任务关系：%d 个子任务，分属 %d 个大任务\n", links, len(parents))
	}
	b.WriteString("\n未完成的任务：\n\n| v2 任务 | v2 状态 | v3 状态 | 说明 |\n|---|---|---|---|\n")
	for _, t := range p.Tasks {
		if t.Status == task.Done || t.Status == task.Cancelled {
			continue
		}
		note := t.Note
		if t.Import.DraftReason != "" {
			note = t.Import.DraftReason
		}
		fmt.Fprintf(&b, "| %s（`%s`） | %s | %s | %s |\n", t.Title, t.V2ID, t.V2State, t.Status, note)
	}
	var total int64
	for _, r := range p.Remove {
		total += r.Bytes
	}
	fmt.Fprintf(&b, "\n## 删除（%d 项，工作区释放约 %.1f MB）\n\n", len(p.Remove), float64(total)/1e6)
	for _, r := range p.Remove {
		fmt.Fprintf(&b, "- `%s`（%.1f MB）：%s\n", r.Path, float64(r.Bytes)/1e6, r.Why)
	}
	b.WriteString("\n删除只影响工作区，Git 历史中的旧文件仍在；是否改写历史另行决定。\n")
	if len(p.Entries) > 0 {
		fmt.Fprintf(&b, "\n## 入口\n\n替换 %s 中的 AEL 区块为 v3 短入口，其他内容不变。\n", strings.Join(p.Entries, "、"))
	}
	b.WriteString("\n## 执行后\n\n执行不会提交。请运行 `ael sync`，检查 `git status` 后提交。\n")
	return b.String()
}
