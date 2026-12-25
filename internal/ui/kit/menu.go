package kit

import (
	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const defaultMenuZIndex = 120

// MenuItem describes one selectable entry, section header, or divider in a ContextMenu.
type MenuItem struct {
	ID       string
	Label    string
	Detail   string
	Icon     string
	Shortcut string
	Tone     BadgeTone
	Checked  bool
	Divider  bool
	Header   bool
	Disabled bool
	Data     any
}

// MenuAction reports the outcome of a keyboard or mouse event on a ContextMenu.
type MenuAction struct {
	Handled   bool
	Confirmed bool
	Canceled  bool
	Item      MenuItem
}

type menuItemHit struct {
	menuID string
	index  int
}

// ContextMenu renders an anchored floating popup menu with transparent native
// interior, crisp rounded borders, mouse hover highlights, keyboard navigation,
// and click-outside dismissal.
type ContextMenu struct {
	ID         string
	Title      string
	Items      []MenuItem
	AnchorX    int
	AnchorY    int
	OpenUpward bool
	MinWidth   int
	MaxWidth   int
	MaxHeight  int
	Selected   int
	Hovered    int
	Scroll     int
	ZIndex     int

	lastBoxRect      layout.Rect
	ensureSelVisible bool
}

// NewContextMenu constructs a ContextMenu with sensible defaults.
func NewContextMenu(id string) *ContextMenu {
	return &ContextMenu{
		ID:        id,
		MinWidth:  16,
		MaxWidth:  42,
		MaxHeight: 18,
		Selected:  -1,
		Hovered:   -1,
		ZIndex:    defaultMenuZIndex,
	}
}

// Open configures the menu anchor, items, and initial selection.
func (m *ContextMenu) Open(title string, anchorX, anchorY int, openUpward bool, items []MenuItem) {
	if m == nil {
		return
	}
	m.Title = title
	m.AnchorX = anchorX
	m.AnchorY = anchorY
	m.OpenUpward = openUpward
	m.Items = append([]MenuItem(nil), items...)
	m.Hovered = -1
	m.Scroll = 0
	m.Selected = m.initialSelection()
	m.ensureSelVisible = true
}

// SetItems updates the active menu's items in place (e.g., when async dropdown data arrives).
func (m *ContextMenu) SetItems(items []MenuItem) {
	if m == nil {
		return
	}
	m.Items = append([]MenuItem(nil), items...)
	m.Hovered = -1
	m.Scroll = 0
	m.Selected = m.initialSelection()
	m.ensureSelVisible = true
}

// LastBoxRect returns the menu outer rectangle computed during the most recent Render.
func (m *ContextMenu) LastBoxRect() layout.Rect {
	if m == nil {
		return layout.Rect{}
	}
	return m.lastBoxRect
}

func (m *ContextMenu) baseZ() int {
	if m.ZIndex <= 0 {
		return defaultMenuZIndex
	}
	return m.ZIndex
}

func (m *ContextMenu) isSelectable(idx int) bool {
	if idx < 0 || idx >= len(m.Items) {
		return false
	}
	it := m.Items[idx]
	return !it.Divider && !it.Header && !it.Disabled
}

func (m *ContextMenu) initialSelection() int {
	for i, it := range m.Items {
		if it.Checked && m.isSelectable(i) {
			return i
		}
	}
	return m.firstSelectable()
}

func (m *ContextMenu) firstSelectable() int {
	for i := range m.Items {
		if m.isSelectable(i) {
			return i
		}
	}
	return -1
}

func (m *ContextMenu) moveSelection(delta int) {
	n := len(m.Items)
	if n == 0 || delta == 0 {
		return
	}
	cur := m.Selected
	if cur < 0 || cur >= n {
		if delta > 0 {
			m.Selected = m.firstSelectable()
			m.ensureSelVisible = true
		} else {
			for i := n - 1; i >= 0; i-- {
				if m.isSelectable(i) {
					m.Selected = i
					m.ensureSelVisible = true
					return
				}
			}
		}
		return
	}
	for step := 1; step <= n; step++ {
		cand := (cur + delta*step + n*step) % n
		if m.isSelectable(cand) {
			m.Selected = cand
			m.ensureSelVisible = true
			return
		}
	}
}

// ComputeRect calculates the clamped floating rectangle anchored at (AnchorX, AnchorY).
func (m *ContextMenu) ComputeRect(parent layout.Rect) layout.Rect {
	if m == nil || parent.W <= 0 || parent.H <= 0 {
		return layout.Rect{}
	}
	w := m.MinWidth
	if w < 14 {
		w = 14
	}
	if m.Title != "" {
		w = max(w, render.MeasureWidth(m.Title)+6)
	}
	for _, it := range m.Items {
		if it.Divider {
			continue
		}
		rowW := 4 + render.MeasureWidth(it.Label)
		if it.Icon != "" {
			rowW += render.MeasureWidth(it.Icon) + 1
		} else if it.Checked {
			rowW += 2
		}
		if it.Detail != "" {
			rowW += render.MeasureWidth(it.Detail) + 2
		}
		if it.Shortcut != "" {
			rowW += render.MeasureWidth(it.Shortcut) + 3
		}
		if rowW > w {
			w = rowW
		}
	}
	if m.MaxWidth > 0 && w > m.MaxWidth {
		w = m.MaxWidth
	}
	if w > parent.W {
		w = parent.W
	}

	h := len(m.Items) + 2
	if h < 3 {
		h = 3
	}
	if m.MaxHeight > 0 && h > m.MaxHeight {
		h = m.MaxHeight
	}
	if h > parent.H {
		h = parent.H
	}

	x := m.AnchorX
	if x+w > parent.X+parent.W {
		x = parent.X + parent.W - w
	}
	if x < parent.X {
		x = parent.X
	}

	var y int
	if m.OpenUpward {
		y = m.AnchorY - h
		if y < parent.Y {
			y = m.AnchorY + 1
		}
	} else {
		y = m.AnchorY
		if y+h > parent.Y+parent.H {
			y = m.AnchorY - h
		}
	}
	if y+h > parent.Y+parent.H {
		y = parent.Y + parent.H - h
	}
	if y < parent.Y {
		y = parent.Y
	}

	return layout.Rect{X: x, Y: y, W: w, H: h}
}

// Render paints the floating context menu and registers backdrop & item hit targets.
func (m *ContextMenu) Render(c *render.Canvas, hm *render.HitMap, th theme.Theme) layout.Rect {
	if m == nil || c == nil {
		return layout.Rect{}
	}
	parent := c.Bounds()
	if parent.W <= 0 || parent.H <= 0 {
		return layout.Rect{}
	}
	z := m.baseZ()
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   parent,
			Kind:   render.HitBackdrop,
			ID:     m.ID,
			ZIndex: z,
		})
	}

	boxRect := m.ComputeRect(parent)
	m.lastBoxRect = boxRect
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   boxRect,
			Kind:   render.HitModal,
			ID:     m.ID,
			ZIndex: z + 1,
		})
	}

	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	borderSt := tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg)
	titleSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)

	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       render.BorderRounded,
		Focused:      true,
		BorderStyle:  borderSt,
		FocusedStyle: borderSt,
		Fill:         true,
		FillStyle:    fillSt,
		Title:        m.Title,
		TitleStyle:   titleSt,
	})
	if inner.W <= 0 || inner.H <= 0 {
		return boxRect
	}

	hasSB := len(m.Items) > inner.H && inner.W >= 10
	contentW := inner.W
	if hasSB {
		contentW--
	}
	maxScroll := max(0, len(m.Items)-inner.H)
	if m.Scroll > maxScroll {
		m.Scroll = maxScroll
	}
	if m.Scroll < 0 {
		m.Scroll = 0
	}
	if m.ensureSelVisible && m.Selected >= 0 && m.Selected < len(m.Items) {
		if m.Selected < m.Scroll {
			m.Scroll = m.Selected
		} else if m.Selected >= m.Scroll+inner.H {
			m.Scroll = m.Selected - inner.H + 1
		}
	}
	m.ensureSelVisible = false

	innerCanvas := c.Sub(inner)
	for vi := 0; vi < inner.H && m.Scroll+vi < len(m.Items); vi++ {
		i := m.Scroll + vi
		it := m.Items[i]
		rowY := inner.Y + vi
		rowRect := layout.Rect{X: inner.X, Y: rowY, W: contentW, H: 1}
		if it.Divider {
			innerCanvas.DrawHLine(inner.X, rowY, contentW, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg))
			continue
		}
		if it.Header {
			hdrSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg).Bold(true)
			if contentW <= 2 {
				innerCanvas.DrawTextEllipsis(inner.X, rowY, contentW, it.Label, hdrSt)
			} else {
				innerCanvas.DrawTextEllipsis(inner.X+1, rowY, contentW-2, it.Label, hdrSt)
			}
			continue
		}

		active := i == m.Selected
		hovered := i == m.Hovered
		rowBG := bg
		rowSt := fillSt
		switch {
		case it.Disabled:
			rowSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		case active:
			rowBG = th.SurfaceAccent
			rowSt = th.SelectionStyle()
		case hovered:
			rowBG = th.Surface2
			rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		}
		c.Fill(rowRect, ' ', rowSt)

		x := inner.X
		endX := inner.X + contentW
		if active {
			c.SetCell(x, rowY, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		} else {
			c.SetCell(x, rowY, ' ', rowSt)
		}
		x++

		if it.Shortcut != "" {
			sw := render.MeasureWidth(it.Shortcut)
			if endX-x > sw+3 {
				shortSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
				if active {
					shortSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
				}
				c.DrawText(endX-sw-1, rowY, sw, it.Shortcut, shortSt)
				endX -= sw + 2
			}
		}

		icon := it.Icon
		if icon == "" && it.Checked {
			icon = "✓"
		}
		if icon != "" && x < endX {
			icFG := th.TextMuted
			switch {
			case it.Disabled:
				icFG = th.TextMuted
			case it.Checked:
				icFG = th.Accent
			case (active || hovered) && it.Tone == ToneError:
				icFG = th.Error
			case active || hovered:
				icFG = th.TextPrimary
			}
			icSt := tcell.StyleDefault.Foreground(icFG).Background(rowBG)
			if active || it.Checked {
				icSt = icSt.Bold(true)
			}
			x += c.DrawTextEllipsis(x, rowY, endX-x, icon, icSt)
			if x < endX {
				c.SetCell(x, rowY, ' ', rowSt)
				x++
			}
		}

		if x < endX {
			lblSt := rowSt
			if it.Tone == ToneError && !it.Disabled && (active || hovered) {
				lblSt = tcell.StyleDefault.Foreground(th.Error).Background(rowBG).Bold(active)
			}
			lw := c.DrawTextEllipsis(x, rowY, endX-x, it.Label, lblSt)
			x += lw
			if it.Detail != "" && x+2 < endX {
				detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
				c.DrawTextEllipsis(x+1, rowY, endX-x-1, it.Detail, detSt)
			}
		}

		if hm != nil && !it.Disabled {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     m.ID + ":item:" + it.ID,
				Index:  i,
				Data:   menuItemHit{menuID: m.ID, index: i},
				ZIndex: z + 2,
			})
		}
	}

	if hasSB {
		sbRect := layout.Rect{X: inner.X + contentW, Y: inner.Y, W: 1, H: inner.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg)
		c.DrawScrollbar(sbRect, len(m.Items), inner.H, m.Scroll, trackSt, thumbSt)
	}
	return boxRect
}

