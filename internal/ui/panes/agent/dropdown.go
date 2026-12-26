package agent

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type headerDropdownKind uint8

const (
	dropdownNone headerDropdownKind = iota
	dropdownModel
	dropdownMode
	dropdownEffort
	dropdownUsage
)

type headerDropdownHit struct {
	kind headerDropdownKind
}

type modelChoiceData struct {
	providerID string
	modelID    string
}

type configLoadedMsg struct {
	snap appport.ConfigSnapshot
	err  error
}

type effortUpdatedMsg struct {
	effort string
	snap   appport.ConfigSnapshot
	err    error
}

// canonicalAgentModes matches Legacy Dodo's 4 permission/operating modes.
var canonicalAgentModes = []struct {
	id   string
	desc string
}{
	{"auto", "Auto edits, review risky"},
	{"plan", "Read-only planning"},
	{"ask", "Read-only Q&A"},
	{"bypass", "No prompts (YOLO)"},
}

// canonicalAgentEfforts matches Legacy Dodo's 6 reasoning effort levels.
var canonicalAgentEfforts = []struct {
	val   string
	label string
	desc  string
}{
	{"", "default", "Model default"},
	{"off", "off", "Disable reasoning"},
	{"low", "low", "Light reasoning"},
	{"medium", "medium", "Balanced depth"},
	{"high", "high", "Deep reasoning"},
	{"max", "max", "Maximum budget"},
}

// SetConfigPort attaches an optional ConfigPort so clicking Model / Effort
// populates configured models and persists reasoning effort live.
func (m *Model) SetConfigPort(cfg appport.ConfigPort) {
	if m == nil {
		return
	}
	m.config = cfg
}

func (m *Model) ensureDropdown() {
	if m.dropdown == nil {
		m.dropdown = kit.NewContextMenu("agent:dropdown:" + m.paneUID)
	}
}

func (m *Model) anchorForDropdown(kind headerDropdownKind) (int, int) {
	switch kind {
	case dropdownModel:
		if m.lastModelRect.W > 0 {
			return m.lastModelRect.X, m.lastModelRect.Y
		}
	case dropdownMode:
		if m.lastModeRect.W > 0 {
			return m.lastModeRect.X, m.lastModeRect.Y
		}
	case dropdownEffort:
		if m.lastEffortRect.W > 0 {
			return m.lastEffortRect.X, m.lastEffortRect.Y
		}
	case dropdownUsage:
		if m.lastUsageRect.W > 0 {
			return m.lastUsageRect.X, m.lastUsageRect.Y
		}
	}
	if m.lastComposerRect.W > 0 {
		return m.lastComposerRect.X + 2, m.lastComposerRect.Y + m.lastComposerRect.H
	}
	return m.lastBounds.X + 2, m.lastBounds.Y + max(1, m.lastBounds.H-1)
}

func (m *Model) openModeDropdown(anchorX, anchorY int, fromMouse bool) {
	m.ensureDropdown()
	cur := strings.ToLower(strings.TrimSpace(m.mode))
	if cur == "" && m.isNative {
		cur = "auto"
	}
	items := make([]kit.MenuItem, 0, len(canonicalAgentModes))
	for _, spec := range canonicalAgentModes {
		items = append(items, kit.MenuItem{
			ID:      "mode:" + spec.id,
			Label:   spec.id,
			Detail:  spec.desc,
			Checked: cur == spec.id,
			Data:    spec.id,
		})
	}
	m.dropdownKind = dropdownMode
	m.dropdownWaitRelease = fromMouse
	m.dropdown.Open("Mode", anchorX, anchorY, true, items)
}

func (m *Model) openEffortDropdown(anchorX, anchorY int, fromMouse bool) {
	m.ensureDropdown()
	cur := strings.ToLower(strings.TrimSpace(m.reasoningEffort))
	items := make([]kit.MenuItem, 0, len(canonicalAgentEfforts))
	for _, spec := range canonicalAgentEfforts {
		items = append(items, kit.MenuItem{
			ID:      "effort:" + spec.label,
			Label:   spec.label,
			Detail:  spec.desc,
			Checked: cur == spec.val,
			Data:    spec.val,
		})
	}
	m.dropdownKind = dropdownEffort
	m.dropdownWaitRelease = fromMouse
	m.dropdown.Open("Effort", anchorX, anchorY, true, items)
}

