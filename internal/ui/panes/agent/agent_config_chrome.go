package agent

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type cfgBtnItem struct {
	id      string
	label   string
	tone    kit.BadgeTone
	active  bool
	primary bool
	data    any
}

func (m *Model) agentCfgFooterHints() []kit.KeyHint {
	switch {
	case m.cfgOverlay.remote != nil:
		rp := m.cfgOverlay.remote
		confirmLbl := "Apply"
		if rp.forFormDraft {
			confirmLbl = fmt.Sprintf("Use (%d)", rp.checkedCount())
		} else {
			toAdd, toRemove, _ := rp.syncCounts()
			switch {
			case toAdd > 0 && toRemove > 0:
				confirmLbl = fmt.Sprintf("Apply (+%d/-%d)", toAdd, toRemove)
			case toAdd > 0:
				confirmLbl = fmt.Sprintf("Add +%d", toAdd)
			case toRemove > 0:
				confirmLbl = fmt.Sprintf("Remove -%d", toRemove)
			default:
				confirmLbl = "Sync"
			}
		}
		newLbl := "New Only"
		if rp.onlyNew {
			newLbl = "Show All"
		}
		return []kit.KeyHint{
			{Key: "↑/↓", Label: "Nav"},
			{Key: "Space", Label: "Toggle"},
			{Key: "Ctrl+A", Label: "All"},
			{Key: "Tab", Label: newLbl},
			{Key: "Ctrl+R", Label: "Refresh"},
			{Key: "Enter", Label: confirmLbl},
			{Key: "Esc", Label: "Back"},
		}
	case m.cfgOverlay.form != nil:
		if m.cfgOverlay.form.Modal != nil && len(m.cfgOverlay.form.Modal.FooterHints) > 0 {
			return m.cfgOverlay.form.Modal.FooterHints
		}
		return []kit.KeyHint{
			{Key: "Tab", Label: "Next"},
			{Key: "Ctrl+S", Label: "Save"},
			{Key: "Esc", Label: "Back"},
		}
	case m.cfgOverlay.presetPicker != nil:
		return []kit.KeyHint{
			{Key: "↑/↓", Label: "Select"},
			{Key: "Enter", Label: "Configure"},
			{Key: "Esc", Label: "Back"},
		}
	case m.cfgOverlay.mcpSecrets != nil:
		return []kit.KeyHint{
			{Key: "j/k", Label: "Nav"},
			{Key: "Enter", Label: "Select"},
			{Key: "a", Label: "Add"},
			{Key: "d", Label: "Delete Key"},
			{Key: "Esc", Label: "Back"},
		}
	case m.cfgOverlay.mcpDetail != nil:
		return []kit.KeyHint{
			{Key: "j/k", Label: "Scroll"},
			{Key: "b", Label: "Bound Secrets"},
			{Key: "Esc", Label: "Back"},
		}
	}

	hints := []kit.KeyHint{{Key: "1-6/Tab", Label: "Section"}}
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Edit"},
			kit.KeyHint{Key: "m", Label: "Models"},
			kit.KeyHint{Key: "a", Label: "Add"},
			kit.KeyHint{Key: "f", Label: "Fetch"},
			kit.KeyHint{Key: "t", Label: "Test"},
			kit.KeyHint{Key: "x", Label: "Toggle"},
			kit.KeyHint{Key: "d", Label: "Delete"},
		)
	case agentCfgModels:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Set Default"},
			kit.KeyHint{Key: "[/]", Label: "Provider"},
			kit.KeyHint{Key: "/", Label: "Filter"},
			kit.KeyHint{Key: "a", Label: "Add"},
			kit.KeyHint{Key: "e", Label: "Edit"},
			kit.KeyHint{Key: "x", Label: "Toggle"},
			kit.KeyHint{Key: "f", Label: "Fetch"},
			kit.KeyHint{Key: "s", Label: "Sync"},
			kit.KeyHint{Key: "d", Label: "Delete"},
		)
	case agentCfgAPIKeys:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Set/Toggle"},
			kit.KeyHint{Key: "d", Label: "Clear Key"},
		)
	case agentCfgMCP:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Toggle/Inspect"},
			kit.KeyHint{Key: "a", Label: "Add"},
			kit.KeyHint{Key: "e", Label: "Edit"},
			kit.KeyHint{Key: "b", Label: "Secrets"},
			kit.KeyHint{Key: "r", Label: "Reconnect"},
			kit.KeyHint{Key: "d", Label: "Delete"},
		)
	case agentCfgSkills:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Toggle"},
			kit.KeyHint{Key: "a", Label: "Add Dir"},
			kit.KeyHint{Key: "d", Label: "Remove Dir"},
		)
	case agentCfgSafety:
		hints = append(hints,
			kit.KeyHint{Key: "Enter", Label: "Edit/Toggle"},
			kit.KeyHint{Key: "/", Label: "Filter"},
			kit.KeyHint{Key: "R", Label: "Reset"},
		)
	}
	hints = append(hints, kit.KeyHint{Key: "Esc", Label: "Close"})
	return hints
}

