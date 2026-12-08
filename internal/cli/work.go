package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ael/internal/hub"
	"ael/internal/kb"
	"ael/internal/task"
)

func cmdTask(e *Env, args []string) error {
	if len(args) == 0 {
		return errors.New("task needs a subcommand: next | list | show | create | take | release | done | pass | back | confirm | cancel | verify | parent")
	}
	sub, args := args[0], args[1:]
	f := newFlags(e, "task "+sub)
	role := f.String("role", "", "dev, verify or dispatch")
	on := f.String("on", "", "next --role verify: where this verifier runs, for example mac; it also gets tasks that must be verified there")
	hold := f.Duration("hold", 0, "how long to hold the task (default 2h)")
	take := f.Bool("take", false, "take the task next returns")
	note := f.String("note", "", "short note")
	reason := f.String("reason", "", "why")
	summary := f.String("summary", "", "what changed, how it was checked, what is missing")
	commits := list{}
	f.Var(&commits, "commit", "commit ids (comma separated or repeated)")
	branch := f.String("branch", "", "done: the branch the commits are pushed to")
	noCommit := f.Bool("no-commit", false, "done: the task changed no files, so there is no commit")
	checks := repeat{}
	f.Var(&checks, "check", "pass/back: RESULT|WHAT[|DETAIL], RESULT is pass, fail or skip (repeat)")
	checksFile := f.String("checks-file", "", "pass/back: JSON from a verification script: [{name,result,detail}] or {checks,uncovered,evidence}")
	uncovered := repeat{}
	f.Var(&uncovered, "uncovered", "pass/back: something that was not verified (repeat)")
	evidence := repeat{}
	f.Var(&evidence, "evidence", "pass/back: where a person can look: report path, screenshot, log (repeat)")
	depends := list{}
	f.Var(&depends, "depends", "create: tasks that must be done first")
	verifyOn := f.String("verify-on", "", "create: where agent verification must run, for example mac")
	what := f.String("what", "", "brief for a person: what to verify")
	how := f.String("how", "", "brief for a person: how to verify")
	where := f.String("where", "", "brief for a person: where to look")
	title := f.String("title", "", "task title")
	goal := f.String("goal", "", "task goal")
	accept := repeat{}
	f.Var(&accept, "accept", "acceptance condition (repeat for several)")
	direction := list{}
	f.Var(&direction, "direction", "direction item ids, for example F1")
	paths := list{}
	f.Var(&paths, "paths", "repository paths the work touches")
	priority := f.Int("priority", 0, "higher is taken first")
	humanVerify := f.Bool("human-verify", false, "a person verifies the result")
	verify := f.String("verify", "", "agent (default) or none for trivial tasks")
	origin := f.String("origin", "", "task this one was found from")
	parent := f.String("parent", "", "create: the larger task this one is part of; list: only its subtasks (- for top-level tasks)")
	top := f.Bool("top", false, "parent: move the task to the top level")
	draft := f.Bool("draft", false, "create as a draft for a person to confirm")
	status := list{}
	f.Var(&status, "status", "filter by status")
	query := f.String("q", "", "filter by text")
	limit := f.Int("limit", 50, "list size")
	back := f.Bool("back", false, "verify: send the tasks back instead of passing them")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	id := ""
	if len(pos) > 0 {
		id = pos[0]
	}
	needID := func() error {
		if id == "" {
			return fmt.Errorf("task %s needs a task id", sub)
		}
		return nil
	}
	brief := func() *task.Brief {
		if *what == "" && *how == "" && *where == "" {
			return nil
		}
		return &task.Brief{What: *what, How: *how, Where: *where}
	}
	show := func(t *task.Task) error {
		if f.json {
			return printJSON(e.Stdout, t)
		}
		if t == nil {
			fmt.Fprintln(e.Stdout, "没有可做的任务。停下即可，不要为了继续而编造任务。")
			return nil
		}
		printTask(e.Stdout, t)
		return nil
	}
	action := func(name string, body map[string]any) error {
		if err := needID(); err != nil {
			return err
		}
		var t task.Task
		if err := c.do("POST", "tasks/"+url.PathEscape(id)+"/"+name, body, &t); err != nil {
			return err
		}
		return show(&t)
	}
	verdict := func() (map[string]any, error) {
		v := map[string]any{"uncovered": []string(uncovered), "evidence": []string(evidence)}
		cs := []task.Check{}
		for _, raw := range checks {
			parts := strings.SplitN(raw, "|", 3)
			if len(parts) < 2 {
				return nil, fmt.Errorf("check %q must be RESULT|WHAT[|DETAIL]", raw)
			}
			c := task.Check{Result: parts[0], Name: parts[1]}
			if len(parts) == 3 {
				c.Detail = parts[2]
			}
			cs = append(cs, c)
		}
		if *checksFile != "" {
			path := *checksFile
			if !filepath.IsAbs(path) {
				path = filepath.Join(e.Dir, path)
			}
			file, err := readChecks(path)
			if err != nil {
				return nil, err
			}
			cs = append(cs, file.Checks...)
			v["uncovered"] = append([]string(uncovered), file.Uncovered...)
			v["evidence"] = append([]string(evidence), file.Evidence...)
		}
		v["checks"] = cs
		return v, nil
	}
	switch sub {
	case "next":
		if *role == "" {
			return errors.New("task next needs --role dev, verify or dispatch")
		}
		if *role == string(task.RoleDispatch) {
			var out struct{ Dispatch *task.Overview }
			if err := c.do("GET", "next?role=dispatch", nil, &out); err != nil {
				return err
			}
			if f.json {
				return printJSON(e.Stdout, out.Dispatch)
			}
			printOverview(e.Stdout, out.Dispatch)
			return nil
		}
		var out task.NextResult
		if err := c.do("GET", "next?role="+url.QueryEscape(*role)+"&on="+url.QueryEscape(*on), nil, &out); err != nil {
			return err
		}
		if out.Task != nil && *take {
			id = out.Task.ID
			return action("take", map[string]any{"role": *role, "hold_seconds": int(hold.Seconds())})
		}
		if out.Task == nil && out.Note != "" && !f.json {
			fmt.Fprintln(e.Stdout, out.Note)
		}
		return show(out.Task)
	case "list":
		q := url.Values{}
		q.Set("status", strings.Join(status, ","))
		q.Set("direction", strings.Join(direction, ","))
		q.Set("q", *query)
		q.Set("parent", *parent)
		q.Set("limit", fmt.Sprint(*limit))
		var out struct {
			Items []task.Task
			Total int
		}
		if err := c.do("GET", "tasks?"+q.Encode(), nil, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		for _, t := range out.Items {
			fmt.Fprintln(e.Stdout, taskLine(&t))
		}
		fmt.Fprintf(e.Stdout, "共 %d 个\n", out.Total)
		return nil
	case "show":
		if err := needID(); err != nil {
			return err
		}
		var out struct {
			Task      task.Task
			Events    []task.Event
			Decisions []task.Decision
			Children  []task.Task
		}
		if err := c.do("GET", "tasks/"+url.PathEscape(id), nil, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		printTask(e.Stdout, &out.Task)
		if len(out.Children) > 0 {
			fmt.Fprintln(e.Stdout, "子任务：")
			for _, c := range out.Children {
				fmt.Fprintln(e.Stdout, "  "+taskLine(&c))
			}
		}
		for _, d := range out.Decisions {
			fmt.Fprintf(e.Stdout, "决策 %s [%s] %s", d.ID, d.Status, d.Question)
			if d.Choice != "" {
				fmt.Fprintf(e.Stdout, " → %s", d.Choice)
			}
			fmt.Fprintln(e.Stdout)
		}
		fmt.Fprintln(e.Stdout, "记录：")
		for _, ev := range out.Events {
			line := fmt.Sprintf("  %s %s %s", ev.At.Local().Format("01-02 15:04"), ev.Actor.Name, ev.Kind)
			if ev.To != "" {
				line += fmt.Sprintf(" %s→%s", ev.From, ev.To)
			}
			if ev.Note != "" {
				line += "：" + ev.Note
			}
			fmt.Fprintln(e.Stdout, line)
		}
		return nil
	case "create":
		def := task.Definition{Title: *title, Goal: *goal, Acceptance: accept, Direction: direction, Paths: paths, Priority: *priority, Verify: *verify, HumanVerify: *humanVerify, Origin: *origin, Parent: *parent, DependsOn: depends, VerifyOn: *verifyOn}
		var t task.Task
		if err := c.do("POST", "tasks", struct {
			task.Definition
			Draft bool `json:"draft"`
		}{def, *draft}, &t); err != nil {
			return err
		}
		return show(&t)
	case "take":
		if *role == "" {
			*role = string(task.RoleDev)
		}
		return action("take", map[string]any{"role": *role, "hold_seconds": int(hold.Seconds())})
	case "release":
		return action("release", map[string]any{"note": *note})
	case "done":
		return action("done", map[string]any{"summary": *summary, "commits": []string(commits), "branch": *branch, "no_commit": *noCommit, "brief": brief()})
	case "pass", "back":
		body, err := verdict()
		if err != nil {
			return err
		}
		if sub == "pass" {
			body["note"], body["brief"] = *note, brief()
		} else {
			body["reason"] = *reason
		}
		return action(sub, body)
	case "confirm":
		return action("confirm", map[string]any{"note": *note})
	case "cancel":
		return action("cancel", map[string]any{"reason": *reason})
	case "parent":
		// ael task parent T-5 --parent T-1   |   ael task parent T-5 --top
		if (*parent == "") == !*top {
			return errors.New("usage: ael task parent ID --parent PARENT_ID | --top")
		}
		return action("parent", map[string]any{"parent": *parent})
	case "verify":
		if len(pos) == 0 {
			return errors.New("task verify needs task ids; add --back --note WHY to send them back")
		}
		reviews := []task.Review{}
		for _, id := range pos {
			reviews = append(reviews, task.Review{Task: id, Pass: !*back, Note: *note})
		}
		var out struct{ Results []task.ReviewResult }
		if err := c.do("POST", "reviews", map[string]any{"reviews": reviews}, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		failed := 0
		for _, r := range out.Results {
			if r.Error != "" {
				failed++
				fmt.Fprintf(e.Stdout, "%s 失败：%s\n", r.Task, r.Error)
			} else {
				fmt.Fprintf(e.Stdout, "%s → %s\n", r.Task, statusText[r.Status])
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d of %d failed", failed, len(out.Results))
		}
		return nil
	}
	return fmt.Errorf("unknown task subcommand %q", sub)
}

var statusText = map[task.Status]string{
	task.Draft: "草稿", task.Ready: "待开发", task.Developing: "开发中", task.Verifying: "待验证",
	task.HumanVerify: "待人工验证", task.WaitingDecision: "等待决策", task.Done: "完成", task.Cancelled: "已取消",
}

func taskLine(t *task.Task) string {
	s := fmt.Sprintf("%-6s %-6s %s", t.ID, statusText[t.Status], t.Title)
	if len(t.Direction) > 0 {
		s += "  [" + strings.Join(t.Direction, ",") + "]"
	}
	if c := t.Children; c != nil {
		s += fmt.Sprintf("  [子任务 %d/%d", c.Done, c.Total-c.Cancelled)
		if c.Open > 0 {
			s += "，等子任务"
		}
		s += "]"
	}
	if t.Claim != nil && t.Claim.Until.After(time.Now()) {
		s += "  @" + t.Claim.Actor.Name
	}
	return s
}

func printTask(w io.Writer, t *task.Task) {
	fmt.Fprintln(w, taskLine(t))
	field := func(k, v string) {
		if v != "" {
			fmt.Fprintf(w, "  %s：%s\n", k, v)
		}
	}
	field("目标", t.Goal)
	for _, a := range t.Acceptance {
		field("验收", a)
	}
	field("路径", strings.Join(t.Paths, ", "))
	field("上级任务", t.Parent)
	field("来源任务", t.Origin)
	field("草稿原因", t.DraftReason)
	if t.HumanVerify {
		field("人工验证", "需要")
	}
	if t.Verify == task.VerifyNone {
		field("Agent 验证", "不需要")
	}
	if t.Bounces > 0 {
		field("退回次数", fmt.Sprint(t.Bounces))
	}
	field("最近总结", t.Summary)
	field("依赖", strings.Join(t.DependsOn, ", "))
	field("验证位置", t.VerifyOn)
	field("提交", strings.Join(t.Commits, ", "))
	field("分支", t.Branch)
	if t.Brief != nil {
		field("验证说明", strings.TrimSpace(strings.Join([]string{t.Brief.What, t.Brief.How, t.Brief.Where}, " / ")))
	}
	if v := t.Verification; v != nil {
		verdict := "退回"
		if v.Pass {
			verdict = "通过"
		}
		fmt.Fprintf(w, "  验证结果：%s（%s，%s）\n", verdict, v.By.Name, v.At.Local().Format("01-02 15:04"))
		for _, c := range v.Checks {
			line := fmt.Sprintf("    [%s] %s", checkText[c.Result], c.Name)
			if c.Detail != "" {
				line += "：" + c.Detail
			}
			fmt.Fprintln(w, line)
		}
		for _, u := range v.Uncovered {
			fmt.Fprintf(w, "    [未验证] %s\n", u)
		}
		for _, x := range v.Evidence {
			fmt.Fprintf(w, "    证据：%s\n", x)
		}
	}
	if t.Claim != nil {
		field("持有", fmt.Sprintf("%s（%s，至 %s）", t.Claim.Actor.Name, t.Claim.Role, t.Claim.Until.Local().Format("15:04")))
	}
}

func cmdDecide(e *Env, args []string) error {
	if len(args) == 0 {
		return errors.New("decide needs: ask | list | <decision id> --choice KEY")
	}
	sub, args := args[0], args[1:]
	f := newFlags(e, "decide")
	taskID := f.String("task", "", "task the decision belongs to (empty for project questions)")
	question := f.String("question", "", "the question")
	ctx := f.String("context", "", "background a person needs")
	options := repeat{}
	f.Var(&options, "option", "KEY=TITLE or KEY=TITLE: detail (repeat)")
	recommend := f.String("recommend", "", "your recommended option key")
	persist := f.Bool("persist", false, "ask: the outcome shapes later coding; decide: write it to .ael/decisions")
	choice := f.String("choice", "", "chosen option key or your own answer")
	reason := f.String("reason", "", "why")
	status := f.String("status", "open", "list: open, decided or all")
	if _, err := f.parse(args); err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	switch sub {
	case "ask":
		d := task.Decision{Task: *taskID, Question: *question, Context: *ctx, Recommendation: *recommend, SuggestPersist: *persist}
		for _, o := range options {
			key, rest, ok := strings.Cut(o, "=")
			if !ok {
				return fmt.Errorf("option %q must be KEY=TITLE", o)
			}
			title, detail, _ := strings.Cut(rest, ":")
			d.Options = append(d.Options, task.Option{Key: strings.TrimSpace(key), Title: strings.TrimSpace(title), Detail: strings.TrimSpace(detail)})
		}
		var out task.Decision
		if err := c.do("POST", "decisions", d, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		fmt.Fprintf(e.Stdout, "已提出决策 %s，等人处理。", out.ID)
		if out.Task != "" {
			fmt.Fprintf(e.Stdout, "任务 %s 暂停；先去做别的任务。", out.Task)
		}
		fmt.Fprintln(e.Stdout)
		return nil
	case "list":
		st := *status
		if st == "all" {
			st = ""
		}
		var out []task.Decision
		if err := c.do("GET", "decisions?status="+url.QueryEscape(st), nil, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		for _, d := range out {
			printDecision(e.Stdout, &d)
		}
		if len(out) == 0 {
			fmt.Fprintln(e.Stdout, "没有决策。")
		}
		return nil
	}
	var out struct {
		Decision task.Decision
		Proposal *hub.Proposal
	}
	if err := c.do("POST", "decisions/"+url.PathEscape(sub)+"/decide", map[string]any{"choice": *choice, "reason": *reason, "persist": *persist}, &out); err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, out)
	}
	fmt.Fprintf(e.Stdout, "%s 已决定：%s\n", out.Decision.ID, out.Decision.Choice)
	if out.Proposal != nil {
		fmt.Fprintf(e.Stdout, "将写入 %s（下次 sync）\n", out.Proposal.Path)
	}
	return nil
}

func printDecision(w io.Writer, d *task.Decision) {
	fmt.Fprintf(w, "%s [%s] %s", d.ID, d.Status, d.Question)
	if d.Task != "" {
		fmt.Fprintf(w, "（任务 %s）", d.Task)
	}
	fmt.Fprintln(w)
	for _, o := range d.Options {
		mark := " "
		if o.Key == d.Recommendation {
			mark = "*"
		}
		fmt.Fprintf(w, "  %s %s = %s", mark, o.Key, o.Title)
		if o.Detail != "" {
			fmt.Fprintf(w, "：%s", o.Detail)
		}
		fmt.Fprintln(w)
	}
	if d.Choice != "" {
		fmt.Fprintf(w, "  → %s %s\n", d.Choice, d.Reason)
	}
}

func cmdSpec(e *Env, args []string) error {
	if len(args) > 0 && args[0] == "review" {
		return specReview(e, args[1:])
	}
	if len(args) > 0 && args[0] == "lint" {
		return specLint(e, args[1:])
	}
	if len(args) == 0 || args[0] != "propose" {
		return errors.New("usage: ael spec propose PATH [--from FILE] --title TITLE [--reason WHY] [--task ID] [--delete] [--force]\n       ael spec review ID (--approve | --reject) [--note TEXT] [--from FILE]\n       ael spec lint [PATH...] [--code CODE]")
	}
	f := newFlags(e, "spec propose")
	from := f.String("from", "", "file holding the complete new content (default: PATH as it is in the checkout)")
	title := f.String("title", "", "one line describing the change")
	reason := f.String("reason", "", "why the change is needed")
	taskID := f.String("task", "", "task that found the need")
	del := f.Bool("delete", false, "propose removing the file")
	force := f.Bool("force", false, "propose even though the spec check finds errors; the findings go to the reviewer")
	pos, err := f.parse(args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("spec propose needs exactly one knowledge path, for example .ael/specs/web/forms.md")
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	rel := filepath.ToSlash(filepath.Clean(pos[0]))
	if abs, err := filepath.Abs(filepath.Join(e.Dir, pos[0])); err == nil {
		if r, err := filepath.Rel(c.root, abs); err == nil {
			rel = filepath.ToSlash(r)
		}
	}
	if !kb.IsKnowledgePath(rel) {
		return fmt.Errorf("%s is not a knowledge file (direction.md, specs/ or decisions/ under .ael)", rel)
	}
	body := map[string]any{"path": rel, "title": *title, "reason": *reason, "task": *taskID, "delete": *del}
	if !*del {
		src := *from
		if src == "" {
			src = filepath.Join(c.root, filepath.FromSlash(rel))
		} else if !filepath.IsAbs(src) {
			src = filepath.Join(e.Dir, src)
		}
		raw, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		body["content"] = string(raw)
		findings, err := lintProposal(c.root, rel, raw)
		if err != nil {
			return err
		}
		if errs, _ := countLevels(findings); errs > 0 && !*force {
			printFindings(e.Stderr, findings)
			return fmt.Errorf("%s 有 %d 个规范检查错误，修正后再提交；规范确实先于代码时加 --force，检查结果会附给审阅人", rel, errs)
		}
		if len(findings) > 0 {
			printFindings(e.Stderr, findings)
			var b strings.Builder
			b.WriteString(*reason)
			if *reason != "" {
				b.WriteString("\n\n")
			}
			b.WriteString("规范检查：")
			for _, fd := range findings {
				fmt.Fprintf(&b, "\n- [%s] %s：%s", fd.Level, fd.Code, fd.Message)
			}
			body["reason"] = b.String()
		}
	}
	var p hub.Proposal
	if err := c.do("POST", "proposals", body, &p); err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, p)
	}
	if p.Status == hub.ProposalApproved {
		fmt.Fprintf(e.Stdout, "%s 已批准，下次 sync 写入 %s\n", p.ID, p.Path)
	} else {
		fmt.Fprintf(e.Stdout, "已提交 %s（%s），等人审阅。\n", p.ID, p.Path)
	}
	return nil
}

func cmdInbox(e *Env, args []string) error {
	f := newFlags(e, "inbox")
	if _, err := f.parse(args); err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	var in hub.Inbox
	if err := c.do("GET", "inbox", nil, &in); err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, in)
	}
	w := e.Stdout
	if in.Direction != "" {
		fmt.Fprintf(w, "注意：%s\n\n", in.Direction)
	}
	fmt.Fprintf(w, "规范提案 %d · 决策 %d · 人工验证 %d · 草稿 %d · 过期提案 %d\n", len(in.Proposals), len(in.Decisions), len(in.Verify), len(in.Drafts), len(in.Stale))
	for _, p := range in.Proposals {
		fmt.Fprintf(w, "\n提案 %s %s（%s，来自 %s）\n", p.ID, p.Title, p.Path, p.Author.Name)
		if p.Reason != "" {
			fmt.Fprintf(w, "  理由：%s\n", p.Reason)
		}
	}
	for _, d := range in.Decisions {
		fmt.Fprintln(w)
		printDecision(w, &d)
	}
	for _, t := range in.Verify {
		fmt.Fprintln(w)
		printTask(w, &t)
	}
	for _, t := range in.Drafts {
		fmt.Fprintf(w, "\n%s\n", taskLine(&t))
	}
	for _, p := range in.Stale {
		fmt.Fprintf(w, "\n过期 %s %s：%s\n", p.ID, p.Path, p.Note)
	}
	return nil
}

func cmdReport(e *Env, args []string) error {
	f := newFlags(e, "report")
	since := f.String("since", "", "start of the period, YYYY-MM-DD (default: 7 days ago)")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	if len(pos) > 0 && pos[0] == "list" {
		var out []hub.Report
		if err := c.do("GET", "reports", nil, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		for _, r := range out {
			fmt.Fprintf(e.Stdout, "%s  %s ~ %s  by %s  提示 %d 条\n", r.ID, r.Since.Format("2006-01-02"), r.Until.Format("2006-01-02"), r.By, len(r.Signals))
		}
		return nil
	}
	var r hub.Report
	if len(pos) > 0 && pos[0] != "make" {
		err = c.do("GET", "reports/"+url.PathEscape(pos[0]), nil, &r)
	} else {
		body := map[string]any{}
		if *since != "" {
			t, perr := time.ParseInLocation("2006-01-02", *since, time.Local)
			if perr != nil {
				return fmt.Errorf("--since: %w", perr)
			}
			body["since"] = t
		}
		err = c.do("POST", "reports", body, &r)
	}
	if err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, r)
	}
	printReport(e.Stdout, &r)
	return nil
}

