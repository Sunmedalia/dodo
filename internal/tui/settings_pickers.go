package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
)

// pickerChoice is the single canonical option representation rendered as either
// a Settings pane row (configItem) or a Modal/Dropdown row (ModalItem).
type pickerChoice struct {
	id         string
	label      string
	detail     string
	badge      string
	badgeStyle string
	active     bool
	action     func()
}

func (c pickerChoice) toConfigItem(category string) configItem {
	return configItem{
		id:         c.id,
		category:   category,
		label:      c.label,
		detail:     c.detail,
		badge:      c.badge,
		badgeStyle: c.badgeStyle,
		action:     c.action,
	}
}

func (c pickerChoice) toModalItem() ModalItem {
	return ModalItem{
		Label:  c.label,
		Detail: c.detail,
		Badge:  c.badge,
		Action: c.action,
	}
}

func boolBadgeStyle(v bool) string {
	if v {
		return "success"
	}
	return "muted"
}

// --- Mode choices (shared by configPageMode & openModeDropdown) ---

type modeChoiceSpec struct {
	id     string
	label  string
	detail string
}

var canonicalModes = []modeChoiceSpec{
	{"auto", "auto", "Auto-approve edits; prompt for shell commands"},
	{"plan", "plan", "Read-only exploration & structured plan before coding"},
	{"ask", "ask", "Prompt for confirmation before every edit & command"},
	{"review", "review", "Read-only code review & diagnostics"},
	{"bypass", "bypass", "Auto-approve all edits & commands (YOLO — use with care)"},
}

func (a *App) buildModeChoices(ag *core.AgentController, persistDefault bool) ([]pickerChoice, int) {
	cur := a.cfg.NativeAgent.EffectiveMode()
	if ag != nil {
		if m := ag.Snapshot().Mode; m != "" {
			cur = m
		}
	}
	choices := make([]pickerChoice, 0, len(canonicalModes))
	selected := 0
	for i, m := range canonicalModes {
		modeID := m.id
		active := strings.EqualFold(cur, modeID)
		if active {
			selected = i
		}
		lbl := m.label
		badge := ""
		bStyle := ""
		if active {
			lbl = "* " + lbl
			badge = "Active"
			bStyle = "accent"
		} else if modeID == "bypass" {
			badge = "YOLO"
			bStyle = "warning"
		}
		choices = append(choices, pickerChoice{
			id:         "mode." + modeID,
			label:      lbl,
			detail:     m.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action: func() {
				if persistDefault {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.DefaultMode = modeID
						return nil
					}); err != nil {
						a.Toast("Save mode failed: " + err.Error())
						return
					}
					if ag != nil {
						a.changeMode(ag, modeID)
					} else {
						a.Toast("Default mode: " + modeID)
					}
					return
				}
				if ag != nil {
					a.changeMode(ag, modeID)
				}
			},
		})
	}
	return choices, selected
}

// --- Reasoning Effort choices (shared by configPageEffort & openEffortPicker) ---

type effortChoiceSpec struct {
	val    string
	label  string
	detail string
}

var canonicalEfforts = []effortChoiceSpec{
	{"", "default", "Use provider / model built-in reasoning default"},
	{"off", "off", "Disable extended thinking / reasoning tokens"},
	{"low", "low", "Fast, light reasoning budget"},
	{"medium", "medium", "Balanced reasoning depth and latency"},
	{"high", "high", "Deep reasoning for complex debugging & refactors"},
	{"max", "max", "Maximum reasoning budget supported by model"},
}

func (a *App) buildEffortChoices(ag *core.AgentController) ([]pickerChoice, int) {
	cur := strings.ToLower(strings.TrimSpace(a.cfg.NativeAgent.ReasoningEffort))
	if ag != nil {
		if eff := strings.ToLower(strings.TrimSpace(ag.Snapshot().ReasoningEffort)); eff != "" {
			cur = eff
		}
	}
	choices := make([]pickerChoice, 0, len(canonicalEfforts))
	selected := 0
	for i, e := range canonicalEfforts {
		val := e.val
		active := cur == val
		if active {
			selected = i
		}
		lbl := e.label
		badge, bStyle := "", ""
		if active {
			lbl = "* " + lbl
			badge, bStyle = "Active", "accent"
		}
		choices = append(choices, pickerChoice{
			id:         "effort." + e.label,
			label:      lbl,
			detail:     e.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action:     func() { a.applyEffortPreference(ag, val) },
		})
	}
	return choices, selected
}

// --- Thinking Display choices (shared by configPageThinking & openThinkingDisplayModal) ---

type thinkingChoiceSpec struct {
	val    string
	label  string
	detail string
}

