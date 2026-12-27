package app

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

const (
	desktopNotifyCooldown = 3 * time.Second
	recentDoneDuration    = 6 * time.Second
)

type desktopNotifyMode uint8

const (
	notifyAuto desktopNotifyMode = iota
	notifyAlways
	notifyOff
)

type notifyEventKind uint8

const (
	notifyPerm notifyEventKind = iota
	notifyError
	notifyDone
	notifyBell
)

type doneNotice struct {
	paneUID   string
	paneID    int
	wsID      int
	wsTitle   string
	agentName string
	detail    string
	at        time.Time
}

type agentStreamOverlay struct {
	minSeq       uint64
	hasTurn      bool
	turnActive   bool
	state        string
	hasPerms     bool
	perms        int
	blocked      bool
	blockSummary string
}

type attentionState struct {
	doneMeta                map[string]doneNotice
	recentDone              *doneNotice
	paneReturn              *paneReturnState
	liveAgent               map[string]agentStreamOverlay
	lastExternalCompletedMs map[string]int64
	spinIdx                 int
	otherProjects           []ProjectEntry
	lastProjectsPoll        time.Time
	secondaryDown           bool
}

func parseDesktopNotifyMode(raw string) desktopNotifyMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "always", "on", "true":
		return notifyAlways
	case "off", "never", "false":
		return notifyOff
	default:
		return notifyAuto
	}
}

type paneAttentionSnapshot struct {
	turnActive bool
	perms      int
	hasError   bool
}

func isActiveAgentState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "thinking", "working", "verifying", "streaming":
		return true
	default:
		return false
	}
}

func isExternalStateStale(p appport.PaneInfo) bool {
	if !strings.EqualFold(strings.TrimSpace(p.Kind), "terminal") {
		return false
	}
	st := strings.ToLower(strings.TrimSpace(p.State))
	return st == "idle" || st == "busy" || st == "exited"
}

func isExternalAgentRunning(p appport.PaneInfo) bool {
	if isExternalStateStale(p) {
		return false
	}
	st := strings.ToLower(strings.TrimSpace(p.ExternalState))
	return st == "running" || st == "working" || st == "thinking" || st == "streaming"
}

func isPaneWaitingApproval(p appport.PaneInfo) bool {
	if p.Exited {
		return false
	}
	if p.PendingPermissions > 0 || p.Blocked {
		return true
	}
	if isExternalStateStale(p) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(p.ExternalState), "permission")
}

func paneApprovalCount(p appport.PaneInfo) int {
	if !isPaneWaitingApproval(p) {
		return 0
	}
	if p.PendingPermissions > 0 {
		return p.PendingPermissions
	}
	return 1
}

func isPaneTurnActive(p appport.PaneInfo) bool {
	if p.Exited {
		return false
	}
	if p.AgentTurnActive || isActiveAgentState(p.AgentState) {
		return true
	}
	return isExternalAgentRunning(p)
}

func isPaneRunning(p appport.PaneInfo) bool {
	if p.Exited || isPaneWaitingApproval(p) {
		return false
	}
	return isPaneTurnActive(p)
}

func isPaneError(p appport.PaneInfo) bool {
	if p.Exited {
		return false
	}
	if strings.EqualFold(p.AgentState, "error") {
		return true
	}
	if isExternalStateStale(p) {
		return false
	}
	return strings.EqualFold(p.ExternalState, "error") ||
		strings.EqualFold(p.ExternalState, "failed")
}

// reconcileLiveAgentOverlays preserves fresher live AgentStreamMsg updates
// whenever an older in-flight WorkspaceSnapshot (0 < seq < overlay.minSeq)
// arrives after the stream transition, preventing spurious "Completed" alerts.
func (m *WorkbenchModel) reconcileLiveAgentOverlays(snapshotSeq uint64) {
	if m == nil || len(m.attention.liveAgent) == 0 {
		return
	}
	for i := range m.store.Snapshot.Panes {
		p := &m.store.Snapshot.Panes[i]
		ov, ok := m.attention.liveAgent[p.UID]
		if !ok {
			continue
		}
		if snapshotSeq == 0 || snapshotSeq >= ov.minSeq {
			delete(m.attention.liveAgent, p.UID)
			continue
		}
		if ov.hasTurn {
			p.AgentTurnActive = ov.turnActive
			p.AgentState = ov.state
		}
		if ov.hasPerms {
			p.PendingPermissions = ov.perms
			p.Blocked = ov.blocked
			p.BlockSummary = ov.blockSummary
		}
		switch {
		case p.PendingPermissions > 0 || p.Blocked:
			p.State = "blocked"
		case p.AgentTurnActive:
			p.State = "running"
		case p.AgentState != "":
			p.State = p.AgentState
		default:
			p.State = "idle"
		}
	}
}

