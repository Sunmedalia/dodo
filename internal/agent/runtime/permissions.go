package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
)

// PermissionDecision represents a normalized approval choice.
type PermissionDecision string

const (
	DecisionAllowOnce   PermissionDecision = "allow_once"
	DecisionAllowAlways PermissionDecision = "allow_always"
	DecisionReject      PermissionDecision = "reject"
	DecisionCancel      PermissionDecision = "cancel"
)

// NormalizeDecision normalizes CLI/API/TUI permission decision strings.
func NormalizeDecision(raw string) (PermissionDecision, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "allow_once", "once", "yes", "y":
		return DecisionAllowOnce, nil
	case "always", "allow_always":
		return DecisionAllowAlways, nil
	case "deny", "reject", "no", "n":
		return DecisionReject, nil
	case "cancel":
		return DecisionCancel, nil
	default:
		return "", fmt.Errorf("invalid decision %q (expected allow|always|deny|cancel)", raw)
	}
}

// PermissionRequest is an immutable snapshot of a pending tool approval request.
type PermissionRequest struct {
	ID         string                 `json:"id"`
	InstanceID string                 `json:"instanceId"`
	ToolCallID string                 `json:"toolCallId,omitempty"`
	ToolName   string                 `json:"toolName,omitempty"`
	Title      string                 `json:"title"`
	Detail     string                 `json:"detail,omitempty"`
	FullDetail string                 `json:"fullDetail,omitempty"`
	Risk       string                 `json:"risk,omitempty"`
	Options    []acp.PermissionOption `json:"options,omitempty"`
	CreatedAt  time.Time              `json:"createdAt"`
}

// CanAlways reports whether the request permits an "allow always" selection.
func (p PermissionRequest) CanAlways() bool {
	for _, o := range p.Options {
		if o.Kind == acp.PermissionAllowAlways {
			return true
		}
	}
	return false
}

// PermissionResolution describes the outcome of resolving a permission request.
type PermissionResolution struct {
	PermissionID    string             `json:"permissionId"`
	InstanceID      string             `json:"instanceId"`
	Decision        PermissionDecision `json:"decision,omitempty"`
	ResolvedBy      string             `json:"resolvedBy,omitempty"`
	Applied         bool               `json:"applied"`
	AlreadyResolved bool               `json:"alreadyResolved,omitempty"`
	Reason          string             `json:"reason,omitempty"`
}

type pendingPermission struct {
	req     PermissionRequest
	ruleKey string
	respCh  chan acp.RequestPermissionResult
	once    sync.Once
}

func (p *pendingPermission) deliver(res acp.RequestPermissionResult) {
	p.once.Do(func() {
		p.respCh <- res
		close(p.respCh)
	})
}

// PermissionBroker manages interactive tool approval requests scoped strictly
// to one Native Agent execution instance.
//
// Invariants:
//   - Every execution instance receives a distinct InstanceID and scoped IDs.
//   - Resolving a permission ID is strictly once-only; late replies return
//     AlreadyResolved=true and never re-trigger tool execution.
//   - Session-scoped "allow_always" approvals are owned exclusively by this
//     broker instance and are NEVER carried across resumed execution instances.
const maxResolvedPermissions = 1024

type PermissionBroker struct {
	instanceID     string
	autoApprove    bool
	denyAll        bool
	nonInteractive bool
	timeout        time.Duration
	policyFn       func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	onRequest      func(PermissionRequest)
	onResolved     func(PermissionResolution)

	mu            sync.Mutex
	seq           int
	pending       []*pendingPermission
	resolved      map[string]PermissionResolution
	resolvedOrder []string
	allowedRules  map[string]bool
	closed        bool
}

// PermissionBrokerOptions configures a PermissionBroker.
type PermissionBrokerOptions struct {
	InstanceID     string
	AutoApprove    bool
	DenyAll        bool
	NonInteractive bool
	Timeout        time.Duration
	PolicyFn       func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	OnRequest      func(PermissionRequest)
	OnResolved     func(PermissionResolution)
}

