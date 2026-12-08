package task

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// MaxBounces is how often a task may be sent back before a person has to
// decide how to continue.
const MaxBounces = 3

// DefaultClaim is how long a take holds a task unless the caller asks otherwise.
const DefaultClaim = 2 * time.Hour

// DirectionCheck validates direction references against the project's
// direction anchor. It returns an empty string when they are acceptable, or a
// reason that puts the task into draft.
type DirectionCheck func(ids []string) string

// Board is the task board of one project.
type Board struct {
	store   *Store
	project string
	// Direction is consulted when an agent creates a task. Without it, an
	// agent task that names no direction item becomes a draft.
	Direction DirectionCheck
	// VerifyBacklog caps how many tasks may wait for agent verification
	// before developers stop starting new work; 0 means DefaultVerifyBacklog.
	VerifyBacklog int
}

func (b *Board) now() time.Time { return b.store.Now() }

// mutate loads a task, applies fn and stores the result with one event.
func (b *Board) mutate(id string, actor Actor, kind string, fn func(tx *sql.Tx, t *Task, e *Event) error) (*Task, error) {
	var out *Task
	err := b.store.write(func(tx *sql.Tx) error {
		t, err := getTask(tx, b.project, id)
		if err != nil {
			return err
		}
		from := t.Status
		e := Event{Task: id, At: b.now(), Actor: actor, Kind: kind, From: t.Status}
		if err := fn(tx, t, &e); err != nil {
			return err
		}
		e.To = t.Status
		if e.To == e.From {
			e.To, e.From = "", ""
		}
		t.UpdatedAt = e.At
		if err := putTask(tx, b.project, t); err != nil {
			return err
		}
		out = t
		if err := addEvent(tx, b.project, e); err != nil {
			return err
		}
		if from.Open() && !t.Status.Open() && t.Parent != "" {
			return b.rollUp(tx, t.Parent)
		}
		return nil
	})
	if err == nil {
		err = b.fill(b.store.db, out)
	}
	return out, err
}

func validActor(a Actor) error {
	if strings.TrimSpace(a.Name) == "" || (a.Kind != Human && a.Kind != Agent) {
		return errf(ErrInvalid, "actor needs a name and kind human or agent")
	}
	return nil
}

func requireHuman(a Actor, what string) error {
	if a.Kind != Human {
		return errf(ErrForbidden, "only a person can %s", what)
	}
	return nil
}

func cleanDefinition(d *Definition) error {
	d.Title = strings.TrimSpace(d.Title)
	if d.Title == "" {
		return errf(ErrInvalid, "title is required")
	}
	switch d.Verify {
	case "":
		d.Verify = VerifyAgent
	case VerifyAgent, VerifyNone:
	default:
		return errf(ErrInvalid, "verify must be agent or none")
	}
	cleanRefs(d)
	return nil
}

