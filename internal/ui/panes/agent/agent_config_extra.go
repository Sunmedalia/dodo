package agent

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/textutil"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type agentCfgMCPStatusMsg struct {
	servers []appport.MCPServerStatusInfo
	err     error
}

func (m *Model) fetchAgentCfgMCPStatusCmd() uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		servers, err := adv.MCPStatus(ensureCtx(ctx), target)
		return agentCfgMCPStatusMsg{servers: servers, err: err}
	}
}

func agentCfgSafetyExtraRows(e appport.EcosystemSnapshot) []agentCfgRow {
	fmtIntZero := func(v int, autoLabel string) string {
		if v <= 0 {
			return autoLabel
		}
		return strconv.Itoa(v)
	}
	compactVal := "0.80"
	if e.CompactionThreshold > 0 {
		compactVal = strconv.FormatFloat(e.CompactionThreshold, 'f', 2, 64)
	}
	maxCostVal := "(no limit)"
	if e.MaxCostUSDPerTurn > 0 {
		maxCostVal = "$" + strconv.FormatFloat(e.MaxCostUSDPerTurn, 'f', 2, 64)
	}
	return []agentCfgRow{
		{id: "saf:enabled", label: "Native Agent Enabled", description: "Enable built-in native coding agent (nativeAgent.enabled)", value: boolOnOff(e.NativeAgentEnabled), tone: boolTone(e.NativeAgentEnabled), boolVal: e.NativeAgentEnabled, editable: true},
		{id: "saf:timestamps", label: "Show Message Timestamps", description: "Display HH:MM timestamps on transcript headers", value: boolOnOff(e.ShowTimestamps), tone: boolTone(e.ShowTimestamps), boolVal: e.ShowTimestamps, editable: true},
		{id: "saf:compact_thresh", label: "Compaction Threshold", description: "Context fraction triggering auto-compaction (0.40–0.95 or 40–95%)", value: compactVal, tone: kit.ToneNeutral, editable: true},
		{id: "saf:web_to", label: "Web Request Timeout", description: "Timeout seconds for outbound web fetch/search (0 = default)", value: fmtIntZero(e.WebTimeoutSec, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:web_max", label: "Web Search Max Results", description: "Maximum search results returned (0–10)", value: fmtIntZero(e.WebMaxResults, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:ctx_win", label: "Context Window Override", description: "Global token limit override (0 = model default)", value: fmtIntZero(e.ContextWindowOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_in", label: "Max Input Tokens Override", description: "Global max input token cap (0 = match context window)", value: fmtIntZero(e.MaxInputTokensOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_out", label: "Max Output Tokens Override", description: "Global max completion tokens (0 = model default)", value: fmtIntZero(e.MaxOutputTokensOverride, "(model default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_steps", label: "Max Steps Per Turn", description: "Tool-call step cap per turn (0 = unlimited, max 10000)", value: fmtIntZero(e.MaxStepsPerTurn, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:max_cost", label: "Max Cost USD Per Turn", description: "Per-turn budget guard in USD (0 = unlimited)", value: maxCostVal, tone: kit.ToneNeutral, editable: true},
		{id: "saf:goal_max", label: "Goal Max Iterations", description: "Default max iterations for /goal runs (0 = default)", value: fmtIntZero(e.GoalMaxIterations, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:loop_max", label: "Loop Default Max Iters", description: "Default max iterations for continuous /loop (0 = default)", value: fmtIntZero(e.LoopDefaultMaxIters, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:perm_to", label: "Permission Timeout Sec", description: "Auto-deny pending permission timeout (0 = default 600s)", value: fmtIntZero(e.PermissionTimeoutSec, "(default)"), tone: kit.ToneNeutral, editable: true},
		{id: "saf:subagent_model", label: "Subagent Model Override", description: "Provider/model ID used for spawned subagents (blank = active)", value: nonEmpty(e.SubagentModel, "(inherit active)"), tone: kit.ToneNeutral, editable: true},
	}
}

func (m *Model) activateAgentSafetyExtraRow(row agentCfgRow) uirt.Cmd {
	e := m.cfgOverlay.eco
	switch row.id {
	case "saf:enabled":
		return m.mutateAgentEcoCmd("native agent enabled", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "enabled", BoolVal: !row.boolVal})
	case "saf:timestamps":
		return m.mutateAgentEcoCmd("show timestamps", appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "show_timestamps", BoolVal: !row.boolVal})
	case "saf:compact_thresh":
		val := ""
		if e.CompactionThreshold > 0 {
			val = strconv.FormatFloat(e.CompactionThreshold, 'f', 2, 64)
		}
		m.openSafetyValueForm(row.id, "Compaction Threshold", "Fraction (0.40-0.95) or percent (40-95%, blank=default 80%)", val, "0.80")
	case "saf:web_to":
		m.openSafetyValueForm(row.id, "Web Request Timeout", "Timeout Seconds (0 - 60)", intToBlank(e.WebTimeoutSec), "15")
	case "saf:web_max":
		m.openSafetyValueForm(row.id, "Web Search Max Results", "Max Results (0 - 10)", intToBlank(e.WebMaxResults), "5")
	case "saf:ctx_win":
		m.openSafetyValueForm(row.id, "Context Window Override", "Tokens (0 or 8192 - 10000000)", intToBlank(e.ContextWindowOverride), "0")
	case "saf:max_in":
		m.openSafetyValueForm(row.id, "Max Input Tokens Override", "Tokens (0 or 8192 - 10000000)", intToBlank(e.MaxInputTokensOverride), "0")
	case "saf:max_out":
		m.openSafetyValueForm(row.id, "Max Output Tokens Override", "Tokens (0 or 256 - 1000000)", intToBlank(e.MaxOutputTokensOverride), "0")
	case "saf:max_steps":
		m.openSafetyValueForm(row.id, "Max Steps Per Turn", "Steps (0 = default)", intToBlank(e.MaxStepsPerTurn), "0")
	case "saf:max_cost":
		val := ""
		if e.MaxCostUSDPerTurn > 0 {
			val = strconv.FormatFloat(e.MaxCostUSDPerTurn, 'f', 2, 64)
		}
		m.openSafetyValueForm(row.id, "Max Cost USD Per Turn", "USD Budget (0 - 1000, 0 = none)", val, "0")
	case "saf:goal_max":
		m.openSafetyValueForm(row.id, "Goal Max Iterations", "Iterations (0 = default)", intToBlank(e.GoalMaxIterations), "0")
	case "saf:loop_max":
		m.openSafetyValueForm(row.id, "Loop Default Max Iterations", "Iterations (0 = default)", intToBlank(e.LoopDefaultMaxIters), "0")
	case "saf:perm_to":
		m.openSafetyValueForm(row.id, "Permission Timeout Seconds", "Seconds (0 = default 600s, or 30 - 3600)", intToBlank(e.PermissionTimeoutSec), "600")
	case "saf:subagent_model":
		m.openSafetyValueForm(row.id, "Subagent Model Override", "Provider/Model or Model ID (blank = active)", e.SubagentModel, "anthropic/claude-sonnet-4-6")
	}
	return nil
}

func intToBlank(v int) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(v)
}

func (m *Model) openSafetyValueForm(rowID, title, label, val, placeholder string) {
	fm := kit.NewFormModal("agent:cfg:safety:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "value", Label: label, Kind: kit.FieldText, Value: val, Placeholder: placeholder},
	}, rowID)
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormSafetyVal
	m.cfgOverlay.formMod = rowID
}

func (m *Model) submitSafetyValueForm(res kit.FormResult, ctx pane.Context) uirt.Cmd {
	if m.cfgAdvPort() == nil {
		m.setNotice("Advanced agent config unavailable", kit.ToneWarning, ctx)
		return nil
	}
	fm := m.cfgOverlay.form
	val := strings.TrimSpace(res.Values["value"])
	rowID := m.cfgOverlay.formMod
	setErr := func(msg string) uirt.Cmd {
		if fm != nil {
			fm.Error = msg
		}
		return nil
	}
	var op, key, reqVal, label string
	switch rowID {
	case "saf:compact_thresh":
		raw := strings.TrimSpace(strings.TrimSuffix(val, "%"))
		if raw == "" || raw == "0" {
			op, key, reqVal, label = "set_agent_pref", "compaction_threshold", "0", "compaction threshold"
		} else {
			f, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return setErr("Threshold must be 0.40..0.95 or 40..95% (blank resets to 80%)")
			}
			if f > 1 {
				f = f / 100.0
			}
			if f < 0.40 || f > 0.95 {
				return setErr("Threshold must be between 40% (0.40) and 95% (0.95)")
			}
			op, key, reqVal, label = "set_agent_pref", "compaction_threshold", strconv.FormatFloat(f, 'f', -1, 64), "compaction threshold"
		}
	case "saf:web_to":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > 60 {
			return setErr("Timeout must be 0..60 seconds")
		}
		op, key, reqVal, label = "set_web", "timeout_seconds", strconv.Itoa(n), "web timeout"
	case "saf:web_max":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > 10 {
			return setErr("Max results must be 0..10")
		}
		op, key, reqVal, label = "set_web", "max_results", strconv.Itoa(n), "web max results"
	case "saf:ctx_win":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || (n != 0 && (n < config.MinContextWindowTokens || n > config.MaxContextWindowTokens)) {
			return setErr("Context window must be 0 or 8192..10000000")
		}
		op, key, reqVal, label = "set_agent_pref", "context_window", strconv.Itoa(n), "context window override"
	case "saf:max_in":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || (n != 0 && (n < config.MinMaxInputTokens || n > config.MaxMaxInputTokens)) {
			return setErr("Max input tokens must be 0 or 8192..10000000")
		}
		op, key, reqVal, label = "set_agent_pref", "max_input_tokens", strconv.Itoa(n), "max input tokens override"
	case "saf:max_out":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || (n != 0 && (n < config.MinMaxOutputTokens || n > config.MaxMaxOutputTokens)) {
			return setErr("Max output tokens must be 0 or 256..1000000")
		}
		op, key, reqVal, label = "set_agent_pref", "max_output_tokens", strconv.Itoa(n), "max output tokens"
	case "saf:max_steps":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
			return setErr(fmt.Sprintf("Max steps must be 0..%d", config.MaxStepsPerTurnLimit))
		}
		op, key, reqVal, label = "set_agent_pref", "max_steps", strconv.Itoa(n), "max steps"
	case "saf:max_cost":
		if val == "" {
			val = "0"
		}
		f, err := strconv.ParseFloat(val, 64)
		if err != nil || f < 0 || f > 1000 {
			return setErr("Max cost must be 0..1000 USD")
		}
		op, key, reqVal, label = "set_agent_pref", "max_cost", strconv.FormatFloat(f, 'f', -1, 64), "max cost per turn"
	case "saf:goal_max":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return setErr("Goal max iterations must be >= 0")
		}
		op, key, reqVal, label = "set_agent_pref", "goal_max_iters", strconv.Itoa(n), "goal max iterations"
	case "saf:loop_max":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return setErr("Loop default max iterations must be >= 0")
		}
		op, key, reqVal, label = "set_agent_pref", "loop_max_iters", strconv.Itoa(n), "loop max iterations"
	case "saf:perm_to":
		if val == "" {
			val = "0"
		}
		n, err := strconv.Atoi(val)
		if err != nil || (n != 0 && (n < 30 || n > 3600)) {
			return setErr("Permission timeout must be 0 or 30..3600")
		}
		op, key, reqVal, label = "set_agent_pref", "permission_timeout", strconv.Itoa(n), "permission timeout"
	case "saf:subagent_model":
		op, key, reqVal, label = "set_agent_pref", "subagent_model", val, "subagent model"
	default:
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
		return nil
	}
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	return m.mutateAgentEcoCmd(label, appport.EcosystemMutationRequest{Op: op, Key: key, Value: reqVal})
}

