package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type quitOption struct {
	ID       string
	Key      string
	Label    string
	Detail   string
	Tone     kit.BadgeTone
	Shutdown bool
	Force    bool
}

func (m *WorkbenchModel) initOverlays() {
	m.palette = kit.NewFuzzyPicker("workbench:palette", "Command Palette")
	m.palette.Placeholder = "Search workbench actions…"
	m.palette.SetItems(m.commandPaletteItems())

	m.wsPicker = kit.NewFuzzyPicker("workbench:workspaces", "Switch Workspace")
	m.wsPicker.Placeholder = "Filter workspaces by name, branch, or path…"

	m.newTabPicker = kit.NewFuzzyPicker("workbench:newtab", "New Tab")
	m.newTabPicker.Placeholder = "Choose initial pane kind…"
	m.newTabPicker.SetItems([]kit.PickerItem{
		{ID: "terminal", Title: "Terminal Tab", Category: "TERM", CategoryTone: kit.ToneSuccess, Detail: "Interactive shell pane", Keywords: "shell sh"},
		{ID: "agent", Title: "Agent Tab", Category: "AGENT", CategoryTone: kit.ToneAccent, Detail: "AI coding agent pane", Keywords: "ai chat"},
		{ID: "files", Title: "Files Tab", Category: "FILES", CategoryTone: kit.ToneInfo, Detail: "Workspace file browser & preview", Keywords: "code tree"},
		{ID: "diff", Title: "Diff & Git Review Tab", Category: "DIFF", CategoryTone: kit.ToneWarning, Detail: "Pending reviews, Git changes & history", Keywords: "review git"},
		{ID: "inbox", Title: "Inbox Tab", Category: "INBOX", CategoryTone: kit.ToneInfo, Detail: "Shared multi-agent inbox & notifications", Keywords: "messages handoff"},
		{ID: "group", Title: "Group Chat Tab", Category: "GROUP", CategoryTone: kit.ToneAccent, Detail: "Multi-agent @mention group room", Keywords: "room discuss"},
		{ID: "config", Title: "Settings Tab", Category: "CFG", CategoryTone: kit.ToneNeutral, Detail: "Workbench & agent configuration", Keywords: "config preferences theme"},
	})

	m.helpModal = kit.NewModal("workbench:help", "Keybindings (^B Prefix)")
	m.helpModal.WidthPct = 82
	m.helpModal.HeightPct = 80
	m.helpModal.MaxWidth = 112
	m.helpModal.MaxHeight = 38
	m.helpModal.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Scroll"},
		{Key: "Esc / ?", Label: "Close"},
	}

	m.promptModal = kit.NewModal("workbench:prompt", "Input")
	m.promptModal.WidthPct = 56
	m.promptModal.Height = 7
	m.promptModal.MinHeight = 7
	m.promptModal.MaxHeight = 7
	m.promptModal.FooterHints = []kit.KeyHint{
		{Key: "Enter", Label: "Confirm"},
		{Key: "Esc", Label: "Cancel"},
	}

	m.quitModal = kit.NewModal("workbench:quit", "Quit / Detach Workbench")
	m.quitModal.WidthPct = 58
	m.quitModal.Height = 11
	m.quitModal.MinHeight = 9
	m.quitModal.MaxHeight = 13
	m.quitModal.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Select"},
		{Key: "Enter", Label: "Confirm"},
		{Key: "Esc", Label: "Cancel"},
	}
	m.initWorkbenchModals()
}

