package agent

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func canAllowAlways(perm appport.PermissionItem) bool {
	if perm.CanAlways {
		return true
	}
	for _, opt := range perm.Options {
		if strings.EqualFold(opt.Kind, "allow_always") || strings.EqualFold(opt.ID, "allow_always") {
			return true
		}
	}
	return false
}

func normalizePermDecision(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "allow_once", "once", "yes", "y":
		return "allow_once"
	case "always", "allow_always":
		return "allow_always"
	case "reject", "reject_once", "reject_always", "deny", "no", "n":
		return "reject"
	case "cancel":
		return "cancel"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func permissionRiskTone(risk string) (string, kit.BadgeTone) {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "high", "critical", "destructive", "danger":
		return strings.ToUpper(strings.TrimSpace(risk)), kit.ToneError
	case "low", "safe", "read":
		return strings.ToUpper(strings.TrimSpace(risk)), kit.ToneInfo
	case "":
		return "APPROVAL", kit.ToneWarning
	default:
		return strings.ToUpper(strings.TrimSpace(risk)), kit.ToneWarning
	}
}

type permButtonSpec struct {
	label    string
	compact  string
	mini     string
	decision string
	tone     kit.BadgeTone
	enabled  bool
	primary  bool
}

func permissionButtonsFor(perm appport.PermissionItem, allowAlways bool) []permButtonSpec {
	if len(perm.Options) > 0 {
		out := make([]permButtonSpec, 0, len(perm.Options)+1)
		seen := make(map[string]bool, len(perm.Options)+1)
		for i, opt := range perm.Options {
			rawDec := strings.TrimSpace(opt.Kind)
			if rawDec == "" {
				rawDec = strings.TrimSpace(opt.ID)
			}
			decision := normalizePermDecision(rawDec)
			if decision == "" || seen[decision] {
				continue
			}
			if decision == "allow_always" && !allowAlways {
				continue
			}
			seen[decision] = true
			name := strings.TrimSpace(opt.Name)
			if name == "" {
				name = approvalDecisionLabel(decision)
			}
			tone := kit.ToneNeutral
			primary := false
			prefix := fmt.Sprintf("[%d] ", i+1)
			compact := prefix + name
			mini := fmt.Sprintf("[%d]", i+1)
			switch decision {
			case "allow_once":
				prefix = "[1/a] "
				compact = "[a] Allow"
				mini = "[a]"
				tone = kit.ToneSuccess
				primary = true
			case "allow_always":
				prefix = "[2/A] "
				compact = "[A] Always"
				mini = "[A]"
				tone = kit.ToneInfo
			case "reject":
				prefix = "[3/r] "
				compact = "[r] Reject"
				mini = "[r]"
				tone = kit.ToneError
			case "cancel":
				prefix = "[4/c] "
				compact = "[c] Cancel"
				mini = "[c]"
			}
			out = append(out, permButtonSpec{
				label:    prefix + name,
				compact:  compact,
				mini:     mini,
				decision: decision,
				tone:     tone,
				enabled:  true,
				primary:  primary,
			})
		}
		if !seen["cancel"] {
			out = append(out, permButtonSpec{
				label:    "[4/c] Cancel",
				compact:  "[c] Cancel",
				mini:     "[c]",
				decision: "cancel",
				tone:     kit.ToneNeutral,
				enabled:  true,
			})
		}
		return out
	}

	out := make([]permButtonSpec, 0, 4)
	out = append(out, permButtonSpec{
		label: "[1/a] Allow Once", compact: "[a] Allow", mini: "[a]",
		decision: "allow_once", tone: kit.ToneSuccess, enabled: true, primary: true,
	})
	if allowAlways {
		out = append(out, permButtonSpec{
			label: "[2/A] Always Allow", compact: "[A] Always", mini: "[A]",
			decision: "allow_always", tone: kit.ToneInfo, enabled: true,
		})
	}
	out = append(out,
		permButtonSpec{
			label: "[3/r] Reject", compact: "[r] Reject", mini: "[r]",
			decision: "reject", tone: kit.ToneError, enabled: true,
		},
		permButtonSpec{
			label: "[4/c] Cancel", compact: "[c] Cancel", mini: "[c]",
			decision: "cancel", tone: kit.ToneNeutral, enabled: true,
		},
	)
	return out
}

