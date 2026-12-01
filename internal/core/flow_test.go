package core

import (
	"strings"
	"testing"
	"time"
)

func TestFlowPermitsFollowsModeOwnerAndStep(t *testing.T) {
	owner := &TaskOwner{Runner: "runner-a", Since: time.Unix(0, 0).UTC(), Source: "created"}
	single := &TaskFlow{Mode: FlowSingle, Verify: VerifyOwner}
	open := &TaskFlow{Mode: FlowSingle, Verify: VerifyOpen}
	for _, tc := range []struct {
		name   string
		task   Task
		runner string
		want   bool
	}{
		{"legacy task without flow is multi", Task{Step: "analysis", Owner: owner}, "runner-b", true},
		{"multi never binds", Task{Step: "execute", Flow: &TaskFlow{Mode: FlowMulti}, Owner: owner}, "runner-b", true},
		{"unbound single admits the first claimant", Task{Step: "analysis", Flow: single}, "runner-b", true},
		{"owner keeps its task", Task{Step: "execute", Flow: single, Owner: owner}, "runner-a", true},
		{"another runner cannot take analysis", Task{Step: "analysis", Flow: single, Owner: owner}, "runner-b", false},
		{"another runner cannot take repair", Task{Step: "execute", Flow: single, Owner: owner}, "runner-b", false},
		{"verify stays with the owner by default", Task{Step: "verify", Flow: single, Owner: owner}, "runner-b", false},
		{"open verify admits other verifiers", Task{Step: "verify", Flow: open, Owner: owner}, "runner-b", true},
		{"open verify still binds development", Task{Step: "execute", Flow: open, Owner: owner}, "runner-b", false},
	} {
		if got := tc.task.FlowPermits(tc.runner); got != tc.want {
			t.Fatalf("%s: FlowPermits(%s)=%v", tc.name, tc.runner, got)
		}
	}
	bound := Task{Definition: Definition{ID: "promise-tab"}, Step: "analysis", Flow: single, Owner: owner}
	if !bound.FlowBound() {
		t.Fatal("bound task not reported bound")
	}
	if err := flowBoundError(bound); !strings.HasPrefix(err.Error(), "TASK_BOUND") || !strings.Contains(err.Error(), "runner-a") || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("bound error must name the owner on one line: %v", err)
	}
}

func TestValidateFlowNormalizes(t *testing.T) {
	f := &TaskFlow{Mode: FlowSingle}
	if validateFlow(f) != nil || f.Verify != VerifyOwner {
		t.Fatalf("single defaults verify to owner: %+v", f)
	}
	m := &TaskFlow{Mode: FlowMulti, Verify: VerifyOwner}
	if validateFlow(m) != nil || m.Verify != VerifyOpen {
		t.Fatalf("multi keeps every responsibility open: %+v", m)
	}
	for _, bad := range []TaskFlow{{Mode: "pair"}, {Mode: FlowSingle, Verify: "anyone"}} {
		if validateFlow(&bad) == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