// NewPermissionBroker creates a fresh permission broker with empty approval memory.
func NewPermissionBroker(opts PermissionBrokerOptions) *PermissionBroker {
	instID := strings.TrimSpace(opts.InstanceID)
	if instID == "" {
		instID = newInstanceID()
	}
	return &PermissionBroker{
		instanceID:     instID,
		autoApprove:    opts.AutoApprove,
		denyAll:        opts.DenyAll,
		nonInteractive: opts.NonInteractive,
		timeout:        opts.Timeout,
		policyFn:       opts.PolicyFn,
		onRequest:      opts.OnRequest,
		onResolved:     opts.OnResolved,
		resolved:       make(map[string]PermissionResolution),
		allowedRules:   make(map[string]bool),
	}
}

func (b *PermissionBroker) recordResolvedLocked(id string, res PermissionResolution) {
	if _, exists := b.resolved[id]; !exists {
		b.resolvedOrder = append(b.resolvedOrder, id)
		for len(b.resolvedOrder) > maxResolvedPermissions {
			oldest := b.resolvedOrder[0]
			b.resolvedOrder = b.resolvedOrder[1:]
			delete(b.resolved, oldest)
		}
	}
	b.resolved[id] = res
}

// InstanceID returns the unique execution instance identifier for this broker.
func (b *PermissionBroker) InstanceID() string {
	return b.instanceID
}

// LookupResolved returns the recorded PermissionResolution for permID if it
// was already resolved on this broker instance.
func (b *PermissionBroker) LookupResolved(permID string) (PermissionResolution, bool) {
	if b == nil {
		return PermissionResolution{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	res, ok := b.resolved[strings.TrimSpace(permID)]
	return res, ok
}

// SetTimeout updates the interactive permission wait timeout safely for live hot-reloads.
func (b *PermissionBroker) SetTimeout(d time.Duration) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.timeout = d
	b.mu.Unlock()
}

// ResetApprovals clears all in-memory "allow_always" grants for this instance.
func (b *PermissionBroker) ResetApprovals() {
	b.mu.Lock()
	b.allowedRules = make(map[string]bool)
	b.mu.Unlock()
}

// Pending returns immutable snapshots of currently waiting permission requests.
func (b *PermissionBroker) Pending() []PermissionRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pending) == 0 {
		return nil
	}
	out := make([]PermissionRequest, 0, len(b.pending))
	for _, p := range b.pending {
		cp := p.req
		cp.Options = append([]acp.PermissionOption(nil), p.req.Options...)
		out = append(out, cp)
	}
	return out
}

