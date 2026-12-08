package task

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	human    = Actor{"lin", Human}
	dev      = Actor{"agent-b", Agent}
	verifier = Actor{"agent-c", Agent}
	dispatch = Actor{"agent-a", Agent}
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newBoard(t *testing.T) (*Board, *clock) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	c := &clock{time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	s.Now = c.now
	b := s.Project("ael")
	b.Direction = func(ids []string) string {
		for _, id := range ids {
			if !strings.HasPrefix(id, "F") {
				return id + " is not a current focus item"
			}
		}
		return ""
	}
	return b, c
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if !IsCode(err, code) {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestCreateDraftRules(t *testing.T) {
	b, _ := newBoard(t)
	if x := must(b.Create(Definition{Title: "人建的任务"}, human, false)); x.Status != Ready || x.ID != "T-1" {
		t.Fatalf("human task: %+v", x)
	}
	if x := must(b.Create(Definition{Title: "没有方向"}, dispatch, false)); x.Status != Draft || x.DraftReason == "" {
		t.Fatalf("agent task without direction: %+v", x)
	}
	if x := must(b.Create(Definition{Title: "方向被排除", Direction: []string{"N1"}}, dispatch, false)); x.Status != Draft {
		t.Fatalf("agent task with excluded direction: %+v", x)
	}
	x := must(b.Create(Definition{Title: "对得上方向", Direction: []string{"F2"}}, dispatch, false))
	if x.Status != Ready || x.Verify != VerifyAgent {
		t.Fatalf("agent task with direction: %+v", x)
	}
	_, err := b.Create(Definition{Title: " "}, human, false)
	wantCode(t, err, ErrInvalid)
	_, err = b.Create(Definition{Title: "x", Origin: "T-99"}, human, false)
	wantCode(t, err, ErrNotFound)

	_, err = b.Confirm("T-2", dispatch, "")
	wantCode(t, err, ErrForbidden)
	if x := must(b.Confirm("T-2", human, "属于 F2")); x.Status != Ready || x.DraftReason != "" {
		t.Fatalf("confirmed: %+v", x)
	}
}

// A full loop with separate roles, a decision, bounces and the human inbox.
func TestLoop(t *testing.T) {
	b, c := newBoard(t)
	must(b.Create(Definition{Title: "低优先级", Direction: []string{"F3"}}, dispatch, false))
	tk := must(b.Create(Definition{Title: "批量验证", Direction: []string{"F2"}, Priority: 5, HumanVerify: true}, dispatch, false))

	next := must(b.Next(dev, RoleDev))
	if next == nil || next.ID != tk.ID {
		t.Fatalf("highest priority first: %+v", next)
	}
	must(b.Take(tk.ID, dev, RoleDev, time.Hour))
	_, err := b.Take(tk.ID, verifier, RoleDev, 0)
	wantCode(t, err, ErrClaimed)
	if n := must(b.Next(verifier, RoleDev)); n == nil || n.ID != "T-1" {
		t.Fatalf("other developers get the free task: %+v", n)
	}

	// A decision parks the task; the developer works on something else meanwhile.
	d := must(b.Ask(Decision{Task: tk.ID, Question: "批量接口按任务还是按检查项？", Options: []Option{{Key: "task", Title: "按任务"}, {Key: "check", Title: "按检查项"}}, Recommendation: "task", SuggestPersist: true}, dev))
	if x := must(b.Get(tk.ID)); x.Status != WaitingDecision || x.Claim != nil {
		t.Fatalf("waiting: %+v", x)
	}
	_, err = b.Decide(d.ID, dev, "task", "", true)
	wantCode(t, err, ErrForbidden)
	d = must(b.Decide(d.ID, human, "task", "人按任务验更自然", true))
	if !d.Persist || d.DecidedBy == nil {
		t.Fatalf("decided: %+v", d)
	}
	if x := must(b.Get(tk.ID)); x.Status != Ready {
		t.Fatalf("resumes to ready: %+v", x)
	}

	must(b.Take(tk.ID, dev, RoleDev, time.Hour))
	_, err = b.Done(tk.ID, verifier, "x", []string{"c1"}, nil)
	wantCode(t, err, ErrNotHolder)
	x := must(b.Done(tk.ID, dev, "加了批量接口；单测通过", []string{"abc123"}, nil))
	if x.Status != Verifying || x.Claim != nil || x.Commits[0] != "abc123" {
		t.Fatalf("after done: %+v", x)
	}

	// The verifier needs a brief before handing a human-verified task over.
	if n := must(b.Next(verifier, RoleVerify)); n == nil || n.ID != tk.ID {
		t.Fatalf("verify queue: %+v", n)
	}
	must(b.Take(tk.ID, verifier, RoleVerify, time.Hour))
	_, err = b.Pass(tk.ID, verifier, "ok", nil)
	wantCode(t, err, ErrInvalid)
	x = must(b.Pass(tk.ID, verifier, "接口行为符合验收条件", &Brief{What: "一次勾选多项", How: "收件箱勾三项点通过", Where: "/inbox"}))
	if x.Status != HumanVerify {
		t.Fatalf("to human inbox: %+v", x)
	}

	// The person sends it back once, then passes it.
	res := must(b.HumanReview([]Review{{Task: tk.ID, Pass: false, Note: "勾选后计数没更新"}, {Task: "T-1", Pass: true}}, human))
	if res[0].Status != Ready || res[1].Error == "" {
		t.Fatalf("batch results: %+v", res)
	}
	must(b.Take(tk.ID, dev, RoleDev, time.Hour))
	must(b.Done(tk.ID, dev, "修了计数", []string{"def456"}, nil))
	must(b.Take(tk.ID, verifier, RoleVerify, time.Hour))
	must(b.Pass(tk.ID, verifier, "", nil))
	c.add(time.Minute)
	res = must(b.HumanReview([]Review{{Task: tk.ID, Pass: true}}, human))
	x = must(b.Get(tk.ID))
	if res[0].Status != Done || x.DoneAt == nil || x.Bounces != 1 || len(x.Commits) != 2 {
		t.Fatalf("done: %+v", x)
	}

	events := must(b.Events(tk.ID, time.Time{}))
	kinds := []string{}
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); got != "create,take,ask,decide,take,done,take,pass,back,take,done,take,pass,verified" {
		t.Fatalf("history: %s", got)
	}
}

func TestBouncesEscalate(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "反复失败"}, human, false))
	for i := 1; i <= MaxBounces; i++ {
		must(b.Take(tk.ID, dev, RoleDev, 0))
		must(b.Done(tk.ID, dev, "试一下", []string{"c1"}, nil))
		must(b.Take(tk.ID, verifier, RoleVerify, 0))
		must(b.Back(tk.ID, verifier, "还是不对"))
	}
	x := must(b.Get(tk.ID))
	if x.Status != WaitingDecision || x.Bounces != MaxBounces {
		t.Fatalf("escalated: %+v", x)
	}
	open := must(b.Decisions(DecisionOpen))
	if len(open) != 1 || !open[0].Auto || open[0].Task != tk.ID {
		t.Fatalf("auto decision: %+v", open)
	}
	if n := must(b.Next(dev, RoleDev)); n != nil {
		t.Fatalf("escalated task must not be offered: %+v", n)
	}
	_, err := b.Decide(open[0].ID, human, "whatever", "", false)
	wantCode(t, err, ErrInvalid)
	must(b.Decide(open[0].ID, human, ChoiceContinue, "我改了验收条件", false))
	if x = must(b.Get(tk.ID)); x.Status != Ready || x.Bounces != 0 {
		t.Fatalf("continued: %+v", x)
	}
}

