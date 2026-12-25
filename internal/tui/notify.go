package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
)

// PaneAttention represents the visual notification ring priority on a pane
// (inspired by cmux's parallel-agent attention indicators).
type PaneAttention uint8

const (
	AttentionNone       PaneAttention = iota
	AttentionDone                     // unacknowledged completion in an unfocused pane
	AttentionError                    // agent or external CLI hook error
	AttentionPermission               // waiting for user approval (highest priority, pulsing)
)

const (
	desktopNotifyCooldown = 3 * time.Second
	agentDoneNoticeTTL    = 6 * time.Second
)

type completedAgentNotice struct {
	paneID    int
	wsID      int
	wsTitle   string
	agentName string
	detail    string
	at        time.Time
}

type paneAttentionTracker struct {
	lastState       map[int]string
	lastCompletedAt map[int]time.Time
	unreadDone      map[int]bool
	unreadDoneInfo  map[int]completedAgentNotice
	current         map[int]PaneAttention
	lastNotifyAt    map[int]time.Time
	recentDone      *completedAgentNotice
	recentDoneUntil time.Time
}

func (t *paneAttentionTracker) ensureInit() {
	if t.lastState == nil {
		t.lastState = map[int]string{}
	}
	if t.lastCompletedAt == nil {
		t.lastCompletedAt = map[int]time.Time{}
	}
	if t.unreadDone == nil {
		t.unreadDone = map[int]bool{}
	}
	if t.unreadDoneInfo == nil {
		t.unreadDoneInfo = map[int]completedAgentNotice{}
	}
	if t.current == nil {
		t.current = map[int]PaneAttention{}
	}
	if t.lastNotifyAt == nil {
		t.lastNotifyAt = map[int]time.Time{}
	}
}

func (t *paneAttentionTracker) prune(live map[int]struct{}) {
	for id := range t.lastState {
		if _, ok := live[id]; !ok {
			delete(t.lastState, id)
		}
	}
	for id := range t.lastCompletedAt {
		if _, ok := live[id]; !ok {
			delete(t.lastCompletedAt, id)
		}
	}
	for id := range t.unreadDone {
		if _, ok := live[id]; !ok {
			delete(t.unreadDone, id)
		}
	}
	for id := range t.unreadDoneInfo {
		if _, ok := live[id]; !ok {
			delete(t.unreadDoneInfo, id)
		}
	}
	for id := range t.current {
		if _, ok := live[id]; !ok {
			delete(t.current, id)
		}
	}
	for id := range t.lastNotifyAt {
		if _, ok := live[id]; !ok {
			delete(t.lastNotifyAt, id)
		}
	}
	if t.recentDone != nil {
		if _, ok := live[t.recentDone.paneID]; !ok {
			t.recentDone = nil
			t.recentDoneUntil = time.Time{}
		}
	}
}

func paneLiveState(p *core.Pane) (state, agentLabel, detail string, completedAt time.Time) {
	st := compatPaneLiveStatus(p)
	return st.State, st.AgentLabel, st.Detail, st.CompletedAt
}

