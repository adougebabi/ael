package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"ael/internal/hub"
	"ael/internal/kb"
)

const (
	entryBegin = "<!-- AEL:BEGIN -->"
	entryEnd   = "<!-- AEL:END -->"
)

// entryBlock is the whole AEL footprint in a project's agent instructions.
// The rules themselves come from the server through `ael context`.
const entryBlock = entryBegin + `
## AEL

本项目用 AEL 管理方向、规范、任务和决策。做任何工程改动前，先运行
` + "`ael context --paths <要改的目录或文件>`" + `，并按它返回的规则工作。
不要直接修改 ` + "`.ael/`" + ` 下的文件；规范变更用 ` + "`ael spec propose`" + `。
` + entryEnd

const directionTemplate = `# 方向

<!-- 由人编写。条目以编号开头，任务用编号引用，例如 F1。 -->

## 目标

- G1 （项目要达成的结果）

## 近期重点

- F1 （当前优先做的事）

## 不做

- N1 （明确不做的事）
`

func cmdInit(e *Env, args []string) error {
	f := newFlags(e, "init")
	server := f.String("server", "", "server URL, for example https://ael.example.org")
	project := f.String("project", "", "project id on the server")
	entries := list{}
	f.Var(&entries, "entry", "agent instruction files to add the AEL entry to (default: existing AGENTS.md and CLAUDE.md, else AGENTS.md)")
	if _, err := f.parse(args); err != nil {
		return err
	}
	if *server == "" || *project == "" {
		return errors.New("init needs --server and --project")
	}
	root := e.Dir
	pc := ProjectConfig{Server: strings.TrimRight(*server, "/"), Project: *project}
	raw, _ := json.MarshalIndent(pc, "", "  ")
	if err := os.MkdirAll(filepath.Join(root, ".ael"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(ProjectFile)), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	wrote := []string{ProjectFile}
	dir := filepath.Join(root, filepath.FromSlash(kb.DirectionFile))
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if err := os.WriteFile(dir, []byte(directionTemplate), 0o644); err != nil {
			return err
		}
		wrote = append(wrote, kb.DirectionFile+"（模板，请改写）")
	}
	if len(entries) == 0 {
		for _, n := range []string{"AGENTS.md", "CLAUDE.md"} {
			if _, err := os.Stat(filepath.Join(root, n)); err == nil {
				entries = append(entries, n)
			}
		}
		if len(entries) == 0 {
			entries = list{"AGENTS.md"}
		}
	}
	for _, n := range entries {
		if err := writeEntry(filepath.Join(root, n)); err != nil {
			return err
		}
		wrote = append(wrote, n)
	}
	fmt.Fprintf(e.Stdout, "已接入 %s 上的项目 %s。\n写入：%s\n\n下一步：\n  1. 把项目 token 存到本机：ael login < token.txt\n  2. 改写方向锚点 %s\n  3. ael sync，然后提交 .ael/ 和入口文件\n", pc.Server, pc.Project, strings.Join(wrote, "、"), kb.DirectionFile)
	return nil
}

