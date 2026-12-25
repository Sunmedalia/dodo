package app

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

const defaultResizeStep = 0.05

var cyclePresets = []string{"main-left", "even-h", "even-v", "grid"}

// ShortcutEntry describes one tmux-style Ctrl+B keybinding for the help modal.
type ShortcutEntry struct {
	Group string
	Key   string
	Label string
}

// KeybindingTable returns the curated list of Ctrl+B prefix shortcuts displayed
// in the interactive Keybinding Cheat-Sheet modal.
func KeybindingTable() []ShortcutEntry {
	return []ShortcutEntry{
		{Group: "Splits & Panes", Key: "^B % / v", Label: "Split right (terminal)"},
		{Group: "Splits & Panes", Key: "^B V", Label: "Split right (agent)"},
		{Group: "Splits & Panes", Key: "^B \" / s", Label: "Split down (terminal)"},
		{Group: "Splits & Panes", Key: "^B S", Label: "Split down (agent)"},
		{Group: "Splits & Panes", Key: "^B z", Label: "Toggle zoom active pane"},
		{Group: "Splits & Panes", Key: "^B x", Label: "Close active pane"},
		{Group: "Splits & Panes", Key: "^B { / }", Label: "Swap pane prev / next"},
		{Group: "Splits & Panes", Key: "^B Space", Label: "Cycle BSP layout preset"},
		{Group: "Splits & Panes", Key: "^B =", Label: "Balance split ratios"},
		{Group: "Navigation", Key: "^B h/j/k/l", Label: "Focus pane Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B Arrows", Label: "Focus pane in direction"},
		{Group: "Navigation", Key: "^B H/J/K/L", Label: "Resize split Left/Down/Up/Right"},
		{Group: "Navigation", Key: "^B o / ;", Label: "Next pane / Last focused pane"},
		{Group: "Navigation", Key: "^B a / t / f / g", Label: "Focus or split Agent/Term/Files/Diff"},
		{Group: "Navigation", Key: "^B T", Label: "New terminal sub-tab"},
		{Group: "Tabs & Workspaces", Key: "^B c", Label: "New tab (kind picker)"},
		{Group: "Tabs & Workspaces", Key: "^B n / p", Label: "Next / Previous tab"},
		{Group: "Tabs & Workspaces", Key: "^B 1..9", Label: "Jump to tab 1..9"},
		{Group: "Tabs & Workspaces", Key: "^B , / &", Label: "Rename / Close active tab"},
		{Group: "Tabs & Workspaces", Key: "^B w / W", Label: "Switch / New workspace"},
		{Group: "Workbench & Modes", Key: "^B e / 0", Label: "Toggle / Focus sidebar"},
		{Group: "Workbench & Modes", Key: "^B u", Label: "Toggle floating popup"},
		{Group: "Workbench & Modes", Key: "^B [ / / / y", Label: "Copy mode / Search / Quick hints"},
		{Group: "Workbench & Modes", Key: "^B : / ^K", Label: "Command Palette"},
		{Group: "Workbench & Modes", Key: "^B ?", Label: "Keybinding help"},
		{Group: "Workbench & Modes", Key: "^B m", Label: "Cycle theme (dark/light/hc/auto)"},
		{Group: "Workbench & Modes", Key: "^B ^B", Label: "Send literal Ctrl+B to pane"},
		{Group: "Workbench & Modes", Key: "^B Esc", Label: "Cancel prefix mode"},
		{Group: "Workbench & Modes", Key: "^B d / Q", Label: "Detach / Quit & Shutdown modal"},
	}
}

func isCtrlBKey(ev *tcell.EventKey) bool {
	if ev == nil {
		return false
	}
	if ev.Key() == tcell.KeyCtrlB && ev.Modifiers()&tcell.ModAlt == 0 {
		return true
	}
	return kit.NormalizeKey(ev) == "ctrl+b"
}

func prefixKeyName(ev *tcell.EventKey) string {
	name := kit.NormalizeKey(ev)
	if strings.HasPrefix(name, "shift+") && len(name) == 7 {
		ch := name[6]
		if ch >= 'a' && ch <= 'z' {
			return strings.ToUpper(string(ch))
		}
	}
	return name
}