// syncPaneAttention updates per-pane attention rings, top-right completion
// indicators, and edge-triggered desktop notifications (OSC 9 / 99 / 777)
// on permission, error, and completion transitions.
func (a *App) syncPaneAttention() {
	if a.workspaceQueryPort() == nil {
		return
	}
	a.attention.ensureInit()

	if a.attnFocusedScratch == nil {
		a.attnFocusedScratch = make(map[int]bool)
	} else {
		clear(a.attnFocusedScratch)
	}
	focusedPanes := a.attnFocusedScratch
	if a.attnVisibleScratch == nil {
		a.attnVisibleScratch = make(map[int]bool)
	} else {
		clear(a.attnVisibleScratch)
	}
	visiblePanes := a.attnVisibleScratch
	if a.isIndependentMultiClient() && a.mirror != nil && len(a.mirror.clients) > 0 {
		for _, c := range a.mirror.clients {
			if c == nil {
				continue
			}
			cv := a.ensureClientView(c)
			vs := a.workspaceQueryPort().ViewSnapshotFor(cv.wsID, cv.tabByWS[cv.wsID])
			if vs.WS == nil {
				continue
			}
			for _, id := range vs.LeafIDs {
				visiblePanes[id] = true
			}
			if cv.focus != FocusSidebar && cv.modal == nil && vs.ActivePaneID > 0 {
				focusedPanes[vs.ActivePaneID] = true
			}
		}
		if a.viewOverride && a.curView.WS != nil {
			for _, id := range a.curView.LeafIDs {
				visiblePanes[id] = true
			}
			if a.focus != FocusSidebar && a.modal == nil && a.curView.ActivePaneID > 0 {
				focusedPanes[a.curView.ActivePaneID] = true
			}
		}
	} else {
		vs := a.currentView()
		if a.focus != FocusSidebar && a.modal == nil && vs.ActivePaneID > 0 {
			focusedPanes[vs.ActivePaneID] = true
		}
		for _, id := range vs.LeafIDs {
			visiblePanes[id] = true
		}
	}
	now := time.Now()
	termFocused := a.isTerminalFocused()
	if termFocused {
		for pid := range focusedPanes {
			delete(a.attention.unreadDone, pid)
			delete(a.attention.unreadDoneInfo, pid)
		}
	}
	if a.attention.recentDone != nil && !now.Before(a.attention.recentDoneUntil) {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
	}

	mode := a.cfg.EffectiveDesktopNotifications()
	canNotify := func(paneID int) bool {
		if mode == "off" {
			return false
		}
		if last, ok := a.attention.lastNotifyAt[paneID]; ok && now.Sub(last) < desktopNotifyCooldown {
			return false
		}
		return true
	}

	for _, ws := range a.wsDescPort().WorkspaceDescriptors() {
		wsTitle := ws.Title
		for _, live := range a.paneDescPort().WorkspacePaneLiveStatuses(ws.ID) {
			pid := live.PaneID
			state, agentLabel, detail, completedAt := live.State, live.AgentLabel, live.Detail, live.CompletedAt
			prev, seen := a.attention.lastState[pid]
			prevCompletedAt := a.attention.lastCompletedAt[pid]
			a.attention.lastState[pid] = state
			if !completedAt.IsZero() {
				a.attention.lastCompletedAt[pid] = completedAt
			}

			isFocusedPane := focusedPanes[pid] && termFocused
			inBackgroundTab := !visiblePanes[pid]

			if state == "running" {
				delete(a.attention.unreadDone, pid)
				delete(a.attention.unreadDoneInfo, pid)
				if a.attention.recentDone != nil && a.attention.recentDone.paneID == pid {
					a.attention.recentDone = nil
					a.attention.recentDoneUntil = time.Time{}
				}
			}

			repeatHookCompletion := seen && state == "completed" && !completedAt.IsZero() && !completedAt.Equal(prevCompletedAt)
			// Edge-triggered transitions
			if (seen && state != prev) || repeatHookCompletion {
				switch state {
				case "permission":
					if canNotify(pid) && (mode == "always" || !isFocusedPane) {
						body := detail
						if body == "" {
							body = "Approval required"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), "Permission needed: "+body)
						a.attention.lastNotifyAt[pid] = now
					}
				case "error":
					if canNotify(pid) && (mode == "always" || !isFocusedPane) {
						body := detail
						if body == "" {
							body = "Agent encountered an error"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), "Error: "+body)
						a.attention.lastNotifyAt[pid] = now
					}
				case "completed":
					notice := completedAgentNotice{
						paneID:    pid,
						wsID:      ws.ID,
						wsTitle:   wsTitle,
						agentName: agentLabel,
						detail:    detail,
						at:        now,
					}
					if !isFocusedPane {
						a.attention.unreadDone[pid] = true
						a.attention.unreadDoneInfo[pid] = notice
					} else {
						a.attention.recentDone = &notice
						a.attention.recentDoneUntil = now.Add(agentDoneNoticeTTL)
					}
					if (prev == "running" || repeatHookCompletion) && canNotify(pid) && (mode == "always" || !termFocused || inBackgroundTab) {
						body := detail
						if body == "" {
							body = "Task completed"
						}
						a.emitDesktopNotification(fmt.Sprintf("dodo · %s (%s)", wsTitle, agentLabel), body)
						a.attention.lastNotifyAt[pid] = now
					}
				}
			}

			// Compute current visual attention priority for this pane.
			switch {
			case state == "permission":
				a.attention.current[pid] = AttentionPermission
			case state == "error":
				a.attention.current[pid] = AttentionError
			case a.attention.unreadDone[pid]:
				a.attention.current[pid] = AttentionDone
			default:
				delete(a.attention.current, pid)
			}
		}
	}
}

