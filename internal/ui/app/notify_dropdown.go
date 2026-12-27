package app

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

var spinnerGlyphsUnicode = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
var spinnerGlyphsASCII = []string{"-", "\\", "|", "/"}

func (m *WorkbenchModel) spinnerGlyph() string {
	idx := m.attention.spinIdx
	if m.opts.ASCII {
		return spinnerGlyphsASCII[idx%len(spinnerGlyphsASCII)]
	}
	return spinnerGlyphsUnicode[idx%len(spinnerGlyphsUnicode)]
}

func formatRelativeAge(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := now.Sub(at)
	if d < 0 {
		d = 0
	}
	if d < 5*time.Second {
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

func (m *WorkbenchModel) drawTopBarStatusPill(c *render.Canvas, hm *render.HitMap, rect layout.Rect, leftBound, rightX int, id, lbl string, tone kit.BadgeTone, minMargin int) (int, bool) {
	th := m.theme
	w := kit.MeasureButton(lbl)
	if rightX-w < leftBound+minMargin {
		return rightX, false
	}
	rightX -= w
	hovered := m.hoverHitID == id
	fg := kit.ToneColor(tone, th)
	bg := th.Surface0
	if hovered {
		bg = th.Surface2
		fg = th.TextPrimary
	}
	st := tcell.StyleDefault.Foreground(fg).Background(bg)
	if hovered || tone == kit.ToneWarning || tone == kit.ToneInfo || tone == kit.ToneSuccess || tone == kit.ToneError || tone == kit.ToneAccent {
		st = st.Bold(true)
	}
	pill := " " + render.Truncate(lbl, max(1, w-2)) + " "
	c.DrawText(rightX, rect.Y, w, pill, st)
	if hm != nil {
		hm.Add(render.HitTarget{Rect: layout.Rect{X: rightX, Y: rect.Y, W: w, H: 1}, Kind: render.HitStatusPill, ID: id, ZIndex: 11})
	}
	return rightX, true
}

// renderTopBarCollapsedSafetyPills reserves TopBar space ahead of informational
// chips (such as connection or attached-client counts) for active input-mode
// warnings (SYNC / LOCKED) whenever the persistent bottom StatusBar is collapsed.
func (m *WorkbenchModel) renderTopBarCollapsedSafetyPills(c *render.Canvas, hm *render.HitMap, rect layout.Rect, leftBound, rightX int) int {
	if tab := m.store.ActiveTab(); tab != nil && tab.SyncInput {
		if nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, "status:sync_input", m.asciiGlyph("⇄ SYNC", "SYNC"), kit.ToneWarning, 9); ok {
			rightX = nx
		} else if nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, "status:sync_input", "SYNC", kit.ToneWarning, 0); ok {
			rightX = nx
		}
	}
	if m.isTermLockActive() {
		lockLbl := "LOCKED"
		if m.keys != nil && m.keys.lockChord != "" {
			lockLbl = "LOCKED · " + m.keys.lockChord
		}
		if nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, "status:lock", lockLbl, kit.ToneWarning, 9); ok {
			rightX = nx
		} else if nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, "status:lock", "LOCK", kit.ToneWarning, 0); ok {
			rightX = nx
		}
	}
	return rightX
}

// renderTopBarAlertPills renders right-aligned alert-by-exception global pills
// in the TopBar (all hidden when 0 to preserve calm chrome at rest).
func (m *WorkbenchModel) renderTopBarAlertPills(c *render.Canvas, hm *render.HitMap, rect layout.Rect, leftBound, rightX int) int {
	perms, running, done, _ := m.globalLiveCounts()
	recent := m.activeRecentDone()

	drawPill := func(id, lbl string, tone kit.BadgeTone) bool {
		nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, id, lbl, tone, 9)
		if ok {
			rightX = nx
		}
		return ok
	}

	if !m.showStatusBar() && m.themeState.configErr != "" {
		if !drawPill("status:config_err", m.asciiGlyph("⚠ Config error", "! Config error"), kit.ToneError) {
			if nx, ok := m.drawTopBarStatusPill(c, hm, rect, leftBound, rightX, "status:config_err", m.asciiGlyph("⚠ Cfg", "! Cfg"), kit.ToneError, 3); ok {
				rightX = nx
			}
		}
	}

	if m.ops.inboxUnread > 0 {
		drawPill("topbar:inbox", fmt.Sprintf("%s %d", m.asciiGlyph("✉", "@"), m.ops.inboxUnread), kit.ToneInfo)
	}
	if done > 0 {
		drawPill("topbar:done", fmt.Sprintf("%s %d", m.asciiGlyph("✓", "+"), done), kit.ToneSuccess)
	} else if recent != nil {
		drawPill("topbar:recent_done", fmt.Sprintf("%s %s", m.asciiGlyph("✓", "+"), recent.agentName), kit.ToneSuccess)
	}
	if running > 0 {
		drawPill("topbar:working", fmt.Sprintf("%s %d", m.spinnerGlyph(), running), kit.ToneInfo)
	}
	if perms > 0 {
		drawPill("topbar:perms", fmt.Sprintf("%s %d", m.asciiGlyph("⚠", "!"), perms), kit.ToneWarning)
	}
	if !m.showStatusBar() {
		if retLbl := m.paneReturnLabel(); retLbl != "" {
			drawPill("status:return", retLbl, kit.ToneAccent)
		}
	}
	return rightX
}