func (m *WorkbenchModel) handleKey(msg runtime.KeyMsg) runtime.Cmd {
	if msg.EventKey == nil {
		return nil
	}
	if m.isDragActive() && kit.NormalizeKey(msg.EventKey) == "escape" {
		m.primaryDown = false
		return m.finishActiveDrags()
	}
	// Active modal overlays always intercept keys first.
	if m.overlay != overlayNone {
		m.prefixArmed = false
		return m.handleOverlayKey(msg.EventKey)
	}

	// Prefix mode armed: consume the very next keypress as a workbench command.
	if m.prefixArmed {
		m.prefixArmed = false
		return m.handlePrefixKey(msg.EventKey)
	}

	// Ctrl+B arms tmux-style prefix mode without leaking to panes.
	if isCtrlBKey(msg.EventKey) {
		m.prefixArmed = true
		return nil
	}

	// Keyboard sidebar navigation when sidebar holds focus (^B 0).
	if m.sidebarFocused {
		return m.handleSidebarKey(msg.EventKey)
	}

	// Dismiss visible floating popup with Esc only when focused floating pane
	// does not capture raw keys.
	if kit.NormalizeKey(msg.EventKey) == "escape" && m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			if pm := m.ensurePane(*fp); pm != nil && !pm.AcceptsRawKeys() {
				return m.togglePopup()
			}
		}
	}

	// All other keys pass directly through to the focused pane (whether
	// AcceptsRawKeys() is true or false), eliminating workbench key collisions.
	return m.forwardToFocusedPane(msg)
}

func (m *WorkbenchModel) handlePaste(msg runtime.PasteMsg) runtime.Cmd {
	if m.overlay != overlayNone {
		return m.handleOverlayPaste(msg.Text)
	}
	m.prefixArmed = false
	return m.forwardToFocusedPane(msg)
}

func (m *WorkbenchModel) handlePrefixKey(ev *tcell.EventKey) runtime.Cmd {
	if isCtrlBKey(ev) {
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "literal_ctrl_b"})
	}
	key := prefixKeyName(ev)
	switch key {
	case "escape":
		return nil
	case "%", "v":
		return m.splitFocused("right", "terminal")
	case "V":
		return m.splitFocused("right", "agent")
	case "\"", "s":
		return m.splitFocused("down", "terminal")
	case "S":
		return m.splitFocused("down", "agent")
	case "h", "left":
		return m.focusDirection(layout.DirLeft)
	case "j", "down":
		return m.focusDirection(layout.DirDown)
	case "k", "up":
		return m.focusDirection(layout.DirUp)
	case "l", "right":
		return m.focusDirection(layout.DirRight)
	case "H":
		return m.resizeFocused(layout.DirLeft)
	case "J":
		return m.resizeFocused(layout.DirDown)
	case "K":
		return m.resizeFocused(layout.DirUp)
	case "L":
		return m.resizeFocused(layout.DirRight)
	case "z":
		return m.toggleZoomFocused()
	case "x":
		return m.closeFocusedPane()
	case "{":
		return m.swapFocusedPane(-1)
	case "}":
		return m.swapFocusedPane(1)
	case "space":
		return m.cycleLayoutPreset()
	case "=":
		return m.balanceLayout()
	case "o":
		return m.focusCyclePane(1)
	case ";":
		return m.focusLastPane()
	case "c":
		m.openNewTabPicker()
		return nil
	case "n":
		return m.switchTabOffset(1)
	case "p":
		return m.switchTabOffset(-1)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.switchTabNumber(int(key[0] - '0'))
	case ",":
		m.openPrompt(promptRenameTab)
		return nil
	case "&":
		return m.closeActiveTab()
	case "w":
		m.openWorkspaceSwitcher()
		return nil
	case "W":
		m.openPrompt(promptNewWorkspace)
		return nil
	case "e":
		m.store.ToggleSidebar()
		if !m.store.SidebarOpen {
			m.sidebarFocused = false
		}
		return m.syncPaneGeometries(false)
	case "0":
		if !m.store.SidebarOpen {
			m.store.ToggleSidebar()
			m.sidebarFocused = true
			return m.syncPaneGeometries(false)
		}
		m.sidebarFocused = !m.sidebarFocused
		return nil
	case "a":
		return m.focusOrSplitKind("agent")
	case "t":
		return m.focusOrSplitKind("terminal")
	case "T":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "new_term_tab"})
	case "f":
		return m.focusOrSplitKind("files")
	case "g":
		return m.focusOrSplitKind("diff")
	case "u":
		return m.togglePopup()
	case "[":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "copy_mode"})
	case "/":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "search"})
	case "y":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "quick_hints"})
	case ":", "ctrl+k", "ctrl+p":
		m.openCommandPalette()
		return nil
	case "?":
		m.openHelpModal()
		return nil
	case "m":
		return m.cycleTheme()
	case "d":
		return runtime.Quit("detach")
	case "Q":
		m.openQuitModal()
		return nil
	default:
		return nil
	}
}