// writeEntry adds or replaces the AEL block, keeping everything else.
func writeEntry(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text := string(raw)
	if i := strings.Index(text, entryBegin); i >= 0 {
		if j := strings.Index(text[i:], entryEnd); j >= 0 {
			text = text[:i] + entryBlock + text[i+j+len(entryEnd):]
			return os.WriteFile(path, []byte(text), 0o644)
		}
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if text != "" {
		text += "\n"
	}
	return os.WriteFile(path, []byte(text+entryBlock+"\n"), 0o644)
}

func cmdLogin(e *Env, args []string) error {
	f := newFlags(e, "login")
	if _, err := f.parse(args); err != nil {
		return err
	}
	root, err := findRoot(e.Dir)
	if err != nil {
		return err
	}
	pc, err := loadProject(root)
	if err != nil {
		return err
	}
	line, err := bufio.NewReader(e.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	token := strings.TrimSpace(line)
	if token == "" {
		return errors.New("pass the token on stdin, for example: ael login < token.txt")
	}
	c := &client{root: root, project: pc, token: token, http: newHTTP()}
	var me struct {
		Actor   struct{ Name, Kind string }
		Project string
	}
	if err := c.do("GET", "/api/me", nil, &me); err != nil {
		return fmt.Errorf("token check failed: %w", err)
	}
	if me.Project != "" && me.Project != pc.Project {
		return fmt.Errorf("this token belongs to project %s, not %s", me.Project, pc.Project)
	}
	creds, err := readCredentials(e)
	if err != nil {
		return err
	}
	creds[credentialKey(pc)] = token
	if err := writeCredentials(e, creds); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "已保存：%s（%s）在 %s 的项目 %s\n", me.Actor.Name, me.Actor.Kind, pc.Server, pc.Project)
	return nil
}

// localKnowledge reads the checkout's knowledge files.
func localKnowledge(root string) ([]hub.File, error) {
	out := []hub.File{}
	fsys := os.DirFS(root)
	add := func(p string) error {
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		out = append(out, hub.File{Path: p, Content: string(raw)})
		return nil
	}
	if err := add(kb.DirectionFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, dir := range []string{kb.SpecsDir, kb.DecisionsDir} {
		err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == dir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.Type().IsRegular() && kb.IsKnowledgePath(p) {
				return add(p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// SyncResult reports what sync did to the checkout.
type SyncResult struct {
	Snapshot int64    `json:"snapshot"`
	Written  []string `json:"written"`
	Stale    []string `json:"stale"`
	Guidance string   `json:"guidance_version"`
	// Lint counts spec check findings in the checkout after sync; details
	// come from `ael spec lint`.
	Lint *LintCount `json:"lint,omitempty"`
	// Uncommitted lists knowledge files that differ from the last commit,
	// so an approved change written by an earlier sync is not forgotten.
	Uncommitted []string `json:"uncommitted,omitempty"`
}

// uncommittedKnowledge lists knowledge files git reports as changed or
// untracked. Outside git it lists nothing.
func uncommittedKnowledge(root string) []string {
	out, err := exec.Command("git", "-C", root, "status", "--porcelain", "-z", "--untracked-files=all", "--", kb.DirectionFile, kb.SpecsDir, kb.DecisionsDir).Output()
	if err != nil {
		return nil
	}
	var files []string
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the next entry is the old name
		}
		files = append(files, e[3:])
	}
	return files
}

// LintCount summarizes spec check findings.
type LintCount struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
}

// lintSummary never fails sync: a check that cannot run is simply absent.
func lintSummary(root string) *LintCount {
	fs, err := lintCheckout(root)
	if err != nil {
		return nil
	}
	errs, warns := countLevels(fs)
	return &LintCount{errs, warns}
}

type applied struct {
	ID string `json:"id"`
}
type stale struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

func (c *client) sync() (*SyncResult, error) {
	files, err := localKnowledge(c.root)
	if err != nil {
		return nil, err
	}
	commit := gitHead(c.root)
	var resp hub.SyncResponse
	if err := c.do("POST", "sync", map[string]any{"commit": commit, "files": files}, &resp); err != nil {
		return nil, err
	}
	res := &SyncResult{Snapshot: resp.Snapshot, Written: []string{}, Stale: []string{}, Guidance: resp.GuidanceVersion}
	if len(resp.Pending) == 0 {
		res.Lint = lintSummary(c.root)
		res.Uncommitted = uncommittedKnowledge(c.root)
		return res, nil
	}
	var done []applied
	var old []stale
	for _, p := range resp.Pending {
		if !kb.IsKnowledgePath(p.Path) {
			old = append(old, stale{p.ID, "not a knowledge path"})
			continue
		}
		full := filepath.Join(c.root, filepath.FromSlash(p.Path))
		cur, err := os.ReadFile(full)
		exists := err == nil
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		target := kb.Hash([]byte(p.Content))
		switch {
		case p.Delete && !exists, !p.Delete && exists && kb.Hash(cur) == target:
			done = append(done, applied{p.ID}) // already in the checkout
		case p.BaseHash == "" && !exists, exists && kb.Hash(cur) == p.BaseHash:
			if p.Delete {
				err = os.Remove(full)
			} else if err = os.MkdirAll(filepath.Dir(full), 0o755); err == nil {
				err = os.WriteFile(full, []byte(p.Content), 0o644)
			}
			if err != nil {
				return nil, err
			}
			done = append(done, applied{p.ID})
			res.Written = append(res.Written, p.Path)
		default:
			old = append(old, stale{p.ID, "本地文件在提案之后被改过，请基于新版本重做"})
			res.Stale = append(res.Stale, p.ID+" "+p.Path)
		}
	}
	if files, err = localKnowledge(c.root); err != nil {
		return nil, err
	}
	if err := c.do("POST", "sync", map[string]any{"commit": commit, "files": files, "applied": done, "stale": old}, &resp); err != nil {
		return nil, err
	}
	res.Snapshot = resp.Snapshot
	res.Lint = lintSummary(c.root)
	res.Uncommitted = uncommittedKnowledge(c.root)
	return res, nil
}

func (r *SyncResult) print(w io.Writer) {
	if len(r.Written) > 0 {
		fmt.Fprintf(w, "已写入 %d 个已批准的变更：\n", len(r.Written))
		for _, p := range r.Written {
			fmt.Fprintf(w, "  %s\n", p)
		}
		fmt.Fprintln(w, "请提交：git add .ael && git commit -m \"chore(ael): apply approved knowledge changes\"")
	}
	if len(r.Stale) > 0 {
		fmt.Fprintf(w, "%d 个变更无法写入（本地文件已改动），已退回给人处理：\n", len(r.Stale))
		for _, s := range r.Stale {
			fmt.Fprintf(w, "  %s\n", s)
		}
	}
	if len(r.Written) == 0 && len(r.Stale) == 0 {
		fmt.Fprintln(w, "知识已同步，没有待写入的变更。")
	}
	var left []string
	for _, p := range r.Uncommitted {
		if !slices.Contains(r.Written, p) {
			left = append(left, p)
		}
	}
	if len(left) > 0 {
		fmt.Fprintf(w, "%d 个知识文件有未提交的改动：%s\n", len(left), strings.Join(left, "、"))
		fmt.Fprintln(w, "  之前 sync 写入的已批准变更，请提交；自己改的规范不要直接提交，用 ael spec propose 走审阅。")
	}
	if r.Lint != nil && r.Lint.Errors+r.Lint.Warnings > 0 {
		fmt.Fprintf(w, "规范检查：%d 个错误，%d 个警告。运行 ael spec lint 查看；修正走 ael spec propose。\n", r.Lint.Errors, r.Lint.Warnings)
	}
}

func cmdSync(e *Env, args []string) error {
	f := newFlags(e, "sync")
	if _, err := f.parse(args); err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	res, err := c.sync()
	if err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, res)
	}
	res.print(e.Stdout)
	return nil
}

func cmdContext(e *Env, args []string) error {
	f := newFlags(e, "context")
	paths := list{}
	f.Var(&paths, "paths", "repository paths the work touches (comma separated or repeated)")
	noSync := f.Bool("no-sync", false, "do not sync first")
	budget := f.Int("budget", 20000, "characters of spec text to include in full; the rest is listed by path")
	only := list{}
	f.Var(&only, "spec", "print only these specs in full, by file path or id (comma separated or repeated)")
	if _, err := f.parse(args); err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	if len(only) > 0 {
		return printSpecs(e, c.root, only, f.json)
	}
	out := struct {
		Guidance  string            `json:"guidance"`
		Version   string            `json:"guidance_version"`
		Direction *kb.Direction     `json:"direction"`
		Specs     []kb.Doc          `json:"specs"`
		Listed    []kb.Doc          `json:"specs_listed"` // must-read first, then the rest
		MustRead  []string          `json:"specs_must_read"`
		Match     map[string]string `json:"spec_match"` // spec path → why it applies
		Decisions []kb.Doc          `json:"decisions"`
		Issues    []kb.Issue        `json:"issues"`
		Sync      *SyncResult       `json:"sync,omitempty"`
		SyncError string            `json:"sync_error,omitempty"`
	}{Specs: []kb.Doc{}, Listed: []kb.Doc{}, MustRead: []string{}, Match: map[string]string{}, Decisions: []kb.Doc{}}
	if !*noSync {
		if out.Sync, err = c.sync(); err != nil {
			out.SyncError = err.Error()
		}
	}
	var g struct{ Version, Body string }
	if err := c.do("GET", "/api/guidance", nil, &g); err != nil {
		return fmt.Errorf("cannot load the working rules: %w", err)
	}
	out.Guidance, out.Version = g.Body, g.Version
	base, err := kb.Load(c.root)
	if err != nil {
		return err
	}
	out.Direction, out.Issues = base.Direction, base.Issues
	var specs []kb.Doc
	for _, d := range base.Applicable(paths) {
		if d.Kind == kb.KindSpec {
			specs = append(specs, d)
		} else {
			out.Decisions = append(out.Decisions, d)
		}
	}
	fit := fitSpecs(specs, paths, *budget)
	out.Specs = docsOf(fit.Full)
	out.Listed = append(docsOf(fit.MustRead), docsOf(fit.Listed)...)
	for _, group := range [][]rankedSpec{fit.Full, fit.MustRead, fit.Listed} {
		for _, r := range group {
			out.Match[r.Path] = r.reason
		}
	}
	for _, r := range fit.MustRead {
		out.MustRead = append(out.MustRead, r.Path)
	}
	if f.json {
		return printJSON(e.Stdout, out)
	}
	w := e.Stdout
	fmt.Fprintf(w, "%s\n", strings.TrimSpace(out.Guidance))
	fmt.Fprintf(w, "\n---\n\n# 方向（%s）\n\n", kb.DirectionFile)
	if notice := out.Direction.Notice(); notice != "" {
		fmt.Fprintf(w, "注意：%s不要自行设定方向，人会在收件箱看到这条提醒。\n\n", notice)
	}
	if out.Direction != nil {
		section := ""
		for _, it := range out.Direction.Items {
			if it.Section != section {
				section = it.Section
				fmt.Fprintf(w, "%s：\n", section)
			}
			fmt.Fprintf(w, "  %s %s\n", it.ID, it.Title)
		}
	}
	scope := "全部"
	if len(paths) > 0 {
		scope = strings.Join(paths, ", ")
	}
	fmt.Fprintf(w, "\n# 适用规范（%s：%d 条，全文 %d 条）\n", scope, len(out.Specs)+len(out.Listed), len(out.Specs))
	for _, r := range fit.Full {
		fmt.Fprintf(w, "\n## %s（%s）\n\n命中：%s\n\n%s\n", r.Title, r.Path, r.reason, strings.TrimSpace(stripTitle(r.Body)))
	}
	// When every listed spec applies for the same reason, say it once in the
	// heading instead of on each line.
	sameReason := func(rs []rankedSpec) string {
		if len(rs) < 2 {
			return ""
		}
		for _, r := range rs[1:] {
			if r.reason != rs[0].reason {
				return ""
			}
		}
		return rs[0].reason
	}
	listLine := func(r rankedSpec, shared string) {
		desc := kb.Describe(r.Doc, 80)
		if shared != "" {
			fmt.Fprintf(w, "- %s（%s）：%s\n", r.Title, r.Path, desc)
			return
		}
		fmt.Fprintf(w, "- %s（%s）[%s]：%s\n", r.Title, r.Path, r.reason, desc)
	}
	if len(fit.MustRead) > 0 {
		fmt.Fprintf(w, "\n## 开工前必读（%d 条，比上面的全文更贴近这次改动，但超出篇幅预算）\n\n", len(fit.MustRead))
		for _, r := range fit.MustRead {
			listLine(r, "")
		}
		fmt.Fprintf(w, "\n修改代码前先展开阅读：ael context --spec %s\n", strings.Join(out.MustRead, ","))
	}
	if len(fit.Listed) > 0 {
		shared := sameReason(fit.Listed)
		fmt.Fprintf(w, "\n## 其余适用规范（%d 条，篇幅原因只列出；动到相关内容前用 ael context --spec <路径> 读原文）\n\n", len(fit.Listed))
		if shared != "" {
			fmt.Fprintf(w, "都因为 %s 命中。\n\n", shared)
		}
		for _, r := range fit.Listed {
			listLine(r, shared)
		}
	}
	if len(out.Decisions) > 0 {
		fmt.Fprintf(w, "\n# 适用的决策与纠偏（%d 条，需要时读原文）\n\n", len(out.Decisions))
		for _, d := range out.Decisions {
			label := "决策"
			if d.Kind == kb.KindCorrection {
				label = "纠偏"
			}
			fmt.Fprintf(w, "- [%s] %s", label, d.Title)
			if d.Summary != "" {
				fmt.Fprintf(w, " — %s", d.Summary)
			}
			fmt.Fprintf(w, "（%s）\n", d.Path)
		}
	}
	if len(out.Issues) > 0 {
		fmt.Fprintf(w, "\n# 知识文件问题（不能当作没有规范）\n\n")
		for _, i := range out.Issues {
			fmt.Fprintf(w, "- %s\n", i.Error())
		}
	}
	fmt.Fprintln(w)
	switch {
	case out.SyncError != "":
		fmt.Fprintf(w, "同步失败，以上是本地版本：%s\n", out.SyncError)
	case out.Sync != nil:
		out.Sync.print(w)
	}
	return nil
}

func stripTitle(body string) string {
	if strings.HasPrefix(body, "# ") {
		if i := strings.Index(body, "\n"); i >= 0 {
			return body[i+1:]
		}
		return ""
	}
	return body
}

// printSpecs prints the named knowledge documents in full. A name is a path
// relative to the project root or to .ael/specs, with or without .md, or an
// id such as spec/backend/api. It reads the checkout only: `ael context`
// has just synced it.
func printSpecs(e *Env, root string, names []string, asJSON bool) error {
	base, err := kb.Load(root)
	if err != nil {
		return err
	}
	find := func(name string) (kb.Doc, bool) {
		name = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(name)), "./")
		for _, d := range base.Docs {
			for _, cand := range []string{name, name + ".md", kb.SpecsDir + "/" + name, kb.SpecsDir + "/" + name + ".md"} {
				if d.Path == cand {
					return d, true
				}
			}
			if d.ID == name {
				return d, true
			}
		}
		return kb.Doc{}, false
	}
	docs := []kb.Doc{}
	var missing []string
	for _, n := range names {
		if d, ok := find(n); ok {
			docs = append(docs, d)
		} else {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		for _, i := range base.Issues {
			for _, n := range missing {
				if strings.Contains(i.Path, strings.TrimSuffix(n, ".md")) {
					return fmt.Errorf("%s 读不出来：%s", n, i.Error())
				}
			}
		}
		return fmt.Errorf("找不到规范：%s（用 .ael/specs 下的路径或 id）", strings.Join(missing, ", "))
	}
	if asJSON {
		return printJSON(e.Stdout, map[string]any{"specs": docs})
	}
	for i, d := range docs {
		if i > 0 {
			fmt.Fprintln(e.Stdout, "\n---")
		}
		fmt.Fprintf(e.Stdout, "\n## %s（%s）\n\n%s\n", d.Title, d.Path, strings.TrimSpace(stripTitle(d.Body)))
	}
	return nil
}
