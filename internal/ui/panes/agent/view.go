package agent

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultComposerPlaceholder = "Ask anything… (/ commands, @ files, ⇧↵ newline)"
	permComposerPlaceholder    = "Approve above [1/a, 2/A, 3/r, 4/c] or type prompt…"
)

// View implements pane.Model, painting the inline header bar, optional search
// bar, streaming transcript, interactive permission card, multiline composer,
// and inline overlays/pickers.
func (m *Model) View(canvas *render.Canvas, hits *render.HitMap, ctx pane.Context) {
	if m == nil || canvas == nil {
		return
	}
	if m.lastHits == nil {
		m.lastHits = render.NewHitMap()
	} else {
		m.lastHits.Clear()
	}
	defer func() {
		if hits != nil {
			for _, t := range m.lastHits.Targets() {
				hits.Add(t)
			}
		}
	}()

	th := resolveTheme(ctx.Theme)
	bounds := canvas.Bounds()
	m.lastBounds = bounds
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	canvas.Fill(bounds, ' ', th.BaseStyle())

	topY := bounds.Y
	bottomY := bounds.Y + bounds.H

	// 1. Inline metadata bar (1 row) + subtle hairline when vertical space permits.
	headerRect := layout.Rect{X: bounds.X, Y: topY, W: bounds.W, H: 1}
	m.renderHeaderBar(canvas, headerRect, th, ctx)
	topY++
	if bottomY-topY >= 7 {
		canvas.DrawHLine(bounds.X, topY, bounds.W, '─', th.RuleStyle())
		topY++
	}

	// 2. Optional inline search bar (1 row right under header).
	if m.search.active && bottomY-topY >= 3 {
		searchRect := layout.Rect{X: bounds.X, Y: topY, W: bounds.W, H: 1}
		m.renderSearchBar(canvas, m.lastHits, searchRect, th, ctx.Focused)
		topY++
	}

	availH := bottomY - topY
	if availH <= 0 {
		return
	}

	// 3. Rounded bordered multiline composer docked at the bottom.
	compEditorH, framed := m.computeComposerHeight(bounds.W, availH)
	compTotalH := compEditorH
	if framed {
		compTotalH += 2 // top + bottom rounded border
	}
	compTopY := bottomY - compTotalH
	compRect := layout.Rect{X: bounds.X, Y: compTopY, W: bounds.W, H: compTotalH}
	m.lastComposerRect = compRect
	m.renderComposerArea(canvas, m.lastHits, compRect, framed, th, ctx)
	bottomY = compTopY

	// 4. Prominent interactive permission approval card above composer.
	permH := m.permissionCardHeight(bounds.W, max(0, bottomY-topY-1))
	if permH > 0 {
		permRect := layout.Rect{X: bounds.X, Y: bottomY - permH, W: bounds.W, H: permH}
		m.renderPermissionCard(canvas, m.lastHits, permRect, th, ctx)
		bottomY = permRect.Y
	}

	// 5. Streaming transcript viewport occupies remaining center space.
	vpH := bottomY - topY
	if vpH > 0 {
		vpRect := layout.Rect{X: bounds.X, Y: topY, W: bounds.W, H: vpH}
		m.renderTranscript(canvas.Sub(vpRect), m.lastHits, vpRect, th, ctx)
	} else {
		m.lastViewportRect = layout.Rect{}
	}

	// 6. Floating @file or /slash popups anchored above composer/permission area.
	if m.atPopup.open {
		m.renderAtPopup(canvas, m.lastHits, bounds, bottomY, th)
	} else if m.slashPopup.open {
		m.renderSlashPopup(canvas, m.lastHits, bounds, bottomY, th)
	}

	// 7. Modal fuzzy pickers (/rewind, /resume) and anchored header dropdowns (Model/Mode) on top.
	if m.activePicker != pickerNone && m.picker != nil {
		m.picker.Focused = ctx.Focused
		m.picker.RenderModal(canvas, m.lastHits, th)
	}
	if m.dropdownKind != dropdownNone && m.dropdown != nil {
		m.dropdown.Render(canvas, m.lastHits, th)
	}
}

