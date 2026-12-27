package app

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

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
		runes := m.promptInput.Runes()
		cursor := m.promptInput.Cursor()
		cursorCol := render.MeasureWidth(string(runes[:cursor]))
		scrollX := m.promptInput.ScrollX()
		if cursorCol < scrollX {
			scrollX = cursorCol
		}
		if cursorCol >= scrollX+w {
			scrollX = cursorCol - w + 1
		}
		if scrollX < 0 {
			scrollX = 0
		}
		m.promptInput.SetScrollX(scrollX)
		drawClippedPromptText(body, x, inY, w, scrollX, string(runes), inSt)
		body.SetIMEAnchor(x+min(max(0, cursorCol-scrollX), max(0, w-1)), inY)
	})
}

func drawClippedPromptText(c *render.Canvas, x, y, maxW, scrollX int, text string, st tcell.Style) {
	if c == nil || maxW <= 0 || text == "" {
		return
	}
	col := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		gw := render.GraphemeWidth(str)
		if gw <= 0 {
			continue
		}
		if col+gw <= scrollX {
			col += gw
			continue
		}
		vis := col - scrollX
		if vis >= maxW {
			break
		}
		if vis < 0 {
			c.SetCell(x, y, ' ', st)
		} else if vis+gw > maxW {
			c.SetCell(x+vis, y, ' ', st)
			break
		} else {
			c.DrawText(x+vis, y, gw, str, st)
		}
		col += gw
	}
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