func (m *Model) confirmDeleteAgentCfgSelected(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	if !row.deletable {
		return nil
	}
	var title, msg, detail string
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if row.providerID == "" {
			return nil
		}
		title = "Delete Provider"
		msg = fmt.Sprintf("Delete provider %q?", row.providerID)
		detail = "All configured models under this provider will also be removed."
	case agentCfgModels:
		if row.providerID == "" || row.modelID == "" {
			return nil
		}
		title = "Delete Model"
		msg = fmt.Sprintf("Delete model %s/%s?", row.providerID, row.modelID)
		detail = row.label
	case agentCfgAPIKeys:
		if row.providerID == "" {
			return nil
		}
		title = "Clear API Key"
		msg = fmt.Sprintf("Remove stored API key for %q?", row.providerID)
		detail = row.description
	case agentCfgMCP:
		if !strings.HasPrefix(row.id, "mcp:") {
			return nil
		}
		id := strings.TrimPrefix(row.id, "mcp:")
		title = "Delete MCP Server"
		msg = fmt.Sprintf("Delete MCP server %q?", id)
		detail = row.description
	case agentCfgSkills:
		if !strings.HasPrefix(row.id, "skill:dir:") {
			return nil
		}
		dir := strings.TrimPrefix(row.id, "skill:dir:")
		title = "Remove Skills Directory"
		msg = "Stop scanning extra skills directory?"
		detail = dir
	default:
		_ = ctx
		return nil
	}
	if m.cfgOverlay.confirm == nil {
		m.cfgOverlay.confirm = kit.NewConfirmModal("agent:cfg:confirm:"+m.paneUID, title, msg)
	}
	m.cfgOverlay.confirmKind = "delete"
	m.cfgOverlay.confirmTab = m.cfgOverlay.tab
	m.cfgOverlay.confirmProvID = row.providerID
	m.cfgOverlay.confirmModID = row.modelID
	m.cfgOverlay.confirmRowID = row.id
	m.cfgOverlay.confirm.Open(title, msg, []string{detail}, nil,
		kit.ConfirmOption{ID: "confirm", Key: "y", Label: "Delete", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	return nil
}

func (m *Model) openPostProviderModelPrompt(pid string) {
	if m.cfgOverlay.confirm == nil {
		m.cfgOverlay.confirm = kit.NewConfirmModal("agent:cfg:confirm:"+m.paneUID, "Add Model?", "")
	}
	m.cfgOverlay.confirmKind = "post_provider"
	m.cfgOverlay.confirmProvID = pid
	m.cfgOverlay.confirmModID = ""
	m.cfgOverlay.confirmRowID = ""
	m.cfgOverlay.confirm.Open(
		"Provider Added · "+pid,
		fmt.Sprintf("Provider %q has no models configured yet. Add one now?", pid),
		[]string{"Choose Add Model to define a custom model ID, or Fetch /models to discover remote models."},
		pid,
		kit.ConfirmOption{ID: "add_model", Key: "a", Label: "Add Model", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "fetch_models", Key: "f", Label: "Fetch /models", Tone: kit.ToneInfo},
		kit.ConfirmOption{ID: "later", Key: "n", Label: "Later", Tone: kit.ToneNeutral},
	)
}

func (m *Model) handleAgentCfgConfirmResult(res kit.ConfirmResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled {
		m.cfgOverlay.confirm = nil
		m.cfgOverlay.confirmKind = ""
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	kind := m.cfgOverlay.confirmKind
	tab := m.cfgOverlay.confirmTab
	pid := m.cfgOverlay.confirmProvID
	mid := m.cfgOverlay.confirmModID
	rowID := m.cfgOverlay.confirmRowID
	m.cfgOverlay.confirm = nil
	m.cfgOverlay.confirmKind = ""

	if kind == "post_provider" {
		switch res.OptionID {
		case "add_model":
			m.cfgOverlay.tab = agentCfgModels
			m.rebuildAgentCfgRows()
			m.openModelForm(&appport.ModelSummary{ProviderID: pid})
		case "fetch_models":
			return m.fetchAgentCfgRemoteModelsForProvider(pid, false, ctx)
		}
		return nil
	}
	if kind != "delete" || res.OptionID != "confirm" {
		return nil
	}
	switch tab {
	case agentCfgProviders:
		if pid != "" {
			return m.deleteAgentProviderCmd(pid)
		}
	case agentCfgModels:
		if pid != "" && mid != "" {
			return m.mutateAgentEcoCmd("model", appport.EcosystemMutationRequest{Op: "delete_model", Key: pid, Value: mid})
		}
	case agentCfgAPIKeys:
		if pid != "" {
			return m.upsertAgentProviderCmd("API key cleared", appport.ProviderUpsertRequest{ID: pid, ClearAPIKey: true, MergeOnly: true})
		}
	case agentCfgMCP:
		if strings.HasPrefix(rowID, "mcp:") {
			return m.mutateAgentEcoCmd("MCP server", appport.EcosystemMutationRequest{Op: "delete_mcp", Key: strings.TrimPrefix(rowID, "mcp:")})
		}
	case agentCfgSkills:
		if strings.HasPrefix(rowID, "skill:dir:") {
			return m.mutateAgentEcoCmd("skills dir", appport.EcosystemMutationRequest{Op: "remove_skills_dir", Value: strings.TrimPrefix(rowID, "skill:dir:")})
		}
	}
	return nil
}

func (m *Model) filteredRemoteModels(rp *remoteModelPickerState) []appport.RemoteModelInfo {
	if rp == nil {
		return nil
	}
	query := ""
	if rp.filter != nil {
		query = strings.TrimSpace(rp.filter.Value())
	}
	var out []appport.RemoteModelInfo
	for _, mod := range rp.models {
		if rp.onlyNew && rp.existing != nil && rp.existing[strings.ToLower(mod.ID)] {
			continue
		}
		if query != "" {
			if _, _, matched := kit.FuzzyMatch(query, mod.ID+" "+mod.Name, false); !matched {
				continue
			}
		}
		out = append(out, mod)
	}
	return out
}

func newRemoteModelFilterInput() *inputbuf.TextInput {
	return &inputbuf.TextInput{}
}

func formatKeyValuePairs(kv map[string]string) string {
	if len(kv) == 0 {
		return ""
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+kv[k])
	}
	return strings.Join(parts, "; ")
}

func formatKeyValueLines(kv map[string]string) string {
	if len(kv) == 0 {
		return ""
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+kv[k])
	}
	return strings.Join(parts, "\n")
}

