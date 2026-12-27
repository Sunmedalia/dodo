package agent

import (
	"strings"

	"dodo/internal/appport"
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

	// Active inline filter on Models tab.
	if m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilterActive {
		if m.cfgOverlay.modelFilter == nil {
			m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
		}
		return m.handleInlineCfgFilterKey(ev, name, m.cfgOverlay.modelFilter, &m.cfgOverlay.modelFilterActive)
	}
	// Active inline filter on Safety & Prefs tab.
	if m.cfgOverlay.tab == agentCfgSafety && m.cfgOverlay.safetyFilterActive {
		if m.cfgOverlay.safetyFilter == nil {
			m.cfgOverlay.safetyFilter = &inputbuf.TextInput{}
		}
		return m.handleInlineCfgFilterKey(ev, name, m.cfgOverlay.safetyFilter, &m.cfgOverlay.safetyFilterActive)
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
		if name == "escape" && m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelProvFilter != "" {
			m.cfgOverlay.modelProvFilter = ""
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
			return nil
		}
		if name == "escape" && m.cfgOverlay.tab == agentCfgSafety && m.cfgOverlay.safetyFilter != nil && m.cfgOverlay.safetyFilter.Value() != "" {
			m.cfgOverlay.safetyFilter.SetValue("")
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
			return nil
		}
		m.closeAgentConfigOverlay()
		return nil
	case "/":
		switch m.cfgOverlay.tab {
		case agentCfgModels:
			if m.cfgOverlay.modelFilter == nil {
				m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
			}
			m.cfgOverlay.modelFilterActive = true
			return nil
		case agentCfgSafety:
			if m.cfgOverlay.safetyFilter == nil {
				m.cfgOverlay.safetyFilter = &inputbuf.TextInput{}
			}
			m.cfgOverlay.safetyFilterActive = true
			return nil
		}
	case "1", "2", "3", "4", "5", "6":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(agentCfgTabs) {
			m.switchAgentCfgTab(agentCfgTabs[idx].tab)
		}
		return nil
	case "tab", "right", "l":
		m.switchAgentCfgTab(agentCfgTab((int(m.cfgOverlay.tab) + 1) % len(agentCfgTabs)))
		return nil
	case "shift+tab", "left", "h":
		m.switchAgentCfgTab(agentCfgTab((int(m.cfgOverlay.tab) + len(agentCfgTabs) - 1) % len(agentCfgTabs)))
		return nil
	case "[", "]":
		if m.cfgOverlay.tab == agentCfgModels {
			chips := m.modelProviderChips()
			if len(chips) > 1 {
				cur := 0
				for i, ch := range chips {
					if strings.EqualFold(ch.id, m.cfgOverlay.modelProvFilter) {
						cur = i
						break
					}
				}
				step := 1
				if name == "[" {
					step = -1
				}
				next := (cur + step + len(chips)) % len(chips)
				m.cfgOverlay.modelProvFilter = chips[next].id
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
			return nil
		}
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
	case "pageup":
		step := max(1, m.cfgOverlay.lastListH-1)
		m.cfgOverlay.selected = max(0, m.cfgOverlay.selected-step)
		return nil
	case "pagedown":
		step := max(1, m.cfgOverlay.lastListH-1)
		if len(m.cfgOverlay.rows) > 0 {
			m.cfgOverlay.selected = min(len(m.cfgOverlay.rows)-1, m.cfgOverlay.selected+step)
		}
		return nil
	case "home":
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		return nil
	case "end":
		if len(m.cfgOverlay.rows) > 0 {
			m.cfgOverlay.selected = len(m.cfgOverlay.rows) - 1
		}
		return nil
	case "m":
		if m.cfgOverlay.tab == agentCfgProviders {
			m.jumpToSelectedProviderModels()
			return nil
		}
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
		if m.cfgOverlay.tab == agentCfgModels {
			return m.toggleSelectedModelDisabledCmd(ctx)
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
	case "enter":
		return m.activateAgentCfgSelected(ctx)
	case "space":
		if m.cfgOverlay.selected >= 0 && m.cfgOverlay.selected < len(m.cfgOverlay.rows) {
			if m.cfgOverlay.rows[m.cfgOverlay.selected].toggleable {
				return m.activateAgentCfgSelected(ctx)
			}
		}
		return nil
	}
	return nil
}

func (m *Model) handleInlineCfgFilterKey(ev *tcell.EventKey, name string, input *inputbuf.TextInput, active *bool) uirt.Cmd {
	switch name {
	case "escape":
		if input.Value() != "" {
			input.SetValue("")
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
		}
		*active = false
		return nil
	case "enter":
		*active = false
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
		if _, changed := input.HandleKey(ev, name); changed {
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
		}
		return nil
	}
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
		return m.handleRemoteModelPickerMouse(ev, primaryPressed, ctx)
	}
	if m.cfgOverlay.form != nil {
		return m.handleAgentCfgFormMouse(ev, primaryPressed, ctx)
	}
	if m.cfgOverlay.mcpSecrets != nil {
		return m.handleMCPSecretsMouse(ev, primaryPressed, ctx)
	}
	if m.cfgOverlay.mcpDetail != nil {
		return m.handleMCPDetailMouse(ev, primaryPressed)
	}
	if m.cfgOverlay.presetPicker != nil {
		return m.handleProviderPresetPickerMouse(ev, primaryPressed, ctx)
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

	x, y := ev.Position()
	if btns == tcell.ButtonNone {
		m.cfgOverlay.hoverID = ""
		m.cfgOverlay.hoverRow = -1
		if m.lastHits != nil {
			if target, ok := m.lastHits.Hit(x, y); ok {
				m.cfgOverlay.hoverID = target.ID
				if d, ok := target.Data.(agentCfgRowHit); ok {
					m.cfgOverlay.hoverRow = d.index
				}
			}
		}
		return nil
	}
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	target, ok := m.lastHits.Hit(x, y)
	if !ok {
		return nil
	}
	switch d := target.Data.(type) {
	case agentCfgTabHit:
		m.switchAgentCfgTab(d.tab)
		return nil
	case agentCfgProvFilterHit:
		m.cfgOverlay.modelFilterActive = false
		m.cfgOverlay.safetyFilterActive = false
		m.cfgOverlay.modelProvFilter = d.providerID
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.rebuildAgentCfgRows()
		return nil
	case agentCfgRowHit:
		m.cfgOverlay.modelFilterActive = false
		m.cfgOverlay.safetyFilterActive = false
		if d.index >= 0 && d.index < len(m.cfgOverlay.rows) {
			// Single click selects so users can inspect or click toolbar actions;
			// clicking the already-selected row activates/edits it.
			if m.cfgOverlay.selected == d.index {
				cmd := m.activateAgentCfgSelected(ctx)
				if m.cfgOverlay.form != nil || m.cfgOverlay.presetPicker != nil || m.cfgOverlay.mcpSecrets != nil || m.cfgOverlay.mcpDetail != nil {
					m.cfgOverlay.waitRelease = true
					if m.cfgOverlay.form != nil {
						m.cfgOverlay.form.WaitRelease = true
					}
				}
				return cmd
			}
			m.cfgOverlay.selected = d.index
			return nil
		}
		return nil
	case agentCfgActionHit:
		if d.action != "filter" {
			m.cfgOverlay.modelFilterActive = false
			m.cfgOverlay.safetyFilterActive = false
		}
		switch d.action {
		case "add":
			cmd := m.openAgentCfgAddForm(ctx)
			if m.cfgOverlay.form != nil || m.cfgOverlay.presetPicker != nil {
				m.cfgOverlay.waitRelease = true
				if m.cfgOverlay.form != nil {
					m.cfgOverlay.form.WaitRelease = true
				}
			}
			return cmd
		case "fetch":
			return m.fetchAgentCfgRemoteModels(ctx)
		case "test":
			return m.testSelectedProviderCmd(ctx)
		case "sync":
			return m.syncSelectedProviderModelsCmd(ctx)
		case "secrets":
			cmd := m.openSelectedMCPSecretsModal(ctx)
			if m.cfgOverlay.mcpSecrets != nil {
				m.cfgOverlay.waitRelease = true
			}
			return cmd
		case "models":
			m.jumpToSelectedProviderModels()
		case "fix_perms":
			return m.mutateAgentEcoCmd("secrets permissions", appport.EcosystemMutationRequest{Op: "fix_secrets_perm"})
		case "filter":
			if m.cfgOverlay.tab == agentCfgSafety {
				if m.cfgOverlay.safetyFilter == nil {
					m.cfgOverlay.safetyFilter = &inputbuf.TextInput{}
				}
				m.cfgOverlay.safetyFilterActive = !m.cfgOverlay.safetyFilterActive
			}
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

func (m *Model) handleAgentCfgFormMouse(ev *tcell.EventMouse, primaryPressed bool, ctx pane.Context) uirt.Cmd {
	x, y := ev.Position()
	if ev.Buttons() == tcell.ButtonNone {
		m.cfgOverlay.hoverID = ""
		if m.lastHits != nil {
			if target, ok := m.lastHits.Hit(x, y); ok {
				m.cfgOverlay.hoverID = target.ID
			}
		}
	}
	if primaryPressed && m.lastHits != nil {
		if target, ok := m.lastHits.Hit(x, y); ok {
			if _, isBack := target.Data.(agentCfgBackHit); isBack {
				return m.finishAgentCfgForm(kit.FormResult{Handled: true, Canceled: true}, ctx)
			}
		}
	}
	res := m.cfgOverlay.form.HandleMouse(ev, m.lastHits)
	if !res.Canceled && primaryPressed && m.cfgOverlay.modal != nil && m.cfgOverlay.modal.HandleMouse(ev, m.lastHits) {
		res = kit.FormResult{Handled: true, Canceled: true}
	}
	return m.finishAgentCfgForm(res, ctx)
}

func (m *Model) handleAgentCfgPaste(text string) {
	if m.cfgOverlay.confirm != nil {
		return
	}
	if m.cfgOverlay.remote != nil && m.cfgOverlay.remote.filter != nil {
		if m.cfgOverlay.remote.filter.Insert(text) {
			m.cfgOverlay.remote.selected = 0
			m.cfgOverlay.remote.scroll = 0
		}
	} else if m.cfgOverlay.form != nil {
		m.cfgOverlay.form.HandlePaste(text)
	} else if m.cfgOverlay.mcpSecrets != nil || m.cfgOverlay.mcpDetail != nil {
		return
	} else if m.cfgOverlay.presetPicker != nil {
		if m.cfgOverlay.presetPicker.Input.Insert(text) {
			m.cfgOverlay.presetPicker.Refilter()
		}
	} else if m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilterActive && m.cfgOverlay.modelFilter != nil {
		if m.cfgOverlay.modelFilter.Insert(text) {
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
		}
	} else if m.cfgOverlay.tab == agentCfgSafety && m.cfgOverlay.safetyFilterActive && m.cfgOverlay.safetyFilter != nil {
		if m.cfgOverlay.safetyFilter.Insert(text) {
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.rebuildAgentCfgRows()
		}
	}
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