// Create adds a task. A person's task is ready unless asked to be a draft.
// An agent's task is ready only if it names direction items that pass the
// direction check; otherwise it waits as a draft for a person.
func (b *Board) Create(def Definition, actor Actor, draft bool) (*Task, error) {
	if err := validActor(actor); err != nil {
		return nil, err
	}
	if err := cleanDefinition(&def); err != nil {
		return nil, err
	}
	def.Parent = strings.TrimSpace(def.Parent)
	if def.Parent != "" && len(def.Direction) == 0 {
		// A subtask serves what its parent serves unless it says otherwise.
		if p, err := b.Get(def.Parent); err == nil {
			def.Direction = slices.Clone(p.Direction)
		}
	}
	now := b.now()
	t := &Task{Definition: def, Status: Ready, CreatedBy: actor, CreatedAt: now, UpdatedAt: now}
	switch {
	case draft:
		t.Status, t.DraftReason = Draft, "按要求作为草稿创建"
	case actor.Kind == Agent && len(def.Direction) == 0:
		t.Status, t.DraftReason = Draft, "没有对应的方向条目"
	case actor.Kind == Agent && b.Direction != nil:
		if reason := b.Direction(def.Direction); reason != "" {
			t.Status, t.DraftReason = Draft, reason
		}
	}
	err := b.store.write(func(tx *sql.Tx) error {
		if def.Origin != "" {
			if _, err := getTask(tx, b.project, def.Origin); err != nil {
				return err
			}
		}
		if err := checkDeps(tx, b.project, "", def.DependsOn); err != nil {
			return err
		}
		var parent *Task
		if def.Parent != "" {
			p, err := checkParent(tx, b.project, "", def.Parent)
			if err != nil {
				return err
			}
			switch p.Status {
			case Draft, Ready, Developing:
			default:
				return errf(ErrState, "task %s is %s; subtasks are added before it goes to verification", p.ID, p.Status)
			}
			parent = p
		}
		id, err := nextID(tx, b.project, "task", "T")
		if err != nil {
			return err
		}
		t.ID = id
		if err := putTask(tx, b.project, t); err != nil {
			return err
		}
		if err := addEvent(tx, b.project, Event{Task: id, At: now, Actor: actor, Kind: "create", To: t.Status, Note: t.DraftReason}); err != nil {
			return err
		}
		if parent == nil {
			return nil
		}
		// The parent now waits for its children; whoever held it lets go.
		e := Event{Task: parent.ID, At: now, Actor: actor, Kind: "split", Note: "新增子任务 " + id + " " + t.Title}
		if parent.Status == Developing {
			e.From, e.To = Developing, Ready
			parent.Status = Ready
		}
		parent.Claim, parent.UpdatedAt = nil, now
		if err := putTask(tx, b.project, parent); err != nil {
			return err
		}
		return addEvent(tx, b.project, e)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Imported describes a task brought in from elsewhere, such as AEL v2.
type Imported struct {
	Definition
	Status      Status     `json:"status"`
	DraftReason string     `json:"draft_reason,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	DoneAt      *time.Time `json:"done_at,omitempty"`
	Note        string     `json:"note,omitempty"`
}

// Import adds a task in a given state. Only people import, every import
// needs a Ref, and importing the same Ref again returns the existing task.
func (b *Board) Import(in Imported, actor Actor) (*Task, bool, error) {
	if err := requireHuman(actor, "import tasks"); err != nil {
		return nil, false, err
	}
	if err := cleanDefinition(&in.Definition); err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(in.Ref) == "" {
		return nil, false, errf(ErrInvalid, "imported tasks need a ref")
	}
	switch in.Status {
	case Draft, Ready, Verifying, Done, Cancelled:
	default:
		return nil, false, errf(ErrInvalid, "imported tasks start as draft, ready, verifying, done or cancelled")
	}
	now := b.now()
	if in.CreatedAt.IsZero() {
		in.CreatedAt = now
	}
	t := &Task{Definition: in.Definition, Status: in.Status, Summary: in.Summary, CreatedBy: actor, CreatedAt: in.CreatedAt, UpdatedAt: now}
	if in.Status == Draft {
		t.DraftReason = in.DraftReason
	}
	if in.Status == Done || in.Status == Cancelled {
		t.DoneAt = in.DoneAt
		if t.DoneAt == nil {
			t.DoneAt = &now
		}
	}
	created := true
	err := b.store.write(func(tx *sql.Tx) error {
		rows, err := tx.Query("SELECT body FROM tasks WHERE project=?", b.project)
		if err != nil {
			return err
		}
		all, err := scanTasks(rows)
		if err != nil {
			return err
		}
		for i := range all {
			if all[i].Ref == in.Ref {
				t, created = &all[i], false
				return nil
			}
		}
		if in.Parent != "" {
			if _, err := checkParent(tx, b.project, "", in.Parent); err != nil {
				return err
			}
		}
		id, err := nextID(tx, b.project, "task", "T")
		if err != nil {
			return err
		}
		t.ID = id
		if err := putTask(tx, b.project, t); err != nil {
			return err
		}
		return addEvent(tx, b.project, Event{Task: id, At: now, Actor: actor, Kind: "import", To: t.Status, Note: strings.TrimSpace(in.Ref + " " + in.Note)})
	})
	if err != nil {
		return nil, false, err
	}
	return t, created, nil
}

// Get returns one task.
func (b *Board) Get(id string) (*Task, error) {
	t, err := getTask(b.store.db, b.project, id)
	if err != nil {
		return nil, err
	}
	return t, b.fill(b.store.db, t)
}

// Edit replaces the definition of an open task. Only people edit.
func (b *Board) Edit(id string, def Definition, actor Actor, reason string) (*Task, error) {
	if err := requireHuman(actor, "edit a task"); err != nil {
		return nil, err
	}
	if err := cleanDefinition(&def); err != nil {
		return nil, err
	}
	return b.mutate(id, actor, "edit", func(tx *sql.Tx, t *Task, e *Event) error {
		if !t.Status.Open() {
			return errf(ErrState, "task %s is %s", id, t.Status)
		}
		if err := checkDeps(tx, b.project, id, def.DependsOn); err != nil {
			return err
		}
		def.Parent = t.Parent
		t.Definition = def
		e.Note = reason
		return nil
	})
}

// Confirm moves a draft to ready.
func (b *Board) Confirm(id string, actor Actor, note string) (*Task, error) {
	if err := requireHuman(actor, "confirm a draft"); err != nil {
		return nil, err
	}
	return b.mutate(id, actor, "confirm", func(tx *sql.Tx, t *Task, e *Event) error {
		if t.Status != Draft {
			return errf(ErrState, "task %s is %s, not draft", id, t.Status)
		}
		t.Status, t.DraftReason = Ready, ""
		e.Note = note
		// A draft whose subtasks have all finished goes straight to verification.
		stats, err := childStats(tx, b.project, t.ID)
		if err != nil {
			return err
		}
		if c := stats[t.ID]; c != nil && c.Open == 0 && c.Done > 0 {
			t.Status = Verifying
			e.Note = strings.TrimSpace(note + " 子任务已全部结束，进入整体验收")
		}
		return nil
	})
}

// Cancel stops an open task and withdraws nothing else; open decisions on
// the task stay visible but no longer resume it.
func (b *Board) Cancel(id string, actor Actor, reason string) (*Task, error) {
	if err := requireHuman(actor, "cancel a task"); err != nil {
		return nil, err
	}
	return b.mutate(id, actor, "cancel", func(_ *sql.Tx, t *Task, e *Event) error {
		if !t.Status.Open() {
			return errf(ErrState, "task %s is %s", id, t.Status)
		}
		t.Status, t.Claim = Cancelled, nil
		e.Note = reason
		return nil
	})
}

// Next returns the task the actor should work on in the given role, or nil.
// See NextFor.
func (b *Board) Next(actor Actor, role Role) (*Task, error) {
	r, err := b.NextFor(actor, role, "")
	return r.Task, err
}

// Take claims a task for a role. Taking again extends the claim. A ready
// task becomes developing; a verifying task stays verifying.
func (b *Board) Take(id string, actor Actor, role Role, hold time.Duration) (*Task, error) {
	if err := validActor(actor); err != nil {
		return nil, err
	}
	if hold <= 0 {
		hold = DefaultClaim
	}
	return b.mutate(id, actor, "take", func(tx *sql.Tx, t *Task, e *Event) error {
		now := b.now()
		if err := b.noOpenChildren(tx, t, "take it"); err != nil {
			return err
		}
		switch {
		case role == RoleDev && (t.Status == Ready || t.Status == Developing):
			if err := b.noOpenDeps(tx, t); err != nil {
				return err
			}
			t.Status = Developing
		case role == RoleVerify && t.Status == Verifying:
		default:
			return errf(ErrState, "task %s is %s; role %s cannot take it", id, t.Status, role)
		}
		if t.claimedByOther(actor, now) {
			return errf(ErrClaimed, "task %s is held by %s until %s", id, t.Claim.Actor.Name, t.Claim.Until.Format(time.RFC3339))
		}
		t.Claim = &Claim{Actor: actor, Role: role, Until: now.Add(hold)}
		e.Note = string(role)
		return nil
	})
}

// Release gives a task back without finishing it.
func (b *Board) Release(id string, actor Actor, note string) (*Task, error) {
	return b.mutate(id, actor, "release", func(_ *sql.Tx, t *Task, e *Event) error {
		if t.Claim == nil || t.Claim.Actor != actor {
			return errf(ErrNotHolder, "task %s is not held by %s", id, actor.Name)
		}
		if t.Status == Developing {
			t.Status = Ready
		}
		t.Claim = nil
		e.Note = note
		return nil
	})
}

func (b *Board) holding(t *Task, actor Actor, role Role) error {
	if !t.heldBy(actor, role, b.now()) {
		return errf(ErrNotHolder, "task %s is not held by %s as %s; take it first", t.ID, actor.Name, role)
	}
	return nil
}

// finish moves a task past its last agent stage: to the human inbox if
// it asks for human verification, otherwise to done.
func (b *Board) finish(t *Task, brief *Brief) error {
	if brief != nil {
		t.Brief = brief
	}
	if t.HumanVerify {
		if t.Brief == nil || strings.TrimSpace(t.Brief.What) == "" {
			return errf(ErrInvalid, "task %s needs human verification: give a brief saying what to verify, how and where", t.ID)
		}
		t.Status = HumanVerify
		return nil
	}
	now := b.now()
	t.Status, t.DoneAt = Done, &now
	return nil
}

// Done reports development as finished. The summary is what changed, how it
// was checked and what is still missing; commits are references only.
func (b *Board) Done(id string, actor Actor, summary string, commits []string, brief *Brief) (*Task, error) {
	return b.DoneWith(id, actor, Finish{Summary: summary, Commits: commits, Brief: brief})
}

// DoneWith reports development as finished. The work has to be committed so
// a verifier can check exactly that change; a task that changed no files says
// so with NoCommit.
func (b *Board) DoneWith(id string, actor Actor, f Finish) (*Task, error) {
	if strings.TrimSpace(f.Summary) == "" {
		return nil, errf(ErrInvalid, "summary is required")
	}
	f.Commits = appendNew(nil, f.Commits)
	if len(f.Commits) == 0 && !f.NoCommit {
		return nil, errf(ErrInvalid, "commit is required: commit the work on its branch, push it, and pass --commit (use --no-commit when the task changed no files)")
	}
	return b.mutate(id, actor, "done", func(_ *sql.Tx, t *Task, e *Event) error {
		if t.Status != Developing {
			return errf(ErrState, "task %s is %s, not developing", id, t.Status)
		}
		if err := b.holding(t, actor, RoleDev); err != nil {
			return err
		}
		t.Claim, t.Summary = nil, f.Summary
		t.Commits = appendNew(t.Commits, f.Commits)
		if br := strings.TrimSpace(f.Branch); br != "" {
			t.Branch = br
		}
		e.Note, e.Commits = f.Summary, f.Commits
		if t.Verify == VerifyAgent {
			if f.Brief != nil {
				t.Brief = f.Brief
			}
			t.Status = Verifying
			return nil
		}
		return b.finish(t, f.Brief)
	})
}

// Pass records a successful agent verification.
func (b *Board) Pass(id string, actor Actor, note string, brief *Brief) (*Task, error) {
	return b.PassWith(id, actor, Verdict{Note: note, Brief: brief})
}

// PassWith records a successful agent verification with what was checked.
// A failed check cannot pass: send the task back instead.
func (b *Board) PassWith(id string, actor Actor, v Verdict) (*Task, error) {
	if err := cleanVerdict(&v); err != nil {
		return nil, err
	}
	for _, c := range v.Checks {
		if c.Result == CheckFail {
			return nil, errf(ErrInvalid, "check %q failed: send the task back with ael task back instead of passing it", c.Name)
		}
	}
	note, brief := v.Note, v.Brief
	return b.mutate(id, actor, "pass", func(tx *sql.Tx, t *Task, e *Event) error {
		if t.Status != Verifying {
			return errf(ErrState, "task %s is %s, not verifying", id, t.Status)
		}
		if err := b.noOpenChildren(tx, t, "verify it"); err != nil {
			return err
		}
		if err := b.holding(t, actor, RoleVerify); err != nil {
			return err
		}
		t.Claim = nil
		e.Note = note
		b.record(t, actor, true, v)
		return b.finish(t, brief)
	})
}

// Back sends a task back to development with a reason. The verifier who
// holds it, or any person, may do so. Feedback on a done task becomes a new
// task with Origin set instead. After MaxBounces the task waits for a
// person to decide how to continue.
func (b *Board) Back(id string, actor Actor, reason string) (*Task, error) {
	return b.BackWith(id, actor, reason, Verdict{})
}

// BackWith sends a task back with the checks that led to it.
func (b *Board) BackWith(id string, actor Actor, reason string, v Verdict) (*Task, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, errf(ErrInvalid, "reason is required")
	}
	if err := cleanVerdict(&v); err != nil {
		return nil, err
	}
	return b.mutate(id, actor, "back", func(tx *sql.Tx, t *Task, e *Event) error {
		switch {
		case t.Status == Verifying && actor.Kind == Agent:
			if err := b.holding(t, actor, RoleVerify); err != nil {
				return err
			}
		case actor.Kind == Human && (t.Status == Verifying || t.Status == HumanVerify):
		default:
			return errf(ErrState, "task %s is %s; it cannot be sent back by %s", id, t.Status, actor.Kind)
		}
		t.Claim = nil
		t.Bounces++
		e.Note = reason
		b.record(t, actor, false, v)
		t.Status = Ready
		if t.Bounces >= MaxBounces {
			return b.raiseBounceDecision(tx, t, reason)
		}
		return nil
	})
}

func (b *Board) raiseBounceDecision(tx *sql.Tx, t *Task, lastReason string) error {
	id, err := nextID(tx, b.project, "decision", "D")
	if err != nil {
		return err
	}
	d := &Decision{
		ID:       id,
		Task:     t.ID,
		Question: fmt.Sprintf("任务 %s 已被退回 %d 次，如何继续？", t.ID, t.Bounces),
		Context:  "最近一次退回原因：" + lastReason,
		Options: []Option{
			{Key: ChoiceContinue, Title: "继续开发", Detail: "回到待开发，退回计数清零；必要时先修改任务定义"},
			{Key: ChoiceCancel, Title: "取消任务"},
		},
		Auto:    true,
		Status:  DecisionOpen,
		AskedBy: Actor{Name: "ael", Kind: Agent},
		AskedAt: b.now(),
	}
	t.ResumeTo, t.Status = Ready, WaitingDecision
	return putDecision(tx, b.project, d)
}

// Ask raises a decision. With a task, the asker must hold it; the task then
// waits and resumes where it was once all its decisions are made. Without a
// task the question concerns the project, for example its direction.
func (b *Board) Ask(d Decision, actor Actor) (*Decision, error) {
	if err := validActor(actor); err != nil {
		return nil, err
	}
	d.Question = strings.TrimSpace(d.Question)
	if d.Question == "" {
		return nil, errf(ErrInvalid, "question is required")
	}
	seen := map[string]bool{}
	for _, o := range d.Options {
		if o.Key == "" || seen[o.Key] {
			return nil, errf(ErrInvalid, "options need distinct keys")
		}
		seen[o.Key] = true
	}
	now := b.now()
	d.Status, d.Auto, d.AskedBy, d.AskedAt = DecisionOpen, false, actor, now
	d.Choice, d.Reason, d.Persist, d.DecidedBy, d.DecidedAt = "", "", false, nil, nil
	err := b.store.write(func(tx *sql.Tx) error {
		id, err := nextID(tx, b.project, "decision", "D")
		if err != nil {
			return err
		}
		d.ID = id
		if d.Task != "" {
			t, err := getTask(tx, b.project, d.Task)
			if err != nil {
				return err
			}
			e := Event{Task: t.ID, At: now, Actor: actor, Kind: "ask", From: t.Status, Note: id + " " + d.Question}
			switch t.Status {
			case Developing, Verifying:
				role := RoleDev
				if t.Status == Verifying {
					role = RoleVerify
				}
				if err := b.holding(t, actor, role); err != nil {
					return err
				}
				t.ResumeTo = t.Status
				if t.Status == Developing {
					t.ResumeTo = Ready
				}
			case WaitingDecision:
			default:
				return errf(ErrState, "task %s is %s; decisions are raised while working on it", t.ID, t.Status)
			}
			t.Status, t.Claim, t.UpdatedAt = WaitingDecision, nil, now
			e.To = t.Status
			if err := putTask(tx, b.project, t); err != nil {
				return err
			}
			if err := addEvent(tx, b.project, e); err != nil {
				return err
			}
		}
		return putDecision(tx, b.project, &d)
	})
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// Decide answers a decision. The choice is an option key or, when the
// person wants something else, free text. Persist marks decisions that shape
// later coding; sync writes those into the repository.
func (b *Board) Decide(id string, actor Actor, choice, reason string, persist bool) (*Decision, error) {
	if err := requireHuman(actor, "decide"); err != nil {
		return nil, err
	}
	choice = strings.TrimSpace(choice)
	if choice == "" {
		return nil, errf(ErrInvalid, "choice is required")
	}
	var out *Decision
	err := b.store.write(func(tx *sql.Tx) error {
		d, err := getDecision(tx, b.project, id)
		if err != nil {
			return err
		}
		if d.Status != DecisionOpen {
			return errf(ErrState, "decision %s is already %s", id, d.Status)
		}
		if d.Auto && choice != ChoiceContinue && choice != ChoiceCancel {
			return errf(ErrInvalid, "decision %s accepts %s or %s", id, ChoiceContinue, ChoiceCancel)
		}
		now := b.now()
		d.Status, d.Choice, d.Reason, d.Persist, d.DecidedBy, d.DecidedAt = DecisionDecided, choice, reason, persist, &actor, &now
		if err := putDecision(tx, b.project, d); err != nil {
			return err
		}
		out = d
		if d.Task == "" {
			return nil
		}
		t, err := getTask(tx, b.project, d.Task)
		if err != nil {
			return err
		}
		e := Event{Task: t.ID, At: now, Actor: actor, Kind: "decide", From: t.Status, Note: id + " → " + choice}
		if reason != "" {
			e.Note += "：" + reason
		}
		if t.Status == WaitingDecision {
			var open int
			if err := tx.QueryRow("SELECT COUNT(*) FROM decisions WHERE project=? AND task=? AND status=?", b.project, t.ID, DecisionOpen).Scan(&open); err != nil {
				return err
			}
			switch {
			case d.Auto && choice == ChoiceCancel:
				t.Status = Cancelled
			case d.Auto:
				t.Bounces = 0
				fallthrough
			default:
				if open == 0 {
					t.Status, t.ResumeTo = t.ResumeTo, ""
					if t.Status == "" {
						t.Status = Ready
					}
				}
			}
			t.UpdatedAt = now
			if t.Status != e.From {
				e.To = t.Status
			} else {
				e.From = ""
			}
			if err := putTask(tx, b.project, t); err != nil {
				return err
			}
			if t.Status == Cancelled && t.Parent != "" {
				if err := addEvent(tx, b.project, e); err != nil {
					return err
				}
				return b.rollUp(tx, t.Parent)
			}
		}
		return addEvent(tx, b.project, e)
	})
	return out, err
}

// Review is one item of a person's batch verification.
type Review struct {
	Task string `json:"task"`
	Pass bool   `json:"pass"`
	Note string `json:"note,omitempty"`
}

// ReviewResult reports each item separately; one failure does not stop the batch.
type ReviewResult struct {
	Task   string `json:"task"`
	Status Status `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

// HumanReview applies a batch of verifications from a person. Besides the
// human inbox, a person may verify a task still waiting for agent
// verification: having checked it themselves covers the agent step, so the
// loop does not stall when no verifier is running.
func (b *Board) HumanReview(reviews []Review, actor Actor) ([]ReviewResult, error) {
	if err := requireHuman(actor, "verify in the human inbox"); err != nil {
		return nil, err
	}
	out := make([]ReviewResult, 0, len(reviews))
	for _, r := range reviews {
		res := ReviewResult{Task: r.Task}
		var t *Task
		var err error
		if r.Pass {
			t, err = b.mutate(r.Task, actor, "verified", func(tx *sql.Tx, t *Task, e *Event) error {
				if !humanVerifiable(t.Status) {
					return errf(ErrState, "task %s is %s, not waiting for verification", t.ID, t.Status)
				}
				if err := b.noOpenChildren(tx, t, "verify it"); err != nil {
					return err
				}
				now := b.now()
				t.Status, t.DoneAt, t.Claim = Done, &now, nil
				e.Note = r.Note
				return nil
			})
		} else {
			if strings.TrimSpace(r.Note) == "" {
				err = errf(ErrInvalid, "say why task %s is sent back", r.Task)
			} else if cur, gerr := b.Get(r.Task); gerr != nil {
				err = gerr
			} else if !humanVerifiable(cur.Status) {
				err = errf(ErrState, "task %s is %s, not waiting for verification", r.Task, cur.Status)
			} else {
				t, err = b.Back(r.Task, actor, r.Note)
			}
		}
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Status = t.Status
		}
		out = append(out, res)
	}
	return out, nil
}

// humanVerifiable reports whether a person may pass or send back a task in
// this state through a review.
func humanVerifiable(s Status) bool { return s == Verifying || s == HumanVerify }

// Filter selects tasks for lists. Zero values match everything.
type Filter struct {
	Status    []Status
	Direction string
	// Parent selects the children of a task; "-" selects top-level tasks.
	Parent string
	Text   string
	Limit  int
	Offset int
}

// List returns tasks, most recently updated first, and the total matching.
func (b *Board) List(f Filter) ([]Task, int, error) {
	q := "SELECT body FROM tasks WHERE project=?"
	args := []any{b.project}
	if len(f.Status) > 0 {
		q += " AND status IN (" + placeholders(len(f.Status)) + ")"
		for _, s := range f.Status {
			args = append(args, string(s))
		}
	}
	rows, err := b.store.db.Query(q+" ORDER BY updated DESC, id", args...)
	if err != nil {
		return nil, 0, err
	}
	all, err := scanTasks(rows)
	if err != nil {
		return nil, 0, err
	}
	text := strings.ToLower(strings.TrimSpace(f.Text))
	matched := all[:0]
	for _, t := range all {
		if f.Direction != "" && !slices.Contains(t.Direction, f.Direction) {
			continue
		}
		if f.Parent == "-" && t.Parent != "" || f.Parent != "" && f.Parent != "-" && t.Parent != f.Parent {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(t.ID+" "+t.Title+" "+t.Goal+" "+t.Summary), text) {
			continue
		}
		matched = append(matched, t)
	}
	total := len(matched)
	if f.Offset > total {
		f.Offset = total
	}
	matched = matched[f.Offset:]
	if f.Limit > 0 && len(matched) > f.Limit {
		matched = matched[:f.Limit]
	}
	ptrs := make([]*Task, len(matched))
	for i := range matched {
		ptrs[i] = &matched[i]
	}
	return matched, total, b.fill(b.store.db, ptrs...)
}

// Decisions lists decisions with the given status ("" for all), oldest first.
func (b *Board) Decisions(status string) ([]Decision, error) {
	q := "SELECT body FROM decisions WHERE project=?"
	args := []any{b.project}
	if status != "" {
		q += " AND status=?"
		args = append(args, status)
	}
	rows, err := b.store.db.Query(q+" ORDER BY asked, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Decision{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var d Decision
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Decision returns one decision.
func (b *Board) Decision(id string) (*Decision, error) { return getDecision(b.store.db, b.project, id) }

// Events returns history: for one task when id is set, otherwise for the
// whole project since the given time.
func (b *Board) Events(id string, since time.Time) ([]Event, error) {
	q := "SELECT seq, body FROM events WHERE project=?"
	args := []any{b.project}
	if id != "" {
		q += " AND task=?"
		args = append(args, id)
	}
	if !since.IsZero() {
		q += " AND at>=?"
		args = append(args, since.UTC().Format(stamp))
	}
	rows, err := b.store.db.Query(q+" ORDER BY seq", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var seq int64
		var body string
		if err := rows.Scan(&seq, &body); err != nil {
			return nil, err
		}
		var e Event
		if err := json.Unmarshal([]byte(body), &e); err != nil {
			return nil, err
		}
		e.Seq = seq
		out = append(out, e)
	}
	return out, rows.Err()
}

func appendNew(list, add []string) []string {
	for _, s := range add {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(list, s) {
			list = append(list, s)
		}
	}
	return list
}
