package tui

import (
	"cmp"
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *agentController) openPermissionDetailsModal(ag AgentPanePort, perm *core.PendingPermission) {
	a := c.a
	if perm == nil {
		return
	}
	title, bodyLines, copyText, copyLabel := formatPermissionDetails(perm)
	pid := perm.ID
	var modal *Modal
	items := []ModalItem{
		{
			Label:  "Allow once",
			Detail: "Approve this request one time",
			Badge:  "a / Alt+Y",
			Action: func() {
				c.resolvePermissionWithToast(ag, pid, "allow_once")
			},
		},
	}
	if perm.CanAlways() {
		items = append(items, ModalItem{
			Label:  "Allow always",
			Detail: "Remember approval for this exact command/tool in this session",
			Badge:  "A",
			Action: func() {
				c.resolvePermissionWithToast(ag, pid, "allow_always")
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Reject",
		Detail: "Deny execution and return rejection to the agent",
		Badge:  "r / Alt+R",
		Action: func() {
			c.resolvePermissionWithToast(ag, pid, "reject")
		},
	})
	if copyText != "" {
		items = append(items, ModalItem{
			Label:  "Copy full " + copyLabel,
			Detail: "Copy untruncated text to clipboard",
			Badge:  "c",
			Action: func() {
				a.copyToClipboard(copyText, copyLabel)
				// Keep the details modal open so the user can still inspect or approve.
				a.modal = modal
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Back",
		Detail: "Close details without deciding yet",
		Badge:  "Esc",
		Action: func() {},
	})
	modal = &Modal{
		Title:          title,
		Hint:           "↑↓/Wheel scroll · Tab/Enter action · a Allow · r Reject · c Copy · Esc close",
		BodyLines:      bodyLines,
		ScrollableBody: true,
		Wide:           true,
		NoBack:         true,
		mouseSelect:    true,
		Items:          items,
		OnKey: func(e *tcell.EventKey, name string) bool {
			switch name {
			case "alt+y":
				a.modalCtrl.dismissAllModals()
				c.resolvePermissionWithToast(ag, pid, "allow_once")
				return true
			case "alt+shift+y":
				if perm.CanAlways() {
					a.modalCtrl.dismissAllModals()
					c.resolvePermissionWithToast(ag, pid, "allow_always")
					return true
				}
			case "alt+r":
				a.modalCtrl.dismissAllModals()
				c.resolvePermissionWithToast(ag, pid, "reject")
				return true
			}
			if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				switch e.Str() {
				case "a":
					a.modalCtrl.dismissAllModals()
					c.resolvePermissionWithToast(ag, pid, "allow_once")
					return true
				case "A":
					if perm.CanAlways() {
						a.modalCtrl.dismissAllModals()
						c.resolvePermissionWithToast(ag, pid, "allow_always")
						return true
					}
				case "r":
					a.modalCtrl.dismissAllModals()
					c.resolvePermissionWithToast(ag, pid, "reject")
					return true
				case "c":
					if copyText != "" {
						a.copyToClipboard(copyText, copyLabel)
						return true
					}
				case "q":
					a.modalCtrl.closeModalOrBack()
					return true
				}
			}
			return false
		},
	}
	a.modalCtrl.openModal(modal)
}

func anchorPtr(r core.Rect) *core.Rect {
	if r.W <= 0 || r.H <= 0 {
		return nil
	}
	c := r
	return &c
}

func (c *agentController) drawAgentComposer(r core.Rect, paneID int, ag AgentPanePort, snap core.AgentSnapshot, v *agentPaneView, focused bool, extra, footerH int) {
	inputW := max(1, r.W-4)
	mentionList := v.mentionsCached()
	wrapped, curLineIdx, curCol := v.wrapComposerCached(inputW)
	c.drawAgentComposerPrepared(r, paneID, ag, snap, v, focused, extra, footerH, mentionList, wrapped, curLineIdx, curCol)
}

func (c *agentController) drawAgentComposerPrepared(r core.Rect, paneID int, ag AgentPanePort, snap core.AgentSnapshot, v *agentPaneView, focused bool, extra, footerH int, mentionList []string, wrapped []string, curLineIdx, curCol int) {
	a := c.a
	if footerH < 1 {
		footerH = 1
	}
	v.composerRect = r
	v.pasteTokenHitboxes = v.pasteTokenHitboxes[:0]
	v.modeRect = core.Rect{}
	v.effortRect = core.Rect{}
	v.modelRect = core.Rect{}
	if extra > 0 {
		x := r.X + 1
		if snap.Pending > 0 {
			x += a.drawPill(x, r.Y, a.fit(fmt.Sprintf(" %d queued ", snap.Pending), r.W-2), a.styles.AccentPill) + 1
		}
		if len(snap.Queued) > 0 && x < r.X+r.W-8 {
			width := max(1, r.X+r.W-x-2)
			if len(mentionList) > 0 {
				width /= 2
			}
			x += a.put(x, r.Y, width, a.fit(strings.Join(snap.Queued, "   /   "), width), a.styles.Muted) + 1
		}
		closeMark := "×"
		if a.ascii {
			closeMark = "x"
		}
		for _, m := range mentionList {
			if r.X+r.W-x < 6 {
				break
			}
			label := a.fit(" @"+m+" "+closeMark+" ", r.X+r.W-x-1)
			w := a.drawPill(x, r.Y, label, a.styles.Selection)
			ref := m
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() { v.removeMention(ref) })
			x += w + 1
		}
		for i, att := range v.attachments {
			if r.X+r.W-x < 6 {
				break
			}
			icon := "📎 "
			if att.IsImage {
				icon = "🖼 "
			}
			if a.ascii {
				icon = "file:"
				if att.IsImage {
					icon = "img:"
				}
			}
			label := a.fit(" "+icon+att.Label+" "+closeMark+" ", r.X+r.W-x-1)
			w := a.drawPill(x, r.Y, label, a.styles.Raised.Foreground(a.palette.Accent))
			idx := i
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() { v.removeAttachment(idx) })
			x += w + 1
		}
		r.Y++
		r.H--
	}
	v.inputAreaRect = core.Rect{X: r.X, Y: r.Y, W: r.W, H: max(1, r.H-footerH)}
	a.fill(v.inputAreaRect, a.styles.Raised)
	// Transparent themes need a visible boundary in place of the tint.
	if v.inputAreaRect.H >= 3 && a.styles.Raised.GetBackground() == a.styles.Base.GetBackground() {
		a.put(r.X, r.Y, r.W, strings.Repeat(a.glyphs().h, r.W), a.styles.Border)
	}
	visible := v.visibleInputRows()
	inputY := r.Y + (v.inputAreaRect.H-visible)/2
	inputW := max(1, r.W-4)
	v.composerWidth = inputW
	promptGlyph := "› "
	if a.ascii {
		promptGlyph = "> "
	}
	a.put(r.X+1, inputY, 2, promptGlyph, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))

	// Register composer focus click BEFORE per-token paste hitboxes so
	// clicking `[Pasted text #N ...]` wins reverse hitbox lookup.
	a.registerClick(core.Rect{X: r.X, Y: r.Y, W: max(1, r.W-1), H: v.inputAreaRect.H}, func() {
		a.focus = FocusAgentInput
	})
	if len(v.input) == 0 {
		v.inputScroll = 0
		v.inputScrollManual = false
		ph := "Ask dodo anything" + a.ellipsis()
		if snap.IsNative && snap.TurnActive {
			ph = "Enter to steer   Ctrl+G to queue   Ctrl+C / Esc to stop"
		}
		if len(snap.Permissions) > 0 {
			if snap.Permissions[0].CanAlways() {
				ph = "a / Alt+Y Allow    A / Alt+Shift+Y Always    r / Alt+R Reject    Esc Cancel"
			} else {
				ph = "a / Alt+Y Allow    r / Alt+R Reject    Esc Cancel"
			}
		}
		a.put(r.X+3, inputY, inputW, a.fit(ph, inputW), a.styles.Raised.Foreground(a.palette.Muted))
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil {
			a.showComposerCursor(r.X+3, inputY)
		}
	} else {
		maxScroll := max(0, len(wrapped)-visible)
		if !v.inputScrollManual {
			v.inputScroll = max(curLineIdx-visible+1, min(v.inputScroll, curLineIdx))
		}
		v.inputScroll = max(0, min(maxScroll, v.inputScroll))
		for i, line := range wrapped[v.inputScroll:min(len(wrapped), v.inputScroll+visible)] {
			a.composerCtrl.drawComposerLineWithPasteTokens(r.X+3, inputY+i, inputW, line, &v.composerBuffer, FocusAgentInput)
		}
		if maxScroll > 0 {
			a.drawInteractiveScrollbar(r.X+r.W-1, r.Y, v.inputAreaRect.H, len(wrapped), v.inputScroll, visible, func(topOffset int) {
				v.inputScroll = max(0, min(maxScroll, topOffset))
				v.inputScrollManual = true
			})
		}
		if focused && a.screen != nil && a.modal == nil && a.formModal == nil && curLineIdx >= v.inputScroll && curLineIdx < v.inputScroll+visible {
			a.showComposerCursor(r.X+3+min(inputW, curCol), inputY+curLineIdx-v.inputScroll)
		}
	}

	// Keep effort and usage together, wrapping the group on narrow panes.
	metaY := r.Y + r.H - footerH
	fx := r.X + 2
	maxFX := r.X + r.W - 2

	caret := " " + a.caretDown()
	focusThisPane := func() {
		if paneID > 0 && a.focusPane(paneID) {
			a.SyncFocusWithActivePane()
		}
	}
	putSeg := func(text string, st tcell.Style, onClick func(core.Rect)) core.Rect {
		if text == "" || fx >= maxFX {
			return core.Rect{}
		}
		avail := maxFX - fx
		drawn := a.fit(text, avail)
		dw := displayWidth(drawn)
		if dw <= 0 {
			return core.Rect{}
		}
		segRect := core.Rect{X: fx, Y: metaY, W: dw, H: 1}
		a.put(fx, metaY, dw, drawn, st)
		if onClick != nil {
			a.registerClick(segRect, func() { onClick(segRect) })
		}
		fx += dw
		return segRect
	}
	left, right := fx, maxFX
	effort := snap.ReasoningEffort
	if effort == "" {
		effort = "Effort"
	}
	effort += caret
	ctx, cache, ctxStyle := c.agentUsageValues(snap)
	speed := ""
	if snap.IsNative && a.cfg.NativeAgent.UI.EffectiveShowTokenSpeed() && snap.OutputTokensPerSecond > 0 {
		speed = fmt.Sprintf("%.1f tok/s", snap.OutputTokensPerSecond)
		if snap.SpeedEstimated {
			speed = "~" + speed
		}
	}
	usageWidth := len("CTX ") + max(4, len(ctx)) + len("  CACHE 100%")
	// Choose the metric format before fitting the model. Otherwise a long
	// model can consume an entire single-row footer in a short split.
	required := displayWidth(snap.Mode+caret) + 2
	if footerH > 1 {
		required = 0
		if snap.IsNative {
			required = displayWidth(effort) + 1
		}
	}
	// Anchor speed to the pane edge, independently of the model and cache widths.
	speedX := r.X + r.W - 1 - displayWidth(speed)
	if speed != "" && speedX-left >= required+len(ctx)+len(cache)+3+3 {
		right = speedX - 3
		a.put(speedX, r.Y+r.H-1, displayWidth(speed), speed, a.styles.Info)
		if footerH == 1 {
			maxFX = right
		}
	}
	if right-left < required+usageWidth {
		usageWidth = len("CTX ") + len(ctx) + len("  CACHE ") + len(cache)
	}
	compactUsage := right-left < required+usageWidth
	if compactUsage {
		usageWidth = len(ctx) + len(cache) + len("C K")
	}
	if footerH == 1 && right-left >= usageWidth+required {
		maxFX -= usageWidth + 2
		if snap.IsNative && maxFX-left >= displayWidth(effort+a.dotSep()+snap.Mode+caret)+4 {
			maxFX -= displayWidth(effort + a.dotSep())
		}
	}
	putSep := func() { putSeg(a.dotSep(), a.styles.Muted, nil) }
	if snap.Model != "" || snap.IsNative {
		label, st := snap.Model, a.styles.Muted
		if label == "" {
			label = "Select model"
			st = a.styles.Warning
		}
		limit := maxFX - fx
		if snap.Mode != "" {
			limit -= displayWidth(snap.Mode + caret + a.dotSep())
		}
		if limit >= 4 {
			if displayWidth(label+caret) <= limit {
				label += caret
			}
			v.modelRect = putSeg(a.fit(label, limit), st, func(rect core.Rect) { focusThisPane(); a.modalCtrl.openModelDropdown(rect) })
			if snap.Mode != "" {
				putSep()
			}
		}
	}
	if snap.Mode != "" {
		modeSt := a.styles.Muted
		if snap.Mode == "bypass" {
			modeSt = a.styles.Warning.Bold(true)
		}
		v.modeRect = putSeg(snap.Mode+caret, modeSt, func(rect core.Rect) {
			focusThisPane()
			target := ag
			if target == nil {
				target = a.modalCtrl.activeAgent()
			}
			a.modalCtrl.openModeDropdown(target, &rect)
		})
	}
	maxFX = right
	if footerH > 1 {
		metaY++
		fx = left
	}
	if snap.IsNative {
		sep := a.dotSep()
		if fx == left {
			sep = ""
		}
		if right-fx >= displayWidth(sep+effort)+1+usageWidth {
			putSeg(sep, a.styles.Muted, nil)
			v.effortRect = putSeg(effort, a.styles.Muted, func(rect core.Rect) { focusThisPane(); a.modalCtrl.openEffortDropdown(rect) })
		}
	}
	if fx > left {
		fx += min(2, max(1, right-fx-usageWidth))
	}
	if !compactUsage && right-fx >= usageWidth {
		putSeg("CTX ", a.styles.Muted, nil)
		putSeg(ctx, ctxStyle, nil)
		putSeg("  CACHE ", a.styles.Muted, nil)
		putSeg(cache, a.styles.Base, nil)
	} else if right-fx >= len(ctx)+len(cache)+3 {
		putSeg("C", a.styles.Muted, nil)
		putSeg(ctx, ctxStyle, nil)
		putSeg(" K"+cache, a.styles.Muted, nil)
	}
}

