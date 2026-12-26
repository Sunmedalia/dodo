package app

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type shellSelectionState struct {
	armed    bool // primary pressed inside pane body; becomes active on >=1 cell drag or multi-click
	active   bool
	dragging bool
	paneUID  string
	paneRect layout.Rect
	startX   int
	startY   int
	endX     int
	endY     int

	clickCount int
	lastClickX int
	lastClickY int
	lastAt     time.Time

	snapW     int
	snapH     int
	snapRunes []rune
	snapComb  [][]rune
	snapWidth []uint8
}

func (m *WorkbenchModel) clearShellSelection() {
	m.sel.armed = false
	m.sel.active = false
	m.sel.dragging = false
}

func (m *WorkbenchModel) captureCanvasSnapshot(c *render.Canvas) {
	if c == nil {
		return
	}
	b := c.Bounds()
	if b.W <= 0 || b.H <= 0 {
		return
	}
	total := b.W * b.H
	if m.sel.snapW != b.W || m.sel.snapH != b.H || len(m.sel.snapRunes) != total {
		m.sel.snapW = b.W
		m.sel.snapH = b.H
		m.sel.snapRunes = make([]rune, total)
		m.sel.snapComb = make([][]rune, total)
		m.sel.snapWidth = make([]uint8, total)
	}
	for y := 0; y < b.H; y++ {
		rowBase := y * b.W
		for x := 0; x < b.W; x++ {
			cell, ok := c.CellAt(b.X+x, b.Y+y)
			if !ok {
				m.sel.snapRunes[rowBase+x] = ' '
				m.sel.snapComb[rowBase+x] = nil
				m.sel.snapWidth[rowBase+x] = 1
				continue
			}
			r := cell.Main
			if r == 0 {
				r = ' '
			}
			m.sel.snapRunes[rowBase+x] = r
			if len(cell.Comb) > 0 {
				m.sel.snapComb[rowBase+x] = slices.Clone(cell.Comb)
			} else {
				m.sel.snapComb[rowBase+x] = nil
			}
			m.sel.snapWidth[rowBase+x] = uint8(cell.Width)
		}
	}
}

func (m *WorkbenchModel) snapCellAt(x, y int) (rune, []rune, uint8) {
	if x < 0 || y < 0 || x >= m.sel.snapW || y >= m.sel.snapH {
		return ' ', nil, 1
	}
	idx := y*m.sel.snapW + x
	return m.sel.snapRunes[idx], m.sel.snapComb[idx], m.sel.snapWidth[idx]
}

func (m *WorkbenchModel) snapRuneAt(x, y int) (rune, uint8) {
	r, _, w := m.snapCellAt(x, y)
	return r, w
}

func (m *WorkbenchModel) selectionPaneRect(uid string) layout.Rect {
	if r, ok := m.paneRects[uid]; ok && r.W > 0 && r.H > 0 {
		return r
	}
	return m.mainRect
}

func (m *WorkbenchModel) isInteractiveInnerHit(x, y int) bool {
	tgt, ok := m.hits.Hit(x, y)
	if !ok {
		return false
	}
	switch tgt.Kind {
	case render.HitButton, render.HitTab, render.HitTermTab, render.HitStatusPill, render.HitScrollTrack, render.HitDivider, render.HitSidebarEdge, render.HitSidebarItem, render.HitBackdrop, render.HitModal:
		return true
	}
	return false
}

func (m *WorkbenchModel) beginShellSelectionPress(uid string, x, y int, mods tcell.ModMask) runtime.Cmd {
	rect := m.selectionPaneRect(uid)
	if !rect.Contains(x, y) {
		return nil
	}
	shift := mods&tcell.ModShift != 0
	if !shift {
		// Terminal panes handle native DEC/SGR mouse tracking and native drag selection
		// (Shift+drag still overrides with shell selection everywhere).
		if info := m.lookupPaneInfo(uid); info != nil && canonicalKind(info.Kind) == "terminal" {
			m.clearShellSelection()
			return nil
		}
		if m.isInteractiveInnerHit(x, y) {
			m.clearShellSelection()
			return nil
		}
	}
	// Snap clicks landing on the trailing continuation half of a wide rune left by 1 col.
	if _, w := m.snapRuneAt(x, y); w == 0 && x > rect.X {
		x--
	}

	now := m.now()
	if m.sel.paneUID == uid && x == m.sel.lastClickX && y == m.sel.lastClickY && now.Sub(m.sel.lastAt) <= doubleClickWindow {
		m.sel.clickCount++
	} else {
		m.sel.clickCount = 1
	}
	m.sel.lastClickX = x
	m.sel.lastClickY = y
	m.sel.lastAt = now
	m.sel.paneUID = uid
	m.sel.paneRect = rect

	if m.sel.clickCount == 2 {
		sx, ex := m.wordBoundsAt(rect, x, y)
		m.sel.armed = false
		m.sel.active = true
		m.sel.dragging = false
		m.sel.startX, m.sel.startY = sx, y
		m.sel.endX, m.sel.endY = ex, y
		return m.copyShellSelection()
	}
	if m.sel.clickCount >= 3 {
		m.sel.clickCount = 0
		m.sel.armed = false
		m.sel.active = true
		m.sel.dragging = false
		m.sel.startX, m.sel.startY = rect.X, y
		m.sel.endX, m.sel.endY = rect.X+rect.W-1, y
		return m.copyShellSelection()
	}

	m.sel.armed = true
	m.sel.active = false
	m.sel.dragging = false
	m.sel.startX, m.sel.startY = x, y
	m.sel.endX, m.sel.endY = x, y
	return nil
}

