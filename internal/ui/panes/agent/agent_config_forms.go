package agent

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/appport"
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
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape", "q":
		m.cfgOverlay.remote = nil
		return nil
	case "j", "down":
		if rp.selected+1 < len(rp.models) {
			rp.selected++
		}
	case "k", "up":
		if rp.selected > 0 {
			rp.selected--
		}
	case "space":
		if rp.selected >= 0 && rp.selected < len(rp.models) {
			id := rp.models[rp.selected].ID
			rp.checked[id] = !rp.checked[id]
		}
	case "a":
		allOn := true
		for _, mod := range rp.models {
			if !rp.checked[mod.ID] {
				allOn = false
				break
			}
		}
		for _, mod := range rp.models {
			rp.checked[mod.ID] = !allOn
		}
	case "enter":
		var ids []string
		for _, mod := range rp.models {
			if rp.checked[mod.ID] {
				ids = append(ids, mod.ID)
			}
		}
		pid := rp.providerID
		m.cfgOverlay.remote = nil
		if len(ids) == 0 {
			m.setNotice("No models selected", kit.ToneInfo, ctx)
			return nil
		}
		return m.upsertAgentProviderCmd("models", appport.ProviderUpsertRequest{
			ID:        pid,
			ModelIDs:  ids,
			MergeOnly: true,
		})
	}
	return nil
}

func (m *Model) openAgentCfgAddForm(ctx pane.Context) uirt.Cmd {
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		m.openProviderForm(nil)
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
				if m.cfgOverlay.eco.MCPServers[i].ID == id {
					m.openMCPForm(&m.cfgOverlay.eco.MCPServers[i])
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
	title := "Add LLM Provider"
	idVal, nameVal, kindVal, baseVal, envVal, timeoutVal, hdrVal := "", "", "openai-chat", "", "", "", ""
	insecure, disabled := false, false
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
		insecure = existing.AllowInsecureHTTP
		disabled = existing.Disabled
		if len(existing.Headers) > 0 {
			keys := make([]string, 0, len(existing.Headers))
			for k := range existing.Headers {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+existing.Headers[k])
			}
			hdrVal = strings.Join(parts, ", ")
		}
	}
	fm := kit.NewFormModal("agent:cfg:prov:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "id", Label: "Provider ID", Kind: kit.FieldText, Required: true, Value: idVal, Placeholder: "openai, anthropic, gemini"},
		{ID: "name", Label: "Display Name", Kind: kit.FieldText, Value: nameVal, Placeholder: "OpenAI"},
		{ID: "kind", Label: "API Protocol", Kind: kit.FieldSelect, Options: []string{"openai-chat", "openai-responses", "anthropic", "gemini"}, Value: kindVal},
		{ID: "base_url", Label: "Base URL (optional)", Kind: kit.FieldText, Value: baseVal, Placeholder: "https://api.openai.com/v1"},
		{ID: "api_key_env", Label: "API Key Env Var", Kind: kit.FieldText, Value: envVal, Placeholder: "OPENAI_API_KEY"},
		{ID: "api_key", Label: "API Key (Ctrl+T reveal, 0600 store)", Kind: kit.FieldText, Secret: true, Placeholder: "leave blank to keep existing"},
		{ID: "models", Label: "Add Model IDs (comma-separated)", Kind: kit.FieldText, Placeholder: "gpt-5, gpt-4o"},
		{ID: "timeout", Label: "Timeout Seconds (optional)", Kind: kit.FieldText, Value: timeoutVal, Placeholder: "180"},
		{ID: "headers", Label: "Custom Headers (K=V, comma-sep)", Kind: kit.FieldText, Value: hdrVal},
		{ID: "insecure", Label: "Allow Insecure HTTP (LAN)", Kind: kit.FieldToggle, BoolValue: insecure},
		{ID: "disabled", Label: "Disable Provider", Kind: kit.FieldToggle, BoolValue: disabled},
	}, nil)
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormProvider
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
	pid, mid, nameVal, ctxVal, outVal, thinkVal := provOpts[0], "", "", "", "", "auto"
	disabled := false
	if existing != nil {
		title = "Edit Model · " + existing.ModelID
		pid = existing.ProviderID
		mid = existing.ModelID
		nameVal = existing.Name
		if existing.ContextWindow > 0 {
			ctxVal = strconv.Itoa(existing.ContextWindow)
		}
		if existing.MaxOutputTokens > 0 {
			outVal = strconv.Itoa(existing.MaxOutputTokens)
		}
		thinkVal = nonEmpty(existing.ThinkingMode, "auto")
		disabled = existing.Disabled
	}
	fm := kit.NewFormModal("agent:cfg:mod:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "provider", Label: "Provider", Kind: kit.FieldSelect, Options: provOpts, Value: pid},
		{ID: "id", Label: "Model ID", Kind: kit.FieldText, Required: true, Value: mid, Placeholder: "gpt-5, claude-sonnet-4-6"},
		{ID: "name", Label: "Display Name", Kind: kit.FieldText, Value: nameVal},
		{ID: "ctx", Label: "Context Window (tokens)", Kind: kit.FieldText, Value: ctxVal, Placeholder: "200000"},
		{ID: "out", Label: "Max Output Tokens", Kind: kit.FieldText, Value: outVal, Placeholder: "16384"},
		{ID: "think", Label: "Supports Thinking", Kind: kit.FieldSelect, Options: []string{"auto", "on", "off"}, Value: thinkVal},
		{ID: "disabled", Label: "Disable Model", Kind: kit.FieldToggle, BoolValue: disabled},
	}, nil)
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormModel
	m.cfgOverlay.formProv = pid
	m.cfgOverlay.formMod = mid
}

