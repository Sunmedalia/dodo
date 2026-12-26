package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
)

const desktopNotifyCooldown = 3 * time.Second

type desktopNotifyMode uint8

const (
	notifyAuto desktopNotifyMode = iota
	notifyAlways
	notifyOff
)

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

// syncAttentionAndNotify compares the latest WorkspaceSnapshot against prior
// pane states to detect background completions, permission prompts, and errors,
// updating unreadDone markers and dispatching throttled host desktop alerts.
func (m *WorkbenchModel) syncAttentionAndNotify() {
	if m == nil {
		return
	}
	if m.unreadDone == nil {
		m.unreadDone = make(map[string]string)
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

	for _, p := range m.store.Snapshot.Panes {
		if p.UID == "" {
			continue
		}
		alive[p.UID] = struct{}{}
		cur := paneAttentionSnapshot{
			turnActive: p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running"),
			perms:      p.PendingPermissions,
			hasError:   strings.EqualFold(p.AgentState, "error") || strings.EqualFold(p.ExternalState, "error"),
		}
		prev, had := m.prevPaneAttention[p.UID]
		m.prevPaneAttention[p.UID] = cur
		if firstSync || !had {
			continue
		}

		label := displayPaneTitle(p, m.panes[p.UID])
		focused := p.UID == m.store.FocusedPaneUID && m.windowFocused

		if cur.perms > prev.perms {
			m.sendDesktopNotification(p.UID, "Dodo · Approval Needed", label+" is waiting for approval")
		} else if cur.hasError && !prev.hasError {
			m.sendDesktopNotification(p.UID, "Dodo · Agent Error", label+" encountered an error")
		} else if prev.turnActive && !cur.turnActive && cur.perms == 0 && !cur.hasError {
			if !focused {
				m.unreadDone[p.UID] = label
			}
			m.sendDesktopNotification(p.UID, "Dodo · Completed", label+" finished")
		}
	}

	// Prune closed panes from tracking maps.
	for uid := range m.unreadDone {
		if _, ok := alive[uid]; !ok {
			delete(m.unreadDone, uid)
		}
	}
	for uid := range m.prevPaneAttention {
		if _, ok := alive[uid]; !ok {
			delete(m.prevPaneAttention, uid)
		}
	}
	if m.store.FocusedPaneUID != "" && m.windowFocused {
		delete(m.unreadDone, m.store.FocusedPaneUID)
	}
}

func (m *WorkbenchModel) clearUnreadDone(uid string) {
	if m != nil && m.unreadDone != nil && uid != "" {
		delete(m.unreadDone, uid)
	}
}

func (m *WorkbenchModel) clearAllUnreadDone() {
	if m != nil && m.unreadDone != nil {
		clear(m.unreadDone)
	}
}

func (m *WorkbenchModel) sendDesktopNotification(key, title, body string) {
	if m == nil || m.opts.OSC52Writer == nil {
		return
	}
	mode := parseDesktopNotifyMode(m.opts.DesktopNotifications)
	if mode == notifyOff {
		return
	}
	if mode == notifyAuto && m.windowFocused {
		return
	}
	now := m.now()
	if key != "" && m.lastDesktopNotify != nil {
		if last, ok := m.lastDesktopNotify[key]; ok && now.Sub(last) < desktopNotifyCooldown {
			return
		}
		m.lastDesktopNotify[key] = now
	}
	_ = writeDesktopNotification(m.opts.OSC52Writer, title, body)
}

func sanitizeOSCField(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ';' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
		if b.Len() >= maxLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// encodeDesktopNotification formats a host terminal notification sequence
// (OSC 99 for Kitty, OSC 777 for Ghostty/VTE/Foot, OSC 9 for iTerm2/WezTerm/WT),
// wrapped in tmux DCS passthrough when TMUX is active.
func encodeDesktopNotification(title, body string) string {
	t := sanitizeOSCField(title, 80)
	b := sanitizeOSCField(body, 200)
	if t == "" && b == "" {
		return ""
	}
	if t == "" {
		t = "Dodo"
	}
	termProg := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	termEnv := strings.ToLower(os.Getenv("TERM"))
	var seq string
	switch {
	case os.Getenv("KITTY_WINDOW_ID") != "" || strings.Contains(termEnv, "kitty"):
		seq = fmt.Sprintf("\x1b]99;i=dodo:d=0;%s\x1b\\\x1b]99;i=dodo:d=1:p=body;%s\x1b\\", t, b)
	case strings.Contains(termProg, "ghostty") || strings.Contains(termEnv, "foot") || os.Getenv("VTE_VERSION") != "":
		seq = fmt.Sprintf("\x1b]777;notify;%s;%s\x07", t, b)
	default:
		msg := t
		if b != "" {
			msg = t + ": " + b
		}
		seq = fmt.Sprintf("\x1b]9;%s\x07", msg)
	}
	if strings.TrimSpace(os.Getenv("TMUX")) != "" {
		escaped := strings.ReplaceAll(seq, "\x1b", "\x1b\x1b")
		return "\x1bPtmux;" + escaped + "\x1b\\"
	}
	return seq
}

func writeDesktopNotification(w io.Writer, title, body string) error {
	if w == nil {
		return nil
	}
	seq := encodeDesktopNotification(title, body)
	if seq == "" {
		return nil
	}
	_, err := io.WriteString(w, seq)
	return err
}

// forwardTerminalProgress emits host OSC 9;4 terminal progress sequences when
// the focused terminal pane changes progress state/value.
func (m *WorkbenchModel) forwardTerminalProgress(paneUID string, state uint8, value int) {
	if m == nil || m.opts.OSC52Writer == nil || paneUID != m.store.FocusedPaneUID {
		return
	}
	if state == m.lastProgressState && value == m.lastProgressValue {
		return
	}
	m.lastProgressState = state
	m.lastProgressValue = value
	seq := fmt.Sprintf("\x1b]9;4;%d;%d\x07", state, max(0, min(100, value)))
	if strings.TrimSpace(os.Getenv("TMUX")) != "" {
		seq = "\x1bPtmux;\x1b" + seq + "\x1b\\"
	}
	_, _ = io.WriteString(m.opts.OSC52Writer, seq)
}

func (m *WorkbenchModel) globalLiveCounts() (perms, running, done, reviews int) {
	for _, ws := range m.store.Snapshot.Workspaces {
		reviews += ws.PendingReviews
	}
	for _, p := range m.store.Snapshot.Panes {
		if p.PendingPermissions > 0 {
			perms += p.PendingPermissions
		}
		if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running") {
			running++
		}
	}
	done = len(m.unreadDone)
	return perms, running, done, reviews
}

func (m *WorkbenchModel) tabAttentionBadge(wsID, tabID int) (string, kit.BadgeTone) {
	perms, running, hasErr, hasDone := 0, 0, false, false
	for _, p := range m.store.Snapshot.Panes {
		if p.WorkspaceID != wsID || p.TabID != tabID || p.Collapsed {
			continue
		}
		if p.PendingPermissions > 0 {
			perms += p.PendingPermissions
		}
		if strings.EqualFold(p.AgentState, "error") || strings.EqualFold(p.ExternalState, "error") {
			hasErr = true
		}
		if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running") {
			running++
		}
		if m.unreadDone[p.UID] != "" {
			hasDone = true
		}
	}
	switch {
	case perms > 0:
		return fmt.Sprintf("⚠%d", perms), kit.ToneWarning
	case hasErr:
		return "✗", kit.ToneError
	case running > 0:
		return "◐", kit.ToneInfo
	case hasDone:
		return "✓", kit.ToneSuccess
	default:
		return "", kit.ToneNeutral
	}
}