func (m *Model) resetSelectedAgentSafetyRow(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	resetKeyMap := map[string]string{
		"saf:mode":           "default_mode",
		"saf:effort":         "reasoning_effort",
		"saf:enabled":        "enabled",
		"saf:sandbox":        "sandbox",
		"saf:req_perm":       "require_cmd_permission",
		"saf:sensitive":      "sensitive_file_policy",
		"saf:web_en":         "web_enabled",
		"saf:web_perm":       "web_require_permission",
		"saf:web_prov":       "web_search_provider",
		"saf:web_to":         "web_timeout_seconds",
		"saf:web_max":        "web_max_results",
		"saf:compact":        "auto_compact",
		"saf:bg_compact":     "background_compaction",
		"saf:compact_thresh": "compaction_threshold",
		"saf:verify":         "auto_verify",
		"saf:repomap":        "enable_repo_map",
		"saf:think_ui":       "thinking_display",
		"saf:tool_args":      "show_tool_args",
		"saf:timestamps":     "show_timestamps",
		"saf:tok_spd":        "show_token_speed",
		"saf:ctx_win":        "context_window",
		"saf:max_in":         "max_input_tokens",
		"saf:max_out":        "max_output_tokens",
		"saf:max_steps":      "max_steps",
		"saf:max_cost":       "max_cost",
		"saf:goal_max":       "goal_max_iters",
		"saf:loop_max":       "loop_max_iters",
		"saf:perm_to":        "permission_timeout",
		"saf:subagent_model": "subagent_model",
	}
	key, ok := resetKeyMap[row.id]
	if !ok {
		m.setNotice("This entry cannot be reset individually", kit.ToneInfo, ctx)
		return nil
	}
	return m.mutateAgentEcoCmd("reset "+row.label, appport.EcosystemMutationRequest{
		Op:  "reset_agent_pref",
		Key: key,
	})
}

