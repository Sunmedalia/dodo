package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"

	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderPaneHeaderBar(
	c *render.Canvas,
	hm *render.HitMap,
	info appport.PaneInfo,
	pm pane.Model,
	rect layout.Rect,
	focused bool,
	zoomed bool,
	baseZ int,
) {
	th := m.theme
	hGlyph := '─'
	if m.opts.ASCII {
		hGlyph = '-'
	}
	lineSt := th.DividerStyle(false)
	if focused {
		lineSt = th.FocusedBorderStyle()
	}
	c.DrawHLine(rect.X, rect.Y, rect.W, hGlyph, lineSt)

	hasLeftLine := rect.X > m.mainRect.X || m.sidebarEdgeRect.W > 0
	stacked := rect.Y > m.mainRect.Y

	titleStartX := rect.X + 1
	if !hasLeftLine && rect.W >= 10 {
		titleStartX = rect.X + 2
	}
	if titleStartX >= rect.X+rect.W {
		titleStartX = rect.X
	}

	rightX := rect.X + rect.W
	if rightX > titleStartX+4 {
		rightX-- // keep rightmost cell clear for rounded corner (╮/╯) or connecting rule
	}

	// Reveal symmetric 3-cell action icons only on the focused pane or when hovering the header.
	headerHovered := m.overlay == overlayNone && m.hasHover && rect.Contains(m.hoverX, m.hoverY)
	if focused || headerHovered || zoomed {
		drawIcon := func(id, glyph string, tone kit.BadgeTone, active bool) {
			bw := paneIconButtonWidth(glyph)
			if rightX-bw < titleStartX+4 {
				return
			}
			rightX -= bw
			m.drawPaneIconButton(c, hm, rightX, rect.Y, id, glyph, tone, active, baseZ+25)
		}
		zoomGlyph := m.asciiGlyph("□", "Z")
		if zoomed {
			zoomGlyph = m.asciiGlyph("❐", "R")
		}
		drawIcon("pane:close:"+info.UID, m.asciiGlyph("×", "x"), kit.ToneError, false)
		if info.OwnerGroupID != "" || info.OwnerBotID != "" {
			drawIcon("pane:hide:"+info.UID, m.asciiGlyph("◌", "h"), kit.ToneInfo, false)
		}
		drawIcon("pane:zoom:"+info.UID, zoomGlyph, kit.ToneWarning, zoomed)
		drawIcon("pane:split_h:"+info.UID, m.asciiGlyph("⊟", "="), kit.ToneNeutral, false)
		drawIcon("pane:split_v:"+info.UID, m.asciiGlyph("◫", "|"), kit.ToneNeutral, false)
	}

	titleLimitX := rightX
	if stacked && titleLimitX-titleStartX >= 14 {
		titleLimitX -= 4 // preserve a visible draggable horizontal resize handle on stacked panes
	} else if titleLimitX-titleStartX >= 8 {
		titleLimitX--
	}

	// Embedded title pill: leading space + status light / kind glyph + clean title + optional badge + trailing space.
	x := titleStartX
	if x < titleLimitX {
		c.SetCell(x, rect.Y, ' ', th.BaseStyle())
		x++
	}
	ind, hasInd := m.paneHeaderStatus(info, pm)
	if hasInd {
		glyphFG := statusToneColor(ind.Tone, th)
		if x+2 <= titleLimitX {
			st := th.StatusChipStyle(glyphFG)
			if ind.Tone == "warning" || ind.Tone == "error" {
				st = st.Bold(true)
			}
			c.DrawText(x, rect.Y, 2, ind.Glyph+" ", st)
			x += 2
		}
	} else {
		glyph := m.paneGlyph(info.Kind)
		glyphFG := th.TextMuted
		if focused {
			glyphFG = th.TextSecondary
		}
		if x+2 <= titleLimitX {
			c.DrawText(x, rect.Y, 2, glyph+" ", tcell.StyleDefault.Foreground(glyphFG).Background(th.Surface0))
			x += 2
		}
	}

	title := displayPaneTitle(info, pm)
	if x < titleLimitX {
		titleSt := th.MutedStyle()
		if focused {
			titleSt = th.BaseStyle().Bold(true)
		}
		x += c.DrawTextEllipsis(x, rect.Y, titleLimitX-x, title, titleSt)
	}

	badgeText := ""
	badgeSt := th.MutedStyle()
	isAgentKind := strings.EqualFold(strings.TrimSpace(info.Kind), "agent")
	if pm != nil && !isAgentKind {
		if b := strings.TrimSpace(pm.Badge()); b != "" {
			badgeText = b
			if strings.Contains(b, "⚠") || strings.Contains(b, "COPY") {
				badgeSt = th.WarningStyle().Bold(true)
			} else if strings.Contains(b, "error") || strings.Contains(b, "EXITED") {
				badgeSt = th.ErrorStyle()
			} else if strings.Contains(b, "thinking") {
				badgeSt = th.InfoStyle()
			}
		}
	}
	if badgeText == "" && !focused && m.unreadDone[info.UID] != "" {
		badgeText = m.asciiGlyph("✓ done", "+ done")
		badgeSt = th.SuccessStyle().Bold(true)
	}
	if badgeText == "" && hasInd && ind.Label != "" {
		badgeText = ind.Label
		badgeSt = th.StatusChipStyle(statusToneColor(ind.Tone, th))
		if ind.Tone == "warning" || ind.Tone == "error" {
			badgeSt = badgeSt.Bold(true)
		}
	}
	if badgeText != "" && x+3 < titleLimitX {
		x += c.DrawTextEllipsis(x, rect.Y, titleLimitX-x, " · "+badgeText, badgeSt)
	}
	if x > titleStartX && x < rightX {
		c.SetCell(x, rect.Y, ' ', th.BaseStyle())
		x++
	}

	if hm != nil {
		hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: max(1, rightX-rect.X), H: 1}
		if stacked {
			// On stacked panes, limit pane-drag hit target to the title pill so the trailing
			// horizontal border rule remains directly draggable as the vertical split divider.
			hdrRect = layout.Rect{X: titleStartX, Y: rect.Y, W: max(1, x-titleStartX), H: 1}
		}
		hm.Add(render.HitTarget{
			Rect:   hdrRect,
			Kind:   render.HitButton,
			ID:     "pane:header:" + info.UID,
			Data:   info.UID,
			ZIndex: baseZ + 22,
		})
	}
}

