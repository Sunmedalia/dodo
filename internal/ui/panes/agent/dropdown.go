package agent

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type headerDropdownKind uint8

const (
	dropdownNone headerDropdownKind = iota
	dropdownModel
	dropdownMode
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

var defaultAgentModes = []struct {
	id   string
	desc string
}{
	{"auto", "Autonomous edit & run"},
	{"plan", "Plan first before edits"},
	{"ask", "Read-only Q&A"},
	{"code", "Direct code changes"},
}

// SetConfigPort attaches an optional ConfigPort so clicking the Model pill
// populates configured providers & models in an anchored dropdown.
func (m *Model) SetConfigPort(cfg appport.ConfigPort) {
	if m == nil {
		return
	}
	m.config = cfg
}

func (m *Model) openModeDropdown(anchorX, anchorY int) {
	if m.dropdown == nil {
		m.dropdown = kit.NewContextMenu("agent:dropdown:" + m.paneUID)
	}
	cur := strings.ToLower(strings.TrimSpace(m.mode))
	items := make([]kit.MenuItem, 0, len(defaultAgentModes))
	for _, spec := range defaultAgentModes {
		items = append(items, kit.MenuItem{
			ID:      "mode:" + spec.id,
			Label:   spec.id,
			Detail:  spec.desc,
			Checked: cur == spec.id,
			Data:    spec.id,
		})
	}
	m.dropdownKind = dropdownMode
	m.dropdown.Open("Mode", anchorX, anchorY, false, items)
}

func (m *Model) openModelDropdown(anchorX, anchorY int) runtime.Cmd {
	if m.dropdown == nil {
		m.dropdown = kit.NewContextMenu("agent:dropdown:" + m.paneUID)
	}
	m.dropdownKind = dropdownModel
	if len(m.cachedModels) > 0 {
		m.dropdown.Open("Model", anchorX, anchorY, false, m.buildModelDropdownItems(m.cachedModels))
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
		items = append(items, kit.MenuItem{ID: "model:loading", Label: "Loading configured models…", Disabled: true})
	} else {
		items = append(items, kit.MenuItem{ID: "model:hint", Label: "Use /model <provider/id>", Disabled: true})
	}
	m.dropdown.Open("Model", anchorX, anchorY, false, items)
	if m.config == nil {
		return nil
	}
	port := m.config
	return func(ctx context.Context) runtime.Msg {
		snap, err := port.GetConfig(ensureCtx(ctx))
		return configLoadedMsg{snap: snap, err: err}
	}
}

func (m *Model) handleConfigLoaded(msg configLoadedMsg) {
	if msg.err != nil {
		if m.dropdownKind == dropdownModel && m.dropdown != nil {
			m.dropdown.SetItems([]kit.MenuItem{
				{ID: "model:err", Label: "Could not load models", Detail: msg.err.Error(), Disabled: true},
			})
		}
		return
	}
	m.cachedModels = msg.snap.Models
	if m.dropdownKind == dropdownModel && m.dropdown != nil {
		m.dropdown.SetItems(m.buildModelDropdownItems(m.cachedModels))
	}
}

func (m *Model) buildModelDropdownItems(models []appport.ModelSummary) []kit.MenuItem {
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
		items = append(items, kit.MenuItem{
			ID:      "model:" + mod.ProviderID + "/" + mod.ModelID,
			Label:   label,
			Detail:  mod.ProviderID,
			Checked: checked,
			Data:    modelChoiceData{providerID: mod.ProviderID, modelID: mod.ModelID},
		})
	}
	if len(items) == 0 {
		items = append(items, kit.MenuItem{ID: "model:empty", Label: "No models configured", Disabled: true})
	}
	return items
}

func (m *Model) handleDropdownKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.dropdownKind == dropdownNone || m.dropdown == nil {
		return nil
	}
	act := m.dropdown.HandleKey(ev)
	if act.Canceled {
		m.dropdownKind = dropdownNone
		return nil
	}
	if act.Confirmed {
		kind := m.dropdownKind
		m.dropdownKind = dropdownNone
		return m.executeDropdownSelection(kind, act.Item, ctx)
	}
	return nil
}

func (m *Model) handleDropdownMouse(ev *tcell.EventMouse, ctx pane.Context) (runtime.Cmd, bool) {
	if m.dropdownKind == dropdownNone || m.dropdown == nil {
		return nil, false
	}
	act := m.dropdown.HandleMouse(ev, m.lastHits)
	if act.Canceled {
		m.dropdownKind = dropdownNone
		return nil, true
	}
	if act.Confirmed {
		kind := m.dropdownKind
		m.dropdownKind = dropdownNone
		return m.executeDropdownSelection(kind, act.Item, ctx), true
	}
	return nil, true
}

func (m *Model) executeDropdownSelection(kind headerDropdownKind, item kit.MenuItem, ctx pane.Context) runtime.Cmd {
	switch kind {
	case dropdownMode:
		if mode, ok := item.Data.(string); ok && mode != "" {
			return m.setModeCmd(mode)
		}
	case dropdownModel:
		if mc, ok := item.Data.(modelChoiceData); ok && mc.modelID != "" {
			return m.setModelCmd(mc.providerID, mc.modelID)
		}
	}
	return nil
}