func (m *Model) openSelectedMCPSecretsModal(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	if !strings.HasPrefix(row.id, "mcp:") || row.id == "mcp:empty" {
		m.setNotice("Select an MCP server first", kit.ToneInfo, ctx)
		return nil
	}
	id := strings.TrimPrefix(row.id, "mcp:")
	for _, srv := range m.cfgOverlay.eco.MCPServers {
		if srv.ID == id {
			m.openMCPSecretsModalFor(srv)
			return nil
		}
	}
	return nil
}

func (m *Model) openMCPSecretsModalFor(srv appport.EcosystemMCPInfo) {
	md := kit.NewModal("agent:mcp-secrets:"+m.paneUID, "Bound MCP Secrets · "+srv.ID)
	md.WidthPct = 70
	md.HeightPct = 66
	md.MinWidth = 48
	md.MaxWidth = 92
	md.MinHeight = 10
	md.MaxHeight = 26
	md.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Enter", Label: "Select"},
		{Key: "d", Label: "Delete Key"},
		{Key: "Esc", Label: "Back"},
	}
	st := &mcpSecretsModalState{
		serverID: srv.ID,
		source:   nonEmpty(srv.Source, "global"),
		target:   srv.TargetIdentity,
		rebind:   srv.SecretRebindRequired,
		modal:    md,
	}
	m.cfgOverlay.mcpSecrets = st
	m.populateMCPSecretsRows(st, srv)
}