func paneIconButtonWidth(glyph string) int {
	gw := render.MeasureWidth(glyph)
	if gw < 1 {
		gw = 1
	}
	return gw + 2
}

// drawPaneIconButton renders a symmetric 3-cell icon button (" " + glyph + " ")
// with identical optical spacing at rest and a centered Surface2 hover highlight.
func (m *WorkbenchModel) drawPaneIconButton(
	c *render.Canvas,
	hm *render.HitMap,
	x, y int,
	id, glyph string,
	tone kit.BadgeTone,
	active bool,
	zIndex int,
) {
	th := m.theme
	gw := max(1, render.MeasureWidth(glyph))
	bw := gw + 2
	hovered := m.hoverHitID == id
	st := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	switch {
	case active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case hovered:
		fg := th.TextPrimary
		if tone == kit.ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	}
	c.DrawText(x, y, bw, " "+glyph+" ", st)
	if hm != nil && id != "" {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: bw, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: zIndex,
		})
	}
}

func compactIconWidth(glyph string) int {
	gw := render.MeasureWidth(glyph)
	if gw < 1 {
		gw = 1
	}
	return gw + 1
}

// drawCompactIconButton renders a quiet 2-cell icon button (" " + glyph) with
// muted ink at rest and a crisp Surface2 highlight on hover.
func (m *WorkbenchModel) drawCompactIconButton(
	c *render.Canvas,
	hm *render.HitMap,
	x, y int,
	id, glyph string,
	tone kit.BadgeTone,
	active bool,
	zIndex int,
) {
	th := m.theme
	gw := max(1, render.MeasureWidth(glyph))
	bw := gw + 1
	hovered := m.hoverHitID == id
	st := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface0)
	switch {
	case active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case hovered:
		fg := th.TextPrimary
		if tone == kit.ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	}
	c.SetCell(x, y, ' ', th.BaseStyle())
	c.DrawText(x+1, y, gw, glyph, st)
	if hm != nil && id != "" {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: bw, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			ZIndex: zIndex,
		})
	}
}

func (m *WorkbenchModel) paneHeaderStatus(info appport.PaneInfo, pm pane.Model) (pane.StatusIndicator, bool) {
	if info.OwnerBotID != "" {
		return pane.StatusIndicator{Glyph: "◈", Label: "Bot PTY", Tone: "info"}, true
	}
	if sp, ok := pm.(pane.StatusIndicatorProvider); ok {
		ind := sp.StatusIndicator()
		if ind.Glyph != "" {
			return ind, true
		}
	}
	kind := strings.ToLower(strings.TrimSpace(info.Kind))
	if kind == "agent" {
		if isPaneWaitingApproval(info) {
			lbl := "approval"
			if info.PendingPermissions > 1 {
				lbl = fmt.Sprintf("approval (%d)", info.PendingPermissions)
			}
			return pane.StatusIndicator{Glyph: "⚠", Label: lbl, Tone: "warning"}, true
		}
		if isPaneRunning(info) {
			return pane.StatusIndicator{Glyph: "◐", Label: "thinking", Tone: "info"}, true
		}
		if isPaneError(info) {
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		}
		return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
	}
	if (kind == "terminal" || kind == "term" || kind == "shell") && strings.TrimSpace(info.ExternalAgent) != "" {
		switch {
		case isPaneWaitingApproval(info):
			return pane.StatusIndicator{Glyph: "⚠", Label: "approval", Tone: "warning"}, true
		case isPaneRunning(info):
			return pane.StatusIndicator{Glyph: "◐", Label: "running", Tone: "info"}, true
		case isPaneError(info):
			return pane.StatusIndicator{Glyph: "✗", Label: "error", Tone: "error"}, true
		default:
			return pane.StatusIndicator{Glyph: "●", Tone: "success"}, true
		}
	}
	return pane.StatusIndicator{}, false
}

func (m *WorkbenchModel) renderEmptyMain(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	c.Fill(rect, ' ', th.BaseStyle())
	cy := rect.Y + rect.H/2
	cx := rect.X + 2
	w := max(1, rect.W-4)

	var msg string
	st := th.SecondaryStyle()
	switch {
	case m.store.LastError != nil && !m.store.HasSnapshot:
		msg = "Daemon unavailable: " + m.store.LastError.Error()
		st = th.ErrorStyle()
	case !m.store.HasSnapshot:
		msg = "Connecting to Dodo workbench…"
	default:
		splitKey := m.shortcut("split_right_terminal", "^B v")
		switch {
		case m.ops.zenMode:
			msg = fmt.Sprintf("No panes open — press %s to split terminal or %s to exit Zen Mode", splitKey, m.shortcut("toggle_zen", "^B Z"))
		case m.showStatusBar():
			msg = fmt.Sprintf("No panes open — press %s to split terminal or click Menu %s", splitKey, m.asciiGlyph("▴", "^"))
		default:
			msg = fmt.Sprintf("No panes open — press %s to split terminal or click %s to expand", splitKey, m.asciiGlyph("◧", "|"))
		}
	}
	c.DrawTextEllipsis(cx, cy, w, msg, st)
}