// Detached daemons have no draw pass. Track transitions without emitting
// terminal notifications or treating the last selected pane as focused.
func (a *App) syncDetachedAttention() {
	tr := &a.attention
	tr.ensureInit()
	now := time.Now()
	live := map[int]struct{}{}
	for _, st := range a.paneDescPort().AllPaneLiveStatuses() {
		id := st.PaneID
		live[id] = struct{}{}
		state, agentLabel, detail, at := st.State, st.AgentLabel, st.Detail, st.CompletedAt
		prev, seen := tr.lastState[id]
		prevCompletedAt := tr.lastCompletedAt[id]
		tr.lastState[id] = state
		if !at.IsZero() {
			tr.lastCompletedAt[id] = at
		}
		if state == "completed" && seen && (prev != state || (!at.IsZero() && !at.Equal(prevCompletedAt))) {
			tr.unreadDone[id] = true
			tr.unreadDoneInfo[id] = completedAgentNotice{
				paneID:    id,
				agentName: agentLabel,
				detail:    detail,
				at:        now,
			}
		}
		if state == "running" {
			delete(tr.unreadDone, id)
			delete(tr.unreadDoneInfo, id)
		}
		switch {
		case state == "permission":
			tr.current[id] = AttentionPermission
		case state == "error":
			tr.current[id] = AttentionError
		case tr.unreadDone[id]:
			tr.current[id] = AttentionDone
		default:
			delete(tr.current, id)
		}
	}
	tr.prune(live)
}

// topBarDoneNotice returns the top-right completion pill text and target pane
// when one or more agents have finished executing.
func (a *App) topBarDoneNotice() (label string, targetPaneID int, isUnread bool) {
	mark := "✓"
	if a.ascii {
		mark = "ok"
	}
	if n := len(a.attention.unreadDone); n > 0 {
		var latest completedAgentNotice
		hasLatest := false
		for pid := range a.attention.unreadDone {
			info, ok := a.attention.unreadDoneInfo[pid]
			if !ok {
				info = completedAgentNotice{paneID: pid}
			}
			if !hasLatest || info.at.After(latest.at) || (info.at.Equal(latest.at) && info.paneID > latest.paneID) {
				latest = info
				hasLatest = true
			}
		}
		if n == 1 {
			name := strings.TrimSpace(latest.agentName)
			if name == "" {
				name = "agent"
			}
			return fmt.Sprintf(" %s %s done ", mark, a.fit(name, 14)), latest.paneID, true
		}
		return fmt.Sprintf(" %s %d done ", mark, n), latest.paneID, true
	}
	if a.attention.recentDone != nil && time.Now().Before(a.attention.recentDoneUntil) {
		name := strings.TrimSpace(a.attention.recentDone.agentName)
		if name == "" {
			name = "agent"
		}
		return fmt.Sprintf(" %s %s done ", mark, a.fit(name, 14)), a.attention.recentDone.paneID, false
	}
	return "", 0, false
}

