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

	// 2. Bordered MultilineComposer.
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

	// 3. Conditional pending confirmation banner.
	if m.snap.PendingConfirm != nil && bottomY-y >= 3 {
		cH := min(3, bottomY-y)
		cRect := layout.Rect{X: bounds.X, Y: bottomY - cH, W: bounds.W, H: cH}
		m.renderConfirmBanner(canvas, cRect, *m.snap.PendingConfirm, th, ctx)
		bottomY = cRect.Y
	}

	// 4. Conditional running status, error, or slash command preview/notice bar.
	errBanner := strings.TrimSpace(m.errText)
	if errBanner == "" {
		errBanner = strings.TrimSpace(m.snap.LastError)
	}
	if m.isBusy() && bottomY-y >= 2 {
		sRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		bg := cardTintBG(th)
		canvas.Fill(sRect, ' ', tcell.StyleDefault.Background(bg))
		phase := m.activeRunPhase()
		elapsed := ""
		if sec := m.elapsedSeconds(); sec > 0 {
			elapsed = fmt.Sprintf(" (%ds)", sec)
		}
		line := fmt.Sprintf("%s %s%s · ^C stop", m.spinnerGlyph(ctx.ASCII), phase, elapsed)
		canvas.DrawTextEllipsis(sRect.X+1, sRect.Y, max(1, sRect.W-2), line, tcell.StyleDefault.Foreground(th.Info).Background(bg).Bold(true))
		bottomY--
	} else if errBanner != "" && bottomY-y >= 2 {
		eRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		canvas.Fill(eRect, ' ', tcell.StyleDefault.Foreground(th.Error).Background(cardTintBG(th)))
		canvas.DrawTextEllipsis(eRect.X+1, eRect.Y, max(1, eRect.W-2), "! "+errBanner, tcell.StyleDefault.Foreground(th.Error).Background(cardTintBG(th)).Bold(true))
		bottomY--
	} else if statusTxt, statusTone := m.composerStatusLine(ctx); statusTxt != "" && bottomY-y >= 2 {
		sRect := layout.Rect{X: bounds.X, Y: bottomY - 1, W: bounds.W, H: 1}
		canvas.Fill(sRect, ' ', th.PanelStyle())
		fg := th.TextMuted
		if statusTone != kit.ToneNeutral {
			fg = kit.ToneColor(statusTone, th)
		}
		canvas.DrawTextEllipsis(sRect.X+1, sRect.Y, max(1, sRect.W-2), statusTxt, tcell.StyleDefault.Foreground(fg).Background(th.Surface0))
		bottomY--
	}

	if compRect.H > 0 {
		m.renderComposerBox(canvas, compRect, th, ctx)
	}

	// 5. Transcript body.
	txRect := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: max(0, bottomY-y)}
	m.renderTranscript(canvas, txRect, th, ctx)

	// 6. Floating slash completion popup above the composer.
	if m.popupOpen && compRect.H > 0 {
		m.renderSlashPopup(canvas, bounds, compRect.Y, th, ctx)
	}
}

func (m *Model) renderTopBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1

	// Right-aligned minimal controls: [Terminal] (harness only), [Mode Pill], optional [Running Ns]
	if strings.EqualFold(m.snap.Driver, "harness") || m.snap.BackingPaneUID != "" {
		termTone := kit.ToneNeutral
		termActive := false
		if m.snap.BackingPaneUID != "" {
			termTone = kit.ToneInfo
			termActive = true
		}
		rx = m.drawBtn(c, rx, lx+12, rect.Y, "Terminal", termTone, termActive, m.btnID("terminal"), th, ctx)
		rx--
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
	rx = m.drawBtn(c, rx, lx+8, rect.Y, modeLbl, modeTone, mode == modeBypass, m.btnID("mode"), th, ctx)

	if m.isBusy() {
		runLbl := m.spinnerGlyph(ctx.ASCII) + " Running"
		if sec := m.elapsedSeconds(); sec > 0 {
			runLbl = fmt.Sprintf("%s %ds", runLbl, sec)
		}
		bw := kit.MeasureBadge(runLbl)
		if rx-1-bw > lx+8 {
			kit.DrawBadge(c, rx-1-bw, rect.Y, bw, runLbl, kit.ToneInfo, th)
			rx = rx - 1 - bw
		}
	}
	if !strings.EqualFold(m.snap.Driver, "harness") && m.snap.Usage != nil && m.snap.Usage.TotalPromptTokens() > 0 {
		pct := int(m.snap.Usage.CacheHitRatio()*100 + 0.5)
		cacheLbl := fmt.Sprintf("CACHE %d%%", pct)
		cacheTone := kit.ToneNeutral
		switch {
		case pct >= 60:
			cacheTone = kit.ToneSuccess
		case pct >= 25:
			cacheTone = kit.ToneWarning
		}
		bw := kit.MeasureBadge(cacheLbl)
		if rx-1-bw > lx+12 {
			kit.DrawBadge(c, rx-1-bw, rect.Y, bw, cacheLbl, cacheTone, th)
			rx = rx - 1 - bw
		}
	}

	// Left-aligned animated status glyph + title + concise subtitle.
	ind := m.StatusIndicator()
	if ind.Glyph != "" && lx+2 < rx {
		glyph := ind.Glyph
		if m.isBusy() {
			glyph = m.spinnerGlyph(ctx.ASCII)
		}
		c.DrawText(lx, rect.Y, 2, glyph+" ", tcell.StyleDefault.Foreground(toneFG(ind.Tone, th)).Background(th.Surface0))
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
		if m.isBusy() {
			boxTitle = m.spinnerGlyph(ctx.ASCII) + " " + m.activeRunPhase()
			if sec := m.elapsedSeconds(); sec > 0 {
				boxTitle += fmt.Sprintf(" · %ds", sec)
			}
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