func (m *Model) cfgTabLabel(tab agentCfgTab) string {
	for _, t := range agentCfgTabs {
		if t.tab == tab {
			return t.label
		}
	}
	return "Config"
}

func (m *Model) cfgTabBadge(tab agentCfgTab) (string, kit.BadgeTone) {
	s := m.cfgOverlay.snap
	e := m.cfgOverlay.eco
	switch tab {
	case agentCfgProviders:
		if len(s.Providers) > 0 {
			return fmt.Sprintf("%d", len(s.Providers)), kit.ToneNeutral
		}
	case agentCfgModels:
		if len(s.Models) > 0 {
			return fmt.Sprintf("%d", len(s.Models)), kit.ToneNeutral
		}
	case agentCfgAPIKeys:
		if e.SecretsPath != "" && !e.SecretsModeOK {
			return "⚠", kit.ToneWarning
		}
		for _, p := range s.Providers {
			if !p.Disabled && providerMissingAPIKey(p) {
				return "○", kit.ToneWarning
			}
		}
		if len(s.Providers) > 0 {
			return "✓", kit.ToneSuccess
		}
	case agentCfgMCP:
		for _, srv := range e.MCPServers {
			if srv.SecretRebindRequired {
				return "⚠", kit.ToneWarning
			}
		}
		if len(e.MCPServers) > 0 {
			return fmt.Sprintf("%d", len(e.MCPServers)), kit.ToneNeutral
		}
	case agentCfgSkills:
		if len(e.Skills) > 0 {
			return fmt.Sprintf("%d", len(e.Skills)), kit.ToneNeutral
		}
	}
	return "", kit.ToneNeutral
}

func (m *Model) agentCfgToolbarButtons() []cfgBtnItem {
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		return []cfgBtnItem{
			{id: "agent:cfg:act:models", label: "Models", tone: kit.ToneNeutral, data: agentCfgActionHit{action: "models"}},
			{id: "agent:cfg:act:test", label: "Test", tone: kit.ToneNeutral, data: agentCfgActionHit{action: "test"}},
			{id: "agent:cfg:act:fetch", label: "↻ Fetch", tone: kit.ToneInfo, data: agentCfgActionHit{action: "fetch"}},
			{id: "agent:cfg:act:add", label: "+ Add", tone: kit.ToneAccent, primary: true, data: agentCfgActionHit{action: "add"}},
		}
	case agentCfgModels:
		fetchLbl := "↻ Fetch"
		if pf := strings.TrimSpace(m.cfgOverlay.modelProvFilter); pf != "" {
			fetchLbl = "↻ Fetch " + pf
		}
		return []cfgBtnItem{
			{id: "agent:cfg:act:sync", label: "Sync", tone: kit.ToneNeutral, data: agentCfgActionHit{action: "sync"}},
			{id: "agent:cfg:act:fetch", label: fetchLbl, tone: kit.ToneInfo, data: agentCfgActionHit{action: "fetch"}},
			{id: "agent:cfg:act:add", label: "+ Add", tone: kit.ToneAccent, primary: true, data: agentCfgActionHit{action: "add"}},
		}
	case agentCfgAPIKeys:
		if m.cfgOverlay.eco.SecretsPath != "" && !m.cfgOverlay.eco.SecretsModeOK {
			return []cfgBtnItem{
				{id: "agent:cfg:act:fix_perms", label: "⚠ Fix 0600", tone: kit.ToneWarning, data: agentCfgActionHit{action: "fix_perms"}},
			}
		}
	case agentCfgMCP:
		return []cfgBtnItem{
			{id: "agent:cfg:act:secrets", label: "Secrets", tone: kit.ToneInfo, data: agentCfgActionHit{action: "secrets"}},
			{id: "agent:cfg:act:add", label: "+ Add", tone: kit.ToneAccent, primary: true, data: agentCfgActionHit{action: "add"}},
		}
	case agentCfgSkills:
		return []cfgBtnItem{
			{id: "agent:cfg:act:add", label: "+ Add Dir", tone: kit.ToneAccent, primary: true, data: agentCfgActionHit{action: "add"}},
		}
	case agentCfgSafety:
		return []cfgBtnItem{
			{id: "agent:cfg:act:filter", label: "/ Filter", tone: kit.ToneInfo, active: m.cfgOverlay.safetyFilterActive, data: agentCfgActionHit{action: "filter"}},
		}
	}
	return nil
}

