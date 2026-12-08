package task

import (
	"fmt"
	"strings"
	"time"
)

// DefaultVerifyBacklog is how many tasks may wait for agent verification
// before developers stop starting new work and the loop catches up.
const DefaultVerifyBacklog = 5

// Finish is what a developer reports with done.
type Finish struct {
	Summary string
	Commits []string
	Branch  string
	// NoCommit says the task changed no files, so there is nothing to commit.
	NoCommit bool
	Brief    *Brief
}

// Verdict is what a verifier reports with pass or back.
type Verdict struct {
	Note      string
	Brief     *Brief
	Checks    []Check
	Uncovered []string
	Evidence  []string
}

func (v Verdict) empty() bool {
	return len(v.Checks) == 0 && len(v.Uncovered) == 0 && len(v.Evidence) == 0
}

func cleanVerdict(v *Verdict) error {
	for i := range v.Checks {
		c := &v.Checks[i]
		c.Name, c.Detail = strings.TrimSpace(c.Name), strings.TrimSpace(c.Detail)
		c.Result = strings.ToLower(strings.TrimSpace(c.Result))
		if c.Name == "" {
			return errf(ErrInvalid, "every check needs a name")
		}
		switch c.Result {
		case CheckPass, CheckFail, CheckSkip:
		default:
			return errf(ErrInvalid, "check %q: result must be pass, fail or skip", c.Name)
		}
	}
	v.Uncovered = appendNew(nil, v.Uncovered)
	v.Evidence = appendNew(nil, v.Evidence)
	return nil
}

func (b *Board) record(t *Task, actor Actor, pass bool, v Verdict) {
	if v.empty() {
		return
	}
	t.Verification = &Verification{Pass: pass, Checks: v.Checks, Uncovered: v.Uncovered, Evidence: v.Evidence, By: actor, At: b.now()}
}

// cleanRefs trims the dependency and location fields of a definition.
func cleanRefs(d *Definition) {
	d.DependsOn = appendNew(nil, d.DependsOn)
	d.VerifyOn = strings.TrimSpace(d.VerifyOn)
}

