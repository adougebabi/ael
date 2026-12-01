package server

import (
	"net/http"
	"strings"
	"testing"

	"ael/internal/core"
)

func (f *queueFixture) createAs(t *testing.T, token, runner string, d core.Definition) *httpResult {
	t.Helper()
	body := map[string]any{"operation_id": "create-" + d.ID, "idempotency_key": "create-" + d.ID, "expected_revision": "absent", "definition": d}
	if runner != "" {
		body["runner"] = runner
	}
	w := standaloneRequest(t, f.h, "POST", "/api/v1/projects/shared/tasks", body, nil, "", token, "", "1")
	return &httpResult{w.Code, w.Body.String()}
}

// A task created by one Agent's runner stays with that runner: another Agent
// sees it as bound, cannot claim or queue it, and takes over only after a
// reviewer releases the owner.
func TestSingleFlowBindsTheCreatingRunner(t *testing.T) {
	f := newQueueFixture(t)
	f.createAs(t, f.codex, "codex-1", queueDef("own")).json(t, http.StatusCreated)
	task := f.task(t, "own")
	if task.Flow == nil || task.Flow.Mode != core.FlowSingle || task.Owner == nil || task.Owner.Runner != "codex-1" || task.Owner.Source != "created" {
		t.Fatalf("creator binding: flow=%+v owner=%+v", task.Flow, task.Owner)
	}
	if task.Definition.Flow != nil {
		t.Fatal("flow leaked into the stored definition")
	}
	if r := f.claim(t, f.bot, "bot-1", "own", "bot-claim"); r.code != http.StatusConflict || !strings.Contains(r.body, "TASK_BOUND") || !strings.Contains(r.body, "codex-1") {
		t.Fatalf("other runner claimed a bound task: %d %s", r.code, r.body)
	}
	// Even another runner of the same account is a different Agent.
	if r := f.claim(t, f.codex, "codex-2", "own", "codex2-claim"); r.code != http.StatusConflict || !strings.Contains(r.body, "TASK_BOUND") {
		t.Fatalf("sibling runner claimed a bound task: %d %s", r.code, r.body)
	}
	if items := f.list(t, f.bot, "?runner=bot-1&state=claimable"); items["own"] != nil {
		t.Fatalf("bound task offered to another runner: %+v", items["own"])
	}
	if item := f.list(t, f.codex, "?runner=codex-1&state=claimable")["own"]; item == nil || item["assignment"] != "bound" {
		t.Fatalf("owner does not see its bound task as claimable: %+v", item)
	}
	if r := f.post(t, f.bot, "bot-1", "queue", map[string]any{"task_id": "own", "expected_version": "absent", "operation_id": "q", "idempotency_key": "q"}); r.code != http.StatusConflict || !strings.Contains(r.body, "TASK_BOUND") {
		t.Fatalf("other runner queued a bound task: %d %s", r.code, r.body)
	}
	f.claim(t, f.codex, "codex-1", "own", "owner-claim").json(t, http.StatusCreated)

	// Releasing the owner is a reviewer decision, not an executor's.
	unbind := func(token string, cookies []*http.Cookie, csrf, key string) *httpResult {
		body := map[string]any{"reason": "owner session is gone", "expected_revision": core.RemoteRevision(f.task(t, "own")), "operation_id": key, "idempotency_key": key}
		origin := ""
		if cookies != nil {
			origin = "http://server.test"
		}
		w := standaloneRequest(t, f.h, "POST", "/api/v1/projects/shared/tasks/own/unbind", body, cookies, csrf, token, origin, "1")
		return &httpResult{w.Code, w.Body.String()}
	}
	if r := unbind(f.bot, nil, "", "u-bot"); r.code != http.StatusForbidden {
		t.Fatalf("executor token unbound a task: %d %s", r.code, r.body)
	}
	if r := unbind("", f.admin, f.csrf, "u-admin"); r.code != http.StatusOK {
		t.Fatalf("admin unbind: %d %s", r.code, r.body)
	}
	task = f.task(t, "own")
	if task.Owner != nil {
		t.Fatalf("owner kept after unbind: %+v", task.Owner)
	}
	last := task.Attempts[len(task.Attempts)-1]
	if last.Executor != "codex-1" || last.Status != "abandoned" {
		t.Fatalf("owner's running attempt not revoked: %+v", last)
	}
	f.claim(t, f.bot, "bot-1", "own", "bot-takeover").json(t, http.StatusCreated)
	if task = f.task(t, "own"); task.Owner == nil || task.Owner.Runner != "bot-1" || task.Owner.Source != "claimed" {
		t.Fatalf("takeover did not rebind: %+v", task.Owner)
	}
}

func TestFlowCreationRulesAndFlowChange(t *testing.T) {
	f := newQueueFixture(t)
	if r := f.createAs(t, f.bot, "codex-1", queueDef("forged")); r.code != http.StatusBadRequest || !strings.Contains(r.body, "RUNNER_INVALID") {
		t.Fatalf("bound to another account's runner: %d %s", r.code, r.body)
	}
	multi := queueDef("shared-work")
	multi.Flow = &core.TaskFlow{Mode: core.FlowMulti}
	f.createAs(t, f.codex, "codex-1", multi).json(t, http.StatusCreated)
	if task := f.task(t, "shared-work"); task.Owner != nil || task.Flow.Mode != core.FlowMulti {
		t.Fatalf("multi flow bound an owner: %+v %+v", task.Flow, task.Owner)
	}
	f.claim(t, f.bot, "bot-1", "shared-work", "bot-multi").json(t, http.StatusCreated)

	// A task nobody's runner created binds at its first claim.
	f.createAs(t, f.uploader, "", queueDef("board")).json(t, http.StatusCreated)
	f.claim(t, f.bot, "bot-2", "board", "first").json(t, http.StatusCreated)
	if task := f.task(t, "board"); task.Owner == nil || task.Owner.Runner != "bot-2" || task.Owner.Source != "claimed" {
		t.Fatalf("first claim did not bind: %+v", task.Owner)
	}

	// Switching to multi releases the owner without revising the definition.
	f.createAs(t, f.codex, "codex-1", queueDef("switch")).json(t, http.StatusCreated)
	before := f.task(t, "switch")
	body := map[string]any{"flow": map[string]any{"mode": "multi"}, "reason": "hand the work to the pool", "expected_revision": core.RemoteRevision(before), "operation_id": "flow-1", "idempotency_key": "flow-1"}
	standaloneJSON(t, standaloneRequest(t, f.h, "POST", "/api/v1/projects/shared/tasks/switch/flow", body, nil, "", f.codex, "", "1"), http.StatusOK)
	after := f.task(t, "switch")
	if after.Owner != nil || after.Flow.Mode != core.FlowMulti || after.Definition.Revision != before.Definition.Revision || after.DefinitionHash != before.DefinitionHash {
		t.Fatalf("flow change: owner=%+v flow=%+v def %d->%d", after.Owner, after.Flow, before.Definition.Revision, after.Definition.Revision)
	}
	f.claim(t, f.codex, "codex-2", "switch", "after-switch").json(t, http.StatusCreated)
}
