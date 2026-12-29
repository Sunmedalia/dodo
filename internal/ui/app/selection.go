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

	// Deferred click-on-release for non-terminal panes so plain drag-selection
	// over clickable lines/headers never misfires before a drag starts.
	pendingPress    *tcell.EventMouse
	pendingPressUID string

	// Accumulated off-screen lines captured when edge-drag autoscrolling past
	// the top/bottom of paneRect so long drag selections don't drop scrolled text.
	scrolledAbove []string
	scrolledBelow []string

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
	m.sel.pendingPress = nil
	m.sel.pendingPressUID = ""
	m.sel.scrolledAbove = nil
	m.sel.scrolledBelow = nil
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

type selectionViewportProvider interface {
	SelectionViewport() layout.Rect
}

func (m *WorkbenchModel) selectionPaneRect(uid string) layout.Rect {
	if r, ok := m.paneRects[uid]; ok && r.W > 0 && r.H > 0 {
		return r
	}
	return m.mainRect
}

// selectionViewportRect clips shell text selection to the scrollable content
// viewport inside uid (e.g. excluding Agent/Group composer & footer strips).
func (m *WorkbenchModel) selectionViewportRect(uid string, pressY int) layout.Rect {
	rect := m.selectionPaneRect(uid)
	if rect.W <= 0 || rect.H <= 0 {
		return rect
	}
	if pm := m.panes[uid]; pm != nil {
		if vp, ok := pm.(selectionViewportProvider); ok {
			if vr := vp.SelectionViewport(); vr.W > 0 && vr.H > 0 && vr.Contains(vr.X, pressY) {
				return clampRect(vr, rect)
			}
		}
	}
	// Clip above composer/footer hit targets when drag originates in the transcript body.
	if info := m.lookupPaneInfo(uid); info != nil {
		kind := canonicalKind(info.Kind)
		if kind == "agent" || kind == "group" || kind == "bot" {
			cutY := rect.Y + rect.H
			for _, tgt := range m.hits.Targets() {
				if tgt.Rect.Y <= pressY || tgt.Rect.Y >= cutY {
					continue
				}
				if !rect.Contains(tgt.Rect.X, tgt.Rect.Y) {
					continue
				}
				lowID := strings.ToLower(tgt.ID)
				if strings.Contains(lowID, "composer") || strings.Contains(lowID, "footer") || strings.Contains(lowID, "input") {
					cutY = tgt.Rect.Y
				}
			}
			if cutY > rect.Y && cutY < rect.Y+rect.H {
				rect.H = cutY - rect.Y
			}
		}
	}
	return rect
}

func (m *WorkbenchModel) isInteractiveInnerHit(x, y int) bool {
	tgt, ok := m.hits.Hit(x, y)
	if !ok {
		return false
	}
	switch tgt.Kind {
	case render.HitButton:
		// Exempt CodeView lines (:line), Agent tool/thinking toggle headers,
		// and Group timeline body selection targets (:tlsel:) so plain
		// drag-selection and double/triple-click copy work across content;
		// deferred click-on-release handles simple clicks cleanly.
		if strings.HasSuffix(tgt.ID, ":line") || strings.HasPrefix(tgt.ID, "agent:toggle:") || strings.Contains(tgt.ID, ":tlsel:") {
			return false
		}
		return true
	case render.HitTab, render.HitTermTab, render.HitStatusPill, render.HitScrollTrack, render.HitDivider, render.HitSidebarEdge, render.HitSidebarItem, render.HitBackdrop, render.HitModal:
		return true
	}
	return false
}

func (m *WorkbenchModel) beginShellSelectionPress(uid string, x, y int, mods tcell.ModMask) runtime.Cmd {
	rect := m.selectionViewportRect(uid, y)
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
	m.sel.scrolledAbove = nil
	m.sel.scrolledBelow = nil

	if m.sel.clickCount == 2 {
		sx, ex := m.wordBoundsAt(rect, x, y)
		m.sel.armed = false
		m.sel.active = true
		m.sel.dragging = false
		m.sel.pendingPress = nil
		m.sel.pendingPressUID = ""
		m.sel.startX, m.sel.startY = sx, y
		m.sel.endX, m.sel.endY = ex, y
		return m.copyShellSelection()
	}
	if m.sel.clickCount >= 3 {
		m.sel.clickCount = 0
		m.sel.armed = false
		m.sel.active = true
		m.sel.dragging = false
		m.sel.pendingPress = nil
		m.sel.pendingPressUID = ""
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

func (m *WorkbenchModel) snapshotRowText(rect layout.Rect, y, colStart, colEnd int) string {
	if y < rect.Y || y >= rect.Y+rect.H {
		return ""
	}
	colStart = max(rect.X, colStart)
	colEnd = min(rect.X+rect.W-1, colEnd)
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
	return strings.TrimRightFunc(sb.String(), unicode.IsSpace)
}

func (m *WorkbenchModel) updateShellSelectionDrag(x, y int) runtime.Cmd {
	if !m.sel.armed && !m.sel.dragging {
		return nil
	}
	rect := m.sel.paneRect
	var scrollCmd runtime.Cmd
	if m.sel.dragging {
		if y < rect.Y {
			// Preserve bottom-most selected edge line before viewport scrolls upward.
			if m.sel.startY >= rect.Y+rect.H-1 {
				line := m.snapshotRowText(rect, rect.Y+rect.H-1, rect.X, m.sel.startX)
				if len(m.sel.scrolledBelow) == 0 || m.sel.scrolledBelow[0] != line {
					m.sel.scrolledBelow = append([]string{line}, m.sel.scrolledBelow...)
				}
				m.sel.startX = rect.X + rect.W - 1
			} else {
				m.sel.startY = min(rect.Y+rect.H-1, m.sel.startY+1)
			}
			scrollCmd = m.forwardToPaneUID(m.sel.paneUID, runtime.MouseMsg{
				EventMouse: tcell.NewEventMouse(rect.X, rect.Y, tcell.WheelUp, tcell.ModNone),
			})
		} else if y >= rect.Y+rect.H {
			// Preserve top-most selected anchor line before viewport scrolls downward.
			if m.sel.startY <= rect.Y {
				line := m.snapshotRowText(rect, rect.Y, m.sel.startX, rect.X+rect.W-1)
				if len(m.sel.scrolledAbove) == 0 || m.sel.scrolledAbove[len(m.sel.scrolledAbove)-1] != line {
					m.sel.scrolledAbove = append(m.sel.scrolledAbove, line)
				}
				m.sel.startX = rect.X
			} else {
				m.sel.startY = max(rect.Y, m.sel.startY-1)
			}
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
		m.sel.pendingPress = nil
		m.sel.pendingPressUID = ""
	}
	m.sel.endX = cx
	m.sel.endY = cy
	return scrollCmd
}

func (m *WorkbenchModel) finishShellSelection() runtime.Cmd {
	wasDragging := m.sel.dragging
	m.sel.armed = false
	m.sel.dragging = false
	m.sel.pendingPress = nil
	m.sel.pendingPressUID = ""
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
	lines := make([]string, 0, len(m.sel.scrolledAbove)+(y1-y0+1)+len(m.sel.scrolledBelow))
	lines = append(lines, m.sel.scrolledAbove...)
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
		lines = append(lines, m.snapshotRowText(rect, y, colStart, colEnd))
	}
	lines = append(lines, m.sel.scrolledBelow...)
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