// Reserve room for the model and permissions on small splits without
// taking the last input row from a short pane.
func agentFooterHeight(width, height int) int {
	if width < 60 && height >= 5 {
		return 2
	}
	return 1
}

// The footer always shows utilization. A fallback budget or estimated prompt
// makes CTX approximate, but only an estimated prompt affects CACHE.
func (c *agentController) agentUsageValues(snap core.AgentSnapshot) (ctx, cache string, style tcell.Style) {
	a := c.a
	style = a.styles.Base
	ctx = "-"
	if window := cmp.Or(snap.ContextWindow, snap.FallbackWindow); window > 0 {
		pct, _ := usageGaugePercentAndFill(snap.LastPrompt, window, 0)
		ctx = fmt.Sprintf("%d%%", pct)
		if snap.LastPrompt > 0 && (snap.PromptEstimated || snap.ContextWindow == 0) {
			ctx = "~" + ctx
		}
		if pct >= 90 {
			style = a.styles.Danger
		} else if pct >= 75 {
			style = a.styles.Warning
		}
	}
	cache = "-"
	if !snap.PromptEstimated && snap.LastPrompt > 0 {
		pct, _ := usageGaugePercentAndFill(snap.LastCacheRead, snap.LastPrompt, 0)
		cache = fmt.Sprintf("%d%%", pct)
	}
	return ctx, cache, style
}

