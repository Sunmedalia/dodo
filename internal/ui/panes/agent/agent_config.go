package agent

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type agentCfgTab uint8

const (
	agentCfgProviders agentCfgTab = iota
	agentCfgModels
	agentCfgAPIKeys
	agentCfgMCP
	agentCfgSkills
	agentCfgSafety
)

var agentCfgTabs = []struct {
	tab   agentCfgTab
	label string
}{
	{agentCfgProviders, "Providers"},
	{agentCfgModels, "Models"},
	{agentCfgAPIKeys, "API Keys"},
	{agentCfgMCP, "MCP"},
	{agentCfgSkills, "Skills"},
	{agentCfgSafety, "Safety"},
}

type agentCfgFormKind uint8

const (
	agentCfgFormNone agentCfgFormKind = iota
	agentCfgFormProvider
	agentCfgFormModel
	agentCfgFormAPIKey
	agentCfgFormMCP
	agentCfgFormSkillDir
	agentCfgFormWebProvider
	agentCfgFormSafetyVal
)

type agentCfgRow struct {
	id          string
	label       string
	description string
	value       string
	badge       string
	tone        kit.BadgeTone
	boolVal     bool
	editable    bool
	deletable   bool
	providerID  string
	modelID     string
}

type agentCfgState struct {
	open              bool
	tab               agentCfgTab
	loading           bool
	waitRelease       bool
	snap              appport.ConfigSnapshot
	eco               appport.EcosystemSnapshot
	hasSnap           bool
	hasEco            bool
	rows              []agentCfgRow
	selected          int
	scroll            int
	modal             *kit.Modal
	presetPicker      *kit.FuzzyPicker
	form              *kit.FormModal
	formKind          agentCfgFormKind
	formProv          string
	formMod           string
	draftModels       []appport.RemoteModelInfo
	remote            *remoteModelPickerState
	confirm           *kit.ConfirmModal
	confirmKind       string
	confirmTab        agentCfgTab
	confirmProvID     string
	confirmModID      string
	confirmRowID      string
	pendingPostProv   string
	modelFilter       *inputbuf.TextInput
	modelFilterActive bool
	mcpLive           map[string]appport.MCPServerStatusInfo
}

type remoteModelPickerState struct {
	providerID   string
	models       []appport.RemoteModelInfo
	checked      map[string]bool
	existing     map[string]bool
	onlyNew      bool
	latencyMs    int64
	enrichedFrom string
	forFormDraft bool
	draftReq     *appport.ProviderUpsertRequest
	selected     int
	scroll       int
	modal        *kit.Modal
	filter       *inputbuf.TextInput
}

type agentCfgEcoLoadedMsg struct {
	op  string
	eco appport.EcosystemSnapshot
	err error
}

type agentCfgRemoteModelsMsg struct {
	res          appport.FetchModelsResult
	err          error
	testOnly     bool
	forFormDraft bool
	draftReq     *appport.ProviderUpsertRequest
	syncBatch    bool
}

type agentCfgModelMetaMsg struct {
	modelID string
	meta    appport.RemoteModelInfo
	err     error
}

type agentCfgMutatedMsg struct {
	op   string
	snap appport.ConfigSnapshot
	err  error
}

type agentCfgTabHit struct {
	tab agentCfgTab
}

type agentCfgRowHit struct {
	index int
}

type agentCfgActionHit struct {
	action string // "add" | "fetch" | "close"
}

type remoteModelRowHit struct {
	index int
}

func (m *Model) cfgAdvPort() appport.ConfigAdvancedPort {
	if m == nil || m.config == nil {
		return nil
	}
	adv, _ := m.config.(appport.ConfigAdvancedPort)
	return adv
}

func (m *Model) hasAgentCfgOverlay() bool {
	return m != nil && m.cfgOverlay.open
}

