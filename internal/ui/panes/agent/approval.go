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
	if len(perm.Options) == 0 {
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

func (m *Model) renderPermissionCard(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme) {
	if len(m.permissions) == 0 || rect.W < 12 || rect.H < 4 {
		return
	}
	perm := m.permissions[0]
	riskLabel, riskTone := permissionRiskTone(perm.Risk)
	borderColor := kit.ToneColor(riskTone, th)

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
		BorderStyle:   tcell.StyleDefault.Foreground(borderColor).Background(th.Surface2),
		FocusedStyle:  tcell.StyleDefault.Foreground(borderColor).Background(th.Surface2),
		Fill:          true,
		FillStyle:     th.ElevatedStyle(),
		Title:         "⚠ Permission Required",
		TitleStyle:    tcell.StyleDefault.Foreground(borderColor).Background(th.Surface2).Bold(true),
		Subtitle:      subtitle,
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2),
	})
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	y := inner.Y
	x := inner.X
	endX := inner.X + inner.W
	if perm.ToolName != "" && x < endX {
		w := kit.DrawBadge(c, x, y, endX-x, perm.ToolName, kit.ToneAccent, th)
		x += w + 1
	}
	if x < endX {
		w := kit.DrawBadge(c, x, y, endX-x, riskLabel, riskTone, th)
		x += w + 1
	}
	if x < endX {
		title := perm.Title
		if title == "" {
			title = "Approve tool execution"
		}
		c.DrawTextEllipsis(x, y, endX-x, title, th.ElevatedStyle().Bold(true))
	}
	y++

	btnY := inner.Y + inner.H - 1
	if strings.TrimSpace(perm.Detail) != "" && y < btnY {
		detailSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface2)
		for _, ln := range render.WrapText(strings.TrimSpace(perm.Detail), inner.W) {
			if y >= btnY {
				break
			}
			c.DrawTextEllipsis(inner.X, y, inner.W, ln, detailSt)
			y++
		}
	}

	if m.resolvingPermID == perm.ID {
		kit.DrawBadge(c, inner.X, btnY, inner.W, "Resolving…", kit.ToneInfo, th)
		return
	}

	allowAlways := canAllowAlways(perm)
	buttons := []struct {
		label    string
		decision string
		tone     kit.BadgeTone
		enabled  bool
	}{
		{"[1/a] Allow Once", "allow_once", kit.ToneSuccess, true},
		{"[2/A] Always Allow", "allow_always", kit.ToneInfo, allowAlways},
		{"[3/r] Reject", "reject", kit.ToneError, true},
		{"[4/c] Cancel", "cancel", kit.ToneNeutral, true},
	}

	bx := inner.X
	for i, btn := range buttons {
		if bx >= endX {
			break
		}
		tone := btn.tone
		if !btn.enabled {
			tone = kit.ToneNeutral
		}
		w := kit.DrawBadge(c, bx, btnY, endX-bx, btn.label, tone, th)
		if hits != nil && w > 0 {
			hits.Add(render.HitTarget{
				Rect:   layout.Rect{X: bx, Y: btnY, W: w, H: 1},
				Kind:   render.HitButton,
				ID:     "agent:perm:" + btn.decision,
				Index:  i,
				Data:   approvalButtonHit{permissionID: perm.ID, decision: btn.decision},
				ZIndex: 30,
			})
		}
		bx += w + 1
	}
}

func (m *Model) handlePermissionKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if len(m.permissions) == 0 {
		return nil, false
	}
	perm := m.permissions[0]

	// Alt+1..4 always work even while typing a draft in composer.
	switch name {
	case "alt+1":
		return m.dispatchPermission(perm, "allow_once", ctx), true
	case "alt+2":
		return m.dispatchPermission(perm, "allow_always", ctx), true
	case "alt+3":
		return m.dispatchPermission(perm, "reject", ctx), true
	case "alt+4":
		return m.dispatchPermission(perm, "cancel", ctx), true
	}

	// Direct 1/a, 2/A, 3/r, 4/c shortcuts work when composer is empty or unfocused.
	if m.composerFocused && !m.composer.Empty() {
		return nil, false
	}
	switch name {
	case "1", "a":
		return m.dispatchPermission(perm, "allow_once", ctx), true
	case "2", "A", "shift+a":
		return m.dispatchPermission(perm, "allow_always", ctx), true
	case "3", "r":
		return m.dispatchPermission(perm, "reject", ctx), true
	case "4", "c":
		return m.dispatchPermission(perm, "cancel", ctx), true
	}
	return nil, false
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
