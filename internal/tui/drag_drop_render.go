package tui

import (
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// dragVisibleForDraw reports whether a drag owned by dragClientID should be
// rendered during the current Draw() pass. In independent multi-client mode,
// withClientView sets a.activeClientID to the client being rendered so another
// client's drag overlay never leaks across screens. In foreground mode and
// daemon mirror mode, a.activeClientID is 0 during Draw() and the shared
// viewport should render the active drag.
func (a *App) dragVisibleForDraw(dragClientID uint64) bool {
	return a.activeClientID == 0 || dragClientID == a.activeClientID
}

func (a *App) paneHeaderDropBadge(paneID int) (string, bool) {
	if a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) {
		if a.dragPane.drop.kind == dropNone {
			// Legacy / test compatibility: targetPaneID set without explicit drop kind defaults to swap.
			if a.dragPane.targetPaneID == paneID && a.dragPane.paneID != paneID {
				if a.ascii {
					return "<> swap", true
				}
				return "⇄ swap", true
			}
			return "", false
		}
		if a.dragPane.drop.paneID == paneID && a.dragPane.paneID != paneID {
			return dropHeaderBadge(a.dragPane.drop.kind, a.ascii), true
		}
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) {
		if a.dragTab.drop.paneID == paneID && a.dragTab.drop.kind.isLeafSplit() {
			return dropHeaderBadge(a.dragTab.drop.kind, a.ascii), true
		}
	}
	return "", false
}

func dropHeaderBadge(kind paneDropKind, ascii bool) string {
	switch kind {
	case dropSwap:
		if ascii {
			return "<> swap"
		}
		return "⇄ swap"
	case dropSplitLeft:
		if ascii {
			return "|<- split"
		}
		return "◧ split left"
	case dropSplitRight:
		if ascii {
			return "->| split"
		}
		return "◨ split right"
	case dropSplitTop:
		if ascii {
			return "^ split"
		}
		return "⬒ split top"
	case dropSplitBottom:
		if ascii {
			return "v split"
		}
		return "⬓ split bottom"
	default:
		return ""
	}
}

func dropActionBadge(kind paneDropKind, ascii bool) string {
	switch kind {
	case dropSwap:
		if ascii {
			return " <> Swap "
		}
		return " ⇄ Swap "
	case dropSplitLeft:
		if ascii {
			return " |<- Split Left "
		}
		return " ◧ Split Left "
	case dropSplitRight:
		if ascii {
			return " ->| Split Right "
		}
		return " ◨ Split Right "
	case dropSplitTop:
		if ascii {
			return " ^ Split Top "
		}
		return " ⬒ Split Top "
	case dropSplitBottom:
		if ascii {
			return " v Split Bottom "
		}
		return " ⬓ Split Bottom "
	case dropRootLeft:
		if ascii {
			return " |<- Canvas Left "
		}
		return " ◧ Canvas Left "
	case dropRootRight:
		if ascii {
			return " ->| Canvas Right "
		}
		return " ◨ Canvas Right "
	case dropRootTop:
		if ascii {
			return " ^ Canvas Top "
		}
		return " ⬒ Canvas Top "
	case dropRootBottom:
		if ascii {
			return " v Canvas Bottom "
		}
		return " ⬓ Canvas Bottom "
	default:
		return ""
	}
}

func (a *App) currentWorkspaceTabCount() int {
	if a.workspaceQueryPort() == nil {
		return 0
	}
	_, tabs := a.currentWorkspaceTabs()
	return len(tabs)
}

func rectsOverlap(a, b core.Rect) bool {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return false
	}
	return a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}

// drawDragDropOverlay renders the live translucent drop-zone preview, top-bar
// break/join indicator, and compact floating drag pill for the active client.
func (a *App) drawDragDropOverlay() {
	if a.screen == nil {
		return
	}
	var drop paneDropTarget
	var dragLabel string
	var curX, curY int
	isTabDrag := false

	switch {
	case a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID):
		drop = a.dragPane.drop
		dragLabel = a.dragPane.label
		curX, curY = a.dragPane.curX, a.dragPane.curY
	case a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID):
		drop = a.dragTab.drop
		dragLabel = a.dragTab.label
		curX, curY = a.dragTab.curX, a.dragTab.curY
		isTabDrag = true
	default:
		return
	}

	var badgeRect core.Rect
	switch {
	case drop.kind.isCanvasDrop():
		badgeRect = a.drawCanvasDropPreview(drop)
	case drop.kind == dropNewTab:
		a.drawTopBarNewTabDrop(drop.previewRect)
	case drop.kind == dropIntoTab:
		a.drawTopBarIntoTabDrop(drop)
	}

	// Render a compact floating drag pill while dragging inside the canvas so
	// users can see which pane/tab is attached to the pointer.
	if dragLabel != "" && curY >= a.canvasRect.Y && a.canvasRect.W > 6 && a.canvasRect.H > 2 {
		a.drawDragGhostPill(dragLabel, isTabDrag, curX, curY, badgeRect)
	}
}