func (m *WorkbenchModel) openCommandPalette() {
	m.palette.SetItems(m.commandPaletteItems())
	m.palette.Reset()
	m.prefixArmed = false
	m.overlay = overlayPalette
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) openHelpModal() {
	m.helpScroll = 0
	m.prefixArmed = false
	m.overlay = overlayHelp
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) openWorkspaceSwitcher() {
	m.populateWorkspacePicker()
	m.wsPicker.Reset()
	m.prefixArmed = false
	m.overlay = overlayWorkspaces
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) populateWorkspacePicker() {
	activeWS := m.store.ActiveWorkspace()
	activeID := 0
	if activeWS != nil {
		activeID = activeWS.ID
	}
	items := make([]kit.PickerItem, 0, len(m.store.Snapshot.Workspaces)+1)
	for _, ws := range m.store.Snapshot.Workspaces {
		cat := ws.Ref
		if cat == "" {
			cat = fmt.Sprintf("w%d", ws.ID)
		}
		tone := kit.ToneNeutral
		if ws.ID == activeID {
			tone = kit.ToneAccent
		}
		detail := ws.Branch
		if ws.Root != "" {
			if detail != "" {
				detail += " · " + ws.Root
			} else {
				detail = ws.Root
			}
		}
		items = append(items, kit.PickerItem{
			ID:           fmt.Sprintf("ws:%d", ws.ID),
			Title:        ws.Title,
			Category:     cat,
			CategoryTone: tone,
			Detail:       detail,
			Keywords:     ws.Ref + " " + ws.Branch + " " + ws.Root,
			Data:         ws,
		})
	}
	items = append(items, kit.PickerItem{
		ID:           "new_workspace",
		Title:        "+ New Workspace…",
		Category:     "NEW",
		CategoryTone: kit.ToneSuccess,
		Shortcut:     "^B W",
		Keywords:     "create add",
	})
	m.wsPicker.SetItems(items)
}

func (m *WorkbenchModel) openNewTabPicker() {
	m.openNewTabPickerFor("")
}

func (m *WorkbenchModel) openNewTabPickerFor(wsRef string) {
	m.newTabPicker.Reset()
	m.newTabTargetWSRef = wsRef
	m.prefixArmed = false
	m.overlay = overlayNewTab
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) openPrompt(kind promptActionKind) {
	m.openPromptFor(kind, "", "", "")
}

func (m *WorkbenchModel) openPromptFor(kind promptActionKind, wsRef, tabRef, initialTitle string) {
	m.promptKind = kind
	m.promptTargetWSRef = wsRef
	m.promptTargetTabRef = tabRef
	m.promptInput.Clear()
	switch kind {
	case promptRenameTab:
		m.promptModal.Title = "Rename Tab"
		m.promptLabel = "New tab title:"
		if initialTitle != "" {
			m.promptInput.SetValueSelected(initialTitle)
		} else if tab := m.store.ActiveTab(); tab != nil {
			m.promptInput.SetValueSelected(tab.Title)
		}
	case promptRenameWorkspace:
		m.promptModal.Title = "Rename Workspace"
		m.promptLabel = "New workspace title:"
		if initialTitle != "" {
			m.promptInput.SetValueSelected(initialTitle)
		} else if ws := m.store.ActiveWorkspace(); ws != nil {
			m.promptInput.SetValueSelected(ws.Title)
		}
	case promptRenamePane:
		m.promptModal.Title = "Rename Pane"
		m.promptLabel = "New pane title:"
		if initialTitle != "" {
			m.promptInput.SetValueSelected(initialTitle)
		} else if fp := m.store.FocusedPane(); fp != nil {
			m.promptInput.SetValueSelected(displayPaneTitle(*fp, m.panes[fp.UID]))
		}
	case promptNewWorkspace:
		m.promptModal.Title = "New Workspace"
		m.promptLabel = "Workspace title:"
	case promptNewBranch:
		m.promptModal.Title = "New Git Branch"
		m.promptLabel = "Branch name:"
	}
	m.prefixArmed = false
	m.overlay = overlayPrompt
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) openQuitModal() {
	m.quitSelection = 0
	m.prefixArmed = false
	m.overlay = overlayQuit
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) closeOverlay() {
	m.overlay = overlayNone
	m.promptKind = promptNone
	m.promptTargetWSRef = ""
	m.promptTargetTabRef = ""
	m.promptTargetPaneUID = ""
	m.newTabTargetWSRef = ""
	m.prefixArmed = false
	m.ignoreBackdropUntilRelease = false
}

