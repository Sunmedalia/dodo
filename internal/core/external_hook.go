package core

import (
	"context"
	"strings"
	"time"

	"dodo/internal/core/events"
	"dodo/internal/core/hookctrl"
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
		OwnerBotID:    p.OwnerBotID,
		External:      p.ExternalAgentStatus(),
	}
	if p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			snap.Exited = t.IsExited()
			snap.TermDir = t.Dir
			if sess := t.ActiveSession(); sess != nil {
				snap.TermCWD = sess.CWDString()
				snap.ShellIdle = sess.IsShellIdle()
				snap.CommandRunning = sess.IsCommandRunning()
				if !snap.Exited {
					if autoAt := sess.LastAutonomousOutputAt(); !autoAt.IsZero() && now.Sub(autoAt) < 10*time.Second {
						snap.HasRecentActivity = true
					} else if subAt := sess.LastSubmitAt(); !subAt.IsZero() && now.Sub(subAt) < 15*time.Second {
						snap.HasRecentActivity = true
					} else if prog := sess.ProgressState(); prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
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

type kernelHookHost struct {
	k *Kernel
}

func (h *kernelHookHost) ApplyHookTelemetry(req hookctrl.Request, agentName string, cls hookctrl.ExternalHookClassification, now time.Time) (hookctrl.ResolvedTarget, bool) {
	k := h.k
	m := k.m

	m.mu.Lock()
	defer m.mu.Unlock()

	var explicit *hookctrl.PaneSnapshot
	if target := strings.TrimSpace(req.Target); target != "" {
		if ws, p, err := k.resolveTargetRLocked(target); err == nil && ws != nil && p != nil {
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
			if t := p.ActiveTerminal(); t != nil {
				if sess := t.ActiveSession(); sess != nil {
					prog := sess.ProgressState()
					if prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
						sess.ClearProgress()
					}
					sess.ResetAutonomousOutput()
				}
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
		OwnerBotID:        p.OwnerBotID,
		Instance:          instance,
		InboxFrom:         inboxFrom,
		Config:            m.cfg,
		UpdateTelemetry:   updatePaneTelemetry,
		ToolFailureStreak: toolFailureStreak,
		HasReview:         ws.Review != nil,
		InjectCooldown:    m.injectCooldown,
	}, true
}

func (h *kernelHookHost) PublishEvent(ev events.Event) {
	h.k.m.publishEvent(ev)
}

func (h *kernelHookHost) RefreshReviewAsync(wsID int) {
	m := h.k.m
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

func (h *kernelHookHost) PostInbox(msg inbox.Message) inbox.Message {
	return h.k.m.PostInbox(msg)
}

func (h *kernelHookHost) InboxStore() *inbox.Store {
	return h.k.m.inbox
}

func (h *kernelHookHost) TakePendingGroupContext(paneUID string, req hookctrl.Request) string {
	return h.k.m.Groups().takePendingGroupContext(paneUID, req)
}

func (h *kernelHookHost) ClearGroupSessionDigest(paneUID string) {
	h.k.m.Groups().clearGroupPaneSessionDigest(paneUID)
}

func (h *kernelHookHost) NotifyGroupHookStop(paneUID, message string, payload map[string]any) {
	h.k.m.Groups().notifyGroupHookStop(paneUID, message, payload)
}

func (h *kernelHookHost) EmitChange() {
	h.k.m.emitChange()
}

// ProcessExternalHook evaluates and dispatches an external CLI agent lifecycle
// hook event without daemon or muxrpc DTOs.
func (k *Kernel) ProcessExternalHook(ctx context.Context, req hookctrl.Request) (hookctrl.Result, error) {
	if err := k.requireManager(); err != nil {
		return hookctrl.Result{}, err
	}
	return hookctrl.Process(ctx, &kernelHookHost{k: k}, req)
}
