package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type ModalItem struct {
	Label  string
	Detail string
	Badge  string
	Action func()
}

// Modal is the single unified overlay widget powering Command Palette, Quick Open,
// New Workspace/Worktree, Agent/Model/Theme pickers, and API Key setup.
type Modal struct {
	Title       string
	Placeholder string
	Hint        string
	Input       string
	Secret      bool
	Filterable  bool
	Items       []ModalItem
	Visible     []ModalItem
	Selected    int
	OnSubmit    func(input string)

	// Confirm modals accept y/n shortcuts in addition to Enter/Esc.
	Confirm bool

	// BodyLines renders optional multi-line read-only details above Items
	// (used by confirmation dialogs and operation summaries).
	BodyLines []string

	// Dropdown renders as a compact anchored menu at Anchor instead of a centered dialog.
	Dropdown bool
	Anchor   *core.Rect
	NoBack   bool

	rect        core.Rect
	mouseSelect bool
	itemRect    core.Rect
	firstItem   int
}

func (m *Modal) refilter() {
	if !m.Filterable {
		m.Visible = m.Items
		return
	}
	q := strings.ToLower(strings.TrimSpace(m.Input))
	if q == "" {
		m.Visible = m.Items
	} else {
		var out []ModalItem
		for _, it := range m.Items {
			hay := strings.ToLower(it.Label + " " + it.Detail + " " + it.Badge)
			if strings.Contains(hay, q) {
				out = append(out, it)
			}
		}
		m.Visible = out
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = max(0, len(m.Visible)-1)
	}
}

func (a *App) openModal(m *Modal) {
	if !a.inModalAction {
		a.modalStack = nil
	}
	m.refilter()
	a.modal = m
}

func (a *App) closeModalOrBack() {
	if n := len(a.modalStack); n > 0 {
		a.modal = a.modalStack[n-1]
		a.modalStack = a.modalStack[:n-1]
		return
	}
	a.modal = nil
}

func (a *App) dismissAllModals() {
	a.modal = nil
	a.modalStack = nil
}

func (a *App) drawModal(screenW, screenH int) {
	m := a.modal
	if m == nil {
		return
	}
	if m.Dropdown && m.Anchor != nil {
		a.drawDropdown(screenW, screenH, m)
		return
	}
	w := min(78, screenW-2, max(36, screenW-8))
	listH := min(14, max(0, len(m.Visible)))
	if len(m.Items) > 0 && listH == 0 {
		listH = 1 // show "No matches"
	}
	showInput := !(len(m.BodyLines) > 0 && !m.Filterable && m.OnSubmit == nil)
	bodyH := 0
	if len(m.BodyLines) > 0 {
		bodyH = min(12, len(m.BodyLines))
	}
	var h int
	if showInput {
		h = 5 + listH
		if bodyH > 0 {
			h += bodyH + 1
		}
	} else {
		h = 4 + bodyH + listH
	}
	if h > screenH-4 {
		h = max(6, screenH-4)
		if !showInput {
			avail := max(2, h-4)
			if listH > avail-1 {
				listH = max(1, avail/2)
			}
			bodyH = max(1, min(len(m.BodyLines), avail-listH))
		} else {
			listH = max(1, h-5)
			bodyH = 0
		}
	}
	x := (screenW - w) / 2
	y := max(1, (screenH-h)/3)
	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}

	a.fill(m.rect, a.styles.Raised)
	escBadge := "Esc"
	if len(a.modalStack) > 0 {
		escBadge = "Esc back"
	}
	inner := a.drawPaneFrame(m.rect, m.Title, escBadge, a.styles.Muted, true, 0)

	curY := inner.Y
	if showInput {
		// Input field row
		inR := core.Rect{X: inner.X + 1, Y: curY, W: max(0, inner.W-2), H: 1}
		a.fill(inR, a.styles.Surface)
		shown := m.Input
		if m.Secret && len(shown) > 0 {
			shown = strings.Repeat("•", len([]rune(shown)))
		}
		if shown == "" {
			a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(m.Placeholder, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
		} else {
			a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(shown, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.FG))
		}
		if a.screen != nil {
			cx := min(inR.X+inR.W-1, inR.X+1+displayWidth(shown))
			a.screen.ShowCursor(cx, inR.Y)
		}
		curY += 2
	}

	if bodyH > 0 {
		bodyW := max(0, inner.W-2)
		for i := 0; i < bodyH; i++ {
			line := m.BodyLines[i]
			if i == bodyH-1 && bodyH < len(m.BodyLines) {
				line = fmt.Sprintf("… (+%d more)", len(m.BodyLines)-bodyH+1)
			}
			st := a.styles.Raised.Foreground(a.palette.FG)
			trim := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trim, "[OK]"):
				st = a.styles.Raised.Foreground(a.palette.Success)
			case strings.HasPrefix(trim, "[FAIL]"), strings.HasPrefix(trim, "!"):
				st = a.styles.Raised.Foreground(a.palette.Warning)
			case strings.HasPrefix(trim, "("), strings.HasPrefix(trim, "Note:"):
				st = a.styles.Raised.Foreground(a.palette.Muted)
			}
			a.put(inner.X+1, curY+i, bodyW, fitLabel(line, bodyW), st)
		}
		curY += bodyH + 1
	}

	// Items list
	listY := curY
	if len(m.Items) > 0 {
		if len(m.Visible) == 0 {
			a.put(inner.X+2, listY, max(0, inner.W-4), "No matching items", a.styles.Muted)
		} else {
			start := 0
			if m.Selected >= listH {
				start = m.Selected - listH + 1
			}
			rows := min(listH, len(m.Visible)-start)
			m.itemRect = core.Rect{X: inner.X + 1, Y: listY, W: max(0, inner.W-2), H: rows}
			m.firstItem = start
			for row := 0; row < rows; row++ {
				idx := start + row
				it := m.Visible[idx]
				rowR := core.Rect{X: m.itemRect.X, Y: listY + row, W: m.itemRect.W, H: 1}
				st := a.styles.Raised
				if idx == m.Selected {
					st = a.styles.Selection.Bold(true)
					a.fill(rowR, st)
				}
				bw := 0
				if it.Badge != "" {
					bw = displayWidth(it.Badge) + 2
					a.put(rowR.X+rowR.W-bw, rowR.Y, bw, " "+it.Badge+" ", st.Foreground(a.palette.Accent))
				}
				avail := max(4, rowR.W-bw-2)
				lbl := it.Label
				if it.Detail != "" {
					lbl += "  ·  " + it.Detail
				}
				a.put(rowR.X+1, rowR.Y, avail, fitLabel(lbl, avail), st)
			}
		}
	}

	// Footer hint
	if m.Hint != "" && inner.H >= 3 {
		a.put(inner.X+1, inner.Y+inner.H-1, max(0, inner.W-2), fitLabel(m.Hint, max(0, inner.W-2)), a.styles.Muted)
	}
}

