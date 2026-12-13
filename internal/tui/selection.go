package tui

import (
	"strings"
	"time"
	"unicode"

	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
)

const doubleClickWindow = 400 * time.Millisecond

type textSelection struct {
	pending       bool
	active        bool
	dragging      bool
	clientID      uint64
	paneID        int
	paneKind      core.PaneKind
	clipRect      core.Rect
	anchorX       int
	anchorY       int
	focusX        int
	focusY        int
	deferredClick func()

	lastClickAt time.Time
	lastClickX  int
	lastClickY  int
	clickCount  int
}

func (s *textSelection) ordered() (sx, sy, ex, ey int) {
	if s.anchorY < s.focusY || (s.anchorY == s.focusY && s.anchorX <= s.focusX) {
		return s.anchorX, s.anchorY, s.focusX, s.focusY
	}
	return s.focusX, s.focusY, s.anchorX, s.anchorY
}

func (a *App) clearSelection() {
	a.sel.pending = false
	a.sel.active = false
	a.sel.dragging = false
	a.sel.deferredClick = nil
}

func (a *App) paneContentRect(p *core.Pane) core.Rect {
	if p == nil {
		return core.Rect{}
	}
	pr := a.paneRect(p)
	if pr.W <= 2 || pr.H <= 2 {
		return core.Rect{}
	}
	if p.Kind == core.PaneTerminal {
		if a.viewOverride && a.paneContentRects != nil {
			if r := a.paneContentRects[p.ID]; r.W > 0 && r.H > 0 {
				return r
			}
		} else {
			if p.BodyRect.W > 0 && p.BodyRect.H > 0 {
				return p.BodyRect
			}
			if tv := a.termViews[p.ID]; tv != nil && tv.contentRect.W > 0 && tv.contentRect.H > 0 {
				return tv.contentRect
			}
		}
	}
	return core.Rect{
		X: pr.X + 1,
		Y: pr.Y + 1,
		W: pr.W - 2,
		H: pr.H - 2,
	}
}

func clampToRect(x, y int, r core.Rect) (int, int) {
	if r.W <= 0 || r.H <= 0 {
		return x, y
	}
	if x < r.X {
		x = r.X
	} else if x >= r.X+r.W {
		x = r.X + r.W - 1
	}
	if y < r.Y {
		y = r.Y
	} else if y >= r.Y+r.H {
		y = r.Y + r.H - 1
	}
	return x, y
}

func isWordCell(s string) bool {
	if s == "" || s == " " {
		return false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/' {
			return true
		}
	}
	return false
}

func alignWideStart(scr renderSurface, minX, x, y int) int {
	if scr != nil && x > minX {
		if _, _, prevW := scr.Get(x-1, y); prevW == 2 {
			return x - 1
		}
	}
	return x
}

func (a *App) beginPendingSelection(x, y int, p *core.Pane, clipRect core.Rect, deferredClick func()) {
	now := time.Now()
	if deferredClick == nil && now.Sub(a.sel.lastClickAt) <= doubleClickWindow && a.sel.lastClickX == x && a.sel.lastClickY == y && a.sel.paneID == p.ID {
		a.sel.clickCount++
		if a.sel.clickCount > 3 {
			a.sel.clickCount = 1
		}
	} else {
		a.sel.clickCount = 1
	}
	a.sel.lastClickAt = now
	a.sel.lastClickX = x
	a.sel.lastClickY = y

	a.sel.pending = true
	a.sel.active = false
	a.sel.dragging = false
	a.sel.clientID = a.activeClientID
	a.sel.paneID = p.ID
	a.sel.paneKind = p.Kind
	a.sel.clipRect = clipRect
	a.sel.anchorX = x
	a.sel.anchorY = y
	a.sel.focusX = x
	a.sel.focusY = y
	a.sel.deferredClick = deferredClick

	// Double-click selects word; triple-click selects full visual line inside clipRect.
	// Skip multi-click hijacking when this coordinate belongs to an interactive click
	// target (buttons, tabs, tree rows, collapsible headers, etc.) so rapid clicks work.
	if deferredClick == nil {
		if a.sel.clickCount == 2 && a.screen != nil {
			lx := alignWideStart(a.screen, clipRect.X, x, y)
			rx := lx
			cellStr, _, cellW := a.screen.Get(lx, y)
			if cellW > 1 && rx+cellW-1 < clipRect.X+clipRect.W {
				rx += cellW - 1
			}
			if isWordCell(cellStr) {
				for lx > clipRect.X {
					probe := alignWideStart(a.screen, clipRect.X, lx-1, y)
					prev, _, _ := a.screen.Get(probe, y)
					if !isWordCell(prev) {
						break
					}
					lx = probe
				}
				for rx+1 < clipRect.X+clipRect.W {
					next, _, nw := a.screen.Get(rx+1, y)
					if !isWordCell(next) {
						break
					}
					if nw <= 0 {
						nw = 1
					}
					rx += nw
					if rx >= clipRect.X+clipRect.W {
						rx = clipRect.X + clipRect.W - 1
						break
					}
				}
			}
			a.sel.anchorX, a.sel.anchorY = lx, y
			a.sel.focusX, a.sel.focusY = rx, y
			a.sel.active = true
			a.sel.dragging = true
			a.sel.deferredClick = nil
		} else if a.sel.clickCount == 3 {
			a.sel.anchorX, a.sel.anchorY = clipRect.X, y
			a.sel.focusX, a.sel.focusY = clipRect.X+clipRect.W-1, y
			a.sel.active = true
			a.sel.dragging = true
			a.sel.deferredClick = nil
		}
	}
}

