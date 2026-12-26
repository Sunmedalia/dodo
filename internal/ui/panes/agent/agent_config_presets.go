package agent

import (
	"strings"

	"dodo/internal/config"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	uirt "dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) openProviderPresetPicker() {
	p := kit.NewFuzzyPicker("agent:cfg:presets:"+m.paneUID, "Add LLM Provider — Choose Preset")
	p.Placeholder = "Search provider preset (OpenAI, Anthropic, DeepSeek, Ollama, LM Studio…)"
	p.Modal.WidthPct = 76
	p.Modal.HeightPct = 74
	p.Modal.MinWidth = 52
	p.Modal.MaxWidth = 96
	p.Modal.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Select"},
		{Key: "Enter", Label: "Configure"},
		{Key: "Esc", Label: "Back"},
	}

	items := []kit.PickerItem{
		{
			ID:           "__custom",
			Title:        "Custom (Manual Setup)",
			Category:     "Custom",
			CategoryTone: kit.ToneAccent,
			Detail:       "Configure any OpenAI-compatible, Anthropic, or Gemini endpoint",
			Keywords:     "custom manual proxy relay gateway",
		},
	}
	for _, preset := range config.ProviderPresets() {
		cat := "Cloud"
		tone := kit.ToneInfo
		switch {
		case preset.IsLocal:
			cat = "Local"
			tone = kit.ToneSuccess
		case preset.ID == "openrouter":
			cat = "Gateway"
			tone = kit.ToneAccent
		}
		detail := preset.BaseURL
		if preset.APIKeyEnv != "" {
			detail += " · $" + preset.APIKeyEnv
		} else if preset.IsLocal {
			detail += " · no API key"
		}
		items = append(items, kit.PickerItem{
			ID:           preset.ID,
			Title:        preset.Name,
			Category:     cat,
			CategoryTone: tone,
			Detail:       detail,
			Keywords:     preset.ID + " " + preset.Name + " " + preset.Kind + " " + preset.APIKeyEnv + " " + preset.Description,
			Data:         preset,
		})
	}
	p.SetItems(items)
	m.cfgOverlay.presetPicker = p
}

func (m *Model) renderProviderPresetPicker(canvas *render.Canvas, hits *render.HitMap, th theme.Theme, z int) {
	pp := m.cfgOverlay.presetPicker
	if pp == nil {
		return
	}
	if pp.Modal != nil {
		pp.Modal.ZIndex = z
	}
	pp.Focused = true
	pp.RenderModal(canvas, hits, th)
}

func (m *Model) handleProviderPresetPickerKey(ev *tcell.EventKey, _ pane.Context) uirt.Cmd {
	pp := m.cfgOverlay.presetPicker
	if pp == nil {
		return nil
	}
	act := pp.HandleKey(ev)
	if act.Canceled {
		m.cfgOverlay.presetPicker = nil
		return nil
	}
	if act.Confirmed {
		m.cfgOverlay.presetPicker = nil
		if act.Item.ID == "__custom" {
			m.openProviderFormWithPreset(nil)
			return nil
		}
		if preset, ok := act.Item.Data.(config.ProviderPreset); ok {
			pCopy := preset
			m.openProviderFormWithPreset(&pCopy)
			return nil
		}
		m.openProviderFormWithPreset(nil)
	}
	return nil
}

func (m *Model) handleProviderPresetPickerMouse(ev *tcell.EventMouse, _ pane.Context) uirt.Cmd {
	pp := m.cfgOverlay.presetPicker
	if pp == nil {
		return nil
	}
	act := pp.HandleMouse(ev, m.lastHits)
	if act.Canceled {
		m.cfgOverlay.presetPicker = nil
		return nil
	}
	if act.Confirmed {
		m.cfgOverlay.presetPicker = nil
		if act.Item.ID == "__custom" {
			m.openProviderFormWithPreset(nil)
			return nil
		}
		if preset, ok := act.Item.Data.(config.ProviderPreset); ok {
			pCopy := preset
			m.openProviderFormWithPreset(&pCopy)
			return nil
		}
		m.openProviderFormWithPreset(nil)
	}
	return nil
}

func (m *Model) uniquePresetProviderID(baseID string) string {
	baseID = strings.TrimSpace(baseID)
	if baseID == "" {
		return ""
	}
	exists := make(map[string]bool, len(m.cfgOverlay.snap.Providers))
	for _, p := range m.cfgOverlay.snap.Providers {
		exists[strings.ToLower(strings.TrimSpace(p.ID))] = true
	}
	if !exists[strings.ToLower(baseID)] {
		return baseID
	}
	return baseID
}
