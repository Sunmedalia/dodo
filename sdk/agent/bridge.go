package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/agent/tools"
)

func convertCapabilities(c agentrt.Capabilities) Capabilities {
	return Capabilities{
		InstanceID:        c.InstanceID,
		SessionID:         c.SessionID,
		WorkspaceDir:      c.WorkspaceRoot,
		Mode:              c.Mode,
		ProviderID:        c.ProviderID,
		Model:             c.Model,
		AvailableTools:    append([]string(nil), c.AvailableTools...),
		DeferredTools:     append([]string(nil), c.DeferredTools...),
		SupportedRunModes: append([]string(nil), c.SupportedRunModes...),
		Host: HostCapabilities{
			Inbox:         c.Host.Inbox,
			Group:         c.Host.Group,
			Orchestration: c.Host.Orchestration,
			Interactive:   c.Host.Interactive,
			ReadOnly:      c.Host.ReadOnly,
			AutoApprove:   c.Host.AutoApprove,
		},
	}
}

func convertUsage(u llm.Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		EstimatedCostUSD: u.EstimatedCostUSD(),
	}
}

func convertPermissions(in []agentrt.PermissionRequest) []PermissionRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]PermissionRequest, 0, len(in))
	for _, p := range in {
		out = append(out, PermissionRequest{
			ID:         p.ID,
			InstanceID: p.InstanceID,
			ToolName:   p.ToolName,
			Title:      p.Title,
			Detail:     p.Detail,
			Risk:       p.Risk,
			CanAlways:  p.CanAlways(),
			CreatedAt:  p.CreatedAt,
		})
	}
	return out
}

func convertResolution(r agentrt.PermissionResolution) PermissionResolution {
	return PermissionResolution{
		PermissionID:    r.PermissionID,
		InstanceID:      r.InstanceID,
		Decision:        string(r.Decision),
		ResolvedBy:      r.ResolvedBy,
		Applied:         r.Applied,
		AlreadyResolved: r.AlreadyResolved,
		Reason:          r.Reason,
	}
}

func convertTurnResult(r agentrt.TurnResult) TurnResult {
	return TurnResult{
		TurnID:     r.TurnID,
		SessionID:  r.SessionID,
		InstanceID: r.InstanceID,
		Status:     TurnStatus(r.Status),
		StopReason: r.StopReason,
		Text:       r.Text,
		Error:      r.Error,
		Err:        r.Err,
		Usage:      convertUsage(r.Usage),
	}
}

