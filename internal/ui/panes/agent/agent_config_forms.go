package agent

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleRemoteModelPickerKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	rp := m.cfgOverlay.remote
	if rp == nil {
		return nil
	}
	filtered := m.filteredRemoteModels(rp)
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape":
		if rp.filter != nil && rp.filter.Value() != "" {
			rp.filter.SetValue("")
			rp.selected = 0
			rp.scroll = 0
			return nil
		}
		m.cfgOverlay.remote = nil
		return nil
	case "up", "ctrl+p", "ctrl+k":
		if rp.selected > 0 {
			rp.selected--
		}
		return nil
	case "down", "ctrl+n", "ctrl+j":
		if rp.selected+1 < len(filtered) {
			rp.selected++
		}
		return nil
	case "space":
		if rp.selected >= 0 && rp.selected < len(filtered) {
			id := filtered[rp.selected].ID
			rp.checked[id] = !rp.checked[id]
		}
		return nil
	case "ctrl+a":
		allOn := len(filtered) > 0
		for _, mod := range filtered {
			if !rp.checked[mod.ID] {
				allOn = false
				break
			}
		}
		for _, mod := range filtered {
			rp.checked[mod.ID] = !allOn
		}
		return nil
	case "tab":
		rp.onlyNew = !rp.onlyNew
		rp.selected = 0
		rp.scroll = 0
		return nil
	case "ctrl+r":
		adv := m.cfgAdvPort()
		if adv == nil {
			return nil
		}
		req := appport.FetchModelsRequest{
			ProviderID:           rp.providerID,
			Draft:                rp.draftReq,
			ForceRefreshMetadata: true,
		}
		forDraft := rp.forFormDraft
		draftCopy := rp.draftReq
		m.cfgOverlay.loading = true
		m.setNotice("Refreshing /models + metadata for "+rp.providerID+"…", kit.ToneInfo, ctx)
		return func(c context.Context) uirt.Msg {
			res, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), req)
			return agentCfgRemoteModelsMsg{res: res, err: err, forFormDraft: forDraft, draftReq: draftCopy}
		}
	case "enter":
		var ids []string
		var mods []appport.RemoteModelInfo
		for _, mod := range rp.models {
			if rp.checked[mod.ID] {
				ids = append(ids, mod.ID)
				mods = append(mods, mod)
			}
		}
		pid := rp.providerID
		forDraft := rp.forFormDraft
		m.cfgOverlay.remote = nil
		if len(ids) == 0 {
			m.setNotice("No models selected", kit.ToneInfo, ctx)
			return nil
		}
		if forDraft && m.cfgOverlay.form != nil && m.cfgOverlay.formKind == agentCfgFormProvider {
			m.cfgOverlay.draftModels = mods
			m.cfgOverlay.form.SetFieldValue("models", strings.Join(ids, ", "))
			m.cfgOverlay.form.SetStatus(fmt.Sprintf("✓ Selected %d model(s) with limits — Save to apply", len(mods)), kit.ToneSuccess)
			return nil
		}
		return m.upsertAgentProviderCmd("models", appport.ProviderUpsertRequest{
			ID:                    pid,
			ModelIDs:              ids,
			Models:                mods,
			RefreshExistingModels: true,
			MergeOnly:             true,
		})
	default:
		if rp.filter == nil {
			rp.filter = newRemoteModelFilterInput()
		}
		if _, changed := rp.filter.HandleKey(ev, name); changed {
			rp.selected = 0
			rp.scroll = 0
		}
	}
	return nil
}

func (m *Model) openAgentCfgAddForm(ctx pane.Context) uirt.Cmd {
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		m.openProviderPresetPicker()
	case agentCfgModels:
		m.openModelForm(nil)
	case agentCfgMCP:
		m.openMCPForm(nil)
	case agentCfgSkills:
		fm := kit.NewFormModal("agent:cfg:skilldir:"+m.paneUID, "Add Skills Directory")
		fm.Open("Add Skills Directory", "Add", []kit.FormField{
			{ID: "dir", Label: "Directory Path", Kind: kit.FieldText, Required: true, Placeholder: "~/.dodo/skills"},
		}, nil)
		m.cfgOverlay.form = fm
		m.cfgOverlay.formKind = agentCfgFormSkillDir
	default:
		m.setNotice("Press Enter to toggle or edit the selected setting", kit.ToneInfo, ctx)
	}
	return nil
}

func (m *Model) openAgentCfgEditSelected(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if row.providerID != "" {
			for i := range m.cfgOverlay.snap.Providers {
				if m.cfgOverlay.snap.Providers[i].ID == row.providerID {
					m.openProviderForm(&m.cfgOverlay.snap.Providers[i])
					return nil
				}
			}
		}
	case agentCfgModels:
		if row.providerID != "" && row.modelID != "" {
			for i := range m.cfgOverlay.snap.Models {
				mod := &m.cfgOverlay.snap.Models[i]
				if mod.ProviderID == row.providerID && mod.ModelID == row.modelID {
					m.openModelForm(mod)
					return nil
				}
			}
		}
	case agentCfgMCP:
		if strings.HasPrefix(row.id, "mcp:") && row.id != "mcp:empty" {
			id := strings.TrimPrefix(row.id, "mcp:")
			for i := range m.cfgOverlay.eco.MCPServers {
				srv := &m.cfgOverlay.eco.MCPServers[i]
				if srv.ID == id {
					if srv.Source != "" && srv.Source != "global" {
						m.setNotice("MCP '"+srv.ID+"' is defined in "+srv.Source+" config; press 'a' to add a global override", kit.ToneInfo, ctx)
						return nil
					}
					m.openMCPForm(srv)
					return nil
				}
			}
		}
	default:
		return m.activateAgentCfgSelected(ctx)
	}
	return nil
}

