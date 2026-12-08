package task

import (
	"strings"
	"testing"
	"time"
)

// develop takes a ready task as dev and reports it done with a commit.
func develop(t *testing.T, b *Board, id string) {
	t.Helper()
	must(b.Take(id, dev, RoleDev, 0))
	must(b.Done(id, dev, "做完了", []string{"c-" + id}, nil))
}

func TestDoneNeedsCommit(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "改按钮"}, human, false))
	must(b.Take(tk.ID, dev, RoleDev, 0))
	_, err := b.Done(tk.ID, dev, "改了", nil, nil)
	wantCode(t, err, ErrInvalid)
	x := must(b.DoneWith(tk.ID, dev, Finish{Summary: "改了", Commits: []string{"abc"}, Branch: "ael/T-1"}))
	if x.Branch != "ael/T-1" || x.Commits[0] != "abc" || x.Status != Verifying {
		t.Fatalf("done: %+v", x)
	}

	research := must(b.Create(Definition{Title: "调研", Verify: VerifyNone}, human, false))
	must(b.Take(research.ID, dev, RoleDev, 0))
	if x := must(b.DoneWith(research.ID, dev, Finish{Summary: "结论写在任务里", NoCommit: true})); x.Status != Done {
		t.Fatalf("no-commit done: %+v", x)
	}
}

func TestDependencies(t *testing.T) {
	b, _ := newBoard(t)
	api := must(b.Create(Definition{Title: "接口"}, human, false))
	ui := must(b.Create(Definition{Title: "页面", DependsOn: []string{api.ID, " "}, Priority: 9}, human, false))
	if len(ui.DependsOn) != 1 {
		t.Fatalf("depends cleaned: %v", ui.DependsOn)
	}
	_, err := b.Create(Definition{Title: "x", DependsOn: []string{"T-99"}}, human, false)
	wantCode(t, err, ErrNotFound)

	// A cycle through an edit is refused.
	def := api.Definition
	def.DependsOn = []string{ui.ID}
	_, err = b.Edit(api.ID, def, human, "")
	wantCode(t, err, ErrInvalid)

	// The page has the higher priority but waits for the interface.
	if n := must(b.Next(dev, RoleDev)); n == nil || n.ID != api.ID {
		t.Fatalf("next should skip the blocked task: %+v", n)
	}
	_, err = b.Take(ui.ID, dev, RoleDev, 0)
	wantCode(t, err, ErrState)

	develop(t, b, api.ID)
	if n := must(b.Next(dev, RoleDev)); n != nil {
		t.Fatalf("still blocked while the dependency is verified: %+v", n)
	}
	must(b.Take(api.ID, verifier, RoleVerify, 0))
	must(b.Pass(api.ID, verifier, "", nil))
	if n := must(b.Next(dev, RoleDev)); n == nil || n.ID != ui.ID {
		t.Fatalf("dependency done, page is next: %+v", n)
	}
}

func TestVerifyOn(t *testing.T) {
	b, _ := newBoard(t)
	local := must(b.Create(Definition{Title: "需要本地模型", VerifyOn: " mac ", Priority: 5}, human, false))
	plain := must(b.Create(Definition{Title: "普通任务"}, human, false))
	develop(t, b, local.ID)
	develop(t, b, plain.ID)

	if n := must(b.NextFor(verifier, RoleVerify, "")); n.Task == nil || n.Task.ID != plain.ID {
		t.Fatalf("a verifier without a place skips mac tasks: %+v", n.Task)
	}
	mac := Actor{"mac-verifier", Agent}
	if n := must(b.NextFor(mac, RoleVerify, "mac")); n.Task == nil || n.Task.ID != local.ID {
		t.Fatalf("the mac verifier gets the mac task first: %+v", n.Task)
	}
	must(b.Take(local.ID, mac, RoleVerify, 0))
	must(b.Pass(local.ID, mac, "", nil))
	if n := must(b.NextFor(mac, RoleVerify, "mac")); n.Task == nil || n.Task.ID != plain.ID {
		t.Fatalf("the mac verifier also takes tasks without a place: %+v", n.Task)
	}
}