func (m *Model) openModelDropdown(anchorX, anchorY int, fromMouse bool) runtime.Cmd {
	m.ensureDropdown()
	m.dropdownKind = dropdownModel
	m.dropdownWaitRelease = fromMouse
	if len(m.cachedModels) > 0 {
		m.dropdown.Open("Model", anchorX, anchorY, true, m.buildModelDropdownItems(m.cachedModels))
		return nil
	}
	var items []kit.MenuItem
	if m.model != "" {
		items = append(items, kit.MenuItem{
			ID:       "model:current",
			Label:    m.model,
			Detail:   m.providerID,
			Checked:  true,
			Disabled: true,
		})
	}
	if m.config != nil {
		items = append(items, kit.MenuItem{ID: "model:loading", Label: "Loading…", Disabled: true})
	} else {
		items = append(items, kit.MenuItem{ID: "model:hint", Label: "/model <provider/id>", Disabled: true})
	}
	m.dropdown.Open("Model", anchorX, anchorY, true, items)
	if m.config == nil {
		return nil
	}
	port := m.config
	return func(ctx context.Context) runtime.Msg {
		snap, err := port.GetConfig(ensureCtx(ctx))
		return configLoadedMsg{snap: snap, err: err}
	}
}

func (m *Model) openUsageDropdown(anchorX, anchorY int, fromMouse bool) {
	m.ensureDropdown()
	ctxVal, cacheVal, _ := m.agentUsageValues(resolveTheme(theme.Theme{}))

	var ctxDetail string
	switch {
	case m.contextWindow > 0:
		ctxDetail = fmt.Sprintf("%s  %s/%s", ctxVal, formatCompactTokens(m.lastPromptTokens), formatCompactTokens(m.contextWindow))
	case m.fallbackWindow > 0:
		ctxDetail = fmt.Sprintf("%s  %s/%s (default)", ctxVal, formatCompactTokens(m.lastPromptTokens), formatCompactTokens(m.fallbackWindow))
	default:
		ctxDetail = fmt.Sprintf("-  %s tok", formatCompactTokens(m.lastPromptTokens))
	}

	items := []kit.MenuItem{
		{ID: "usage:ctx", Label: "CTX", Detail: ctxDetail, Disabled: true},
	}
	if cacheVal != "-" {
		items = append(items, kit.MenuItem{
			ID:       "usage:cache",
			Label:    "CACHE",
			Detail:   fmt.Sprintf("%s  %s/%s", cacheVal, formatCompactTokens(m.lastCacheRead), formatCompactTokens(m.lastPromptTokens)),
			Disabled: true,
		})
	}
	items = append(items, kit.MenuItem{
		ID:       "usage:tokens",
		Label:    "Tokens",
		Detail:   fmt.Sprintf("%s in · %s out", formatCompactTokens(m.inputTokens), formatCompactTokens(m.outputTokens)),
		Disabled: true,
	})
	if m.hasPricing || m.costUSD > 0 {
		items = append(items, kit.MenuItem{
			ID:       "usage:cost",
			Label:    "Cost",
			Detail:   fmt.Sprintf("$%.4f", m.costUSD),
			Disabled: true,
		})
	}
	eff := strings.TrimSpace(m.reasoningEffort)
	if eff == "" {
		eff = "default"
	}
	items = append(items,
		kit.MenuItem{ID: "usage:effort", Label: "Effort", Detail: eff, Disabled: true},
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "usage:change_effort", Label: "Change effort…"},
		kit.MenuItem{ID: "usage:compact", Label: "Compact context"},
	)

	m.dropdownKind = dropdownUsage
	m.dropdownWaitRelease = fromMouse
	m.dropdown.Open("Session", anchorX, anchorY, true, items)
}

func (m *Model) handleConfigLoaded(msg configLoadedMsg, ctx pane.Context) {
	m.cfgOverlay.loading = false
	if msg.err != nil {
		if m.dropdownKind == dropdownModel && m.dropdown != nil {
			m.dropdown.SetItems([]kit.MenuItem{
				{ID: "model:err", Label: "Models unavailable", Detail: msg.err.Error(), Disabled: true},
			})
		}
		if m.cfgOverlay.open {
			m.setNotice("Load config failed: "+msg.err.Error(), kit.ToneError, ctx)
		}
		return
	}
	m.cachedModels = msg.snap.Models
	m.cfgOverlay.snap = msg.snap
	m.cfgOverlay.hasSnap = true
	if m.cfgOverlay.open {
		m.rebuildAgentCfgRows()
	}
	if m.reasoningEffort == "" && msg.snap.ReasoningEffort != "" {
		m.reasoningEffort = msg.snap.ReasoningEffort
	}
	if m.dropdownKind == dropdownModel && m.dropdown != nil {
		m.dropdown.SetItems(m.buildModelDropdownItems(m.cachedModels))
	}
	if m.activePicker == pickerModel {
		m.populateModelPickerItems()
	}
}

