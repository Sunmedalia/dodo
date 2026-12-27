package agent

import (
	"strings"

	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleAgentCfgKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.confirm != nil {
		return m.handleAgentCfgConfirmResult(m.cfgOverlay.confirm.HandleKey(ev), ctx)
	}
	if m.cfgOverlay.remote != nil {
		return m.handleRemoteModelPickerKey(ev, ctx)
	}
	if m.cfgOverlay.form != nil {
		res := m.cfgOverlay.form.HandleKey(ev)
		return m.finishAgentCfgForm(res, ctx)
	}
	if m.cfgOverlay.mcpSecrets != nil {
		return m.handleMCPSecretsKey(ev, ctx)
	}
	if m.cfgOverlay.mcpDetail != nil {
		return m.handleMCPDetailKey(ev, ctx)
	}
	if m.cfgOverlay.presetPicker != nil {
		return m.handleProviderPresetPickerKey(ev, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilterActive {
		if m.cfgOverlay.modelFilter == nil {
			m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
		}
		switch name {
		case "escape":
			if m.cfgOverlay.modelFilter.Value() != "" {
				m.cfgOverlay.modelFilter.SetValue("")
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
			m.cfgOverlay.modelFilterActive = false
			return nil
		case "enter":
			m.cfgOverlay.modelFilterActive = false
			return nil
		case "up", "ctrl+p":
			if m.cfgOverlay.selected > 0 {
				m.cfgOverlay.selected--
			}
			return nil
		case "down", "ctrl+n":
			if m.cfgOverlay.selected+1 < len(m.cfgOverlay.rows) {
				m.cfgOverlay.selected++
			}
			return nil
		default:
			if _, changed := m.cfgOverlay.modelFilter.HandleKey(ev, name); changed {
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
			return nil
		}
	}
	switch name {
	case "escape", "q":
		if name == "escape" && m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilter != nil && m.cfgOverlay.modelFilter.Value() != "" {
			m.cfgOverlay.modelFilter.SetValue("")
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
			return nil
		}
		m.closeAgentConfigOverlay()
		return nil
	case "/":
		if m.cfgOverlay.tab == agentCfgModels {
			if m.cfgOverlay.modelFilter == nil {
				m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
			}
			m.cfgOverlay.modelFilterActive = true
			return nil
		}
	case "1", "2", "3", "4", "5", "6":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(agentCfgTabs) {
			m.cfgOverlay.tab = agentCfgTabs[idx].tab
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.cfgOverlay.modelFilterActive = false
			m.rebuildAgentCfgRows()
		}
		return nil
	case "tab", "right", "l":
		m.cfgOverlay.tab = agentCfgTab((int(m.cfgOverlay.tab) + 1) % len(agentCfgTabs))
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
	case "shift+tab", "left", "h":
		m.cfgOverlay.tab = agentCfgTab((int(m.cfgOverlay.tab) + len(agentCfgTabs) - 1) % len(agentCfgTabs))
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
	case "j", "down":
		if m.cfgOverlay.selected+1 < len(m.cfgOverlay.rows) {
			m.cfgOverlay.selected++
		}
		return nil
	case "k", "up":
		if m.cfgOverlay.selected > 0 {
			m.cfgOverlay.selected--
		}
		return nil
	case "a":
		return m.openAgentCfgAddForm(ctx)
	case "e":
		return m.openAgentCfgEditSelected(ctx)
	case "d", "delete":
		return m.deleteAgentCfgSelected(ctx)
	case "f":
		return m.fetchAgentCfgRemoteModels(ctx)
	case "t":
		if m.cfgOverlay.tab == agentCfgProviders {
			return m.testSelectedProviderCmd(ctx)
		}
	case "x":
		if m.cfgOverlay.tab == agentCfgProviders {
			return m.toggleSelectedProviderDisabledCmd(ctx)
		}
	case "s":
		if m.cfgOverlay.tab == agentCfgModels {
			return m.syncSelectedProviderModelsCmd(ctx)
		}
	case "b":
		if m.cfgOverlay.tab == agentCfgMCP {
			return m.openSelectedMCPSecretsModal(ctx)
		}
	case "R", "shift+r":
		if m.cfgOverlay.tab == agentCfgSafety {
			return m.resetSelectedAgentSafetyRow(ctx)
		}
	case "r":
		if m.cfgOverlay.tab == agentCfgMCP && m.cfgOverlay.selected < len(m.cfgOverlay.rows) {
			row := m.cfgOverlay.rows[m.cfgOverlay.selected]
			if strings.HasPrefix(row.id, "mcp:") && row.id != "mcp:empty" {
				return m.reconnectMCPCmd(strings.TrimPrefix(row.id, "mcp:"))
			}
		}
		return m.reloadAgentCfgCmd("load")
	case "enter", "space":
		return m.activateAgentCfgSelected(ctx)
	}
	return nil
}

func (m *Model) handleAgentCfgMouse(ev *tcell.EventMouse, primaryPressed bool, ctx pane.Context) uirt.Cmd {
	btns := ev.Buttons()
	if m.cfgOverlay.waitRelease {
		if btns&tcell.ButtonPrimary == 0 {
			m.cfgOverlay.waitRelease = false
		}
		return nil
	}
	if m.cfgOverlay.confirm != nil {
		return m.handleAgentCfgConfirmResult(m.cfgOverlay.confirm.HandleMouse(ev, m.lastHits), ctx)
	}
	if m.cfgOverlay.remote != nil {
		rp := m.cfgOverlay.remote
		filtered := m.filteredRemoteModels(rp)
		if btns&tcell.WheelUp != 0 {
			if rp.selected > 0 {
				rp.selected--
			}
			return nil
		}
		if btns&tcell.WheelDown != 0 {
			if rp.selected+1 < len(filtered) {
				rp.selected++
			}
			return nil
		}
		if !primaryPressed || m.lastHits == nil {
			return nil
		}
		x, y := ev.Position()
		if target, ok := m.lastHits.Hit(x, y); ok {
			if d, ok := target.Data.(remoteModelRowHit); ok && d.index >= 0 && d.index < len(filtered) {
				rp.selected = d.index
				id := filtered[d.index].ID
				rp.checked[id] = !rp.checked[id]
				return nil
			}
		}
		if rp.modal != nil && rp.modal.HandleMouse(ev, m.lastHits) {
			m.cfgOverlay.remote = nil
		}
		return nil
	}
	if m.cfgOverlay.form != nil {
		return m.finishAgentCfgForm(m.cfgOverlay.form.HandleMouse(ev, m.lastHits), ctx)
	}
	if m.cfgOverlay.mcpSecrets != nil {
		return m.handleMCPSecretsMouse(ev, primaryPressed, ctx)
	}
	if m.cfgOverlay.mcpDetail != nil {
		return m.handleMCPDetailMouse(ev, primaryPressed)
	}
	if m.cfgOverlay.presetPicker != nil {
		return m.handleProviderPresetPickerMouse(ev, ctx)
	}
	if btns&tcell.WheelUp != 0 {
		if m.cfgOverlay.selected > 0 {
			m.cfgOverlay.selected--
		}
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		if m.cfgOverlay.selected+1 < len(m.cfgOverlay.rows) {
			m.cfgOverlay.selected++
		}
		return nil
	}
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	x, y := ev.Position()
	target, ok := m.lastHits.Hit(x, y)
	if !ok {
		return nil
	}
	switch d := target.Data.(type) {
	case agentCfgTabHit:
		m.cfgOverlay.tab = d.tab
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
	case agentCfgRowHit:
		if d.index >= 0 && d.index < len(m.cfgOverlay.rows) {
			m.cfgOverlay.selected = d.index
			return m.activateAgentCfgSelected(ctx)
		}
		return nil
	case agentCfgActionHit:
		switch d.action {
		case "add":
			return m.openAgentCfgAddForm(ctx)
		case "fetch":
			return m.fetchAgentCfgRemoteModels(ctx)
		case "test":
			return m.testSelectedProviderCmd(ctx)
		case "sync":
			return m.syncSelectedProviderModelsCmd(ctx)
		case "secrets":
			return m.openSelectedMCPSecretsModal(ctx)
		case "close":
			m.closeAgentConfigOverlay()
		}
		return nil
	}
	if m.cfgOverlay.modal != nil && m.cfgOverlay.modal.HandleMouse(ev, m.lastHits) {
		m.closeAgentConfigOverlay()
	}
	return nil
}

func boolOnOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func boolTone(v bool) kit.BadgeTone {
	if v {
		return kit.ToneSuccess
	}
	return kit.ToneNeutral
}