func (m *WorkbenchModel) quitOptions() []quitOption {
	if m.opts.OnShutdownDaemon == nil {
		return []quitOption{
			{ID: "detach", Key: "d", Label: "Quit Workbench", Detail: "Exit Dodo cleanly", Tone: kit.ToneWarning},
			{ID: "cancel", Key: "c", Label: "Cancel", Detail: "Return to workbench", Tone: kit.ToneNeutral},
		}
	}
	return []quitOption{
		{ID: "detach", Key: "d", Label: "Detach Client", Detail: "Leave background daemon & panes running", Tone: kit.ToneInfo},
		{ID: "shutdown", Key: "s", Label: "Stop Daemon (Graceful)", Detail: "Save session and stop idle daemon", Tone: kit.ToneWarning, Shutdown: true, Force: false},
		{ID: "force", Key: "f", Label: "Force Stop Daemon", Detail: "Terminate active terminals/agents and stop daemon", Tone: kit.ToneError, Shutdown: true, Force: true},
		{ID: "cancel", Key: "c", Label: "Cancel", Detail: "Return to workbench", Tone: kit.ToneNeutral},
	}
}

func (m *WorkbenchModel) handleOverlayKey(ev *tcell.EventKey) runtime.Cmd {
	m.primaryDown = false
	switch m.overlay {
	case overlayPalette:
		act := m.palette.HandleKey(ev)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			return m.executePaletteAction(act.Item.ID)
		}
		return nil

	case overlayWorkspaces:
		act := m.wsPicker.HandleKey(ev)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			if act.Item.ID == "new_workspace" {
				m.openPrompt(promptNewWorkspace)
				return nil
			}
			if ws, ok := act.Item.Data.(appport.WorkspaceInfo); ok {
				return m.switchToWorkspace(ws)
			}
		}
		return nil

	case overlayNewTab:
		act := m.newTabPicker.HandleKey(ev)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			wsRef := m.newTabTargetWSRef
			if wsRef == "" {
				wsRef = m.activeWorkspaceRef()
			}
			m.closeOverlay()
			focus := true
			return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
				Workspace: wsRef,
				Kind:      act.Item.ID,
				Focus:     &focus,
			})
		}
		return nil

	case overlayHelp:
		name := kit.NormalizeKey(ev)
		switch name {
		case "escape", "q", "?":
			m.closeOverlay()
		case "down", "j":
			m.helpScroll++
		case "up", "k":
			if m.helpScroll > 0 {
				m.helpScroll--
			}
		case "pagedown":
			m.helpScroll += 6
		case "pageup":
			m.helpScroll = max(0, m.helpScroll-6)
		}
		return nil

	case overlayPrompt:
		name := kit.NormalizeKey(ev)
		switch name {
		case "escape":
			m.closeOverlay()
			return nil
		case "enter":
			return m.submitPrompt()
		default:
			m.promptInput.HandleKey(ev, name)
			return nil
		}

	case overlayQuit:
		opts := m.quitOptions()
		name := kit.NormalizeKey(ev)
		switch name {
		case "escape", "c":
			m.closeOverlay()
			return nil
		case "up", "k":
			if len(opts) > 0 {
				m.quitSelection = (m.quitSelection - 1 + len(opts)) % len(opts)
			}
		case "down", "j":
			if len(opts) > 0 {
				m.quitSelection = (m.quitSelection + 1) % len(opts)
			}
		case "enter":
			if m.quitSelection >= 0 && m.quitSelection < len(opts) {
				return m.executeQuitOption(opts[m.quitSelection])
			}
		default:
			for _, opt := range opts {
				if opt.Key == name {
					return m.executeQuitOption(opt)
				}
			}
		}

	case overlayMenu:
		act := m.contextMenu.HandleKey(ev)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			return m.executeMenuAction(act.Item)
		}
	default:
		return m.handleWorkbenchOverlayKey(ev)
	}
	return nil
}