func printReport(w io.Writer, r *hub.Report) {
	fmt.Fprintf(w, "报告 %s：%s ~ %s\n\n", r.ID, r.Since.Local().Format("2006-01-02"), r.Until.Local().Format("2006-01-02 15:04"))
	if len(r.Signals) > 0 {
		fmt.Fprintln(w, "值得看一眼：")
		for _, s := range r.Signals {
			fmt.Fprintf(w, "  · %s\n", s)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, "方向进展：")
	for _, p := range r.Direction {
		if p.Item.Excluded {
			continue
		}
		fmt.Fprintf(w, "  %s %s：完成 %d，进行中 %d\n", p.Item.ID, p.Item.Title, len(p.Done), len(p.Open))
		for _, t := range p.Done {
			fmt.Fprintf(w, "    ✓ %s %s\n", t.ID, t.Title)
		}
	}
	if len(r.Unanchored) > 0 {
		fmt.Fprintln(w, "对不上方向的工作：")
		for _, t := range r.Unanchored {
			fmt.Fprintf(w, "  %s %s（%s）\n", t.ID, t.Title, statusText[t.Status])
		}
	}
	changes := 0
	for _, e := range r.Knowledge {
		changes += len(e.Changes)
	}
	l := r.Loop
	fmt.Fprintf(w, "\n知识变化 %d 处 · 新决策 %d · 待决策 %d · 草稿 %d\n", changes, len(r.Decided), r.OpenAsks, len(r.Drafts))
	fmt.Fprintf(w, "loop：新建 %d，完成 %d，退回 %d，升级 %d，人工通过 %d，人工退回 %d\n", l.Created, l.Done, l.Bounces, l.Escalations, l.HumanPassed, l.HumanBack)
	fmt.Fprintln(w, "\n偏了的话，在看板记录纠偏，让教训落成规则。")
}

// specReview lets a person approve or reject a proposal from the terminal.
func specReview(e *Env, args []string) error {
	f := newFlags(e, "spec review")
	approve := f.Bool("approve", false, "approve the proposal")
	reject := f.Bool("reject", false, "reject the proposal")
	note := f.String("note", "", "note for the author")
	from := f.String("from", "", "approve with this file's content instead")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	c, err := connect(e)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("spec review needs one proposal id")
	}
	if *approve == *reject {
		var out struct {
			Proposal hub.Proposal
			Base     string
		}
		if err := c.do("GET", "proposals/"+url.PathEscape(pos[0]), nil, &out); err != nil {
			return err
		}
		if f.json {
			return printJSON(e.Stdout, out)
		}
		p := out.Proposal
		fmt.Fprintf(e.Stdout, "%s [%s] %s\n%s，来自 %s\n", p.ID, p.Status, p.Title, p.Path, p.Author.Name)
		if p.Reason != "" {
			fmt.Fprintf(e.Stdout, "理由：%s\n", p.Reason)
		}
		fmt.Fprintf(e.Stdout, "\n--- 原内容\n%s\n--- 新内容\n%s\n", out.Base, p.Content)
		fmt.Fprintln(e.Stdout, "用 --approve 或 --reject 处理。")
		return nil
	}
	body := map[string]any{"approve": *approve, "note": *note}
	if *from != "" {
		raw, err := os.ReadFile(*from)
		if err != nil {
			return err
		}
		body["content"] = string(raw)
	}
	var p hub.Proposal
	if err := c.do("POST", "proposals/"+url.PathEscape(pos[0])+"/review", body, &p); err != nil {
		return err
	}
	if f.json {
		return printJSON(e.Stdout, p)
	}
	fmt.Fprintf(e.Stdout, "%s → %s\n", p.ID, p.Status)
	return nil
}

