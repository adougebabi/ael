package main

import (
	"ael/internal/core"
	"ael/internal/store"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// runnerTake performs the whole pre-claim ceremony for one task in a single
// command: refresh the local knowledge index, read the task revision, capture
// the candidate, publish its context and claim the current responsibility.
// Each step goes through the same command implementation an Agent would call
// by hand, so validation, pending-operation records and retries are unchanged;
// the Agent only stops writing request files, operation IDs and keys, and
// reads a compact result instead of full task documents.
func runnerTake(a args, config string) (any, error) {
	task := a.get("task", "")
	if task == "" || strings.ContainsAny(task, "/\\?#\r\n") {
		return nil, core.Error("AGENT_REQUEST_INVALID", "provide --task ID")
	}
	runner := a.get("runner", "")
	if runner == "" {
		return nil, core.Error("AGENT_REQUEST_INVALID", "provide --runner ID (a clone checkout supplies its own)")
	}
	step := func(name string, words []string, extra map[string]string) (map[string]any, error) {
		raw := append([]string{}, words...)
		for _, key := range []string{"project", "config-dir", "session"} {
			if value := a.get(key, ""); value != "" {
				raw = append(raw, "--"+key, value)
			}
		}
		for key, value := range extra {
			raw = append(raw, "--"+key, value)
		}
		raw = append(raw, "--json")
		value, err := run(raw)
		if err != nil {
			return nil, core.Error(takeErrorCode(err), "runner take stopped at "+name+": "+err.Error())
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var result map[string]any
		if err = json.Unmarshal(encoded, &result); err != nil {
			return nil, core.Error("REMOTE_RESPONSE_INVALID", name)
		}
		return result, nil
	}
	if _, err := step("knowledge index", []string{"knowledge", "index"}, nil); err != nil {
		return nil, err
	}
	next, err := step("next", []string{"next"}, map[string]string{"task": task})
	if err != nil {
		return nil, err
	}
	revision, _ := next["revision"].(string)
	if revision == "" {
		return nil, core.Error("REMOTE_RESPONSE_INVALID", "next returned no revision")
	}
	if action, _ := next["next_action"].(string); action != "continue" && action != "repair" && !(action == "wait_executor" && next["current_step"] == "verify") {
		return takeStopped(task, next), nil
	}
	if owner := takeOwner(next); owner != "" && owner != runner && !takePermitsOthers(next) {
		return takeStopped(task, next), nil
	}
	nonce := make([]byte, 6)
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	// One key family per take: a lost response is recovered through the
	// retained operation the failing step names, never by a blind new claim.
	key := "take-" + store.Hash([]byte(task + "\x00" + revision + "\x00" + runner))[:16] + "-" + hex.EncodeToString(nonce)
	capture := map[string]string{"task": task, "runner": runner, "expected-revision": revision, "operation-id": key + "-cand", "idempotency-key": key + "-cand"}
	for _, flag := range []string{"repository", "checkout", "workspace"} {
		if value := a.get(flag, ""); value != "" {
			capture[flag] = value
		}
	}
	observation, err := step("candidate capture", []string{"candidate", "capture"}, capture)
	if err != nil {
		return nil, err
	}
	observationID, _ := observation["id"].(string)
	published, err := step("context publish", []string{"context", "publish"}, map[string]string{"task": task, "observation": observationID, "expected-revision": revision, "operation-id": key + "-ctx", "idempotency-key": key + "-ctx"})
	if err != nil {
		return nil, err
	}
	contextID, _ := published["id"].(string)
	if contextID == "" {
		return nil, core.Error("REMOTE_RESPONSE_INVALID", "context publish returned no context ID")
	}
	dir := filepath.Join(config, "take")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	request := map[string]any{"task_id": task, "context_id": contextID, "expected_revision": revision, "operation_id": key + "-claim", "idempotency_key": key + "-claim"}
	if parent := a.get("parent", ""); parent != "" {
		request["parent_id"] = parent
	}
	requestPath := filepath.Join(dir, key+"-claim-request.json")
	encoded, _ := json.Marshal(request)
	if err = os.WriteFile(requestPath, encoded, 0o600); err != nil {
		return nil, err
	}
	out := a.get("out", "")
	if out == "" {
		out = filepath.Join(dir, safeLeaseName(task)+"-"+time.Now().UTC().Format("20060102T150405")+"-"+hex.EncodeToString(nonce)+".lease.json")
	}
	extra := map[string]string{"runner": runner, "file": requestPath, "out": out}
	if pid := a.get("owner-pid", ""); pid != "" {
		extra["owner-pid"] = pid
	}
	claim, err := step("runner claim", []string{"runner", "claim"}, extra)
	if err != nil {
		return nil, err
	}
	return takeSummary(claim, out), nil
}

func takeErrorCode(err error) string {
	code, _, found := strings.Cut(err.Error(), ":")
	if found && errorCode.MatchString(code) {
		return code
	}
	return "RUNNER_TAKE_FAILED"
}

func safeLeaseName(task string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, task)
	if len(clean) > 60 {
		clean = clean[:60]
	}
	return clean
}

func takeTask(view map[string]any) map[string]any {
	task, _ := view["task"].(map[string]any)
	return task
}

func takeOwner(view map[string]any) string {
	owner, _ := takeTask(view)["owner"].(map[string]any)
	runner, _ := owner["runner"].(string)
	return runner
}

func takePermitsOthers(view map[string]any) bool {
	flow, _ := takeTask(view)["flow"].(map[string]any)
	if flow == nil || flow["mode"] != core.FlowSingle {
		return true
	}
	return view["current_step"] == "verify" && flow["verify"] == core.VerifyOpen
}

// takeStopped explains, without claiming, why there is nothing to take.
func takeStopped(task string, next map[string]any) map[string]any {
	result := map[string]any{"taken": false, "task": task, "step": next["current_step"], "next_action": next["next_action"], "revision": next["revision"]}
	if reasons, ok := next["blocking_reasons"].([]any); ok && len(reasons) > 0 {
		result["blocking_reasons"] = reasons
	}
	if owner := takeOwner(next); owner != "" {
		result["owner"] = owner
		if !takePermitsOthers(next) {
			result["detail"] = "single-runner task owned by " + owner + "; only the owner takes it"
		}
	}
	return result
}

// takeSummary is what an Agent needs to work the unit: what it is, what it
// must satisfy, and where the lease lives. The full receipt stays in the
// lease file.
func takeSummary(claim map[string]any, leaseFile string) map[string]any {
	attempt, _ := claim["attempt"].(map[string]any)
	task, _ := claim["task"].(map[string]any)
	definition, _ := task["definition"].(map[string]any)
	unit, _ := attempt["unit"].(string)
	result := map[string]any{
		"taken": true, "task": definition["id"], "title": definition["title"], "unit": unit,
		"attempt_id": attempt["id"], "lease_until": attempt["lease_until"], "lease_file": leaseFile,
		"revision": claim["revision"], "candidate": attempt["input_version"],
	}
	if owner, ok := task["owner"].(map[string]any); ok {
		result["owner"] = owner["runner"]
	}
	if checkID, ok := strings.CutPrefix(unit, "check:"); ok {
		checks, _ := definition["checks"].([]any)
		for _, raw := range checks {
			if check, _ := raw.(map[string]any); check != nil && check["id"] == checkID {
				result["check"] = map[string]any{"id": checkID, "kind": check["kind"], "method": check["method"], "command": check["command"], "covers": check["covers"]}
			}
		}
		result["submit"] = "ael runner submit --lease-file " + leaseFile + " --status pass|fail|blocked --summary TEXT [--exit-code N] --continue"
	} else {
		for _, field := range []string{"acceptance", "scope", "non_goals"} {
			if value, ok := definition[field]; ok && value != nil {
				result[field] = value
			}
		}
		result["submit"] = "ael runner submit --lease-file " + leaseFile + " --status pass|fail|blocked --summary TEXT --continue"
	}
	for _, key := range []string{"keeper_pid", "warnings"} {
		if value, ok := claim[key]; ok {
			result[key] = value
		}
	}
	return result
}

// submitAndContinue submits the current unit, then takes the task's next
// responsibility in the same command when this runner may: the owner of a
// single-runner task walks define -> analysis -> execute -> checks without
// repeating the pre-claim ceremony by hand.
func submitAndContinue(a args, config string, submit func(args) (any, error)) (any, error) {
	lease, _, err := readAgentLease(a.get("lease-file", ""))
	if err != nil {
		return nil, core.Error("AGENT_REQUEST_INVALID", "--continue requires --lease-file")
	}
	delete(a.Flags, "continue")
	value, err := submit(a)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(value)
	var submitted map[string]any
	_ = json.Unmarshal(encoded, &submitted)
	result := map[string]any{"submitted": compactSubmit(submitted)}
	take := args{Words: []string{"runner", "take"}, Flags: map[string]string{"task": lease.TaskID, "runner": lease.RunnerID}}
	for _, key := range []string{"project", "config-dir", "session", "owner-pid", "repository"} {
		if v := a.get(key, ""); v != "" {
			take.Flags[key] = v
		}
	}
	next, err := runnerTake(take, config)
	if err != nil {
		// The submit is recorded; only the follow-up claim failed.
		result["continued"] = map[string]any{"taken": false, "error": err.Error()}
		return remoteOutput(result), nil
	}
	result["continued"] = next
	return remoteOutput(result), nil
}

func compactSubmit(response map[string]any) map[string]any {
	result := map[string]any{"operation_id": response["operation_id"]}
	if next, ok := response["next"].(map[string]any); ok {
		for _, key := range []string{"next_action", "current_step", "board", "blocking_reasons"} {
			if value, ok := next[key]; ok {
				result[key] = value
			}
		}
	}
	for _, key := range []string{"warnings", "artifacts"} {
		if value, ok := response[key]; ok {
			result[key] = value
		}
	}
	return result
}