func (m *WorkbenchModel) updateShellSelectionDrag(x, y int) runtime.Cmd {
	if !m.sel.armed && !m.sel.dragging {
		return nil
	}
	rect := m.sel.paneRect
	var scrollCmd runtime.Cmd
	if m.sel.dragging {
		if y < rect.Y {
			scrollCmd = m.forwardToPaneUID(m.sel.paneUID, runtime.MouseMsg{
				EventMouse: tcell.NewEventMouse(rect.X, rect.Y, tcell.WheelUp, tcell.ModNone),
			})
		} else if y >= rect.Y+rect.H {
			scrollCmd = m.forwardToPaneUID(m.sel.paneUID, runtime.MouseMsg{
				EventMouse: tcell.NewEventMouse(rect.X, rect.Y+rect.H-1, tcell.WheelDown, tcell.ModNone),
			})
		}
	}
	cx := min(max(x, rect.X), rect.X+max(0, rect.W-1))
	cy := min(max(y, rect.Y), rect.Y+max(0, rect.H-1))
	if !m.sel.dragging {
		if cx == m.sel.startX && cy == m.sel.startY {
			return nil
		}
		m.sel.dragging = true
		m.sel.active = true
	}
	m.sel.endX = cx
	m.sel.endY = cy
	return scrollCmd
}

func (m *WorkbenchModel) finishShellSelection() runtime.Cmd {
	wasDragging := m.sel.dragging
	m.sel.armed = false
	m.sel.dragging = false
	if !wasDragging || !m.sel.active {
		return nil
	}
	return m.copyShellSelection()
}

func (m *WorkbenchModel) normalizedSelection() (x0, y0, x1, y1 int) {
	x0, y0 = m.sel.startX, m.sel.startY
	x1, y1 = m.sel.endX, m.sel.endY
	if y0 > y1 || (y0 == y1 && x0 > x1) {
		x0, x1 = x1, x0
		y0, y1 = y1, y0
	}
	return x0, y0, x1, y1
}

func (m *WorkbenchModel) extractSelectedText() string {
	if !m.sel.active {
		return ""
	}
	rect := m.sel.paneRect
	x0, y0, x1, y1 := m.normalizedSelection()
	var lines []string
	for y := y0; y <= y1; y++ {
		if y < rect.Y || y >= rect.Y+rect.H {
			continue
		}
		colStart := rect.X
		colEnd := rect.X + rect.W - 1
		if y == y0 {
			colStart = max(colStart, x0)
		}
		if y == y1 {
			colEnd = min(colEnd, x1)
		}
		var sb strings.Builder
		for x := colStart; x <= colEnd; x++ {
			r, comb, w := m.snapCellAt(x, y)
			if w == 0 {
				continue
			}
			sb.WriteRune(r)
			for _, cr := range comb {
				sb.WriteRune(cr)
			}
		}
		lines = append(lines, strings.TrimRightFunc(sb.String(), unicode.IsSpace))
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func (m *WorkbenchModel) copyShellSelection() runtime.Cmd {
	txt := m.extractSelectedText()
	if strings.TrimSpace(txt) == "" {
		m.sel.active = false
		return nil
	}
	return m.copyText(txt)
}

func (m *WorkbenchModel) wordBoundsAt(rect layout.Rect, x, y int) (int, int) {
	isWord := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
	}
	if _, w0 := m.snapRuneAt(x, y); w0 == 0 && x > rect.X {
		x--
	}
	r0, w0 := m.snapRuneAt(x, y)
	if !isWord(r0) {
		if w0 == 2 && x+1 < rect.X+rect.W {
			return x, x + 1
		}
		return x, x
	}
	sx := x
	for sx > rect.X {
		prevX := sx - 1
		r, w := m.snapRuneAt(prevX, y)
		if w == 0 && prevX > rect.X {
			prevX--
			r, _ = m.snapRuneAt(prevX, y)
		}
		if !isWord(r) {
			break
		}
		sx = prevX
	}
	ex := x
	if w0 == 2 && ex+1 < rect.X+rect.W {
		ex++
	}
	maxX := rect.X + rect.W - 1
	for ex < maxX {
		r, w := m.snapRuneAt(ex+1, y)
		if w == 0 {
			ex++
			continue
		}
		if !isWord(r) {
			break
		}
		ex++
		if w == 2 && ex < maxX {
			ex++
		}
	}
	return sx, ex
}

func (m *WorkbenchModel) renderSelectionOverlay(c *render.Canvas) {
	if c == nil || !m.sel.active {
		return
	}
	rect := m.sel.paneRect
	x0, y0, x1, y1 := m.normalizedSelection()
	st := m.theme.SelectionStyle()
	for y := y0; y <= y1; y++ {
		if y < rect.Y || y >= rect.Y+rect.H {
			continue
		}
		colStart := rect.X
		colEnd := rect.X + rect.W - 1
		if y == y0 {
			colStart = max(colStart, x0)
		}
		if y == y1 {
			colEnd = min(colEnd, x1)
		}
		for x := colStart; x <= colEnd; x++ {
			c.StyleCell(x, y, st)
		}
	}
}
