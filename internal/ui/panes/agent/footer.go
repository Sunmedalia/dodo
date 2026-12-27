package agent

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// agentFooterHeight reserves 2 footer rows on narrow splits (< 60 cols) so model,
// permission mode, reasoning effort, and context metrics remain readable without
// stealing composer lines on very short panes.
func agentFooterHeight(width, availH int) int {
	if availH <= 2 {
		return 0
	}
	if width < 60 && availH >= 7 {
		return 2
	}
	return 1
}

// renderComposerFooter renders the Legacy-parity control & telemetry bar below
// the rounded composer:
//
//	model ▾ · mode ▾ · effort ▾   CTX 42%  CACHE 93%              48.2 tok/s
func (m *Model) renderComposerFooter(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	m.lastModelRect = layout.Rect{}
	m.lastModeRect = layout.Rect{}
	m.lastEffortRect = layout.Rect{}
	m.lastUsageRect = layout.Rect{}
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	c.Fill(rect, ' ', th.BaseStyle())

	metaY := rect.Y
	left := rect.X + 2
	right := rect.X + rect.W - 2
	if rect.W < 14 {
		left = rect.X
		right = rect.X + rect.W
	}
	fx := left
	maxFX := right
	if fx >= maxFX {
		return
	}

	caret := " ▾"
	dotSep := " · "
	showEffort := m.isNative || (!m.hasSnapshot && m.config != nil) || m.reasoningEffort != ""
	effortLbl := strings.TrimSpace(m.reasoningEffort)
	if effortLbl == "" {
		effortLbl = "Effort"
	}
	effortText := effortLbl + caret

	ctxVal, cacheVal, ctxStyle := m.agentUsageValues(th)
	speed := ""
	if m.outputTokensPerSecond > 0 && (!m.ecoLoaded || m.showTokenSpeed) {
		speed = fmt.Sprintf("%.1f tok/s", m.outputTokensPerSecond)
		if m.speedEstimated {
			speed = "~" + speed
		}
	}

	modeName := strings.TrimSpace(m.mode)
	if modeName == "" && m.isNative {
		modeName = "auto"
	}

	usageWidth := len("CTX ") + max(4, len(ctxVal)) + len("  CACHE 100%")
	required := 0
	if modeName != "" {
		required = render.MeasureWidth(modeName+caret) + 2
	}
	if rect.H > 1 {
		required = 0
		if showEffort {
			required = render.MeasureWidth(effortText) + 1
		}
	}

	// Anchor token speed to the bottom-right edge, independent of model/cache widths.
	speedW := render.MeasureWidth(speed)
	speedX := right - speedW
	if speed != "" && speedX-left >= required+len(ctxVal)+len(cacheVal)+6 {
		right = speedX - 3
		speedSt := tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0)
		c.DrawText(speedX, rect.Y+rect.H-1, speedW, speed, speedSt)
		if rect.H == 1 {
			maxFX = right
		}
	}

	if right-left < required+usageWidth {
		usageWidth = len("CTX ") + len(ctxVal) + len("  CACHE ") + len(cacheVal)
	}
	compactUsage := right-left < required+usageWidth
	if compactUsage {
		usageWidth = len(ctxVal) + len(cacheVal) + len("C K")
	}
	if rect.H == 1 && right-left >= usageWidth+required {
		maxFX -= usageWidth + 2
		if showEffort && maxFX-left >= render.MeasureWidth(effortText+dotSep+modeName+caret)+4 {
			maxFX -= render.MeasureWidth(effortText + dotSep)
		}
	}

	putStatic := func(text string, st tcell.Style) layout.Rect {
		if text == "" || fx >= maxFX {
			return layout.Rect{}
		}
		avail := maxFX - fx
		w := c.DrawTextEllipsis(fx, metaY, avail, text, st)
		if w <= 0 {
			return layout.Rect{}
		}
		seg := layout.Rect{X: fx, Y: metaY, W: w, H: 1}
		fx += w
		return seg
	}

	putInteractive := func(id, text string, maxW int, baseSt tcell.Style, kind headerDropdownKind) layout.Rect {
		if text == "" || fx >= maxFX {
			return layout.Rect{}
		}
		avail := maxFX - fx
		if maxW > 0 && maxW < avail {
			avail = maxW
		}
		w := min(render.MeasureWidth(text), avail)
		if w <= 0 {
			return layout.Rect{}
		}
		seg := layout.Rect{X: fx, Y: metaY, W: w, H: 1}
		active := m.dropdownKind == kind
		hovered := ctx.HasHover && seg.Contains(ctx.HoverX, ctx.HoverY)
		st := baseSt
		switch {
		case active:
			st = th.SelectionStyle()
		case hovered:
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		}
		drawnW := c.DrawTextEllipsis(fx, metaY, avail, text, st)
		if drawnW <= 0 {
			return layout.Rect{}
		}
		seg.W = drawnW
		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   seg,
				Kind:   render.HitButton,
				ID:     id,
				ZIndex: 15,
				Data:   headerDropdownHit{kind: kind},
			})
		}
		fx += drawnW
		return seg
	}

	// 1. Model dropdown pill.
	if m.model != "" || m.isNative || (!m.hasSnapshot && m.config != nil) {
		label := strings.TrimSpace(m.model)
		st := th.MutedStyle()
		if label == "" {
			label = "Select model"
			st = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0)
		}
		limit := maxFX - fx
		if modeName != "" {
			limit -= render.MeasureWidth(modeName + caret + dotSep)
		}
		if limit >= 4 {
			if render.MeasureWidth(label+caret) <= limit {
				label += caret
			}
			m.lastModelRect = putInteractive("agent:model:"+m.paneUID, label, limit, st, dropdownModel)
			if modeName != "" && fx < maxFX {
				putStatic(dotSep, th.MutedStyle())
			}
		}
	}

	// 2. Mode / Permission dropdown pill.
	if modeName != "" {
		modeSt := th.MutedStyle()
		if strings.EqualFold(modeName, "bypass") {
			modeSt = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0).Bold(true)
		}
		m.lastModeRect = putInteractive("agent:mode:"+m.paneUID, modeName+caret, 0, modeSt, dropdownMode)
	}

	// Wrap to second footer row on narrow splits.
	maxFX = right
	if rect.H > 1 {
		metaY++
		fx = left
	}

	// 3. Reasoning Effort dropdown pill.
	if showEffort {
		sep := dotSep
		if fx == left {
			sep = ""
		}
		if right-fx >= render.MeasureWidth(sep+effortText)+1+usageWidth || right-fx >= render.MeasureWidth(sep+effortText) {
			if sep != "" {
				putStatic(sep, th.MutedStyle())
			}
			m.lastEffortRect = putInteractive("agent:effort:"+m.paneUID, effortText, 0, th.MutedStyle(), dropdownEffort)
		}
	}

	// 4. Context Window & Cache utilization (clickable for Session details).
	if fx > left {
		gap := min(2, max(1, right-fx-usageWidth))
		fx += gap
	}
	usageStartX := fx
	usageActive := m.dropdownKind == dropdownUsage
	if !compactUsage && right-fx >= usageWidth {
		usageW := len("CTX ") + len(ctxVal) + len("  CACHE ") + len(cacheVal)
		usageRect := layout.Rect{X: usageStartX, Y: metaY, W: min(usageW, right-usageStartX), H: 1}
		hovered := ctx.HasHover && usageRect.Contains(ctx.HoverX, ctx.HoverY)
		lblSt, valSt, cSt := m.usageStyles(th, ctxStyle, hovered, usageActive)
		putStatic("CTX ", lblSt)
		putStatic(ctxVal, cSt)
		putStatic("  CACHE ", lblSt)
		putStatic(cacheVal, valSt)
		m.lastUsageRect = layout.Rect{X: usageStartX, Y: metaY, W: fx - usageStartX, H: 1}
	} else if right-fx >= len(ctxVal)+len(cacheVal)+3 {
		usageW := 1 + len(ctxVal) + 2 + len(cacheVal)
		usageRect := layout.Rect{X: usageStartX, Y: metaY, W: min(usageW, right-usageStartX), H: 1}
		hovered := ctx.HasHover && usageRect.Contains(ctx.HoverX, ctx.HoverY)
		lblSt, _, cSt := m.usageStyles(th, ctxStyle, hovered, usageActive)
		putStatic("C", lblSt)
		putStatic(ctxVal, cSt)
		putStatic(" K"+cacheVal, lblSt)
		m.lastUsageRect = layout.Rect{X: usageStartX, Y: metaY, W: fx - usageStartX, H: 1}
	}

	if m.lastUsageRect.W > 0 && hits != nil {
		hits.Add(render.HitTarget{
			Rect:   m.lastUsageRect,
			Kind:   render.HitButton,
			ID:     "agent:usage:" + m.paneUID,
			ZIndex: 15,
			Data:   headerDropdownHit{kind: dropdownUsage},
		})
	}
}