// HandleKey processes Up/Down/j/k/Enter/Esc on the context menu.
func (m *ContextMenu) HandleKey(ev *tcell.EventKey) MenuAction {
	if m == nil || ev == nil {
		return MenuAction{}
	}
	switch NormalizeKey(ev) {
	case "escape", "q":
		return MenuAction{Handled: true, Canceled: true}
	case "up", "k":
		m.moveSelection(-1)
		return MenuAction{Handled: true}
	case "down", "j":
		m.moveSelection(1)
		return MenuAction{Handled: true}
	case "enter", "space":
		if m.isSelectable(m.Selected) {
			return MenuAction{Handled: true, Confirmed: true, Item: m.Items[m.Selected]}
		}
		return MenuAction{Handled: true}
	}
	return MenuAction{}
}

// HandleMouse updates hover state on motion and confirms/cancels on primary click.
func (m *ContextMenu) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) MenuAction {
	if m == nil || ev == nil || hm == nil {
		return MenuAction{}
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		if m.Scroll > 0 {
			m.Scroll--
		}
		return MenuAction{Handled: true}
	}
	if btns&tcell.WheelDown != 0 {
		maxScroll := max(0, len(m.Items)-max(1, m.lastBoxRect.H-2))
		if m.Scroll < maxScroll {
			m.Scroll++
		}
		return MenuAction{Handled: true}
	}
	target, ok := hm.Hit(x, y)

	if btns&tcell.ButtonPrimary == 0 {
		if ok {
			if hit, isMenu := target.Data.(menuItemHit); isMenu && hit.menuID == m.ID && m.isSelectable(hit.index) {
				if m.Hovered != hit.index || m.Selected != hit.index {
					m.Hovered = hit.index
					m.Selected = hit.index
					return MenuAction{Handled: true}
				}
				return MenuAction{}
			}
		}
		if m.Hovered != -1 {
			m.Hovered = -1
			return MenuAction{Handled: true}
		}
		return MenuAction{}
	}

	if !ok {
		return MenuAction{Handled: true, Canceled: true}
	}
	if hit, isMenu := target.Data.(menuItemHit); isMenu && hit.menuID == m.ID && m.isSelectable(hit.index) {
		m.Selected = hit.index
		return MenuAction{Handled: true, Confirmed: true, Item: m.Items[hit.index]}
	}
	if target.Kind == render.HitBackdrop && target.ID == m.ID {
		return MenuAction{Handled: true, Canceled: true}
	}
	return MenuAction{Handled: true}
}