func (m *WorkbenchModel) handleOverlayPaste(text string) runtime.Cmd {
	clean := strings.ReplaceAll(strings.ReplaceAll(text, "\r", ""), "\n", " ")
	switch m.overlay {
	case overlayPalette:
		m.palette.Input.Insert(clean)
		m.palette.Refilter()
	case overlayWorkspaces:
		m.wsPicker.Input.Insert(clean)
		m.wsPicker.Refilter()
	case overlayNewTab:
		m.newTabPicker.Input.Insert(clean)
		m.newTabPicker.Refilter()
	case overlayPrompt:
		m.promptInput.Insert(clean)
	default:
		m.handleWorkbenchOverlayPaste(text, clean)
	}
	return nil
}

func (m *WorkbenchModel) handleOverlayMouse(ev *tcell.EventMouse, justPressed bool) runtime.Cmd {
	btns := ev.Buttons()
	primary := btns&tcell.ButtonPrimary != 0
	if !primary {
		m.ignoreBackdropUntilRelease = false
	} else if m.ignoreBackdropUntilRelease || !justPressed {
		// Ignore held-button drag motion over overlays so opening an overlay or
		// transitioning between overlays never self-dismisses or misfires items.
		return nil
	}
	switch m.overlay {
	case overlayPalette:
		act := m.palette.HandleMouse(ev, m.hits)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			return m.executePaletteAction(act.Item.ID)
		}
	case overlayWorkspaces:
		act := m.wsPicker.HandleMouse(ev, m.hits)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			if act.Item.ID == "new_workspace" {
				m.openPrompt(promptNewWorkspace)
				return nil
			}
			if ws, ok := act.Item.Data.(appport.WorkspaceInfo); ok {
				return m.switchToWorkspace(ws)
			}
		}
	case overlayNewTab:
		act := m.newTabPicker.HandleMouse(ev, m.hits)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			wsRef := m.newTabTargetWSRef
			if wsRef == "" {
				wsRef = m.activeWorkspaceRef()
			}
			m.closeOverlay()
			focus := true
			return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
				Workspace: wsRef,
				Kind:      act.Item.ID,
				Focus:     &focus,
			})
		}
	case overlayHelp:
		if m.helpModal.HandleMouse(ev, m.hits) {
			m.closeOverlay()
			return nil
		}
		if btns&tcell.WheelDown != 0 {
			m.helpScroll += 2
		} else if btns&tcell.WheelUp != 0 {
			m.helpScroll = max(0, m.helpScroll-2)
		}
	case overlayPrompt:
		if m.promptModal.HandleMouse(ev, m.hits) {
			m.closeOverlay()
		}
	case overlayQuit:
		if m.quitModal.HandleMouse(ev, m.hits) {
			m.closeOverlay()
			return nil
		}
		if justPressed {
			x, y := ev.Position()
			if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton && strings.HasPrefix(target.ID, "quit:") {
				opts := m.quitOptions()
				if target.Index >= 0 && target.Index < len(opts) {
					m.quitSelection = target.Index
					return m.executeQuitOption(opts[target.Index])
				}
			}
		}
	case overlayMenu:
		act := m.contextMenu.HandleMouse(ev, m.hits)
		if act.Canceled {
			m.closeOverlay()
			return nil
		}
		if act.Confirmed {
			m.closeOverlay()
			return m.executeMenuAction(act.Item)
		}
	default:
		return m.handleWorkbenchOverlayMouse(ev)
	}
	return nil
}