func permButtonsLayout(buttons []permButtonSpec, availW int) (mode uint8, rows int) {
	if len(buttons) == 0 || availW <= 0 {
		return 0, 1
	}
	measure := func(lbl func(permButtonSpec) string) (totalW, wrapRows int) {
		wrapRows = 1
		x := 0
		for i, b := range buttons {
			w := kit.MeasureButton(lbl(b))
			if i > 0 {
				totalW++
			}
			totalW += w
			if x > 0 && x+1+w > availW {
				wrapRows++
				x = w
			} else {
				if x > 0 {
					x++
				}
				x += w
			}
		}
		return totalW, wrapRows
	}
	if fullW, _ := measure(func(b permButtonSpec) string { return b.label }); fullW <= availW {
		return 0, 1
	}
	compactW, compactRows := measure(func(b permButtonSpec) string { return b.compact })
	if compactW <= availW {
		return 1, 1
	}
	if compactRows <= 2 {
		return 1, compactRows
	}
	_, miniRows := measure(func(b permButtonSpec) string { return b.mini })
	return 2, min(2, max(1, miniRows))
}

func (m *Model) permissionCardHeight(paneW, maxH int) int {
	if len(m.permissions) == 0 || paneW < 12 || maxH < 4 {
		return 0
	}
	perm := m.permissions[0]
	innerW := max(1, paneW-2)
	buttons := permissionButtonsFor(perm, canAllowAlways(perm))
	_, btnRows := permButtonsLayout(buttons, innerW)
	h := 3 + btnRows // top border + header row + button row(s) + bottom border
	if summary := m.permissionCardSummary(perm); summary != "" && maxH >= h+1 {
		detailLines := render.WrapText(summary, innerW)
		h += min(len(detailLines), 2)
	}
	if h > maxH {
		h = maxH
	}
	return h
}

func drawPermButton(
	c *render.Canvas,
	hits *render.HitMap,
	x, y, maxW int,
	id, label string,
	tone kit.BadgeTone,
	primary, hovered bool,
	zIndex int,
	data any,
	th theme.Theme,
) int {
	if c == nil || maxW <= 0 || label == "" {
		return 0
	}
	var st tcell.Style
	switch {
	case primary:
		if hovered {
			st = th.BadgeStyle(th.Accent)
		} else {
			st = th.BadgeStyle(th.Success)
		}
	case hovered:
		if tone == kit.ToneError {
			st = th.BadgeStyle(th.Error)
		} else if tone == kit.ToneInfo {
			st = th.BadgeStyle(th.Info)
		} else {
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
		}
	default:
		fg := th.TextPrimary
		switch tone {
		case kit.ToneError:
			fg = th.Error
		case kit.ToneInfo:
			fg = th.Info
		case kit.ToneSuccess:
			fg = th.Success
		case kit.ToneWarning:
			fg = th.Warning
		case kit.ToneNeutral:
			fg = th.TextSecondary
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2)
		if tone == kit.ToneError || tone == kit.ToneInfo || tone == kit.ToneSuccess {
			st = st.Bold(true)
		}
	}

	var w int
	if maxW <= 2 {
		w = c.DrawTextEllipsis(x, y, maxW, label, st)
	} else {
		pill := " " + render.Truncate(label, maxW-2) + " "
		w = c.DrawText(x, y, maxW, pill, st)
	}
	if hits != nil && id != "" && w > 0 {
		hits.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: w, H: 1},
			Kind:   render.HitButton,
			ID:     id,
			Data:   data,
			ZIndex: zIndex,
		})
	}
	return w
}