// syncAgentStreamIntoStore projects live AgentStreamMsg lifecycle transitions
// (turn active, state, pending permissions) directly into the store snapshot so
// TopBar, TabBar, Sidebar, and notification badges reflect real-time state
// without waiting for an asynchronous WorkspaceSnapshot round-trip.
func (m *WorkbenchModel) syncAgentStreamIntoStore(msg store.AgentStreamMsg) {
	if m == nil || m.store == nil || msg.PaneUID == "" {
		return
	}
	ev := msg.Event
	if ev.Kind != "snapshot" && ev.Kind != "meta" && ev.Kind != "permissions" {
		return
	}
	idx := -1
	for i := range m.store.Snapshot.Panes {
		if m.store.Snapshot.Panes[i].UID == msg.PaneUID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	p := &m.store.Snapshot.Panes[idx]
	changed := false

	applyPermSlice := func(perms []appport.PermissionItem) {
		n := len(perms)
		if p.PendingPermissions != n {
			p.PendingPermissions = n
			changed = true
		}
		if n > 0 {
			if !p.Blocked {
				p.Blocked = true
				changed = true
			}
			summary := strings.TrimSpace(perms[0].Title)
			if summary == "" {
				summary = strings.TrimSpace(perms[0].ToolName)
			}
			if summary != "" && p.BlockSummary != summary {
				p.BlockSummary = summary
				changed = true
			}
		} else {
			if p.Blocked {
				p.Blocked = false
				changed = true
			}
			if p.BlockSummary != "" {
				p.BlockSummary = ""
				changed = true
			}
		}
	}

	switch ev.Kind {
	case "snapshot":
		if ev.Snapshot == nil {
			return
		}
		if p.AgentTurnActive != ev.Snapshot.TurnActive {
			p.AgentTurnActive = ev.Snapshot.TurnActive
			changed = true
		}
		if p.AgentState != ev.Snapshot.State {
			p.AgentState = ev.Snapshot.State
			changed = true
		}
		applyPermSlice(ev.Snapshot.Permissions)
	case "meta":
		if ev.Meta == nil {
			return
		}
		if p.AgentTurnActive != ev.Meta.TurnActive {
			p.AgentTurnActive = ev.Meta.TurnActive
			changed = true
		}
		if ev.Meta.State != "" && p.AgentState != ev.Meta.State {
			p.AgentState = ev.Meta.State
			changed = true
		} else if ev.Meta.TurnActive && strings.EqualFold(p.AgentState, "error") {
			p.AgentState = "thinking"
			changed = true
		} else if !ev.Meta.TurnActive && isActiveAgentState(p.AgentState) {
			p.AgentState = "ready"
			changed = true
		}
	case "permissions":
		applyPermSlice(ev.Permissions)
	}

	if changed {
		if m.attention.liveAgent == nil {
			m.attention.liveAgent = make(map[string]agentStreamOverlay)
		}
		ov := m.attention.liveAgent[msg.PaneUID]
		ov.minSeq = m.store.NextRefreshSeq()
		if ev.Kind == "snapshot" || ev.Kind == "meta" {
			ov.hasTurn = true
			ov.turnActive = p.AgentTurnActive
			ov.state = p.AgentState
		}
		if ev.Kind == "snapshot" || ev.Kind == "permissions" {
			ov.hasPerms = true
			ov.perms = p.PendingPermissions
			ov.blocked = p.Blocked
			ov.blockSummary = p.BlockSummary
		}
		m.attention.liveAgent[msg.PaneUID] = ov

		switch {
		case p.PendingPermissions > 0 || p.Blocked:
			p.State = "blocked"
		case p.AgentTurnActive:
			p.State = "running"
		case p.AgentState != "":
			p.State = p.AgentState
		default:
			p.State = "idle"
		}
		m.syncAttentionAndNotify()
	}
}

// syncAttentionAndNotify compares the latest WorkspaceSnapshot against prior
// pane states to detect background completions, permission prompts, and errors,
// updating unreadDone/recentDone markers and dispatching throttled host desktop alerts.
func (m *WorkbenchModel) syncAttentionAndNotify() {
	if m == nil {
		return
	}
	if m.unreadDone == nil {
		m.unreadDone = make(map[string]string)
	}
	if m.attention.doneMeta == nil {
		m.attention.doneMeta = make(map[string]doneNotice)
	}
	if m.prevPaneAttention == nil {
		m.prevPaneAttention = make(map[string]paneAttentionSnapshot)
	}
	if m.lastDesktopNotify == nil {
		m.lastDesktopNotify = make(map[string]time.Time)
	}

	alive := make(map[string]struct{}, len(m.store.Snapshot.Panes))
	firstSync := !m.attentionInitialized
	m.attentionInitialized = true
	now := m.now()

	activeWS := m.store.ActiveWorkspace()
	activeTab := m.store.ActiveTab()

	for _, p := range m.store.Snapshot.Panes {
		if p.UID == "" {
			continue
		}
		alive[p.UID] = struct{}{}
		cur := paneAttentionSnapshot{
			turnActive: isPaneTurnActive(p),
			perms:      paneApprovalCount(p),
			hasError:   isPaneError(p),
		}
		prev, had := m.prevPaneAttention[p.UID]
		m.prevPaneAttention[p.UID] = cur
		if firstSync || !had {
			continue
		}

		// When a pane starts a new turn, clear any stale unread completion marker.
		if !prev.turnActive && cur.turnActive {
			delete(m.unreadDone, p.UID)
			delete(m.attention.doneMeta, p.UID)
		}

		label := displayPaneTitle(p, m.panes[p.UID])
		wsTitle := m.workspaceTitleForID(p.WorkspaceID)
		isFocusedPane := p.UID == m.store.FocusedPaneUID && m.windowFocused && !m.sidebarFocused && m.overlay == overlayNone
		inBackgroundTab := activeWS == nil || p.WorkspaceID != activeWS.ID || activeTab == nil || p.TabID != activeTab.ID

		titlePrefix := "Dodo"
		if wsTitle != "" {
			titlePrefix = fmt.Sprintf("Dodo · %s (%s)", wsTitle, label)
		} else {
			titlePrefix = fmt.Sprintf("Dodo · %s", label)
		}

		if cur.perms > prev.perms {
			body := label + " is waiting for approval"
			if p.BlockSummary != "" {
				body = p.BlockSummary
			}
			m.sendDesktopNotificationFor(notifyPerm, p.UID, titlePrefix+" · Approval Needed", body, isFocusedPane, inBackgroundTab)
		} else if cur.hasError && !prev.hasError {
			body := label + " encountered an error"
			if p.BlockSummary != "" {
				body = p.BlockSummary
			}
			m.sendDesktopNotificationFor(notifyError, p.UID, titlePrefix+" · Error", body, isFocusedPane, inBackgroundTab)
		} else if prev.turnActive && !cur.turnActive && cur.perms == 0 && !cur.hasError && !p.Exited {
			dn := doneNotice{
				paneUID:   p.UID,
				paneID:    p.PaneID,
				wsID:      p.WorkspaceID,
				wsTitle:   wsTitle,
				agentName: label,
				detail:    strings.TrimSpace(p.BlockSummary),
				at:        now,
			}
			m.attention.recentDone = &dn
			if !isFocusedPane {
				m.unreadDone[p.UID] = label
				m.attention.doneMeta[p.UID] = dn
			}
			body := label + " finished"
			if dn.detail != "" {
				body = dn.detail
			}
			m.sendDesktopNotificationFor(notifyDone, p.UID, titlePrefix+" · Completed", body, isFocusedPane, inBackgroundTab)
		}
	}

	// Prune closed panes from tracking maps.
	for uid := range m.unreadDone {
		if _, ok := alive[uid]; !ok {
			delete(m.unreadDone, uid)
			delete(m.attention.doneMeta, uid)
		}
	}
	for uid := range m.prevPaneAttention {
		if _, ok := alive[uid]; !ok {
			delete(m.prevPaneAttention, uid)
		}
	}
	for uid := range m.attention.liveAgent {
		if _, ok := alive[uid]; !ok {
			delete(m.attention.liveAgent, uid)
		}
	}
	if m.attention.recentDone != nil {
		if _, ok := alive[m.attention.recentDone.paneUID]; !ok {
			m.attention.recentDone = nil
		}
	}
	for k, ts := range m.lastDesktopNotify {
		if now.Sub(ts) >= desktopNotifyCooldown {
			delete(m.lastDesktopNotify, k)
		}
	}
	if m.store.FocusedPaneUID != "" && m.windowFocused && !m.sidebarFocused && m.overlay == overlayNone {
		delete(m.unreadDone, m.store.FocusedPaneUID)
		delete(m.attention.doneMeta, m.store.FocusedPaneUID)
	}
	m.prunePaneReturn()
}

func (m *WorkbenchModel) activeRecentDone() *doneNotice {
	if m == nil || m.attention.recentDone == nil {
		return nil
	}
	if m.now().Sub(m.attention.recentDone.at) > recentDoneDuration {
		m.attention.recentDone = nil
		return nil
	}
	return m.attention.recentDone
}

func (m *WorkbenchModel) clearUnreadDone(uid string) {
	if m != nil && uid != "" {
		delete(m.unreadDone, uid)
		delete(m.attention.doneMeta, uid)
	}
}

// ackListedCompletion removes unreadDone[uid] only if no newer completion
// arrived after listedAt (prevents race-losing newer notifications).
func (m *WorkbenchModel) ackListedCompletion(uid string, listedAt time.Time) {
	if m == nil || uid == "" {
		return
	}
	if !listedAt.IsZero() {
		if meta, ok := m.attention.doneMeta[uid]; ok && meta.at.After(listedAt) {
			return
		}
	}
	delete(m.unreadDone, uid)
	delete(m.attention.doneMeta, uid)
}

func (m *WorkbenchModel) clearAllUnreadDone() {
	if m != nil {
		clear(m.unreadDone)
		clear(m.attention.doneMeta)
	}
}

func (m *WorkbenchModel) sendDesktopNotification(key, title, body string) {
	m.sendDesktopNotificationFor(notifyDone, key, title, body, m.windowFocused, false)
}

func (m *WorkbenchModel) sendDesktopNotificationFor(kind notifyEventKind, key, title, body string, isFocusedPane, inBackgroundTab bool) {
	if m == nil || (m.opts.OSC52Writer == nil && m.opts.ShowNotification == nil) {
		return
	}
	mode := parseDesktopNotifyMode(m.opts.DesktopNotifications)
	if mode == notifyOff {
		return
	}
	if mode == notifyAuto {
		switch kind {
		case notifyPerm, notifyError:
			if isFocusedPane {
				return
			}
		case notifyDone, notifyBell:
			if m.windowFocused && !inBackgroundTab {
				return
			}
		}
	}
	now := m.now()
	if key != "" && m.lastDesktopNotify != nil {
		nsKey := fmt.Sprintf("%d:%s", kind, key)
		if last, ok := m.lastDesktopNotify[nsKey]; ok && now.Sub(last) < desktopNotifyCooldown {
			return
		}
		m.lastDesktopNotify[nsKey] = now
	}
	if m.opts.OSC52Writer != nil {
		_ = writeDesktopNotification(m.opts.OSC52Writer, title, body)
		return
	}
	if m.opts.ShowNotification != nil {
		m.opts.ShowNotification(sanitizeOSCField(title, 80), sanitizeOSCField(body, 200))
	}
}

func (m *WorkbenchModel) globalLiveCounts() (perms, running, done, reviews int) {
	for _, ws := range m.store.Snapshot.Workspaces {
		reviews += ws.PendingReviews
	}
	for _, p := range m.store.Snapshot.Panes {
		perms += paneApprovalCount(p)
		if isPaneRunning(p) {
			running++
		}
	}
	done = len(m.unreadDone)
	return perms, running, done, reviews
}

func (m *WorkbenchModel) tabAttentionBadge(wsID, tabID int) (string, kit.BadgeTone) {
	perms, running, hasErr, hasDone := 0, 0, false, false
	for _, p := range m.store.Snapshot.Panes {
		if p.WorkspaceID != wsID || p.TabID != tabID {
			continue
		}
		perms += paneApprovalCount(p)
		if isPaneError(p) {
			hasErr = true
		}
		if isPaneRunning(p) {
			running++
		}
		if m.unreadDone[p.UID] != "" {
			hasDone = true
		}
	}
	switch {
	case perms > 0:
		return fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), perms), kit.ToneWarning
	case hasErr:
		return m.asciiGlyph("✗", "x"), kit.ToneError
	case running > 0:
		return m.asciiGlyph("◐", "*"), kit.ToneInfo
	case hasDone:
		return m.asciiGlyph("✓", "+"), kit.ToneSuccess
	default:
		return "", kit.ToneNeutral
	}
}

