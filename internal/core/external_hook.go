package core

import (
	"context"
	"strings"
	"time"

	"dodo/internal/core/events"
	"dodo/internal/core/hookctrl"
	"dodo/internal/core/muxrpc"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

// Re-export external hook types and classifier from internal/core/hookctrl for
// 100% API compatibility.
type (
	ExternalAgentStatus        = hookctrl.ExternalAgentStatus
	ExternalHookClassification = hookctrl.ExternalHookClassification
)

func ClassifyExternalHookEvent(event, tool, message string, payload map[string]any) ExternalHookClassification {
	return hookctrl.ClassifyExternalHookEvent(event, tool, message, payload)
}

func canonicalHookPath(p string) string {
	return hookctrl.CanonicalPath(p)
}

func supportsHookContextInjection(agentName string) bool {
	return hookctrl.SupportsContextInjection(agentName)
}

func sameNormalizedHookAgent(a, b string) bool {
	return hookctrl.SameNormalizedAgent(a, b)
}

func paneSnapshotForHookLocked(ws *Workspace, p *Pane, activeWSID int, now time.Time) hookctrl.PaneSnapshot {
	activePane := ws.ActivePane()
	snap := hookctrl.PaneSnapshot{
		WorkspaceID:   ws.ID,
		WorkspaceRoot: ws.Root,
		PaneID:        p.ID,
		IsTerminal:    p.Kind == PaneTerminal,
		IsActiveWS:    ws.ID == activeWSID,
		IsActivePane:  activePane != nil && p.ID == activePane.ID,
		External:      p.ExternalAgentStatus(),
	}
	if p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			snap.Exited = t.IsExited()
			snap.TermDir = t.Dir
			if t.Session != nil {
				snap.TermCWD = t.Session.CWDString()
				snap.ShellIdle = t.Session.IsShellIdle()
				snap.CommandRunning = t.Session.IsCommandRunning()
				if !snap.Exited {
					if autoAt := t.Session.LastAutonomousOutputAt(); !autoAt.IsZero() && now.Sub(autoAt) < 10*time.Second {
						snap.HasRecentActivity = true
					} else if subAt := t.Session.LastSubmitAt(); !subAt.IsZero() && now.Sub(subAt) < 15*time.Second {
						snap.HasRecentActivity = true
					} else if prog := t.Session.ProgressState(); prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
						snap.HasRecentActivity = true
					}
				}
			}
		}
		if det := p.DetectedAgentStatus(); det != nil {
			snap.HasDetected = true
			snap.DetectedAgent = det.Agent
			snap.DetectedCommandActive = det.CommandActive
			snap.DetectedRunning = det.Running
		}
	}
	return snap
}

type muxHookHost struct {
	mx *muxService
}

func (h *muxHookHost) ApplyHookTelemetry(req hookctrl.Request, agentName string, cls hookctrl.ExternalHookClassification, now time.Time) (hookctrl.ResolvedTarget, bool) {
	mx := h.mx
	m := mx.m

	m.mu.Lock()
	defer m.mu.Unlock()

	var explicit *hookctrl.PaneSnapshot
	if target := strings.TrimSpace(req.Target); target != "" {
		if ws, p, err := mx.resolveTargetLocked(target); err == nil && ws != nil && p != nil {
			s := paneSnapshotForHookLocked(ws, p, m.activeWSID, now)
			explicit = &s
		}
	}

	wsSnaps := make([]hookctrl.WorkspaceSnapshot, 0, len(m.workspaces))
	var activeWSSnap *hookctrl.WorkspaceSnapshot
	for _, ws := range m.workspaces {
		if ws == nil {
			continue
		}
		wsSnap := hookctrl.WorkspaceSnapshot{
			ID:       ws.ID,
			Root:     ws.Root,
			IsActive: ws.ID == m.activeWSID,
			Panes:    make([]hookctrl.PaneSnapshot, 0, len(ws.Panes)),
		}
		if ap := ws.ActivePane(); ap != nil {
			s := paneSnapshotForHookLocked(ws, ap, m.activeWSID, now)
			wsSnap.ActivePane = &s
		}
		for _, p := range ws.Panes {
			if p == nil {
				continue
			}
			wsSnap.Panes = append(wsSnap.Panes, paneSnapshotForHookLocked(ws, p, m.activeWSID, now))
		}
		wsSnaps = append(wsSnaps, wsSnap)
		if ws.ID == m.activeWSID {
			activeWSSnap = &wsSnaps[len(wsSnaps)-1]
		}
	}
	if activeWSSnap == nil && len(wsSnaps) > 0 {
		if aws := m.activeWorkspaceLocked(); aws != nil {
			for i := range wsSnaps {
				if wsSnaps[i].ID == aws.ID {
					activeWSSnap = &wsSnaps[i]
					break
				}
			}
		}
	}

	wsID, paneID, ok := hookctrl.ResolveTarget(req, agentName, cls, explicit, wsSnaps, activeWSSnap)
	if !ok {
		return hookctrl.ResolvedTarget{}, false
	}
	ws := m.workspaceByIDLocked(wsID)
	if ws == nil {
		return hookctrl.ResolvedTarget{}, false
	}
	p := ws.Panes[paneID]
	if p == nil {
		return hookctrl.ResolvedTarget{}, false
	}

	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	paneRef := PaneRef(ws.ID, tabID, p.ID)
	m.Inbox().NoteOwnedPanes(p.UID, paneRef)
	instance := inbox.NormalizeRecipient(p.CustomTitle)
	inboxFrom := agentName
	if inbox.ValidIdentity(instance) {
		inboxFrom = instance
	}

	pSnap := paneSnapshotForHookLocked(ws, p, m.activeWSID, now)
	updatePaneTelemetry := hookctrl.ShouldUpdatePaneTelemetry(req, agentName, cls, pSnap)
	toolFailureStreak := 0
	if updatePaneTelemetry {
		nextExt, nextStreak := hookctrl.NextExternalAgentStatus(p.ExternalAgentStatus(), p.toolFailureStreak, req, agentName, cls, now)
		p.toolFailureStreak = nextStreak
		toolFailureStreak = nextStreak
		p.SetExternalAgent(nextExt)
		if cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" {
			if t := p.ActiveTerminal(); t != nil && t.Session != nil {
				prog := t.Session.ProgressState()
				if prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
					t.Session.ClearProgress()
				}
				t.Session.ResetAutonomousOutput()
			}
		}
	}

	return hookctrl.ResolvedTarget{
		WorkspaceID:       ws.ID,
		WorkspaceTitle:    ws.DisplayTitle(),
		WorkspaceRoot:     ws.Root,
		TabID:             tabID,
		PaneID:            p.ID,
		PaneRef:           paneRef,
		PaneUID:           p.UID,
		Instance:          instance,
		InboxFrom:         inboxFrom,
		Config:            m.cfg,
		UpdateTelemetry:   updatePaneTelemetry,
		ToolFailureStreak: toolFailureStreak,
		HasReview:         ws.Review != nil,
		InjectCooldown:    m.injectCooldown,
	}, true
}