func (m *Model) openProviderForm(existing *appport.ProviderSummary) {
	m.openProviderFormCore(existing, nil)
}

func (m *Model) openProviderFormWithPreset(preset *config.ProviderPreset) {
	m.openProviderFormCore(nil, preset)
}

func (m *Model) openProviderFormCore(existing *appport.ProviderSummary, preset *config.ProviderPreset) {
	title := "Add LLM Provider"
	idVal, nameVal, kindVal, baseVal, envVal, timeoutVal, hdrVal, ctxVal, maxInVal, outVal := "", "", "openai-chat", "", "", "", "", "", "", ""
	insecure, disabled := false, false
	basePlaceholder := "https://api.openai.com/v1"
	envPlaceholder := "OPENAI_API_KEY"
	focusIdx := 0

	if preset != nil {
		title = "Add Provider · " + preset.Name
		idVal = m.uniquePresetProviderID(preset.ID)
		nameVal = preset.Name
		kindVal = nonEmpty(preset.Kind, "openai-chat")
		baseVal = preset.BaseURL
		envVal = preset.APIKeyEnv
		if preset.BaseURL != "" {
			basePlaceholder = preset.BaseURL
		}
		if preset.APIKeyEnv != "" {
			envPlaceholder = preset.APIKeyEnv
		}
		if preset.IsLocal {
			focusIdx = 3 // base_url
		} else {
			focusIdx = 5 // api_key
		}
	}
	if existing != nil {
		title = "Edit Provider · " + existing.ID
		idVal = existing.ID
		nameVal = existing.Name
		kindVal = nonEmpty(existing.Kind, "openai-chat")
		baseVal = existing.BaseURL
		envVal = existing.APIKeyEnv
		if existing.TimeoutSec > 0 {
			timeoutVal = strconv.Itoa(existing.TimeoutSec)
		}
		if existing.ContextWindow > 0 {
			ctxVal = strconv.Itoa(existing.ContextWindow)
		}
		if existing.MaxInputTokens > 0 {
			maxInVal = strconv.Itoa(existing.MaxInputTokens)
		}
		if existing.MaxOutputTokens > 0 {
			outVal = strconv.Itoa(existing.MaxOutputTokens)
		}
		insecure = existing.AllowInsecureHTTP
		disabled = existing.Disabled
		hdrVal = formatKeyValuePairs(existing.Headers)
		focusIdx = 0
	}

	// Keep field indices 0..9 stable (timeout stays at index 7).
	baseRequired := existing == nil || strings.TrimSpace(existing.BaseURL) != ""
	fm := kit.NewFormModal("agent:cfg:prov:"+m.paneUID, title)
	fm.Modal.WidthPct = 68
	fm.Modal.MaxWidth = 92
	fm.Open(title, "Save", []kit.FormField{
		{ID: "id", Label: "Provider ID", Kind: kit.FieldText, Required: true, Value: idVal, Placeholder: "openai, anthropic, gemini, ollama"},
		{ID: "name", Label: "Display Name", Kind: kit.FieldText, Value: nameVal, Placeholder: "OpenAI"},
		{ID: "kind", Label: "API Protocol", Kind: kit.FieldSelect, Options: []string{"openai-chat", "openai-responses", "anthropic", "gemini"}, Value: kindVal},
		{ID: "base_url", Label: "Base URL", Kind: kit.FieldText, Required: baseRequired, Value: baseVal, Placeholder: basePlaceholder},
		{ID: "api_key_env", Label: "API Key Env Var", Kind: kit.FieldText, Value: envVal, Placeholder: envPlaceholder},
		{ID: "api_key", Label: "API Key (Ctrl+T reveal, 0600 store)", Kind: kit.FieldText, Secret: true, Placeholder: "leave blank to keep existing / use env"},
		{ID: "models", Label: "Model IDs (comma-sep, or Ctrl+F Fetch)", Kind: kit.FieldText, Placeholder: "gpt-5.4, claude-sonnet-4-6"},
		{ID: "timeout", Label: "Timeout Seconds (optional)", Kind: kit.FieldText, Value: timeoutVal, Placeholder: "180"},
		{ID: "headers", Label: "Custom Headers (K=V; semicolon-sep)", Kind: kit.FieldText, Value: hdrVal},
		{ID: "ctx_win", Label: "Default Context Window (optional)", Kind: kit.FieldText, Value: ctxVal, Placeholder: "0 = auto"},
		{ID: "max_in", Label: "Default Max Input Tokens (optional)", Kind: kit.FieldText, Value: maxInVal, Placeholder: "0 = match context"},
		{ID: "max_out", Label: "Default Max Output Tokens (optional)", Kind: kit.FieldText, Value: outVal, Placeholder: "0 = auto"},
		{ID: "insecure", Label: "Allow Insecure HTTP (LAN)", Kind: kit.FieldToggle, BoolValue: insecure},
		{ID: "disabled", Label: "Disable Provider", Kind: kit.FieldToggle, BoolValue: disabled},
	}, nil)
	fm.FocusIdx = focusIdx
	fm.ExtraActions = []kit.FormAction{
		{ID: "test", Label: "Test (Ctrl+E)", Key: "ctrl+e", Tone: kit.ToneInfo},
		{ID: "fetch", Label: "Fetch /models (Ctrl+F)", Key: "ctrl+f", Tone: kit.ToneAccent},
	}
	fm.Modal.FooterHints = []kit.KeyHint{
		{Key: "Tab", Label: "Next"},
		{Key: "Ctrl+E", Label: "Test"},
		{Key: "Ctrl+F", Label: "Fetch /models"},
		{Key: "Ctrl+S", Label: "Save"},
		{Key: "Esc", Label: "Cancel"},
	}
	if preset != nil && preset.Description != "" {
		fm.SetStatus(preset.Description, kit.ToneInfo)
	}
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormProvider
	m.cfgOverlay.draftModels = nil
}