func (a *App) updateDragSelection(x, y int) {
	if !a.sel.pending && !a.sel.dragging {
		return
	}
	cx, cy := clampToRect(x, y, a.sel.clipRect)
	if !a.sel.dragging && cx == a.sel.anchorX && cy == a.sel.anchorY {
		return
	}
	a.sel.dragging = true
	a.sel.active = true
	a.sel.deferredClick = nil
	a.sel.focusX = cx
	a.sel.focusY = cy
}

func (a *App) finishDragSelection() {
	wasDragging := a.sel.dragging
	deferred := a.sel.deferredClick
	a.sel.pending = false
	a.sel.dragging = false
	a.sel.deferredClick = nil

	if !wasDragging {
		a.sel.active = false
		if deferred != nil {
			deferred()
		}
		return
	}

	text := a.extractSelectionText()
	if text != "" {
		a.copyToClipboard(text, "selection")
	} else {
		a.sel.active = false
	}
}

func (a *App) extractSelectionText() string {
	if !a.sel.active || a.sel.clipRect.W <= 0 || a.sel.clipRect.H <= 0 {
		return ""
	}
	sx, sy, ex, ey := a.sel.ordered()
	if a.sel.paneKind == core.PaneTerminal {
		if text, ok := a.extractTerminalSelectionText(sx, sy, ex, ey); ok {
			return text
		}
	}
	return a.extractScreenSelectionText(sx, sy, ex, ey)
}

func (a *App) extractTerminalSelectionText(sx, sy, ex, ey int) (string, bool) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return "", false
	}
	p := ws.Panes[a.sel.paneID]
	if p == nil || p.Kind != core.PaneTerminal {
		return "", false
	}
	tab := p.ActiveTerminal()
	if tab == nil || tab.Session == nil || tab.Session.VT == nil {
		return "", false
	}
	r := a.sel.clipRect

	tab.VTMu.Lock()
	defer tab.VTMu.Unlock()

	sbLen := tab.Session.VT.ScrollbackLen()
	scroll := tab.Scroll
	if tab.Session.AltScreen {
		scroll = 0
		sbLen = 0
	} else if scroll > sbLen {
		scroll = sbLen
	}

	var out strings.Builder
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		startCol := 0
		endCol := r.W - 1
		if y == sy {
			startCol = max(0, sx-r.X)
		}
		if y == ey {
			endCol = min(r.W-1, ex-r.X)
		}
		rowIdx := y - r.Y

		cellAt := func(col int) *uv.Cell {
			if scroll > 0 {
				sbRow := sbLen - scroll + rowIdx
				if sbRow < sbLen {
					return tab.Session.VT.ScrollbackCellAt(col, sbRow)
				}
				return tab.Session.VT.CellAt(col, sbRow-sbLen)
			}
			return tab.Session.VT.CellAt(col, rowIdx)
		}

		if startCol > 0 {
			if c := cellAt(startCol); c != nil && c.Width == 0 {
				if prev := cellAt(startCol - 1); prev != nil && prev.Width == 2 {
					startCol--
				}
			}
		}

		var line strings.Builder
		lastNonBlankEnd := 0
		for col := startCol; col <= endCol; col++ {
			cell := cellAt(col)
			if cell == nil {
				line.WriteByte(' ')
				continue
			}
			if cell.Width == 0 {
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			line.WriteString(ch)
			if strings.TrimSpace(ch) != "" {
				lastNonBlankEnd = col + max(1, cell.Width)
			}
		}

		// Soft-wrap heuristic: if this row continues to the right edge and is
		// followed by another selected row starting at col 0, join without '\n'.
		softWrapped := y < ey && endCol == r.W-1 && lastNonBlankEnd >= r.W
		rowStr := line.String()
		if !softWrapped {
			rowStr = strings.TrimRight(rowStr, " ")
		}
		out.WriteString(rowStr)
		if y < ey && !softWrapped {
			out.WriteByte('\n')
		}
	}
	return out.String(), true
}

func (a *App) extractScreenSelectionText(sx, sy, ex, ey int) string {
	if a.screen == nil {
		return ""
	}
	r := a.sel.clipRect
	lines := make([]string, 0, ey-sy+1)
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		colStart := r.X
		colEnd := r.X + r.W - 1
		if y == sy {
			colStart = max(r.X, sx)
		}
		if y == ey {
			colEnd = min(r.X+r.W-1, ex)
		}
		colStart = alignWideStart(a.screen, r.X, colStart, y)
		var sb strings.Builder
		for x := colStart; x <= colEnd; {
			str, _, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			sb.WriteString(str)
			x += w
		}
		lines = append(lines, strings.TrimRight(sb.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func (a *App) drawSelectionOverlay() {
	if !a.sel.active || a.screen == nil {
		return
	}
	r := a.sel.clipRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	sx, sy, ex, ey := a.sel.ordered()
	for y := sy; y <= ey; y++ {
		if y < r.Y || y >= r.Y+r.H {
			continue
		}
		colStart := r.X
		colEnd := r.X + r.W - 1
		if y == sy {
			colStart = max(r.X, sx)
		}
		if y == ey {
			colEnd = min(r.X+r.W-1, ex)
		}
		colStart = alignWideStart(a.screen, r.X, colStart, y)
		for x := colStart; x <= colEnd; {
			str, st, w := a.screen.Get(x, y)
			if w <= 0 {
				w = 1
			}
			if str == "" {
				str = " "
			}
			a.screen.Put(x, y, str, st.Background(a.palette.Selection).Foreground(a.palette.FG))
			x += w
		}
	}
}