// Request evaluates approval policy or blocks waiting for an explicit Resolve call.
func (b *PermissionBroker) Request(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return acp.CancelledPermissionResult(), context.Canceled
	}
	// Fail closed: explicit denyAll always takes precedence over policyFn/autoApprove.
	if b.denyAll {
		if res := pickOption(req.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways); res.Outcome.Outcome == "selected" {
			return res, nil
		}
		return acp.CancelledPermissionResult(), nil
	}

	title := strings.TrimSpace(req.ToolCall.Title)
	if title == "" {
		title = "Permission Request"
	}
	toolName := strings.TrimSpace(req.ToolCall.Kind)
	fullDetail := ""
	detail := ""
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
	ruleKey := permissionRuleKey(req.ToolCall.ToolCallID, toolName, title, fullDetail)

	if b.policyFn != nil {
		res, err := b.policyFn(ctx, req)
		if err != nil {
			return res, err
		}
		// An empty Outcome signals fallback to the broker's normal rule/interactive path.
		if res.Outcome.Outcome != "" {
			if res.Outcome.Outcome == "selected" && ruleKey != "" {
				for _, opt := range req.Options {
					if opt.OptionID == res.Outcome.OptionID && opt.Kind == acp.PermissionAllowAlways {
						b.mu.Lock()
						b.allowedRules[ruleKey] = true
						b.mu.Unlock()
						break
					}
				}
			}
			return res, nil
		}
	}
	// Cross-workspace operations must never be silently auto-approved.
	if b.autoApprove && !isCrossWorkspaceReq(req) {
		if res := pickOption(req.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways); res.Outcome.Outcome == "selected" {
			return res, nil
		}
	}
	// In non-interactive mode, reject any request not satisfied by autoApprove
	// immediately instead of blocking forever with no interactive approver.
	if b.nonInteractive {
		if res := pickOption(req.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways); res.Outcome.Outcome == "selected" {
			return res, nil
		}
		return acp.CancelledPermissionResult(), nil
	}

	allowAlwaysOffered := false
	for _, o := range req.Options {
		if o.Kind == acp.PermissionAllowAlways {
			allowAlwaysOffered = true
			break
		}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return acp.CancelledPermissionResult(), context.Canceled
	}
	if allowAlwaysOffered && ruleKey != "" && b.allowedRules[ruleKey] {
		if res := pickOption(req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce); res.Outcome.Outcome == "selected" {
			b.mu.Unlock()
			return res, nil
		}
	}
	b.seq++
	id := fmt.Sprintf("%s:perm-%d", b.instanceID, b.seq)
	p := &pendingPermission{
		req: PermissionRequest{
			ID:         id,
			InstanceID: b.instanceID,
			ToolCallID: req.ToolCall.ToolCallID,
			ToolName:   toolName,
			Title:      title,
			Detail:     detail,
			FullDetail: fullDetail,
			Risk:       risk,
			Options:    append([]acp.PermissionOption(nil), req.Options...),
			CreatedAt:  time.Now(),
		},
		ruleKey: ruleKey,
		respCh:  make(chan acp.RequestPermissionResult, 1),
	}
	b.pending = append(b.pending, p)
	onReq := b.onRequest
	timeout := b.timeout
	b.mu.Unlock()

	if onReq != nil {
		cp := p.req
		cp.Options = append([]acp.PermissionOption(nil), p.req.Options...)
		onReq(cp)
	}

	waitCtx := ctx
	var cancelTimeout context.CancelFunc
	if timeout > 0 {
		waitCtx, cancelTimeout = context.WithTimeout(ctx, timeout)
		defer cancelTimeout()
	}

	select {
	case res := <-p.respCh:
		return res, nil
	case <-waitCtx.Done():
		b.mu.Lock()
		removed := false
		for i, cur := range b.pending {
			if cur == p {
				b.pending = append(b.pending[:i], b.pending[i+1:]...)
				removed = true
				break
			}
		}
		var timeoutRes *PermissionResolution
		var onResolved func(PermissionResolution)
		if removed {
			if _, already := b.resolved[id]; !already {
				reason := "cancelled"
				if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
					reason = "timeout"
				}
				rec := PermissionResolution{
					PermissionID: id,
					InstanceID:   b.instanceID,
					Decision:     DecisionCancel,
					ResolvedBy:   "system:" + reason,
					Applied:      false,
					Reason:       reason,
				}
				b.recordResolvedLocked(id, rec)
				timeoutRes = &rec
				onResolved = b.onResolved
			}
		}
		b.mu.Unlock()
		if !removed {
			// Resolve() or CancelAll() already won the race and is delivering on respCh.
			return <-p.respCh, nil
		}
		if onResolved != nil && timeoutRes != nil {
			onResolved(*timeoutRes)
		}
		return acp.CancelledPermissionResult(), waitCtx.Err()
	}
}