// checkDeps makes sure every dependency exists and none of them leads back
// to the task itself; a cycle would leave all of its tasks waiting forever.
func checkDeps(q queryer, project, self string, deps []string) error {
	seen := map[string]bool{}
	var walk func(ids []string) error
	walk = func(ids []string) error {
		for _, id := range ids {
			if self != "" && id == self {
				return errf(ErrInvalid, "task %s would depend on itself", self)
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			t, err := getTask(q, project, id)
			if err != nil {
				return err
			}
			if err := walk(t.DependsOn); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(deps)
}

// waitingOn returns the dependencies of t that are not done yet.
func waitingOn(q queryer, project string, t *Task) ([]string, error) {
	var open []string
	for _, id := range t.DependsOn {
		d, err := getTask(q, project, id)
		if err != nil {
			if IsCode(err, ErrNotFound) {
				open = append(open, id)
				continue
			}
			return nil, err
		}
		if d.Status != Done {
			open = append(open, id)
		}
	}
	return open, nil
}

func (b *Board) noOpenDeps(q queryer, t *Task) error {
	open, err := waitingOn(q, b.project, t)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return errf(ErrState, "task %s waits for %s to be done", t.ID, strings.Join(open, ", "))
	}
	return nil
}

// NextResult is the answer to next: a task, or a note on why there is none
// when the reason is not simply an empty queue.
type NextResult struct {
	Task *Task  `json:"task"`
	Note string `json:"note,omitempty"`
}

// verifying counts tasks that wait for agent verification.
func (b *Board) verifying(q queryer) (int, error) {
	var n int
	err := q.QueryRow("SELECT COUNT(*) FROM tasks WHERE project=? AND status=?", b.project, string(Verifying)).Scan(&n)
	return n, err
}

func (b *Board) backlogLimit() int {
	if b.VerifyBacklog > 0 {
		return b.VerifyBacklog
	}
	return DefaultVerifyBacklog
}

// NextFor returns the task the actor should work on in the given role.
// Tasks the actor already holds come first, then by priority and age.
//
// Developers skip tasks whose dependencies are not done. While the
// verification backlog is full they only get rework and work they already
// hold, so the loop does not pile up unverified changes.
//
// Verifiers get tasks without a place, plus those whose place is on.
func (b *Board) NextFor(actor Actor, role Role, on string) (NextResult, error) {
	var statuses []Status
	switch role {
	case RoleDev:
		statuses = []Status{Ready, Developing}
	case RoleVerify:
		statuses = []Status{Verifying}
	default:
		return NextResult{}, errf(ErrInvalid, "next needs role dev or verify")
	}
	on = strings.TrimSpace(on)
	args := []any{b.project}
	for _, s := range statuses {
		args = append(args, string(s))
	}
	rows, err := b.store.db.Query("SELECT body FROM tasks WHERE project=? AND status IN ("+placeholders(len(statuses))+") ORDER BY priority DESC, created, id", args...)
	if err != nil {
		return NextResult{}, err
	}
	tasks, err := scanTasks(rows)
	if err != nil {
		return NextResult{}, err
	}
	stats, err := childStats(b.store.db, b.project)
	if err != nil {
		return NextResult{}, err
	}
	full := false
	if role == RoleDev {
		n, err := b.verifying(b.store.db)
		if err != nil {
			return NextResult{}, err
		}
		full = n >= b.backlogLimit()
	}
	now := b.now()
	var free *Task
	held, blocked := false, 0
	for i := range tasks {
		t := &tasks[i]
		t.Children = stats[t.ID]
		if t.Children != nil && t.Children.Open > 0 {
			continue // waits for its subtasks
		}
		if role == RoleVerify && t.VerifyOn != "" && t.VerifyOn != on {
			continue // has to be verified somewhere else
		}
		if role == RoleDev {
			open, err := waitingOn(b.store.db, b.project, t)
			if err != nil {
				return NextResult{}, err
			}
			if len(open) > 0 {
				blocked++
				continue
			}
		}
		if t.heldBy(actor, role, now) {
			return NextResult{Task: t}, nil
		}
		if free != nil || t.claimedByOther(actor, now) {
			continue
		}
		if full && t.Status == Ready && t.Bounces == 0 {
			held = true
			continue // new work waits until verification catches up
		}
		free = t
	}
	res := NextResult{Task: free}
	if free == nil {
		switch {
		case held:
			res.Note = fmt.Sprintf("待验证的任务已有 %d 个以上，先不开始新任务，等验证跟上。", b.backlogLimit())
		case blocked > 0:
			res.Note = fmt.Sprintf("有 %d 个任务在等依赖的任务完成。", blocked)
		}
	}
	return res, nil
}

// Rework is a task sent back to development, with the latest reason.
type Rework struct {
	Task   *Task  `json:"task"`
	Reason string `json:"reason"`
}

// Blocked is a task that waits for other tasks.
type Blocked struct {
	Task    *Task    `json:"task"`
	Waiting []string `json:"waiting"`
	// Stuck lists dependencies that were cancelled, so waiting will not help.
	Stuck []string `json:"stuck,omitempty"`
}

// Overview is what a dispatcher reads before deciding what to do next. It
// lists facts and plain advice; the dispatcher still makes the calls.
type Overview struct {
	Counts        map[Status]int `json:"counts"`
	Rework        []Rework       `json:"rework"`
	Blocked       []Blocked      `json:"blocked"`
	Stale         []*Task        `json:"stale"`
	Verifying     int            `json:"verifying"`
	VerifyBacklog int            `json:"verify_backlog"`
	VerifyOn      map[string]int `json:"verify_on,omitempty"`
	Paused        bool           `json:"paused"`
	OpenDecisions int            `json:"open_decisions"`
	Advice        []string       `json:"advice"`
}

// Dispatch summarises the board for the dispatch role.
func (b *Board) Dispatch() (*Overview, error) {
	all, _, err := b.List(Filter{})
	if err != nil {
		return nil, err
	}
	byID := map[string]*Task{}
	for i := range all {
		byID[all[i].ID] = &all[i]
	}
	o := &Overview{Counts: map[Status]int{}, Rework: []Rework{}, Blocked: []Blocked{}, Stale: []*Task{}, VerifyBacklog: b.backlogLimit(), VerifyOn: map[string]int{}}
	now := b.now()
	for i := range all {
		t := &all[i]
		o.Counts[t.Status]++
		switch t.Status {
		case Verifying:
			o.Verifying++
			if t.VerifyOn != "" {
				o.VerifyOn[t.VerifyOn]++
			}
		case Developing:
			if t.Claim == nil || !t.Claim.Until.After(now) {
				o.Stale = append(o.Stale, t)
			}
		}
		if t.Status != Ready && t.Status != Developing {
			continue
		}
		if t.Status == Ready && t.Bounces > 0 {
			o.Rework = append(o.Rework, Rework{Task: t, Reason: b.lastBack(t.ID)})
		}
		if len(t.DependsOn) > 0 {
			bl := Blocked{Task: t}
			for _, id := range t.DependsOn {
				d := byID[id]
				switch {
				case d == nil || d.Status == Cancelled:
					bl.Stuck = append(bl.Stuck, id)
					bl.Waiting = append(bl.Waiting, id)
				case d.Status != Done:
					bl.Waiting = append(bl.Waiting, id)
				}
			}
			if len(bl.Waiting) > 0 {
				o.Blocked = append(o.Blocked, bl)
			}
		}
	}
	if len(o.VerifyOn) == 0 {
		o.VerifyOn = nil
	}
	ds, err := b.Decisions(DecisionOpen)
	if err != nil {
		return nil, err
	}
	o.OpenDecisions = len(ds)
	o.Paused = o.Verifying >= o.VerifyBacklog
	o.Advice = advise(o)
	return o, nil
}

func (b *Board) lastBack(id string) string {
	evs, err := b.Events(id, time.Time{})
	if err != nil {
		return ""
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == "back" {
			return evs[i].Note
		}
	}
	return ""
}

func advise(o *Overview) []string {
	var out []string
	if o.Paused {
		out = append(out, fmt.Sprintf("待验证 %d 个，已到上限 %d：开发者只会领到返工和手上的任务。先让验证跟上，不要再拆新任务。", o.Verifying, o.VerifyBacklog))
	}
	if len(o.Rework) > 0 {
		out = append(out, fmt.Sprintf("%d 个任务被退回：把退回原因交给开发者，优先处理。", len(o.Rework)))
	}
	for _, bl := range o.Blocked {
		if len(bl.Stuck) > 0 {
			out = append(out, fmt.Sprintf("%s 依赖的 %s 已取消或不存在：调整依赖，或用 ael decide ask 问人。", bl.Task.ID, strings.Join(bl.Stuck, ", ")))
		}
	}
	if len(o.Stale) > 0 {
		ids := make([]string, len(o.Stale))
		for i, t := range o.Stale {
			ids[i] = t.ID
		}
		out = append(out, fmt.Sprintf("%s 开发中但领取已过期：开发者可能中断了，可以重新派发。", strings.Join(ids, ", ")))
	}
	if n := o.Counts[HumanVerify]; n > 0 {
		out = append(out, fmt.Sprintf("%d 个任务等人工验证。", n))
	}
	if o.OpenDecisions > 0 {
		out = append(out, fmt.Sprintf("%d 个决策等人处理；相关任务人决定后会回到队列。", o.OpenDecisions))
	}
	if n := o.Counts[Draft]; n > 0 {
		out = append(out, fmt.Sprintf("%d 个草稿等人确认。", n))
	}
	if !o.Paused && o.Counts[Ready] == 0 && o.Counts[Developing] == 0 && len(o.Rework) == 0 {
		out = append(out, "没有待开发的任务：按方向的近期重点拆新任务。")
	}
	return out
}