func (a *App) jumpToCompletedAgent(paneID int) {
	if paneID <= 0 || a.layoutPort() == nil {
		return
	}
	a.ackCompletedAgent(paneID)
	if !a.focusNotificationPane(paneID) {
		a.Toast("Agent pane closed")
	}
}

func (a *App) ackCompletedAgent(paneID int) {
	if paneID <= 0 {
		return
	}
	delete(a.attention.unreadDone, paneID)
	delete(a.attention.unreadDoneInfo, paneID)
	if a.attention.current != nil && a.attention.current[paneID] == AttentionDone {
		delete(a.attention.current, paneID)
	}
	if a.attention.recentDone != nil && a.attention.recentDone.paneID == paneID {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
	}
}

// Another turn can finish in the same pane while the dropdown is open.
func (a *App) ackListedCompletion(paneID int, at time.Time) bool {
	if !a.attention.unreadDone[paneID] || !a.attention.unreadDoneInfo[paneID].at.Equal(at) {
		return false
	}
	a.ackCompletedAgent(paneID)
	return true
}

func formatRelativeAge(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 2*time.Second {
		return "just now"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}

type notificationReturn struct {
	from, to int
	groupID  string
	zoomed   bool
}

func (a *App) rememberNotificationJump(from core.ViewSnapshot, to int) {
	if from.ActivePaneID > 0 && from.ActivePaneID != to {
		a.paneReturn = notificationReturn{from: from.ActivePaneID, to: to, zoomed: from.ZoomedPaneID == from.ActivePaneID}
	}
}

func (a *App) focusNotificationPane(id int) bool {
	from := a.currentView()
	if !a.agentCtrl.focusPaneByID(id, false) {
		return false
	}
	a.rememberNotificationJump(from, id)
	return true
}

func (a *App) returnFromNotification() {
	jump := a.paneReturn
	if jump.groupID != "" && jump.to == a.currentView().ActivePaneID {
		a.groupCtrl.hideGroupSession(jump.to, jump.groupID)
		return
	}
	a.paneReturn = notificationReturn{}
	if jump.from > 0 && jump.to == a.currentView().ActivePaneID && !a.agentCtrl.focusPaneByID(jump.from, jump.zoomed) {
		a.Toast("Previous pane closed")
	}
}

func (a *App) dismissRecentDoneNotice() {
	a.attention.recentDone = nil
	a.attention.recentDoneUntil = time.Time{}
}

func (a *App) nextNoticeDeadline() time.Time {
	var dl time.Time
	if a.toast != "" && !a.toastUntil.IsZero() {
		dl = a.toastUntil
	}
	if a.attention.recentDone != nil && !a.attention.recentDoneUntil.IsZero() {
		if dl.IsZero() || a.attention.recentDoneUntil.Before(dl) {
			dl = a.attention.recentDoneUntil
		}
	}
	return dl
}

func (a *App) expireNotices(now time.Time) bool {
	changed := false
	if a.toast != "" && !a.toastUntil.IsZero() && !now.Before(a.toastUntil) {
		a.toast = ""
		changed = true
	}
	if a.attention.recentDone != nil && !a.attention.recentDoneUntil.IsZero() && !now.Before(a.attention.recentDoneUntil) {
		a.attention.recentDone = nil
		a.attention.recentDoneUntil = time.Time{}
		changed = true
	}
	return changed
}

func (a *App) paneAttentionFor(paneID int) PaneAttention {
	if a.attention.current == nil {
		return AttentionNone
	}
	return a.attention.current[paneID]
}

func (a *App) hasUnreadDoneAttention() bool {
	return len(a.attention.unreadDone) > 0
}

func (a *App) tabHasUnreadDone(tab core.WorkspaceTabStatus) bool {
	for _, pid := range tab.PaneIDs {
		if a.attention.unreadDone[pid] {
			return true
		}
	}
	return false
}

func (a *App) workspaceHasUnreadDone(st core.WorkspaceStatus) bool {
	for _, tab := range st.Tabs {
		if a.tabHasUnreadDone(tab) {
			return true
		}
	}
	return false
}