func translateEvent(rev agentrt.RuntimeEvent) (Event, bool) {
	base := Event{
		Seq:        rev.Seq,
		InstanceID: rev.InstanceID,
		SessionID:  rev.SessionID,
		TurnID:     rev.TurnID,
		Dropped:    rev.Dropped,
		Timestamp:  rev.Timestamp,
	}
	switch rev.Kind {
	case agentrt.EventTurnStarted:
		base.Kind = EventTurnStarted
		return base, true
	case agentrt.EventTurnFinished:
		base.Kind = EventTurnFinished
		if rev.TurnResult != nil {
			tr := convertTurnResult(*rev.TurnResult)
			base.TurnResult = &tr
		}
		return base, true
	case agentrt.EventPermissionRequested:
		base.Kind = EventPermissionRequested
		if rev.Permission != nil {
			pr := convertPermissions([]agentrt.PermissionRequest{*rev.Permission})[0]
			base.Permission = &pr
		}
		return base, true
	case agentrt.EventPermissionResolved:
		base.Kind = EventPermissionResolved
		if rev.Resolution != nil {
			rr := convertResolution(*rev.Resolution)
			base.Resolution = &rr
		}
		return base, true
	case agentrt.EventGoalUpdated:
		base.Kind = EventGoalUpdated
		if rev.GoalState != nil {
			base.Status = string(rev.GoalState.Status)
			base.Summary = rev.GoalState.Summary
		}
		return base, true
	case agentrt.EventLoopUpdated:
		base.Kind = EventLoopUpdated
		if rev.LoopState != nil {
			base.Status = string(rev.LoopState.Status)
			base.Summary = rev.LoopState.LastSummary
		}
		return base, true
	case agentrt.EventSubscriberResyncHint:
		base.Kind = EventSubscriberDropped
		return base, true
	case agentrt.EventSessionClosed:
		base.Kind = EventSessionClosed
		return base, true
	case agentrt.EventHarness:
		if rev.HarnessEvent == nil {
			return Event{}, false
		}
		switch rev.HarnessEvent.Kind {
		case agentrt.HarnessEventTextDelta:
			base.Kind = EventTextDelta
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventThinkingDelta:
			base.Kind = EventThinkingDelta
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventToolStart:
			base.Kind = EventToolStarted
			base.ToolName = rev.HarnessEvent.ToolName
			base.Title = rev.HarnessEvent.Title
			return base, true
		case agentrt.HarnessEventToolDone:
			base.Kind = EventToolFinished
			base.ToolName = rev.HarnessEvent.ToolName
			base.Title = rev.HarnessEvent.Title
			base.IsError = rev.HarnessEvent.IsError
			return base, true
		case agentrt.HarnessEventPlanUpdate:
			base.Kind = EventPlanUpdated
			if len(rev.HarnessEvent.Plan) > 0 {
				base.Plan = make([]PlanEntry, 0, len(rev.HarnessEvent.Plan))
				var parts []string
				for _, pe := range rev.HarnessEvent.Plan {
					base.Plan = append(base.Plan, PlanEntry{
						Content:  pe.Content,
						Status:   pe.Status,
						Priority: pe.Priority,
					})
					if pe.Content != "" {
						parts = append(parts, fmt.Sprintf("[%s] %s", pe.Status, pe.Content))
					}
				}
				base.Text = strings.Join(parts, "\n")
			} else {
				base.Text = rev.HarnessEvent.Text
			}
			return base, true
		case agentrt.HarnessEventUsageUpdate:
			base.Kind = EventUsageUpdated
			if rev.HarnessEvent.TotalUsage != nil {
				u := convertUsage(*rev.HarnessEvent.TotalUsage)
				base.Usage = &u
			}
			return base, true
		case agentrt.HarnessEventCompacted:
			base.Kind = EventCompacted
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventMCPStatusChanged:
			base.Kind = EventMCPStatusChanged
			if len(rev.HarnessEvent.MCPServers) > 0 {
				base.MCPServers = make([]MCPServerStatus, 0, len(rev.HarnessEvent.MCPServers))
				var parts []string
				for _, srv := range rev.HarnessEvent.MCPServers {
					name := srv.ID
					if name == "" {
						name = srv.ServerName
					}
					connected := strings.EqualFold(srv.State, "ready") || strings.EqualFold(srv.State, "connected")
					base.MCPServers = append(base.MCPServers, MCPServerStatus{
						Name:      name,
						Connected: connected,
						ToolCount: len(srv.Tools),
						Error:     srv.LastError,
					})
					st := srv.State
					if st == "" {
						st = "disconnected"
					}
					if connected {
						st = fmt.Sprintf("%s (%d tools)", st, len(srv.Tools))
					} else if srv.LastError != "" {
						st = "error: " + srv.LastError
					}
					parts = append(parts, name+": "+st)
				}
				base.Text = strings.Join(parts, "; ")
			} else {
				base.Text = rev.HarnessEvent.Text
			}
			return base, true
		}
	}
	return Event{}, false
}

// --- Internal bridges keeping public SDK API free of internal/* types ---

type sdkProviderAdapter struct {
	p       ModelProvider
	callSeq atomic.Uint64
}

func (a *sdkProviderAdapter) ID() string   { return a.p.ID() }
func (a *sdkProviderAdapter) Kind() string { return "sdk" }
func (a *sdkProviderAdapter) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}