func (m *Model) refreshMCPSecretsModal() {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return
	}
	for _, srv := range m.cfgOverlay.eco.MCPServers {
		if srv.ID == st.serverID {
			st.source = nonEmpty(srv.Source, "global")
			st.target = srv.TargetIdentity
			st.rebind = srv.SecretRebindRequired
			m.populateMCPSecretsRows(st, srv)
			return
		}
	}
}

func (m *Model) populateMCPSecretsRows(st *mcpSecretsModalState, srv appport.EcosystemMCPInfo) {
	var rows []mcpSecretRow
	if srv.SecretRebindRequired {
		rows = append(rows, mcpSecretRow{
			id:     "rebind",
			label:  "↻ Rebind Existing Secrets to Current Target",
			detail: "Target or source changed; re-bind stored credentials to " + nonEmpty(srv.TargetIdentity, "current target"),
			badge:  "Rebind",
			tone:   kit.ToneWarning,
		})
	}
	for _, k := range srv.BoundSecretKeys {
		rows = append(rows, mcpSecretRow{
			id:     "key:" + k,
			label:  k,
			detail: "Referenced as ${secret:" + k + "} (0600 store · Enter edit · d delete)",
			badge:  "••••",
			tone:   kit.ToneSuccess,
			key:    k,
		})
	}
	rows = append(rows, mcpSecretRow{
		id:     "add",
		label:  "+ Add Bound Secret…",
		detail: "Store KEY/VALUE bound to " + nonEmpty(srv.Source, "global") + " target (${secret:KEY})",
		badge:  "Add",
		tone:   kit.ToneAccent,
	})
	if len(srv.BoundSecretKeys) > 0 || srv.SecretRebindRequired {
		rows = append(rows, mcpSecretRow{
			id:     "clear",
			label:  "× Clear All Bound Secrets",
			detail: "Delete all stored credentials bound to " + srv.ID,
			badge:  "Clear",
			tone:   kit.ToneError,
		})
	}
	st.rows = rows
	if st.selected >= len(rows) {
		st.selected = max(0, len(rows)-1)
	}
	if st.selected < 0 {
		st.selected = 0
	}
}