func (h *muxHookHost) PublishEvent(ev events.Event) {
	h.mx.m.publishEvent(ev)
}

func (h *muxHookHost) RefreshReviewAsync(wsID int) {
	m := h.mx.m
	m.mu.RLock()
	var rev *ReviewController
	if ws := m.workspaceByIDLocked(wsID); ws != nil {
		rev = ws.Review
	}
	m.mu.RUnlock()
	if rev != nil {
		go func() {
			_ = rev.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}
}

func (h *muxHookHost) PostInbox(msg inbox.Message) inbox.Message {
	return h.mx.m.PostInbox(msg)
}

func (h *muxHookHost) InboxStore() *inbox.Store {
	return h.mx.m.inbox
}

func (h *muxHookHost) TakePendingGroupContext(paneUID string, req hookctrl.Request) string {
	return h.mx.m.Groups().takePendingGroupContext(paneUID, muxrpc.HookRequest{
		Message:   req.Message,
		SessionID: req.SessionID,
		Payload:   req.Payload,
	})
}

func (h *muxHookHost) ClearGroupSessionDigest(paneUID string) {
	h.mx.m.Groups().clearGroupPaneSessionDigest(paneUID)
}

func (h *muxHookHost) NotifyGroupHookStop(paneUID, message string, payload map[string]any) {
	h.mx.m.Groups().notifyGroupHookStop(paneUID, message, payload)
}

func (h *muxHookHost) EmitChange() {
	h.mx.m.emitChange()
}

// ProcessExternalHook evaluates and dispatches an external CLI agent lifecycle
// hook event without daemon wire DTOs.
func (mx *muxService) ProcessExternalHook(ctx context.Context, req muxrpc.HookRequest) (muxrpc.HookResult, error) {
	hreq := hookctrl.Request{
		Target:            req.Target,
		TargetFromEnv:     req.TargetFromEnv,
		RequireAgentMatch: req.RequireAgentMatch,
		Agent:             req.Agent,
		Event:             req.Event,
		Tool:              req.Tool,
		Message:           req.Message,
		FilePath:          req.FilePath,
		SessionID:         req.SessionID,
		CWD:               req.CWD,
		FromHook:          req.FromHook,
		DeliverInbox:      req.DeliverInbox,
		AcceptContext:     req.AcceptContext,
		Payload:           req.Payload,
	}
	if req.PiPolicy != nil {
		hreq.PiPolicy = &hookctrl.PiPolicyPayload{
			Fields:     req.PiPolicy.Fields,
			Incomplete: req.PiPolicy.Incomplete,
		}
	}
	res, err := hookctrl.Process(ctx, &muxHookHost{mx: mx}, hreq)
	if err != nil {
		return muxrpc.HookResult{}, err
	}
	return muxrpc.HookResult{
		OK:                res.OK,
		WorkspaceID:       res.WorkspaceID,
		PaneID:            res.PaneID,
		Agent:             res.Agent,
		State:             res.State,
		InboxID:           res.InboxID,
		Decision:          res.Decision,
		Reason:            res.Reason,
		Feedback:          res.Feedback,
		AdditionalContext: res.AdditionalContext,
		PiPolicyChecked:   res.PiPolicyChecked,
	}, nil
}