func (m *Model) openModelForm(existing *appport.ModelSummary) {
	provOpts := make([]string, 0, len(m.cfgOverlay.snap.Providers))
	for _, p := range m.cfgOverlay.snap.Providers {
		provOpts = append(provOpts, p.ID)
	}
	if len(provOpts) == 0 {
		provOpts = []string{nonEmpty(m.providerID, "openai")}
	}
	title := "Add Custom Model"
	pid, mid, nameVal, ctxVal, maxInVal, outVal, thinkVal := provOpts[0], "", "", "", "", "", "auto"
	ctxPh, maxInPh, outPh := "auto (blank = detect)", "auto (blank = match ctx)", "auto (blank = detect)"
	disabled := false
	if existing != nil {
		title = "Edit Model · " + existing.ModelID
		pid = existing.ProviderID
		mid = existing.ModelID
		nameVal = existing.Name
		if existing.ContextWindow > 0 {
			ctxVal = strconv.Itoa(existing.ContextWindow)
		} else if existing.EffectiveContextWindow > 0 {
			ctxPh = fmt.Sprintf("auto (%d)", existing.EffectiveContextWindow)
		}
		if existing.MaxInputTokens > 0 {
			maxInVal = strconv.Itoa(existing.MaxInputTokens)
		} else if existing.EffectiveMaxInputTokens > 0 {
			maxInPh = fmt.Sprintf("auto (%d)", existing.EffectiveMaxInputTokens)
		}
		if existing.MaxOutputTokens > 0 {
			outVal = strconv.Itoa(existing.MaxOutputTokens)
		} else if existing.EffectiveMaxOutputTokens > 0 {
			outPh = fmt.Sprintf("auto (%d)", existing.EffectiveMaxOutputTokens)
		}
		thinkVal = nonEmpty(existing.ThinkingMode, "auto")
		disabled = existing.Disabled
	}
	fm := kit.NewFormModal("agent:cfg:mod:"+m.paneUID, title)
	fm.Modal.WidthPct = 66
	fm.Modal.MaxWidth = 88
	fm.Open(title, "Save", []kit.FormField{
		{ID: "provider", Label: "Provider", Kind: kit.FieldSelect, Options: provOpts, Value: pid},
		{ID: "id", Label: "Model ID", Kind: kit.FieldText, Required: true, Value: mid, Placeholder: "gpt-5.4, claude-sonnet-4-6"},
		{ID: "name", Label: "Display Name", Kind: kit.FieldText, Value: nameVal},
		{ID: "ctx", Label: "Context Window (tokens)", Kind: kit.FieldText, Value: ctxVal, Placeholder: ctxPh},
		{ID: "max_in", Label: "Max Input Tokens", Kind: kit.FieldText, Value: maxInVal, Placeholder: maxInPh},
		{ID: "out", Label: "Max Output Tokens", Kind: kit.FieldText, Value: outVal, Placeholder: outPh},
		{ID: "think", Label: "Supports Thinking", Kind: kit.FieldSelect, Options: []string{"auto", "on", "off"}, Value: thinkVal},
		{ID: "disabled", Label: "Disable Model", Kind: kit.FieldToggle, BoolValue: disabled},
	}, nil)
	fm.ExtraActions = []kit.FormAction{
		{ID: "autodetect", Label: "Auto-detect (Ctrl+L)", Key: "ctrl+l", Tone: kit.ToneInfo},
	}
	fm.Modal.FooterHints = []kit.KeyHint{
		{Key: "Tab", Label: "Next"},
		{Key: "Ctrl+L", Label: "Auto-detect Limits"},
		{Key: "Ctrl+S", Label: "Save"},
		{Key: "Esc", Label: "Cancel"},
	}
	if existing != nil && existing.MetadataSource != "" {
		fm.SetStatus("Current metadata source: "+existing.MetadataSource, kit.ToneInfo)
	}
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormModel
	m.cfgOverlay.formProv = pid
	m.cfgOverlay.formMod = mid
}