func (m *Model) openMCPSecretForm(serverID, source, existingKey string) {
	title := "Add Bound MCP Secret · " + serverID
	keyPlaceholder := "e.g. GITHUB_TOKEN or Authorization"
	valPlaceholder := "Secret value (0600 store)"
	valRequired := true
	if existingKey != "" {
		title = fmt.Sprintf("Edit MCP Secret · %s:%s", serverID, existingKey)
		valPlaceholder = "New secret value (leave blank to remove key)"
		valRequired = false
	}
	fm := kit.NewFormModal("agent:cfg:mcpsec:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "key", Label: "Secret Key (${secret:KEY})", Kind: kit.FieldText, Required: true, Value: existingKey, Placeholder: keyPlaceholder},
		{ID: "value", Label: "Secret Value (Ctrl+T reveal)", Kind: kit.FieldText, Secret: true, Required: valRequired, Placeholder: valPlaceholder},
	}, nil)
	if existingKey != "" {
		fm.FocusIdx = 1
	}
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormMCPSecret
	m.cfgOverlay.formProv = serverID
	m.cfgOverlay.formMod = source
}

func (m *Model) handleMCPSecretsKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape", "q", "backspace":
		m.cfgOverlay.mcpSecrets = nil
		return nil
	case "j", "down":
		if st.selected+1 < len(st.rows) {
			st.selected++
		}
		return nil
	case "k", "up":
		if st.selected > 0 {
			st.selected--
		}
		return nil
	case "a":
		m.openMCPSecretForm(st.serverID, st.source, "")
		return nil
	case "d", "delete":
		if st.selected >= 0 && st.selected < len(st.rows) && st.rows[st.selected].key != "" {
			return m.mutateAgentEcoCmd("MCP secret", appport.EcosystemMutationRequest{
				Op:        "delete_mcp_secret",
				Key:       st.serverID,
				Secondary: st.rows[st.selected].key,
				Tertiary:  st.source,
			})
		}
		return nil
	case "enter", "space":
		return m.activateMCPSecretRow(st, ctx)
	}
	return nil
}

