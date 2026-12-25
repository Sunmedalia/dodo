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
	tab := paneTerminalPort(fp.Pane)
	if tab != nil {
		if exited, exitCode, exitErr := tab.ExitStatus(); exited && fp.CloseOnExit && exitCode == 0 && exitErr == nil {
			popupPort(a).ClosePopup(vs.WSID)
			return
		}
	}

	rect := computeFloatingRect(w, h, fp.WidthPct, fp.HeightPct)
	fpID := a.paneDesc(fp.Pane).ID
	a.paneDescPort().SetPaneRect(vs.WSID, fpID, rect)
	// Fill elevated backing behind the floating overlay so underlying canvas cells don't bleed through.
	a.fill(rect, a.styles.Base)
	// Clear any tiled-pane cursor or IME anchor before rendering the floating terminal.
	a.screen.HideCursor()
	a.imeAnchor = imeAnchor{}
	a.inPopupRender = true
	a.termUI.drawTerminalPane(ws, fp.Pane, rect, a.modal == nil && a.formModal == nil)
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
	tab := paneTerminalPort(fp.Pane)
	if name == "alt+space" {
		popupPort(a).HidePopup(vs.WSID)
		return true
	}
	if tab == nil || !tab.HasLiveSession() {
		switch name {
		case "escape", "enter", "q", "ctrl+d":
			popupPort(a).ClosePopup(vs.WSID)
			return true
		}
		return true
	}
	if v := a.termUI.termView(a.paneDesc(fp.Pane).ID); v.isActive() {
		a.termUI.handleTerminalCopyModeKey(ws, fp.Pane, tab, v, e, name)
		return true
	}
	switch name {
	case "shift+pageup":
		tab.ScrollBy(10, false)
		return true
	case "shift+pagedown":
		tab.ScrollBy(-10, false)
		return true
	}
	if uk, ok := tcellEventToUVKey(e); ok {
		tab.SendKey(uk)
	}
	return true
}

func (a *App) toggleFloatingPopup() {
	fp, err := a.layoutPort().OpenOrTogglePopup(core.PopupOptions{WorkspaceID: a.currentView().WSID, Toggle: true})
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
	a.modalCtrl.openModal(&Modal{
		Title:       "Run Command in Floating Popup",
		Placeholder: "e.g. lazygit, htop, git log --graph…",
		Hint:        "Enter launch · Esc cancel (closes automatically on exit 0)",
		OnSubmit: func(val string) {
			cmd := strings.TrimSpace(val)
			closeOnExit := true
			if _, err := a.layoutPort().OpenOrTogglePopup(core.PopupOptions{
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
		if err := a.layoutPort().ApplyLayoutPresetIn(wsID, tabID, preset); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Layout: " + label)
	}
	a.modalCtrl.openModal(&Modal{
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
				if a.layoutPort().BalanceLayoutIn(wsID, tabID) {
					a.Toast("Balanced split ratios")
				}
			}},
		},
	})
}

func (a *App) openJoinPaneModal() {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil || vs.ActivePaneID == 0 {
		return
	}
	srcID := vs.ActivePaneID
	pq := paneQueryPort(a)
	srcRef := pq.PaneRefByID(srcID)
	if srcRef == "" {
		srcRef = fmt.Sprintf("p%d", srcID)
	}
	var items []ModalItem
	for dstID, p := range pq.WorkspacePaneReferences(ws) {
		if p == nil || dstID == srcID {
			continue
		}
		targetID := dstID
		sum, _ := pq.PaneSummary(targetID)
		dstRef := sum.PaneRef
		if dstRef == "" {
			dstRef = fmt.Sprintf("p%d", targetID)
		}
		label := fmt.Sprintf("Join %s into %s (%s)", srcRef, dstRef, sum.Kind)
		items = append(items, ModalItem{
			Label:  label,
			Detail: "Split target horizontally and move active pane there",
			Action: func() {
				if err := a.joinPane(srcID, targetID, core.SplitHorizontal, 0.5, false); err != nil {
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
	a.modalCtrl.openModal(&Modal{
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