func (m *Model) openMCPForm(existing *appport.EcosystemMCPInfo) {
	title := "Add MCP Server"
	idVal, trVal, val, envVal, hdrVal, toVal := "", "stdio", "", "", "", ""
	if existing != nil {
		title = "Edit MCP · " + existing.ID
		idVal = existing.ID
		trVal = nonEmpty(existing.Transport, "stdio")
		if strings.EqualFold(trVal, "http") || strings.EqualFold(trVal, "sse") {
			val = nonEmpty(existing.URL, existing.Command)
		} else {
			val = textutil.FormatShellCommand(existing.Command, existing.Args)
		}
		envVal = formatKeyValuePairs(existing.Env)
		hdrVal = formatKeyValuePairs(existing.Headers)
		if existing.TimeoutSec > 0 {
			toVal = strconv.Itoa(existing.TimeoutSec)
		}
	}
	fm := kit.NewFormModal("agent:cfg:mcp:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "id", Label: "Server ID", Kind: kit.FieldText, Required: true, Value: idVal, Placeholder: "github, filesystem"},
		{ID: "transport", Label: "Transport", Kind: kit.FieldSelect, Options: []string{"stdio", "http"}, Value: trVal},
		{ID: "target", Label: "Command (stdio) or URL (http)", Kind: kit.FieldText, Required: true, Value: val, Placeholder: "npx -y @modelcontextprotocol/server-github"},
		{ID: "env", Label: "Env Vars (K=V; ${secret:...} ok)", Kind: kit.FieldText, Value: envVal, Placeholder: "GITHUB_TOKEN=${secret:github_token}"},
		{ID: "headers", Label: "HTTP Headers (K=V; ${secret:...} ok)", Kind: kit.FieldText, Value: hdrVal, Placeholder: "Authorization=Bearer ${secret:mcp_tok}"},
		{ID: "timeout", Label: "Timeout Seconds (optional, 0-300)", Kind: kit.FieldText, Value: toVal, Placeholder: "30"},
	}, nil)
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormMCP
}

func (m *Model) activateAgentCfgSelected(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		return m.openAgentCfgEditSelected(ctx)
	case agentCfgModels:
		if row.providerID != "" && row.modelID != "" {
			return m.selectModelAndPersistCmd(row.providerID, row.modelID)
		}
	case agentCfgAPIKeys:
		switch {
		case row.id == "key:audit":
			return m.mutateAgentEcoCmd("secrets permissions", appport.EcosystemMutationRequest{Op: "fix_secrets_perm"})
		case row.id == "key:backend":
			next := "keychain"
			if strings.EqualFold(row.value, "keychain") {
				next = "file"
			}
			return m.mutateAgentEcoCmd("secret backend", appport.EcosystemMutationRequest{Op: "set_secret_backend", Value: next})
		case strings.HasPrefix(row.id, "key:prov:"):
			pid := strings.TrimPrefix(row.id, "key:prov:")
			fm := kit.NewFormModal("agent:cfg:apikey:"+m.paneUID, "Set API Key · "+pid)
			fm.Open("Set API Key · "+pid, "Save", []kit.FormField{
				{ID: "api_key", Label: "API Key (Ctrl+T reveal)", Kind: kit.FieldText, Secret: true, Required: true},
			}, nil)
			m.cfgOverlay.form = fm
			m.cfgOverlay.formKind = agentCfgFormAPIKey
			m.cfgOverlay.formProv = pid
		}
	case agentCfgMCP:
		if strings.HasPrefix(row.id, "mcp:") && row.id != "mcp:empty" {
			id := strings.TrimPrefix(row.id, "mcp:")
			for _, srv := range m.cfgOverlay.eco.MCPServers {
				if srv.ID == id && srv.Source != "" && srv.Source != "global" {
					m.setNotice("MCP '"+srv.ID+"' is from "+srv.Source+" config and cannot be toggled globally", kit.ToneInfo, ctx)
					return nil
				}
			}
			return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{Op: "toggle_mcp", Key: id})
		}
	case agentCfgSkills:
		if row.id == "skill:compat" {
			return m.mutateAgentEcoCmd("skills compat dirs", appport.EcosystemMutationRequest{Op: "set_skills_compat", BoolVal: !row.boolVal})
		}
		if strings.HasPrefix(row.id, "skill:item:") {
			return m.mutateAgentEcoCmd("skill", appport.EcosystemMutationRequest{Op: "toggle_skill", Key: strings.TrimPrefix(row.id, "skill:item:")})
		}
	case agentCfgSafety:
		return m.activateAgentSafetyRow(row)
	}
	return nil
}