func (m *WorkbenchModel) jumpToPendingPermission() runtime.Cmd {
	for _, p := range m.store.Snapshot.Panes {
		if p.PendingPermissions > 0 {
			return m.focusPaneByUID(p.UID)
		}
	}
	return m.pushToast(kit.ToastInfo, "Approvals", "No pending approvals")
}

func (m *WorkbenchModel) openDoneDropdown(anchorX, anchorY int, upward bool) runtime.Cmd {
	if len(m.unreadDone) == 0 {
		return m.pushToast(kit.ToastInfo, "Done", "No unread completions")
	}
	if len(m.unreadDone) == 1 {
		for uid := range m.unreadDone {
			m.clearUnreadDone(uid)
			return m.focusPaneByUID(uid)
		}
	}
	items := make([]kit.MenuItem, 0, len(m.unreadDone)+2)
	for _, p := range m.store.Snapshot.Panes {
		if lbl, ok := m.unreadDone[p.UID]; ok {
			items = append(items, kit.MenuItem{
				ID:    "done:jump:" + p.UID,
				Label: lbl,
				Icon:  "✓",
				Data:  menuTargetData{paneUID: p.UID},
			})
		}
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "done:clear_all", Label: "Confirm all", Icon: "✓"},
	)
	m.contextMenu.Open("Completed", anchorX, anchorY, upward, items)
	m.overlay = overlayMenu
	return nil
}

func isAgentOrExternalAgentPane(p appport.PaneInfo) bool {
	return strings.EqualFold(p.Kind, "agent") || strings.TrimSpace(p.ExternalAgent) != ""
}