func (a *sdkProviderAdapter) Stream(ctx context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	var sysParts []string
	for _, s := range req.SystemSections {
		if strings.TrimSpace(s.Text) != "" {
			sysParts = append(sysParts, s.Text)
		}
	}
	msgs := make([]ModelMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				msgs = append(msgs, ModelMessage{Role: string(m.Role), Text: p.Text})
			case "tool_use":
				msgs = append(msgs, ModelMessage{
					Role:       string(m.Role),
					ToolCallID: p.ToolCallID,
					ToolName:   p.ToolName,
					ToolInput:  p.Input,
				})
			case "tool_result":
				msgs = append(msgs, ModelMessage{
					Role:       string(m.Role),
					Text:       p.Text,
					ToolCallID: p.ToolCallID,
					ToolName:   p.ToolName,
					IsError:    p.IsError,
				})
			}
		}
	}
	tDefs := make([]ToolDefinition, 0, len(req.Tools))
	for _, td := range req.Tools {
		tDefs = append(tDefs, ToolDefinition{
			Name:        td.Name,
			Description: td.Description,
			InputSchema: td.InputSchema,
		})
	}
	streamedText := false
	resp, err := a.p.Generate(ctx, ModelRequest{
		Model:    req.Model,
		System:   strings.Join(sysParts, "\n\n"),
		Messages: msgs,
		Tools:    tDefs,
	}, func(delta string) {
		if delta != "" {
			streamedText = true
			onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: delta})
		}
	})
	if err != nil {
		return llm.Usage{}, "", err
	}
	if !streamedText && resp.Text != "" {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: resp.Text})
	}
	for _, tc := range resp.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("sdk-tc-%d", a.callSeq.Add(1))
		}
		args := tc.Args
		if len(args) == 0 {
			args = []byte(`{}`)
		}
		onEvent(llm.StreamEvent{
			Kind:       llm.EventToolCallDone,
			ToolCallID: id,
			ToolName:   tc.Name,
			Args:       args,
		})
	}
	stop := resp.StopReason
	if stop == "" {
		if len(resp.ToolCalls) > 0 {
			stop = "tool_use"
		} else {
			stop = acp.StopReasonEndTurn
		}
	}
	usage := llm.Usage{
		InputTokens:      resp.Usage.InputTokens,
		OutputTokens:     resp.Usage.OutputTokens,
		CacheReadTokens:  resp.Usage.CacheReadTokens,
		CacheWriteTokens: resp.Usage.CacheWriteTokens,
	}
	onEvent(llm.StreamEvent{Kind: llm.EventDone, StopReason: stop, Usage: &usage})
	return usage, stop, nil
}

type sdkToolAdapter struct {
	t Tool
}

func (a *sdkToolAdapter) Name() string            { return a.t.Name() }
func (a *sdkToolAdapter) Description() string     { return a.t.Description() }
func (a *sdkToolAdapter) Kind() string            { return "other" }
func (a *sdkToolAdapter) ReadOnly() bool          { return a.t.ReadOnly() }
func (a *sdkToolAdapter) Schema() json.RawMessage { return a.t.Schema() }

func (a *sdkToolAdapter) Execute(ctx context.Context, ec *tools.ExecContext, rawInput json.RawMessage) tools.ToolOutput {
	tc := ToolContext{
		WorkspaceDir: ec.Host.WorkspaceRoot(),
		ReadOnly:     ec.Host.ReadOnly(),
		RequestPermission: func(pctx context.Context, prompt PermissionPrompt) (bool, error) {
			opts := []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			}
			if prompt.AllowAlways {
				opts = append(opts, acp.PermissionOption{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways})
			}
			opts = append(opts, acp.PermissionOption{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce})
			toolName := strings.TrimSpace(prompt.ToolName)
			if toolName == "" {
				toolName = a.t.Name()
			}
			res, err := ec.Host.RequestPermission(pctx, acp.RequestPermissionParams{
				ToolCall: acp.ToolCallSummary{
					ToolCallID: prompt.ToolCallID,
					Title:      prompt.Title,
					Kind:       toolName,
					RawInput:   prompt.RawInput,
				},
				Options: opts,
			})
			if err != nil {
				return false, err
			}
			approved := res.Outcome.Outcome == "selected" && (res.Outcome.OptionID == "allow_once" || res.Outcome.OptionID == "allow_always")
			return approved, nil
		},
	}
	res := a.t.Execute(ctx, tc, rawInput)
	return tools.ToolOutput{
		Text:    res.Text,
		Title:   res.Title,
		IsError: res.IsError,
	}
}