func TestClaimExpiresAndRelease(t *testing.T) {
	b, c := newBoard(t)
	tk := must(b.Create(Definition{Title: "x"}, human, false))
	must(b.Take(tk.ID, dev, RoleDev, time.Hour))
	c.add(2 * time.Hour)
	if n := must(b.Next(verifier, RoleDev)); n == nil || n.ID != tk.ID {
		t.Fatal("expired claim is free again")
	}
	must(b.Take(tk.ID, verifier, RoleDev, time.Hour))
	_, err := b.Done(tk.ID, dev, "late", []string{"c1"}, nil)
	wantCode(t, err, ErrNotHolder)
	if x := must(b.Release(tk.ID, verifier, "换别的做")); x.Status != Ready || x.Claim != nil {
		t.Fatalf("released: %+v", x)
	}
}

func TestVerifyNoneAndProjectDecision(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "改错字", Verify: VerifyNone}, human, false))
	must(b.Take(tk.ID, dev, RoleDev, 0))
	if x := must(b.Done(tk.ID, dev, "改了", []string{"c1"}, nil)); x.Status != Done {
		t.Fatalf("verify none goes to done: %+v", x)
	}
	d := must(b.Ask(Decision{Question: "F4 和 F5 是否调换顺序？"}, dispatch))
	if d.Task != "" || d.Status != DecisionOpen {
		t.Fatalf("project decision: %+v", d)
	}
	must(b.Decide(d.ID, human, "不换", "", false))
	_, err := b.Ask(Decision{Task: tk.ID, Question: "?"}, dev)
	wantCode(t, err, ErrState)
	_, err = b.Back(tk.ID, human, "done 任务的反馈走新任务")
	wantCode(t, err, ErrState)
}

