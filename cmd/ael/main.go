package main

import (
	"ael/assets"
	"ael/internal/bootstrap"
	"ael/internal/core"
	"ael/internal/execution"
	"ael/internal/knowledge"
	"ael/internal/migration"
	"ael/internal/process"
	"ael/internal/remote"
	"ael/internal/server"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var build = "dev"

func main() {
	remote.ObserveMetadata = notifyClientVersion
	options := parse(os.Args[1:])
	v, e := run(os.Args[1:])
	if delegation, ok := v.(toolDelegation); ok && e == nil {
		e = execToolDelegation(delegation)
	}
	if e != nil {
		_ = writeError(os.Stderr, e, options.has("json"))
		os.Exit(1)
	}
	if v != nil {
		if e = writeOutput(os.Stdout, v, options.has("json"), options.has("verbose")); e != nil {
			// The server-side write already succeeded; only the report was
			// lost. Point at the durable receipt instead of implying failure.
			if result, ok := v.(remoteOutput); ok {
				if lease, _ := result["lease_file"].(string); lease != "" {
					e = core.Error("OUTPUT_WRITE_FAILED", "claim accepted and lease saved at "+lease+"; read that file instead of stdout ("+e.Error()+")")
				}
			}
			_ = writeError(os.Stderr, e, options.has("json"))
			os.Exit(1)
		}
	}
}

type args struct {
	Words []string
	Flags map[string]string
}

func parse(raw []string) args {
	a := args{Flags: map[string]string{}}
	for i := 0; i < len(raw); i++ {
		if strings.HasPrefix(raw[i], "--") {
			key := strings.TrimPrefix(raw[i], "--")
			if x := strings.SplitN(key, "=", 2); len(x) == 2 {
				a.Flags[x[0]] = x[1]
				continue
			}
			a.Flags[key] = "true"
			maintenanceCheck := key == "check" && len(a.Words) > 0 && (a.Words[0] == "version" || a.Words[0] == "upgrade")
			if booleanFlag(key) || maintenanceCheck {
				continue
			}
			if i+1 < len(raw) && !strings.HasPrefix(raw[i+1], "--") {
				i++
				a.Flags[key] = raw[i]
			}
		} else {
			a.Words = append(a.Words, raw[i])
		}
	}
	return a
}

// positionalTask accepts `task show ID` (and the other single-task reads) as
// shorthand for `--task ID`. Agents reach for the positional form first; without
// this the whole phrase was treated as an unknown command, which in remote mode
// read as "not available for the remote authority".
func positionalTask(a args) args {
	if len(a.Words) < 2 || a.Flags["task"] != "" {
		return a
	}
	last := a.Words[len(a.Words)-1]
	head := strings.Join(a.Words[:len(a.Words)-1], " ")
	switch head {
	case "task show", "task plan", "task tree", "task progress", "next":
	default:
		return a
	}
	if last == "" || strings.HasPrefix(last, "-") {
		return a
	}
	a.Words = a.Words[:len(a.Words)-1]
	a.Flags["task"] = last
	return a
}
func booleanFlag(key string) bool {
	switch key {
	case "project-only", "machine-only", "clear-source", "rollback", "install-entry", "migrate-entry", "dry-run", "ack-stopped", "ack-drained", "apply", "codex", "json", "verbose", "no-color", "required", "parallel", "password-stdin", "token-stdin", "continue":
		return true
	}
	return false
}
func (a args) get(k, d string) string {
	if v := a.Flags[k]; v != "" {
		return v
	}
	return d
}
func (a args) has(k string) bool { return a.Flags[k] == "true" }
func csvValues(value string) []string {
	result := []string{}
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

// reviewBriefInput reads the brief file; --check names the human check when
// the file does not. The candidate is always bound by the authority.
func reviewBriefInput(a args) (core.ReviewBrief, error) {
	var brief core.ReviewBrief
	if err := input(a.get("file", ""), &brief); err != nil {
		return brief, err
	}
	if check := a.get("check", ""); check != "" {
		if brief.Check != "" && brief.Check != check {
			return brief, core.Error("REVIEW_BRIEF_INVALID", "--check and the file name different checks")
		}
		brief.Check = check
	}
	if brief.Check == "" {
		return brief, core.Error("REVIEW_BRIEF_INVALID", "name the human check with --check or \"check\"")
	}
	if brief.Candidate != "" || brief.Actor != "" || !brief.Recorded.IsZero() {
		return brief, core.Error("REVIEW_BRIEF_INVALID", "candidate, actor and recorded_at are set by AEL")
	}
	return brief, nil
}

func input(path string, v any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return core.Error("INVALID_JSON", "trailing data")
	}
	return nil
}
func run(raw []string) (value any, runErr error) {
	bootstrap.Build = build
	a := parse(raw)
	for _, flag := range []string{"json", "verbose", "no-color", "parallel"} {
		if value, ok := a.Flags[flag]; ok && value != "true" && value != "false" {
			return nil, core.Error("INVALID_FLAG_VALUE", flag)
		}
	}
	a = positionalTask(a)
	cmd := strings.Join(a.Words, " ")
	if cmd == "client policy" {
		return clientPolicyCommand(a)
	}
	if cmd == "upgrade" && a.get("project", "") != "" {
		if _, err := readCloneAccess(a.get("project", "")); err == nil {
			return upgradePortable(a)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if cmd == "init" {
		return initCommand(a)
	}
	if cmd == "recovery hook" {
		return recoveryHook(a)
	}
	if cmd == "recovery install" {
		return recoveryHostCommand(a)
	}
	root := a.get("project", ".")
	id := a.get("task", "")
	executor := a.get("executor", "attached")
	if strings.HasPrefix(cmd, "transfer ") {
		return authorityTransferCommand(cmd, a)
	}
	if cmd == "server backup" || cmd == "server restore" || cmd == "server migrate" || cmd == "server verify-backup" {
		return serverStorageCommand(cmd, a)
	}
	if cmd == "server maintenance" {
		return serverMaintenanceCommand(a)
	}
	if cmd == "server health" {
		return serverHealthCommand(a)
	}
	if strings.HasPrefix(cmd, "release ") {
		return releaseCommand(cmd, a)
	}
	if (cmd == "version" || cmd == "help") && os.Getenv("AEL_BINARY_PROBE") != "1" && a.get("session", os.Getenv("AEL_SESSION_ID")) != "" {
		binding, exists, err := remote.ReadBinding(root)
		if err != nil && exists {
			return nil, err
		}
		if exists {
			if _, err = ensureCloneRunner(a, root, &binding); err != nil {
				return nil, err
			}
			if value, handled, err := prepareRemoteToolCommand(cmd, a, raw, binding); handled || err != nil {
				return value, err
			}
		}
	}
	if cmd != "" && cmd != "help" && cmd != "version" && cmd != "upgrade" && cmd != "server bootstrap" && cmd != "server start" && cmd != "server profile add" && cmd != "project connect" {
		binding, exists, err := remote.ReadBinding(root)
		if err != nil && exists {
			return nil, err
		}
		if exists {
			if cmd == "update" {
				return remoteEntryCommand(a)
			}
			runner, err := ensureCloneRunner(a, root, &binding)
			if err != nil {
				return nil, err
			}
			runner.defaults(cmd, a)
			if value, handled, err := prepareRemoteToolCommand(cmd, a, raw, binding); handled || err != nil {
				return value, err
			}
			value, err := remoteCommand(cmd, a, binding)
			if cmd == "doctor" && err == nil && runner.Registered {
				value.(remoteOutput)["runner"] = runner
			}
			return value, err
		}
	}
	switch cmd {
	case "server profile add", "project connect":
		return remoteControl(cmd, a)
	case "server bootstrap", "server start":
		return standaloneCommand(cmd, a)
	case "", "help":
		return map[string]any{"commands": []string{"session start --session HOST_SESSION_ID [--runner ID --prefix DIR] (Remote; authorized version check and frozen CLI/Skill)", "session show|end --session HOST_SESSION_ID (tool binding only)", "client policy [--prefix DIR --mode notify|auto|pinned --source TRUSTED_JSON --clear-source --version EXACT] (shared machine installation)", "upgrade --rollback --from REPORTED_BACKUP_DIR [--prefix DIR --dry-run --ack-stopped]", "recovery save --session HOST_SESSION_ID --runner ID [--parent EPIC --task ID --file PRIVATE_HANDOFF_JSON] (Remote recovery index)", "recovery check --session HOST_SESSION_ID (Remote read-only online reconciliation)", "recovery install --host codex|claude [--dry-run] (project hooks pending host trust)", "recovery hook --host codex|claude --json (host stdin lifecycle event)", "transfer scan --project LOCAL --source-id STABLE_ID --json", "transfer plan --plan SCAN_JSON --out NEW_PLAN", "transfer export --plan PLAN --approved-digest DIGEST --ack-drained --out NEW_DIRECTORY", "transfer import --from EXPORT --profile PROFILE --remote-project PROJECT [--operation-id OP --idempotency-key KEY]", "transfer verify|commit --from EXPORT --profile PROFILE --remote-project PROJECT", "transfer cutover|rollback-freeze|rollback --project LOCAL --from EXPORT --profile PROFILE --remote-project PROJECT --ack-drained", "release verify --manifest FILE (local distribution integrity)", "release check [--source TRUSTED_SOURCE_JSON --kind client|server|skill --platform OS-ARCH --channel stable|prerelease]", "release download --source TRUSTED_SOURCE_JSON --out NEW_FILE [--kind KIND --platform OS-ARCH --channel CHANNEL]", "finding report --file PRIVATE_JSON [--task ID --context ID --expected-revision REV --operation-id OP --idempotency-key KEY] (remote; non-gating structured check report)", "finding list [--task ID --candidate HASH --severity LEVEL --status open --completeness complete|incomplete --query TEXT --limit N --offset N] (remote)", "finding show --finding ID (remote)", "finding decide --finding ID --file PRIVATE_JSON (remote; reasoned disposition, task gates unchanged)", "finding repair --finding ID --file PRIVATE_JSON (remote; create or associate authorized repair)", "finding revalidate --finding ID --file PRIVATE_JSON (remote; effective new-candidate evidence required)", "artifact upload --context CONTEXT --candidate HASH ... (remote; diagnostic candidate binding)", "finding review --finding ID --file PRIVATE_DECISION_JSON --username REVIEWER --password-stdin (Remote)", "task confirm --task ID --file PRIVATE_CONFIRMATION_JSON --username REVIEWER --password-stdin (Remote)", "task review --file PRIVATE_REVIEW_JSON --username REVIEWER --password-stdin (Remote)", "runner keepalive --lease-file PRIVATE_CLAIM --owner-pid HOST_PID (Remote; run concurrently while the host works)", "runner retry --pending PRIVATE_OPERATION_FILE [--out NEW_PRIVATE_CLAIM_FILE] (remote; original request and responsibility)", "runner recover --runner RECEIVER --file PRIVATE_JSON (remote; explicit workspace decision)", "runner register --file PRIVATE_JSON --operation-id OP --idempotency-key KEY (remote Agent client; optional alias/machine labels)", "runner claim --runner ID --file PRIVATE_JSON --out NEW_PRIVATE_FILE [--owner-pid HOST_PID] (remote; saves lease, redacts output)", "runner take --task ID [--parent EPIC --out NEW_PRIVATE_FILE --owner-pid HOST_PID] (remote; index, capture, publish and claim in one step; compact result)", "runner submit --lease-file PRIVATE_CLAIM --status pass|fail|blocked --summary TEXT --continue (remote; then take the task's next responsibility)", "task flow --task ID --mode single|multi [--verify owner|open] --reason TEXT --expected-revision REV --operation-id OP --idempotency-key KEY (remote; definition unchanged)", "task unbind --task ID --file PRIVATE_JSON --username REVIEWER --password-stdin (remote; release a single-runner owner)", "runner heartbeat|progress|interrupt --runner ID --lease-file PRIVATE_CLAIM_RECEIPT --file PRIVATE_JSON (remote)", "runner observe --runner ID --lease-file PRIVATE_CLAIM_RECEIPT --file PRIVATE_JSON [--repository REPO] (remote; optional local candidate read)", "runner submit --runner ID --lease-file PRIVATE_CLAIM_RECEIPT --repository REPO --file PRIVATE_RESULT_JSON [--artifacts-dir ABSOLUTE_DIR --dry-run] (result.artifacts uses repository or runtime: paths)", "runner submit --lease-file PRIVATE_CLAIM_RECEIPT --repository REPO --status pass|fail|blocked --summary TEXT [--exit-code N --candidate HASH] (zero-attachment result)", "runner show --runner ID | next --runner ID --parent EPIC | receipt --runner ID --idempotency-key KEY (remote)", "artifact upload --lease-file PRIVATE_JSON --attempt AT --candidate HASH ... (remote Agent evidence)", "remote runner run/resume-result/recover-claim are unsupported; local claim/verify/loop remain explicit local features", "server profile add --name NAME --url ORIGIN --token-stdin [--config-dir DIR --ca-file PUBLIC_PEM]", "project connect --profile NAME --remote-project ID [--project PATH --install-entry]", "operation show --idempotency-key KEY (remote)", "artifact upload --task ID --file LOCAL --expected-revision REV --operation-id OP --idempotency-key KEY (remote)", "artifact list --task ID | show --artifact ID | download --artifact ID --out NEW_FILE (remote)", "artifact reference --artifact ID --task ID --purpose reference --expected-revision REV --operation-id OP --idempotency-key KEY (remote)", "artifact upload-status --idempotency-key KEY (remote)", "artifact cancel --upload ID --operation-id OP --idempotency-key KEY (remote)", "repository register --repository ID --operation-id OP --idempotency-key KEY (remote)", "repository list (remote)", "candidate capture --task ID --repository REPO --checkout CHECKOUT --workspace WORKSPACE --runner RUNNER --expected-revision REV --operation-id OP --idempotency-key KEY (remote)", "candidate show --candidate ID | compare --before ID --after ID (remote)", "context publish --task ID --observation OBS --expected-revision REV --operation-id OP --idempotency-key KEY [--share-source PATH] (remote; context metadata by default)", "context show --task ID | --context ID (remote)", "context record-check --context ID --task ID --check CHECK --artifact REPORT --expected-revision REV --operation-id OP --idempotency-key KEY (remote; report source context-check:ID:CHECK)", "remote writes: --operation-id ID --idempotency-key KEY --expected-revision REV", "server backup --data-dir DIR --out NEW_DIR [--ack-stopped for legacy stopped server]", "server restore --data-dir EMPTY_DIR --from BACKUP", "server migrate --data-dir DIR --ack-stopped", "server verify-backup --from BACKUP", "server maintenance --url ORIGIN --username ADMIN --password-stdin [--action status|drain|quiesce|resume --reason TEXT --request-key KEY --deadline RFC3339 --ca-file PUBLIC_PEM]", "server health [--url http://127.0.0.1:7332] (private container probe)", "server bootstrap --data-dir DIR --username NAME --password-stdin", "server start --data-dir DIR [--addr 127.0.0.1:7332] [--origin URL] [--trusted-proxy CIDR] [--client-release-source TRUSTED_JSON --client-min-version EXACT --client-recommended-version EXACT]", "version [--check --project PATH --config-dir DIR] (CLI, project entry and Server protocols)", "doctor", "init [--server ORIGIN --profile NAME --remote-project ID | --create NAME] [--repository ID --machine-only|--project-only] [--username USER --password-stdin | --token-stdin] [--prefix DIR --from CLIENT_PACKAGE --host auto|codex|claude|both|none --update-policy notify|auto|pinned --pin-version EXACT --release-source TRUSTED_JSON] (Remote); init --bundle-dir DIR (Local)", "upgrade [--from DIR_OR_CLIENT_ARCHIVE | --source TRUSTED_JSON] [--version EXACT --prefix DIR --check --dry-run --ack-stopped]", "update [--project PATH] [--dry-run] [--migrate-entry (Remote)] [--from FULL_BUNDLE --prefix DIR --ack-stopped (Local)]", "task create --file definition.json (remote: definition may carry flow {mode: single|multi, verify: owner|open}; single binds the creating runner)", "task show|plan --task ID (also: task show ID)", "task list [--parent EPIC]", "task tree --task EPIC", "task progress --task EPIC", "task integrate --task EPIC [--external-file PRIVATE_JSON] [--context CONTEXT --impact-artifact ID --expected-revision REV --operation-id OP --idempotency-key KEY (Remote)] (external = {base: last accepted leaf, sources, reason})", "task reconcile-import --task ID --context CONTEXT --reason 核对结果 --start 继续起点 --expected-revision REV --operation-id OP --idempotency-key KEY (Remote)", "task review-failure --task ID --file review.json [--expected-revision REV --operation-id OP --idempotency-key KEY (Remote)]", "task review-brief --task ID --check HUMAN_CHECK --file brief.json [--executor NAME (Local) | --expected-revision REV --operation-id OP --idempotency-key KEY (Remote)] (brief = {summary, changes, steps[], focus[], evidence[]})", "task link --parent EPIC --task LEAF [--required=false] [--milestone NAME]", "plan prepare --task EPIC --file input.json", "plan preview --file proposal.json", "plan apply --file proposal.json --digest HASH", "plan recover --task EPIC --plan-id ID --reason TEXT", "plan abandon --task EPIC --plan-id ID --reason TEXT", "task edit --task ID --file definition.json --reason TEXT", "task pause --task ID --reason TEXT", "task cancel --task ID --reason TEXT", "task delete --task ID --reason TEXT", "task budget --task ID --max-seconds 0 --reason TEXT", "claim --task ID --executor NAME [--unit CHECK] [--owner-pid PERSISTENT_AGENT_PID]", "heartbeat --task ID --attempt ID --token TOKEN", "context --task ID", "progress --task ID --attempt ID --token TOKEN --file progress.json", "assess --file assessment.json [--attempt ID --token TOKEN]", "knowledge status", "knowledge index", "submit --file submission.json", "next --task ID", "work next --parent EPIC --runner ID [--capabilities A,B]", "work claim --parent EPIC --runner ID [--capabilities A,B] [--parallel --resources A,B] [--owner-pid PID]", "work release --parent EPIC --runner ID --reason TEXT", "work checkpoint --parent EPIC --runner ID", "resume --task ID [--ack-stopped] [--return-to execute]", "verify --task ID --check ID [--attempt ID --token TOKEN --executor RUNNER]", "confirm --task ID --kind plan|revision|delivery --decision approve|adjust|reject --revision N --plan-revision N --candidate HASH --reason TEXT --executor PERSON", "confirm --kind review --task ID --check ID --artifacts report.md --reason TEXT --executor PERSON", "dashboard [--addr 0.0.0.0:7331]", "loop run --task ID --config executor.json | --codex [--session EXACT_ID]", "loop run --parent EPIC --runner ID --config executor.json [--capabilities A,B]", "executor probe", "workspace bind --path WORKTREE", "knowledge search --query TEXT", "knowledge read --id ID", "migrate scan --out REPORT", "migrate plan --inventory REPORT/inventory.json --out REPORT", "migrate validate --plan REPORT/plan.json [--proposal proposal.json]", "migrate apply --plan REPORT/plan.json --approved-digest HASH [--proposal proposal.json]", "migrate verify|repair|rollback --migration ID", "activate --migration ID --approved-digest HASH --ack-drained", "storage stats", "storage backup --out NEW_DIR", "storage restore --from EXPORT_DIR", "storage prune [--before RFC3339] [--apply]", "repair"}, "global": "--project PATH; default text; --json for output protocol 1; --verbose; --no-color; errors stderr exit 1", "definition": core.Definition{}, "submission": core.Submission{}, "step_result": core.StepResult{}}, nil
	case "version":
		return versionCommand(a)
	case "doctor":
		return bootstrap.Doctor(root)
	case "upgrade", "update":
		if cmd == "upgrade" {
			return machineUpgradeCommand(a)
		}
		for flag, value := range a.Flags {
			if flag != "project" && flag != "prefix" && flag != "from" && flag != "bundle-dir" && flag != "dry-run" && flag != "ack-stopped" && flag != "json" && flag != "verbose" && flag != "no-color" {
				return nil, core.Error("UNKNOWN_FLAG", flag)
			}
			if !booleanFlag(flag) && value == "true" {
				return nil, core.Error("FLAG_VALUE_REQUIRED", flag)
			}
			if booleanFlag(flag) && value != "true" && value != "false" {
				return nil, core.Error("INVALID_FLAG_VALUE", flag)
			}
		}
		if cmd == "upgrade" && (a.Flags["project"] != "" || a.Flags["ack-stopped"] != "") {
			return nil, core.Error("INVALID_UPDATE_SCOPE", "upgrade updates the local installation; use update --project PATH for a project")
		}
		from := a.get("from", a.get("bundle-dir", ""))
		if a.Flags["from"] != "" && a.Flags["bundle-dir"] != "" && a.Flags["from"] != a.Flags["bundle-dir"] {
			return nil, core.Error("CONFLICTING_SOURCE", "use a single distribution source")
		}
		options := bootstrap.UpdateOptions{From: from, Prefix: a.get("prefix", ""), DryRun: a.has("dry-run"), AckStopped: a.has("ack-stopped")}
		if cmd == "upgrade" {
			return bootstrap.Upgrade(options)
		}
		return bootstrap.UpdateProject(root, options)
	case "refresh":
		return nil, core.Error("UNKNOWN_COMMAND", "refresh was removed; use update for the current project, or upgrade for the local AEL installation")
	}
	if cmd == "migrate scan" {
		inv, e := migration.Scan(root)
		if e != nil {
			return nil, e
		}
		if out := a.get("out", ""); out != "" {
			e = migration.SaveInventory(inv, out)
		}
		return inv, e
	}
	if cmd == "migrate plan" {
		var inv migration.Inventory
		if e := migration.ReadJSON(a.get("inventory", ""), &inv); e != nil {
			return nil, e
		}
		p, e := migration.MakePlan(inv)
		if e == nil && a.get("out", "") != "" {
			e = migration.SavePlan(p, a.get("out", ""))
		}
		return p, e
	}
	if cmd == "migrate validate" {
		var p migration.Plan
		if e := migration.ReadJSON(a.get("plan", ""), &p); e != nil {
			return nil, e
		}
		var proposal *migration.Proposal
		if a.get("proposal", "") != "" {
			proposal = &migration.Proposal{}
			if e := migration.ReadJSON(a.get("proposal", ""), proposal); e != nil {
				return nil, e
			}
		}
		d, e := migration.Validate(p, proposal)
		return map[string]string{"approved_digest": d, "plan_id": p.ID}, e
	}
	svc, _, e := bootstrap.Open(root)
	if e != nil {
		return nil, e
	}
	defer svc.Store.Close()
	if !a.has("json") {
		// Summaries need the open store. A display failure must not turn an
		// already successful mutation into an apparent command failure.
		defer func() { value = withTextSummaries(svc, value, cmd) }()
	}
	switch cmd {
	case "work next", "work claim":
		request := core.WorkRequest{Parent: a.get("parent", id), Runner: a.get("runner", ""), Capabilities: csvValues(a.get("capabilities", "")), Resources: csvValues(a.get("resources", "")), Parallel: a.has("parallel"), Workspace: a.get("workspace", ""), Session: a.get("session", "")}
		if cmd == "work next" {
			return svc.NextWork(request)
		}
		owner, identity := 0, ""
		if value := a.get("owner-pid", ""); value != "" {
			owner, e = strconv.Atoi(value)
			if e != nil {
				return nil, e
			}
			identity, e = process.Identity(owner)
			if e != nil {
				return nil, e
			}
		}
		selected, err := svc.ClaimNextWork(request)
		if err != nil || owner == 0 || selected.Action != "claimed" {
			return selected, err
		}
		started, err := startKeeper(svc, selected.Checkpoint.Task, *selected.Next, owner, identity)
		if err != nil {
			if selected.Next != nil && selected.Next.Attempt != nil {
				_, _ = svc.Interrupt(selected.Checkpoint.Task, selected.Next.Attempt.ID, selected.Next.Attempt.Token, "attached keeper could not be established")
			}
			return selected, err
		}
		selected.Next = &started
		return selected, nil
	case "work release":
		return svc.ReleaseWork(a.get("parent", id), a.get("runner", ""), a.get("reason", ""))
	case "work checkpoint":
		return svc.WorkCheckpoint(a.get("parent", id), a.get("runner", ""))
	case "plan prepare":
		var request core.PlanInput
		if e = input(a.get("file", ""), &request); e != nil {
			return nil, e
		}
		prepared, err := svc.PreparePlan(id, request)
		if err != nil {
			return nil, err
		}
		schema, err := assets.Files.ReadFile("plan-proposal.json")
		if err != nil {
			return nil, err
		}
		return planPreparationOutput{PlanPreparation: prepared, Schema: json.RawMessage(schema)}, nil
	case "plan preview":
		var proposal core.PlanProposal
		if e = input(a.get("file", ""), &proposal); e != nil {
			return nil, e
		}
		return svc.PreviewPlan(proposal)
	case "plan apply":
		var proposal core.PlanProposal
		if e = input(a.get("file", ""), &proposal); e != nil {
			return nil, e
		}
		return svc.ApplyPlan(proposal, a.get("digest", ""))
	case "plan recover":
		return svc.RecoverRestoredPlan(id, a.get("plan-id", ""), a.get("reason", ""))
	case "plan abandon":
		return svc.AbandonPlan(id, a.get("plan-id", ""), a.get("reason", ""))
	case "migrate apply":
		var p migration.Plan
		if e = migration.ReadJSON(a.get("plan", ""), &p); e != nil {
			return nil, e
		}
		var proposal *migration.Proposal
		if a.get("proposal", "") != "" {
			proposal = &migration.Proposal{}
			if e = migration.ReadJSON(a.get("proposal", ""), proposal); e != nil {
				return nil, e
			}
		}
		return migration.Apply(svc, p, proposal, a.get("approved-digest", ""))
	case "migrate verify":
		return migration.Verify(svc, a.get("migration", ""))
	case "migrate repair":
		return migration.Repair(svc, a.get("migration", ""))
	case "migrate rollback":
		return migration.Rollback(svc, a.get("migration", ""))
	case "activate":
		return migration.Activate(svc, a.get("migration", ""), a.get("approved-digest", ""), a.has("ack-drained"))
	case "workspace bind":
		return svc.BindWorkspace(a.get("path", ""))
	case "storage stats":
		return svc.StorageStats()
	case "storage backup":
		return svc.Backup(a.get("out", ""))
	case "storage restore":
		return svc.Restore(a.get("from", ""))
	case "storage prune":
		before := time.Now().UTC().Add(-30 * 24 * time.Hour)
		if value := a.get("before", ""); value != "" {
			before, e = time.Parse(time.RFC3339, value)
			if e != nil {
				return nil, e
			}
		}
		return svc.Prune(before, a.has("apply"))
	case "repair":
		if e = svc.Store.Flush(); e == nil {
			e = svc.RecoverDefinitions()
		}
		return map[string]string{"outbox": "repaired or conflict retained", "records": "project checkpoints reconciled"}, e
	case "task create":
		var d core.Definition
		if e = input(a.get("file", ""), &d); e != nil {
			return nil, e
		}
		return svc.Create(d)
	case "task edit":
		var d core.Definition
		if e = input(a.get("file", ""), &d); e != nil {
			return nil, e
		}
		return svc.Edit(id, d, a.get("reason", ""))
	case "task budget":
		seconds, e := strconv.Atoi(a.get("max-seconds", ""))
		if e != nil {
			return nil, e
		}
		return svc.SetTimeLimit(id, seconds, a.get("reason", ""))
	case "task list":
		var limit, offset, days int
		fmt.Sscan(a.get("limit", "20"), &limit)
		fmt.Sscan(a.get("offset", "0"), &offset)
		fmt.Sscan(a.get("days", "0"), &days)
		return svc.QueryPage(core.Query{Limit: limit, Offset: offset, Days: days, Text: a.get("query", ""), Board: a.get("board", ""), Parent: a.get("parent", "")})
	case "task tree", "task progress":
		return svc.Tree(id)
	case "task integrate":
		if file := a.get("external-file", ""); file != "" {
			var external core.ExternalIntegration
			if e = input(file, &external); e != nil {
				return nil, e
			}
			return svc.PrepareEpicIntegrationWith(id, &external)
		}
		return svc.PrepareEpicIntegration(id)
	case "task review-failure":
		var review core.FailureReview
		if e = input(a.get("file", ""), &review); e != nil {
			return nil, e
		}
		return svc.ReviewFailure(id, review)
	case "task review-brief":
		brief, e := reviewBriefInput(a)
		if e != nil {
			return nil, e
		}
		return svc.RecordReviewBrief(id, brief, a.get("executor", "agent"))
	case "task link":
		required := a.get("required", "true")
		if required != "true" && required != "false" {
			return nil, core.Error("INVALID_FLAG_VALUE", "required")
		}
		return svc.LinkEpic(a.get("parent", ""), id, required == "true", a.get("milestone", ""))
	case "task show", "task plan", "next":
		return svc.Next(id)
	case "claim":
		owner := 0
		identity := ""
		if value := a.get("owner-pid", ""); value != "" {
			owner, e = strconv.Atoi(value)
			if e != nil {
				return nil, e
			}
			identity, e = process.Identity(owner)
			if e != nil {
				return nil, e
			}
		}
		n, e := svc.Claim(id, a.get("unit", ""), executor, a.get("workspace", ""), a.get("session", ""))
		if e != nil || owner == 0 {
			return n, e
		}
		return startKeeper(svc, id, n, owner, identity)
	case "lease watch":
		owner, e := strconv.Atoi(a.get("owner-pid", ""))
		if e != nil {
			return nil, e
		}
		identity := os.Getenv("AEL_LEASE_OWNER_ID")
		if identity == "" {
			return nil, core.Error("OWNER_IDENTITY_REQUIRED", "use claim --owner-pid with the Agent's persistent PID")
		}
		attempt, token := a.get("attempt", ""), os.Getenv("AEL_LEASE_TOKEN")
		current, e := process.Identity(owner)
		if e != nil {
			return nil, e
		}
		if current != identity {
			return nil, core.Error("OWNER_CHANGED", "")
		}
		if _, e = svc.Heartbeat(id, attempt, token); e != nil {
			return nil, e
		}
		if os.Getenv("AEL_LEASE_READY") == "1" {
			ready := os.NewFile(3, "lease-ready")
			if ready == nil {
				return nil, core.Error("KEEPER_HANDSHAKE_FAILED", "")
			}
			_, e = ready.Write([]byte{1})
			ready.Close()
			if e != nil {
				return nil, e
			}
		}
		return nil, svc.WatchLease(context.Background(), id, attempt, token, owner, identity, 20*time.Second)
	case "heartbeat":
		return svc.Heartbeat(id, a.get("attempt", ""), a.get("token", ""))
	case "submit":
		var sub core.Submission
		if e = input(a.get("file", ""), &sub); e != nil {
			return nil, e
		}
		return svc.Submit(sub)
	case "verify":
		if a.get("attempt", "") != "" || a.get("token", "") != "" {
			if a.get("attempt", "") == "" || a.get("token", "") == "" {
				return nil, core.Error("ATTEMPT_TOKEN_REQUIRED", "supply both attempt and token")
			}
			return svc.VerifyClaim(id, a.get("check", ""), executor, a.get("attempt", ""), a.get("token", ""))
		}
		return svc.Verify(id, a.get("check", ""), executor)
	case "resume":
		return svc.Resume(id, a.get("return-to", ""), a.has("ack-stopped"))
	case "task cancel":
		return svc.Cancel(id, a.get("reason", ""))
	case "task delete":
		return svc.Delete(id, a.get("reason", ""))
	case "task pause":
		return svc.Pause(id, a.get("reason", ""))
	case "confirm":
		if a.get("kind", "") == "check-status" {
			return svc.RecordOptionalStatus(id, a.get("check", ""), a.get("status", ""), executor, a.get("reason", ""))
		}
		if a.get("kind", "") == "review" {
			return svc.Review(id, a.get("check", ""), executor, a.get("reason", ""), strings.Split(a.get("artifacts", ""), ","))
		}
		var rev, plan int
		fmt.Sscan(a.get("revision", "0"), &rev)
		fmt.Sscan(a.get("plan-revision", "0"), &plan)
		return svc.Confirm(id, a.get("kind", ""), a.get("decision", ""), executor, a.get("reason", ""), a.get("candidate", ""), rev, plan)
	case "executor probe":
		return execution.ProbeCodex()
	case "loop run":
		var c execution.Config
		if path := a.get("config", ""); path != "" {
			if e = input(path, &c); e != nil {
				return nil, e
			}
		}
		c.Codex = c.Codex || a.has("codex")
		c.Session = a.get("session", c.Session)
		if parent := a.get("parent", ""); parent != "" {
			c.Runner = a.get("runner", c.Runner)
			if value := a.get("capabilities", ""); value != "" {
				c.Capabilities = csvValues(value)
			}
			if value := a.get("resources", ""); value != "" {
				c.Resources = csvValues(value)
			}
			c.Parallel = c.Parallel || a.has("parallel")
			return execution.RunEpic(svc, parent, c)
		}
		return execution.Run(svc, id, c)
	case "progress":
		var p core.Progress
		if e = input(a.get("file", ""), &p); e != nil {
			return nil, e
		}
		return svc.Progress(id, a.get("attempt", ""), a.get("token", ""), p)
	case "assess":
		var r core.Assessment
		if e = input(a.get("file", ""), &r); e != nil {
			return nil, e
		}
		if a.get("attempt", "") != "" || a.get("token", "") != "" {
			if a.get("attempt", "") == "" || a.get("token", "") == "" {
				return nil, core.Error("ATTEMPT_TOKEN_REQUIRED", "supply both attempt and token")
			}
			return svc.AssessExisting(r, a.get("attempt", ""), a.get("token", ""))
		}
		return svc.Assess(r)
	case "knowledge index":
		c, e := knowledge.Index(svc.Root)
		if e == nil {
			e = knowledge.Sync(svc)
		}
		return c, e
	case "knowledge status":
		return knowledge.Status(svc.Root), nil
	case "context":
		return knowledge.Context(svc, id, a.get("query", ""), 12000)
	case "knowledge search":
		return knowledge.Search(svc.Root, a.get("query", ""))
	case "knowledge read":
		if version := a.get("version", ""); version != "" {
			return knowledge.ReadVersion(svc, a.get("id", ""), version)
		}
		all, e := knowledge.ReadAll(svc.Root)
		if e != nil {
			return nil, e
		}
		for _, r := range all {
			if r.ID == a.get("id", "") {
				return r, nil
			}
		}
		return nil, core.Error("KNOWLEDGE_MISSING", a.get("id", ""))
	case "dashboard":
		return nil, server.Listen(svc, a.get("addr", "0.0.0.0:7331"), nil, func(url string) {
			_ = writeOutput(os.Stdout, map[string]string{"url": url}, a.has("json"), a.has("verbose"))
		})
	default:
		return nil, core.Error("UNKNOWN_COMMAND", cmd)
	}
}

// The owner is persisted before spawning. Readiness proves the detached keeper
// opened the same runtime and renewed the claim before success is reported.
func startKeeper(s *core.Service, id string, n core.Next, owner int, identity string) (core.Next, error) {
	original := n.Attempt
	var e error
	n, e = s.BindLeaseOwner(id, original.ID, original.Token, owner, identity)
	if e != nil {
		return n, e
	}
	failed := func(e error) (core.Next, error) {
		_, _ = s.Interrupt(id, original.ID, original.Token, "attached keeper failed to start: "+e.Error())
		return n, e
	}
	exe, e := os.Executable()
	if e != nil {
		return failed(e)
	}
	reader, writer, e := os.Pipe()
	if e != nil {
		return failed(e)
	}
	defer reader.Close()
	defer writer.Close()
	dir := filepath.Join(s.Store.Dir, "artifacts", original.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return failed(e)
	}
	log, e := os.OpenFile(filepath.Join(dir, "keeper.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return failed(e)
	}
	defer log.Close()
	watcher := process.Command(context.Background(), exe, "lease", "watch", "--project", s.Root, "--task", id, "--attempt", original.ID, "--owner-pid", strconv.Itoa(owner))
	watcher.Env = append(os.Environ(), "AEL_LEASE_TOKEN="+original.Token, "AEL_LEASE_OWNER_ID="+identity, "AEL_LEASE_READY=1")
	watcher.Stderr = log
	if e = launchLeaseWatcher(watcher, reader, writer, 5*time.Second, false); e != nil {
		return failed(e)
	}
	n.KeeperPID = watcher.Process.Pid
	_ = watcher.Process.Release()
	return n, nil
}

// launchLeaseWatcher starts a detached renewal process and waits for its
// readiness marker. With keepOnTimeout a slow first renewal is reported as
// errKeeperUnconfirmed while the keeper keeps running: it still owns the
// renewal and stops on its own when the owner exits or the lease is lost.
var errKeeperUnconfirmed = core.Error("KEEPER_UNCONFIRMED", "keeper is running but its first renewal was not confirmed in time")

func launchLeaseWatcher(watcher *exec.Cmd, reader, writer *os.File, timeout time.Duration, keepOnTimeout bool) error {
	watcher.ExtraFiles = []*os.File{writer}
	var e error
	if e = watcher.Start(); e != nil {
		return e
	}
	writer.Close()
	ready := make(chan error, 1)
	go func() {
		var marker [1]byte
		_, e := io.ReadFull(reader, marker[:])
		if e == nil && marker[0] != 1 {
			e = core.Error("KEEPER_HANDSHAKE_FAILED", "")
		}
		ready <- e
	}()
	select {
	case e = <-ready:
	case <-time.After(timeout):
		if keepOnTimeout {
			return errKeeperUnconfirmed
		}
		e = core.Error("KEEPER_START_TIMEOUT", "")
	}
	if e != nil {
		_ = process.StopGroup(watcher.Process.Pid)
		_ = watcher.Wait()
		return e
	}
	return nil
}