func (m *Model) renderHeaderBar(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())

	// Right-aligned telemetry + quiet transient notice/queued status.
	rightX := rect.X + rect.W
	telemetry := m.formatTelemetry()
	if telemetry != "" {
		tw := render.MeasureWidth(telemetry)
		if rightX-tw-1 > rect.X+10 {
			rightX -= tw + 1
			c.DrawText(rightX, rect.Y, tw, telemetry, th.MutedStyle())
		}
	}
	if m.notice != nil && m.notice.text != "" {
		nw := render.MeasureWidth(m.notice.text) + 2
		if rightX-nw-1 > rect.X+10 {
			rightX -= nw + 1
			kit.DrawStatusChip(c, rightX, rect.Y, nw, "•", m.notice.text, m.notice.tone, th)
		}
	} else if m.queuedCount > 0 {
		qLbl := "Queued"
		if m.queuedCount > 1 {
			qLbl = fmt.Sprintf("Queued %d", m.queuedCount)
		}
		qw := render.MeasureWidth(qLbl) + 2
		if rightX-qw-1 > rect.X+10 {
			rightX -= qw + 1
			kit.DrawStatusChip(c, rightX, rect.Y, qw, "◷", qLbl, kit.ToneInfo, th)
		}
	}

	// Left side: quiet colored status dot + title (single-pane only) + model + mode.
	x := rect.X + 1
	limitX := max(x, rightX-1)

	stateIcon, stateLabel, stateTone := m.headerStateChip()
	if x < limitX {
		if len(m.permissions) > 0 {
			x += kit.DrawBadge(c, x, rect.Y, limitX-x, stateIcon+" "+stateLabel, stateTone, th) + 1
		} else {
			x += kit.DrawStatusChip(c, x, rect.Y, limitX-x, stateIcon, stateLabel, stateTone, th) + 1
		}
	}

	if !ctx.MultiPane {
		title := m.Title()
		if title == "Agent" && strings.TrimSpace(ctx.Title) != "" {
			title = strings.TrimSpace(ctx.Title)
		}
		if title != "" && x < limitX {
			x += c.DrawTextEllipsis(x, rect.Y, min(limitX-x, 22), title, th.BaseStyle().Bold(ctx.Focused)) + 1
		}
	}

	if m.model != "" && x < limitX {
		lbl := m.model + " ▾"
		bw := min(kit.MeasureButton(lbl), limitX-x)
		btnRect := layout.Rect{X: x, Y: rect.Y, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		x += kit.DrawButton(c, m.lastHits, x, rect.Y, limitX-x, kit.ButtonSpec{
			ID:      "agent:model:" + m.paneUID,
			Label:   lbl,
			Tone:    kit.ToneAccent,
			Hovered: hovered,
			Active:  m.dropdownKind == dropdownModel,
			ZIndex:  15,
			Data:    headerDropdownHit{kind: dropdownModel},
		}, th) + 1
	}
	if m.mode != "" && x < limitX {
		lbl := m.mode + " ▾"
		bw := min(kit.MeasureButton(lbl), limitX-x)
		btnRect := layout.Rect{X: x, Y: rect.Y, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		kit.DrawButton(c, m.lastHits, x, rect.Y, limitX-x, kit.ButtonSpec{
			ID:      "agent:mode:" + m.paneUID,
			Label:   lbl,
			Tone:    kit.ToneNeutral,
			Hovered: hovered,
			Active:  m.dropdownKind == dropdownMode,
			ZIndex:  15,
			Data:    headerDropdownHit{kind: dropdownMode},
		}, th)
	}
}

func (m *Model) headerStateChip() (icon, label string, tone kit.BadgeTone) {
	if len(m.permissions) > 0 {
		if len(m.permissions) > 1 {
			return "⚠", fmt.Sprintf("approval (%d)", len(m.permissions)), kit.ToneWarning
		}
		return "⚠", "approval", kit.ToneWarning
	}
	if m.turnActive {
		lbl := strings.TrimSpace(m.state)
		if lbl == "" || strings.EqualFold(lbl, "idle") || strings.EqualFold(lbl, "running") || strings.EqualFold(lbl, "active") {
			lbl = "thinking"
		}
		return m.spinnerGlyph(), lbl, kit.ToneInfo
	}
	if m.lastError != "" {
		return "✗", "error", kit.ToneError
	}
	return "●", "idle", kit.ToneSuccess
}

func (m *Model) formatTelemetry() string {
	var parts []string
	if m.inputTokens > 0 || m.outputTokens > 0 {
		parts = append(parts, fmt.Sprintf("%s/%s tok", formatCompactInt(m.inputTokens), formatCompactInt(m.outputTokens)))
	}
	if m.costUSD > 0 {
		if m.costUSD >= 0.10 {
			parts = append(parts, fmt.Sprintf("$%.2f", m.costUSD))
		} else {
			parts = append(parts, fmt.Sprintf("$%.4f", m.costUSD))
		}
	}
	return strings.Join(parts, " · ")
}

func formatCompactInt(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func (m *Model) computeComposerHeight(paneW, availH int) (editorH int, framed bool) {
	if availH <= 1 {
		return 1, false
	}
	if availH <= 4 || paneW < 10 {
		return 1, false
	}

	disp := m.composer.DisplayText()
	textW := max(1, paneW-render.MeasureWidth(m.composer.Prompt)-4)
	lines := 1
	if disp != "" {
		lines = len(render.WrapText(disp, textW))
	}
	if lines < 2 && availH >= 10 {
		lines = 2
	}
	if lines > 5 {
		lines = 5
	}
	if len(m.composer.Attachments) > 0 {
		lines++
	}
	maxComp := max(1, (availH-2)/3)
	if lines > maxComp {
		lines = maxComp
	}
	if lines < 1 {
		lines = 1
	}
	return lines, true
}

func (m *Model) renderComposerArea(c *render.Canvas, hits *render.HitMap, rect layout.Rect, framed bool, th theme.Theme, ctx pane.Context) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	editorRect := rect
	if framed && rect.W >= 6 && rect.H >= 3 {
		boxRect := rect
		if rect.W >= 14 {
			boxRect = layout.Rect{X: rect.X + 1, Y: rect.Y, W: rect.W - 2, H: rect.H}
		}
		active := ctx.Focused && m.composerFocused && !m.hasOverlayFocus()
		editorRect = c.DrawBox(boxRect, render.BoxOptions{
			Border:       render.BorderRounded,
			Focused:      active,
			BorderStyle:  th.UnfocusedBorderStyle(),
			FocusedStyle: th.FocusedBorderStyle(),
			Fill:         true,
			FillStyle:    th.BaseStyle(),
		})
		hint := "Enter send · ⇧↵ newline"
		if m.turnActive {
			hint = "Enter queue · Ctrl+C stop"
		} else if !m.composerFocused {
			hint = "Browse · i to type"
		}
		hw := render.MeasureWidth(hint)
		botY := boxRect.Y + boxRect.H - 1
		if boxRect.W > hw+6 {
			c.DrawText(boxRect.X+boxRect.W-hw-3, botY, hw+2, " "+hint+" ", th.MutedStyle())
		}
	}

	if editorRect.H <= 0 || editorRect.W <= 0 {
		return
	}

	if len(m.permissions) > 0 && m.composer.Empty() {
		m.composer.Placeholder = permComposerPlaceholder
	} else {
		m.composer.Placeholder = defaultComposerPlaceholder
	}
	m.composer.Focused = ctx.Focused && m.composerFocused && !m.hasOverlayFocus()
	m.composer.Render(c.Sub(editorRect), hits, editorRect, th)

	if hits != nil {
		hits.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitPane,
			ID:     "agent:composer:" + m.paneUID,
			Data:   composerAreaHit{},
			ZIndex: 1,
		})
	}
}