// drawDropdown renders a compact menu anchored directly below (or above) m.Anchor
// so clicking controls like branch, split, mode, effort, and model stays contextual.
func (a *App) drawDropdown(screenW, screenH int, m *Modal) {
	anchor := *m.Anchor

	maxRowW := displayWidth(m.Title) + 6
	for _, it := range m.Items {
		rw := displayWidth(it.Label)
		if it.Detail != "" {
			rw += 5 + min(30, displayWidth(it.Detail))
		}
		if it.Badge != "" {
			rw += displayWidth(it.Badge) + 3
		}
		if rw > maxRowW {
			maxRowW = rw
		}
	}
	if m.Filterable && m.Placeholder != "" {
		if pw := displayWidth(m.Placeholder) + 4; pw > maxRowW {
			maxRowW = pw
		}
	}
	w := max(16, min(56, screenW-2, maxRowW+4))

	const maxDropdownRows = 12
	spaceBelow := max(0, screenH-1-(anchor.Y+anchor.H))
	spaceAbove := max(0, anchor.Y-1)
	maxSideH := min(screenH-2, max(spaceBelow, spaceAbove))
	maxRowsNoFilter := min(maxDropdownRows, max(1, maxSideH-2))

	filterRows := 0
	if m.Filterable && (m.Input != "" || len(m.Items) > maxRowsNoFilter) {
		filterRows = 1
	}
	visibleCount := len(m.Visible)
	wantRows := max(1, min(maxDropdownRows, visibleCount))
	wantH := wantRows + 2 + filterRows

	openBelow := spaceBelow >= wantH || (spaceAbove < wantH && spaceBelow >= spaceAbove)

	var availH int
	if openBelow {
		availH = max(3+filterRows, spaceBelow)
	} else {
		availH = max(3+filterRows, spaceAbove)
	}
	h := min(wantH, availH)
	if h > screenH-2 {
		h = max(3, screenH-2)
	}
	if h < 4 {
		filterRows = 0
	}
	listH := max(1, h-2-filterRows)

	var y int
	if openBelow {
		y = anchor.Y + anchor.H
		if y+h > screenH-1 {
			y = max(1, screenH-1-h)
		}
	} else {
		y = anchor.Y - h
		if y < 1 {
			y = 1
		}
	}

	x := anchor.X
	if x+w > screenW-1 {
		x = anchor.X + anchor.W - w
	}
	if x+w > screenW {
		x = screenW - w
	}
	if x < 0 {
		x = 0
	}

	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}

	a.fill(m.rect, a.styles.Raised)
	badge := ""
	if visibleCount > listH {
		badge = fmt.Sprintf("%d/%d", m.Selected+1, visibleCount)
	} else if m.Filterable && m.Input == "" && filterRows == 0 {
		badge = "type to filter"
	}
	inner := a.drawPaneFrame(m.rect, m.Title, badge, a.styles.Muted, true, 0)
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	listY := inner.Y
	if filterRows == 1 {
		inR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
		a.fill(inR, a.styles.Surface)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		prefixW := a.put(inR.X+1, inR.Y, max(0, inR.W-2), prefix, a.styles.Surface.Foreground(a.palette.Accent))
		textX := inR.X + 1 + prefixW
		textAvail := max(0, inR.X+inR.W-1-textX)
		if m.Input == "" {
			ph := m.Placeholder
			if ph == "" {
				ph = "Search…"
			}
			a.put(textX, inR.Y, textAvail, fitLabel(ph, textAvail), a.styles.Surface.Foreground(a.palette.Muted))
		} else {
			a.put(textX, inR.Y, textAvail, fitLabel(m.Input, textAvail), a.styles.Surface.Foreground(a.palette.FG))
		}
		if a.screen != nil {
			cx := min(inR.X+inR.W-1, textX+displayWidth(m.Input))
			a.screen.ShowCursor(cx, inR.Y)
		}
		listY++
	}

	if visibleCount == 0 {
		a.put(inner.X+1, listY, max(0, inner.W-2), "No matches", a.styles.Muted)
		return
	}
	start := 0
	if m.Selected >= listH {
		start = m.Selected - listH + 1
	}
	rows := min(listH, visibleCount-start)
	hasSB := visibleCount > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	m.itemRect = core.Rect{X: inner.X, Y: listY, W: contentW, H: rows}
	m.firstItem = start
	sep := "  ·  "
	if a.ascii {
		sep = "  |  "
	}
	for row := 0; row < rows; row++ {
		idx := start + row
		it := m.Visible[idx]
		rowR := core.Rect{X: m.itemRect.X, Y: listY + row, W: m.itemRect.W, H: 1}
		st := a.styles.Raised
		if idx == m.Selected {
			st = a.styles.Selection.Bold(true)
			a.fill(rowR, st)
		}
		bw := 0
		if it.Badge != "" {
			bw = displayWidth(it.Badge) + 2
			badgeSt := st.Foreground(a.palette.Accent)
			if strings.EqualFold(it.Badge, "bypass") || strings.EqualFold(it.Badge, "danger") {
				badgeSt = st.Foreground(a.palette.Warning).Bold(true)
			}
			a.put(rowR.X+rowR.W-bw, rowR.Y, bw, " "+it.Badge+" ", badgeSt)
		}
		avail := max(4, rowR.W-bw-2)
		lbl := it.Label
		lw := displayWidth(lbl)
		if it.Detail != "" && lw+displayWidth(sep)+4 < avail {
			a.put(rowR.X+1, rowR.Y, avail, fitLabel(lbl, avail), st)
			detailX := rowR.X + 1 + lw
			detailAvail := avail - lw
			detailSt := st.Foreground(a.palette.Muted)
			if idx == m.Selected {
				detailSt = st
			}
			a.put(detailX, rowR.Y, detailAvail, fitLabel(sep+it.Detail, detailAvail), detailSt)
		} else {
			a.put(rowR.X+1, rowR.Y, avail, fitLabel(lbl, avail), st)
		}
	}
	if hasSB {
		a.drawScrollbar(inner.X+inner.W-1, listY, listH, visibleCount, start, listH)
	}
}