func (m *Model) openAgentConfigOverlay(tab agentCfgTab) uirt.Cmd {
	if m.cfgOverlay.modal == nil {
		md := kit.NewModal("agent:cfg:"+m.paneUID, "Agent Configuration")
		md.WidthPct = 82
		md.HeightPct = 80
		md.MinWidth = 56
		md.MaxWidth = 108
		md.MinHeight = 14
		md.MaxHeight = 34
		m.cfgOverlay.modal = md
	}
	m.cfgOverlay.open = true
	m.cfgOverlay.tab = tab
	m.cfgOverlay.selected = 0
	m.cfgOverlay.scroll = 0
	m.cfgOverlay.presetPicker = nil
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	m.cfgOverlay.draftModels = nil
	m.cfgOverlay.remote = nil
	m.cfgOverlay.modelFilterActive = false
	m.cfgOverlay.loading = true
	m.rebuildAgentCfgRows()
	return m.reloadAgentCfgCmd("load")
}

func (m *Model) closeAgentConfigOverlay() {
	m.cfgOverlay.open = false
	m.cfgOverlay.waitRelease = false
	m.cfgOverlay.presetPicker = nil
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	m.cfgOverlay.draftModels = nil
	m.cfgOverlay.remote = nil
	m.cfgOverlay.modelFilterActive = false
	m.composerFocused = true
	m.composer.Focused = true
}

func (m *Model) reloadAgentCfgCmd(op string) uirt.Cmd {
	var cmds []uirt.Cmd
	if m.config != nil {
		port := m.config
		cmds = append(cmds, func(ctx context.Context) uirt.Msg {
			snap, err := port.GetConfig(ensureCtx(ctx))
			return configLoadedMsg{snap: snap, err: err}
		})
	}
	if adv := m.cfgAdvPort(); adv != nil {
		cmds = append(cmds, func(ctx context.Context) uirt.Msg {
			eco, err := adv.InspectEcosystem(ensureCtx(ctx))
			return agentCfgEcoLoadedMsg{op: op, eco: eco, err: err}
		})
	}
	if mcpCmd := m.fetchAgentCfgMCPStatusCmd(); mcpCmd != nil {
		cmds = append(cmds, mcpCmd)
	}
	return uirt.Batch(cmds...)
}