func (m *Model) renderPermissionCard(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if len(m.permissions) == 0 || rect.W < 12 || rect.H < 4 {
		return
	}
	perm := m.permissions[0]
	riskLabel, riskTone := permissionRiskTone(perm.Risk)
	borderColor := kit.ToneColor(riskTone, th)
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)

	subtitle := perm.ToolName
	if len(m.permissions) > 1 {
		subtitle = fmt.Sprintf("1/%d pending", len(m.permissions))
		if perm.ToolName != "" {
			subtitle = perm.ToolName + " · " + subtitle
		}
	}

	inner := c.DrawBox(rect, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(borderColor).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(borderColor).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         "⚠ Permission Required",
		TitleStyle:    tcell.StyleDefault.Foreground(borderColor).Background(bg).Bold(true),
		Subtitle:      subtitle,
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	y := inner.Y
	x := inner.X
	endX := inner.X + inner.W

	// Right-aligned [d] Details button on header row so action buttons get full bottom row width.
	detLabel := "[d] Details"
	if inner.W < 42 {
		detLabel = "[d]"
	}
	detW := kit.MeasureButton(detLabel)
	if endX-detW > x+10 {
		detX := endX - detW
		detRect := layout.Rect{X: detX, Y: y, W: detW, H: 1}
		hovered := ctx.HasHover && detRect.Contains(ctx.HoverX, ctx.HoverY)
		drawPermButton(c, hits, detX, y, detW, "agent:perm:details", detLabel, kit.ToneInfo, false, hovered, 30, permDetailActionHit{action: "open"}, th)
		endX = detX - 1
	}

	if perm.ToolName != "" && x < endX {
		toolSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		x += c.DrawTextEllipsis(x, y, endX-x, "◆ "+perm.ToolName, toolSt)
		if x+1 < endX {
			x += c.DrawText(x, y, min(3, endX-x), " · ", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		}
	}
	if x < endX {
		riskSt := tcell.StyleDefault.Foreground(kit.ToneColor(riskTone, th)).Background(bg).Bold(true)
		x += c.DrawTextEllipsis(x, y, endX-x, riskLabel, riskSt)
		if x+1 < endX {
			x += c.DrawText(x, y, min(3, endX-x), " · ", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		}
	}
	if x < endX {
		title := strings.Join(strings.Fields(perm.Title), " ")
		if title == "" {
			title = "Approve tool execution"
		}
		c.DrawTextEllipsis(x, y, endX-x, title, fillSt.Bold(true))
	}
	y++

	allowAlways := canAllowAlways(perm)
	buttons := permissionButtonsFor(perm, allowAlways)
	btnMode, btnRows := permButtonsLayout(buttons, inner.W)
	if inner.H-1 < btnRows {
		btnRows = max(1, inner.H-1)
	}
	btnStartY := inner.Y + inner.H - btnRows

	summary := m.permissionCardSummary(perm)
	if summary != "" && y < btnStartY {
		detailSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		wrapped := render.WrapText(summary, inner.W)
		detailStartY := y
		availRows := btnStartY - y
		shown := min(availRows, len(wrapped))
		for i := 0; i < shown; i++ {
			ln := wrapped[i]
			if i == shown-1 && len(wrapped) > shown && inner.W > 2 {
				ln = render.Truncate(ln, inner.W-1) + "…"
			}
			c.DrawTextEllipsis(inner.X, y, inner.W, ln, detailSt)
			y++
		}
		if shown > 0 && hits != nil {
			hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: inner.X, Y: detailStartY, W: inner.W, H: shown},
				Kind:   render.HitButton,
				ID:     "agent:perm:detail_area",
				Data:   permDetailActionHit{action: "open"},
				ZIndex: 28,
			})
		}
	}

	if m.resolvingPermID != "" && m.resolvingPermID == perm.ID {
		resSt := tcell.StyleDefault.Foreground(th.Info).Background(bg).Bold(true)
		c.DrawTextEllipsis(inner.X, btnStartY, inner.W, "◐ Resolving…", resSt)
		return
	}

	bx := inner.X
	by := btnStartY
	btnEndX := inner.X + inner.W
	for _, btn := range buttons {
		lbl := btn.label
		if btnMode == 1 {
			lbl = btn.compact
		} else if btnMode == 2 {
			lbl = btn.mini
		}
		bw := kit.MeasureButton(lbl)
		if bx > inner.X && bx+bw > btnEndX && by+1 < inner.Y+inner.H {
			by++
			bx = inner.X
		}
		if bx >= btnEndX {
			break
		}
		drawW := min(bw, btnEndX-bx)
		btnRect := layout.Rect{X: bx, Y: by, W: drawW, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		w := drawPermButton(
			c, hits, bx, by, btnEndX-bx,
			"agent:perm:"+btn.decision, lbl, btn.tone, btn.primary, hovered,
			30, approvalButtonHit{permissionID: perm.ID, decision: btn.decision}, th,
		)
		bx += w + 1
	}
}

