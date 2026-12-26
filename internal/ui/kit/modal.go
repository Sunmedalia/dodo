package kit

import (
	"dodo/internal/core/layout"
	"dodo/internal/term/color"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const defaultModalZIndex = 100

// OverlayFrame is an alias for Modal.
type OverlayFrame = Modal

// Modal renders a centered floating dialog box with a dimmed backdrop,
// title/subtitle header, optional footer key hints, Esc dismissal, and
// HitBackdrop / HitModal Z-ordered hit targets.
type Modal struct {
	ID                string
	Title             string
	Subtitle          string
	FooterHints       []KeyHint
	Width             int
	Height            int
	WidthPct          int
	HeightPct         int
	MinWidth          int
	MinHeight         int
	MaxWidth          int
	MaxHeight         int
	Border            render.BorderStyle
	DimBackdrop       bool
	DismissOnBackdrop bool
	ZIndex            int

	lastBoxRect layout.Rect
}

// NewModal constructs a Modal with centered percentage sizing, dimmed backdrop,
// and Esc/backdrop dismissal enabled.
func NewModal(id, title string) *Modal {
	return &Modal{
		ID:                id,
		Title:             title,
		WidthPct:          64,
		HeightPct:         65,
		MinWidth:          32,
		MinHeight:         8,
		MaxWidth:          96,
		MaxHeight:         34,
		Border:            render.BorderRounded,
		DimBackdrop:       true,
		DismissOnBackdrop: true,
		ZIndex:            defaultModalZIndex,
	}
}

func (m *Modal) baseZ() int {
	if m.ZIndex <= 0 {
		return defaultModalZIndex
	}
	return m.ZIndex
}

// BodyZIndex returns the ZIndex that interactive widgets rendered inside the
// modal body should use so they win HitMap queries over HitModal and HitBackdrop.
func (m *Modal) BodyZIndex() int {
	if m == nil {
		return defaultModalZIndex + 2
	}
	return m.baseZ() + 2
}

// LastBoxRect returns the modal's outer rectangle computed during the most recent Render.
func (m *Modal) LastBoxRect() layout.Rect {
	if m == nil {
		return layout.Rect{}
	}
	return m.lastBoxRect
}

// ComputeRect calculates the centered, clamped outer rectangle inside parent.
func (m *Modal) ComputeRect(parent layout.Rect) layout.Rect {
	if m == nil || parent.W <= 0 || parent.H <= 0 {
		return layout.Rect{}
	}
	w := m.Width
	if w <= 0 {
		pct := m.WidthPct
		if pct <= 0 {
			pct = 64
		}
		w = parent.W * pct / 100
		if m.MinWidth > 0 && w < m.MinWidth {
			w = m.MinWidth
		}
		if m.MaxWidth > 0 && w > m.MaxWidth {
			w = m.MaxWidth
		}
	}
	h := m.Height
	if h <= 0 {
		pct := m.HeightPct
		if pct <= 0 {
			pct = 65
		}
		h = parent.H * pct / 100
		if m.MinHeight > 0 && h < m.MinHeight {
			h = m.MinHeight
		}
		if m.MaxHeight > 0 && h > m.MaxHeight {
			h = m.MaxHeight
		}
	}
	if w > parent.W {
		w = parent.W
	}
	if h > parent.H {
		h = parent.H
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return layout.Rect{
		X: parent.X + (parent.W-w)/2,
		Y: parent.Y + (parent.H-h)/2,
		W: w,
		H: h,
	}
}

// Render paints the backdrop, floating dialog box, optional footer key hints,
// registers HitBackdrop and HitModal targets in hm, and invokes renderBody
// inside the modal body sub-canvas. It returns the body Rect.
func (m *Modal) Render(
	c *render.Canvas,
	hm *render.HitMap,
	th theme.Theme,
	renderBody func(body *render.Canvas, hm *render.HitMap, rect layout.Rect),
) layout.Rect {
	if m == nil || c == nil {
		return layout.Rect{}
	}
	parent := c.Bounds()
	if parent.W <= 0 || parent.H <= 0 {
		return layout.Rect{}
	}

	z := m.baseZ()
	if m.DimBackdrop && !th.IsTransparent() {
		scrimBG := color.MixOKLab(th.Surface0, tcell.NewRGBColor(0, 0, 0), 0.45)
		scrimSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(scrimBG).Dim(true)
		c.Fill(parent, ' ', scrimSt)
	}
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
	elevSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	borderSt := tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg)
	titleSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	subSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)

	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:        m.Border,
		Focused:       true,
		BorderStyle:   borderSt,
		FocusedStyle:  borderSt,
		Fill:          true,
		FillStyle:     elevSt,
		Title:         m.Title,
		TitleStyle:    titleSt,
		Subtitle:      m.Subtitle,
		SubtitleStyle: subSt,
	})
	if inner.W <= 0 || inner.H <= 0 {
		return layout.Rect{}
	}

	bodyRect := inner
	if len(m.FooterHints) > 0 && inner.H >= 3 {
		divY := inner.Y + inner.H - 2
		footY := inner.Y + inner.H - 1
		divSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg)
		c.DrawHLine(inner.X, divY, inner.W, '─', divSt)
		footSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		c.Fill(layout.Rect{X: inner.X, Y: footY, W: inner.W, H: 1}, ' ', footSt)
		if inner.W > 2 {
			DrawKeyHints(c, inner.X+1, footY, inner.W-2, m.FooterHints, th)
		} else {
			DrawKeyHints(c, inner.X, footY, inner.W, m.FooterHints, th)
		}
		bodyRect.H -= 2
	}

	if renderBody != nil && bodyRect.W > 0 && bodyRect.H > 0 {
		renderBody(c.Sub(bodyRect), hm, bodyRect)
	}
	return bodyRect
}

// HandleKey returns true when Esc dismisses the modal.
func (m *Modal) HandleKey(ev *tcell.EventKey) (dismissed bool) {
	if m == nil || ev == nil {
		return false
	}
	return NormalizeKey(ev) == "escape"
}

// HandleMouse returns true when clicking the dimmed backdrop dismisses the modal.
func (m *Modal) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) (dismissed bool) {
	if m == nil || ev == nil || hm == nil || !m.DismissOnBackdrop {
		return false
	}
	if ev.Buttons()&tcell.ButtonPrimary == 0 {
		return false
	}
	x, y := ev.Position()
	target, ok := hm.Hit(x, y)
	if !ok {
		return false
	}
	return target.Kind == render.HitBackdrop && target.ID == m.ID
}
