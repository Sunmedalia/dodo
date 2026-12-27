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
	defaultComposerPlaceholder = "Ask anything…"
	turnComposerPlaceholder    = "Enter steer · Ctrl+G queue follow-up · Esc/Ctrl+C cancel"
	turnExternalPlaceholder    = "Agent running… Esc/Ctrl+C cancel"
	permComposerPlaceholder    = "Approve above [1/a, 2/A, 3/r, 4/c, d] or Alt+Y/R…"
	permNoAlwaysPlaceholder    = "Approve above [1/a, 3/r, 4/c, d] or Alt+Y/R…"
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

	// 1. Inline metadata bar (single-pane only; multi-pane uses the shell pane header bar).
	if !ctx.MultiPane {
		headerRect := layout.Rect{X: bounds.X, Y: topY, W: bounds.W, H: 1}
		m.renderHeaderBar(canvas, headerRect, th, ctx)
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

	// 3. Legacy-parity composer footer bar (Model · Mode · Effort · CTX · CACHE · tok/s).
	footerH := agentFooterHeight(bounds.W, availH)
	if footerH > 0 {
		footerRect := layout.Rect{X: bounds.X, Y: bottomY - footerH, W: bounds.W, H: footerH}
		m.renderComposerFooter(canvas, m.lastHits, footerRect, th, ctx)
		bottomY = footerRect.Y
		availH = bottomY - topY
	} else {
		m.lastModelRect = layout.Rect{}
		m.lastModeRect = layout.Rect{}
		m.lastEffortRect = layout.Rect{}
		m.lastUsageRect = layout.Rect{}
	}
	if availH <= 0 {
		return
	}

	// 4. Rounded bordered multiline composer docked right above the footer bar.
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

	// 4b. Optional Error banner, Plan/Todo progress bar, Working/Queued status bar & active /goal or /loop status banner.
	if errH := m.errorBannerHeight(bottomY - topY); errH > 0 {
		errRect := layout.Rect{X: bounds.X, Y: bottomY - errH, W: bounds.W, H: errH}
		m.renderErrorBanner(canvas, errRect, th)
		bottomY = errRect.Y
	}
	if wqH := m.workingQueuedBarHeight(bottomY - topY); wqH > 0 {
		wqRect := layout.Rect{X: bounds.X, Y: bottomY - wqH, W: bounds.W, H: wqH}
		m.renderWorkingQueuedBar(canvas, wqRect, th)
		bottomY = wqRect.Y
	}
	if planH := m.planBarHeight(bottomY - topY); planH > 0 {
		planRect := layout.Rect{X: bounds.X, Y: bottomY - planH, W: bounds.W, H: planH}
		m.renderPlanBar(canvas, m.lastHits, planRect, th)
		bottomY = planRect.Y
	}
	if rmH := m.runModeBannerHeight(bottomY - topY); rmH > 0 {
		rmRect := layout.Rect{X: bounds.X, Y: bottomY - rmH, W: bounds.W, H: rmH}
		m.renderRunModeBanner(canvas, m.lastHits, rmRect, th)
		bottomY = rmRect.Y
	}

	// 5. Prominent interactive permission approval card above composer.
	permH := m.permissionCardHeight(bounds.W, max(0, bottomY-topY-1))
	if permH > 0 {
		permRect := layout.Rect{X: bounds.X, Y: bottomY - permH, W: bounds.W, H: permH}
		m.renderPermissionCard(canvas, m.lastHits, permRect, th, ctx)
		bottomY = permRect.Y
	}

	// 6. Streaming transcript viewport occupies remaining center space.
	vpH := bottomY - topY
	if vpH > 0 {
		vpRect := layout.Rect{X: bounds.X, Y: topY, W: bounds.W, H: vpH}
		m.renderTranscript(canvas.Sub(vpRect), m.lastHits, vpRect, th, ctx)
	} else {
		m.lastViewportRect = layout.Rect{}
	}

	// 7. Floating @file or /slash popups anchored above composer/permission area.
	if m.atPopup.open {
		m.renderAtPopup(canvas, m.lastHits, bounds, bottomY, th)
	} else if m.slashPopup.open {
		m.renderSlashPopup(canvas, m.lastHits, bounds, bottomY, th)
	}

	// 8. Modal fuzzy pickers (/rewind, /resume) and anchored footer dropdowns (Model/Mode/Effort/Session).
	if m.activePicker != pickerNone && m.picker != nil {
		m.picker.Focused = ctx.Focused
		m.picker.RenderModal(canvas, m.lastHits, th)
	}
	if m.dropdownKind != dropdownNone && m.dropdown != nil {
		m.dropdown.Render(canvas, m.lastHits, th)
	}
	if m.permDetailOpen && len(m.permissions) > 0 {
		m.renderPermissionDetailsModal(canvas, m.lastHits, bounds, th, ctx)
	}
	m.renderDepthOverlays(canvas, m.lastHits, th)
	if m.hasAgentCfgOverlay() {
		m.renderAgentConfigOverlay(canvas, m.lastHits, th)
	}
	if !m.hasOverlayFocus() {
		m.composer.RenderPasteHoverBubble(canvas, ctx.HasHover, ctx.HoverX, ctx.HoverY, bounds, th)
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
	if m.queuedCount > 0 {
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
	if m.notice != nil && m.notice.text != "" && (m.notice.expiresAt.IsZero() || m.nowTime().Before(m.notice.expiresAt)) {
		avail := rightX - (rect.X + 16)
		if avail >= 6 {
			nw := min(render.MeasureWidth(m.notice.text), avail)
			rightX -= nw + 1
			fg := th.TextSecondary
			if m.notice.tone != kit.ToneNeutral {
				fg = kit.ToneColor(m.notice.tone, th)
			}
			nSt := th.PanelStyle().Foreground(fg).Bold(m.notice.tone == kit.ToneWarning || m.notice.tone == kit.ToneError)
			c.DrawTextEllipsis(rightX, rect.Y, nw, m.notice.text, nSt)
		}
	}

	// Left side: status light + title + optional non-idle state label.
	x := rect.X + 1
	limitX := max(x, rightX-1)

	title := m.Title()
	if title == "Agent" && strings.TrimSpace(ctx.Title) != "" {
		title = strings.TrimSpace(ctx.Title)
	}

	stateIcon, stateLabel, stateTone := m.headerStateChip()
	if x < limitX {
		if len(m.permissions) > 0 {
			x += kit.DrawBadge(c, x, rect.Y, limitX-x, stateIcon+" "+stateLabel, stateTone, th) + 1
			if title != "" && x < limitX {
				c.DrawTextEllipsis(x, rect.Y, min(limitX-x, 22), title, th.BaseStyle().Bold(ctx.Focused))
			}
		} else {
			x += kit.DrawStatusChip(c, x, rect.Y, limitX-x, stateIcon, "", stateTone, th) + 1
			if title != "" && x < limitX {
				x += c.DrawTextEllipsis(x, rect.Y, min(limitX-x, 22), title, th.BaseStyle().Bold(ctx.Focused))
			}
			if stateLabel != "" && x+2 < limitX {
				suffix := stateLabel
				if title != "" {
					suffix = " · " + stateLabel
				}
				lblSt := th.StatusChipStyle(kit.ToneColor(stateTone, th))
				if stateTone == kit.ToneError || stateTone == kit.ToneWarning {
					lblSt = lblSt.Bold(true)
				}
				c.DrawTextEllipsis(x, rect.Y, limitX-x, suffix, lblSt)
			}
		}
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
	if v := strings.ToLower(strings.TrimSpace(m.depth.verification)); v == "failed" || v == "unverified" {
		return "!", v, kit.ToneWarning
	}
	return "●", "", kit.ToneSuccess
}

func (m *Model) errorBannerHeight(availH int) int {
	if availH < 6 || strings.TrimSpace(m.lastError) == "" {
		return 0
	}
	if n := len(m.items); n > 0 && m.items[n-1].Kind == "error" {
		return 0
	}
	return 1
}

func (m *Model) renderErrorBanner(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 || strings.TrimSpace(m.lastError) == "" {
		return
	}
	msg := "✗ " + strings.Join(strings.Fields(m.lastError), " ")
	st := tcell.StyleDefault.Foreground(th.Error).Background(th.Surface0).Bold(true)
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), msg, st)
}

func (m *Model) workingQueuedBarHeight(availH int) int {
	if availH < 6 || (!m.turnActive && len(m.queuedTexts) == 0 && m.queuedCount == 0) {
		return 0
	}
	return 1
}

func (m *Model) renderWorkingQueuedBar(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	var parts []string
	if m.turnActive {
		msg := m.spinnerGlyph() + " Working"
		if el := m.turnElapsedLabel(); el != "" {
			msg += " (" + el + ")"
		}
		parts = append(parts, msg)
	}
	if len(m.queuedTexts) > 0 {
		cleaned := make([]string, 0, len(m.queuedTexts))
		for _, qt := range m.queuedTexts {
			if s := strings.Join(strings.Fields(qt), " "); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		joined := strings.Join(cleaned, " / ")
		if len(m.queuedTexts) > 1 {
			parts = append(parts, fmt.Sprintf("◷ Queued %d: %s", len(m.queuedTexts), joined))
		} else {
			parts = append(parts, "◷ Queued: "+joined)
		}
	} else if m.queuedCount > 0 {
		parts = append(parts, fmt.Sprintf("◷ Queued (%d)", m.queuedCount))
	}
	if len(parts) == 0 {
		return
	}
	st := th.MutedStyle()
	if m.turnActive {
		st = tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), strings.Join(parts, " · "), st)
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

	boxW := paneW
	if paneW >= 14 {
		boxW = paneW - 2
	}
	innerW := max(1, boxW-2)
	promptW := render.MeasureWidth(m.composer.Prompt)
	if promptW >= innerW {
		promptW = 0
	}
	textW := max(1, innerW-promptW)
	lines := m.composer.VisualLineCount(textW)
	if lines > 15 {
		lines = 15
	}
	if len(m.composer.Attachments) > 0 {
		lines++
	}
	maxComp := max(1, (availH-2)/2)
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
	}

	if editorRect.H <= 0 || editorRect.W <= 0 {
		return
	}

	if len(m.permissions) > 0 && m.composer.Empty() {
		if canAllowAlways(m.permissions[0]) {
			m.composer.Placeholder = permComposerPlaceholder
		} else {
			m.composer.Placeholder = permNoAlwaysPlaceholder
		}
	} else if m.turnActive && m.composer.Empty() {
		if m.isNative {
			m.composer.Placeholder = turnComposerPlaceholder
		} else {
			m.composer.Placeholder = turnExternalPlaceholder
		}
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

	x, y := ev.Position()
	btns := ev.Buttons()
	prevBtns := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0

	// Active Agent Configuration overlay (highest Z-order) owns mouse interactions.
	if m.hasAgentCfgOverlay() {
		return m.handleAgentCfgMouse(ev, primaryPressed, ctx)
	}

	// Active Wave C2 depth modals own mouse interactions.
	if m.hasDepthModal() {
		if dcmd, handled := m.handleDepthModalMouse(ev, ctx); handled {
			return dcmd
		}
	}

	// Active permission details modal owns wheel and button interactions.
	if m.permDetailOpen {
		if len(m.permissions) == 0 {
			m.closePermissionDetails()
		} else {
			if btns&tcell.WheelUp != 0 {
				m.permDetailScroll = max(0, m.permDetailScroll-3)
				return nil
			}
			if btns&tcell.WheelDown != 0 {
				m.permDetailScroll += 3
				return nil
			}
			if primaryPressed && m.lastHits != nil {
				if target, ok := m.lastHits.Hit(x, y); ok {
					if target.Kind == render.HitBackdrop {
						m.closePermissionDetails()
						return nil
					}
					switch data := target.Data.(type) {
					case permDetailActionHit:
						switch data.action {
						case "close":
							m.closePermissionDetails()
						case "copy":
							if payload := m.permissionCopyPayload(m.permissions[0]); payload != "" && ctx.CopyText != nil {
								ctx.CopyText(payload)
								m.setNotice("Copied permission payload", kit.ToneSuccess, ctx)
							}
						}
						return nil
					case approvalButtonHit:
						for _, p := range m.permissions {
							if p.ID == data.permissionID {
								m.closePermissionDetails()
								return m.dispatchPermission(p, data.decision, ctx)
							}
						}
					}
				}
			}
			return nil
		}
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
		} else if act.TabChanged && m.activePicker == pickerModel {
			m.populateModelPickerItems()
		} else if act.Confirmed {
			return m.confirmPickerItem(act.Item, ctx)
		}
		return nil
	}

	// Mouse wheel scrolling: check composer first when hovering over scrollable composer.
	if btns&(tcell.WheelUp|tcell.WheelDown) != 0 {
		if m.composer.HandleMouse(ev, m.lastHits) {
			return nil
		}
		if btns&tcell.WheelUp != 0 {
			if m.lastViewportRect.Contains(x, y) || m.lastBounds.Contains(x, y) {
				m.scrollBy(-wheelScrollStep)
			}
			return nil
		}
		if m.lastViewportRect.Contains(x, y) || m.lastBounds.Contains(x, y) {
			m.scrollBy(wheelScrollStep)
		}
		return nil
	}

	if btns&tcell.ButtonPrimary == 0 || m.lastHits == nil {
		return nil
	}

	target, ok := m.lastHits.Hit(x, y)
	if ok && target.Kind == render.HitScrollTrack && target.ID == "agent:scroll:"+m.paneUID && target.Rect.H > 0 {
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

	if !primaryPressed {
		return nil
	}

	// Composer paste/attachment pills take priority when clicked.
	if m.composer.HandleMouse(ev, m.lastHits) {
		m.syncRemovedImageAttachments()
		m.composerFocused = true
		m.composer.Focused = true
		return m.syncComposerTriggers()
	}

	if !ok {
		return nil
	}

	switch data := target.Data.(type) {
	case headerDropdownHit:
		switch data.kind {
		case dropdownModel:
			return m.openModelDropdown(target.Rect.X, target.Rect.Y, true)
		case dropdownMode:
			m.openModeDropdown(target.Rect.X, target.Rect.Y, true)
			return nil
		case dropdownEffort:
			m.openEffortDropdown(target.Rect.X, target.Rect.Y, true)
			return nil
		case dropdownUsage:
			m.openUsageDropdown(target.Rect.X, target.Rect.Y, true)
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

	case permDetailActionHit:
		if data.action == "open" && len(m.permissions) > 0 {
			m.openPermissionDetails(m.permissions[0], ctx)
		}
		return nil

	case copyCodeHit:
		if data.text != "" && ctx.CopyText != nil {
			ctx.CopyText(data.text)
			m.setNotice("Copied code block", kit.ToneSuccess, ctx)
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
		m.confirmAtSelection(data.index, ctx)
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
		m.selectedTarget = data.itemID
		m.toggleItemExpanded(data.itemID)
		return nil

	case composerAreaHit:
		m.composerFocused = true
		m.composer.Focused = true
		m.search.editing = false
		return nil

	case welcomeRowHit:
		return m.activateWelcomeChoice(data.id, ctx)

	case welcomePaletteHit:
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_palette"})
		}
		return nil

	default:
		if handled, res := m.handleDepthHit(data, ctx); handled {
			if cmd, ok := res.(runtime.Cmd); ok {
				return cmd
			}
			return nil
		}
	}

	return nil
}