func (a *App) drawCanvasDropPreview(drop paneDropTarget) core.Rect {
	pr := clipRect(drop.previewRect, a.canvasRect)
	if pr.W <= 0 || pr.H <= 0 {
		return core.Rect{}
	}

	useTint := a.palette.DropZoneBG.Valid() && a.palette.DropZoneBG != tcell.ColorDefault && !a.palette.NoColor
	for y := pr.Y; y < pr.Y+pr.H; y++ {
		x := alignWideStart(a.screen, pr.X, pr.X, y)
		for x < pr.X+pr.W {
			str, st, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			var tinted tcell.Style
			if useTint {
				tinted = st.Background(a.palette.DropZoneBG)
			} else {
				tinted = st.Reverse(true)
			}
			a.screen.Put(x, y, str, tinted)
			x += w
		}
	}

	// Draw an inset accent frame strictly within pr so adjacent pane borders and
	// T-junction corners outside pr are never disturbed.
	if pr.W >= 4 && pr.H >= 3 {
		g := a.glyphs()
		frameSt := a.styles.BorderFocus.Bold(true)
		if useTint {
			frameSt = frameSt.Background(a.palette.DropZoneBG)
		} else {
			frameSt = a.styles.Selection.Bold(true)
		}
		a.put(pr.X, pr.Y, 1, g.tl, frameSt)
		a.put(pr.X+pr.W-1, pr.Y, 1, g.tr, frameSt)
		a.put(pr.X, pr.Y+pr.H-1, 1, g.bl, frameSt)
		a.put(pr.X+pr.W-1, pr.Y+pr.H-1, 1, g.br, frameSt)
		if pr.W > 2 {
			a.putRepeat(pr.X+1, pr.Y, pr.W-2, g.h, frameSt)
			a.putRepeat(pr.X+1, pr.Y+pr.H-1, pr.W-2, g.h, frameSt)
		}
		for y := pr.Y + 1; y < pr.Y+pr.H-1; y++ {
			a.put(pr.X, y, 1, g.v, frameSt)
			a.put(pr.X+pr.W-1, y, 1, g.v, frameSt)
		}
	}

	label := dropActionBadge(drop.kind, a.ascii)
	if label == "" || pr.W < 4 || pr.H < 2 {
		return core.Rect{}
	}
	maxW := pr.W - 2
	if pr.W >= 6 {
		maxW = pr.W - 4
	}
	fitted := a.fit(strings.TrimSpace(label), max(1, maxW-2))
	pillText := " " + fitted + " "
	pillW := displayWidth(pillText)
	if pillW > pr.W-2 {
		pillText = a.fit(fitted, max(1, pr.W-2))
		pillW = displayWidth(pillText)
	}
	var bx, by int
	if pr.H >= 4 && pr.W >= 6 {
		// Bottom-left inset badge inside the split preview (matching desktop split UX).
		bx = pr.X + 2
		by = pr.Y + pr.H - 2
	} else {
		bx = pr.X + max(1, (pr.W-pillW)/2)
		by = pr.Y + pr.H/2
	}
	w := a.drawPill(bx, by, pillText, a.styles.AccentPill)
	return core.Rect{X: bx, Y: by, W: w, H: 1}
}

func (a *App) drawTopBarNewTabDrop(pr core.Rect) {
	if a.topBarRect.W <= 0 || a.topBarRect.H <= 0 {
		return
	}
	label := " + New Tab "
	if a.ascii {
		label = " + New Tab "
	}
	w := displayWidth(label)
	x := pr.X
	maxX := a.topBarRect.X + a.topBarRect.W - w
	if x > maxX {
		x = max(a.topBarRect.X, maxX)
	}
	avail := a.topBarRect.X + a.topBarRect.W - x
	if avail < 3 {
		return
	}
	if w > avail {
		label = a.fit(label, avail)
	}
	a.drawPill(x, a.topBarRect.Y, label, a.styles.AccentPill)
}

func (a *App) drawTopBarIntoTabDrop(drop paneDropTarget) {
	r := drop.previewRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	prefix := " ◨ "
	if a.ascii {
		prefix = " + "
	}
	body := strings.TrimSpace(drop.tabLabel)
	label := prefix + a.fit(body, max(1, r.W-displayWidth(prefix)-1)) + " "
	if displayWidth(label) > r.W {
		label = a.fit(strings.TrimSpace(label), r.W)
	}
	a.fill(r, a.styles.AccentPill)
	a.put(r.X, r.Y, r.W, label, a.styles.AccentPill)
}

func (a *App) drawDragGhostPill(label string, isTab bool, curX, curY int, avoid core.Rect) {
	prefix := " ⇅ "
	if isTab {
		prefix = " ◨ "
	}
	if a.ascii {
		if isTab {
			prefix = " [] "
		} else {
			prefix = " <> "
		}
	}
	clean := strings.TrimSpace(a.cleanASCII(label))
	if clean == "" {
		return
	}
	text := prefix + a.fit(clean, 22) + " "
	w := displayWidth(text)
	c := a.canvasRect
	if w > c.W-2 {
		text = a.fit(text, max(2, c.W-2))
		w = displayWidth(text)
	}
	px := curX + 2
	if px+w > c.X+c.W {
		px = curX - w - 1
	}
	px = max(c.X, min(c.X+c.W-w, px))
	py := max(c.Y, min(c.Y+c.H-1, curY))

	pillRect := core.Rect{X: px, Y: py, W: w, H: 1}
	if rectsOverlap(pillRect, avoid) {
		if py-2 >= c.Y {
			py -= 2
		} else if py+2 < c.Y+c.H {
			py += 2
		}
	}
	st := a.styles.Raised.Foreground(a.palette.FG).Bold(true)
	if a.palette.NoColor || a.palette.UseTerminalPalette {
		st = a.styles.AccentPill
	}
	a.drawPill(px, py, text, st)
}

func clipRect(r, bounds core.Rect) core.Rect {
	if r.W <= 0 || r.H <= 0 || bounds.W <= 0 || bounds.H <= 0 {
		return core.Rect{}
	}
	x0 := max(r.X, bounds.X)
	y0 := max(r.Y, bounds.Y)
	x1 := min(r.X+r.W, bounds.X+bounds.W)
	y1 := min(r.Y+r.H, bounds.Y+bounds.H)
	if x1 <= x0 || y1 <= y0 {
		return core.Rect{}
	}
	return core.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}
