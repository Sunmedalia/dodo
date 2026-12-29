package bot

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func uiGlyph(ctx pane.Context, unicode, ascii string) string {
	if ctx.ASCII {
		return ascii
	}
	return unicode
}

func uiRune(ctx pane.Context, u, a rune) rune {
	if ctx.ASCII {
		return a
	}
	return u
}

func cardTintBG(th theme.Theme) tcell.Color {
	if th.Surface1 != th.Surface0 && th.Surface1 != tcell.ColorDefault {
		return th.Surface1
	}
	return th.Surface2
}

// View renders PaneBot: compact control bar, Markdown transcript, optional
// confirmation/error strips, bordered MultilineComposer, and footer hints.
func (m *Model) View(canvas *render.Canvas, hits *render.HitMap, ctx pane.Context) {
	if m == nil || canvas == nil {
		return
	}
	bounds := canvas.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	m.lastWidth = bounds.W
	m.lastHeight = bounds.H
	if m.mdCache != nil {
		m.mdCache.ASCII = ctx.ASCII
	}

	th := ctx.Theme
	if th.Name == "" {
		th = theme.DarkTheme()
	}

	m.hits.Clear()
	defer func() {
		if hits == nil {
			return
		}
		for _, t := range m.hits.Targets() {
			hits.Add(t)
		}
	}()

	canvas.Fill(bounds, ' ', th.BaseStyle())

	y := bounds.Y
	bottomY := bounds.Y + bounds.H

	// 1. Top bar (1 row) + optional divider.
	m.renderTopBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
	y++
	if bottomY-y >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, uiRune(ctx, '─', '-'), th.RuleStyle())
		y++
	}

	// 2. Bottom hint bar (1 row when space permits).
	if bottomY-y >= 5 {
		hintRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		m.renderHintBar(canvas, hintRect, th, ctx)
		bottomY--
	}

	// 3. Bordered MultilineComposer.
	var compRect layout.Rect
	if bottomY > y {
		compH := 3
		if bottomY-y <= 4 {
			compH = 1
		} else {
			textW := max(1, bounds.W-6)
			vlines := max(1, min(6, m.composer.VisualLineCount(textW)))
			compH = min(vlines+2, max(3, (bottomY-y)/2))
		}
		compRect = layout.Rect{X: bounds.X, Y: bottomY - compH, W: bounds.W, H: compH}
		m.composerRect = compRect
		bottomY = compRect.Y
	} else {
		m.composerRect = layout.Rect{}
	}

	// 4. Conditional pending confirmation banner.
	if m.snap.PendingConfirm != nil && bottomY-y >= 3 {
		cH := min(3, bottomY-y)
		cRect := layout.Rect{X: bounds.X, Y: bottomY - cH, W: bounds.W, H: cH}
		m.renderConfirmBanner(canvas, cRect, *m.snap.PendingConfirm, th, ctx)
		bottomY = cRect.Y
	}

	// 5. Conditional error or live-tool activity bar.
	errBanner := strings.TrimSpace(m.errText)
	if errBanner == "" {
		errBanner = strings.TrimSpace(m.snap.LastError)
	}
	if errBanner != "" && bottomY-y >= 2 {
		eRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		canvas.Fill(eRect, ' ', tcell.StyleDefault.Foreground(th.Error).Background(cardTintBG(th)))
		canvas.DrawTextEllipsis(eRect.X+1, eRect.Y, max(1, eRect.W-2), "! "+errBanner, tcell.StyleDefault.Foreground(th.Error).Background(cardTintBG(th)).Bold(true))
		bottomY--
	} else if (m.snap.Busy || m.sending) && m.liveToolNote != "" && bottomY-y >= 2 {
		sRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		canvas.Fill(sRect, ' ', th.PanelStyle())
		canvas.DrawTextEllipsis(sRect.X+1, sRect.Y, max(1, sRect.W-2), uiGlyph(ctx, "● ", "* ")+m.liveToolNote, th.InfoStyle())
		bottomY--
	}

	if compRect.H > 0 {
		m.renderComposerBox(canvas, compRect, th, ctx)
	}

	// 6. Transcript body.
	txRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: max(0, bottomY-y)}
	m.renderTranscript(canvas, txRect, th, ctx)
}