func (m *Model) openMCPForm(existing *appport.EcosystemMCPInfo) {
	title := "Add MCP Server"
	idVal, trVal, val := "", "stdio", ""
	if existing != nil {
		title = "Edit MCP · " + existing.ID
		idVal = existing.ID
		trVal = nonEmpty(existing.Transport, "stdio")
		val = nonEmpty(existing.Command, existing.URL)
	}
	fm := kit.NewFormModal("agent:cfg:mcp:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "id", Label: "Server ID", Kind: kit.FieldText, Required: true, Value: idVal, Placeholder: "github, filesystem"},
		{ID: "transport", Label: "Transport", Kind: kit.FieldSelect, Options: []string{"stdio", "http"}, Value: trVal},
		{ID: "target", Label: "Command (stdio) or URL (http)", Kind: kit.FieldText, Required: true, Value: val, Placeholder: "npx -y @modelcontextprotocol/server-github"},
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
			return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{Op: "toggle_mcp", Key: strings.TrimPrefix(row.id, "mcp:")})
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
			{ID: "provider", Label: "Search Provider (blank = auto)", Kind: kit.FieldText, Value: val, Placeholder: "tavily, brave, duckduckgo"},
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
	}
	return nil
}

func (m *Model) deleteAgentCfgSelected(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	if !row.deletable {
		return nil
	}
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if row.providerID != "" {
			return m.deleteAgentProviderCmd(row.providerID)
		}
	case agentCfgModels:
		if row.providerID != "" && row.modelID != "" {
			return m.mutateAgentEcoCmd("model", appport.EcosystemMutationRequest{Op: "delete_model", Key: row.providerID, Value: row.modelID})
		}
	case agentCfgAPIKeys:
		if row.providerID != "" {
			return m.upsertAgentProviderCmd("API key cleared", appport.ProviderUpsertRequest{ID: row.providerID, ClearAPIKey: true, MergeOnly: true})
		}
	case agentCfgMCP:
		if strings.HasPrefix(row.id, "mcp:") {
			return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{Op: "delete_mcp", Key: strings.TrimPrefix(row.id, "mcp:")})
		}
	case agentCfgSkills:
		if strings.HasPrefix(row.id, "skill:dir:") {
			return m.mutateAgentEcoCmd("skills dir", appport.EcosystemMutationRequest{Op: "remove_skills_dir", Value: strings.TrimPrefix(row.id, "skill:dir:")})
		}
	}
	_ = ctx
	return nil
}

