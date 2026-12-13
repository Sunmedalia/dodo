package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
)

func (a *App) activeAgent() *core.AgentController {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	if p := ws.ActivePane(); p != nil && p.Agent != nil {
		return p.Agent
	}
	return ws.PrimaryAgent()
}

func boolBadge(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func (a *App) applyEffortPreference(ag *core.AgentController, effort string) bool {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		a.Toast(fmt.Sprintf("Invalid effort %q (expected off|low|medium|high|max)", effort))
		return false
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.ReasoningEffort = norm
		return nil
	}); err != nil {
		a.Toast("Save effort failed: " + err.Error())
		return false
	}
	if ag != nil {
		_ = ag.SetReasoningEffort(norm)
	}
	lbl := norm
	if lbl == "" {
		lbl = "default"
	}
	a.Toast("Reasoning effort: " + lbl)
	return true
}

func (a *App) applyThinkingDisplayPreference(ag *core.AgentController, mode string) bool {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "stream":
		mode = config.ThinkingDisplayStreamCollapse
	case "expand":
		mode = config.ThinkingDisplayExpanded
	case "collapse":
		mode = config.ThinkingDisplayCollapsed
	case "hide", "off":
		mode = config.ThinkingDisplayHidden
	}
	if !config.ValidThinkingDisplay(mode) {
		a.Toast(fmt.Sprintf("Invalid thinking display %q (stream_collapse|expanded|collapsed|hidden)", mode))
		return false
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	if ag != nil {
		if err := ag.SetThinkingDisplay(mode); err != nil {
			a.Toast(err.Error())
			return false
		}
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.UI.ThinkingDisplay = mode
		return nil
	}); err != nil {
		a.Toast("Saved in memory (disk save failed: " + err.Error() + ")")
		return true
	}
	a.Toast("Thinking display: " + mode)
	return true
}

func (a *App) openEffortPickerModal() {
	a.openEffortPicker(nil)
}

func (a *App) openEffortDropdown(anchor core.Rect) {
	a.openEffortPicker(&anchor)
}

func (a *App) openEffortPicker(anchor *core.Rect) {
	ag := a.activeAgent()
	cur := a.cfg.NativeAgent.ReasoningEffort
	if ag != nil {
		cur = ag.Snapshot().ReasoningEffort
	}
	options := []struct {
		id, label, detail string
	}{
		{"", "default", "Use provider / model default reasoning behavior"},
		{"off", "off", "Disable or minimize thinking & hide thought summaries"},
		{"low", "low", "Fast lightweight reasoning (~2k token budget)"},
		{"medium", "medium", "Balanced reasoning for everyday coding (~4k token budget)"},
		{"high", "high", "Deep reasoning for complex debugging & architecture (~8k)"},
		{"max", "max", "Maximum reasoning effort (~16k / adaptive max)"},
	}
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := opt.label
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Action: func() { a.applyEffortPreference(ag, val) },
		})
	}
	title := "Reasoning Effort"
	if anchor != nil {
		title = "Effort"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select effort level…",
		Hint:        "* Current · Enter applies live & saves to config.json",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openModeDropdown(ag *core.AgentController, anchor *core.Rect) {
	if ag == nil {
		ag = a.activeAgent()
	}
	if ag == nil {
		return
	}
	cur := ag.Snapshot().Mode
	options := []struct {
		id, detail, badge string
	}{
		{"auto", "Auto-approve low-risk commands & edits", ""},
		{"plan", "Read-only planning & analysis", "read-only"},
		{"ask", "Confirm before file edits & commands", "confirm"},
		{"review", "Read-only code review", "read-only"},
		{"bypass", "Skip permission prompts in workspace", "bypass"},
	}
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := opt.id
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Badge:  opt.badge,
			Action: func() { a.changeMode(ag, val) },
		})
	}
	title := "Mode"
	if anchor == nil {
		title = "Select Agent Mode"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select mode…",
		Hint:        "* Current · Tab cycles modes · Esc closes",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openThinkingDisplayModal() {
	ag := a.activeAgent()
	cur := a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
	if ag != nil {
		if td := ag.Snapshot().ThinkingDisplay; td != "" {
			cur = td
		}
	}
	options := []struct {
		id, detail string
	}{
		{config.ThinkingDisplayStreamCollapse, "Show compact 6-line live preview while thinking, then auto-fold to 1-line summary"},
		{config.ThinkingDisplayExpanded, "Keep thinking chains expanded both during and after streaming"},
		{config.ThinkingDisplayCollapsed, "Keep thinking chains collapsed to a single summary line (click or Ctrl+O to expand)"},
		{config.ThinkingDisplayHidden, "Hide thinking chains from transcript (still retained if switched back)"},
	}
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := val
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Action: func() { a.applyThinkingDisplayPreference(ag, val) },
		})
	}
	a.openModal(&Modal{
		Title:       "Thinking Chain Display",
		Placeholder: "Select thinking display mode…",
		Hint:        "* Current · Ctrl+O toggles latest · t toggles all in browse mode",
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) openCustomModelModal(ag *core.AgentController, pID string) {
	a.openModal(&Modal{
		Title:       "Custom Model ID (" + pID + ")",
		Placeholder: "e.g. deepseek-reasoner, claude-opus-4-6, qwen3:32b…",
		Hint:        "Enter adds model to provider, switches & saves to config.json",
		OnSubmit: func(raw string) {
			mID := strings.TrimSpace(raw)
			if mID == "" {
				return
			}
			if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
				if na.Providers == nil {
					na.Providers = config.DefaultNativeAgentProviders()
				}
				pc := na.Providers[pID]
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
				a.Toast("Save model failed: " + err.Error())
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

func (a *App) fetchAndOpenModelPicker(targetProvider string, anchor *core.Rect) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pID := targetProvider
	if pID == "" {
		if ag := a.activeAgent(); ag != nil {
			pID = ag.Snapshot().ProviderID
		}
	}
	if pID == "" {
		pID, _, _ = config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	}
	pc, ok := providers[pID]
	if !ok || pc.Disabled {
		a.Toast("No active provider to query models")
		return
	}
	key, _ := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + pID + "…")
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(ctx, pID, pc, key, "")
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
			a.openModelPickerWithRemote(pID, remote, anchorCopy)
		})
	})
}

