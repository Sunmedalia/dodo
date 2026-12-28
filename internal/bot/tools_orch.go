package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

func registerOrchTools(ops WorkbenchOps) []botTool {
	return []botTool{
		{
			Name:        "dodo_run_list",
			Description: "List all orchestration runs, tasks, workers, and open human decision gates.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			ReadOnly:    true,
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return ops.ListRuns(ctx)
			},
		},
		{
			Name:        "dodo_run_create",
			Description: "Create a new multi-agent orchestration run.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["title"],
				"properties":{"title":{"type":"string","description":"Short title describing the orchestration run"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Title string `json:"title"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Title) == "" {
					return nil, fmt.Errorf("title is required")
				}
				runID, err := ops.CreateRun(ctx, in.Title)
				if err != nil {
					return nil, err
				}
				return map[string]any{"runId": runID, "title": in.Title}, nil
			},
		},
		{
			Name:        "dodo_task_create",
			Description: "Create a task in an orchestration run assigned to an external CLI agent (claude, codex, or gemini).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["runId","title"],
				"properties":{
					"runId":{"type":"string","description":"Orchestration run ID"},
					"title":{"type":"string","description":"Task title"},
					"spec":{"type":"string","description":"Detailed task instructions for the external CLI worker"},
					"agent":{"type":"string","enum":["claude","codex","gemini"],"description":"External CLI agent (default claude)"},
					"worktree":{"type":"string","description":"Worktree mode: new, new-child, current (or shared), or existing:<workspace>"},
					"depends":{"type":"array","items":{"type":"string"},"description":"Optional prerequisite task IDs"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					RunID    string   `json:"runId"`
					Title    string   `json:"title"`
					Spec     string   `json:"spec"`
					Agent    string   `json:"agent"`
					Worktree string   `json:"worktree"`
					Depends  []string `json:"depends"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.RunID) == "" || strings.TrimSpace(in.Title) == "" {
					return nil, fmt.Errorf("runId and title are required")
				}
				return ops.CreateTask(ctx, appport.CreateTaskRequest{
					RunID:    in.RunID,
					Title:    in.Title,
					Spec:     in.Spec,
					Agent:    in.Agent,
					Worktree: normalizeBotWorktreeMode(in.Worktree),
					Depends:  in.Depends,
				})
			},
		},
		{
			Name:        "dodo_worker_start",
			Description: "Start a supervised external CLI worker (claude, codex, or gemini) for an existing task or a new ad-hoc spec.",
			Schema: json.RawMessage(`{
				"type":"object",
				"properties":{
					"runId":{"type":"string","description":"Optional run ID (auto-creates run if empty)"},
					"taskId":{"type":"string","description":"Existing task ID (omit to create a new task with spec)"},
					"title":{"type":"string","description":"Title for new task"},
					"spec":{"type":"string","description":"Prompt/spec for new task"},
					"agent":{"type":"string","enum":["claude","codex","gemini"],"description":"External CLI agent (default claude)"},
					"worktree":{"type":"string","description":"Worktree mode: new, new-child, current (or shared), or existing:<workspace>"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					RunID    string `json:"runId"`
					TaskID   string `json:"taskId"`
					Title    string `json:"title"`
					Spec     string `json:"spec"`
					Agent    string `json:"agent"`
					Worktree string `json:"worktree"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.TaskID) == "" && strings.TrimSpace(in.Spec) == "" {
					return nil, fmt.Errorf("taskId or spec is required")
				}
				return ops.StartWorker(ctx, appport.StartWorkerRequest{
					RunID:    in.RunID,
					TaskID:   in.TaskID,
					Title:    in.Title,
					Spec:     in.Spec,
					Agent:    in.Agent,
					Worktree: normalizeBotWorktreeMode(in.Worktree),
				})
			},
		},
		{
			Name:        "dodo_worker_stop",
			Description: "Stop a running orchestration worker by worker ID.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["workerId"],
				"properties":{"workerId":{"type":"string","description":"Worker ID from dodo_run_list"}}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					WorkerID string `json:"workerId"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.StopWorker(ctx, in.WorkerID); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "workerId": in.WorkerID}, nil
			},
		},
		{
			Name:        "dodo_task_retry",
			Description: "Retry a failed or blocked orchestration task.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["runId","taskId"],
				"properties":{
					"runId":{"type":"string"},
					"taskId":{"type":"string"},
					"agent":{"type":"string","enum":["claude","codex","gemini"],"description":"Optional override external CLI agent"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					RunID  string `json:"runId"`
					TaskID string `json:"taskId"`
					Agent  string `json:"agent"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.RetryTask(ctx, in.RunID, in.TaskID, in.Agent); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "runId": in.RunID, "taskId": in.TaskID}, nil
			},
		},
		{
			Name:        "dodo_run_diff",
			Description: "Inspect the combined diff and treeHash fingerprint of worker outputs in an orchestration run (read-only).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["runId"],
				"properties":{"runId":{"type":"string","description":"Orchestration run ID"}}
			}`),
			ReadOnly: true,
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					RunID string `json:"runId"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.DiffRun(ctx, in.RunID)
			},
		},
		{
			Name:        "dodo_run_integrate",
			Description: "Integrate succeeded worker patches from a run into an integration worktree (requires treeHash from dodo_run_diff and user confirmation).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["runId","confirmedTreeHash"],
				"properties":{
					"runId":{"type":"string","description":"Orchestration run ID"},
					"confirmedTreeHash":{"type":"string","description":"Exact treeHash returned by dodo_run_diff"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					RunID             string `json:"runId"`
					ConfirmedTreeHash string `json:"confirmedTreeHash"`
				}
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Integrate run %q", in.RunID), fmt.Sprintf("runId=%s treeHash=%s", in.RunID, in.ConfirmedTreeHash)
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					RunID             string `json:"runId"`
					ConfirmedTreeHash string `json:"confirmedTreeHash"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				return ops.IntegrateRun(ctx, in.RunID, in.ConfirmedTreeHash)
			},
		},
		{
			Name:        "dodo_gate_resolve",
			Description: "Resolve an open human decision gate on an orchestration task (requires confirmation).",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["gateId","choice"],
				"properties":{
					"gateId":{"type":"string","description":"Gate ID from dodo_run_list"},
					"choice":{"type":"string","description":"Selected option or resolution text"}
				}
			}`),
			Destructive: func(raw json.RawMessage) (bool, string, string) {
				var in struct {
					GateID string `json:"gateId"`
					Choice string `json:"choice"`
				}
				_ = json.Unmarshal(raw, &in)
				return true, fmt.Sprintf("Resolve gate %q with %q", in.GateID, in.Choice), fmt.Sprintf("gateId=%s choice=%s", in.GateID, in.Choice)
			},
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					GateID string `json:"gateId"`
					Choice string `json:"choice"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if err := ops.ResolveGate(ctx, in.GateID, in.Choice); err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "gateId": in.GateID, "choice": in.Choice}, nil
			},
		},
		{
			Name:        "dodo_workflow_list",
			Description: "List available declarative multi-agent workflows.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			ReadOnly:    true,
			Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
				return ops.ListWorkflows(ctx)
			},
		},
		{
			Name:        "dodo_workflow_run",
			Description: "Start a declarative multi-agent workflow with optional template variables.",
			Schema: json.RawMessage(`{
				"type":"object",
				"required":["name"],
				"properties":{
					"name":{"type":"string","description":"Workflow name from dodo_workflow_list"},
					"vars":{"type":"object","additionalProperties":{"type":"string"},"description":"Template variables"}
				}
			}`),
			Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var in struct {
					Name string            `json:"name"`
					Vars map[string]string `json:"vars"`
				}
				if err := unmarshalArgs(raw, &in); err != nil {
					return nil, err
				}
				if strings.TrimSpace(in.Name) == "" {
					return nil, fmt.Errorf("workflow name is required")
				}
				return ops.RunWorkflow(ctx, in.Name, in.Vars)
			},
		},
	}
}

func normalizeBotWorktreeMode(mode string) string {
	m := strings.TrimSpace(mode)
	if strings.EqualFold(m, "shared") {
		return "current"
	}
	return m
}