func (c *agentController) openUsage(snap core.AgentSnapshot) {
	a := c.a
	effort := snap.ReasoningEffort
	if effort == "" {
		effort = "default"
	}
	var lines []string
	ctx, cache, _ := c.agentUsageValues(snap)
	if snap.ContextWindow > 0 {
		lines = append(lines, fmt.Sprintf("CTX      %s  %s/%s", ctx, formatCompactTokens(snap.LastPrompt), formatCompactTokens(snap.ContextWindow)))
	} else if snap.FallbackWindow > 0 {
		lines = append(lines, fmt.Sprintf("CTX      %s  %s/%s (default window)", ctx, formatCompactTokens(snap.LastPrompt), formatCompactTokens(snap.FallbackWindow)))
	} else {
		lines = append(lines, "CTX      -  "+formatCompactTokens(snap.LastPrompt)+" tokens (unknown window)")
	}
	if cache != "-" {
		lines = append(lines, fmt.Sprintf("CACHE    %s  %s/%s", cache, formatCompactTokens(snap.LastCacheRead), formatCompactTokens(snap.LastPrompt)))
	}
	lines = append(lines, fmt.Sprintf("Tokens   %d in, %d out", snap.InputTokens, snap.OutputTokens))
	if snap.HasPricing {
		lines = append(lines, fmt.Sprintf("Cost     $%.4f", snap.CostUSD))
	}
	change := ModalItem{Label: "Change effort", Action: func() { a.modalCtrl.openEffortPicker(nil) }}
	lines = append(lines, "Effort   "+effort)
	a.modalCtrl.openModal(&Modal{Title: "Session details", ScrollableBody: true, BodyLines: lines, Items: []ModalItem{change}, Hint: "Enter Change effort   Esc Close", mouseSelect: true})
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

func usageGaugePercentAndFill(used, total, barW int) (pct, filled int) {
	if used <= 0 || total <= 0 {
		return 0, 0
	}
	pct = (used*100 + total/2) / total
	if used < total && pct >= 100 {
		pct = 99
	} else if pct > 100 {
		pct = 100
	}
	if barW <= 0 {
		return pct, 0
	}
	filled = (used*barW + total/2) / total
	if used < total && filled >= barW {
		filled = barW - 1
	} else if used >= total {
		filled = barW
	}
	return pct, filled
}

func (c *agentController) drawAgentAutocomplete(compRect core.Rect, v *agentPaneView) {
	a := c.a
	v.acRect = core.Rect{}
	count := min(6, len(v.acItems), compRect.Y-3)
	if count <= 0 {
		return
	}
	popW := min(compRect.W-2, 58)
	popH := count + 2
	popY := max(1, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	v.acRect = popR
	a.fill(popR, a.styles.Raised)
	inner := a.drawPaneFrame(popR, "Complete ("+v.acMode+")", "", a.styles.Muted, true, 0)
	start := max(0, v.acIdx-count+1)
	for i := 0; i < count; i++ {
		idx := start + i
		st := a.styles.Raised
		if idx == v.acIdx {
			st = a.styles.Selection.Bold(true)
			a.fill(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, st)
		}
		var hi []int
		if idx < len(v.acMatches) {
			hi = v.acMatches[idx]
		}
		hiSt := st.Foreground(a.palette.Accent).Bold(true)
		a.putHighlighted(inner.X+1, inner.Y+i, max(0, inner.W-2), v.acItems[idx], hi, st, hiSt)
		itemIdx := idx
		a.registerClick(core.Rect{X: inner.X, Y: inner.Y + i, W: inner.W, H: 1}, func() {
			v.acIdx = itemIdx
			c.acceptAgentAutocomplete(v)
		})
	}
}