func (a *App) resumeSessionAsync(ag *core.AgentController, sid string) {
	if ag == nil || strings.TrimSpace(sid) == "" {
		return
	}
	a.resumeSeq++
	seq := a.resumeSeq
	a.Toast("Resuming session " + sid + a.ellipsis())
	a.spawnBG(func(bgCtx context.Context) {
		err := ag.ResumeSession(sid)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.resumeSeq != seq {
				return
			}
			if err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Resumed session " + sid)
		})
	})
}

func (a *App) openSessionsModal() {
	ag := a.activeAgent()
	if ag == nil {
		return
	}
	loadingModal := &Modal{
		Title:       "Resume Native Agent Session",
		Placeholder: "Filter sessions" + a.ellipsis(),
		Hint:        "Loading saved sessions" + a.ellipsis() + a.dotSep() + "Esc cancel",
		Filterable:  true,
		Loading:     true,
		mouseSelect: true,
	}
	a.openModal(loadingModal)
	a.spawnBG(func(bgCtx context.Context) {
		sessions, err := ag.ListSessions(30)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.modal != loadingModal {
				return
			}
			loadingModal.Loading = false
			if err != nil {
				a.closeModalOrBack()
				a.Toast("List sessions failed: " + err.Error())
				return
			}
			if len(sessions) == 0 {
				a.closeModalOrBack()
				a.Toast("No saved Native Agent sessions in this workspace")
				return
			}
			items := make([]ModalItem, 0, len(sessions))
			for _, s := range sessions {
				sid := s.SessionID
				title := s.Title
				if title == "" {
					title = s.PreviewSnippet
				}
				if title == "" {
					title = sid
				}
				detail := fmt.Sprintf("%s%s%d msg(s)%s%s", s.UpdatedAt.Local().Format("01-02 15:04"), a.dotSep(), s.MessageCount, a.dotSep(), s.Model)
				items = append(items, ModalItem{
					Label:  a.fit(title, 48),
					Detail: detail,
					Badge:  s.Mode,
					Action: func() {
						a.resumeSessionAsync(ag, sid)
					},
				})
			}
			loadingModal.Items = items
			loadingModal.Hint = "Enter resumes conversation history" + a.dotSep() + "Esc cancel"
			loadingModal.refilter()
		})
	})
}

func catalogModelsForProvider(pid, kind string) []string {
	var out []string
	for _, m := range llm.BuiltinCatalog() {
		id := m.ID
		match := false
		switch {
		case kind == "anthropic" || pid == "anthropic":
			match = strings.HasPrefix(id, "claude-opus-4-6") || strings.HasPrefix(id, "claude-sonnet-4-6") || strings.HasPrefix(id, "claude-sonnet-4-5") || strings.HasPrefix(id, "claude-haiku-4-5")
		case kind == "gemini" || pid == "gemini":
			match = id == "gemini-3" || id == "gemini-2.5-pro" || id == "gemini-2.5-flash"
		case pid == "deepseek":
			match = id == "deepseek-reasoner" || id == "deepseek-chat"
		case kind == "openai-responses" || pid == "openai":
			match = id == "gpt-5.4" || id == "gpt-5" || id == "gpt-5-mini" || id == "gpt-4.1" || id == "o3" || id == "o4-mini"
		}
		if match {
			out = append(out, id)
		}
	}
	return out
}
