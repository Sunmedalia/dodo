package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GoalCriterion represents one verifiable acceptance criterion tracked during /goal mode.
type GoalCriterion struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Status   string `json:"status"` // "pending" | "in_progress" | "verified" | "blocked"
	Evidence string `json:"evidence,omitempty"`
}

// GoalUpdateRequest is passed to ExecContext.OnGoalUpdate by goal_update.
type GoalUpdateRequest struct {
	Action   string          `json:"action"` // "set_criteria" | "complete" | "block"
	Criteria []GoalCriterion `json:"criteria,omitempty"`
	Summary  string          `json:"summary,omitempty"`
	Evidence []string        `json:"evidence,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	Question string          `json:"question,omitempty"`
}

// GoalUpdateResult is returned by the harness after validating a goal_update call.
type GoalUpdateResult struct {
	Accepted bool
	Title    string
	Message  string
}

// GoalUpdateTool lets the agent declare acceptance criteria, request goal
// completion (validated against deterministic harness gates), or report a blocker.
type GoalUpdateTool struct{}

func (GoalUpdateTool) Name() string   { return "goal_update" }
func (GoalUpdateTool) Kind() string   { return "think" }
func (GoalUpdateTool) ReadOnly() bool { return false }
func (GoalUpdateTool) Description() string {
	return "Track or conclude the active autonomous /goal run. Use set_criteria to record verifiable acceptance criteria, complete to request goal completion (checked against criteria, plan, verify command, and optional audit), or block when human input is required."
}
func (GoalUpdateTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["set_criteria", "complete", "block"],
      "description": "set_criteria=replace acceptance criteria list, complete=request completion gate check, block=pause because human input or external dependency is required"
    },
    "criteria": {
      "type": "array",
      "description": "Full ordered list of acceptance criteria (required for set_criteria)",
      "items": {
        "type": "object",
        "properties": {
          "id": {"type": "string", "description": "Short unique identifier (e.g. c1, tests)"},
          "text": {"type": "string", "description": "Concrete verifiable requirement"},
          "status": {"type": "string", "enum": ["pending", "in_progress", "verified", "blocked"]},
          "evidence": {"type": "string", "description": "Verification command/output or file reference"}
        },
        "required": ["id", "text", "status"]
      }
    },
    "summary": {"type": "string", "description": "Concise final summary of what was accomplished and verified (required for complete)"},
    "evidence": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Optional list of verification commands, outputs, or file references"
    },
    "reason": {"type": "string", "description": "Concrete blocker reason (required for block)"},
    "question": {"type": "string", "description": "Optional specific question for the user (for block)"}
  },
  "required": ["action"],
  "additionalProperties": false
}`)
}

// NormalizeGoalCriterionStatus canonicalizes criterion status values.
func NormalizeGoalCriterionStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "verified", "done", "completed", "complete", "passed":
		return "verified"
	case "in_progress", "in-progress", "in progress", "active", "working":
		return "in_progress"
	case "blocked", "stuck", "failed":
		return "blocked"
	default:
		return "pending"
	}
}

func (GoalUpdateTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var req GoalUpdateRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return ToolOutput{IsError: true, Text: "goal_update requires valid JSON: " + err.Error()}
	}
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	req.Summary = strings.TrimSpace(req.Summary)
	req.Reason = strings.TrimSpace(req.Reason)
	req.Question = strings.TrimSpace(req.Question)

	switch req.Action {
	case "set_criteria":
		if len(req.Criteria) == 0 {
			return ToolOutput{IsError: true, Text: "goal_update action=set_criteria requires a non-empty \"criteria\" array."}
		}
		clean := make([]GoalCriterion, 0, len(req.Criteria))
		for i, c := range req.Criteria {
			text := strings.Join(strings.Fields(c.Text), " ")
			if text == "" {
				continue
			}
			id := strings.TrimSpace(c.ID)
			if id == "" {
				id = fmt.Sprintf("c%d", i+1)
			}
			clean = append(clean, GoalCriterion{
				ID:       id,
				Text:     text,
				Status:   NormalizeGoalCriterionStatus(c.Status),
				Evidence: strings.TrimSpace(c.Evidence),
			})
		}
		if len(clean) == 0 {
			return ToolOutput{IsError: true, Text: "goal_update action=set_criteria requires at least one criterion with non-empty \"text\"."}
		}
		req.Criteria = clean
	case "complete":
		if req.Summary == "" {
			return ToolOutput{IsError: true, Text: "goal_update action=complete requires a non-empty \"summary\"."}
		}
	case "block":
		if req.Reason == "" {
			return ToolOutput{IsError: true, Text: "goal_update action=block requires a non-empty \"reason\"."}
		}
	default:
		return ToolOutput{IsError: true, Text: fmt.Sprintf("unsupported goal_update action %q (expected set_criteria, complete, or block)", req.Action)}
	}

	if ec == nil || ec.OnGoalUpdate == nil {
		return ToolOutput{IsError: true, Text: "goal_update is only available during an active /goal run."}
	}

	res, err := ec.OnGoalUpdate(ctx, req)
	if err != nil {
		return ToolOutput{IsError: true, Title: "goal_update failed", Text: err.Error()}
	}
	if !res.Accepted {
		title := res.Title
		if title == "" {
			title = "Goal gate rejected"
		}
		return ToolOutput{IsError: true, Title: title, Text: res.Message}
	}
	title := res.Title
	if title == "" {
		title = "Goal updated"
	}
	return ToolOutput{Title: title, Text: res.Message}
}