var checkText = map[string]string{task.CheckPass: "通过", task.CheckFail: "失败", task.CheckSkip: "跳过"}

type checksFile struct {
	Checks    []task.Check `json:"checks"`
	Uncovered []string     `json:"uncovered"`
	Evidence  []string     `json:"evidence"`
}

// readChecks reads the JSON a verification script wrote: either a list of
// checks or an object with checks, uncovered and evidence.
func readChecks(path string) (checksFile, error) {
	var out checksFile
	data, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "[") {
		err = json.Unmarshal(data, &out.Checks)
	} else {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

func printOverview(w io.Writer, o *task.Overview) {
	order := []task.Status{task.Draft, task.Ready, task.Developing, task.Verifying, task.HumanVerify, task.WaitingDecision}
	parts := []string{}
	for _, s := range order {
		if n := o.Counts[s]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", statusText[s], n))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "没有进行中的任务")
	}
	fmt.Fprintln(w, "现状："+strings.Join(parts, "，"))
	line := fmt.Sprintf("待验证 %d / 上限 %d", o.Verifying, o.VerifyBacklog)
	for place, n := range o.VerifyOn {
		line += fmt.Sprintf("（其中需在 %s 验证 %d 个）", place, n)
	}
	if o.Paused {
		line += "：已暂停开始新任务"
	}
	fmt.Fprintln(w, line)
	if len(o.Rework) > 0 {
		fmt.Fprintln(w, "被退回，待返工：")
		for _, r := range o.Rework {
			fmt.Fprintf(w, "  %s（第 %d 次退回）：%s\n", taskLine(r.Task), r.Task.Bounces, r.Reason)
		}
	}
	if len(o.Blocked) > 0 {
		fmt.Fprintln(w, "等依赖：")
		for _, bl := range o.Blocked {
			s := fmt.Sprintf("  %s ← 等 %s", taskLine(bl.Task), strings.Join(bl.Waiting, ", "))
			if len(bl.Stuck) > 0 {
				s += "（" + strings.Join(bl.Stuck, ", ") + " 已取消或不存在）"
			}
			fmt.Fprintln(w, s)
		}
	}
	if len(o.Stale) > 0 {
		fmt.Fprintln(w, "开发中但领取已过期：")
		for _, t := range o.Stale {
			fmt.Fprintln(w, "  "+taskLine(t))
		}
	}
	if len(o.Advice) > 0 {
		fmt.Fprintln(w, "建议：")
		for _, a := range o.Advice {
			fmt.Fprintln(w, "  - "+a)
		}
	}
}