func (m *Model) usageStyles(th theme.Theme, ctxStyle tcell.Style, hovered, active bool) (lblSt, valSt, cSt tcell.Style) {
	switch {
	case active:
		sel := th.SelectionStyle()
		return sel, sel, sel
	case hovered:
		hov := tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
		return hov, hov, ctxStyle.Background(th.Surface2)
	default:
		return th.MutedStyle(), th.BaseStyle(), ctxStyle
	}
}

func (m *Model) effectiveContextWindow() int {
	if m.contextWindow > 0 {
		return m.contextWindow
	}
	return m.fallbackWindow
}

// agentUsageValues computes the Legacy-matched CTX% and CACHE% readouts.
func (m *Model) agentUsageValues(th theme.Theme) (ctxStr, cacheStr string, style tcell.Style) {
	style = th.BaseStyle()
	ctxStr = "-"
	if window := m.effectiveContextWindow(); window > 0 {
		pct := usageGaugePercent(m.lastPromptTokens, window)
		ctxStr = fmt.Sprintf("%d%%", pct)
		if m.lastPromptTokens > 0 && (m.promptEstimated || m.contextWindow == 0) {
			ctxStr = "~" + ctxStr
		}
		if pct >= 90 {
			style = tcell.StyleDefault.Foreground(th.Error).Background(th.Surface0)
		} else if pct >= 75 {
			style = tcell.StyleDefault.Foreground(th.Warning).Background(th.Surface0)
		}
	}
	cacheStr = "-"
	if !m.promptEstimated && m.lastPromptTokens > 0 {
		pct := usageGaugePercent(m.lastCacheRead, m.lastPromptTokens)
		cacheStr = fmt.Sprintf("%d%%", pct)
	}
	return ctxStr, cacheStr, style
}

func usageGaugePercent(used, total int) int {
	if used <= 0 || total <= 0 {
		return 0
	}
	pct := (used*100 + total/2) / total
	if used < total && pct >= 100 {
		return 99
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func formatCompactTokens(n int) string {
	if n <= 0 {
		return "0"
	}
	if n >= 999_500 {
		s := fmt.Sprintf("%.1f", float64(n)/1_000_000)
		return strings.TrimSuffix(s, ".0") + "M"
	}
	if n >= 100_000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	if n >= 1000 {
		s := fmt.Sprintf("%.1f", float64(n)/1000)
		return strings.TrimSuffix(s, ".0") + "k"
	}
	return fmt.Sprintf("%d", n)
}