func (m *Model) handleAgentCfgMsg(msg uirt.Msg, ctx pane.Context) (uirt.Cmd, bool) {
	switch ev := msg.(type) {
	case agentCfgEcoLoadedMsg:
		m.cfgOverlay.loading = false
		if ev.err != nil {
			m.setNotice("Agent config "+ev.op+" failed: "+ev.err.Error(), kit.ToneError, ctx)
			return nil, true
		}
		m.cfgOverlay.eco = ev.eco
		m.cfgOverlay.hasEco = true
		if ev.eco.ThinkingDisplay != "" && ev.eco.ThinkingDisplay != m.depth.thinkingDisplay {
			m.depth.thinkingDisplay = ev.eco.ThinkingDisplay
			m.invalidateAllCards()
		}
		m.rebuildAgentCfgRows()
		if ev.op != "" && ev.op != "load" {
			m.setNotice("Updated "+ev.op, kit.ToneSuccess, ctx)
			if m.config != nil {
				port := m.config
				return func(c context.Context) uirt.Msg {
					snap, err := port.GetConfig(ensureCtx(c))
					return configLoadedMsg{snap: snap, err: err}
				}, true
			}
		}
		return nil, true

	case agentCfgMCPStatusMsg:
		if ev.err == nil {
			live := make(map[string]appport.MCPServerStatusInfo, len(ev.servers))
			for _, srv := range ev.servers {
				live[srv.Name] = srv
			}
			m.cfgOverlay.mcpLive = live
			m.rebuildAgentCfgRows()
		}
		return nil, true

	case agentCfgMutatedMsg:
		m.cfgOverlay.loading = false
		pendingPID := m.cfgOverlay.pendingPostProv
		m.cfgOverlay.pendingPostProv = ""
		if ev.err != nil {
			m.setNotice("Agent config "+ev.op+" failed: "+ev.err.Error(), kit.ToneError, ctx)
			return nil, true
		}
		m.cfgOverlay.snap = ev.snap
		m.cfgOverlay.hasSnap = true
		m.cachedModels = ev.snap.Models
		m.rebuildAgentCfgRows()
		if ev.op != "" {
			m.setNotice("Saved "+ev.op, kit.ToneSuccess, ctx)
		}
		if pendingPID != "" {
			for _, p := range ev.snap.Providers {
				if strings.EqualFold(p.ID, pendingPID) && p.ModelCount == 0 {
					m.openPostProviderModelPrompt(p.ID)
					break
				}
			}
		}
		if m.cfgOverlay.open {
			return m.reloadAgentCfgCmd("load"), true
		}
		return nil, true

	case agentCfgModelMetaMsg:
		m.cfgOverlay.loading = false
		if m.cfgOverlay.form == nil || m.cfgOverlay.formKind != agentCfgFormModel {
			return nil, true
		}
		fm := m.cfgOverlay.form
		if ev.err != nil {
			fm.SetStatus("✗ Auto-detect failed: "+ev.err.Error(), kit.ToneError)
			return nil, true
		}
		meta := ev.meta
		if meta.ContextWindow <= 0 && meta.MaxInputTokens <= 0 && meta.MaxOutputTokens <= 0 {
			fm.SetStatus("No metadata found for "+ev.modelID, kit.ToneWarning)
			return nil, true
		}
		if meta.ContextWindow > 0 {
			fm.SetFieldValue("ctx", fmt.Sprintf("%d", meta.ContextWindow))
		}
		if meta.MaxInputTokens > 0 {
			fm.SetFieldValue("max_in", fmt.Sprintf("%d", meta.MaxInputTokens))
		}
		if meta.MaxOutputTokens > 0 {
			fm.SetFieldValue("out", fmt.Sprintf("%d", meta.MaxOutputTokens))
		}
		if strings.TrimSpace(fm.FieldValue("name")) == "" && strings.TrimSpace(meta.Name) != "" {
			fm.SetFieldValue("name", meta.Name)
		}
		if meta.SupportsThinking != nil && fm.FieldValue("think") == "auto" {
			if *meta.SupportsThinking {
				fm.SetFieldValue("think", "on")
			} else {
				fm.SetFieldValue("think", "off")
			}
		}
		think := meta.SupportsThinking != nil && *meta.SupportsThinking
		summary := formatModelCapsSummary(meta.ContextWindow, meta.MaxInputTokens, meta.MaxOutputTokens, think, meta.InputPricePerMTok, meta.OutputPricePerMTok, true, true)
		src := nonEmpty(meta.MetadataSource, "catalog")
		fm.SetStatus(fmt.Sprintf("✓ Detected (%s): %s", src, summary), kit.ToneSuccess)
		return nil, true

	case agentCfgRemoteModelsMsg:
		m.cfgOverlay.loading = false
		if ev.testOnly {
			if ev.err != nil {
				msg := "✗ Connection failed: " + ev.err.Error()
				if m.cfgOverlay.form != nil {
					m.cfgOverlay.form.SetStatus(msg, kit.ToneError)
				}
				m.setNotice(msg, kit.ToneError, ctx)
				return nil, true
			}
			msg := fmt.Sprintf("✓ Connected · %d models", len(ev.res.Models))
			if ev.res.LatencyMs > 0 {
				msg += fmt.Sprintf(" · %dms", ev.res.LatencyMs)
			}
			if ev.res.EnrichedFrom != "" {
				msg += " (" + ev.res.EnrichedFrom + ")"
			}
			if m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus(msg, kit.ToneSuccess)
			}
			m.setNotice(msg, kit.ToneSuccess, ctx)
			return nil, true
		}
		if ev.err != nil {
			if ev.forFormDraft && m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus("✗ Fetch /models failed: "+ev.err.Error(), kit.ToneError)
			}
			m.setNotice("Fetch /models failed: "+ev.err.Error(), kit.ToneError, ctx)
			return nil, true
		}
		if ev.syncBatch {
			existingIDs := make(map[string]bool)
			for _, mod := range m.cfgOverlay.snap.Models {
				if strings.EqualFold(mod.ProviderID, ev.res.ProviderID) {
					existingIDs[strings.ToLower(strings.TrimSpace(mod.ModelID))] = true
				}
			}
			var matched []appport.RemoteModelInfo
			for _, rm := range ev.res.Models {
				if existingIDs[strings.ToLower(strings.TrimSpace(rm.ID))] {
					matched = append(matched, rm)
				}
			}
			if len(matched) == 0 {
				m.setNotice("No configured models matched remote list for "+ev.res.ProviderID, kit.ToneInfo, ctx)
				return nil, true
			}
			return m.upsertAgentProviderCmd(fmt.Sprintf("synced %d model(s) on %s", len(matched), ev.res.ProviderID), appport.ProviderUpsertRequest{
				ID:                    ev.res.ProviderID,
				Models:                matched,
				RefreshExistingModels: true,
				MergeOnly:             true,
			}), true
		}
		if !m.cfgOverlay.open || (!ev.forFormDraft && m.cfgOverlay.form != nil) {
			return nil, true
		}
		if len(ev.res.Models) == 0 {
			if ev.forFormDraft && m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus("No models returned by "+ev.res.ProviderID, kit.ToneWarning)
			}
			m.setNotice("No models returned by "+ev.res.ProviderID, kit.ToneInfo, ctx)
			return nil, true
		}
		existing := make(map[string]bool)
		for _, mod := range m.cfgOverlay.snap.Models {
			if strings.EqualFold(mod.ProviderID, ev.res.ProviderID) {
				existing[strings.ToLower(mod.ModelID)] = true
			}
		}
		checked := make(map[string]bool)
		if ev.forFormDraft && m.cfgOverlay.form != nil {
			for _, part := range strings.Split(m.cfgOverlay.form.FieldValue("models"), ",") {
				if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
					checked[p] = true
				}
			}
			for _, dm := range m.cfgOverlay.draftModels {
				checked[strings.ToLower(strings.TrimSpace(dm.ID))] = true
			}
		}
		rm := kit.NewModal("agent:remote-models:"+m.paneUID, "Select Models · "+ev.res.ProviderID)
		rm.WidthPct = 82
		rm.HeightPct = 78
		rm.MinWidth = 52
		rm.MaxWidth = 104
		rm.MinHeight = 12
		rm.MaxHeight = 32
		confirmLabel := "Add Selected"
		if ev.forFormDraft {
			confirmLabel = "Use Selected"
		}
		rm.FooterHints = []kit.KeyHint{
			{Key: "Space", Label: "Toggle"},
			{Key: "Ctrl+A", Label: "All"},
			{Key: "Tab", Label: "New Only"},
			{Key: "Ctrl+R", Label: "Refresh"},
			{Key: "Enter", Label: confirmLabel},
			{Key: "Esc", Label: "Back"},
		}
		finalChecked := make(map[string]bool)
		for _, item := range ev.res.Models {
			low := strings.ToLower(item.ID)
			if existing[low] || checked[low] {
				finalChecked[item.ID] = true
			}
		}
		m.cfgOverlay.remote = &remoteModelPickerState{
			providerID:   ev.res.ProviderID,
			models:       ev.res.Models,
			checked:      finalChecked,
			existing:     existing,
			latencyMs:    ev.res.LatencyMs,
			enrichedFrom: ev.res.EnrichedFrom,
			forFormDraft: ev.forFormDraft,
			draftReq:     ev.draftReq,
			modal:        rm,
			filter:       newRemoteModelFilterInput(),
		}
		if ev.forFormDraft && m.cfgOverlay.form != nil {
			m.cfgOverlay.form.SetStatus(fmt.Sprintf("✓ Fetched %d models (%dms)", len(ev.res.Models), ev.res.LatencyMs), kit.ToneSuccess)
		}
		m.setNotice(fmt.Sprintf("Fetched %d models from %s", len(ev.res.Models), ev.res.ProviderID), kit.ToneSuccess, ctx)
		return nil, true
	}
	return nil, false
}