func (a *App) activateModalItem(idx int) bool {
	prev := a.modal
	if prev == nil || idx < 0 || idx >= len(prev.Visible) || prev.Visible[idx].Action == nil {
		return false
	}
	action := prev.Visible[idx].Action
	a.modal = nil
	a.inModalAction = true
	action()
	a.inModalAction = false
	if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
		a.modalStack = append(a.modalStack, prev)
	} else if a.modal == nil {
		a.modalStack = nil
	}
	return true
}

func (a *App) handleModalKey(e *tcell.EventKey, name string) {
	m := a.modal
	if m == nil {
		return
	}
	if m.Confirm {
		switch name {
		case "y":
			a.activateModalItem(0)
			return
		case "n":
			a.closeModalOrBack()
			return
		}
	}
	switch name {
	case "escape":
		if m.Dropdown && m.Filterable && m.Input != "" {
			m.Input = ""
			m.Selected = 0
			m.refilter()
			return
		}
		a.closeModalOrBack()
	case "up", "ctrl+p":
		if m.Selected > 0 {
			m.Selected--
		}
	case "down", "ctrl+n":
		if m.Selected+1 < len(m.Visible) {
			m.Selected++
		}
	case "enter":
		if m.Confirm {
			a.activateModalItem(m.Selected)
			return
		}
		if a.activateModalItem(m.Selected) {
			return
		}
		if m.OnSubmit != nil {
			prev := m
			inp := m.Input
			cb := m.OnSubmit
			a.modal = nil
			a.inModalAction = true
			cb(inp)
			a.inModalAction = false
			if a.modal != nil && a.modal != prev && !a.modal.NoBack && a.modal.Title != prev.Title {
				a.modalStack = append(a.modalStack, prev)
			} else if a.modal == nil {
				a.modalStack = nil
			}
		}
	case "backspace":
		if len(m.Input) > 0 {
			r := []rune(m.Input)
			m.Input = string(r[:len(r)-1])
			m.Selected = 0
			m.refilter()
		}
	case "ctrl+u":
		if len(m.Input) > 0 {
			m.Input = ""
			m.Selected = 0
			m.refilter()
		}
	default:
		if !m.Filterable && m.OnSubmit == nil && !m.Confirm {
			switch name {
			case "j":
				if m.Selected+1 < len(m.Visible) {
					m.Selected++
				}
				return
			case "k":
				if m.Selected > 0 {
					m.Selected--
				}
				return
			}
		}
		if s := e.Str(); s != "" && !m.Confirm && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			if m.Filterable || m.OnSubmit != nil {
				m.Input += s
				if m.Filterable {
					m.Selected = 0
				}
				m.refilter()
			}
		}
	}
}

// --- Built-in Modals ---