func (m *WorkbenchModel) submitPrompt() runtime.Cmd {
	val := strings.TrimSpace(m.promptInput.Value())
	kind := m.promptKind
	wsRef := m.promptTargetWSRef
	tabRef := m.promptTargetTabRef
	paneUID := m.promptTargetPaneUID
	m.closeOverlay()
	if val == "" {
		return nil
	}
	switch kind {
	case promptRenameTab:
		if wsRef == "" {
			wsRef = m.activeWorkspaceRef()
		}
		if tabRef == "" {
			tabRef = m.activeTabRef()
		}
		return store.RenameTabCmd(m.opts.Client, wsRef, tabRef, val)
	case promptRenameWorkspace:
		if wsRef == "" {
			wsRef = m.activeWorkspaceRef()
		}
		return store.RenameWorkspaceCmd(m.opts.Client, wsRef, val)
	case promptRenamePane:
		if paneUID == "" {
			paneUID = m.focusedPaneTarget()
		}
		return store.RenamePaneCmd(m.opts.Client, paneUID, val)
	case promptNewWorkspace:
		return store.NewWorkspaceCmd(m.opts.Client, val)
	case promptNewBranch:
		return m.createGitBranchCmd(val)
	}
	return nil
}

func (m *WorkbenchModel) executeQuitOption(opt quitOption) runtime.Cmd {
	switch opt.ID {
	case "cancel":
		m.closeOverlay()
		return nil
	case "detach":
		m.closeOverlay()
		return runtime.Quit("detach")
	default:
		if opt.Shutdown && m.opts.OnShutdownDaemon != nil {
			fn := m.opts.OnShutdownDaemon
			force := opt.Force
			m.closeOverlay()
			if !force {
				// Pause our own event subscription so DaemonHost's idle check does not
				// refuse graceful shutdown solely because of this client's own stream.
				m.ops.pauseEventSub = true
			}
			return func(ctx context.Context) runtime.Msg {
				if !force {
					select {
					case <-time.After(60 * time.Millisecond):
					case <-ctx.Done():
						return shutdownResultMsg{Err: ctx.Err()}
					}
				}
				err := fn(ctx, force)
				if !force && err != nil && strings.Contains(err.Error(), "client terminal is currently attached") {
					select {
					case <-time.After(150 * time.Millisecond):
						err = fn(ctx, force)
					case <-ctx.Done():
					}
				}
				return shutdownResultMsg{Err: err}
			}
		}
		m.closeOverlay()
		return runtime.Quit("detach")
	}
}

func (m *WorkbenchModel) renderOverlay(c *render.Canvas, hm *render.HitMap) {
	switch m.overlay {
	case overlayPalette:
		m.palette.RenderModal(c, hm, m.theme)
	case overlayWorkspaces:
		m.wsPicker.RenderModal(c, hm, m.theme)
	case overlayNewTab:
		m.newTabPicker.RenderModal(c, hm, m.theme)
	case overlayHelp:
		m.renderHelpModal(c, hm)
	case overlayPrompt:
		m.renderPromptModal(c, hm)
	case overlayQuit:
		m.renderQuitModal(c, hm)
	case overlayMenu:
		m.contextMenu.Render(c, hm, m.theme)
	default:
		m.renderWorkbenchOverlay(c, hm)
	}
}

func (m *WorkbenchModel) renderHelpModal(c *render.Canvas, hm *render.HitMap) {
	entries := KeybindingTable()
	m.helpModal.Render(c, hm, m.theme, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		lblSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', lblSt)

		// Build a 2-column layout when wide enough, otherwise 1-column list.
		twoCol := rect.W >= 68
		var rows [][]ShortcutEntry
		if twoCol {
			half := (len(entries) + 1) / 2
			for i := 0; i < half; i++ {
				row := []ShortcutEntry{entries[i]}
				if i+half < len(entries) {
					row = append(row, entries[i+half])
				}
				rows = append(rows, row)
			}
		} else {
			for _, e := range entries {
				rows = append(rows, []ShortcutEntry{e})
			}
		}

		maxScroll := max(0, len(rows)-rect.H)
		if m.helpScroll > maxScroll {
			m.helpScroll = maxScroll
		}

		colW := rect.W
		if twoCol {
			colW = (rect.W - 3) / 2
		}
		keySt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		sepSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg)

		for r := 0; r < rect.H && m.helpScroll+r < len(rows); r++ {
			y := rect.Y + r
			pair := rows[m.helpScroll+r]
			drawHelpCell(body, rect.X+1, y, colW-1, pair[0], keySt, lblSt)
			if twoCol {
				divX := rect.X + colW + 1
				body.SetCell(divX, y, '│', sepSt)
				if len(pair) > 1 {
					drawHelpCell(body, divX+2, y, rect.X+rect.W-(divX+2), pair[1], keySt, lblSt)
				}
			}
		}
	})
}