func (m *Model) rebuildAgentCfgRows() {
	s := m.cfgOverlay.snap
	e := m.cfgOverlay.eco
	var rows []agentCfgRow

	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		if len(s.Providers) == 0 {
			rows = append(rows, agentCfgRow{id: "prov:empty", label: "No providers configured", description: "Press 'a' to pick a preset or add a custom LLM provider"})
		} else {
			for _, p := range s.Providers {
				val := "○ no key"
				tone := kit.ToneWarning
				if p.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				} else if p.HasAPIKey {
					val = "✓ " + nonEmpty(p.KeySource, "key set")
					tone = kit.ToneSuccess
				} else if p.IsLocal {
					val = "✓ local"
					tone = kit.ToneSuccess
				} else if !providerMissingAPIKey(p) {
					val = "✓ auth hdr"
					tone = kit.ToneSuccess
				}
				desc := fmt.Sprintf("%s · %d models", nonEmpty(p.Kind, "openai-chat"), p.ModelCount)
				if p.BaseURL != "" {
					desc += " · " + p.BaseURL
				}
				if p.ContextWindow > 0 || p.MaxInputTokens > 0 || p.MaxOutputTokens > 0 {
					lim := formatModelCapsSummary(p.ContextWindow, p.MaxInputTokens, p.MaxOutputTokens, false, 0, 0, true, false)
					if lim != "" {
						desc += " · " + lim
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "prov:" + p.ID,
					label:       nonEmpty(p.Name, p.ID),
					description: desc,
					value:       val,
					badge:       p.ID,
					tone:        tone,
					editable:    true,
					deletable:   true,
					providerID:  p.ID,
				})
			}
		}

	case agentCfgModels:
		filterQ := ""
		if m.cfgOverlay.modelFilter != nil {
			filterQ = strings.TrimSpace(m.cfgOverlay.modelFilter.Value())
		}
		if len(s.Models) == 0 {
			rows = append(rows, agentCfgRow{id: "mod:empty", label: "No models configured", description: "Press 'a' to add a model or 'f' to fetch /models from a provider"})
		} else {
			for _, mod := range s.Models {
				if filterQ != "" {
					hay := mod.ProviderID + " " + mod.ModelID + " " + mod.Name
					if _, _, matched := kit.FuzzyMatch(filterQ, hay, false); !matched {
						continue
					}
				}
				ctxW, maxIn, maxOut, think, explicit := effectiveModelLimits(mod)
				caps := formatModelCapsSummary(ctxW, maxIn, maxOut, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, explicit, true)
				var descParts []string
				if mod.Name != "" && mod.Name != mod.ModelID {
					descParts = append(descParts, mod.ModelID)
				}
				if caps != "" {
					descParts = append(descParts, caps)
				}
				if mod.ThinkingMode != "" {
					descParts = append(descParts, "think:"+mod.ThinkingMode)
				}
				val := mod.ProviderID
				tone := kit.ToneNeutral
				if mod.Disabled {
					val += " (disabled)"
				} else if mod.IsDefault {
					val += " ★ default"
					tone = kit.ToneSuccess
				}
				rows = append(rows, agentCfgRow{
					id:          "mod:" + mod.ProviderID + "/" + mod.ModelID,
					label:       nonEmpty(mod.Name, mod.ModelID),
					description: strings.Join(descParts, " · "),
					value:       val,
					tone:        tone,
					editable:    true,
					deletable:   true,
					providerID:  mod.ProviderID,
					modelID:     mod.ModelID,
				})
			}
			if len(rows) == 0 {
				rows = append(rows, agentCfgRow{id: "mod:empty", label: "No models matching \"" + filterQ + "\"", description: "Press Esc to clear filter"})
			}
		}

	case agentCfgAPIKeys:
		sb := nonEmpty(e.SecretBackend, nonEmpty(s.SecretBackend, "file"))
		rows = append(rows, agentCfgRow{
			id:          "key:backend",
			label:       "Secret Backend",
			description: "Where saved API keys are stored (file | keychain)",
			value:       sb,
			tone:        kit.ToneAccent,
			editable:    true,
		})
		if e.SecretsPath != "" {
			val := "✓ 0600 ok"
			tone := kit.ToneSuccess
			if !e.SecretsModeOK {
				val = "⚠ " + nonEmpty(e.SecretsWarning, "fix 0600")
				tone = kit.ToneWarning
			}
			rows = append(rows, agentCfgRow{
				id:          "key:audit",
				label:       "Secrets File Permissions",
				description: e.SecretsPath,
				value:       val,
				tone:        tone,
				editable:    true,
			})
		}
		for _, p := range s.Providers {
			val := "○ not set"
			tone := kit.ToneWarning
			if p.HasAPIKey {
				val = "✓ " + nonEmpty(p.KeySource, "saved")
				tone = kit.ToneSuccess
			} else if p.IsLocal {
				val = "local (optional)"
				tone = kit.ToneNeutral
			} else if !providerMissingAPIKey(p) {
				val = "✓ auth hdr"
				tone = kit.ToneSuccess
			}
			desc := "Enter set/rotate key · d clear saved key"
			if p.APIKeyEnv != "" {
				desc = "env:" + p.APIKeyEnv + " · " + desc
			}
			rows = append(rows, agentCfgRow{
				id:          "key:prov:" + p.ID,
				label:       nonEmpty(p.Name, p.ID),
				description: desc,
				value:       val,
				tone:        tone,
				editable:    true,
				deletable:   true,
				providerID:  p.ID,
			})
		}

	case agentCfgMCP:
		if len(e.MCPServers) == 0 {
			rows = append(rows, agentCfgRow{id: "mcp:empty", label: "No MCP servers configured", description: "Press 'a' to add a stdio or HTTP MCP server"})
		} else {
			for _, srv := range e.MCPServers {
				val := "enabled"
				tone := kit.ToneSuccess
				if srv.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				}
				if !srv.Trusted {
					val += " (untrusted)"
					tone = kit.ToneWarning
				}
				desc := fmt.Sprintf("%s · %s", nonEmpty(srv.Transport, "stdio"), nonEmpty(srv.Command, srv.URL))
				if live, ok := m.cfgOverlay.mcpLive[srv.ID]; ok {
					if live.Status != "" {
						val += " · " + live.Status
					}
					if live.ToolCount > 0 {
						val += fmt.Sprintf(" (%d tools)", live.ToolCount)
					}
					if strings.EqualFold(live.Status, "error") || live.Error != "" {
						tone = kit.ToneError
						if live.Error != "" {
							desc = live.Error
						}
					}
				}
				rows = append(rows, agentCfgRow{
					id:          "mcp:" + srv.ID,
					label:       srv.ID,
					description: desc,
					value:       val,
					badge:       srv.Source,
					tone:        tone,
					boolVal:     !srv.Disabled,
					editable:    true,
					deletable:   srv.Source == "global",
				})
			}
		}

	case agentCfgSkills:
		rows = append(rows, agentCfgRow{
			id:          "skill:compat",
			label:       "Disable Compat Skill Dirs",
			description: "Skip ~/.claude / ~/.codex / .agents compatibility skill folders",
			value:       boolOnOff(e.SkillsDisableCompat),
			tone:        boolTone(e.SkillsDisableCompat),
			boolVal:     e.SkillsDisableCompat,
			editable:    true,
		})
		for _, dir := range e.SkillsExtraDirs {
			rows = append(rows, agentCfgRow{
				id:          "skill:dir:" + dir,
				label:       "Extra Dir · " + dir,
				description: "Press 'a' to add dir, 'd' to remove",
				value:       "active",
				tone:        kit.ToneInfo,
				deletable:   true,
			})
		}
		if len(e.Skills) == 0 {
			rows = append(rows, agentCfgRow{id: "skill:empty", label: "No discovered skills", description: "Press 'a' to add an extra skills directory"})
		} else {
			for _, sk := range e.Skills {
				val := "enabled"
				tone := kit.ToneSuccess
				if sk.Disabled {
					val = "disabled"
					tone = kit.ToneNeutral
				}
				rows = append(rows, agentCfgRow{
					id:          "skill:item:" + sk.Name,
					label:       sk.Name,
					description: sk.Description,
					value:       val,
					badge:       sk.Source,
					tone:        tone,
					boolVal:     !sk.Disabled,
					editable:    true,
				})
			}
		}

	case agentCfgSafety:
		rows = append(rows,
			agentCfgRow{id: "saf:mode", label: "Default Agent Mode", description: "Approval policy for new sessions (auto|plan|ask|bypass)", value: nonEmpty(s.DefaultMode, "auto"), tone: kit.ToneAccent, editable: true},
			agentCfgRow{id: "saf:effort", label: "Reasoning Effort", description: "Default thinking budget (default|off|low|medium|high|max)", value: nonEmpty(s.ReasoningEffort, "default"), tone: kit.ToneAccent, editable: true},
			agentCfgRow{id: "saf:sandbox", label: "Sandbox Shell Commands", description: "Restrict agent shell execution inside workspace sandbox", value: boolOnOff(e.SandboxCommands), tone: boolTone(e.SandboxCommands), boolVal: e.SandboxCommands, editable: true},
			agentCfgRow{id: "saf:req_perm", label: "Require Command Permission", description: "Prompt before executing shell commands", value: boolOnOff(e.RequireCmdPermission), tone: boolTone(e.RequireCmdPermission), boolVal: e.RequireCmdPermission, editable: true},
			agentCfgRow{id: "saf:sensitive", label: "Sensitive File Policy", description: "Handling for .env, keys, and credentials (confirm|block|allow)", value: nonEmpty(e.SensitiveFilePolicy, "confirm"), tone: kit.ToneWarning, editable: true},
			agentCfgRow{id: "saf:web_en", label: "Web Search & Fetch", description: "Enable native web search / HTTP fetch tools", value: boolOnOff(e.WebSearchEnabled), tone: boolTone(e.WebSearchEnabled), boolVal: e.WebSearchEnabled, editable: true},
			agentCfgRow{id: "saf:web_perm", label: "Web Require Permission", description: "Ask before outbound web requests", value: boolOnOff(e.WebRequirePermission), tone: boolTone(e.WebRequirePermission), boolVal: e.WebRequirePermission, editable: true},
			agentCfgRow{id: "saf:web_prov", label: "Web Search Provider", description: "Configured search backend (blank = auto)", value: nonEmpty(e.WebSearchProvider, "(auto)"), tone: kit.ToneNeutral, editable: true},
			agentCfgRow{id: "saf:compact", label: "Auto Compact Context", description: "Automatically summarize history near context limit", value: boolOnOff(e.AutoCompact), tone: boolTone(e.AutoCompact), boolVal: e.AutoCompact, editable: true},
			agentCfgRow{id: "saf:bg_compact", label: "Background Compaction", description: "Run context compaction asynchronously", value: boolOnOff(e.BackgroundCompaction), tone: boolTone(e.BackgroundCompaction), boolVal: e.BackgroundCompaction, editable: true},
			agentCfgRow{id: "saf:verify", label: "Auto Verify Policy", description: "Post-edit verification (off|on_failure|always)", value: nonEmpty(e.AutoVerify, "on_failure"), tone: kit.ToneInfo, editable: true},
			agentCfgRow{id: "saf:repomap", label: "Enable Repo Map", description: "Attach symbol outline context for repository awareness", value: boolOnOff(e.EnableRepoMap), tone: boolTone(e.EnableRepoMap), boolVal: e.EnableRepoMap, editable: true},
			agentCfgRow{id: "saf:think_ui", label: "Thinking Display", description: "stream_collapse | collapsed | expanded | hidden", value: nonEmpty(e.ThinkingDisplay, "stream_collapse"), tone: kit.ToneNeutral, editable: true},
			agentCfgRow{id: "saf:tool_args", label: "Show Tool Args", description: "Display tool input arguments in cards", value: boolOnOff(e.ShowToolArgs), tone: boolTone(e.ShowToolArgs), boolVal: e.ShowToolArgs, editable: true},
			agentCfgRow{id: "saf:tok_spd", label: "Show Token Speed", description: "Display live tokens/sec telemetry", value: boolOnOff(e.ShowTokenSpeed), tone: boolTone(e.ShowTokenSpeed), boolVal: e.ShowTokenSpeed, editable: true},
		)
		rows = append(rows, agentCfgSafetyExtraRows(e)...)
	}

	m.cfgOverlay.rows = rows
	if m.cfgOverlay.selected >= len(rows) {
		m.cfgOverlay.selected = max(0, len(rows)-1)
	}
	if m.cfgOverlay.selected < 0 {
		m.cfgOverlay.selected = 0
	}
}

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
	if m.cfgOverlay.presetPicker != nil {
		return m.handleProviderPresetPickerKey(ev, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilterActive {
		if m.cfgOverlay.modelFilter == nil {
			m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
		}
		switch name {
		case "escape":
			if m.cfgOverlay.modelFilter.Value() != "" {
				m.cfgOverlay.modelFilter.SetValue("")
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
			m.cfgOverlay.modelFilterActive = false
			return nil
		case "enter":
			m.cfgOverlay.modelFilterActive = false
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
			if _, changed := m.cfgOverlay.modelFilter.HandleKey(ev, name); changed {
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
			return nil
		}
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
		m.closeAgentConfigOverlay()
		return nil
	case "/":
		if m.cfgOverlay.tab == agentCfgModels {
			if m.cfgOverlay.modelFilter == nil {
				m.cfgOverlay.modelFilter = &inputbuf.TextInput{}
			}
			m.cfgOverlay.modelFilterActive = true
			return nil
		}
	case "1", "2", "3", "4", "5", "6":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(agentCfgTabs) {
			m.cfgOverlay.tab = agentCfgTabs[idx].tab
			m.cfgOverlay.selected = 0
			m.cfgOverlay.scroll = 0
			m.cfgOverlay.modelFilterActive = false
			m.rebuildAgentCfgRows()
		}
		return nil
	case "tab", "right", "l":
		m.cfgOverlay.tab = agentCfgTab((int(m.cfgOverlay.tab) + 1) % len(agentCfgTabs))
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
	case "shift+tab", "left", "h":
		m.cfgOverlay.tab = agentCfgTab((int(m.cfgOverlay.tab) + len(agentCfgTabs) - 1) % len(agentCfgTabs))
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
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
	case "s":
		if m.cfgOverlay.tab == agentCfgModels {
			return m.syncSelectedProviderModelsCmd(ctx)
		}
	case "r":
		if m.cfgOverlay.tab == agentCfgMCP && m.cfgOverlay.selected < len(m.cfgOverlay.rows) {
			row := m.cfgOverlay.rows[m.cfgOverlay.selected]
			if strings.HasPrefix(row.id, "mcp:") && row.id != "mcp:empty" {
				return m.reconnectMCPCmd(strings.TrimPrefix(row.id, "mcp:"))
			}
		}
		return m.reloadAgentCfgCmd("load")
	case "enter", "space":
		return m.activateAgentCfgSelected(ctx)
	}
	return nil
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
		rp := m.cfgOverlay.remote
		filtered := m.filteredRemoteModels(rp)
		if btns&tcell.WheelUp != 0 {
			if rp.selected > 0 {
				rp.selected--
			}
			return nil
		}
		if btns&tcell.WheelDown != 0 {
			if rp.selected+1 < len(filtered) {
				rp.selected++
			}
			return nil
		}
		if !primaryPressed || m.lastHits == nil {
			return nil
		}
		x, y := ev.Position()
		if target, ok := m.lastHits.Hit(x, y); ok {
			if d, ok := target.Data.(remoteModelRowHit); ok && d.index >= 0 && d.index < len(filtered) {
				rp.selected = d.index
				id := filtered[d.index].ID
				rp.checked[id] = !rp.checked[id]
				return nil
			}
		}
		if rp.modal != nil && rp.modal.HandleMouse(ev, m.lastHits) {
			m.cfgOverlay.remote = nil
		}
		return nil
	}
	if m.cfgOverlay.form != nil {
		return m.finishAgentCfgForm(m.cfgOverlay.form.HandleMouse(ev, m.lastHits), ctx)
	}
	if m.cfgOverlay.presetPicker != nil {
		return m.handleProviderPresetPickerMouse(ev, ctx)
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
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	x, y := ev.Position()
	target, ok := m.lastHits.Hit(x, y)
	if !ok {
		return nil
	}
	switch d := target.Data.(type) {
	case agentCfgTabHit:
		m.cfgOverlay.tab = d.tab
		m.cfgOverlay.selected = 0
		m.cfgOverlay.scroll = 0
		m.cfgOverlay.modelFilterActive = false
		m.rebuildAgentCfgRows()
		return nil
	case agentCfgRowHit:
		if d.index >= 0 && d.index < len(m.cfgOverlay.rows) {
			m.cfgOverlay.selected = d.index
			return m.activateAgentCfgSelected(ctx)
		}
		return nil
	case agentCfgActionHit:
		switch d.action {
		case "add":
			return m.openAgentCfgAddForm(ctx)
		case "fetch":
			return m.fetchAgentCfgRemoteModels(ctx)
		case "test":
			return m.testSelectedProviderCmd(ctx)
		case "sync":
			return m.syncSelectedProviderModelsCmd(ctx)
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
