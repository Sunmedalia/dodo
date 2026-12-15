package tui

import (
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

const (
	paneLayoutMenuTitle = "Pane layout"
	paneButtonWidth     = 3
	layoutButtonsWidth  = paneButtonWidth * 3
)

const (
	layoutRight = iota
	layoutDown
	layoutZoom
)

type paneToolbar struct {
	width                   int
	labels                  [3]string
	compact, close, restore bool
}

// Reserve title and status space before choosing a toolbar. Keep the close
// target fixed at the right edge, separated by one non-clickable cell.
func (a *App) layoutPaneToolbar(r core.Rect, id int, badge string, active, closable bool) paneToolbar {
	var bar paneToolbar
	if r.H < 3 || r.W < 14 {
		return bar
	}
	if closable {
		bar.close = true
		bar.width = paneButtonWidth
	}
	if !active || id <= 0 {
		return bar
	}
	if bar.close {
		bar.width++
	}
	bar.restore = a.zen || a.curView.ZoomedPaneID == id
	bar.labels = [3]string{"◫", "⊟", "□"}
	if a.ascii {
		bar.labels = [3]string{"|", "=", "Z"}
	}
	// Leave the title at least eight cells, plus its edge padding.
	available := r.W - bar.width - 13
	if badge != "" {
		available -= displayWidth(a.cleanASCII(badge)) + 3
	}
	compact := available < layoutButtonsWidth
	// Do not move a pressed button when a status badge changes.
	if a.splitDropdownAnchoredIn(r) {
		anchor := a.modal.Anchor
		compact = a.modal.Title == paneLayoutMenuTitle || anchor.X == r.X+r.W-1-bar.width-paneButtonWidth
	}
	if compact {
		bar.compact = true
		bar.width += paneButtonWidth
		return bar
	}
	bar.width += layoutButtonsWidth
	return bar
}

func (a *App) drawPaneToolbar(r core.Rect, id int, bar paneToolbar) {
	if bar.width == 0 {
		return
	}
	x := r.X + r.W - 1 - bar.width
	button := func(label string, st tcell.Style, pressed bool, action func(core.Rect)) {
		rect := core.Rect{X: x, Y: r.Y, W: displayWidth(label) + 2, H: 1}
		if pressed || a.splitDropdownOpenAt(rect) {
			st = a.styles.AccentPill
		}
		a.drawPill(x, r.Y, " "+label+" ", st)
		a.registerClick(rect, func() { action(rect) })
		x += rect.W
	}
	layoutStyle := a.styles.Raised.Foreground(a.palette.FG)
	if bar.compact {
		label := "…"
		if a.ascii {
			label = "+"
		}
		button(label, layoutStyle, false, func(anchor core.Rect) { a.openPaneLayoutMenu(anchor, id, bar.restore) })
	} else if bar.labels[0] != "" {
		for i, label := range bar.labels {
			button(label, layoutStyle, i == layoutZoom && bar.restore, func(anchor core.Rect) { a.runPaneLayoutAction(id, i, anchor) })
		}
	}
	if bar.close {
		x = r.X + r.W - 1 - paneButtonWidth
		label := "✕"
		if a.ascii {
			label = "x"
		}
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if bar.width > paneButtonWidth {
			st = st.Foreground(a.palette.Danger).Bold(true)
		}
		button(label, st, false, func(core.Rect) { a.closePane(id) })
	}
}

func (a *App) runPaneLayoutAction(id, action int, anchor core.Rect) {
	if !a.focusPane(id) {
		return
	}
	a.SyncFocusWithActivePane()
	switch action {
	case layoutRight:
		a.openSplitDropdown(core.SplitHorizontal, anchor)
	case layoutDown:
		a.openSplitDropdown(core.SplitVertical, anchor)
	case layoutZoom:
		a.toggleZoom()
	}
}

func (a *App) openPaneLayoutMenu(anchor core.Rect, id int, restore bool) {
	labels := [3]string{"Split Right", "Split Down", "Zoom"}
	if restore {
		labels[2] = "Restore"
	}
	keys := [3]string{"pane.splitRight", "pane.splitDown", "view.toggleZoom"}
	items := make([]ModalItem, 0, len(labels))
	for i, label := range labels {
		items = append(items, ModalItem{Label: label, Badge: a.shortcutBadge(keys[i], ""), Action: func() { a.runPaneLayoutAction(id, i, anchor) }})
	}
	a.openModal(&Modal{Title: paneLayoutMenuTitle, Dropdown: true, Anchor: &anchor, Items: items, mouseSelect: true})
}
