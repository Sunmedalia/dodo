package agentctrl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agentport"
)

const maxControllerResolvedPerms = 1024

// permissionBroker owns the controller's pending permission queue, always-allow
// rule memory, execution instance scoping, and deduplicated approval resolution.
//
// All *Locked methods require the caller to hold p.ctrl.mu.
type permissionBroker struct {
	ctrl          *AgentController
	instanceID    string
	permissions   []*PendingPermission
	allowedRules  map[string]bool
	resolvedPerms map[string]PermissionResolveResult
	permSeq       int
}

func (p *permissionBroker) init(ctrl *AgentController) {
	p.ctrl = ctrl
	p.instanceID = newControllerInstanceID()
	p.allowedRules = map[string]bool{}
	p.resolvedPerms = map[string]PermissionResolveResult{}
}

func (p *permissionBroker) resetPermissionsLocked(instanceID string) {
	if instanceID == "" {
		instanceID = newControllerInstanceID()
	}
	p.instanceID = instanceID
	p.allowedRules = map[string]bool{}
	p.resolvedPerms = map[string]PermissionResolveResult{}
}

func (p *permissionBroker) setInstanceIDLocked(id string) {
	if id != "" {
		p.instanceID = id
	}
}

func (p *permissionBroker) countLocked() int {
	return len(p.permissions)
}

func (p *permissionBroker) firstLocked() *PendingPermission {
	if len(p.permissions) == 0 {
		return nil
	}
	return p.permissions[0]
}

func (p *permissionBroker) snapshotLocked() []*PendingPermission {
	if len(p.permissions) == 0 {
		return nil
	}
	out := make([]*PendingPermission, len(p.permissions))
	copy(out, p.permissions)
	return out
}

func (p *permissionBroker) snapshotNonNilLocked() []*PendingPermission {
	out := make([]*PendingPermission, len(p.permissions))
	copy(out, p.permissions)
	return out
}

func (p *permissionBroker) activeSummaryLocked() string {
	if len(p.permissions) == 0 || p.permissions[0] == nil {
		return ""
	}
	if tool := compactActivityLabel(p.permissions[0].ToolName); tool != "" {
		return tool
	}
	return compactActivityLabel(p.permissions[0].Title)
}

func (p *permissionBroker) replaceForTestLocked(perms []*PendingPermission) {
	p.permissions = append([]*PendingPermission(nil), perms...)
}

func (p *permissionBroker) instanceIDValue() string {
	p.ctrl.mu.RLock()
	cr, _ := p.ctrl.runner.(*customBackendRunner)
	inst := p.instanceID
	p.ctrl.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if pb, ok := cr.sess.(PermissionBrokerSession); ok {
			if sid := pb.InstanceID(); sid != "" {
				return sid
			}
		}
	}
	return inst
}

func (p *permissionBroker) lookupResolved(permID string) (PermissionResolveResult, bool) {
	permID = strings.TrimSpace(permID)
	if permID == "" {
		return PermissionResolveResult{}, false
	}
	p.ctrl.mu.RLock()
	cr, _ := p.ctrl.runner.(*customBackendRunner)
	res, ok := p.resolvedPerms[permID]
	p.ctrl.mu.RUnlock()
	if ok {
		return res, true
	}
	if cr != nil && cr.sess != nil {
		if pb, hasPB := cr.sess.(PermissionBrokerSession); hasPB {
			return pb.LookupResolvedPermission(permID)
		}
	}
	return PermissionResolveResult{}, false
}

func (p *permissionBroker) recordResolvedPermLocked(id string, res PermissionResolveResult) {
	if p.resolvedPerms == nil {
		p.resolvedPerms = map[string]PermissionResolveResult{}
	}
	if len(p.resolvedPerms) >= maxControllerResolvedPerms {
		if _, exists := p.resolvedPerms[id]; !exists {
			// Evict oldest arbitrary entry to cap memory in long-lived daemons.
			for oldID := range p.resolvedPerms {
				delete(p.resolvedPerms, oldID)
				break
			}
		}
	}
	p.resolvedPerms[id] = res
}