func (m *Model) permGraceActive(permID string) bool {
	if m.permGrace <= 0 || permID == "" || m.permSeenAt == nil {
		return false
	}
	seen, ok := m.permSeenAt[permID]
	if !ok {
		return false
	}
	return m.nowTime().Sub(seen) < m.permGrace
}

func (m *Model) handlePermissionKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if len(m.permissions) == 0 {
		return nil, false
	}
	perm := m.permissions[0]

	if m.permDetailOpen {
		return m.handlePermissionDetailKey(name, perm, ctx), true
	}

	dispatchGuarded := func(decision string) (runtime.Cmd, bool) {
		if m.permGraceActive(perm.ID) {
			m.setNotice("Hold on — review permission first (or Alt+Y/R)", kit.ToneWarning, ctx)
			return nil, true
		}
		return m.dispatchPermission(perm, decision, ctx), true
	}

	// Always-available modifier shortcuts bypass draft text & grace window
	// (Alt+Y/Alt+Shift+Y/Alt+R/Alt+C/Alt+D match Legacy Dodo and never collide with Alt+1..9 workspaces).
	switch name {
	case "alt+y":
		return m.dispatchPermission(perm, "allow_once", ctx), true
	case "alt+shift+y":
		return m.dispatchPermission(perm, "allow_always", ctx), true
	case "alt+r":
		return m.dispatchPermission(perm, "reject", ctx), true
	case "alt+c":
		return m.dispatchPermission(perm, "cancel", ctx), true
	case "alt+1":
		return dispatchGuarded("allow_once")
	case "alt+2":
		return dispatchGuarded("allow_always")
	case "alt+3":
		return dispatchGuarded("reject")
	case "alt+4":
		return dispatchGuarded("cancel")
	case "alt+d":
		m.openPermissionDetails(perm, ctx)
		return nil, true
	}

	// Direct shortcuts work when composer is empty or unfocused.
	if m.composerFocused && !m.composer.Empty() {
		return nil, false
	}
	switch name {
	case "1", "a":
		return dispatchGuarded("allow_once")
	case "2", "A", "shift+a":
		return dispatchGuarded("allow_always")
	case "3", "r":
		return dispatchGuarded("reject")
	case "4", "c":
		return dispatchGuarded("cancel")
	case "escape":
		if m.permGraceActive(perm.ID) {
			m.setNotice("Permission just appeared — press Esc again to cancel", kit.ToneWarning, ctx)
			return nil, true
		}
		return m.dispatchPermission(perm, "cancel", ctx), true
	case "d":
		m.openPermissionDetails(perm, ctx)
		return nil, true
	case "y":
		if payload := m.permissionCopyPayload(perm); payload != "" && ctx.CopyText != nil {
			ctx.CopyText(payload)
			m.setNotice("Copied permission payload", kit.ToneSuccess, ctx)
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) dispatchPermission(perm appport.PermissionItem, decision string, ctx pane.Context) runtime.Cmd {
	decision = normalizePermDecision(decision)
	if m.resolvingPermID != "" && m.resolvingPermID == perm.ID {
		return nil
	}
	if decision == "allow_always" && !canAllowAlways(perm) {
		m.setNotice("Always Allow is not permitted for this action", kit.ToneWarning, ctx)
		return nil
	}
	if m.approvals == nil {
		m.setNotice("Approval port unavailable", kit.ToneError, ctx)
		return nil
	}
	m.resolvingPermID = perm.ID
	return m.resolvePermissionCmd(perm, decision)
}