// --- Workbench Action Helpers ---

func (m *WorkbenchModel) activeWorkspaceRef() string {
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return ""
	}
	if ws.Ref != "" {
		return ws.Ref
	}
	if ws.ID > 0 {
		return fmt.Sprintf("w%d", ws.ID)
	}
	return ""
}

func (m *WorkbenchModel) activeTabRef() string {
	tab := m.store.ActiveTab()
	if tab == nil {
		return ""
	}
	if tab.Ref != "" {
		return tab.Ref
	}
	if tab.Index > 0 {
		return fmt.Sprintf("t%d", tab.Index)
	}
	if tab.ID > 0 {
		return fmt.Sprintf("t%d", tab.ID)
	}
	return ""
}

func (m *WorkbenchModel) focusedPaneTarget() string {
	if fp := m.store.FocusedPane(); fp != nil {
		if fp.UID != "" {
			return fp.UID
		}
		if fp.Ref != "" {
			return fp.Ref
		}
	}
	return m.store.FocusedPaneUID
}

func (m *WorkbenchModel) isFloatingPopupFocused() bool {
	ws := m.store.ActiveWorkspace()
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible {
		return false
	}
	return ws.Floating.PaneUID != "" && m.store.FocusedPaneUID == ws.Floating.PaneUID
}

func (m *WorkbenchModel) splitFocused(direction, kind string) runtime.Cmd {
	focus := true
	return store.SplitPaneCmd(m.opts.Client, appport.SplitRequest{
		Target:    m.focusedPaneTarget(),
		Direction: direction,
		Kind:      kind,
		Focus:     &focus,
	})
}

func (m *WorkbenchModel) focusDirection(dir layout.NavDir) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	if fp := m.store.FocusedPane(); fp != nil {
		m.splitView.FocusedPaneID = fp.PaneID
	}
	leaves := m.splitView.LastLayout().Leaves
	if len(leaves) == 0 {
		bounds := m.mainRect
		if bounds.W <= 0 || bounds.H <= 0 {
			w, h := max(80, m.width), max(24, m.height)
			bounds = layout.Rect{X: 0, Y: 0, W: w, H: h}
		}
		leaves = m.splitView.Compute(bounds).Leaves
	}
	nextID, ok := navigateLeavesDeterministic(leaves, m.splitView.FocusedPaneID, dir)
	if !ok || nextID <= 0 {
		return nil
	}
	return m.focusPaneByID(nextID)
}

// navigateLeavesDeterministic matches layout.NavigateRects geometry while
// breaking exact score ties deterministically (top-most, left-most, then paneID)
// so Go map iteration order never causes nondeterministic focus jumps.
func navigateLeavesDeterministic(rects map[int]layout.Rect, activeID int, dir layout.NavDir) (int, bool) {
	cur, ok := rects[activeID]
	if !ok {
		return 0, false
	}
	ids := make([]int, 0, len(rects))
	for id := range rects {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		ri, rj := rects[ids[i]], rects[ids[j]]
		if ri.Y != rj.Y {
			return ri.Y < rj.Y
		}
		if ri.X != rj.X {
			return ri.X < rj.X
		}
		return ids[i] < ids[j]
	})

	curCX := cur.X + cur.W/2
	curCY := cur.Y + cur.H/2
	bestID := 0
	bestScore := math.MaxFloat64
	for _, id := range ids {
		r := rects[id]
		if id == activeID || r.W <= 0 || r.H <= 0 {
			continue
		}
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		var primary, secondary int
		switch dir {
		case layout.DirLeft:
			if r.X+r.W > cur.X+1 {
				continue
			}
			primary = cur.X - (r.X + r.W)
			secondary = absInt(cy - curCY)
		case layout.DirRight:
			if r.X < cur.X+cur.W-1 {
				continue
			}
			primary = r.X - (cur.X + cur.W)
			secondary = absInt(cy - curCY)
		case layout.DirUp:
			if r.Y+r.H > cur.Y+1 {
				continue
			}
			primary = cur.Y - (r.Y + r.H)
			secondary = absInt(cx - curCX)
		case layout.DirDown:
			if r.Y < cur.Y+cur.H-1 {
				continue
			}
			primary = r.Y - (cur.Y + cur.H)
			secondary = absInt(cx - curCX)
		}
		if primary < 0 {
			primary = 0
		}
		score := float64(primary)*10 + float64(secondary)
		if score < bestScore {
			bestScore = score
			bestID = id
		}
	}
	return bestID, bestID != 0
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m *WorkbenchModel) focusPaneByID(paneID int) runtime.Cmd {
	p := m.store.PaneByID(paneID)
	if p == nil || p.UID == "" {
		return nil
	}
	return m.focusPaneByUID(p.UID)
}