func (m *Model) activateMCPSecretRow(st *mcpSecretsModalState, ctx pane.Context) uirt.Cmd {
	if st == nil || st.selected < 0 || st.selected >= len(st.rows) {
		return nil
	}
	row := st.rows[st.selected]
	_ = ctx
	switch {
	case row.id == "rebind":
		return m.mutateAgentEcoCmd("rebound MCP secrets", appport.EcosystemMutationRequest{
			Op:       "rebind_mcp_secrets",
			Key:      st.serverID,
			Tertiary: st.source,
		})
	case row.id == "add":
		m.openMCPSecretForm(st.serverID, st.source, "")
		return nil
	case row.id == "clear":
		return m.mutateAgentEcoCmd("cleared MCP secrets", appport.EcosystemMutationRequest{
			Op:       "clear_mcp_secrets",
			Key:      st.serverID,
			Tertiary: st.source,
		})
	case row.key != "":
		m.openMCPSecretForm(st.serverID, st.source, row.key)
		return nil
	}
	return nil
}

func (m *Model) handleMCPSecretsMouse(ev *tcell.EventMouse, primaryPressed bool, ctx pane.Context) uirt.Cmd {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		if st.selected > 0 {
			st.selected--
		}
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		if st.selected+1 < len(st.rows) {
			st.selected++
		}
		return nil
	}
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	x, y := ev.Position()
	if target, ok := m.lastHits.Hit(x, y); ok {
		if d, ok := target.Data.(mcpSecretRowHit); ok && d.index >= 0 && d.index < len(st.rows) {
			st.selected = d.index
			return m.activateMCPSecretRow(st, ctx)
		}
	}
	if st.modal != nil && st.modal.HandleMouse(ev, m.lastHits) {
		m.cfgOverlay.mcpSecrets = nil
	}
	return nil
}