func (m *Model) activateAgentSafetyRow(row agentCfgRow) uirt.Cmd {
	switch row.id {
	case "saf:mode":
		opts := []string{"auto", "plan", "ask", "bypass"}
		next := cycleOption(opts, row.value)
		return uirt.Batch(m.setModeCmd(next), m.updateAgentConfigFieldCmd("default mode", appport.ConfigUpdateRequest{DefaultMode: &next, Persist: true}))
	case "saf:effort":
		opts := []string{"default", "off", "low", "medium", "high", "max"}
		next := cycleOption(opts, row.value)
		return m.setEffortCmd(next)
	case "saf:sandbox":
		return m.mutateAgentEcoCmd("sandbox", appport.EcosystemMutationRequest{Op: "set_safety", Key: "sandbox", BoolVal: !row.boolVal})
	case "saf:req_perm":
		return m.mutateAgentEcoCmd("command permission", appport.EcosystemMutationRequest{Op: "set_safety", Key: "require_cmd_permission", BoolVal: !row.boolVal})
	case "saf:sensitive":
		next := cycleOption([]string{"confirm", "block", "allow"}, row.value)
		return m.mutateAgentEcoCmd("sensitive file policy", appport.EcosystemMutationRequest{Op: "set_safety", Key: "sensitive_file_policy", Value: next})
	case "saf:web_en":
		return m.mutateAgentEcoCmd("web tools", appport.EcosystemMutationRequest{Op: "set_web", Key: "enabled", BoolVal: !row.boolVal})
	case "saf:web_perm":
		return m.mutateAgentEcoCmd("web permission", appport.EcosystemMutationRequest{Op: "set_web", Key: "require_permission", BoolVal: !row.boolVal})
	case "saf:web_prov":
		val := row.value
		if val == "(auto)" {
			val = ""
		}
		fm := kit.NewFormModal("agent:cfg:webprov:"+m.paneUID, "Web Search Provider")
		fm.Open("Web Search Provider", "Save", []kit.FormField{
			{ID: "provider", Label: "Search Provider (blank = auto)", Kind: kit.FieldText, Value: val, Placeholder: "auto, duckduckgo, bing"},
		}, nil)
		m.cfgOverlay.form = fm
		m.cfgOverlay.formKind = agentCfgFormWebProvider
	case "saf:compact":
		return m.mutateAgentEcoCmd("auto compact", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "auto_compact", BoolVal: !row.boolVal})
	case "saf:bg_compact":
		return m.mutateAgentEcoCmd("background compaction", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "background_compaction", BoolVal: !row.boolVal})
	case "saf:verify":
		next := cycleOption([]string{"off", "on_failure", "always"}, row.value)
		return uirt.Batch(m.setVerifyCmd(next), m.mutateAgentEcoCmd("auto verify", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "auto_verify", Value: next}))
	case "saf:repomap":
		return m.mutateAgentEcoCmd("repo map", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "enable_repo_map", BoolVal: !row.boolVal})
	case "saf:think_ui":
		next := cycleOption([]string{"stream_collapse", "collapsed", "expanded", "hidden"}, row.value)
		return m.mutateAgentEcoCmd("thinking display", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "thinking_display", Value: next})
	case "saf:tool_args":
		return m.mutateAgentEcoCmd("show tool args", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "show_tool_args", BoolVal: !row.boolVal})
	case "saf:tok_spd":
		return m.mutateAgentEcoCmd("show token speed", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "show_token_speed", BoolVal: !row.boolVal})
	default:
		return m.activateAgentSafetyExtraRow(row)
	}
	return nil
}

func (m *Model) deleteAgentCfgSelected(ctx pane.Context) uirt.Cmd {
	return m.confirmDeleteAgentCfgSelected(ctx)
}

func (m *Model) selectedAgentCfgProviderID() string {
	pid := ""
	if m.cfgOverlay.selected >= 0 && m.cfgOverlay.selected < len(m.cfgOverlay.rows) {
		pid = m.cfgOverlay.rows[m.cfgOverlay.selected].providerID
	}
	if pid == "" {
		pid = m.providerID
	}
	if pid == "" && len(m.cfgOverlay.snap.Providers) > 0 {
		pid = m.cfgOverlay.snap.Providers[0].ID
	}
	return pid
}

func (m *Model) fetchAgentCfgRemoteModels(ctx pane.Context) uirt.Cmd {
	return m.fetchAgentCfgRemoteModelsForProvider(m.selectedAgentCfgProviderID(), false, ctx)
}

func (m *Model) fetchAgentCfgRemoteModelsForProvider(pid string, forceRefresh bool, ctx pane.Context) uirt.Cmd {
	pid = strings.TrimSpace(pid)
	if pid == "" {
		pid = m.selectedAgentCfgProviderID()
	}
	adv := m.cfgAdvPort()
	if adv == nil || pid == "" {
		m.setNotice("Select a provider first", kit.ToneWarning, ctx)
		return nil
	}
	m.cfgOverlay.loading = true
	m.setNotice("Fetching /models for "+pid+"…", kit.ToneInfo, ctx)
	return func(c context.Context) uirt.Msg {
		res, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), appport.FetchModelsRequest{
			ProviderID:           pid,
			ForceRefreshMetadata: forceRefresh,
		})
		return agentCfgRemoteModelsMsg{res: res, err: err}
	}
}

func (m *Model) testSelectedProviderCmd(ctx pane.Context) uirt.Cmd {
	pid := m.selectedAgentCfgProviderID()
	adv := m.cfgAdvPort()
	if adv == nil || pid == "" {
		m.setNotice("Select a provider first", kit.ToneWarning, ctx)
		return nil
	}
	m.cfgOverlay.loading = true
	m.setNotice("Testing connection to "+pid+"…", kit.ToneInfo, ctx)
	return func(c context.Context) uirt.Msg {
		res, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), appport.FetchModelsRequest{ProviderID: pid})
		return agentCfgRemoteModelsMsg{res: res, err: err, testOnly: true}
	}
}