func (m *Model) buildModelDropdownItems(models []appport.ModelSummary) []kit.MenuItem {
	provMissingKey := make(map[string]bool, len(m.cfgOverlay.snap.Providers))
	for _, p := range m.cfgOverlay.snap.Providers {
		if !p.HasAPIKey && strings.TrimSpace(p.APIKeyEnv) == "" {
			provMissingKey[strings.ToLower(p.ID)] = true
		}
	}
	items := make([]kit.MenuItem, 0, len(models)+1)
	for _, mod := range models {
		if mod.Disabled {
			continue
		}
		label := mod.ModelID
		if mod.Name != "" && mod.Name != mod.ModelID {
			label = mod.Name
		}
		checked := strings.EqualFold(mod.ModelID, m.model) &&
			(m.providerID == "" || strings.EqualFold(mod.ProviderID, m.providerID))
		if !checked && strings.EqualFold(mod.ProviderID+"/"+mod.ModelID, m.model) {
			checked = true
		}
		detail := mod.ProviderID
		if mod.ContextWindow > 0 {
			cw := formatCompactTokens(mod.ContextWindow)
			if detail != "" {
				detail += " · " + cw
			} else {
				detail = cw
			}
		}
		if provMissingKey[strings.ToLower(mod.ProviderID)] {
			if detail != "" {
				detail += " · ⚠ no API key"
			} else {
				detail = "⚠ no API key"
			}
		}
		items = append(items, kit.MenuItem{
			ID:      "model:" + mod.ProviderID + "/" + mod.ModelID,
			Label:   label,
			Detail:  detail,
			Checked: checked,
			Data:    modelChoiceData{providerID: mod.ProviderID, modelID: mod.ModelID},
		})
	}
	if len(items) == 0 {
		items = append(items, kit.MenuItem{ID: "model:empty", Label: "No models configured", Disabled: true})
	}
	if m.cfgAdvPort() != nil {
		items = append(items,
			kit.MenuItem{Divider: true},
			kit.MenuItem{ID: "model:add_model", Label: "+ Add Model…"},
			kit.MenuItem{ID: "model:add_provider", Label: "+ Add Provider…"},
			kit.MenuItem{ID: "model:manage", Label: "Agent Settings (Providers · Models · Skills · Safety)…"},
		)
	}
	return items
}

func (m *Model) setEffortCmd(raw string) runtime.Cmd {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "default" {
		norm = ""
	}
	switch norm {
	case "", "off", "low", "medium", "high", "max":
	default:
		return nil
	}
	var cmds []runtime.Cmd
	if adv := m.advPort(); adv != nil && m.paneUID != "" {
		uid, val := m.paneUID, norm
		hasCfg := m.config != nil
		cmds = append(cmds, func(ctx context.Context) runtime.Msg {
			res, err := adv.SetAgentEffort(ensureCtx(ctx), uid, val)
			if err != nil || !hasCfg {
				lbl := val
				if lbl == "" {
					lbl = "default"
				}
				return agentActionMsg{op: "effort", res: res, err: err, fallback: "Effort: " + lbl}
			}
			return nil
		})
	}
	if m.config == nil {
		m.reasoningEffort = norm
		return runtime.Batch(cmds...)
	}
	port := m.config
	val := norm
	cmds = append(cmds, func(ctx context.Context) runtime.Msg {
		snap, err := port.UpdateConfig(ensureCtx(ctx), appport.ConfigUpdateRequest{
			ReasoningEffort: &val,
			Persist:         true,
		})
		return effortUpdatedMsg{effort: val, snap: snap, err: err}
	})
	return runtime.Batch(cmds...)
}

