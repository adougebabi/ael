package task

import "testing"

func TestSplitWaitsForChildrenThenVerifiesAsWhole(t *testing.T) {
	b, _ := newBoard(t)
	parent := must(b.Create(Definition{Title: "大任务", Direction: []string{"F2"}}, dispatch, false))
	must(b.Take(parent.ID, dispatch, RoleDev, 0))

	// Splitting a held task hands it back; the child inherits the direction.
	c1 := must(b.Create(Definition{Title: "子任务一", Parent: parent.ID}, dispatch, false))
	if c1.Status != Ready || len(c1.Direction) != 1 || c1.Direction[0] != "F2" {
		t.Fatalf("child: %+v", c1)
	}
	c2 := must(b.Create(Definition{Title: "子任务二", Parent: parent.ID, Verify: VerifyNone}, dispatch, false))
	p := must(b.Get(parent.ID))
	if p.Status != Ready || p.Claim != nil || p.Children == nil || p.Children.Total != 2 || p.Children.Open != 2 {
		t.Fatalf("parent after split: %+v %+v", p, p.Children)
	}

	// The parent cannot be taken or handed out while children are open.
	_, err := b.Take(parent.ID, dev, RoleDev, 0)
	wantCode(t, err, ErrState)
	if next := must(b.Next(dev, RoleDev)); next == nil || next.ID != c1.ID {
		t.Fatalf("next should skip the parent: %+v", next)
	}

	// Finish the children: one through agent verification, one directly.
	must(b.Take(c1.ID, dev, RoleDev, 0))
	must(b.Done(c1.ID, dev, "做完了", []string{"c1"}, nil))
	if p := must(b.Get(parent.ID)); p.Status != Ready {
		t.Fatalf("parent moved early: %s", p.Status)
	}
	must(b.Take(c1.ID, verifier, RoleVerify, 0))
	must(b.Pass(c1.ID, verifier, "", nil))
	must(b.Take(c2.ID, dev, RoleDev, 0))
	must(b.Done(c2.ID, dev, "做完了", []string{"c1"}, nil))

	p = must(b.Get(parent.ID))
	if p.Status != Verifying || p.Children.Done != 2 || p.Children.Open != 0 {
		t.Fatalf("parent should go to verification as a whole: %s %+v", p.Status, p.Children)
	}
	events := must(b.Events(parent.ID, p.CreatedAt))
	if last := events[len(events)-1]; last.Kind != "children_done" || last.Actor != kernelActor {
		t.Fatalf("last event: %+v", last)
	}

	// Integration problems send the parent back; with no open children it is workable.
	must(b.Take(parent.ID, verifier, RoleVerify, 0))
	must(b.Back(parent.ID, verifier, "两个子任务之间接口不一致"))
	must(b.Take(parent.ID, dev, RoleDev, 0))
}

func TestAllChildrenCancelledLeavesParentForAPerson(t *testing.T) {
	b, _ := newBoard(t)
	parent := must(b.Create(Definition{Title: "大任务"}, human, false))
	c := must(b.Create(Definition{Title: "子任务", Parent: parent.ID}, human, false))
	must(b.Cancel(c.ID, human, "不需要了"))
	p := must(b.Get(parent.ID))
	if p.Status != Ready || p.Children.Cancelled != 1 {
		t.Fatalf("parent: %s %+v", p.Status, p.Children)
	}
	events := must(b.Events(parent.ID, p.CreatedAt))
	if last := events[len(events)-1]; last.Kind != "children_done" || last.To != "" {
		t.Fatalf("expected a note only: %+v", last)
	}
}

func TestNestedChildrenRollUpLevelByLevel(t *testing.T) {
	b, _ := newBoard(t)
	top := must(b.Create(Definition{Title: "顶层"}, human, false))
	mid := must(b.Create(Definition{Title: "中层", Parent: top.ID}, human, false))
	leaf := must(b.Create(Definition{Title: "叶子", Parent: mid.ID, Verify: VerifyNone}, human, false))
	must(b.Take(leaf.ID, dev, RoleDev, 0))
	must(b.Done(leaf.ID, dev, "ok", []string{"c1"}, nil))
	if s := must(b.Get(mid.ID)).Status; s != Verifying {
		t.Fatalf("mid: %s", s)
	}
	if s := must(b.Get(top.ID)).Status; s != Ready {
		t.Fatalf("top must wait for mid: %s", s)
	}
	must(b.Take(mid.ID, verifier, RoleVerify, 0))
	must(b.Pass(mid.ID, verifier, "", nil))
	if s := must(b.Get(top.ID)).Status; s != Verifying {
		t.Fatalf("top: %s", s)
	}
}