func (p *permissionBroker) enqueueRemoteEventLocked(evPerm *agentport.PermissionPrompt) string {
	if evPerm == nil {
		return ""
	}
	cp := &PendingPermission{
		ID:         evPerm.ID,
		InstanceID: evPerm.InstanceID,
		AgentName:  evPerm.AgentName,
		ToolName:   evPerm.ToolName,
		Title:      evPerm.Title,
		Detail:     evPerm.Detail,
		FullDetail: evPerm.FullDetail,
		Risk:       evPerm.Risk,
		Options:    append([]acp.PermissionOption(nil), evPerm.Options...),
		CreatedAt:  evPerm.CreatedAt,
	}
	p.permissions = append(p.permissions, cp)
	return cp.Title
}

func (p *permissionBroker) resolveRemoteEventLocked(res PermissionResolveResult) string {
	for i, cur := range p.permissions {
		if cur.ID == res.PermissionID {
			p.permissions = append(p.permissions[:i], p.permissions[i+1:]...)
			break
		}
	}
	p.recordResolvedPermLocked(res.PermissionID, res)
	return fmt.Sprintf("%s:%s:%s", res.PermissionID, res.Decision, res.ResolvedBy)
}

// ResolvePermission resolves the front-most (or matching ID) pending permission request.
// decision: "allow_once" | "allow_always" | "reject" | "cancel".
func (p *permissionBroker) ResolvePermission(id, decision string) bool {
	return p.ResolvePermissionWithResult(id, decision, "client").Applied
}