func (m *Model) openMCPDetailModal(srv appport.EcosystemMCPInfo) {
	md := kit.NewModal("agent:mcp-detail:"+m.paneUID, "MCP Server (Read-Only) · "+srv.ID)
	md.WidthPct = 72
	md.HeightPct = 66
	md.MinWidth = 48
	md.MaxWidth = 94
	md.MinHeight = 10
	md.MaxHeight = 26
	md.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "b", Label: "Bound Secrets"},
		{Key: "Esc", Label: "Back"},
	}
	tr := nonEmpty(srv.Transport, "stdio")
	trustStr := "trusted"
	if !srv.Trusted {
		trustStr = "UNTRUSTED (trust workspace in Settings to enable)"
	}
	lines := []string{
		fmt.Sprintf("Source:    %s · Transport: %s · Timeout: %ds", nonEmpty(srv.Source, "project"), tr, srv.TimeoutSec),
		fmt.Sprintf("Status:    %s · %s", boolOnOff(!srv.Disabled), trustStr),
	}
	if tr == "http" {
		lines = append(lines, "Endpoint:  "+nonEmpty(srv.URL, "(unset)"))
	} else {
		lines = append(lines, "Command:   "+nonEmpty(textutil.FormatShellCommand(srv.Command, srv.Args), "(unset)"))
	}
	if srv.TargetIdentity != "" {
		lines = append(lines, "Target ID: "+srv.TargetIdentity)
	}
	if srv.SecretRebindRequired {
		lines = append(lines, "Secrets:   ! rebind required (press 'b' to manage bound secrets)")
	} else if len(srv.BoundSecretKeys) > 0 {
		lines = append(lines, "Secrets:   "+strings.Join(srv.BoundSecretKeys, ", ")+" (0600 bound)")
	} else {
		lines = append(lines, "Secrets:   none (press 'b' to bind secrets)")
	}
	if len(srv.Env) > 0 {
		lines = append(lines, "", "Env:")
		for _, ln := range strings.Split(formatKeyValueLines(srv.Env), "\n") {
			lines = append(lines, "  "+ln)
		}
	}
	if len(srv.Headers) > 0 {
		lines = append(lines, "", "Headers:")
		for _, ln := range strings.Split(formatKeyValueLines(srv.Headers), "\n") {
			lines = append(lines, "  "+ln)
		}
	}
	if live, ok := m.cfgOverlay.mcpLive[srv.ID]; ok {
		liveLine := fmt.Sprintf("Runtime:   %s (%d tools)", nonEmpty(live.Status, "unknown"), live.ToolCount)
		if live.Error != "" {
			liveLine += " · " + live.Error
		}
		lines = append(lines, "", liveLine)
	}
	lines = append(lines, "", "Defined in "+nonEmpty(srv.Source, "project")+" config. Press 'a' in MCP tab to add a global override.")
	m.cfgOverlay.mcpDetail = &mcpDetailModalState{
		serverID: srv.ID,
		source:   nonEmpty(srv.Source, "project"),
		title:    "MCP Server (Read-Only) · " + srv.ID,
		lines:    lines,
		modal:    md,
	}
}

func (m *Model) handleMCPDetailKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape", "q", "enter", "backspace":
		m.cfgOverlay.mcpDetail = nil
		return nil
	case "j", "down":
		dt.scroll++
		return nil
	case "k", "up":
		if dt.scroll > 0 {
			dt.scroll--
		}
		return nil
	case "b":
		sid := dt.serverID
		m.cfgOverlay.mcpDetail = nil
		for _, srv := range m.cfgOverlay.eco.MCPServers {
			if srv.ID == sid {
				m.openMCPSecretsModalFor(srv)
				return nil
			}
		}
		return m.openSelectedMCPSecretsModal(ctx)
	}
	return nil
}

func (m *Model) handleMCPDetailMouse(ev *tcell.EventMouse, primaryPressed bool) uirt.Cmd {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil {
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 && dt.scroll > 0 {
		dt.scroll--
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		dt.scroll++
		return nil
	}
	if primaryPressed && dt.modal != nil && dt.modal.HandleMouse(ev, m.lastHits) {
		m.cfgOverlay.mcpDetail = nil
	}
	return nil
}