func TestParentRules(t *testing.T) {
	b, _ := newBoard(t)
	a := must(b.Create(Definition{Title: "A"}, human, false))
	child := must(b.Create(Definition{Title: "B", Parent: a.ID}, human, false))

	_, err := b.Create(Definition{Title: "x", Parent: "T-99"}, human, false)
	wantCode(t, err, ErrNotFound)
	_, err = b.SetParent(a.ID, child.ID, human)
	wantCode(t, err, ErrInvalid)
	_, err = b.SetParent(a.ID, a.ID, human)
	wantCode(t, err, ErrInvalid)
	_, err = b.SetParent(child.ID, "", dev)
	wantCode(t, err, ErrForbidden)

	// Edit keeps the parent even when the new definition leaves it out.
	if x := must(b.Edit(child.ID, Definition{Title: "B2"}, human, "改名")); x.Parent != a.ID {
		t.Fatalf("edit dropped the parent: %+v", x)
	}

	// A finished task can still be put under a parent (restoring history),
	// and that changes no states.
	old := must(b.Create(Definition{Title: "旧", Verify: VerifyNone}, human, false))
	must(b.Take(old.ID, dev, RoleDev, 0))
	must(b.Done(old.ID, dev, "ok", []string{"c1"}, nil))
	if x := must(b.SetParent(old.ID, a.ID, human)); x.Parent != a.ID || x.Status != Done {
		t.Fatalf("set parent: %+v", x)
	}
	if s := must(b.Get(a.ID)); s.Status != Ready || s.Children.Total != 2 || s.Children.Done != 1 {
		t.Fatalf("parent: %s %+v", s.Status, s.Children)
	}

	// No subtasks once the parent is under verification.
	must(b.Cancel(child.ID, human, ""))
	if s := must(b.Get(a.ID)).Status; s != Verifying {
		t.Fatalf("parent: %s", s)
	}
	_, err = b.Create(Definition{Title: "晚了", Parent: a.ID}, human, false)
	wantCode(t, err, ErrState)

	tops, _ := must2(b.List(Filter{Parent: "-"}))
	kids, _ := must2(b.List(Filter{Parent: a.ID}))
	if len(tops) != 1 || len(kids) != 2 {
		t.Fatalf("tops %d kids %d", len(tops), len(kids))
	}
	if list := must(b.Children(a.ID)); len(list) != 2 || list[0].ID != child.ID {
		t.Fatalf("children: %+v", list)
	}
}

func must2[A, B any](a A, b B, err error) (A, B) {
	if err != nil {
		panic(err)
	}
	return a, b
}

func TestParentWaitingElsewhereStillRollsUp(t *testing.T) {
	b, _ := newBoard(t)
	// A draft parent whose subtasks finish goes to verification when confirmed.
	draft := must(b.Create(Definition{Title: "草稿大任务"}, human, true))
	c := must(b.Create(Definition{Title: "子", Parent: draft.ID, Verify: VerifyNone}, human, false))
	must(b.Take(c.ID, dev, RoleDev, 0))
	must(b.Done(c.ID, dev, "ok", []string{"c1"}, nil))
	if s := must(b.Get(draft.ID)).Status; s != Draft {
		t.Fatalf("draft must wait for a person: %s", s)
	}
	if s := must(b.Confirm(draft.ID, human, "")).Status; s != Verifying {
		t.Fatalf("confirmed draft with finished subtasks: %s", s)
	}

}

func TestSetParentKeepsStatesConsistent(t *testing.T) {
	b, _ := newBoard(t)
	finished := must(b.Create(Definition{Title: "已完成的大任务", Verify: VerifyNone}, human, false))
	must(b.Take(finished.ID, dev, RoleDev, 0))
	must(b.Done(finished.ID, dev, "ok", []string{"c1"}, nil))
	open := must(b.Create(Definition{Title: "未结束"}, human, false))
	_, err := b.SetParent(open.ID, finished.ID, human)
	wantCode(t, err, ErrState)

	// Moving the last open subtask away lets the old parent verify as a whole.
	p := must(b.Create(Definition{Title: "大任务"}, human, false))
	done := must(b.Create(Definition{Title: "做完的", Parent: p.ID, Verify: VerifyNone}, human, false))
	stray := must(b.Create(Definition{Title: "放错了", Parent: p.ID}, human, false))
	must(b.Take(done.ID, dev, RoleDev, 0))
	must(b.Done(done.ID, dev, "ok", []string{"c1"}, nil))
	must(b.SetParent(stray.ID, "", human))
	if s := must(b.Get(p.ID)).Status; s != Verifying {
		t.Fatalf("old parent: %s", s)
	}

	// Moving open work under a parent someone develops hands that parent back.
	q := must(b.Create(Definition{Title: "另一个大任务"}, human, false))
	must(b.Take(q.ID, dev, RoleDev, 0))
	must(b.SetParent(stray.ID, q.ID, human))
	if x := must(b.Get(q.ID)); x.Status != Ready || x.Claim != nil || x.Children.Open != 1 {
		t.Fatalf("new parent: %+v", x)
	}

	// Setting the same parent again records nothing.
	before := len(must(b.Events(stray.ID, stray.CreatedAt)))
	must(b.SetParent(stray.ID, q.ID, human))
	if after := len(must(b.Events(stray.ID, stray.CreatedAt))); after != before {
		t.Fatalf("no-op wrote %d events", after-before)
	}
}
