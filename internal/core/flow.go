package core

import (
	"ael/internal/store"
	"fmt"
	"strings"
	"time"
)

// TaskFlow says who may take a task's successive responsibilities.
//
//   - single: one runner (the owner) carries the task through define,
//     analysis, execute and repair, so its own analysis and cache carry
//     over. Verify stays with the owner unless Verify is "open".
//   - multi: every responsibility is open to any capable runner.
//
// Tasks created before flows existed carry no flow and behave as multi.
type TaskFlow struct {
	Mode   string `json:"mode" yaml:"mode"`
	Verify string `json:"verify,omitempty" yaml:"verify,omitempty"`
}

// TaskOwner is the runner bound to a single-flow task. It is task state, not
// definition: binding, unbinding and flow changes never revise the definition.
type TaskOwner struct {
	Runner string    `json:"runner" yaml:"runner"`
	Since  time.Time `json:"since" yaml:"since"`
	// Source is "created" (bound to the creating runner) or "claimed" (bound
	// at the first claim, or the first claim after an unbind).
	Source string `json:"source" yaml:"source"`
}

const (
	FlowSingle  = "single"
	FlowMulti   = "multi"
	VerifyOwner = "owner"
	VerifyOpen  = "open"
)

func validateFlow(f *TaskFlow) error {
	if f == nil {
		return nil
	}
	if f.Mode != FlowSingle && f.Mode != FlowMulti {
		return Error("INVALID_FLOW", "mode must be single or multi")
	}
	if f.Verify == "" {
		f.Verify = VerifyOwner
	}
	if f.Verify != VerifyOwner && f.Verify != VerifyOpen {
		return Error("INVALID_FLOW", "verify must be owner or open")
	}
	if f.Mode == FlowMulti {
		// Every responsibility is already open; keep one spelling.
		f.Verify = VerifyOpen
	}
	return nil
}

// EffectiveFlow is the flow the rules apply; a task without one is multi.
func (t Task) EffectiveFlow() TaskFlow {
	if t.Flow == nil {
		return TaskFlow{Mode: FlowMulti, Verify: VerifyOpen}
	}
	return *t.Flow
}

// FlowPermits reports whether runner may take the task's current
// responsibility under its flow. An unbound single-flow task permits anyone;
// that runner becomes the owner when its claim succeeds.
func (t Task) FlowPermits(runner string) bool {
	flow := t.EffectiveFlow()
	if flow.Mode != FlowSingle || t.Owner == nil || t.Owner.Runner == runner {
		return true
	}
	return t.Step == "verify" && flow.Verify == VerifyOpen
}

// FlowBound reports that the current responsibility is reserved for the
// owner, i.e. FlowPermits holds only for the owner.
func (t Task) FlowBound() bool {
	return t.Owner != nil && !t.FlowPermits("")
}

func flowBoundError(t Task) error {
	detail := fmt.Sprintf("task %s is a single-runner task owned by %s since %s; only the owner takes its %s work", t.Definition.ID, t.Owner.Runner, t.Owner.Since.Format(time.RFC3339), t.Step)
	if t.Step == "verify" {
		detail += " (its definition keeps verification with the owner)"
	}
	return Error("TASK_BOUND", detail+"; pick other work, or ask a reviewer to unbind it if the owner is gone")
}

// bindOwnerOnClaim records the first successful claimant of an unbound
// single-flow task as its owner. Opening verification to others never moves
// ownership: a verifier does not inherit repairs.
func bindOwnerOnClaim(tx *store.Tx, t *Task, runner string, now time.Time) error {
	if t.EffectiveFlow().Mode != FlowSingle || t.Owner != nil {
		return nil
	}
	if t.Step == "verify" && t.EffectiveFlow().Verify == VerifyOpen {
		return nil
	}
	t.Owner = &TaskOwner{Runner: runner, Since: now, Source: "claimed"}
	return tx.Event(t.Definition.ID, "remote_owner_bound", map[string]string{"runner": runner, "source": "claimed", "step": t.Step})
}

