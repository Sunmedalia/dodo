package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func computeFloatingRect(w, h, widthPct, heightPct int) core.Rect {
	if widthPct <= 0 {
		widthPct = 84
	}
	if heightPct <= 0 {
		heightPct = 78
	}
	fw := max(32, min(w-4, (w*widthPct)/100))
	fh := max(10, min(h-4, (h*heightPct)/100))
	if fw > w {
		fw = w
	}
	if fh > h {
		fh = h
	}
	fx := (w - fw) / 2
	fy := (h - fh) / 2
	return core.Rect{X: fx, Y: fy, W: fw, H: fh}
}

func (a *App) drawFloatingPane(vs core.ViewSnapshot, w, h int) {
	ws := vs.WS
	fp := vs.Floating
	if ws == nil || fp == nil || !fp.Visible || fp.Pane == nil {
		return
	}
	tab := fp.Pane.ActiveTerminal()
	if tab != nil {
		if exited, exitCode, exitErr := tab.ExitStatus(); exited && fp.CloseOnExit && exitCode == 0 && exitErr == nil {
			a.mgr.ClosePopup(ws.ID)
			return
		}
	}

	rect := computeFloatingRect(w, h, fp.WidthPct, fp.HeightPct)
	fp.Pane.Rect = rect
	// Fill elevated backing behind the floating overlay so underlying canvas cells don't bleed through.
	a.fill(rect, a.styles.Base)
	a.inPopupRender = true
	a.drawTerminalPane(ws, fp.Pane, rect, a.modal == nil)
	a.inPopupRender = false

	// Draw compact floating hint label in top-left/right overlay cue.
	if rect.W >= 24 {
		hint := " popup · Alt+Space hide "
		if a.ascii {
			hint = " popup | Alt+Space hide "
		}
		hx := rect.X + rect.W - displayWidth(hint) - 2
		if hx > rect.X+12 {
			a.put(hx, rect.Y+rect.H-1, displayWidth(hint), hint, a.styles.Surface.Foreground(a.palette.Muted))
		}
	}
}

// handleFloatingKey intercepts Tier 1.5 input when a workspace floating popup is
// visible (below Modals, above regular canvas panes).
func (a *App) handleFloatingKey(e *tcell.EventKey, name string) bool {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil || vs.Floating == nil || !vs.Floating.Visible || vs.Floating.Pane == nil {
		return false
	}
	fp := vs.Floating
	tab := fp.Pane.ActiveTerminal()
	if name == "alt+space" {
		a.mgr.HidePopup(ws.ID)
		return true
	}
	if tab == nil || tab.IsExited() || tab.Session == nil {
		switch name {
		case "escape", "enter", "q", "ctrl+d":
			a.mgr.ClosePopup(ws.ID)
			return true
		}
		return true
	}
	if v := a.termView(fp.Pane.ID); v.isActive() {
		a.handleTerminalCopyModeKey(ws, fp.Pane, tab, v, e, name)
		return true
	}
	switch name {
	case "shift+pageup":
		tab.Scroll += 10
		return true
	case "shift+pagedown":
		tab.Scroll = max(0, tab.Scroll-10)
		return true
	}
	tab.Scroll = 0
	if uk, ok := tcellEventToUVKey(e); ok {
		tab.Session.Key(uk)
	}
	return true
}

func (a *App) toggleFloatingPopup() {
	fp, err := a.mgr.OpenOrTogglePopup(core.PopupOptions{WorkspaceID: a.currentView().WSID, Toggle: true})
	if err != nil {
		a.Toast("Popup failed: " + err.Error())
		return
	}
	if fp != nil && fp.Visible {
		a.Toast("Popup open (Alt+Space or Ctrl+Space P to hide)")
	}
}

func (a *App) openRunPopupPrompt() {
	wsID := a.currentView().WSID
	a.openModal(&Modal{
		Title:       "Run Command in Floating Popup",
		Placeholder: "e.g. lazygit, htop, git log --graph…",
		Hint:        "Enter launch · Esc cancel (closes automatically on exit 0)",
		OnSubmit: func(val string) {
			cmd := strings.TrimSpace(val)
			closeOnExit := true
			if _, err := a.mgr.OpenOrTogglePopup(core.PopupOptions{
				WorkspaceID: wsID,
				Cmd:         cmd,
				Title:       cmd,
				CloseOnExit: &closeOnExit,
			}); err != nil {
				a.Toast("Popup failed: " + err.Error())
			}
		},
	})
}

