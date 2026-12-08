// Package task is the process side of AEL: tasks, their states and the two
// things that need a human — decisions and verification. It runs on the
// server; agents and people reach it through the API.
//
// The kernel never tries to prove an agent did its work. It records what
// actors report, enforces who may move a task where, and stops loops that go
// in circles.
package task

import (
	"fmt"
	"time"
)

// Status of a task.
type Status string

const (
	Draft           Status = "draft"            // waits for a human to confirm it belongs to the direction
	Ready           Status = "ready"            // can be taken by a developer
	Developing      Status = "developing"       // a developer works on it
	Verifying       Status = "verifying"        // waits for or is under agent verification
	HumanVerify     Status = "human_verify"     // waits in the human verification inbox
	WaitingDecision Status = "waiting_decision" // waits in the decision inbox
	Done            Status = "done"
	Cancelled       Status = "cancelled"
)

// Open reports whether the task still has work ahead.
func (s Status) Open() bool { return s != Done && s != Cancelled }

// Role is a responsibility on the task, not a process.
type Role string

const (
	RoleDispatch Role = "dispatch"
	RoleDev      Role = "dev"
	RoleVerify   Role = "verify"
)

// ActorKind separates people from agents. Only people decide, confirm drafts
// and verify in the human inbox; the server derives the kind from credentials.
type ActorKind string

const (
	Human ActorKind = "human"
	Agent ActorKind = "agent"
)

// Actor is who performs an action.
type Actor struct {
	Name string    `json:"name"`
	Kind ActorKind `json:"kind"`
}

// Verification modes for the agent verification step.
const (
	VerifyAgent = "agent" // default: a verifier role checks the work
	VerifyNone  = "none"  // small tasks: done goes straight on
)

// Definition is what the task is about. People can edit it; agents set it on
// creation.
type Definition struct {
	Title      string   `json:"title"`
	Goal       string   `json:"goal,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`
	// Direction lists the direction item ids (for example "F2") this work serves.
	Direction []string `json:"direction,omitempty"`
	// Paths scopes the work in the repository; it selects applicable specs.
	Paths       []string `json:"paths,omitempty"`
	Priority    int      `json:"priority,omitempty"`
	Verify      string   `json:"verify,omitempty"`
	HumanVerify bool     `json:"human_verify,omitempty"`
	// Origin is the task this one was found from, for example a bug a verifier hit.
	Origin string `json:"origin,omitempty"`
	// Ref is an outside identity, for example "v2:fix-login" for imported work.
	Ref string `json:"ref,omitempty"`
	// Parent is the larger task this one is part of. A task with open
	// children waits for them; when they are all finished it goes to
	// verification as a whole. Edit keeps it; SetParent changes it.
	Parent string `json:"parent,omitempty"`
	// DependsOn lists tasks that must be done before development starts.
	// Unlike a parent, a dependency is a separate piece of work.
	DependsOn []string `json:"depends_on,omitempty"`
	// VerifyOn names where agent verification has to run, for example
	// "mac" when it needs a local model. Verifiers that ask for that
	// place get the task; others do not.
	VerifyOn string `json:"verify_on,omitempty"`
}

// Progress counts the children of a task.
type Progress struct {
	Total     int `json:"total"`
	Open      int `json:"open"`
	Done      int `json:"done"`
	Cancelled int `json:"cancelled"`
}

// Brief tells a person what to verify, how and where to look.
type Brief struct {
	What  string `json:"what"`
	How   string `json:"how,omitempty"`
	Where string `json:"where,omitempty"`
}

// Check results.
const (
	CheckPass = "pass"
	CheckFail = "fail"
	CheckSkip = "skip"
)

// Check is one line of a verification: what was checked and how it went.
type Check struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

// Verification is what a verifier reports with pass or back, written for the
// person who later reads it. It is a record, not proof.
type Verification struct {
	Pass      bool      `json:"pass"`
	Checks    []Check   `json:"checks,omitempty"`
	Uncovered []string  `json:"uncovered,omitempty"`
	Evidence  []string  `json:"evidence,omitempty"`
	By        Actor     `json:"by"`
	At        time.Time `json:"at"`
}