func (m *WorkbenchModel) jumpToPendingPermission() runtime.Cmd {
	for _, p := range m.store.Snapshot.Panes {
		if paneApprovalCount(p) > 0 {
			return m.jumpFromNotification(p.UID)
		}
	}
	return m.pushToast(kit.ToastInfo, "Approvals", "No pending approvals")
}

func (m *WorkbenchModel) openDoneDropdown(anchorX, anchorY int, upward bool) runtime.Cmd {
	return m.openAttentionDropdown("done", anchorX, anchorY, upward, false)
}

func (m *WorkbenchModel) needsAnimationTick(visible []appport.PaneInfo) bool {
	if m.activeRecentDone() != nil {
		return true
	}
	for _, p := range m.store.Snapshot.Panes {
		if isPaneRunning(p) {
			return true
		}
	}
	for _, p := range visible {
		if sp, ok := m.panes[p.UID].(pane.StatusIndicatorProvider); ok {
			if ind := sp.StatusIndicator(); (ind.Tone == "info" || (canonicalKind(p.Kind) == "group" && ind.Tone == "warning")) && ind.Label != "" {
				return true
			}
		}
	}
	return false
}

// handleExternalAgentEvent captures external CLI hook lifecycle events
// (including fast running->completed turns whose intermediate running state
// might be missed between snapshot polls) using EventEnvelope timestamps.
func (m *WorkbenchModel) handleExternalAgentEvent(ev appport.EventEnvelope) {
	if m == nil || ev.PaneUID == "" {
		return
	}
	t := strings.ToLower(strings.TrimSpace(ev.Type))
	det := strings.ToLower(strings.TrimSpace(ev.Detail))
	isDone := t == "external_agent.done" ||
		t == "external_agent.completed" ||
		t == "external_agent.stop" ||
		(t == "external_agent.state" && (det == "done" || det == "completed" || det == "idle" || det == "stopped"))
	if !isDone {
		return
	}
	if m.attention.lastExternalCompletedMs == nil {
		m.attention.lastExternalCompletedMs = make(map[string]int64)
	}
	ts := ev.TimestampMs
	if ts <= 0 {
		ts = m.now().UnixMilli()
	}
	if prev := m.attention.lastExternalCompletedMs[ev.PaneUID]; prev > 0 && ts <= prev {
		return
	}
	m.attention.lastExternalCompletedMs[ev.PaneUID] = ts

	p := m.lookupPaneInfo(ev.PaneUID)
	if p == nil || p.Exited {
		return
	}
	if m.unreadDone == nil {
		m.unreadDone = make(map[string]string)
	}
	if m.attention.doneMeta == nil {
		m.attention.doneMeta = make(map[string]doneNotice)
	}
	label := displayPaneTitle(*p, m.panes[p.UID])
	wsTitle := m.workspaceTitleForID(p.WorkspaceID)
	activeWS := m.store.ActiveWorkspace()
	activeTab := m.store.ActiveTab()
	isFocusedPane := p.UID == m.store.FocusedPaneUID && m.windowFocused && !m.sidebarFocused && m.overlay == overlayNone
	inBackgroundTab := activeWS == nil || p.WorkspaceID != activeWS.ID || activeTab == nil || p.TabID != activeTab.ID

	now := m.now()
	if ev.TimestampMs > 0 {
		now = time.UnixMilli(ev.TimestampMs)
	}
	summary := strings.TrimSpace(ev.Text)
	if summary == "" {
		summary = strings.TrimSpace(p.BlockSummary)
	}
	dn := doneNotice{
		paneUID:   p.UID,
		paneID:    p.PaneID,
		wsID:      p.WorkspaceID,
		wsTitle:   wsTitle,
		agentName: label,
		detail:    summary,
		at:        now,
	}
	m.attention.recentDone = &dn
	if !isFocusedPane {
		m.unreadDone[p.UID] = label
		m.attention.doneMeta[p.UID] = dn
	}
	// Mark prevPaneAttention as non-running so the subsequent snapshot doesn't double-notify.
	if m.prevPaneAttention != nil {
		prev := m.prevPaneAttention[p.UID]
		prev.turnActive = false
		m.prevPaneAttention[p.UID] = prev
	}
	titlePrefix := fmt.Sprintf("Dodo · %s", label)
	if wsTitle != "" {
		titlePrefix = fmt.Sprintf("Dodo · %s (%s)", wsTitle, label)
	}
	body := label + " finished"
	if summary != "" {
		body = summary
	}
	m.sendDesktopNotificationFor(notifyDone, p.UID, titlePrefix+" · Completed", body, isFocusedPane, inBackgroundTab)
}

func isAgentOrExternalAgentPane(p appport.PaneInfo) bool {
	return strings.EqualFold(p.Kind, "agent") || strings.TrimSpace(p.ExternalAgent) != ""
}
