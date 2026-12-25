package orchsvc

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agentport"
	"dodo/internal/config"
	o "dodo/internal/orchestration"
)

type workerTool struct {
	orch                             *Service
	name, op, desc, caller, dispatch string
	read                             bool
}

// EnvVarValue extracts the trimmed value of the last matching KEY=VALUE entry in env.
func EnvVarValue(env []string, key string) string {
	prefix := key + "="
	val := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, prefix); ok {
			val = v
		}
	}
	return strings.TrimSpace(val)
}

// WorkerTools returns the host-provided orchestration tools exposed to an agent
// pane (coordinator tools when DODO_DISPATCH_ID is empty, or dispatched worker
// tools when set).
func (s *Service) WorkerTools(uid string, env []string) []agentport.HostTool {
	dispatch := EnvVarValue(env, "DODO_DISPATCH_ID")
	var list []agentport.HostTool
	add := func(name, op, desc string, read bool) {
		list = append(list, workerTool{s, name, op, desc, uid, dispatch, read})
	}
	if dispatch == "" {
		add("WorkerStart", "worker.start", "Start a supervised worker with spec and agent. Omit run to create a run. Wait for notifications.", false)
		add("WorkerStop", "worker.stop", "Cancel worker by id.", false)
		add("TaskCreate", "task.create", "Create and schedule a task in run, with optional depends (task ids).", false)
	} else {
		add("WorkerReport", "worker.done", "Report this worker's final status succeeded or failed with summary.", false)
	}
	add("NoticeAck", "run.ack", "Acknowledge a received notification batch using its notice id.", false)
	add("WorkerList", "worker.list", "List worker attempts, optionally in run.", true)
	add("TaskStatus", "task.show", "Read a task by id and optional run.", true)
	add("TaskWait", "task.wait", "Wait up to 30s for a task by id. Returns latest status on timeout.", true)
	return list
}

func (t workerTool) Name() string        { return t.name }
func (t workerTool) Kind() string        { return "other" }
func (t workerTool) ReadOnly() bool      { return t.read }
func (t workerTool) Description() string { return t.desc }

func (t workerTool) Schema() json.RawMessage {
	switch t.name {
	case "WorkerStart":
		return json.RawMessage(`{"type":"object","properties":{"agent":{"type":"string","enum":["claude","codex","dodo","gemini"]},"spec":{"type":"string","description":"Task instructions"},"run":{"type":"string","description":"Optional run ID"},"worktree":{"type":"string","description":"new|new-child|current|existing:<ws>"},"requestId":{"type":"string","description":"Idempotency key"}},"required":["agent","spec"],"additionalProperties":false}`)
	case "WorkerStop":
		return json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"Worker ID"}},"required":["id"],"additionalProperties":false}`)
	case "TaskCreate":
		return json.RawMessage(`{"type":"object","properties":{"run":{"type":"string"},"id":{"type":"string","description":"Task ID"},"agent":{"type":"string","enum":["claude","codex","dodo","gemini"]},"spec":{"type":"string"},"depends":{"type":"array","items":{"type":"string"}},"worktree":{"type":"string"},"requestId":{"type":"string"}},"required":["run","id","agent","spec"],"additionalProperties":false}`)
	case "WorkerReport":
		return json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["succeeded","failed"]},"summary":{"type":"string"},"baseCommit":{"type":"string"},"changedPaths":{"type":"array","items":{"type":"string"}},"testCommand":{"type":"string"},"exitCode":{"type":"integer"},"evidence":{"type":"array","items":{"type":"string"}},"artifacts":{"type":"array","items":{"type":"string"}},"unresolved":{"type":"array","items":{"type":"string"}}},"required":["status","summary"],"additionalProperties":false}`)
	case "NoticeAck":
		return json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"Notice ID"}},"required":["id"],"additionalProperties":false}`)
	case "WorkerList":
		return json.RawMessage(`{"type":"object","properties":{"run":{"type":"string","description":"Optional run ID"}},"additionalProperties":false}`)
	case "TaskStatus", "TaskWait":
		return json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"Task ID"},"run":{"type":"string","description":"Optional run ID"}},"required":["id"],"additionalProperties":false}`)
	default:
		return json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	}
}

func (t workerTool) Execute(ctx context.Context, ec *agentport.HostToolContext, b json.RawMessage) agentport.HostToolOutput {
	fail := func(s string) agentport.HostToolOutput { return agentport.HostToolOutput{IsError: true, Text: s} }
	var in struct {
		ID, Run, Agent, Spec, Worktree, Status, Summary, RequestID string
		BaseCommit, TestCommand                                    string
		ExitCode                                                   *int
		Depends, ChangedPaths, Evidence, Artifacts, Unresolved     []string
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return fail(err.Error())
	}
	if !t.read {
		if ec == nil || ec.ReadOnly || !config.IsWritableMode(ec.Mode) {
			return fail("writable mode required")
		}
		if t.op != "worker.done" && t.op != "run.ack" && !ec.BypassPermissions {
			if ec.RequestPermission == nil {
				return fail("worker action denied")
			}
			perm, err := ec.RequestPermission(ctx, acp.RequestPermissionParams{
				ToolCall: acp.ToolCallSummary{
					ToolCallID: o.ID("worker"),
					Title:      t.name + " " + string(b),
					Kind:       "execute",
				},
				Options: []acp.PermissionOption{
					{OptionID: "allow_once", Name: "Allow", Kind: acp.PermissionAllowOnce},
					{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
				},
			})
			if err != nil || perm.Outcome.Outcome != acp.OutcomeSelected || perm.Outcome.OptionID != "allow_once" {
				return fail("worker action denied")
			}
		}
	}
	q := o.Request{
		Op:           t.op,
		Caller:       t.caller,
		Dispatch:     t.dispatch,
		ID:           in.ID,
		Run:          in.Run,
		Agent:        in.Agent,
		Spec:         in.Spec,
		Worktree:     in.Worktree,
		Status:       in.Status,
		Summary:      in.Summary,
		RequestID:    in.RequestID,
		Depends:      in.Depends,
		BaseCommit:   in.BaseCommit,
		ChangedPaths: in.ChangedPaths,
		TestCommand:  in.TestCommand,
		ExitCode:     in.ExitCode,
		Evidence:     in.Evidence,
		Artifacts:    in.Artifacts,
		Unresolved:   in.Unresolved,
	}
	wait := t.op == "task.wait"
	if wait {
		q.Op = "task.show"
	}
	until := time.Now().Add(30 * time.Second)
	for {
		out, err := t.orch.Orchestrate(ctx, q)
		if err != nil {
			return fail(err.Error())
		}
		if !wait || len(out.Tasks) != 1 || o.Terminal(out.Tasks[0].Status) || out.Tasks[0].Status == "unknown" || out.Tasks[0].Status == "blocked" || time.Now().After(until) {
			raw, _ := json.Marshal(out)
			return agentport.HostToolOutput{Text: string(raw)}
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err().Error())
		case <-time.After(300 * time.Millisecond):
		}
	}
}