// --- Mouse Interaction Routing ---

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}

	// Active anchored header dropdown owns mouse hover/click/wheel events.
	if m.dropdownKind != dropdownNone {
		if cmd, handled := m.handleDropdownMouse(ev, ctx); handled {
			return cmd
		}
	}

	// Active modal picker owns all mouse interactions.
	if m.activePicker != pickerNone && m.picker != nil {
		act := m.picker.HandleMouse(ev, m.lastHits)
		if act.Canceled {
			m.activePicker = pickerNone
			m.composerFocused = true
			m.composer.Focused = true
		} else if act.Confirmed {
			return m.confirmPickerItem(act.Item, ctx)
		}
		return nil
	}

	x, y := ev.Position()
	btns := ev.Buttons()

	// Mouse wheel scrolling over transcript viewport.
	if btns&tcell.WheelUp != 0 {
		if m.lastViewportRect.Contains(x, y) || m.lastBounds.Contains(x, y) {
			m.scrollBy(-wheelScrollStep)
		}
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		if m.lastViewportRect.Contains(x, y) || m.lastBounds.Contains(x, y) {
			m.scrollBy(wheelScrollStep)
		}
		return nil
	}

	if btns&tcell.ButtonPrimary == 0 || m.lastHits == nil {
		return nil
	}

	// Composer paste/attachment pills take priority when clicked.
	if m.composer.HandleMouse(ev, m.lastHits) {
		m.composerFocused = true
		m.composer.Focused = true
		return m.syncComposerTriggers()
	}

	target, ok := m.lastHits.Hit(x, y)
	if !ok {
		return nil
	}

	switch data := target.Data.(type) {
	case headerDropdownHit:
		if data.kind == dropdownModel {
			return m.openModelDropdown(target.Rect.X, target.Rect.Y+1)
		}
		if data.kind == dropdownMode {
			m.openModeDropdown(target.Rect.X, target.Rect.Y+1)
			return nil
		}
		return nil

	case approvalButtonHit:
		for _, p := range m.permissions {
			if p.ID == data.permissionID {
				return m.dispatchPermission(p, data.decision, ctx)
			}
		}
		return nil

	case searchActionHit:
		switch data.action {
		case "prev":
			m.prevSearchMatch()
		case "next":
			m.nextSearchMatch()
		case "close":
			m.closeSearch()
		}
		return nil

	case atPopupHit:
		m.confirmAtSelection(data.index)
		return nil

	case slashPopupHit:
		m.applySlashSuggestion(data.index)
		return nil

	case jumpLatestHit:
		m.jumpToLatest()
		return nil

	case openFileHit:
		if ctx.OpenFile != nil && data.path != "" {
			ctx.OpenFile(data.path, data.line)
		}
		return nil

	case toggleCardHit:
		m.selectedItem = data.itemIdx
		m.toggleItemExpanded(data.itemID)
		return nil

	case composerAreaHit:
		m.composerFocused = true
		m.composer.Focused = true
		m.search.editing = false
		return nil
	}

	if target.Kind == render.HitScrollTrack && target.ID == "agent:scroll:"+m.paneUID && target.Rect.H > 0 {
		viewH := m.viewportHeight()
		maxOff := m.maxScroll(viewH)
		if maxOff <= 0 || target.Rect.H == 1 {
			m.scrollOffset = 0
			m.followBottom = true
			return nil
		}
		relY := y - target.Rect.Y
		m.scrollOffset = (relY*maxOff + (target.Rect.H-1)/2) / (target.Rect.H - 1)
		m.clampScroll(viewH)
		m.followBottom = m.scrollOffset >= maxOff
		return nil
	}

	return nil
}