func (m *WorkbenchModel) focusPaneByUID(uid string) runtime.Cmd {
	if uid == "" || uid == m.store.FocusedPaneUID {
		return nil
	}
	if !m.store.FocusPane(uid) {
		return nil
	}
	if p := m.store.PaneByUID(uid); p != nil {
		m.splitView.FocusedPaneID = p.PaneID
	}
	if m.opts.Client.Layout != nil {
		return store.FocusPaneCmd(m.opts.Client, uid)
	}
	return nil
}

func (m *WorkbenchModel) focusCyclePane(delta int) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	ids := m.splitView.Root.LeafIDs()
	if len(ids) < 2 {
		return nil
	}
	curID := 0
	if fp := m.store.FocusedPane(); fp != nil {
		curID = fp.PaneID
	}
	idx := 0
	for i, id := range ids {
		if id == curID {
			idx = i
			break
		}
	}
	nextID := ids[(idx+delta+len(ids))%len(ids)]
	return m.focusPaneByID(nextID)
}

func (m *WorkbenchModel) focusLastPane() runtime.Cmd {
	if m.store.LastFocusedPaneUID == "" {
		return nil
	}
	return m.focusPaneByUID(m.store.LastFocusedPaneUID)
}

func (m *WorkbenchModel) resizeFocused(dir layout.NavDir) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if fp := m.store.FocusedPane(); fp != nil {
		m.splitView.FocusedPaneID = fp.PaneID
	}
	m.splitView.ResizeFocused(dir, defaultResizeStep)
	return store.ResizePaneCmd(m.opts.Client, appport.ResizePaneRequest{
		Target:    m.focusedPaneTarget(),
		Direction: navDirName(dir),
		Step:      defaultResizeStep,
	})
}

func navDirName(dir layout.NavDir) string {
	switch dir {
	case layout.DirLeft:
		return "left"
	case layout.DirRight:
		return "right"
	case layout.DirUp:
		return "up"
	case layout.DirDown:
		return "down"
	default:
		return "right"
	}
}

func (m *WorkbenchModel) toggleZoomFocused() runtime.Cmd {
	return m.toggleZoomPane(m.focusedPaneTarget())
}

func (m *WorkbenchModel) toggleZoomPane(uid string) runtime.Cmd {
	if uid == "" {
		return nil
	}
	currentlyZoomed := m.store.EffectiveZoomPaneUID() == uid
	mode := "on"
	if currentlyZoomed {
		mode = "off"
		m.store.SetLocalZoom("")
		m.clearActiveTabServerZoom()
	} else {
		m.store.SetLocalZoom(uid)
	}
	geoCmd := m.syncPaneGeometries(false)
	if m.opts.Client.Layout != nil {
		return runtime.Batch(geoCmd, store.ZoomPaneCmd(m.opts.Client, uid, mode))
	}
	if currentlyZoomed {
		return runtime.Batch(geoCmd, m.pushToast(kit.ToastInfo, "Zoom", "Pane unzoomed"))
	}
	return runtime.Batch(geoCmd, m.pushToast(kit.ToastInfo, "Zoom", "Pane zoomed"))
}

func (m *WorkbenchModel) closeFocusedPane() runtime.Cmd {
	target := m.focusedPaneTarget()
	if target == "" {
		return nil
	}
	return store.ClosePaneCmd(m.opts.Client, target)
}

func (m *WorkbenchModel) swapFocusedPane(delta int) runtime.Cmd {
	m.ensureSplitTreeFresh()
	if m.splitView.Root == nil {
		return nil
	}
	ids := m.splitView.Root.LeafIDs()
	if len(ids) < 2 {
		return nil
	}
	fp := m.store.FocusedPane()
	if fp == nil {
		return nil
	}
	idx := -1
	for i, id := range ids {
		if id == fp.PaneID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	dstID := ids[(idx+delta+len(ids))%len(ids)]
	dst := m.store.PaneByID(dstID)
	if dst == nil || dst.UID == "" {
		return nil
	}
	return store.SwapPaneCmd(m.opts.Client, fp.UID, dst.UID)
}

func (m *WorkbenchModel) cycleLayoutPreset() runtime.Cmd {
	preset := cyclePresets[m.presetIndex%len(cyclePresets)]
	m.presetIndex = (m.presetIndex + 1) % len(cyclePresets)
	return store.ApplyPresetCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef(), preset)
}

