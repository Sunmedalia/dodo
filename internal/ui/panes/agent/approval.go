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

func (m *Model) permissionCardHeight(paneW, maxH int) int {
	if len(m.permissions) == 0 || maxH < 4 {
		return 0
	}
	perm := m.permissions[0]
	h := 4 // top border + header row + button row + bottom border
	if strings.TrimSpace(perm.Detail) != "" && maxH >= 5 {
		detailLines := render.WrapText(strings.TrimSpace(perm.Detail), max(12, paneW-4))
		h += min(len(detailLines), 2)
	}
	if h > maxH {
		h = maxH
	}
	return h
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
	if perm.ToolName != "" && x < endX {
		x += kit.DrawStatusChip(c, x, y, endX-x, "◆", perm.ToolName, kit.ToneAccent, th) + 1
	}
	if x < endX {
		x += kit.DrawStatusChip(c, x, y, endX-x, "•", riskLabel, riskTone, th) + 1
	}
	if x < endX {
		title := perm.Title
		if title == "" {
			title = "Approve tool execution"
		}
		c.DrawTextEllipsis(x, y, endX-x, title, fillSt.Bold(true))
	}
	y++

	btnY := inner.Y + inner.H - 1
	if strings.TrimSpace(perm.Detail) != "" && y < btnY {
		detailSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		for _, ln := range render.WrapText(strings.TrimSpace(perm.Detail), inner.W) {
			if y >= btnY {
				break
			}
			c.DrawTextEllipsis(inner.X, y, inner.W, ln, detailSt)
			y++
		}
	}

	if m.resolvingPermID == perm.ID {
		kit.DrawStatusChip(c, inner.X, btnY, inner.W, "◐", "Resolving…", kit.ToneInfo, th)
		return
	}

	allowAlways := canAllowAlways(perm)
	buttons := permissionButtonsFor(perm, allowAlways)

	bx := inner.X
	for _, btn := range buttons {
		if bx >= endX {
			break
		}
		tone := btn.tone
		if !btn.enabled {
			tone = kit.ToneNeutral
		}
		bw := min(kit.MeasureButton(btn.label), endX-bx)
		btnRect := layout.Rect{X: bx, Y: btnY, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		w := kit.DrawButton(c, hits, bx, btnY, endX-bx, kit.ButtonSpec{
			ID:      "agent:perm:" + btn.decision,
			Label:   btn.label,
			Tone:    tone,
			Hovered: hovered,
			Primary: btn.primary,
			ZIndex:  30,
			Data:    approvalButtonHit{permissionID: perm.ID, decision: btn.decision},
		}, th)
		bx += w + 1
	}

	if bx < endX {
		detLabel := "[d] Details"
		bw := min(kit.MeasureButton(detLabel), endX-bx)
		if bw >= 5 {
			btnRect := layout.Rect{X: bx, Y: btnY, W: bw, H: 1}
			hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
			kit.DrawButton(c, hits, bx, btnY, endX-bx, kit.ButtonSpec{
				ID:      "agent:perm:details",
				Label:   detLabel,
				Tone:    kit.ToneNeutral,
				Hovered: hovered,
				ZIndex:  30,
				Data:    permDetailActionHit{action: "open"},
			}, th)
		}
	}
}

type permButtonSpec struct {
	label    string
	decision string
	tone     kit.BadgeTone
	enabled  bool
	primary  bool
}

func permissionButtonsFor(perm appport.PermissionItem, allowAlways bool) []permButtonSpec {
	if len(perm.Options) > 0 {
		out := make([]permButtonSpec, 0, len(perm.Options))
		for i, opt := range perm.Options {
			decision := strings.TrimSpace(opt.Kind)
			if decision == "" {
				decision = strings.TrimSpace(opt.ID)
			}
			name := strings.TrimSpace(opt.Name)
			if name == "" {
				name = approvalDecisionLabel(decision)
			}
			tone := kit.ToneNeutral
			primary := false
			prefix := fmt.Sprintf("[%d] ", i+1)
			enabled := true
			switch strings.ToLower(decision) {
			case "allow_once":
				prefix = "[1/a] "
				tone = kit.ToneSuccess
				primary = true
			case "allow_always":
				prefix = "[2/A] "
				tone = kit.ToneInfo
				enabled = allowAlways
			case "reject":
				prefix = "[3/r] "
				tone = kit.ToneError
			case "cancel":
				prefix = "[4/c] "
			}
			out = append(out, permButtonSpec{
				label:    prefix + name,
				decision: decision,
				tone:     tone,
				enabled:  enabled,
				primary:  primary,
			})
		}
		return out
	}
	return []permButtonSpec{
		{"[1/a] Allow Once", "allow_once", kit.ToneSuccess, true, true},
		{"[2/A] Always Allow", "allow_always", kit.ToneInfo, allowAlways, false},
		{"[3/r] Reject", "reject", kit.ToneError, true, false},
		{"[4/c] Cancel", "cancel", kit.ToneNeutral, true, false},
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

func (m *Model) permissionCopyPayload(perm appport.PermissionItem) string {
	if d := strings.TrimSpace(perm.Detail); d != "" {
		return d
	}
	if t := strings.TrimSpace(perm.Title); t != "" {
		return t
	}
	return perm.ToolName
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
			m.setNotice("Hold on — review permission first", kit.ToneWarning, ctx)
			return nil, true
		}
		return m.dispatchPermission(perm, decision, ctx), true
	}

	// Alt+1..4 and Alt+D always work even while typing a draft in composer.
	switch name {
	case "alt+1":
		return dispatchGuarded("allow_once")
	case "alt+2":
		return dispatchGuarded("allow_always")
	case "alt+3":
		return dispatchGuarded("reject")
	case "alt+4":
		return dispatchGuarded("cancel")
	case "alt+d":
		m.permDetailOpen = true
		m.permDetailScroll = 0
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
	case "d":
		m.permDetailOpen = true
		m.permDetailScroll = 0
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

func (m *Model) handlePermissionDetailKey(name string, perm appport.PermissionItem, ctx pane.Context) runtime.Cmd {
	switch name {
	case "escape", "d", "q":
		m.permDetailOpen = false
		m.permDetailScroll = 0
	case "j", "down":
		m.permDetailScroll++
	case "k", "up":
		if m.permDetailScroll > 0 {
			m.permDetailScroll--
		}
	case "pagedown", "ctrl+d":
		m.permDetailScroll += 8
	case "pageup", "ctrl+u":
		m.permDetailScroll = max(0, m.permDetailScroll-8)
	case "g", "home":
		m.permDetailScroll = 0
	case "c", "y":
		if payload := m.permissionCopyPayload(perm); payload != "" && ctx.CopyText != nil {
			ctx.CopyText(payload)
			m.setNotice("Copied permission payload", kit.ToneSuccess, ctx)
		}
	case "1", "a":
		if !m.permGraceActive(perm.ID) {
			m.permDetailOpen = false
			return m.dispatchPermission(perm, "allow_once", ctx)
		}
	case "2", "A", "shift+a":
		if !m.permGraceActive(perm.ID) {
			m.permDetailOpen = false
			return m.dispatchPermission(perm, "allow_always", ctx)
		}
	case "3", "r":
		if !m.permGraceActive(perm.ID) {
			m.permDetailOpen = false
			return m.dispatchPermission(perm, "reject", ctx)
		}
	}
	return nil
}

func (m *Model) renderPermissionDetailsModal(c *render.Canvas, hits *render.HitMap, bounds layout.Rect, th theme.Theme, ctx pane.Context) {
	if !m.permDetailOpen || len(m.permissions) == 0 || bounds.W < 20 || bounds.H < 8 {
		return
	}
	perm := m.permissions[0]
	riskLabel, riskTone := permissionRiskTone(perm.Risk)
	borderColor := kit.ToneColor(riskTone, th)
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)

	w := min(bounds.W-4, max(44, bounds.W*80/100))
	h := min(bounds.H-4, max(10, bounds.H*75/100))
	boxRect := layout.Rect{
		X: bounds.X + (bounds.W-w)/2,
		Y: bounds.Y + (bounds.H-h)/2,
		W: w,
		H: h,
	}
	if hits != nil {
		hits.Add(render.HitTarget{Rect: bounds, Kind: render.HitBackdrop, ID: "agent:perm_detail:backdrop", ZIndex: 69})
		hits.Add(render.HitTarget{Rect: boxRect, Kind: render.HitModal, ID: "agent:perm_detail:modal", ZIndex: 70})
	}

	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(borderColor).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(borderColor).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         "Permission Details · " + perm.ToolName,
		TitleStyle:    tcell.StyleDefault.Foreground(borderColor).Background(bg).Bold(true),
		Subtitle:      riskLabel,
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	if inner.W <= 0 || inner.H < 3 {
		return
	}

	c.DrawTextEllipsis(inner.X, inner.Y, inner.W, perm.Title, fillSt.Bold(true))
	bodyTop := inner.Y + 1
	bodyH := inner.H - 2
	bodyW := max(1, inner.W-1)

	detailText := strings.TrimSpace(perm.Detail)
	if detailText == "" {
		detailText = "(no additional payload details)"
	}
	lines := render.WrapText(detailText, bodyW)
	maxOff := max(0, len(lines)-bodyH)
	if m.permDetailScroll > maxOff {
		m.permDetailScroll = maxOff
	}
	if m.permDetailScroll < 0 {
		m.permDetailScroll = 0
	}
	detailSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	for row := 0; row < bodyH; row++ {
		idx := m.permDetailScroll + row
		if idx >= len(lines) {
			break
		}
		c.DrawTextEllipsis(inner.X, bodyTop+row, bodyW, lines[idx], detailSt)
	}
	if len(lines) > bodyH && inner.W > 2 {
		sbRect := layout.Rect{X: inner.X + inner.W - 1, Y: bodyTop, W: 1, H: bodyH}
		c.DrawScrollbar(sbRect, len(lines), bodyH, m.permDetailScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg), tcell.StyleDefault.Foreground(th.Accent).Background(bg))
	}

	btnY := inner.Y + inner.H - 1
	bx := inner.X
	endX := inner.X + inner.W
	drawBtn := func(id, label string, tone kit.BadgeTone, data any) {
		if bx >= endX {
			return
		}
		bw := min(kit.MeasureButton(label), endX-bx)
		btnRect := layout.Rect{X: bx, Y: btnY, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		w := kit.DrawButton(c, hits, bx, btnY, endX-bx, kit.ButtonSpec{
			ID:      id,
			Label:   label,
			Tone:    tone,
			Hovered: hovered,
			ZIndex:  72,
			Data:    data,
		}, th)
		bx += w + 1
	}
	drawBtn("agent:perm_detail:copy", "[c] Copy", kit.ToneInfo, permDetailActionHit{action: "copy"})
	drawBtn("agent:perm_detail:allow", "[a] Allow Once", kit.ToneSuccess, approvalButtonHit{permissionID: perm.ID, decision: "allow_once"})
	drawBtn("agent:perm_detail:reject", "[r] Reject", kit.ToneError, approvalButtonHit{permissionID: perm.ID, decision: "reject"})
	drawBtn("agent:perm_detail:close", "[Esc] Close", kit.ToneNeutral, permDetailActionHit{action: "close"})
}

func (m *Model) dispatchPermission(perm appport.PermissionItem, decision string, ctx pane.Context) runtime.Cmd {
	if m.resolvingPermID == perm.ID {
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