// Resolve applies a decision to a waiting permission request. When permID is
// empty, resolves the oldest waiting permission in this instance.
//
// If permID was already resolved, returns AlreadyResolved=true and Applied=false
// without re-invoking the tool. If permID belongs to a different execution
// instance, returns Applied=false with Reason="instance_mismatch".
func (b *PermissionBroker) Resolve(permID string, decision PermissionDecision, actor string) PermissionResolution {
	permID = strings.TrimSpace(permID)
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "client"
	}
	switch decision {
	case DecisionAllowOnce, DecisionAllowAlways, DecisionReject, DecisionCancel:
	default:
		return PermissionResolution{
			PermissionID: permID,
			InstanceID:   b.instanceID,
			Applied:      false,
			Reason:       "invalid_decision",
		}
	}

	// Reject permission IDs minted by a different execution instance (e.g. before resume).
	if permID != "" {
		if prefix, _, hasScope := strings.Cut(permID, ":perm-"); hasScope && prefix != b.instanceID {
			return PermissionResolution{
				PermissionID: permID,
				InstanceID:   b.instanceID,
				Applied:      false,
				Reason:       "instance_mismatch",
			}
		}
	}

	b.mu.Lock()
	if permID != "" {
		if prev, ok := b.resolved[permID]; ok {
			b.mu.Unlock()
			return PermissionResolution{
				PermissionID:    permID,
				InstanceID:      b.instanceID,
				Decision:        prev.Decision,
				ResolvedBy:      prev.ResolvedBy,
				Applied:         false,
				AlreadyResolved: true,
				Reason:          "already_resolved",
			}
		}
	}
	idx := -1
	for i, p := range b.pending {
		if permID == "" || p.req.ID == permID {
			idx = i
			break
		}
	}
	if idx < 0 {
		b.mu.Unlock()
		return PermissionResolution{
			PermissionID: permID,
			InstanceID:   b.instanceID,
			Applied:      false,
			Reason:       "not_found",
		}
	}
	perm := b.pending[idx]
	if decision == DecisionAllowAlways && !perm.req.CanAlways() {
		b.mu.Unlock()
		return PermissionResolution{
			PermissionID: perm.req.ID,
			InstanceID:   b.instanceID,
			Applied:      false,
			Reason:       "allow_always_not_permitted",
		}
	}
	b.pending = append(b.pending[:idx], b.pending[idx+1:]...)
	if decision == DecisionAllowAlways && perm.ruleKey != "" {
		b.allowedRules[perm.ruleKey] = true
	}
	res := PermissionResolution{
		PermissionID: perm.req.ID,
		InstanceID:   b.instanceID,
		Decision:     decision,
		ResolvedBy:   actor,
		Applied:      true,
	}
	b.recordResolvedLocked(perm.req.ID, res)
	onResolved := b.onResolved
	b.mu.Unlock()

	var acpRes acp.RequestPermissionResult
	switch decision {
	case DecisionAllowOnce:
		acpRes = pickOption(perm.req.Options, acp.PermissionAllowOnce, acp.PermissionAllowAlways)
	case DecisionAllowAlways:
		acpRes = pickOption(perm.req.Options, acp.PermissionAllowAlways, acp.PermissionAllowOnce)
	case DecisionReject:
		acpRes = pickOption(perm.req.Options, acp.PermissionRejectOnce, acp.PermissionRejectAlways)
	default:
		acpRes = acp.CancelledPermissionResult()
	}
	perm.deliver(acpRes)
	if onResolved != nil {
		onResolved(res)
	}
	return res
}

// CancelAll cancels every waiting permission request without closing the broker.
func (b *PermissionBroker) CancelAll(actor string) {
	b.cancelAll(actor, false)
}

// Close cancels every waiting permission request and rejects future requests.
func (b *PermissionBroker) Close() {
	b.cancelAll("system:close", true)
}

func (b *PermissionBroker) cancelAll(actor string, markClosed bool) {
	b.mu.Lock()
	if markClosed {
		b.closed = true
	}
	pending := b.pending
	b.pending = nil
	var resolutions []PermissionResolution
	for _, p := range pending {
		r := PermissionResolution{
			PermissionID: p.req.ID,
			InstanceID:   b.instanceID,
			Decision:     DecisionCancel,
			ResolvedBy:   actor,
			Applied:      true,
			Reason:       "cancelled",
		}
		b.recordResolvedLocked(p.req.ID, r)
		resolutions = append(resolutions, r)
	}
	onResolved := b.onResolved
	b.mu.Unlock()

	for _, p := range pending {
		p.deliver(acp.CancelledPermissionResult())
	}
	if onResolved != nil {
		for _, r := range resolutions {
			onResolved(r)
		}
	}
}

func pickOption(opts []acp.PermissionOption, preferred ...string) acp.RequestPermissionResult {
	for _, want := range preferred {
		for _, o := range opts {
			if o.Kind == want {
				return acp.SelectedPermissionResult(o.OptionID)
			}
		}
	}
	return acp.CancelledPermissionResult()
}

func permissionRuleKey(toolCallID, toolName, title, rawInput string) string {
	tn := strings.TrimSpace(toolName)
	tl := strings.TrimSpace(title)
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

func isCrossWorkspaceReq(req acp.RequestPermissionParams) bool {
	if strings.HasPrefix(req.ToolCall.ToolCallID, "native-xws-") {
		return true
	}
	if len(req.ToolCall.RawInput) > 0 {
		var meta struct {
			CrossWorkspace bool `json:"cross_workspace"`
		}
		if json.Unmarshal(req.ToolCall.RawInput, &meta) == nil && meta.CrossWorkspace {
			return true
		}
	}
	return false
}

func newInstanceID() string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return "inst_" + hex.EncodeToString(buf[:])
}