var canonicalThinkingDisplays = []thinkingChoiceSpec{
	{config.ThinkingDisplayStreamCollapse, "stream_collapse", "Stream live reasoning, auto-collapse when done (default)"},
	{config.ThinkingDisplayExpanded, "expanded", "Keep all reasoning blocks expanded in transcript"},
	{config.ThinkingDisplayCollapsed, "collapsed", "Keep reasoning blocks collapsed (Ctrl+O toggles latest)"},
	{config.ThinkingDisplayHidden, "hidden", "Hide thinking blocks completely from transcript"},
}

func (a *App) buildThinkingDisplayChoices(ag *core.AgentController) ([]pickerChoice, int) {
	cur := a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
	choices := make([]pickerChoice, 0, len(canonicalThinkingDisplays))
	selected := 0
	for i, opt := range canonicalThinkingDisplays {
		val := opt.val
		active := cur == val
		if active {
			selected = i
		}
		lbl := opt.label
		badge, bStyle := "", ""
		if active {
			lbl = "* " + lbl
			badge, bStyle = "Active", "accent"
		}
		choices = append(choices, pickerChoice{
			id:         "thinking." + val,
			label:      lbl,
			detail:     opt.detail,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action:     func() { a.applyThinkingDisplayPreference(ag, val) },
		})
	}
	return choices, selected
}

// --- Theme choices (shared by configPageTheme & openThemePickerModal) ---

func (a *App) buildThemeChoices() ([]pickerChoice, int) {
	presets := config.AllThemePresets(a.cfg.FilePath)
	choices := make([]pickerChoice, 0, len(presets))
	selected := 0
	for i, pr := range presets {
		preset := pr
		active := strings.EqualFold(a.cfg.Theme.Name, preset.Theme.Name)
		if active {
			selected = i
		}
		lbl := preset.Label
		badge := preset.Tone()
		bStyle := "muted"
		if active {
			lbl = "* " + lbl
			badge = "Active"
			bStyle = "accent"
		}
		choices = append(choices, pickerChoice{
			id:         "theme." + preset.Theme.Name,
			label:      lbl,
			detail:     preset.Description,
			badge:      badge,
			badgeStyle: bStyle,
			active:     active,
			action:     func() { a.SetTheme(preset.Theme.Name, true) },
		})
	}
	return choices, selected
}

// --- Model & Provider choices (shared by configPageModel & openModelPickerWithRemote) ---

func (a *App) buildModelChoices(ag *core.AgentController, remotePID string, remoteModels []llm.RemoteModel) (choices []pickerChoice, selected int, activePID string) {
	na := a.cfg.NativeAgent
	providers := na.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var activeModel string
	if ag != nil {
		snap := ag.Snapshot()
		activePID = snap.ProviderID
		activeModel = snap.Model
	}
	if activePID == "" || activeModel == "" {
		activePID, _, activeModel = config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
	}
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
		keyBadge, keyStyle := "no key", "muted"
		if keySrc != "" {
			keyBadge, keyStyle = keySrc, "success"
		} else if pid == "ollama" {
			keyBadge, keyStyle = "local", "accent"
		}

		seen := map[string]bool{}
		var modelIDs []string
		addModel := func(m string) {
			m = strings.TrimSpace(m)
			if m == "" || seen[m] {
				return
			}
			seen[m] = true
			modelIDs = append(modelIDs, m)
		}
		if pid == remotePID {
			for _, rm := range remoteModels {
				addModel(rm.ID)
			}
		}
		if pc.DefaultModel != "" {
			addModel(pc.DefaultModel)
		}
		for _, mc := range pc.Models {
			addModel(mc.ID)
		}
		for _, cm := range catalogModelsForProvider(pid, pc.Kind) {
			addModel(cm)
		}

		for _, mid := range modelIDs {
			pID, mID := pid, mid
			isCurrent := pID == activePID && mID == activeModel
			if isCurrent {
				selected = len(choices)
			}
			lbl := fmt.Sprintf("%s / %s", pID, mID)
			rowBadge, rowStyle := keyBadge, keyStyle
			if isCurrent {
				lbl = "* " + lbl
				rowBadge, rowStyle = "Active", "accent"
			}
			info := llm.ResolveModelInfo(mID, pc)
			detail := pc.EffectiveName(pID)
			if info.ContextWindow > 0 {
				detail = fmt.Sprintf("%s · %s", formatCompactTokens(info.ContextWindow), detail)
			}
			choices = append(choices, pickerChoice{
				id:         fmt.Sprintf("model.%s.%s", pID, mID),
				label:      lbl,
				detail:     detail,
				badge:      rowBadge,
				badgeStyle: rowStyle,
				active:     isCurrent,
				action: func() {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.DefaultProvider = pID
						c.DefaultModel = mID
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					if ag != nil {
						if err := ag.SetNativeProviderModel(pID, mID); err != nil {
							a.Toast(err.Error())
							return
						}
					}
					a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
				},
			})
		}
	}
	return choices, selected, activePID
}

