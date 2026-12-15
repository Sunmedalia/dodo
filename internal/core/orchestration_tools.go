package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	o "dodo/internal/orchestration"
)

type workerTool struct {
	mgr                              *WorkspaceManager
	name, op, desc, caller, dispatch string
	read                             bool
}

func (m *WorkspaceManager) workerTools(uid string, env []string) []tools.Tool {
	var dispatch string
	for _, v := range env {
		if value, ok := strings.CutPrefix(v, "DODO_DISPATCH_ID="); ok {
			dispatch = value
		}
	}
	var list []tools.Tool
	add := func(name, op, desc string, read bool) {
		list = append(list, workerTool{m, name, op, desc, uid, dispatch, read})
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

func (t workerTool) Name() string { return t.name }
func (t workerTool) Kind() string { return "other" }

func (t workerTool) ReadOnly() bool      { return t.read }
func (t workerTool) Description() string { return t.desc }

func (t workerTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"run":{"type":"string"},"agent":{"type":"string","enum":["claude","codex","dodo","gemini"]},"spec":{"type":"string"},"depends":{"type":"array","items":{"type":"string"}},"worktree":{"type":"string"},"status":{"type":"string"},"summary":{"type":"string"},"requestId":{"type":"string"}},"additionalProperties":false}`)
}

func (t workerTool) Execute(ctx context.Context, ec *tools.ExecContext, b json.RawMessage) tools.ToolOutput {
	fail := func(s string) tools.ToolOutput { return tools.ToolOutput{IsError: true, Text: s} }
	var in struct {
		ID, Run, Agent, Spec, Worktree, Status, Summary, RequestID string
		Depends                                                    []string
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return fail(err.Error())
	}
	if !t.read {
		if ec == nil || ec.Host == nil || ec.Host.ReadOnly() || !config.IsWritableMode(ec.Mode) {
			return fail("writable mode required")
		}
		if t.op != "worker.done" && t.op != "run.ack" && !ec.BypassPermissions {
			perm, err := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{ToolCall: acp.ToolCallSummary{ToolCallID: o.ID("worker"), Title: t.name + " " + string(b), Kind: "execute"}, Options: []acp.PermissionOption{{OptionID: "allow_once", Name: "Allow", Kind: acp.PermissionAllowOnce}, {OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce}}})
			if err != nil || perm.Outcome.Outcome != acp.OutcomeSelected || perm.Outcome.OptionID != "allow_once" {
				return fail("worker action denied")
			}
		}
	}
	q := o.Request{Op: t.op, Caller: t.caller, Dispatch: t.dispatch, ID: in.ID, Run: in.Run, Agent: in.Agent, Spec: in.Spec, Worktree: in.Worktree, Status: in.Status, Summary: in.Summary, RequestID: in.RequestID, Depends: in.Depends}
	wait := t.op == "task.wait"
	if wait {
		q.Op = "task.show"
	}
	until := time.Now().Add(30 * time.Second)
	for {
		out, err := t.mgr.Orchestrate(ctx, q)
		if err != nil {
			return fail(err.Error())
		}
		if !wait || len(out.Tasks) != 1 || o.Terminal(out.Tasks[0].Status) || out.Tasks[0].Status == "unknown" || out.Tasks[0].Status == "blocked" || time.Now().After(until) {
			b, _ := json.Marshal(out)
			return tools.ToolOutput{Text: string(b)}
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err().Error())
		case <-time.After(300 * time.Millisecond):
		}
	}
}
