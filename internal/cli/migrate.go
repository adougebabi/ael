package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ael/internal/hub"
	"ael/internal/migrate"
	"ael/internal/task"
)

const migrateUsage = `usage:
  ael migrate v2 export-tasks --server V2_URL --project V2_PROJECT --out FILE   < v2-token
  ael migrate v2 plan (--tasks FILE | --local-tasks) --out DIR
  ael migrate v2 apply --plan DIR/plan.json --digest DIGEST                    (person token)`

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
		fmt.Fprintf(e.Stdout, "迁移完成。\n  任务：新导入 %d，已存在 %d\n  写入知识文件：%d\n  进收件箱待审：%d\n  删除：%d 项\n  更新入口：%s\n\n下一步：ael sync，检查 git status 后提交。\n", res.TasksCreated, res.TasksExisting, len(res.Written), len(res.Proposed), len(res.Removed), strings.Join(res.Entries, "、"))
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