// Claim marks who currently holds a task. It simply expires; there are no
// tokens or heartbeats.
type Claim struct {
	Actor Actor     `json:"actor"`
	Role  Role      `json:"role"`
	Until time.Time `json:"until"`
}

// Task is one unit of work.
type Task struct {
	ID         string `json:"id"`
	Definition `json:"definition"`
	Status     Status `json:"status"`
	// DraftReason says why a task waits for confirmation.
	DraftReason string `json:"draft_reason,omitempty"`
	Claim       *Claim `json:"claim,omitempty"`
	// ResumeTo is where the task continues after its open decisions are made.
	ResumeTo Status   `json:"resume_to,omitempty"`
	Bounces  int      `json:"bounces"`
	Summary  string   `json:"summary,omitempty"`
	Commits  []string `json:"commits,omitempty"`
	// Branch is where the commits live, so a verifier can fetch them.
	Branch string `json:"branch,omitempty"`
	Brief  *Brief `json:"brief,omitempty"`
	// Verification is the latest result an agent verifier reported.
	Verification *Verification `json:"verification,omitempty"`
	CreatedBy    Actor         `json:"created_by"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
	DoneAt       *time.Time    `json:"done_at,omitempty"`
	// Children is filled when the task is read; it is not stored.
	Children *Progress `json:"children,omitempty"`
}

// Claimed reports whether someone other than a holds an unexpired claim.
func (t *Task) claimedByOther(a Actor, now time.Time) bool {
	return t.Claim != nil && t.Claim.Until.After(now) && t.Claim.Actor != a
}

func (t *Task) heldBy(a Actor, role Role, now time.Time) bool {
	return t.Claim != nil && t.Claim.Actor == a && t.Claim.Role == role && t.Claim.Until.After(now)
}

// Event is one line of a task's history: a state change or a short note.
// It is the execution summary people read, not a log of the agent session.
type Event struct {
	Seq     int64     `json:"seq"`
	Task    string    `json:"task,omitempty"`
	At      time.Time `json:"at"`
	Actor   Actor     `json:"actor"`
	Kind    string    `json:"kind"`
	From    Status    `json:"from,omitempty"`
	To      Status    `json:"to,omitempty"`
	Note    string    `json:"note,omitempty"`
	Commits []string  `json:"commits,omitempty"`
}

// Decision statuses.
const (
	DecisionOpen    = "open"
	DecisionDecided = "decided"
)

// Choices of the decision raised automatically when a task keeps bouncing.
const (
	ChoiceContinue = "continue" // back to ready, bounce count reset
	ChoiceCancel   = "cancel"
)

// Option is one answer a person can pick.
type Option struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

// Decision is a question for a person. Task is empty for questions about the
// project itself, such as a proposed change of direction.
type Decision struct {
	ID             string   `json:"id"`
	Task           string   `json:"task,omitempty"`
	Question       string   `json:"question"`
	Context        string   `json:"context,omitempty"`
	Options        []Option `json:"options,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
	// SuggestPersist is the asker's view on whether the outcome shapes later
	// coding and therefore belongs in the repository.
	SuggestPersist bool   `json:"suggest_persist"`
	Auto           bool   `json:"auto,omitempty"` // raised by the kernel, not an actor
	Status         string `json:"status"`
	Choice         string `json:"choice,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// Persist is the human's call; persisted decisions are written to
	// .ael/decisions by sync.
	Persist   bool       `json:"persist"`
	AskedBy   Actor      `json:"asked_by"`
	AskedAt   time.Time  `json:"asked_at"`
	DecidedBy *Actor     `json:"decided_by,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// Error carries a stable code for API clients.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Error codes.
const (
	ErrNotFound  = "NOT_FOUND"
	ErrInvalid   = "INVALID"
	ErrState     = "WRONG_STATE"
	ErrClaimed   = "CLAIMED"
	ErrNotHolder = "NOT_HOLDER"
	ErrForbidden = "FORBIDDEN"
)

// IsCode reports whether err is a kernel error with the given code.
func IsCode(err error, code string) bool {
	e, ok := err.(*Error)
	return ok && e.Code == code
}
