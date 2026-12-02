package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ael/internal/hub"
	"ael/internal/migrate"
	"ael/internal/task"
)

const migrateUsage = `usage:
  ael migrate v2 export-tasks --server V2_URL --project V2_PROJECT --out FILE   < v2-token
  ael migrate v2 plan (--tasks FILE | --local-tasks) --out DIR
  ael migrate v2 apply --plan DIR/plan.json --digest DIGEST                    (person token)
  ael migrate v2 link-parents --tasks FILE [--apply]                           (person token)`

func cmdMigrate(e *Env, args []string) error {
	if len(args) < 2 || args[0] != "v2" {
		return errors.New(migrateUsage)
	}
	sub, args := args[1], args[2:]
	f := newFlags(e, "migrate v2 "+sub)
	server := f.String("server", "", "v2 server URL")
	project := f.String("project", "", "v2 project id")
	out := f.String("out", "", "output file or directory, outside the checkout")
	tasksFile := f.String("tasks", "", "task export written by export-tasks")
	localTasks := f.Bool("local-tasks", false, "use the task snapshot committed in the checkout")
	planFile := f.String("plan", "", "plan.json to apply")
	digest := f.String("digest", "", "digest of the reviewed plan")
	doLink := f.Bool("apply", false, "link-parents: make the changes (default: only show them)")
	if _, err := f.parse(args); err != nil {
		return err
	}
	switch sub {
	case "export-tasks":
		if *server == "" || *project == "" || *out == "" {
			return errors.New(migrateUsage)
		}
		token, err := readLine(e.Stdin)
		if err != nil || strings.TrimSpace(token) == "" {
			return errors.New("pass the v2 token on stdin")
		}
		ex, err := migrate.ExportTasks(&http.Client{Timeout: 2 * time.Minute}, *server, *project, strings.TrimSpace(token))
		if err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(ex, "", "  ")
		if err := os.WriteFile(*out, raw, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "已导出 %d 个任务到 %s（只读请求，未改动 v2 Server）\n", len(ex.Items), *out)
		return nil
	case "plan":
		root, err := findV2Root(e.Dir)
		if err != nil {
			return err
		}
		if *out == "" {
			return errors.New("plan needs --out DIR outside the checkout")
		}
		dir, _ := filepath.Abs(*out)
		if rel, err := filepath.Rel(root, dir); err == nil && !strings.HasPrefix(rel, "..") {
			return fmt.Errorf("--out must be outside the checkout so planning changes nothing in it")
		}
		var tasks []migrate.V2Task
		var source string
		switch {
		case *tasksFile != "":
			var ex *migrate.Export
			tasks, ex, err = migrate.LoadExport(*tasksFile)
			source = fmt.Sprintf("v2 Server %s 项目 %s（%s 导出）", ex.Server, ex.Project, ex.At.Local().Format("2006-01-02 15:04"))
		case *localTasks:
			tasks, err = migrate.LoadLocalTasks(root)
			source = "仓库内的 v2 任务快照（.ael/records）"
		case migrate.IsRemote(root):
			return errors.New("this is a Remote v2 project: its tasks live on the v2 server. Run export-tasks first and pass --tasks, or --local-tasks to use the older snapshot in the checkout")
		default:
			tasks, err = migrate.LoadLocalTasks(root)
			source = "仓库内的 v2 任务（.ael/records）"
		}
		if err != nil {
			return err
		}
		p, err := migrate.MakePlan(root, tasks, source, time.Now())
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		raw, _ := json.MarshalIndent(p, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "plan.json"), raw, 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte(p.Markdown()), 0o600); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, p)
		}
		fmt.Fprintf(e.Stdout, "迁移计划已生成，仓库未做任何改动。\n  阅读：%s\n  执行：ael migrate v2 apply --plan %s --digest %s\n", filepath.Join(dir, "plan.md"), filepath.Join(dir, "plan.json"), p.Digest)
		return nil
	case "link-parents":
		if *tasksFile == "" {
			return errors.New(migrateUsage)
		}
		v2, _, err := migrate.LoadExport(*tasksFile)
		if err != nil {
			return err
		}
		c, err := connect(e)
		if err != nil {
			return err
		}
		return linkParents(e, c, migrate.ParentLinks(v2), *doLink)
	case "apply":
		if *planFile == "" || *digest == "" {
			return errors.New(migrateUsage)
		}
		raw, err := os.ReadFile(*planFile)
		if err != nil {
			return err
		}
		var p migrate.Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		c, err := connect(e)
		if err != nil {
			return err
		}
		if filepath.Clean(c.root) != filepath.Clean(p.Root) {
			return fmt.Errorf("the plan is for %s, not this checkout %s", p.Root, c.root)
		}
		res, err := migrate.Apply(&p, *digest, migrationTarget{c}, writeEntry)
		if res != nil && f.json {
			printJSON(e.Stdout, res)
		}
		if err != nil {
			return err
		}
		if f.json {
			return nil
		}
		fmt.Fprintf(e.Stdout, "迁移完成。\n  任务：新导入 %d，已存在 %d，恢复父子关系 %d\n  写入知识文件：%d\n  进收件箱待审：%d\n  删除：%d 项\n  更新入口：%s\n\n下一步：ael sync，检查 git status 后提交。\n", res.TasksCreated, res.TasksExisting, res.TasksLinked, len(res.Written), len(res.Proposed), len(res.Removed), strings.Join(res.Entries, "、"))
		return nil
	}
	return errors.New(migrateUsage)
}