// commitCustomModel persists and activates a custom model ID for pID.
func (a *App) commitCustomModel(ag *core.AgentController, pID, rawModel string) error {
	mID := strings.TrimSpace(rawModel)
	if mID == "" {
		return fmt.Errorf("model ID cannot be empty")
	}
	effectivePC := a.cfg.NativeAgent.Providers[pID]
	_, isBuiltin := config.DefaultNativeAgentProviders()[pID]
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		pc := resolveEditableProvider(na, pID, effectivePC, isBuiltin)
		exists := false
		for _, m := range pc.Models {
			if strings.EqualFold(m.ID, mID) {
				exists = true
				break
			}
		}
		if !exists {
			pc.Models = append(pc.Models, config.ModelConfig{ID: mID})
		}
		na.Providers[pID] = pc
		na.DefaultProvider = pID
		na.DefaultModel = mID
		return nil
	}); err != nil {
		return err
	}
	if ag != nil {
		if err := ag.SetNativeProviderModel(pID, mID); err != nil {
			return err
		}
	}
	return nil
}

// fetchProviderModelsAsync queries a provider's live /models endpoint asynchronously.
func (a *App) fetchProviderModelsAsync(targetProvider string, onLoaded func(pid string, models []llm.RemoteModel)) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc, ok := providers[targetProvider]
	if !ok || pc.Disabled {
		a.Toast("No active provider to query models")
		return
	}
	pc = config.ExpandProviderConfigHeaders(pc, a.cfg.AgentSecrets)
	key, _ := config.ResolveProviderAPIKey(targetProvider, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + targetProvider + a.ellipsis())
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(ctx, targetProvider, pc, key, "")
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.Toast("Fetch models failed: " + err.Error())
				return
			}
			if len(remote) == 0 {
				a.Toast("Provider returned no models")
				return
			}
			a.Toast(fmt.Sprintf("Loaded %d model(s) from %s", len(remote), targetProvider))
			if onLoaded != nil {
				onLoaded(targetProvider, remote)
			}
		})
	})
}

// --- API Key choices (shared by configPageAPIKeys & openAPIKeyModal) ---

type apiKeyChoiceInfo struct {
	providerID string
	name       string
	badge      string
	badgeStyle string
	detail     string
}

func (a *App) collectAPIKeyChoices() []apiKeyChoiceInfo {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var out []apiKeyChoiceInfo
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
		stored := strings.TrimSpace(a.cfg.AgentSecrets[pid]) != ""
		badge, bStyle := "missing", "muted"
		detail := pc.EffectiveName(pid)
		if keySrc != "" {
			badge, bStyle = keySrc, "success"
			if strings.HasPrefix(keySrc, "env:") && stored {
				detail += " · env overrides stored secret"
			} else if keySrc == "secrets" && a.cfg.SecretBackend == "keychain" {
				badge = "keychain"
			}
		} else if pid == "ollama" {
			badge, bStyle = "local", "accent"
		}
		if pc.APIKeyEnv != "" && !strings.HasPrefix(keySrc, "env:") {
			detail += " · env: " + pc.APIKeyEnv
		}
		out = append(out, apiKeyChoiceInfo{
			providerID: pid,
			name:       pc.EffectiveName(pid),
			badge:      badge,
			badgeStyle: bStyle,
			detail:     detail,
		})
	}
	return out
}

// --- Saved Sessions choices (shared by configPageSessions & openSessionsModal) ---

func (a *App) buildSessionChoices(ag *core.AgentController, sessions []harness.SessionSummary) []pickerChoice {
	choices := make([]pickerChoice, 0, len(sessions))
	for _, s := range sessions {
		sid := s.SessionID
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = strings.TrimSpace(s.PreviewSnippet)
		}
		if title == "" {
			title = sid
		}
		detail := fmt.Sprintf("%s · %d msg(s) · %s", s.UpdatedAt.Local().Format("01-02 15:04"), s.MessageCount, fallback(s.Model, "dodo"))
		choices = append(choices, pickerChoice{
			id:         "session." + sid,
			label:      fitLabel(title, 48),
			detail:     detail,
			badge:      fallback(s.Mode, sid[:min(8, len(sid))]),
			badgeStyle: "muted",
			action: func() {
				if ag == nil {
					a.Toast("No active Dodo Agent pane")
					return
				}
				a.resumeSessionAsync(ag, sid)
			},
		})
	}
	return choices
}

func formatAgeShort(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