func (a *App) openCommandPalette() {
	items := []ModalItem{
		{Label: "Toggle Terminal", Detail: "Open / focus / hide (kept alive) the terminal pane", Badge: "Alt+T", Action: func() {
			a.togglePane(core.PaneTerminal)
		}},
		{Label: "Toggle Diff Review", Detail: "Open / focus / hide multi-file Agent & Git diff review", Badge: "Alt+D", Action: func() {
			a.togglePane(core.PaneDiff)
		}},
		{Label: "Toggle Files (Read-Only)", Detail: "Open / focus / hide read-only file browser & viewer", Badge: "Alt+F", Action: func() {
			a.togglePane(core.PaneFiles)
		}},
		{Label: "Git: Local Branches…", Detail: "List local branches and switch this workspace's checkout", Action: a.openBranchModal},
		{Label: "Git: Pull Request", Detail: "Show the current branch's PR, checks, reviews and open PRs (gh)", Action: a.openPRView},
		{Label: "Hide Pane", Detail: "Hide the focused pane but keep it running", Action: a.hideActivePane},
		{Label: "Restore Hidden Pane…", Detail: "Bring back a hidden pane of this tab", Action: a.openHiddenPanesModal},
		{Label: "Close Pane", Detail: "Destroy the focused pane (stops its shell / agent)", Badge: "Alt+W", Action: a.closeActivePane},
		{Label: "Quick Open File", Detail: "Fuzzy open a file into Read-Only preview", Badge: "Ctrl+P", Action: func() {
			a.openQuickOpenModal()
		}},
		{Label: "New Tab (Choose Pane…)", Detail: "Open a new tab with Terminal / Files / Diff / Agent / Settings", Badge: "Alt+Shift+N", Action: a.openNewTabPickerModal},
		{Label: "Next Tab", Detail: "Switch to the next tab of this workspace", Badge: "Alt+.", Action: func() { a.cycleWorkspaceTab(1) }},
		{Label: "Previous Tab", Detail: "Switch to the previous tab of this workspace", Badge: "Alt+,", Action: func() { a.cycleWorkspaceTab(-1) }},
		{Label: "Switch Tab…", Detail: "Choose a tab in this workspace", Action: a.openWorkspaceTabsModal},
		{Label: "Rename Tab", Detail: "Name the current tab (empty restores auto name)", Action: a.openRenameTabModal},
		{Label: "Close Tab", Detail: "Close the current tab and all of its panes", Badge: "Alt+Shift+W", Action: a.closeActiveTab},
		{Label: "New Workspace", Detail: "Start an isolated workspace in a shared root or Git worktree", Badge: "Alt+N", Action: func() {
			a.openNewWorkspaceModal()
		}},
		{Label: "Rename Workspace", Detail: "Name the current workspace (empty restores auto name)", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				a.openRenameWorkspaceModal(ws.ID)
			}
		}},
		{Label: "Close Workspace", Detail: "Close the current workspace and all of its tabs", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				a.closeWorkspace(ws.ID)
			}
		}},
		{Label: "New Terminal Session", Detail: "Add a shell session inside the terminal pane", Action: func() {
			a.addTerminalTab()
			a.SyncFocusWithActivePane()
		}},
		{Label: "Settings…", Detail: "Open unified Settings (general, model, mode, safety, ACP agents, hooks, MCP, skills & theme)", Badge: "/settings", Action: a.openConfigPane},
		{Label: "Settings: Agent Hooks (Harnesses)…", Detail: "Detect installed harnesses (Claude/Gemini/Codex/Cursor/OpenCode/Pi/AGY) & manage hooks", Badge: "/hooks", Action: a.openHooksConfigPane},
		{Label: "Open Agent Inbox…", Detail: "Open shared hook alerts & cross-harness messages in a tab", Badge: "Alt+I", Action: a.openInboxPane},
		{Label: "Send Message to Agent Inbox…", Detail: "Post a broadcast or direct @agent message to all harnesses", Badge: "/inbox", Action: a.openSendInboxModal},
		{Label: "Switch Agent", Detail: "Choose built-in dodo or an external ACP Agent (Claude/Codex/Gemini)", Action: func() {
			a.openAgentPickerModal()
		}},
		{Label: "Configure Model / Provider", Detail: "Select dodo LLM provider & model (saved to config.json)", Action: func() {
			a.openModelPickerModal()
		}},
		{Label: "Set Reasoning Effort…", Detail: "Configure off / low / medium / high / max reasoning budget", Badge: "/effort", Action: a.openEffortPickerModal},
		{Label: "Set Thinking Display…", Detail: "stream_collapse / expanded / collapsed / hidden", Badge: "/thinking", Action: a.openThinkingDisplayModal},
		{Label: "Toggle Latest Thinking Block", Detail: "Expand or collapse the most recent thinking chain", Badge: "Ctrl+O", Action: func() {
			if ag := a.activeAgent(); ag != nil {
				ag.ToggleLatestThinking()
			}
		}},
		{Label: "Set Provider API Key", Detail: "Save or clear API key in 0600 .agent-secrets.json", Action: func() {
			a.openAPIKeyModal()
		}},
		{Label: "Resume Saved Session…", Detail: "Continue a previous Native Agent conversation in this workspace", Badge: "/sessions", Action: a.openSessionsModal},
		{Label: "Reload Config", Detail: "Reload config.json & secrets and hot-apply to live sessions", Action: func() {
			a.reloadConfig(true)
		}},
		{Label: "Switch Theme", Detail: "dodo (dark), dodo-paper (light), and 18+ presets", Action: func() {
			a.openThemePickerModal()
		}},
		{Label: "Jump to Pending Permission", Detail: "Focus the agent waiting for approval", Badge: "Alt+P", Action: func() {
			a.jumpToPermission()
		}},
		{Label: "Split Right (Choose Pane…)", Detail: "Split horizontally with Terminal / Files / Diff / Agent / Settings", Badge: "Alt+V", Action: func() {
			a.openSplitPickerModal(core.SplitHorizontal)
		}},
		{Label: "Split Down (Choose Pane…)", Detail: "Split vertically with Terminal / Files / Diff / Agent / Settings", Badge: "Alt+S", Action: func() {
			a.openSplitPickerModal(core.SplitVertical)
		}},
		{Label: "Toggle Pane Zoom", Detail: "Maximize or restore active pane", Badge: "Alt+Z", Action: a.toggleZoom},
		{Label: "Toggle Workspace Sidebar", Detail: "Show or hide the left workspace list", Badge: "Ctrl+B", Action: a.toggleSidebar},
	}
	if ag := a.activeAgent(); ag != nil {
		items = append(items,
			ModalItem{Label: "Agent: Clear Conversation", Detail: "Reset current Agent session", Action: func() {
				if err := ag.Clear(); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Conversation cleared")
			}},
			ModalItem{Label: "Agent: Rewind Last Checkpoint", Detail: "Undo last dodo file edits", Action: func() {
				go func() {
					msg, err := ag.Rewind(context.Background())
					a.Post(func() {
						if err != nil {
							a.Toast(err.Error())
						} else {
							a.Toast(msg)
						}
					})
				}()
			}},
		)
	}
	items = append(items,
		ModalItem{Label: "Layout: Presets (Main-Left / Even-H / Even-V / Grid)", Detail: "Rearrange visible panes with built-in layout presets", Badge: "Ctrl+Space M", Action: func() {
			a.openLayoutPresetsModal()
		}},
		ModalItem{Label: "Layout: Balance Split Ratios", Detail: "Equalize current split ratios without altering topology", Badge: "Ctrl+Space =", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.BalanceLayoutIn(wsID, tabID) {
				a.Toast("Balanced split ratios")
			}
		}},
		ModalItem{Label: "Pane: Swap with Next Pane", Detail: "Swap active pane with next visible pane", Badge: "Ctrl+Space }", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, 1) {
				a.Toast("Swapped pane with next")
			}
		}},
		ModalItem{Label: "Pane: Swap with Previous Pane", Detail: "Swap active pane with previous visible pane", Badge: "Ctrl+Space {", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.SwapActivePaneCycleIn(wsID, tabID, -1) {
				a.Toast("Swapped pane with previous")
			}
		}},
		ModalItem{Label: "Pane: Break Pane to New Tab", Detail: "Move active pane into its own tab (keep-alive)", Badge: "Ctrl+Space !", Action: func() {
			if p := a.currentPane(); p != nil {
				if _, err := a.breakPane(p.ID, ""); err != nil {
					a.Toast(err.Error())
				} else {
					a.SyncFocusWithActivePane()
					a.Toast("Moved pane to new tab")
				}
			}
		}},
		ModalItem{Label: "Pane: Join Pane into Another Tab/Pane…", Detail: "Move active pane into another pane's split", Action: func() {
			a.openJoinPaneModal()
		}},
		ModalItem{Label: "Terminal: Toggle Synchronize Panes (Broadcast)", Detail: "Broadcast keyboard input to all visible terminals in tab", Badge: "Ctrl+Space S", Action: func() {
			wsID, tabID := a.viewScope()
			if a.mgr.ToggleSyncInputIn(wsID, tabID) {
				a.Toast("Synchronize-panes ON")
			} else {
				a.Toast("Synchronize-panes OFF")
			}
		}},
		ModalItem{Label: "Popup: Toggle Floating Scratchpad Terminal", Detail: "Overlay terminal without disturbing BSP splits", Badge: "Alt+Space", Action: func() {
			a.toggleFloatingPopup()
		}},
		ModalItem{Label: "Popup: Run Command in Floating Window…", Detail: "Launch lazygit/htop/command in temporary popup", Action: func() {
			a.openRunPopupPrompt()
		}},
		ModalItem{Label: "Multi-Client: Toggle Window Size Policy", Detail: fmt.Sprintf("Switch smallest / latest (current: %s)", a.cfg.WindowSizePolicy), Action: func() {
			a.toggleWindowSizePolicy()
		}},
		ModalItem{Label: "Multi-Client: Toggle Independent Views (Grouped Session)", Detail: fmt.Sprintf("Switch mirror / independent per-client workspaces (current: %s)", a.cfg.MultiClientMode), Action: func() {
			a.toggleMultiClientMode()
		}},
		ModalItem{Label: "Terminal: Enter Copy Mode", Detail: "Vi scrollback navigation, visual selection & copy", Badge: "Ctrl+Space [", Action: func() {
			a.enterTerminalCopyMode(false, false, false)
		}},
		ModalItem{Label: "Terminal: Search Scrollback (Regex)", Detail: "Regex search across full terminal scrollback", Badge: "Ctrl+Space /", Action: func() {
			a.enterTerminalCopyMode(true, false, false)
		}},
		ModalItem{Label: "Terminal: Quick-Hint URLs & Files", Detail: "Jump to file:line in Files pane or open URL", Badge: "Ctrl+Space u", Action: func() {
			a.enterTerminalCopyMode(false, false, true)
		}},
		ModalItem{Label: "Session: Save Workbench Snapshot", Detail: "Persist workspaces, tabs, hidden panes, CWDs & Agent sessions", Action: func() {
			a.saveSessionSnapshotNow()
		}},
		ModalItem{Label: "Session: Restore Last Snapshot", Detail: "Reconstruct saved workspaces, tabs & Agent sessions", Action: func() {
			a.restoreSessionSnapshotNow()
		}},
	)
	if a.sessionSaver != nil && a.sessionSaver.IsPaused() {
		items = append(items, ModalItem{
			Label:  "Session: Resume Auto-Save (Discard Saved Snapshot)",
			Detail: "Start auto-saving the current workspace instead of keeping the un-restored snapshot",
			Action: func() {
				a.pauseSessionAutoSave = false
				a.sessionSaver.SetPaused(false)
				a.sessionSaver.MarkDirty()
				a.Toast("Session auto-save resumed")
			},
		})
	}
	if a.daemon != nil {
		items = append(items,
			ModalItem{Label: "Detach from Daemon", Detail: "Leave workspaces running in background", Badge: "Ctrl+Q", Action: func() {
				a.detachReq = true
			}},
			ModalItem{Label: "Shutdown Daemon", Detail: "Stop background daemon and all panes", Action: func() {
				a.RequestQuit()
			}},
		)
	} else {
		items = append(items, ModalItem{Label: "Quit dodo", Detail: "Exit workbench", Badge: "Ctrl+Q", Action: func() {
			a.RequestQuit()
		}})
	}

	a.openModal(&Modal{
		Title:       "Command Palette",
		Placeholder: "Type a command…",
		Hint:        "↑/↓ navigate · Enter run · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openWorkspaceTabsModal() {
	a.openWorkspaceTabsPicker(nil)
}

func (a *App) openWorkspaceTabsDropdown(anchor core.Rect) {
	a.openWorkspaceTabsPicker(&anchor)
}

func (a *App) openWorkspaceTabsPicker(anchor *core.Rect) {
	wsID, tabs := a.currentWorkspaceTabs()
	items := make([]ModalItem, 0, len(tabs))
	selected := 0
	for i, tab := range tabs {
		tabID := tab.ID
		label := tab.Label()
		badge := ""
		if tab.Active {
			selected = i
			label = "* " + label
			badge = "active"
		}
		detail := ""
		if tab.Hidden > 0 {
			detail = fmt.Sprintf("%d hidden", tab.Hidden)
		}
		items = append(items, ModalItem{
			Label:  label,
			Detail: detail,
			Badge:  badge,
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
			},
		})
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "Switch Tab"
	if anchorCopy != nil {
		title = "Tabs"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter tabs…",
		Hint:        "Click or Enter to switch · Alt+, / Alt+. cycle · Esc cancels",
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) openRenameTabModal() {
	wsID, tabID := a.viewScope()
	a.openModal(&Modal{
		Title:       "Rename Tab",
		Placeholder: "Tab name (empty = auto)…",
		Hint:        "Enter saves · Esc cancels",
		OnSubmit: func(title string) {
			a.mgr.RenameWorkspaceTabIn(wsID, tabID, title)
		},
	})
}

// openRenameWorkspaceModal renames a workspace; an empty name restores the auto name.
func (a *App) openRenameWorkspaceModal(wsID int) {
	a.openModal(&Modal{
		Title:       "Rename Workspace",
		Placeholder: "Workspace name (empty = branch / folder name)…",
		Hint:        "Enter saves · Esc cancels",
		OnSubmit: func(name string) {
			a.mgr.RenameWorkspace(wsID, name)
		},
	})
}

func (a *App) openHiddenPanesModal() {
	hidden := a.hiddenPanes()
	if len(hidden) == 0 {
		a.Toast("No hidden panes in this tab")
		return
	}
	items := make([]ModalItem, 0, len(hidden))
	for i := len(hidden) - 1; i >= 0; i-- {
		h := hidden[i]
		items = append(items, ModalItem{
			Label:  paneKindLabel(h.Kind),
			Detail: fmt.Sprintf("pane %%%d · kept alive", h.PaneID),
			Action: func() {
				a.restorePane(h.PaneID)
				a.SyncFocusWithActivePane()
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Restore Hidden Pane",
		Placeholder: "Filter…",
		Hint:        "Enter restores to its previous slot · Esc cancels",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

// openConfirmModal asks before a destructive action. Extra items offer alternative actions.
func (a *App) openConfirmModal(title, detail, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Detail: detail, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
		Title:       title,
		Placeholder: detail,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		mouseSelect: true,
	})
}

// openConfirmDetailsModal asks before a destructive action while showing a
// multi-line breakdown of the affected files/items above the confirm buttons.
func (a *App) openConfirmDetailsModal(title string, bodyLines []string, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
		Title:       title,
		BodyLines:   bodyLines,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

// openInfoModal displays a multi-line operation summary or diagnostic report
// that can be dismissed with Enter, Esc, y, or n.
func (a *App) openInfoModal(title string, bodyLines []string) {
	a.openModal(&Modal{
		Title:     title,
		BodyLines: bodyLines,
		Hint:      "Enter / Esc close",
		Items: []ModalItem{
			{Label: "OK", Badge: "Enter", Action: func() {}},
		},
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

func paneKindLabel(kind core.PaneKind) string {
	switch kind {
	case core.PaneAgent:
		return "Agent"
	case core.PaneTerminal:
		return "Terminal"
	case core.PaneDiff:
		return "Diff Review"
	case core.PaneFiles:
		return "Files"
	case core.PaneConfig:
		return "Settings"
	case core.PaneInbox:
		return "Inbox"
	}
	return string(kind)
}

func (a *App) openQuickOpenModal() {
	ws := a.currentWorkspace()
	if ws == nil || ws.Files == nil {
		return
	}
	files := ws.Files.AllFiles()
	items := make([]ModalItem, 0, len(files))
	for _, rel := range files {
		r := rel
		items = append(items, ModalItem{
			Label: r,
			Action: func() {
				fp := a.focusKind(core.PaneFiles)
				if fp == nil {
					return
				}
				fc := paneFilesCtrl(ws, fp)
				_ = fc.OpenFile(context.Background(), r)
				fv := a.filesView(fp.ID)
				fv.focusTree = false
				fv.codeLine = 0
				fv.codeScroll = 0
				fv.selAnchor = -1
				a.focus = FocusFiles
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Quick Open File (Read-Only)",
		Placeholder: "Filter workspace files…",
		Hint:        "Enter opens file in Read-Only preview · Esc cancels",
		Filterable:  true,
		Items:       items,
	})
}

func (a *App) paneTypePickerItems(onPick func(core.PaneKind)) []ModalItem {
	choices := []struct {
		label string
		kind  core.PaneKind
	}{
		{"Terminal", core.PaneTerminal},
		{"Files", core.PaneFiles},
		{"Diff", core.PaneDiff},
		{"Agent", core.PaneAgent},
		{"Settings", core.PaneConfig},
		{"Inbox", core.PaneInbox},
	}
	items := make([]ModalItem, 0, len(choices))
	for _, ch := range choices {
		kind := ch.kind
		items = append(items, ModalItem{
			Label: ch.label,
			Action: func() {
				onPick(kind)
			},
		})
	}
	return items
}

func (a *App) openNewTabPickerModal() {
	a.openNewTabPicker(nil)
}

func (a *App) openNewTabDropdown(anchor core.Rect) {
	a.openNewTabPicker(&anchor)
}

func (a *App) openNewTabPicker(anchor *core.Rect) {
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "New Tab"
	if anchorCopy == nil {
		title = "New Tab — Choose Pane Type"
	}
	items := a.paneTypePickerItems(func(kind core.PaneKind) {
		a.newWorkspaceTabWithKind(kind)
	})
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to open tab · Esc cancels",
		Filterable:  anchorCopy == nil,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openSplitPickerModal(axis core.SplitAxis) {
	a.openSplitPicker(axis, nil)
}

func (a *App) openSplitDropdown(axis core.SplitAxis, anchor core.Rect) {
	a.openSplitPicker(axis, &anchor)
}

func (a *App) openSplitPicker(axis core.SplitAxis, anchor *core.Rect) {
	dirLbl := "Right"
	if axis == core.SplitVertical {
		dirLbl = "Down"
	}
	title := "Split " + dirLbl
	if anchor == nil {
		title = "Split " + dirLbl + " — Choose Pane Type"
	}
	items := a.paneTypePickerItems(func(kind core.PaneKind) {
		wsID, tabID := a.viewScope()
		p, _ := a.mgr.SplitActiveIn(wsID, tabID, axis, kind)
		a.initConfigPane(p)
		a.SyncFocusWithActivePane()
	})
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to split · Esc cancels",
		Filterable:  anchor == nil,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openNewWorkspaceModal() {
	a.openModal(&Modal{
		Title:       "New Workspace",
		Placeholder: "Choose isolation mode…",
		Hint:        "Git Worktree isolates branch, files, terminal cwd & diff review",
		Filterable:  true,
		Items: []ModalItem{
			{
				Label:  "New Git Worktree Workspace",
				Detail: "Create an isolated branch & directory under .worktrees/",
				Badge:  "Recommended",
				Action: func() {
					a.openModal(&Modal{
						Title:       "Create Git Worktree",
						Placeholder: "Branch / workspace name (e.g. fix-auth)…",
						Hint:        "Enter creates worktree & opens Agent · Esc cancels",
						OnSubmit: func(name string) {
							name = strings.TrimSpace(name)
							if name == "" {
								return
							}
							go func() {
								ws, _, err := a.mgr.CreateWorktreeWorkspace(context.Background(), name, "", core.PaneAgent)
								a.Post(func() {
									if err != nil {
										a.Toast("Worktree error: " + err.Error())
										return
									}
									a.SyncFocusWithActivePane()
									a.Toast("Created worktree: " + ws.Branch)
								})
							}()
						},
					})
				},
			},
			{
				Label:  "New Shared Workspace",
				Detail: "Share the current repository root with a fresh Agent & Terminal",
				Action: func() {
					ws, _ := a.mgr.CreateSharedWorkspace("", core.PaneAgent)
					a.SyncFocusWithActivePane()
					a.Toast("Created workspace: " + ws.DisplayTitle())
				},
			},
		},
	})
}

func (a *App) openAgentPickerModal() {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil || ws.PrimaryAgent() == nil {
		return
	}
	ag := ws.PrimaryAgent()
	if p := vs.ActivePane; p != nil && p.Agent != nil {
		ag = p.Agent
	}
	items := []ModalItem{
		{
			Label:  config.NativeAgentID,
			Detail: "Built-in Go Agent (Anthropic / OpenAI / Gemini / DeepSeek / Ollama)",
			Badge:  "Built-in",
			Action: func() {
				if err := ag.SwitchAgent(config.NativeAgentID); err != nil {
					a.Toast(err.Error())
				}
			},
		},
	}
	for _, id := range config.SortedAgentIDs(a.cfg.Agents) {
		ac := a.cfg.Agents[id]
		if ac.Disabled {
			continue
		}
		aid := id
		name := ac.Name
		if name == "" {
			name = id
		}
		items = append(items, ModalItem{
			Label:  name,
			Detail: ac.Command,
			Badge:  "ACP",
			Action: func() {
				if err := ag.SwitchAgent(aid); err != nil {
					a.Toast(err.Error())
				}
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Switch Agent",
		Placeholder: "Filter agents…",
		Hint:        "Enter switches the active agent of this workspace",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openModelPickerModal() {
	a.openModelPickerWithRemote("", nil, nil)
}

func (a *App) openModelDropdown(anchor core.Rect) {
	a.openModelPickerWithRemote("", nil, &anchor)
}

func (a *App) openModelPickerWithRemote(remotePID string, remote []llm.RemoteModel, anchor *core.Rect) {
	ag := a.activeAgent()
	if ag == nil {
		return
	}
	snap := ag.Snapshot()
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var items []ModalItem
	selected := 0
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		models := append([]config.ModelConfig(nil), pc.Models...)
		include := func(id string, ctxWin int) {
			if id == "" {
				return
			}
			for _, m := range models {
				if strings.EqualFold(m.ID, id) {
					return
				}
			}
			models = append(models, config.ModelConfig{ID: id, ContextWindow: ctxWin})
		}
		include(pc.DefaultModel, 0)
		if snap.ProviderID == pid {
			include(snap.Model, 0)
		}
		for _, catID := range catalogModelsForProvider(pid, pc.Kind) {
			include(catID, 0)
		}
		if pid == remotePID {
			for _, rm := range remote {
				include(rm.ID, rm.ContextWindow)
			}
		}
		_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
		badge := "no key"
		if keySrc != "" {
			badge = "ready"
		}
		if pid == "ollama" && keySrc == "" {
			badge = "local"
		}
		for _, mod := range models {
			pID, mID := pid, mod.ID
			if mID == "" {
				continue
			}
			label := pID + " / " + mID
			if pID == snap.ProviderID && mID == snap.Model {
				label = "* " + label
				selected = len(items)
			}
			detail := pc.EffectiveName(pID)
			win := mod.ContextWindow
			if win == 0 {
				win = llm.KnownContextWindow(mID, pc, a.cfg.NativeAgent.ContextWindow)
			}
			if win > 0 {
				detail = fmt.Sprintf("%dk · %s", win/1000, detail)
			}
			items = append(items, ModalItem{Label: label, Detail: detail,
				Badge: badge,
				Action: func() {
					if err := ag.SetNativeProviderModel(pID, mID); err != nil {
						a.Toast(err.Error())
						return
					}
					_ = a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
						na.DefaultProvider = pID
						na.DefaultModel = mID
						return nil
					})
					a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
				},
			})
		}
	}
	curPID := snap.ProviderID
	if curPID == "" {
		curPID, _, _ = config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	items = append(items,
		ModalItem{
			Label:  "↻ Fetch live models from " + curPID + " API…",
			Detail: "Discover latest models dynamically via /models endpoint",
			Badge:  "Live",
			Action: func() { a.fetchAndOpenModelPicker(curPID, anchorCopy) },
		},
		ModalItem{
			Label:  "+ Enter custom model ID…",
			Detail: "Add and switch to any model ID for " + curPID,
			Badge:  "Custom",
			Action: func() { a.openCustomModelModal(ag, curPID) },
		},
	)
	title := "Select LLM Provider & Model"
	if anchorCopy != nil {
		title = "Model"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Search models…",
		Hint:        "* Current model · Enter selects & saves to config.json",
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
	})
}

func (a *App) openAPIKeyModal() {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var items []ModalItem
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
		badge := "missing"
		if keySrc != "" {
			badge = keySrc
		} else if pID == "ollama" {
			badge = "local"
		}
		items = append(items, ModalItem{
			Label:  pID,
			Detail: pc.EffectiveName(pID),
			Badge:  badge,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Set API Key for " + pID,
					Placeholder: "Paste API key (empty clears saved key)…",
					Hint:        "Saved securely to 0600 .agent-secrets.json & hot-applied · Esc cancels",
					Secret:      true,
					OnSubmit: func(key string) {
						key = strings.TrimSpace(key)
						if a.cfg.FilePath == "" {
							a.cfg.FilePath = config.Path()
						}
						if a.cfg.AgentSecrets == nil {
							a.cfg.AgentSecrets = map[string]string{}
						}
						if key == "" {
							delete(a.cfg.AgentSecrets, pID)
						} else {
							a.cfg.AgentSecrets[pID] = key
						}
						if err := config.SaveAgentSecrets(a.cfg.FilePath, a.cfg.AgentSecrets); err != nil {
							a.Toast("Save key failed: " + err.Error())
							return
						}
						a.mgr.UpdateConfig(a.cfg)
						a.notifyConfigChanged(a.cfg.FilePath)
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
					},
				})
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Configure Provider API Key",
		Placeholder: "Select provider…",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openThemePickerModal() {
	presets := config.ThemePresets()
	items := make([]ModalItem, 0, len(presets))
	for _, pr := range presets {
		name := pr.Theme.Name
		items = append(items, ModalItem{
			Label:  pr.Label,
			Detail: pr.Description,
			Badge:  pr.Tone(),
			Action: func() {
				a.SetTheme(name, true)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Switch Theme",
		Placeholder: "Filter themes…",
		Hint:        "Enter applies & saves theme to config.json",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}