func TestVerdicts(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "登录"}, human, false))
	develop(t, b, tk.ID)
	must(b.Take(tk.ID, verifier, RoleVerify, 0))

	_, err := b.PassWith(tk.ID, verifier, Verdict{Checks: []Check{{Name: "空密码", Result: "FAIL"}}})
	wantCode(t, err, ErrInvalid)
	_, err = b.PassWith(tk.ID, verifier, Verdict{Checks: []Check{{Name: "空密码", Result: "maybe"}}})
	wantCode(t, err, ErrInvalid)

	x := must(b.BackWith(tk.ID, verifier, "空密码没有提示", Verdict{
		Checks:    []Check{{Name: "正常登录", Result: "pass"}, {Name: "空密码", Result: "fail", Detail: "没有提示"}},
		Uncovered: []string{"真机"},
		Evidence:  []string{"reports/login.json"},
	}))
	if v := x.Verification; v == nil || v.Pass || len(v.Checks) != 2 || v.By != verifier || v.Uncovered[0] != "真机" {
		t.Fatalf("back verification: %+v", x.Verification)
	}

	develop(t, b, tk.ID)
	must(b.Take(tk.ID, verifier, RoleVerify, 0))
	x = must(b.PassWith(tk.ID, verifier, Verdict{Checks: []Check{{Name: "空密码", Result: "pass"}, {Name: "限流", Result: "skip"}}}))
	if v := x.Verification; v == nil || !v.Pass || len(v.Checks) != 2 || x.Status != Done {
		t.Fatalf("pass verification: %+v", x)
	}
}

func TestVerifyBacklogPausesNewWork(t *testing.T) {
	b, _ := newBoard(t)
	b.VerifyBacklog = 2
	a := must(b.Create(Definition{Title: "a"}, human, false))
	c := must(b.Create(Definition{Title: "c"}, human, false))
	d := must(b.Create(Definition{Title: "d"}, human, false))
	develop(t, b, a.ID)
	develop(t, b, c.ID)

	r := must(b.NextFor(dev, RoleDev, ""))
	if r.Task != nil || !strings.Contains(r.Note, "待验证") {
		t.Fatalf("backlog full: %+v", r)
	}
	// Rework still flows under a full backlog: a task sent back is offered,
	// the new task d is not.
	must(b.Take(a.ID, verifier, RoleVerify, 0))
	must(b.Back(a.ID, verifier, "还差一个分支"))
	b.VerifyBacklog = 1 // c alone fills it now
	if r := must(b.NextFor(dev, RoleDev, "")); r.Task == nil || r.Task.ID != a.ID {
		t.Fatalf("rework is offered under a full backlog: %+v", r.Task)
	}
	must(b.Take(a.ID, dev, RoleDev, 0))
	other := Actor{"other", Agent}
	if r := must(b.NextFor(other, RoleDev, "")); r.Task != nil {
		t.Fatalf("new work waits while the backlog is full: %+v", r.Task)
	}
	// Once the backlog drops below the cap, new work starts again.
	b.VerifyBacklog = 2
	if r := must(b.NextFor(other, RoleDev, "")); r.Task == nil || r.Task.ID != d.ID {
		t.Fatalf("new work after the backlog clears: %+v", r.Task)
	}
}

func TestDispatchOverview(t *testing.T) {
	b, clk := newBoard(t)
	b.VerifyBacklog = 1
	gone := must(b.Create(Definition{Title: "被砍掉的"}, human, false))
	must(b.Cancel(gone.ID, human, "不做了"))
	blocked := must(b.Create(Definition{Title: "等依赖", DependsOn: []string{gone.ID}}, human, false))
	bounced := must(b.Create(Definition{Title: "退回过", VerifyOn: "mac"}, human, false))
	develop(t, b, bounced.ID)
	must(b.Take(bounced.ID, verifier, RoleVerify, 0))
	must(b.Back(bounced.ID, verifier, "接口返回 500"))
	waiting := must(b.Create(Definition{Title: "待验证", VerifyOn: "mac"}, human, false))
	develop(t, b, waiting.ID)
	stale := must(b.Create(Definition{Title: "中断了"}, human, false))
	must(b.Take(stale.ID, dev, RoleDev, time.Hour))
	clk.add(2 * time.Hour)

	o := must(b.Dispatch())
	if len(o.Rework) != 1 || o.Rework[0].Task.ID != bounced.ID || o.Rework[0].Reason != "接口返回 500" {
		t.Fatalf("rework: %+v", o.Rework)
	}
	if len(o.Blocked) != 1 || o.Blocked[0].Task.ID != blocked.ID || len(o.Blocked[0].Stuck) != 1 {
		t.Fatalf("blocked: %+v", o.Blocked)
	}
	if len(o.Stale) != 1 || o.Stale[0].ID != stale.ID {
		t.Fatalf("stale: %+v", o.Stale)
	}
	if o.Verifying != 1 || !o.Paused || o.VerifyOn["mac"] != 1 {
		t.Fatalf("backlog: %+v", o)
	}
	advice := strings.Join(o.Advice, "\n")
	for _, want := range []string{"已到上限", "被退回", blocked.ID, stale.ID} {
		if !strings.Contains(advice, want) {
			t.Fatalf("advice misses %q:\n%s", want, advice)
		}
	}
}