func (m *Model) inspectorActionHint(row agentCfgRow) string {
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if row.providerID == "" {
			return "Press 'a' or click + Add to configure your first LLM provider"
		}
		return "Click again or Enter to Edit · m View Models · f Fetch /models · t Test · x Toggle · d Delete"
	case agentCfgModels:
		if row.modelID == "" {
			return "Press 'f' to fetch /models from a provider or 'a' to add a custom model"
		}
		return "Click again or Enter to Set Default · e Edit Limits · x Toggle · s Sync Metadata · d Delete"
	case agentCfgAPIKeys:
		if strings.HasPrefix(row.id, "key:prov:") {
			return "Click again or Enter to Set/Rotate Key · d Clear saved key"
		}
		return "Click again or Enter to change backend or repair secrets permissions"
	case agentCfgMCP:
		if !strings.HasPrefix(row.id, "mcp:") || row.id == "mcp:empty" {
			return "Press 'a' or click + Add to configure a stdio or HTTP MCP server"
		}
		if row.badge != "" && row.badge != "global" {
			return "Click again or Enter to Inspect read-only server · b Manage bound secrets · a Global override"
		}
		return "Click again or Enter to Toggle · e Edit · b Bound Secrets · r Reconnect · d Delete"
	case agentCfgSkills:
		if strings.HasPrefix(row.id, "skill:dir:") {
			return "Press 'd' to remove directory · 'a' to add another extra skills path"
		}
		return "Click again or Enter to Toggle · 'a' to add extra skills directory"
	case agentCfgSafety:
		return "Click again or Enter to Toggle/Edit · / Search settings · R Reset selected to default"
	}
	return ""
}

// drawCfgBtn renders an inline button tailored for modal surfaces (PopupBG at
// rest instead of darker Surface0 blocks) with hover, active, and primary states.
func drawCfgBtn(c *render.Canvas, hm *render.HitMap, x, y, maxW int, spec kit.ButtonSpec, th theme.Theme) int {
	if c == nil || maxW <= 0 || spec.Label == "" {
		return 0
	}
	bg := th.PopupBG()
	var st tcell.Style
	switch {
	case spec.Primary:
		if spec.Hovered {
			st = th.BadgeStyle(th.Accent)
		} else {
			st = tcell.StyleDefault.Foreground(th.TextInverted).Background(th.TextPrimary).Bold(true)
		}
	case spec.Active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case spec.Hovered:
		fg := th.TextPrimary
		if spec.Tone == kit.ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	default:
		fg := th.TextSecondary
		if spec.Tone == kit.ToneWarning {
			fg = th.Warning
		} else if spec.Tone == kit.ToneError {
			fg = th.Error
		} else if spec.Tone == kit.ToneInfo || spec.Tone == kit.ToneAccent {
			fg = th.Accent
		}
		st = tcell.StyleDefault.Foreground(fg).Background(bg)
	}
	var w int
	if maxW <= 2 {
		w = c.DrawTextEllipsis(x, y, maxW, spec.Label, st)
	} else {
		pill := " " + render.Truncate(spec.Label, maxW-2) + " "
		w = c.DrawText(x, y, maxW, pill, st)
	}
	if hm != nil && spec.ID != "" && w > 0 {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: w, H: 1},
			Kind:   render.HitButton,
			ID:     spec.ID,
			Data:   spec.Data,
			ZIndex: spec.ZIndex,
		})
	}
	return w
}

func (m *Model) renderAgentCfgBreadcrumb(
	body *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	bodyZ int,
	th theme.Theme,
	hoverID string,
	crumbs []string,
	rightBtns []cfgBtnItem,
) layout.Rect {
	if rect.W <= 0 || rect.H <= 0 {
		return layout.Rect{}
	}
	bg := th.PopupBG()
	y := rect.Y
	body.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))

	backID := "agent:cfg:back"
	lx := rect.X + 1
	endX := rect.X + rect.W - 1

	if len(rightBtns) > 0 && rect.W >= 44 {
		ax := endX
		for i := len(rightBtns) - 1; i >= 0; i-- {
			b := rightBtns[i]
			bw := kit.MeasureButton(b.label)
			if ax-bw <= lx+18 {
				break
			}
			ax -= bw
			drawCfgBtn(body, hm, ax, y, bw, kit.ButtonSpec{
				ID:      b.id,
				Label:   b.label,
				Tone:    b.tone,
				Hovered: hoverID != "" && hoverID == b.id,
				Active:  b.active,
				Primary: b.primary,
				ZIndex:  bodyZ + 2,
				Data:    b.data,
			}, th)
			ax--
		}
		endX = ax
	}

	bw := drawCfgBtn(body, hm, lx, y, max(0, endX-lx), kit.ButtonSpec{
		ID:      backID,
		Label:   "← Esc",
		Tone:    kit.ToneNeutral,
		Hovered: hoverID == backID,
		ZIndex:  bodyZ + 2,
		Data:    agentCfgBackHit{},
	}, th)
	lx += bw + 1

	mutedSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	leafSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg).Bold(true)
	for i, part := range crumbs {
		if lx >= endX {
			break
		}
		if i > 0 {
			sep := " › "
			if lx+render.MeasureWidth(sep) >= endX {
				break
			}
			lx += body.DrawText(lx, y, endX-lx, sep, mutedSt)
		}
		st := mutedSt
		if i == len(crumbs)-1 {
			st = leafSt
		}
		lx += body.DrawTextEllipsis(lx, y, max(1, endX-lx), part, st)
	}

	if rect.H <= 1 {
		return layout.Rect{}
	}
	body.DrawHLine(rect.X, y+1, rect.W, '─', th.RuleStyle())
	return layout.Rect{X: rect.X, Y: y + 2, W: rect.W, H: max(0, rect.H-2)}
}
