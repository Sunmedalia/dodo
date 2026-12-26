package agent

import (
	"context"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	uirt "dodo/internal/ui/runtime"
)

func (m *Model) openModelPickerCmd() uirt.Cmd {
	m.closeComposerPopups()
	m.search.active = false
	m.activePicker = pickerModel
	p := kit.NewFuzzyPicker("agent-model:"+m.paneUID, "Select Model")
	p.Placeholder = "Fuzzy filter models by ID, name, or provider…"
	p.Modal.WidthPct = 82
	p.Modal.HeightPct = 74
	p.Modal.MaxWidth = 104
	p.Modal.FooterHints = []kit.KeyHint{
		{Key: "Tab", Label: "Provider"},
		{Key: "Ctrl+F", Label: "Fetch /models"},
		{Key: "Ctrl+O", Label: "Manage"},
		{Key: "Enter", Label: "Select"},
		{Key: "Esc", Label: "Close"},
	}
	m.picker = p
	if len(m.cachedModels) > 0 {
		m.ensureModelMRULoaded()
		m.populateModelPickerItems()
		if !m.cfgOverlay.hasSnap && m.config != nil {
			port := m.config
			return func(ctx context.Context) uirt.Msg {
				snap, err := port.GetConfig(ensureCtx(ctx))
				return configLoadedMsg{snap: snap, err: err}
			}
		}
		return nil
	}
	p.EmptyText = "Loading configured models…"
	if m.config == nil {
		p.EmptyText = "No models configured (use /provider or /model <provider/id>)"
		return nil
	}
	port := m.config
	return func(ctx context.Context) uirt.Msg {
		snap, err := port.GetConfig(ensureCtx(ctx))
		return configLoadedMsg{snap: snap, err: err}
	}
}

func (m *Model) populateModelPickerItems() {
	if m.activePicker != pickerModel || m.picker == nil {
		return
	}
	m.ensureModelMRULoaded()
	provMissingKey := make(map[string]bool, len(m.cfgOverlay.snap.Providers))
	provNames := make(map[string]string, len(m.cfgOverlay.snap.Providers))
	for _, p := range m.cfgOverlay.snap.Providers {
		key := strings.ToLower(p.ID)
		provNames[key] = nonEmpty(p.Name, p.ID)
		if providerMissingAPIKey(p) {
			provMissingKey[key] = true
		}
	}

	// Build provider filter tabs: [All] + distinct providers present in cachedModels/snap.
	tabLabels := []string{"All"}
	tabProvIDs := []string{""}
	seenTab := map[string]bool{}
	for _, mod := range m.cachedModels {
		if mod.Disabled {
			continue
		}
		pk := strings.ToLower(strings.TrimSpace(mod.ProviderID))
		if pk == "" || seenTab[pk] {
			continue
		}
		seenTab[pk] = true
		tabLabels = append(tabLabels, nonEmpty(provNames[pk], mod.ProviderID))
		tabProvIDs = append(tabProvIDs, mod.ProviderID)
	}
	if len(tabLabels) > 1 {
		m.picker.Tabs = tabLabels
		m.modelPickerProvTabs = tabProvIDs
		if m.picker.ActiveTab < 0 || m.picker.ActiveTab >= len(tabLabels) {
			m.picker.ActiveTab = 0
		}
	} else {
		m.picker.Tabs = nil
		m.modelPickerProvTabs = nil
		m.picker.ActiveTab = 0
	}

	activeProvFilter := ""
	if m.picker.ActiveTab > 0 && m.picker.ActiveTab < len(m.modelPickerProvTabs) {
		activeProvFilter = m.modelPickerProvTabs[m.picker.ActiveTab]
	}

	isCurrent := func(mod appport.ModelSummary) bool {
		return strings.EqualFold(mod.ModelID, m.model) &&
			(m.providerID == "" || strings.EqualFold(mod.ProviderID, m.providerID))
	}

	var candidates []appport.ModelSummary
	for _, mod := range m.cachedModels {
		if mod.Disabled {
			continue
		}
		if activeProvFilter != "" && !strings.EqualFold(mod.ProviderID, activeProvFilter) {
			continue
		}
		candidates = append(candidates, mod)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		ci, cj := isCurrent(candidates[i]), isCurrent(candidates[j])
		if ci != cj {
			return ci
		}
		ri := m.modelMRURank(candidates[i].ProviderID, candidates[i].ModelID)
		rj := m.modelMRURank(candidates[j].ProviderID, candidates[j].ModelID)
		if ri != rj {
			return ri < rj
		}
		if candidates[i].IsDefault != candidates[j].IsDefault {
			return candidates[i].IsDefault
		}
		return false
	})

	var items []kit.PickerItem
	for _, mod := range candidates {
		title := mod.ModelID
		if mod.Name != "" && mod.Name != mod.ModelID {
			title = mod.Name
		}
		ctxW, maxIn, maxOut, think, explicit := effectiveModelLimits(mod)
		caps := formatModelCapsSummary(ctxW, maxIn, maxOut, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, explicit, true)
		var detParts []string
		if activeProvFilter == "" && mod.ProviderID != "" {
			detParts = append(detParts, mod.ProviderID)
		}
		if mod.Name != "" && mod.Name != mod.ModelID {
			detParts = append(detParts, mod.ModelID)
		}
		if caps != "" {
			detParts = append(detParts, caps)
		}
		cat := ""
		tone := kit.ToneNeutral
		if isCurrent(mod) {
			cat = "★ active"
			tone = kit.ToneSuccess
		} else if provMissingKey[strings.ToLower(mod.ProviderID)] {
			cat = "no API key"
			tone = kit.ToneWarning
		} else if m.modelMRURank(mod.ProviderID, mod.ModelID) < maxModelMRUEntries {
			cat = "recent"
			tone = kit.ToneInfo
		}
		items = append(items, kit.PickerItem{
			ID:           mod.ProviderID + "/" + mod.ModelID,
			Title:        title,
			Category:     cat,
			CategoryTone: tone,
			Detail:       strings.Join(detParts, " · "),
			Keywords:     mod.ProviderID + " " + mod.ModelID + " " + mod.Name,
			Data:         modelChoiceData{providerID: mod.ProviderID, modelID: mod.ModelID},
		})
	}
	if m.cfgAdvPort() != nil {
		items = append(items,
			kit.PickerItem{ID: "__fetch_models", Title: "↻ Fetch /models from Provider…", Category: "FETCH", CategoryTone: kit.ToneInfo, Shortcut: "Ctrl+F"},
			kit.PickerItem{ID: "__add_provider", Title: "+ Add Provider…", Category: "CFG", CategoryTone: kit.ToneAccent},
			kit.PickerItem{ID: "__add_model", Title: "+ Add Model…", Category: "CFG", CategoryTone: kit.ToneAccent},
			kit.PickerItem{ID: "__manage_cfg", Title: "⚙ Manage Providers & Models…", Category: "CFG", CategoryTone: kit.ToneNeutral, Shortcut: "Ctrl+O"},
		)
	}
	m.picker.EmptyText = "No matching models"
	m.picker.SetItems(items)
}