func (a *App) openLayoutPresetsModal() {
	apply := func(preset core.LayoutPreset, label string) {
		wsID, tabID := a.viewScope()
		if err := a.mgr.ApplyLayoutPresetIn(wsID, tabID, preset); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Layout: " + label)
	}
	a.openModal(&Modal{
		Title:       "Layout Presets",
		Placeholder: "Filter preset…",
		Hint:        "Enter apply · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items: []ModalItem{
			{Label: "Main-Left", Detail: "Primary pane on left (54%), companions stacked on right", Badge: "main-left", Action: func() { apply(core.PresetMainLeft, "Main-Left") }},
			{Label: "Even Horizontal", Detail: "Equal-width side-by-side columns", Badge: "even-h", Action: func() { apply(core.PresetEvenH, "Even Horizontal") }},
			{Label: "Even Vertical", Detail: "Equal-height stacked rows", Badge: "even-v", Action: func() { apply(core.PresetEvenV, "Even Vertical") }},
			{Label: "Grid", Detail: "Two-row balanced grid", Badge: "grid", Action: func() { apply(core.PresetGrid, "Grid") }},
			{Label: "Balance Split Ratios", Detail: "Equalize ratios without changing split topology", Badge: "Ctrl+Space =", Action: func() {
				wsID, tabID := a.viewScope()
				if a.mgr.BalanceLayoutIn(wsID, tabID) {
					a.Toast("Balanced split ratios")
				}
			}},
		},
	})
}