func (m *WorkbenchModel) applyPreset(preset string) runtime.Cmd {
	return store.ApplyPresetCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef(), preset)
}

func (m *WorkbenchModel) balanceLayout() runtime.Cmd {
	target := m.activeTabRef()
	if ws := m.activeWorkspaceRef(); ws != "" && target != "" {
		target = ws + ":" + target
	} else if ws != "" {
		target = ws
	}
	return store.BalanceLayoutCmd(m.opts.Client, target)
}

func (m *WorkbenchModel) switchTabOffset(delta int) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	if ws == nil || len(ws.Tabs) < 2 {
		return nil
	}
	curTab := m.store.ActiveTab()
	idx := 0
	if curTab != nil {
		for i, t := range ws.Tabs {
			if t.ID == curTab.ID {
				idx = i
				break
			}
		}
	}
	next := ws.Tabs[(idx+delta+len(ws.Tabs))%len(ws.Tabs)]
	return m.switchToTab(ws, next)
}

func (m *WorkbenchModel) switchTabNumber(oneBased int) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	if ws == nil || oneBased < 1 || oneBased > len(ws.Tabs) {
		return nil
	}
	return m.switchToTab(ws, ws.Tabs[oneBased-1])
}

func (m *WorkbenchModel) switchToTab(ws *appport.WorkspaceInfo, tab appport.TabInfo) runtime.Cmd {
	if ws == nil {
		return nil
	}
	m.store.FocusTab(tab.ID)
	m.syncSplitTreeFromStore()
	if m.opts.Client.Layout == nil {
		return nil
	}
	wsRef := ws.Ref
	if wsRef == "" && ws.ID > 0 {
		wsRef = fmt.Sprintf("w%d", ws.ID)
	}
	tabRef := tab.Ref
	if tabRef == "" {
		if tab.Index > 0 {
			tabRef = fmt.Sprintf("t%d", tab.Index)
		} else {
			tabRef = fmt.Sprintf("t%d", tab.ID)
		}
	}
	return store.SwitchTabCmd(m.opts.Client, wsRef, tabRef)
}

func (m *WorkbenchModel) closeActiveTab() runtime.Cmd {
	wsRef := m.activeWorkspaceRef()
	tabRef := m.activeTabRef()
	if tabRef == "" {
		return nil
	}
	return store.CloseTabCmd(m.opts.Client, wsRef, tabRef, false)
}

func (m *WorkbenchModel) switchToWorkspace(ws appport.WorkspaceInfo) runtime.Cmd {
	m.store.FocusWorkspace(ws.ID)
	m.syncSplitTreeFromStore()
	if m.opts.Client.Layout == nil {
		return nil
	}
	ref := ws.Ref
	if ref == "" && ws.ID > 0 {
		ref = fmt.Sprintf("w%d", ws.ID)
	}
	return store.SwitchWorkspaceCmd(m.opts.Client, ref)
}

func (m *WorkbenchModel) focusOrSplitKind(kind string) runtime.Cmd {
	want := canonicalKind(kind)
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == want {
			return m.focusPaneByUID(p.UID)
		}
	}
	return m.splitFocused("right", want)
}

func canonicalKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "review", "diff":
		return "diff"
	case "term", "terminal", "shell":
		return "terminal"
	case "file", "files", "code":
		return "files"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func (m *WorkbenchModel) togglePopup() runtime.Cmd {
	return store.TogglePopupCmd(m.opts.Client, appport.PopupRequest{
		Workspace: m.activeWorkspaceRef(),
		Toggle:    true,
		WidthPct:  84,
		HeightPct: 78,
	})
}

func (m *WorkbenchModel) closePopup() runtime.Cmd {
	return store.ClosePopupCmd(m.opts.Client, m.activeWorkspaceRef())
}

func (m *WorkbenchModel) toggleSyncInput() runtime.Cmd {
	return store.ToggleSyncInputCmd(m.opts.Client, m.activeWorkspaceRef(), m.activeTabRef())
}
