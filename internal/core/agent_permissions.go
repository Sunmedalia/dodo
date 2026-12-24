package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
)

// ResolvePermission resolves the front-most (or matching ID) pending permission request.
// decision: "allow_once" | "allow_always" | "reject" | "cancel".
func (a *AgentController) ResolvePermission(id, decision string) bool {
	return a.ResolvePermissionWithResult(id, decision, "client").Applied
}

// ResolvePermissionWithResult atomically resolves a pending permission request
// at most once, returning structured deduplication metadata for multi-client
// callers and rejecting permission IDs belonging to an earlier execution instance.
func (a *AgentController) ResolvePermissionWithResult(id, decision, actor string) PermissionResolveResult {
	id = strings.TrimSpace(id)
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "client"
	}

	a.mu.Lock()
	curInst := a.instanceID
	if id != "" {
		if prefix, _, scoped := strings.Cut(id, ":perm-"); scoped && curInst != "" && prefix != curInst {
			a.mu.Unlock()
			return PermissionResolveResult{
				PermissionID: id,
				InstanceID:   curInst,
				Applied:      false,
				Reason:       "instance_mismatch",
			}
		}
		if prev, ok := a.resolvedPerms[id]; ok {
			a.mu.Unlock()
			return PermissionResolveResult{
				PermissionID:    id,
				InstanceID:      curInst,
				Decision:        prev.Decision,
				ResolvedBy:      prev.ResolvedBy,
				Applied:         false,
				AlreadyResolved: true,
				Reason:          "already_resolved",
			}
		}
	}
	idx := -1
	for i, p := range a.permissions {
		if id == "" || p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		a.mu.Unlock()
		return PermissionResolveResult{
			PermissionID: id,
			InstanceID:   curInst,
			Applied:      false,
			Reason:       "not_found",
		}
	}
	perm := a.permissions[idx]
	if decision == "allow_always" && !perm.CanAlways() {
		a.mu.Unlock()
		return PermissionResolveResult{
			PermissionID: perm.ID,
			InstanceID:   curInst,
			Applied:      false,
			Reason:       "allow_always_not_permitted",
		}
	}
	a.permissions = append(a.permissions[:idx], a.permissions[idx+1:]...)
	if decision == "allow_always" && perm.ruleKey != "" {
		if a.allowedRules == nil {
			a.allowedRules = map[string]bool{}
		}
		a.allowedRules[perm.ruleKey] = true
	}
	out := PermissionResolveResult{
		PermissionID: perm.ID,
		InstanceID:   curInst,
		Decision:     decision,
		ResolvedBy:   actor,
		Applied:      true,
	}
	if a.resolvedPerms == nil {
		a.resolvedPerms = map[string]PermissionResolveResult{}
	}
	a.resolvedPerms[perm.ID] = out
	a.mu.Unlock()

	var res acp.RequestPermissionResult
	switch decision {
	case "allow_once":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways)
	case "allow_always":
		res = pickPermissionResult(perm.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce)
	case "reject":
		res = pickPermissionResult(perm.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways)
	default:
		res = acp.CancelledPermissionResult()
	}
	perm.Resolve(res)
	a.emitNotify()
	a.emitMuxEvent("agent.permission_resolved", decision)
	return out
}

func pickPermissionResult(opts []acp.PermissionOption, preferred ...string) acp.RequestPermissionResult {
	for _, want := range preferred {
		for _, o := range opts {
			if o.Kind == want {
				return acp.SelectedPermissionResult(o.OptionID)
			}
		}
	}
	return acp.CancelledPermissionResult()
}

// RequestPermission blocks until the user resolves req or ctx/timeout expires.
func (a *AgentController) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return a.requestPermission(ctx, req)
}

func (a *AgentController) requestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	title := "Permission Request"
	toolName := ""
	detail := ""
	if req.ToolCall.Title != "" {
		title = req.ToolCall.Title
	}
	if req.ToolCall.Kind != "" {
		toolName = req.ToolCall.Kind
	}
	fullDetail := ""
	risk := ""
	if len(req.ToolCall.RawInput) > 0 {
		fullDetail = string(req.ToolCall.RawInput)
		detail = fullDetail
		if len(detail) > 240 {
			detail = strings.ToValidUTF8(detail[:240], "") + "…"
		}
		var meta struct {
			Risk string `json:"risk"`
		}
		if json.Unmarshal(req.ToolCall.RawInput, &meta) == nil {
			risk = strings.TrimSpace(meta.Risk)
		}
	}
	ruleKey := permissionRuleKeyForCall(req.ToolCall.ToolCallID, toolName, title, string(req.ToolCall.RawInput))
	allowAlwaysOffered := false
	for _, o := range req.Options {
		if o.Kind == acp.PermissionAllowAlways {
			allowAlwaysOffered = true
			break
		}
	}
	a.mu.Lock()
	if allowAlwaysOffered && ruleKey != "" && a.allowedRules[ruleKey] {
		if res := pickPermissionResult(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			a.mu.Unlock()
			return res, nil
		}
	}
	timeoutSec := a.cfg.NativeAgent.EffectivePermissionTimeoutSec()
	if !a.isNative {
		if agCfg, ok := a.cfg.Agents[a.agentID]; ok {
			timeoutSec = agCfg.EffectivePermissionTimeoutSec()
		}
	}
	if a.instanceID == "" {
		a.instanceID = newControllerInstanceID()
	}
	a.seq++
	perm := &PendingPermission{
		ID:         fmt.Sprintf("%s:perm-%d", a.instanceID, a.seq),
		InstanceID: a.instanceID,
		AgentName:  a.agentName,
		ToolName:   toolName,
		Title:      title,
		Detail:     detail,
		FullDetail: fullDetail,
		Risk:       risk,
		Options:    append([]acp.PermissionOption(nil), req.Options...),
		CreatedAt:  time.Now(),
		ruleKey:    ruleKey,
		respCh:     make(chan acp.RequestPermissionResult, 1),
	}
	a.permissions = append(a.permissions, perm)
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.permission", title)

	waitCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeoutSec > 0 {
		waitCtx, cancelTimeout = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancelTimeout()
	}

	select {
	case res := <-perm.respCh:
		return res, nil
	case <-waitCtx.Done():
		a.mu.Lock()
		for i, p := range a.permissions {
			if p == perm {
				a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			a.AppendSystem(fmt.Sprintf("Permission timed out after %ds: %s", timeoutSec, title))
		}
		a.emitNotify()
		return acp.CancelledPermissionResult(), waitCtx.Err()
	}
}

func permissionRuleKeyForCall(toolCallID, toolName, title, rawInput string) string {
	tn := strings.TrimSpace(toolName)
	tl := strings.TrimSpace(title)
	// MCP "Allow always (this MCP tool)" scopes to the MCP server/tool identity
	// rather than exact JSON arguments so subsequent calls with different args match.
	if strings.HasPrefix(tl, "MCP ") || strings.HasPrefix(strings.TrimSpace(toolCallID), "mcp-") {
		if tn == "" && tl == "" {
			return ""
		}
		return "mcp|" + tn + "|" + tl
	}
	key := tn + "|" + tl + "|" + strings.TrimSpace(rawInput)
	if key == "||" {
		return ""
	}
	return key
}

func (a *AgentController) cancelAllPermissionsLocked() {
	for _, p := range a.permissions {
		p.Resolve(acp.CancelledPermissionResult())
	}
	a.permissions = nil
}