func (a *App) openJoinPaneModal() {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	src := vs.ActivePane
	if src == nil {
		return
	}
	srcRef := a.mgr.PaneRefByID(src.ID)
	if srcRef == "" {
		srcRef = fmt.Sprintf("p%d", src.ID)
	}
	var items []ModalItem
	for _, p := range ws.Panes {
		if p == nil || p.ID == src.ID {
			continue
		}
		dstID := p.ID
		dstRef := a.mgr.PaneRefByID(p.ID)
		if dstRef == "" {
			dstRef = fmt.Sprintf("p%d", p.ID)
		}
		label := fmt.Sprintf("Join %s into %s (%s)", srcRef, dstRef, p.Kind)
		items = append(items, ModalItem{
			Label:  label,
			Detail: "Split target horizontally and move active pane there",
			Action: func() {
				if err := a.joinPane(src.ID, dstID, core.SplitHorizontal, 0.5, false); err != nil {
					a.Toast("Join pane failed: " + err.Error())
					return
				}
				a.SyncFocusWithActivePane()
				a.Toast(fmt.Sprintf("Joined %s into %s", srcRef, dstRef))
			},
		})
	}
	if len(items) == 0 {
		a.Toast("No other panes in workspace to join into")
		return
	}
	a.openModal(&Modal{
		Title:       fmt.Sprintf("Join Pane %s Into…", srcRef),
		Placeholder: "Pick destination pane…",
		Hint:        "Enter join · Esc cancel",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) toggleWindowSizePolicy() {
	next := "latest"
	if a.cfg.WindowSizePolicy == "latest" {
		next = "smallest"
	}
	a.cfg.WindowSizePolicy = next
	a.bumpConfigRevision()
	if a.mirror != nil {
		a.mirror.setPolicy(next)
	}
	a.Toast("Multi-client windowSizePolicy: " + next)
}

// fitSizeToThisTerminal pins the shared viewport to the invoking terminal's
// size so a stale (smaller) client still attached elsewhere no longer shrinks
// the workbench. Invoking it again from the pinned terminal restores the
// configured windowSizePolicy.
func (a *App) fitSizeToThisTerminal() {
	if a.mirror == nil {
		a.Toast("Fit size: only available when attached to a daemon")
		return
	}
	id := a.invokingClientID()
	if a.mirror.find(id) == nil {
		a.Toast("Fit size: no active terminal")
		return
	}
	if a.mirror.pinnedID == id {
		a.mirror.pinSize(0)
		a.resyncAllClients()
		vw, vh := a.mirror.Size()
		a.Toast(fmt.Sprintf("Size unpinned · %dx%d (%s)", vw, vh, a.mirror.policy))
		return
	}
	a.fitSizeToClient(id)
}

// fitSizeToClient pins the shared viewport to client id's terminal size.
func (a *App) fitSizeToClient(id uint64) {
	if a.mirror == nil || a.mirror.find(id) == nil {
		a.Toast("Fit size: terminal is no longer attached")
		return
	}
	a.mirror.pinSize(id)
	a.resyncAllClients()
	vw, vh := a.mirror.Size()
	if n := a.mirror.count(); n > 1 {
		a.Toast(fmt.Sprintf("Size fitted to this terminal · %dx%d (%d clients attached)", vw, vh, n))
	} else {
		a.Toast(fmt.Sprintf("Size fitted to this terminal · %dx%d", vw, vh))
	}
}

func (a *App) resyncAllClients() {
	for _, cl := range a.mirror.clients {
		cl.enqueueSync()
	}
}

func (a *App) invokingClientID() uint64 {
	if a.activeClientID != 0 {
		return a.activeClientID
	}
	return a.lastActiveClientID
}

// detachOtherTerminals requests that every attached client except the invoking
// one be detached (tmux `attach -d` style). The event loop performs the detach.
func (a *App) detachOtherTerminals() {
	a.detachOtherTerminalsKeeping(a.invokingClientID())
}

// detachOtherTerminalsKeeping detaches every attached client except keepID.
func (a *App) detachOtherTerminalsKeeping(keepID uint64) {
	if a.mirror == nil {
		a.Toast("Detach others: only available when attached to a daemon")
		return
	}
	if a.mirror.find(keepID) == nil {
		a.Toast("Detach others: terminal is no longer attached")
		return
	}
	if a.mirror.count() <= 1 {
		a.Toast("No other terminals attached")
		return
	}
	a.detachOthersKeepID = keepID
}

// promptAttachSizeConflict asks a newly attached terminal what to do when other
// (possibly stale) terminals are still attached and keep the shared viewport
// smaller than this terminal.
func (a *App) promptAttachSizeConflict(c *attachedClient) {
	if a.mirror == nil || c == nil || a.mirror.count() <= 1 {
		return
	}
	vw, vh := a.mirror.Size()
	if a.isIndependentMultiClient() {
		vw, vh, _ = a.computeGroupViewport(c)
	}
	if c.width <= vw && c.height <= vh {
		return // this terminal already gets its full size
	}
	id := c.id
	others := a.mirror.count() - 1
	open := func() {
		if a.modal != nil || a.formModal != nil {
			// Don't clobber a dialog another terminal is using; fall back to a hint.
			a.Toast(fmt.Sprintf("Shared size %dx%d < this terminal %dx%d · Ctrl+Space Shift+F to fit", vw, vh, c.width, c.height))
			return
		}
		m := &Modal{
			Title: "Other terminals are attached",
			BodyLines: []string{
				fmt.Sprintf("%d other terminal(s) are still attached to this dodo daemon,", others),
				fmt.Sprintf("so the workbench is limited to %dx%d (this terminal is %dx%d).", vw, vh, c.width, c.height),
				"Restore this terminal's full size?",
			},
			Hint: "Enter select · Esc keep shared size",
			Items: []ModalItem{
				{Label: "Fit size to this terminal", Detail: "Keep others attached; they show a viewport hint", Badge: a.shortcutBadge("workbench.fit_size", "Ctrl+Space Shift+F"), Action: func() {
					a.fitSizeToClient(id)
				}},
				{Label: "Detach other terminals", Detail: "Disconnect the other (stale) terminals", Badge: a.shortcutBadge("workbench.detach_others", "Ctrl+Space Shift+D"), Action: func() {
					a.detachOtherTerminalsKeeping(id)
				}},
				{Label: "Keep shared size", Detail: fmt.Sprintf("Stay at %dx%d", vw, vh), Action: func() {}},
			},
		}
		a.openModal(m)
		a.attachPrompt = m
		a.attachPromptClientID = id
	}
	if a.isIndependentMultiClient() {
		a.withClientView(c, open)
		return
	}
	open()
}

// dismissAttachPromptForOtherClient closes the shared (mirror-mode) attach
// prompt when a different terminal interacts, so the prompt meant for the newly
// attached terminal never swallows another terminal's keys or clicks.
func (a *App) dismissAttachPromptForOtherClient(clientID uint64, ev tcell.Event) {
	if a.attachPrompt == nil {
		return
	}
	if a.modal != a.attachPrompt {
		a.attachPrompt = nil
		a.attachPromptClientID = 0
		return
	}
	if clientID == a.attachPromptClientID {
		return
	}
	switch ev.(type) {
	case *tcell.EventKey, *tcell.EventMouse, *tcell.EventPaste:
	default:
		return
	}
	a.modal = nil
	a.attachPrompt = nil
	a.attachPromptClientID = 0
}