// findV2Root walks up to the checkout holding v2 files.
func findV2Root(dir string) (string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		if migrate.IsV2(d) {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no AEL v2 project found from %s upward", dir)
		}
	}
}

type migrationTarget struct{ c *client }

func (t migrationTarget) ImportTask(in task.Imported) (string, bool, error) {
	var out struct {
		Task    task.Task
		Created bool
	}
	err := t.c.do("POST", "tasks/import", in, &out)
	return out.Task.ID, out.Created, err
}

func (t migrationTarget) ProposeForReview(path, content, title, reason string) (string, error) {
	var open []hub.Proposal
	if err := t.c.do("GET", "proposals?status=open", nil, &open); err != nil {
		return "", err
	}
	for _, p := range open {
		if p.Path == path && p.Title == title {
			return p.ID, nil
		}
	}
	var p hub.Proposal
	err := t.c.do("POST", "proposals", map[string]any{"path": path, "content": content, "title": title, "reason": reason, "review": true}, &p)
	return p.ID, err
}

func (t migrationTarget) SetParent(id, parent string) error {
	return t.c.do("POST", "tasks/"+url.PathEscape(id)+"/parent", map[string]string{"parent": parent}, nil)
}

// linkParents restores v2 parent links on tasks imported before migration
// carried the hierarchy. Tasks are matched by their v2:<id> reference.
func linkParents(e *Env, c *client, links map[string]string, apply bool) error {
	byRef := map[string]task.Task{}
	for offset := 0; ; offset += 200 {
		var page struct {
			Items []task.Task
			Total int
		}
		if err := c.do("GET", fmt.Sprintf("tasks?limit=200&offset=%d", offset), nil, &page); err != nil {
			return err
		}
		for _, t := range page.Items {
			if t.Ref != "" {
				byRef[t.Ref] = t
			}
		}
		if offset+200 >= page.Total {
			break
		}
	}
	children := make([]string, 0, len(links))
	for child := range links {
		children = append(children, child)
	}
	sort.Strings(children)
	todo, same, missing := 0, 0, 0
	for _, child := range children {
		ct, ok1 := byRef["v2:"+child]
		pt, ok2 := byRef["v2:"+links[child]]
		switch {
		case !ok1 || !ok2:
			missing++
			fmt.Fprintf(e.Stdout, "跳过 %s → %s：v3 中找不到对应任务\n", child, links[child])
			continue
		case ct.Parent == pt.ID:
			same++
			continue
		}
		todo++
		fmt.Fprintf(e.Stdout, "%s %s  ⟶  上级 %s %s\n", ct.ID, ct.Title, pt.ID, pt.Title)
		if apply {
			if err := (migrationTarget{c}).SetParent(ct.ID, pt.ID); err != nil {
				return fmt.Errorf("%s: %w", ct.ID, err)
			}
		}
	}
	verb := "待建立"
	if apply {
		verb = "已建立"
	}
	fmt.Fprintf(e.Stdout, "\n%s %d 条，已存在 %d 条，跳过 %d 条。", verb, todo, same, missing)
	if !apply && todo > 0 {
		fmt.Fprint(e.Stdout, "确认后加 --apply 执行。")
	}
	fmt.Fprintln(e.Stdout)
	// Linking changes no states: list open parents whose subtasks are all
	// finished, so a person can send them to verification or close them.
	waiting := map[string]bool{}
	for _, child := range children {
		if pt, ok := byRef["v2:"+links[child]]; ok && pt.Status.Open() {
			waiting[pt.ID] = true
		}
	}
	ids := make([]string, 0, len(waiting))
	for id := range waiting {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	note := false
	for _, id := range ids {
		var out struct{ Task task.Task }
		if err := c.do("GET", "tasks/"+url.PathEscape(id), nil, &out); err != nil {
			return err
		}
		if p := out.Task.Children; p != nil && p.Open == 0 {
			if !note {
				fmt.Fprintln(e.Stdout, "\n这些大任务的子任务已全部结束，但大任务本身仍未结束（建立关系不改变状态），请在看板上决定整体验收还是取消：")
				note = true
			}
			fmt.Fprintf(e.Stdout, "  %s %s（%s，子任务完成 %d/%d）\n", id, out.Task.Title, statusText[out.Task.Status], p.Done, p.Total)
		}
	}
	return nil
}