func (m *WorkbenchModel) workspaceTitleForID(wsID int) string {
	if ws := m.workspaceByID(wsID); ws != nil {
		if strings.TrimSpace(ws.Title) != "" {
			return ws.Title
		}
		return ws.Ref
	}
	return ""
}

func (m *WorkbenchModel) matchingAttentionPanes(kind string) []appport.PaneInfo {
	var out []appport.PaneInfo
	for _, p := range m.store.Snapshot.Panes {
		switch kind {
		case "perms":
			if paneApprovalCount(p) > 0 {
				out = append(out, p)
			}
		case "running":
			if isPaneRunning(p) {
				out = append(out, p)
			}
		case "done":
			if m.unreadDone[p.UID] != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// openAttentionDropdown handles left-click (single match -> direct jump with
// return pill; multi-match -> dropdown) and right-click (forceMenu=true ->
// always open dropdown) for approvals, running agents, and unread completions.
func (m *WorkbenchModel) openAttentionDropdown(kind string, anchorX, anchorY int, upward, forceMenu bool) runtime.Cmd {
	matches := m.matchingAttentionPanes(kind)
	if len(matches) == 0 {
		switch kind {
		case "perms":
			return m.pushToast(kit.ToastInfo, "Approvals", "No pending approvals")
		case "running":
			return m.pushToast(kit.ToastInfo, "Working", "No running agents")
		case "done":
			return m.pushToast(kit.ToastInfo, "Done", "No unread completions")
		}
		return nil
	}
	if !forceMenu && len(matches) == 1 {
		uid := matches[0].UID
		if kind == "done" {
			m.ackListedCompletion(uid, m.now())
		}
		return m.jumpFromNotification(uid)
	}

	now := m.now()
	title := "Agents"
	switch kind {
	case "perms":
		title = "Approvals"
	case "running":
		title = "Working Agents"
	case "done":
		title = "Completed"
	}

	items := make([]kit.MenuItem, 0, len(matches)+2)
	for _, p := range matches {
		lbl := displayPaneTitle(p, m.panes[p.UID])
		if p.Collapsed {
			lbl += " (hidden)"
		}
		wsName := m.workspaceTitleForID(p.WorkspaceID)
		var detParts []string
		if wsName != "" {
			detParts = append(detParts, wsName)
		}
		icon := m.asciiGlyph("●", "*")
		itemID := "agent:jump:" + p.UID
		data := menuTargetData{paneUID: p.UID}
		switch kind {
		case "perms":
			icon = m.asciiGlyph("⚠", "!")
			detParts = append(detParts, fmt.Sprintf("%d pending", paneApprovalCount(p)))
			if p.BlockSummary != "" {
				detParts = append(detParts, p.BlockSummary)
			}
		case "running":
			icon = m.spinnerGlyph()
			if p.BlockSummary != "" {
				detParts = append(detParts, p.BlockSummary)
			} else {
				detParts = append(detParts, "working")
			}
		case "done":
			icon = m.asciiGlyph("✓", "+")
			itemID = "done:jump:" + p.UID
			if meta, ok := m.attention.doneMeta[p.UID]; ok {
				data.listedAt = meta.at
				if age := formatRelativeAge(meta.at, now); age != "" {
					detParts = append(detParts, age)
				}
				if meta.detail != "" {
					detParts = append(detParts, meta.detail)
				}
			}
		}
		items = append(items, kit.MenuItem{
			ID:      itemID,
			Label:   lbl,
			Detail:  strings.Join(detParts, " · "),
			Icon:    icon,
			Checked: p.UID == m.store.FocusedPaneUID,
			Data:    data,
		})
	}
	if kind == "done" {
		items = append(items,
			kit.MenuItem{Divider: true},
			kit.MenuItem{ID: "done:clear_all", Label: "Confirm all", Icon: m.asciiGlyph("✓", "+"), Shortcut: "a"},
		)
	}
	m.contextMenu.Open(title, anchorX, anchorY, upward, items)
	m.overlay = overlayMenu
	return nil
}

// renderZenApprovalPill surfaces a minimal floating approval pill in Zen Mode
// whenever any agent requires approval so critical prompts are never missed.
func (m *WorkbenchModel) renderZenApprovalPill(c *render.Canvas, hm *render.HitMap, bounds layout.Rect) {
	perms, _, _, _ := m.globalLiveCounts()
	if perms <= 0 || bounds.W < 24 || bounds.H < 2 {
		return
	}
	lbl := fmt.Sprintf("%s Approval pending (%d)", m.asciiGlyph("!", "!"), perms)
	w := kit.MeasureButton(lbl)
	if w > bounds.W-2 {
		return
	}
	x := bounds.X + bounds.W - w - 1
	kit.DrawButton(c, hm, x, bounds.Y, w, kit.ButtonSpec{
		ID:      "topbar:perms",
		Label:   lbl,
		Tone:    kit.ToneWarning,
		Active:  true,
		Hovered: m.hoverHitID == "topbar:perms",
		ZIndex:  90,
	}, m.theme)
	if hm != nil {
		hm.Add(render.HitTarget{Rect: layout.Rect{X: x, Y: bounds.Y, W: w, H: 1}, Kind: render.HitStatusPill, ID: "topbar:perms", ZIndex: 91})
	}
}

func (m *WorkbenchModel) handleCompletedMenuExtraKey(ev *tcell.EventKey) bool {
	if m.contextMenu == nil || m.contextMenu.Title != "Completed" || ev == nil {
		return false
	}
	if kit.NormalizeKey(ev) == "a" {
		m.clearAllUnreadDone()
		m.closeOverlay()
		return true
	}
	return false
}

func (m *WorkbenchModel) handleCompletedMenuRightClick(ev *tcell.EventMouse) bool {
	if m.contextMenu == nil || m.contextMenu.Title != "Completed" || ev == nil {
		return false
	}
	secondary := ev.Buttons()&tcell.ButtonSecondary != 0
	justPressed := secondary && !m.attention.secondaryDown
	m.attention.secondaryDown = secondary
	if !justPressed || m.hits == nil {
		return false
	}
	x, y := ev.Position()
	target, ok := m.hits.Hit(x, y)
	if !ok || !strings.HasPrefix(target.ID, m.contextMenu.ID+":item:") {
		return false
	}
	idx := target.Index
	if idx < 0 || idx >= len(m.contextMenu.Items) {
		return false
	}
	it := m.contextMenu.Items[idx]
	if !strings.HasPrefix(it.ID, "done:jump:") {
		return false
	}
	if data, ok := it.Data.(menuTargetData); ok && data.paneUID != "" {
		m.ackListedCompletion(data.paneUID, data.listedAt)
		if len(m.unreadDone) == 0 {
			m.closeOverlay()
		} else {
			_ = m.openAttentionDropdown("done", m.contextMenu.AnchorX, m.contextMenu.AnchorY, m.contextMenu.OpenUpward, true)
		}
		return true
	}
	return false
}

func (m *WorkbenchModel) agentAttentionRankLive(p appport.PaneInfo) int {
	switch {
	case paneApprovalCount(p) > 0:
		return 0
	case isPaneError(p):
		return 1
	case isPaneRunning(p):
		return 2
	case m.unreadDone[p.UID] != "":
		return 3
	default:
		return 4
	}
}

func (m *WorkbenchModel) openTabOverflowMenu(anchorX, anchorY int) {
	ws := m.store.ActiveWorkspace()
	if ws == nil || len(ws.Tabs) == 0 {
		return
	}
	activeTab := m.store.ActiveTab()
	items := make([]kit.MenuItem, 0, len(ws.Tabs))
	for i, tab := range ws.Tabs {
		title := tab.Title
		if title == "" {
			title = fmt.Sprintf("Tab %d", i+1)
		}
		badge, _ := m.tabAttentionBadge(ws.ID, tab.ID)
		items = append(items, kit.MenuItem{
			ID:      fmt.Sprintf("tab:switch:%d", tab.ID),
			Label:   fmt.Sprintf("%d:%s", i+1, title),
			Detail:  badge,
			Checked: activeTab != nil && tab.ID == activeTab.ID,
			Data:    menuTargetData{wsID: ws.ID, tabID: tab.ID},
		})
	}
	m.contextMenu.Open("Tabs", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}