func drawHelpCell(c *render.Canvas, x, y, maxW int, e ShortcutEntry, keySt, lblSt tcell.Style) {
	if maxW <= 0 {
		return
	}
	keyColW := min(17, maxW/2)
	c.DrawTextEllipsis(x, y, keyColW, e.Key, keySt)
	rem := maxW - keyColW - 1
	if rem > 0 {
		c.DrawTextEllipsis(x+keyColW+1, y, rem, e.Label, lblSt)
	}
}

func (m *WorkbenchModel) renderPromptModal(c *render.Canvas, hm *render.HitMap) {
	m.promptModal.Render(c, hm, m.theme, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', fillSt)
		x := rect.X + 1
		w := max(1, rect.W-2)
		lblSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		body.DrawTextEllipsis(x, rect.Y, w, m.promptLabel, lblSt)
		if rect.H < 2 {
			return
		}
		inY := rect.Y + 1
		inSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		if m.promptInput.SelectedAll() {
			inSt = th.SelectionStyle()
		}
		body.Fill(layout.Rect{X: x, Y: inY, W: w, H: 1}, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2))
		val := m.promptInput.Value()
		body.DrawTextEllipsis(x, inY, w, val, inSt)
		cursorCol := render.MeasureWidth(string(m.promptInput.Runes()[:m.promptInput.Cursor()]))
		body.SetIMEAnchor(x+min(cursorCol, max(0, w-1)), inY)
	})
}

func (m *WorkbenchModel) renderQuitModal(c *render.Canvas, hm *render.HitMap) {
	opts := m.quitOptions()
	bodyZ := m.quitModal.BodyZIndex()
	m.quitModal.Render(c, hm, m.theme, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', fillSt)
		for i, opt := range opts {
			y := rect.Y + i
			if y >= rect.Y+rect.H {
				break
			}
			rowRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
			selected := i == m.quitSelection
			rowSt := fillSt
			rowBG := bg
			if selected {
				rowSt = th.SelectionStyle()
				rowBG = th.SurfaceAccent
			}
			body.Fill(rowRect, ' ', rowSt)
			x := rect.X + 1
			if selected {
				body.SetCell(rect.X, y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
			}
			keyLbl := " " + strings.ToUpper(opt.Key) + " "
			keySt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2).Bold(true)
			if opt.Tone == kit.ToneError && selected {
				keySt = tcell.StyleDefault.Foreground(th.Error).Background(th.Surface2).Bold(true)
			}
			bw := body.DrawText(x, y, max(0, rect.X+rect.W-x), keyLbl, keySt)
			x += bw + 1
			if x < rect.X+rect.W {
				lw := body.DrawTextEllipsis(x, y, rect.X+rect.W-x, opt.Label, rowSt)
				x += lw + 2
			}
			if x < rect.X+rect.W && opt.Detail != "" {
				detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
				body.DrawTextEllipsis(x, y, rect.X+rect.W-x, opt.Detail, detSt)
			}
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitButton,
					ID:     "quit:" + opt.ID,
					Index:  i,
					ZIndex: bodyZ,
				})
			}
		}
	})
}