func (m *Model) handleEffortUpdated(msg effortUpdatedMsg, ctx pane.Context) {
	if msg.err != nil {
		m.setNotice(fmt.Sprintf("Effort failed: %v", msg.err), kit.ToneError, ctx)
		return
	}
	m.reasoningEffort = msg.effort
	if msg.snap.ReasoningEffort != "" || msg.effort == "" {
		m.reasoningEffort = msg.snap.ReasoningEffort
	}
	if m.cfgOverlay.hasSnap || m.cfgOverlay.open {
		if len(msg.snap.Providers) > 0 || len(msg.snap.Models) > 0 || msg.snap.DefaultMode != "" {
			m.cfgOverlay.snap = msg.snap
			m.cfgOverlay.hasSnap = true
		}
		m.cfgOverlay.snap.ReasoningEffort = m.reasoningEffort
		if m.cfgOverlay.open {
			m.rebuildAgentCfgRows()
		}
	}
	lbl := m.reasoningEffort
	if lbl == "" {
		lbl = "default"
	}
	m.setNotice("Effort: "+lbl, kit.ToneSuccess, ctx)
}

func (m *Model) handleDropdownKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.dropdownKind == dropdownNone || m.dropdown == nil {
		return nil
	}
	act := m.dropdown.HandleKey(ev)
	if act.Canceled {
		m.dropdownKind = dropdownNone
		m.dropdownWaitRelease = false
		return nil
	}
	if act.Confirmed {
		kind := m.dropdownKind
		m.dropdownKind = dropdownNone
		m.dropdownWaitRelease = false
		return m.executeDropdownSelection(kind, act.Item, false, ctx)
	}
	return nil
}

func (m *Model) handleDropdownMouse(ev *tcell.EventMouse, ctx pane.Context) (runtime.Cmd, bool) {
	if m.dropdownKind == dropdownNone || m.dropdown == nil {
		return nil, false
	}
	if m.dropdownWaitRelease {
		if ev.Buttons()&tcell.ButtonPrimary == 0 {
			m.dropdownWaitRelease = false
		}
		return nil, true
	}
	act := m.dropdown.HandleMouse(ev, m.lastHits)
	if act.Canceled {
		m.dropdownKind = dropdownNone
		return nil, true
	}
	if act.Confirmed {
		kind := m.dropdownKind
		m.dropdownKind = dropdownNone
		return m.executeDropdownSelection(kind, act.Item, true, ctx), true
	}
	return nil, true
}

func (m *Model) executeDropdownSelection(kind headerDropdownKind, item kit.MenuItem, fromMouse bool, ctx pane.Context) runtime.Cmd {
	switch kind {
	case dropdownMode:
		if mode, ok := item.Data.(string); ok && mode != "" {
			return m.setModeCmd(mode)
		}
	case dropdownModel:
		switch item.ID {
		case "model:add_model":
			cmd := m.openAgentConfigOverlay(agentCfgModels)
			m.cfgOverlay.waitRelease = fromMouse
			m.openModelForm(nil)
			if m.cfgOverlay.form != nil {
				m.cfgOverlay.form.WaitRelease = fromMouse
			}
			return cmd
		case "model:add_provider":
			cmd := m.openAgentConfigOverlay(agentCfgProviders)
			m.cfgOverlay.waitRelease = fromMouse
			m.openProviderForm(nil)
			if m.cfgOverlay.form != nil {
				m.cfgOverlay.form.WaitRelease = fromMouse
			}
			return cmd
		case "model:manage":
			cmd := m.openAgentConfigOverlay(agentCfgProviders)
			m.cfgOverlay.waitRelease = fromMouse
			return cmd
		}
		if mc, ok := item.Data.(modelChoiceData); ok && mc.modelID != "" {
			return m.selectModelAndPersistCmd(mc.providerID, mc.modelID)
		}
	case dropdownEffort:
		if eff, ok := item.Data.(string); ok {
			cmd := m.setEffortCmd(eff)
			if cmd == nil {
				lbl := eff
				if lbl == "" {
					lbl = "default"
				}
				m.setNotice("Effort: "+lbl, kit.ToneSuccess, ctx)
			}
			return cmd
		}
	case dropdownUsage:
		switch item.ID {
		case "usage:change_effort":
			ax, ay := m.anchorForDropdown(dropdownEffort)
			m.openEffortDropdown(ax, ay, false)
			return nil
		case "usage:compact":
			m.setNotice("Compacting context…", kit.ToneInfo, ctx)
			return m.compactAgentCmd("")
		}
	}
	return nil
}