func (m *Model) renderTopBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1

	// Right-aligned controls: Config, Clear, Restart, [Terminal], [Mode Pill]
	rx = m.drawBtn(c, rx, lx+12, rect.Y, "Config", kit.ToneNeutral, false, m.btnID("config"), th, ctx)
	rx = m.drawBtn(c, rx-1, lx+12, rect.Y, "Clear", kit.ToneNeutral, false, m.btnID("clear"), th, ctx)
	rx = m.drawBtn(c, rx-1, lx+12, rect.Y, "Restart", kit.ToneNeutral, false, m.btnID("restart"), th, ctx)

	if strings.EqualFold(m.snap.Driver, "harness") || m.snap.BackingPaneUID != "" {
		termTone := kit.ToneNeutral
		termActive := false
		if m.snap.BackingPaneUID != "" {
			termTone = kit.ToneInfo
			termActive = true
		}
		rx = m.drawBtn(c, rx-1, lx+12, rect.Y, "Terminal", termTone, termActive, m.btnID("terminal"), th, ctx)
	}

	mode := m.effectivePermissionMode()
	modeLbl := modeLabelShort(mode)
	modeTone := kit.ToneWarning
	switch mode {
	case modeConfirm:
		modeTone = kit.ToneInfo
	case modeReadOnly:
		modeTone = kit.ToneNeutral
	}
	rx = m.drawBtn(c, rx-1, lx+8, rect.Y, modeLbl, modeTone, mode == modeBypass, m.btnID("mode"), th, ctx)

	// Left-aligned title + subtitle + optional self-pane coordinate.
	ind := m.StatusIndicator()
	if ind.Glyph != "" && lx+2 < rx {
		c.DrawText(lx, rect.Y, 2, ind.Glyph+" ", tcell.StyleDefault.Foreground(toneFG(ind.Tone, th)).Background(th.Surface0))
		lx += 2
	}
	title := m.Title()
	if lx < rx {
		w := c.DrawTextEllipsis(lx, rect.Y, rx-lx, title, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface0).Bold(true))
		lx += w
	}
	sub := m.headerSubtitle()
	if m.paneRef != "" {
		sub += " · " + m.paneRef
	}
	if sub != "" && lx+3 < rx {
		c.DrawTextEllipsis(lx, rect.Y, rx-lx, " · "+sub, tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0))
	}
}

func (m *Model) renderConfirmBanner(c *render.Canvas, rect layout.Rect, pc appport.BotPendingConfirm, th theme.Theme, ctx pane.Context) {
	bg := cardTintBG(th)
	c.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
	c.DrawVLine(rect.X, rect.Y, rect.H, uiRune(ctx, '┃', '|'), tcell.StyleDefault.Foreground(th.Warning).Background(bg))

	lx := rect.X + 2
	rx := rect.X + rect.W - 1
	rx = m.drawBtn(c, rx, lx+10, rect.Y, "Deny (n)", kit.ToneError, false, m.btnID("confirm_deny"), th, ctx)
	rx = m.drawBtn(c, rx-1, lx+10, rect.Y, "Allow (y)", kit.ToneSuccess, true, m.btnID("confirm_allow"), th, ctx)
	c.DrawTextEllipsis(lx, rect.Y, max(1, rx-lx-1), fmt.Sprintf("Confirm %s: %s", pc.ToolName, pc.Summary), tcell.StyleDefault.Foreground(th.Warning).Background(bg).Bold(true))

	if rect.H >= 2 && strings.TrimSpace(pc.Detail) != "" {
		c.DrawTextEllipsis(lx, rect.Y+1, max(1, rect.W-3), "args: "+strings.TrimSpace(pc.Detail), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}
}

func (m *Model) renderComposerBox(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	editorRect := rect
	if rect.W >= 6 && rect.H >= 3 {
		border := render.BorderRounded
		if ctx.ASCII {
			border = render.BorderASCII
		}
		boxTitle := ""
		if m.snap.Busy || m.sending {
			boxTitle = "Running · ^C to stop"
		}
		editorRect = c.DrawBox(rect, render.BoxOptions{
			Border:       border,
			Focused:      ctx.Focused,
			BorderStyle:  th.UnfocusedBorderStyle(),
			FocusedStyle: th.FocusedBorderStyle(),
			Fill:         true,
			FillStyle:    th.BaseStyle(),
			Title:        boxTitle,
			TitleStyle:   th.InfoStyle(),
		})
	}
	if editorRect.W <= 0 || editorRect.H <= 0 {
		return
	}
	m.composer.Focused = ctx.Focused
	m.composer.Prompt = uiGlyph(ctx, "› ", "> ")
	m.composer.Render(c, m.hits, editorRect, th)
}

func (m *Model) renderHintBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	status := "Ready"
	if m.snap.PendingConfirm != nil {
		status = "Waiting confirmation (y/n)"
	} else if m.snap.Busy || m.sending {
		status = "Streaming…"
	} else if m.snap.Driver == "harness" {
		status = "Harness (" + modeLabelShort(m.effectivePermissionMode()) + ")"
	}
	hints := fmt.Sprintf(" %s · Enter send · Shift+Enter newline · /mode · /terminal · ^C stop · ^L clear", status)
	c.DrawTextEllipsis(rect.X, rect.Y, rect.W, hints, th.MutedStyle())
}

func (m *Model) drawBtn(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, active bool, id string, th theme.Theme, ctx pane.Context) int {
	w := kit.MeasureButton(label)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	btnRect := layout.Rect{X: x, Y: y, W: w, H: 1}
	hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
	kit.DrawButton(c, m.hits, x, y, w, kit.ButtonSpec{
		ID:      id,
		Label:   label,
		Tone:    tone,
		Hovered: hovered,
		Active:  active,
		ZIndex:  15,
	}, th)
	return x
}

func toneFG(tone string, th theme.Theme) tcell.Color {
	switch tone {
	case "warning":
		return th.Warning
	case "error":
		return th.Error
	case "info":
		return th.Info
	case "success":
		return th.Success
	default:
		return th.TextMuted
	}
}