// SetFlow changes a task's flow without revising its definition. Switching to
// multi releases the owner; switching to single keeps an existing owner, or
// binds at the next claim.
func (s *Service) SetFlow(id string, flow TaskFlow, reason string) (Next, error) {
	if !s.RemoteAuthority {
		return Next{}, Error("REMOTE_OPERATION_REQUIRED", "task flows apply to remote projects")
	}
	if err := validateFlow(&flow); err != nil {
		return Next{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return Next{}, Error("REASON_REQUIRED", "explain the flow change")
	}
	return s.mutate(id, "flow_changed", func(tx *store.Tx, t *Task) error {
		if t.Status != "open" {
			return Error("TERMINAL_TASK", "the task is no longer open")
		}
		previous := t.EffectiveFlow()
		if previous == flow && t.Flow != nil {
			return Error("FLOW_UNCHANGED", "the task already uses this flow")
		}
		copy := flow
		t.Flow = &copy
		released := ""
		if flow.Mode == FlowMulti && t.Owner != nil {
			released, t.Owner = t.Owner.Runner, nil
		}
		return tx.Event(id, "remote_flow_set", map[string]string{"from": previous.Mode + "/" + previous.Verify, "to": flow.Mode + "/" + flow.Verify, "released_owner": released, "reason": reason})
	})
}

// Unbind releases a single-flow task's owner so another runner can take it
// over. It is a human decision for an owner that is gone. An attempt the
// owner still holds is revoked the same way an explicit recovery revokes it:
// the old host's state stays unknown unless the reviewer confirms it stopped.
func (s *Service) Unbind(id, reason, by string, confirmedStopped bool) (Next, error) {
	if !s.RemoteAuthority {
		return Next{}, Error("REMOTE_OPERATION_REQUIRED", "task owners apply to remote projects")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 2000 {
		return Next{}, Error("REASON_REQUIRED", "explain why the owner is released")
	}
	return s.mutate(id, "owner_unbound", func(tx *store.Tx, t *Task) error {
		if t.Status != "open" {
			return Error("TERMINAL_TASK", "the task is no longer open")
		}
		if t.Owner == nil {
			return Error("TASK_NOT_BOUND", "the task has no owner to release")
		}
		owner := t.Owner.Runner
		now := time.Now().UTC()
		revoked := ""
		for i := range t.Attempts {
			a := &t.Attempts[i]
			if a.Executor != owner || (a.Status != "running" && a.Status != "interrupted") {
				continue
			}
			revoked = a.ID
			a.Status, a.Ended = "abandoned", &now
			a.Reason = "owner unbound by " + by + "; host execution state unknown"
			if confirmedStopped {
				a.Reason = "owner unbound by " + by + "; reviewer confirmed the executor stopped"
			}
			// The central runner ledger lives beside the tasks on a server;
			// release the old runner's slot the same way recovery does.
			var ledger int
			if err := tx.Row("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='remote_runner_attempts'").Scan(&ledger); err != nil {
				return err
			}
			if ledger > 0 {
				if _, err := tx.Exec("UPDATE remote_runner_attempts SET state='finished' WHERE attempt_id=?", a.ID); err != nil {
					return err
				}
			}
		}
		if revoked != "" {
			t.ContextAttempt = ""
		}
		t.Owner = nil
		return tx.Event(id, "remote_owner_unbound", map[string]any{"runner": owner, "by": by, "reason": reason, "revoked_attempt": revoked, "confirmed_stopped": confirmedStopped})
	})
}

// creationFlow takes the flow off a new definition. Remote tasks default to
// single; a leaf without its own flow follows its parent. Local projects have
// one workspace and no runner ownership, so they accept no flow.
func (s *Service) creationFlow(tx *store.Tx, d *Definition) (*TaskFlow, error) {
	flow := d.Flow
	d.Flow = nil
	if !s.RemoteAuthority {
		if flow != nil {
			return nil, Error("INVALID_FLOW", "task flows apply to remote projects")
		}
		return nil, nil
	}
	if flow == nil && d.Parent != "" {
		if parent, err := load(tx, d.Parent); err == nil {
			// A parent from before flows existed is multi; so are its new leaves.
			parentFlow := parent.EffectiveFlow()
			flow = &parentFlow
		}
	}
	if flow == nil {
		flow = &TaskFlow{Mode: FlowSingle}
	}
	copy := *flow
	if err := validateFlow(&copy); err != nil {
		return nil, err
	}
	return &copy, nil
}