func (m *Model) fetchAgentCfgRemoteModels(ctx pane.Context) uirt.Cmd {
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
	adv := m.cfgAdvPort()
	if adv == nil || pid == "" {
		m.setNotice("Select a provider first", kit.ToneWarning, ctx)
		return nil
	}
	m.cfgOverlay.loading = true
	m.setNotice("Fetching /models for "+pid+"…", kit.ToneInfo, ctx)
	return func(c context.Context) uirt.Msg {
		res, err := adv.FetchProviderModels(ensureCtx(c), pid)
		return agentCfgRemoteModelsMsg{res: res, err: err}
	}
}

func (m *Model) finishAgentCfgForm(res kit.FormResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled {
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.cfgOverlay.formKind
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	switch kind {
	case agentCfgFormProvider:
		var mids []string
		for _, part := range strings.Split(res.Values["models"], ",") {
			if p := strings.TrimSpace(part); p != "" {
				mids = append(mids, p)
			}
		}
		timeoutSec, _ := strconv.Atoi(strings.TrimSpace(res.Values["timeout"]))
		hdrs := map[string]string{}
		if rawHdrs := strings.TrimSpace(res.Values["headers"]); rawHdrs != "" {
			for _, part := range strings.Split(rawHdrs, ",") {
				if k, v, ok := strings.Cut(part, "="); ok && strings.TrimSpace(k) != "" {
					hdrs[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
		}
		return m.upsertAgentProviderCmd("provider", appport.ProviderUpsertRequest{
			ID:                strings.TrimSpace(res.Values["id"]),
			Name:              strings.TrimSpace(res.Values["name"]),
			Kind:              strings.TrimSpace(res.Values["kind"]),
			BaseURL:           strings.TrimSpace(res.Values["base_url"]),
			APIKeyEnv:         strings.TrimSpace(res.Values["api_key_env"]),
			APIKey:            strings.TrimSpace(res.Values["api_key"]),
			ModelIDs:          mids,
			TimeoutSec:        timeoutSec,
			Headers:           hdrs,
			AllowInsecureHTTP: res.Bools["insecure"],
			Disabled:          res.Bools["disabled"],
		})
	case agentCfgFormModel:
		return m.mutateAgentEcoCmd("model", appport.EcosystemMutationRequest{
			Op:        "upsert_model",
			Key:       strings.TrimSpace(res.Values["provider"]),
			Value:     strings.TrimSpace(res.Values["id"]),
			Secondary: strings.TrimSpace(res.Values["name"]),
			Tertiary:  strings.TrimSpace(res.Values["ctx"]) + "," + strings.TrimSpace(res.Values["out"]) + "," + strings.TrimSpace(res.Values["think"]),
			BoolVal:   res.Bools["disabled"],
		})
	case agentCfgFormAPIKey:
		return m.upsertAgentProviderCmd("API key", appport.ProviderUpsertRequest{
			ID:        m.cfgOverlay.formProv,
			APIKey:    strings.TrimSpace(res.Values["api_key"]),
			MergeOnly: true,
		})
	case agentCfgFormMCP:
		tr := strings.TrimSpace(res.Values["transport"])
		rawTarget := strings.TrimSpace(res.Values["target"])
		cmdOrURL := rawTarget
		var args []string
		if tr != "http" {
			if parts := strings.Fields(rawTarget); len(parts) > 0 {
				cmdOrURL = parts[0]
				args = parts[1:]
			}
		}
		return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{
			Op:        "upsert_mcp",
			Key:       strings.TrimSpace(res.Values["id"]),
			Secondary: tr,
			Value:     cmdOrURL,
			Args:      args,
		})
	case agentCfgFormSkillDir:
		return m.mutateAgentEcoCmd("skills dir", appport.EcosystemMutationRequest{
			Op:    "add_skills_dir",
			Value: strings.TrimSpace(res.Values["dir"]),
		})
	case agentCfgFormWebProvider:
		return m.mutateAgentEcoCmd("web provider", appport.EcosystemMutationRequest{
			Op:    "set_web",
			Key:   "search_provider",
			Value: strings.TrimSpace(res.Values["provider"]),
		})
	}
	_ = ctx
	return nil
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