func (m *Model) toggleSelectedProviderDisabledCmd(ctx pane.Context) uirt.Cmd {
	pid := m.selectedAgentCfgProviderID()
	if pid == "" {
		return nil
	}
	for _, p := range m.cfgOverlay.snap.Providers {
		if p.ID == pid {
			label := "disabled provider " + pid
			if p.Disabled {
				label = "enabled provider " + pid
			}
			return m.upsertAgentProviderCmd(label, appport.ProviderUpsertRequest{
				ID:                p.ID,
				Name:              p.Name,
				Kind:              p.Kind,
				BaseURL:           p.BaseURL,
				APIKeyEnv:         p.APIKeyEnv,
				AllowInsecureHTTP: p.AllowInsecureHTTP,
				TimeoutSec:        p.TimeoutSec,
				Headers:           p.Headers,
				HeadersSet:        true,
				ContextWindow:     p.ContextWindow,
				MaxInputTokens:    p.MaxInputTokens,
				MaxOutputTokens:   p.MaxOutputTokens,
				Disabled:          !p.Disabled,
			})
		}
	}
	_ = ctx
	return nil
}

func (m *Model) syncSelectedProviderModelsCmd(ctx pane.Context) uirt.Cmd {
	pid := m.selectedAgentCfgProviderID()
	adv := m.cfgAdvPort()
	if adv == nil || pid == "" {
		m.setNotice("Select a model or provider first", kit.ToneWarning, ctx)
		return nil
	}
	m.cfgOverlay.loading = true
	m.setNotice("Syncing limits & metadata for "+pid+"…", kit.ToneInfo, ctx)
	return func(c context.Context) uirt.Msg {
		res, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), appport.FetchModelsRequest{
			ProviderID:           pid,
			ForceRefreshMetadata: true,
		})
		return agentCfgRemoteModelsMsg{res: res, err: err, syncBatch: true}
	}
}

func (m *Model) buildDraftProviderRequest(res kit.FormResult) (appport.ProviderUpsertRequest, error) {
	timeoutSec := 0
	if rawTO := strings.TrimSpace(res.Values["timeout"]); rawTO != "" {
		n, err := strconv.Atoi(rawTO)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Timeout must be a non-negative integer")
		}
		timeoutSec = n
	}
	hdrs, err := parseHeaderPairs(res.Values["headers"])
	if err != nil {
		return appport.ProviderUpsertRequest{}, err
	}
	ctxWin := 0
	if rawCtx := strings.TrimSpace(res.Values["ctx_win"]); rawCtx != "" {
		n, err := strconv.Atoi(rawCtx)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Context Window must be a non-negative integer")
		}
		ctxWin = n
	}
	maxIn := 0
	if rawIn := strings.TrimSpace(res.Values["max_in"]); rawIn != "" {
		n, err := strconv.Atoi(rawIn)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Input Tokens must be a non-negative integer")
		}
		maxIn = n
	}
	if ctxWin > 0 && maxIn > ctxWin {
		return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Input Tokens (%d) cannot exceed Context Window (%d)", maxIn, ctxWin)
	}
	maxOut := 0
	if rawOut := strings.TrimSpace(res.Values["max_out"]); rawOut != "" {
		n, err := strconv.Atoi(rawOut)
		if err != nil || n < 0 {
			return appport.ProviderUpsertRequest{}, fmt.Errorf("Default Max Output Tokens must be a non-negative integer")
		}
		maxOut = n
	}
	return appport.ProviderUpsertRequest{
		ID:                strings.TrimSpace(res.Values["id"]),
		Name:              strings.TrimSpace(res.Values["name"]),
		Kind:              strings.TrimSpace(res.Values["kind"]),
		BaseURL:           strings.TrimSpace(res.Values["base_url"]),
		APIKeyEnv:         strings.TrimSpace(res.Values["api_key_env"]),
		APIKey:            strings.TrimSpace(res.Values["api_key"]),
		TimeoutSec:        timeoutSec,
		Headers:           hdrs,
		HeadersSet:        true,
		ContextWindow:     ctxWin,
		MaxInputTokens:    maxIn,
		MaxOutputTokens:   maxOut,
		AllowInsecureHTTP: res.Bools["insecure"],
		Disabled:          res.Bools["disabled"],
	}, nil
}