func TestListAndProjectsAreSeparate(t *testing.T) {
	b, _ := newBoard(t)
	must(b.Create(Definition{Title: "规范编辑", Direction: []string{"F7"}}, dispatch, false))
	must(b.Create(Definition{Title: "收件箱"}, human, false))
	other := b.store.Project("other")
	must(other.Create(Definition{Title: "别的项目"}, human, false))

	all, total := listT(t, b, Filter{})
	if total != 2 || len(all) != 2 {
		t.Fatalf("project isolation: %d", total)
	}
	if got, _ := listT(t, b, Filter{Direction: "F7"}); len(got) != 1 || got[0].Title != "规范编辑" {
		t.Fatalf("direction filter: %+v", got)
	}
	if got, _ := listT(t, b, Filter{Text: "收件"}); len(got) != 1 {
		t.Fatalf("text filter: %+v", got)
	}
	if got, n := listT(t, b, Filter{Limit: 1, Offset: 1}); len(got) != 1 || n != 2 {
		t.Fatalf("paging: %d %d", len(got), n)
	}
	if x := must(other.Get("T-1")); x.Title != "别的项目" {
		t.Fatalf("ids are per project: %+v", x)
	}
}

func listT(t *testing.T, b *Board, f Filter) ([]Task, int) {
	t.Helper()
	l, n, err := b.List(f)
	if err != nil {
		t.Fatal(err)
	}
	return l, n
}

// Many agents racing for the same task: exactly one wins.
func TestConcurrentTake(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "抢"}, human, false))
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := b.Take(tk.ID, Actor{Name: "agent-" + string(rune('a'+i)), Kind: Agent}, RoleDev, 0); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			} else if !IsCode(err, ErrClaimed) {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("winners: %d", won)
	}
}

func TestImport(t *testing.T) {
	b, _ := newBoard(t)
	done := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	in := Imported{Definition: Definition{Title: "旧任务", Ref: "v2:old"}, Status: Done, Summary: "做完了", DoneAt: &done}
	_, _, err := b.Import(in, dev)
	wantCode(t, err, ErrForbidden)
	x, created, err := b.Import(in, human)
	if err != nil || !created || x.Status != Done || !x.DoneAt.Equal(done) || x.Summary != "做完了" {
		t.Fatalf("import: %+v %v %v", x, created, err)
	}
	again, created, err := b.Import(in, human)
	if err != nil || created || again.ID != x.ID {
		t.Fatalf("re-import must be idempotent: %+v %v %v", again, created, err)
	}
	_, _, err = b.Import(Imported{Definition: Definition{Title: "x"}, Status: Ready}, human)
	wantCode(t, err, ErrInvalid)
	_, _, err = b.Import(Imported{Definition: Definition{Title: "x", Ref: "v2:x"}, Status: Developing}, human)
	wantCode(t, err, ErrInvalid)
	v, _, _ := b.Import(Imported{Definition: Definition{Title: "待验证", Ref: "v2:v"}, Status: Verifying}, human)
	if n := must(b.Next(verifier, RoleVerify)); n == nil || n.ID != v.ID {
		t.Fatalf("imported verifying task is in the verify queue: %+v", n)
	}
}

// A person who has checked the work can pass a task still waiting for agent
// verification, even while a verifier holds it; the loop does not stall.
func TestHumanPassesVerifying(t *testing.T) {
	b, _ := newBoard(t)
	tk := must(b.Create(Definition{Title: "人直接验", Direction: []string{"F2"}, HumanVerify: true}, dispatch, false))
	must(b.Take(tk.ID, dev, RoleDev, time.Hour))
	must(b.Done(tk.ID, dev, "做完了", []string{"c1"}, nil))
	must(b.Take(tk.ID, verifier, RoleVerify, time.Hour))

	_, err := b.HumanReview([]Review{{Task: tk.ID, Pass: true}}, verifier)
	wantCode(t, err, ErrForbidden)
	res := must(b.HumanReview([]Review{{Task: tk.ID, Pass: true, Note: "我自己验过了"}}, human))
	x := must(b.Get(tk.ID))
	if res[0].Status != Done || x.DoneAt == nil || x.Claim != nil {
		t.Fatalf("passed by a person: %+v %+v", res, x)
	}

	other := must(b.Create(Definition{Title: "人直接退回", Direction: []string{"F2"}}, dispatch, false))
	must(b.Take(other.ID, dev, RoleDev, time.Hour))
	must(b.Done(other.ID, dev, "做完了", []string{"c1"}, nil))
	res = must(b.HumanReview([]Review{{Task: other.ID, Pass: false, Note: "按钮没反应"}}, human))
	if res[0].Status != Ready {
		t.Fatalf("sent back by a person: %+v", res)
	}
	res = must(b.HumanReview([]Review{{Task: other.ID, Pass: true}}, human))
	if res[0].Error == "" {
		t.Fatalf("a ready task cannot be verified: %+v", res)
	}
}