// ResolvePermissionWithResult atomically resolves a pending permission request
// at most once, returning structured deduplication metadata for multi-client
// callers and rejecting permission IDs belonging to an earlier execution instance.
func (p *permissionBroker) ResolvePermissionWithResult(id, decision, actor string) PermissionResolveResult {
	id = strings.TrimSpace(id)
	decision = strings.ToLower(strings.TrimSpace(decision))
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "client"
	}
	switch decision {
	case "allow_once", "allow_always", "reject", "cancel":
	default:
		p.ctrl.mu.RLock()
		curInst := p.instanceID
		p.ctrl.mu.RUnlock()
		return PermissionResolveResult{
			PermissionID: id,
			InstanceID:   curInst,
			Applied:      false,
			Reason:       "invalid_decision",
		}
	}

	p.ctrl.mu.Lock()
	// Check whether id targets a controller-owned local permission (e.g.
	// RequestPermission called directly while a broker runner is active).
	hasLocalMatch := false
	for _, cur := range p.permissions {
		if cur != nil && cur.respCh != nil && (id == "" || cur.ID == id) {
			hasLocalMatch = true
			break
		}
	}
	cr, _ := p.ctrl.runner.(*customBackendRunner)
	var pb PermissionBrokerSession
	if !hasLocalMatch && cr != nil && cr.sess != nil {
		pb, _ = cr.sess.(PermissionBrokerSession)
	}
	// When the underlying session owns its own PermissionBroker (e.g. unified
	// runtime.Session), delegate arbitration directly to it so Core never
	// duplicates rule matching, allow_always memory, or instance-scoped dedup.
	if pb != nil {
		p.ctrl.mu.Unlock()
		return pb.ResolvePermission(id, decision, actor)
	}
	curInst := p.instanceID
	if id != "" {
		if prefix, _, scoped := strings.Cut(id, ":perm-"); scoped && curInst != "" && prefix != curInst {
			p.ctrl.mu.Unlock()
			return PermissionResolveResult{
				PermissionID: id,
				InstanceID:   curInst,
				Applied:      false,
				Reason:       "instance_mismatch",
			}
		}
		if prev, ok := p.resolvedPerms[id]; ok {
			p.ctrl.mu.Unlock()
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
	for i, cur := range p.permissions {
		if id == "" || cur.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		p.ctrl.mu.Unlock()
		return PermissionResolveResult{
			PermissionID: id,
			InstanceID:   curInst,
			Applied:      false,
			Reason:       "not_found",
		}
	}
	perm := p.permissions[idx]
	if decision == "allow_always" && !perm.CanAlways() {
		p.ctrl.mu.Unlock()
		return PermissionResolveResult{
			PermissionID: perm.ID,
			InstanceID:   curInst,
			Applied:      false,
			Reason:       "allow_always_not_permitted",
		}
	}
	p.permissions = append(p.permissions[:idx], p.permissions[idx+1:]...)
	if decision == "allow_always" && perm.ruleKey != "" {
		if p.allowedRules == nil {
			p.allowedRules = map[string]bool{}
		}
		p.allowedRules[perm.ruleKey] = true
	}
	out := PermissionResolveResult{
		PermissionID: perm.ID,
		InstanceID:   curInst,
		Decision:     decision,
		ResolvedBy:   actor,
		Applied:      true,
	}
	p.recordResolvedPermLocked(perm.ID, out)
	p.ctrl.mu.Unlock()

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
	p.ctrl.emitNotify()
	p.ctrl.emitMuxEvent("agent.permission_resolved", fmt.Sprintf("%s:%s:%s", perm.ID, decision, actor))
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
func (p *permissionBroker) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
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
	p.ctrl.mu.Lock()
	if p.ctrl.closed {
		p.ctrl.mu.Unlock()
		return acp.CancelledPermissionResult(), context.Canceled
	}
	if allowAlwaysOffered && ruleKey != "" && p.allowedRules[ruleKey] {
		if res := pickPermissionResult(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			p.ctrl.mu.Unlock()
			return res, nil
		}
	}
	timeoutSec := p.ctrl.sessionConfig.permissionTimeoutSecLocked()
	if p.instanceID == "" {
		p.instanceID = newControllerInstanceID()
	}
	p.permSeq++
	perm := &PendingPermission{
		ID:         fmt.Sprintf("%s:perm-%d", p.instanceID, p.permSeq),
		InstanceID: p.instanceID,
		AgentName:  p.ctrl.sessionConfig.agentName,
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
	p.permissions = append(p.permissions, perm)
	p.ctrl.mu.Unlock()
	p.ctrl.emitNotify()
	p.ctrl.emitMuxEvent("agent.permission", title)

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
		p.ctrl.mu.Lock()
		removed := false
		for i, cur := range p.permissions {
			if cur == perm {
				p.permissions = append(p.permissions[:i], p.permissions[i+1:]...)
				removed = true
				break
			}
		}
		if removed {
			reason := "cancelled"
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				reason = "timeout"
			}
			p.recordResolvedPermLocked(perm.ID, PermissionResolveResult{
				PermissionID: perm.ID,
				InstanceID:   perm.InstanceID,
				Decision:     "cancel",
				ResolvedBy:   "system:" + reason,
				Applied:      false,
				Reason:       reason,
			})
		}
		p.ctrl.mu.Unlock()
		if !removed {
			// A concurrent ResolvePermissionWithResult or takePermissionsForCancelLocked
			// already removed perm and delivered its response.
			return <-perm.respCh, nil
		}
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			p.ctrl.transcriptStore.AppendSystem(fmt.Sprintf("Permission timed out after %ds: %s", timeoutSec, title))
		}
		p.ctrl.emitNotify()
		p.ctrl.emitMuxEvent("agent.permission_resolved", perm.ID+":cancel:system")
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

// takePermissionsForCancelLocked removes pending permissions under p.ctrl.mu and
// returns the broker/local items to cancel AFTER releasing p.ctrl.mu (preventing
// re-entrant deadlock on HandleBackendEvent and nil-channel hangs).
func (p *permissionBroker) takePermissionsForCancelLocked(r Runner) (PermissionBrokerSession, []*PendingPermission) {
	var pb PermissionBrokerSession
	if cr, ok := r.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		pb, _ = cr.sess.(PermissionBrokerSession)
	}
	var local []*PendingPermission
	for _, cur := range p.permissions {
		if cur == nil || cur.respCh == nil {
			continue
		}
		p.recordResolvedPermLocked(cur.ID, PermissionResolveResult{
			PermissionID: cur.ID,
			InstanceID:   cur.InstanceID,
			Decision:     "cancel",
			ResolvedBy:   "system:cancel",
			Applied:      false,
			Reason:       "cancelled",
		})
		local = append(local, cur)
	}
	p.permissions = nil
	return pb, local
}

func cancelPermissionsUnlocked(pb PermissionBrokerSession, local []*PendingPermission) {
	if pb != nil {
		pb.CancelAllPermissions()
	}
	for _, cur := range local {
		cur.Resolve(acp.CancelledPermissionResult())
	}
}