func (m *Model) finishAgentCfgForm(res kit.FormResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled {
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		m.cfgOverlay.draftModels = nil
		return nil
	}
	fm := m.cfgOverlay.form
	kind := m.cfgOverlay.formKind

	if res.ActionID != "" {
		adv := m.cfgAdvPort()
		if adv == nil {
			if fm != nil {
				fm.SetStatus("Advanced agent config unavailable", kit.ToneWarning)
			}
			return nil
		}
		switch kind {
		case agentCfgFormProvider:
			draft, err := m.buildDraftProviderRequest(res)
			if err != nil {
				if fm != nil {
					fm.Error = err.Error()
				}
				return nil
			}
			if strings.TrimSpace(draft.BaseURL) == "" {
				if fm != nil {
					fm.Error = "Base URL is required before testing or fetching /models"
				}
				return nil
			}
			if fm != nil {
				fm.Error = ""
				if res.ActionID == "test" {
					fm.SetStatus("Testing connection…", kit.ToneInfo)
				} else {
					fm.SetStatus("Fetching /models…", kit.ToneInfo)
				}
			}
			draftCopy := draft
			testOnly := res.ActionID == "test"
			m.cfgOverlay.loading = true
			return func(c context.Context) uirt.Msg {
				out, err := adv.FetchProviderModelsWithOptions(ensureCtx(c), appport.FetchModelsRequest{
					ProviderID: draftCopy.ID,
					Draft:      &draftCopy,
				})
				return agentCfgRemoteModelsMsg{
					res:          out,
					err:          err,
					testOnly:     testOnly,
					forFormDraft: true,
					draftReq:     &draftCopy,
				}
			}
		case agentCfgFormModel:
			if res.ActionID == "autodetect" {
				pid := strings.TrimSpace(res.Values["provider"])
				mid := strings.TrimSpace(res.Values["id"])
				if mid == "" {
					if fm != nil {
						fm.Error = "Enter a Model ID first"
					}
					return nil
				}
				if fm != nil {
					fm.Error = ""
					fm.SetStatus("Detecting limits for "+mid+"…", kit.ToneInfo)
				}
				m.cfgOverlay.loading = true
				return func(c context.Context) uirt.Msg {
					meta, err := adv.LookupModelMetadata(ensureCtx(c), appport.ModelMetadataLookupRequest{
						ProviderID: pid,
						ModelID:    mid,
					})
					return agentCfgModelMetaMsg{modelID: mid, meta: meta, err: err}
				}
			}
		}
		return nil
	}

	if !res.Submitted {
		return nil
	}
	switch kind {
	case agentCfgFormProvider:
		draft, err := m.buildDraftProviderRequest(res)
		if err != nil {
			if fm != nil {
				fm.Error = err.Error()
			}
			return nil
		}
		var mids []string
		for _, part := range strings.Split(res.Values["models"], ",") {
			if p := strings.TrimSpace(part); p != "" {
				mids = append(mids, p)
			}
		}
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		pid := draft.ID
		isNew := true
		for _, existing := range m.cfgOverlay.snap.Providers {
			if strings.EqualFold(existing.ID, pid) {
				isNew = false
				break
			}
		}
		// Keep rich fetched metadata for any selected IDs still present in the models field.
		draftByID := make(map[string]appport.RemoteModelInfo, len(m.cfgOverlay.draftModels))
		for _, dm := range m.cfgOverlay.draftModels {
			draftByID[strings.ToLower(strings.TrimSpace(dm.ID))] = dm
		}
		var richModels []appport.RemoteModelInfo
		var plainIDs []string
		for _, mid := range mids {
			if dm, ok := draftByID[strings.ToLower(mid)]; ok {
				richModels = append(richModels, dm)
			} else {
				plainIDs = append(plainIDs, mid)
			}
		}
		if isNew && len(mids) == 0 {
			m.cfgOverlay.pendingPostProv = pid
		}
		draft.ModelIDs = plainIDs
		draft.Models = richModels
		draft.RefreshExistingModels = len(richModels) > 0
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		m.cfgOverlay.draftModels = nil
		return m.upsertAgentProviderCmd("provider", draft)
	case agentCfgFormModel:
		ctxW := 0
		if ctxRaw := strings.TrimSpace(res.Values["ctx"]); ctxRaw != "" {
			n, err := strconv.Atoi(ctxRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Context Window must be a non-negative integer"
				}
				return nil
			}
			ctxW = n
		}
		maxIn := 0
		if inRaw := strings.TrimSpace(res.Values["max_in"]); inRaw != "" {
			n, err := strconv.Atoi(inRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Max Input Tokens must be a non-negative integer"
				}
				return nil
			}
			maxIn = n
		}
		if ctxW > 0 && maxIn > ctxW {
			if fm != nil {
				fm.Error = fmt.Sprintf("Max Input Tokens (%d) cannot exceed Context Window (%d)", maxIn, ctxW)
			}
			return nil
		}
		maxOut := 0
		if outRaw := strings.TrimSpace(res.Values["out"]); outRaw != "" {
			n, err := strconv.Atoi(outRaw)
			if err != nil || n < 0 {
				if fm != nil {
					fm.Error = "Max Output Tokens must be a non-negative integer"
				}
				return nil
			}
			maxOut = n
		}
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("model", appport.EcosystemMutationRequest{
			Op:              "upsert_model",
			Key:             strings.TrimSpace(res.Values["provider"]),
			Value:           strings.TrimSpace(res.Values["id"]),
			Secondary:       strings.TrimSpace(res.Values["name"]),
			Tertiary:        strings.TrimSpace(res.Values["think"]),
			ContextWindow:   ctxW,
			MaxInputTokens:  maxIn,
			MaxOutputTokens: maxOut,
			LimitsSet:       true,
			BoolVal:         res.Bools["disabled"],
		})
	case agentCfgFormAPIKey:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.upsertAgentProviderCmd("API key", appport.ProviderUpsertRequest{
			ID:        m.cfgOverlay.formProv,
			APIKey:    strings.TrimSpace(res.Values["api_key"]),
			MergeOnly: true,
		})
	case agentCfgFormMCP:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		envPairs, err := parseHeaderPairs(res.Values["env"])
		if err != nil {
			if fm != nil {
				fm.Error = "Env vars: " + err.Error()
			}
			return nil
		}
		hdrPairs, err := parseHeaderPairs(res.Values["headers"])
		if err != nil {
			if fm != nil {
				fm.Error = "Headers: " + err.Error()
			}
			return nil
		}
		toSec := 0
		if rawTO := strings.TrimSpace(res.Values["timeout"]); rawTO != "" {
			n, err := strconv.Atoi(rawTO)
			if err != nil || n < 0 || n > 300 {
				if fm != nil {
					fm.Error = "Timeout must be 0..300 seconds"
				}
				return nil
			}
			toSec = n
		}
		tr := strings.TrimSpace(res.Values["transport"])
		rawTarget := strings.TrimSpace(res.Values["target"])
		cmdOrURL := rawTarget
		var args []string
		if tr != "http" {
			if parts := textutil.ParseShellArgs(rawTarget); len(parts) > 0 {
				cmdOrURL = parts[0]
				args = parts[1:]
			}
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{
			Op:         "upsert_mcp",
			Key:        strings.TrimSpace(res.Values["id"]),
			Secondary:  tr,
			Value:      cmdOrURL,
			Args:       args,
			Env:        envPairs,
			EnvSet:     true,
			Headers:    hdrPairs,
			HeadersSet: true,
			IntVal:     toSec,
		})
	case agentCfgFormSafetyVal:
		return m.submitSafetyValueForm(res, ctx)
	case agentCfgFormSkillDir:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("skills dir", appport.EcosystemMutationRequest{
			Op:    "add_skills_dir",
			Value: strings.TrimSpace(res.Values["dir"]),
		})
	case agentCfgFormWebProvider:
		if m.cfgAdvPort() == nil {
			m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
			return nil
		}
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return m.mutateAgentEcoCmd("web provider", appport.EcosystemMutationRequest{
			Op:    "set_web",
			Key:   "search_provider",
			Value: strings.TrimSpace(res.Values["provider"]),
		})
	}
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	return nil
}

func parseHeaderPairs(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]string{}, nil
	}
	sep := ","
	if strings.Contains(raw, "\n") {
		sep = "\n"
	} else if strings.Contains(raw, ";") {
		sep = ";"
	}
	out := map[string]string{}
	for _, part := range strings.Split(raw, sep) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("headers must be Key=Value pairs")
		}
		out[k] = strings.TrimSpace(v)
	}
	return out, nil
}

func (m *Model) upsertAgentProviderCmd(label string, req appport.ProviderUpsertRequest) uirt.Cmd {
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	return func(ctx context.Context) uirt.Msg {
		snap, err := adv.UpsertProvider(ensureCtx(ctx), req)
		return agentCfgMutatedMsg{op: label, snap: snap, err: err}
	}
}

func (m *Model) deleteAgentProviderCmd(pid string) uirt.Cmd {
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	return func(ctx context.Context) uirt.Msg {
		snap, err := adv.DeleteProvider(ensureCtx(ctx), pid)
		return agentCfgMutatedMsg{op: "deleted provider " + pid, snap: snap, err: err}
	}
}

func (m *Model) mutateAgentEcoCmd(label string, req appport.EcosystemMutationRequest) uirt.Cmd {
	adv := m.cfgAdvPort()
	if adv == nil {
		return nil
	}
	return func(ctx context.Context) uirt.Msg {
		eco, err := adv.MutateEcosystem(ensureCtx(ctx), req)
		return agentCfgEcoLoadedMsg{op: label, eco: eco, err: err}
	}
}

func (m *Model) updateAgentConfigFieldCmd(label string, req appport.ConfigUpdateRequest) uirt.Cmd {
	if m.config == nil {
		return nil
	}
	port := m.config
	return func(ctx context.Context) uirt.Msg {
		snap, err := port.UpdateConfig(ensureCtx(ctx), req)
		return agentCfgMutatedMsg{op: label, snap: snap, err: err}
	}
}

func (m *Model) selectModelAndPersistCmd(providerID, modelID string) uirt.Cmd {
	m.recordModelMRU(providerID, modelID)
	var cmds []uirt.Cmd
	cmds = append(cmds, m.setModelCmd(providerID, modelID))
	if m.config != nil {
		pid, mid := providerID, modelID
		cmds = append(cmds, m.updateAgentConfigFieldCmd("default model", appport.ConfigUpdateRequest{
			DefaultProvider: &pid,
			DefaultModel:    &mid,
			Persist:         true,
		}))
	}
	return uirt.Batch(cmds...)
}

func cycleOption(opts []string, cur string) string {
	for i, o := range opts {
		if strings.EqualFold(o, cur) {
			return opts[(i+1)%len(opts)]
		}
	}
	return opts[0]
}
