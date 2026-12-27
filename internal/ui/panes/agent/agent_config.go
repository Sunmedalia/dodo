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
	tab        agentCfgTab
	label      string
	shortLabel string
}{
	{agentCfgProviders, "Providers", "Providers"},
	{agentCfgModels, "Models", "Models"},
	{agentCfgAPIKeys, "API Keys", "Keys"},
	{agentCfgMCP, "MCP", "MCP"},
	{agentCfgSkills, "Skills", "Skills"},
	{agentCfgSafety, "Safety & Prefs", "Safety"},
}

type agentCfgFormKind uint8

const (
	agentCfgFormNone agentCfgFormKind = iota
	agentCfgFormProvider
	agentCfgFormModel
	agentCfgFormAPIKey
	agentCfgFormMCP
	agentCfgFormMCPSecret
	agentCfgFormSkillDir
	agentCfgFormWebProvider
	agentCfgFormSafetyVal
)

type agentCfgRow struct {
	id          string
	group       string
	label       string
	description string
	detail      string
	value       string
	badge       string
	tone        kit.BadgeTone
	statusDot   rune
	statusTone  kit.BadgeTone
	boolVal     bool
	toggleable  bool
	editable    bool
	deletable   bool
	providerID  string
	modelID     string
}

type agentCfgState struct {
	open               bool
	tab                agentCfgTab
	loading            bool
	loadingText        string
	statusText         string
	statusTone         kit.BadgeTone
	waitRelease        bool
	snap               appport.ConfigSnapshot
	eco                appport.EcosystemSnapshot
	hasSnap            bool
	hasEco             bool
	rows               []agentCfgRow
	selected           int
	scroll             int
	lastListH          int
	hoverID            string
	hoverRow           int
	modal              *kit.Modal
	presetPicker       *kit.FuzzyPicker
	form               *kit.FormModal
	formKind           agentCfgFormKind
	formProv           string
	formMod            string
	draftModels        draftSelection
	remote             *remoteModelPickerState
	confirm            *kit.ConfirmModal
	confirmKind        string
	confirmTab         agentCfgTab
	confirmProvID      string
	confirmModID       string
	confirmRowID       string
	pendingPostProv    string
	modelProvFilter    string
	modelFilter        *inputbuf.TextInput
	modelFilterActive  bool
	safetyFilter       *inputbuf.TextInput
	safetyFilterActive bool
	mcpLive            map[string]appport.MCPServerStatusInfo
	mcpSecrets         *mcpSecretsModalState
	mcpDetail          *mcpDetailModalState
	remoteFetchSeq     uint64
}

type mcpSecretRow struct {
	id     string // "rebind" | "key:<name>" | "add" | "clear"
	label  string
	detail string
	badge  string
	tone   kit.BadgeTone
	key    string
}

type mcpSecretsModalState struct {
	bindingKey string
	serverID   string
	source     string
	target     string
	rebind     bool
	rows       []mcpSecretRow
	selected   int
	scroll     int
	hoverID    string
	hoverRow   int
	modal      *kit.Modal
}

type mcpSecretRowHit struct {
	index int
}

type mcpDetailModalState struct {
	serverID string
	source   string
	title    string
	lines    []string
	scroll   int
	modal    *kit.Modal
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
	lastListH    int
	hoverID      string
	hoverRow     int
	modal        *kit.Modal
	filter       *inputbuf.TextInput
}

func normModelID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func (rp *remoteModelPickerState) syncCounts() (toAdd, toRemove, kept int) {
	if rp == nil {
		return 0, 0, 0
	}
	for _, mod := range rp.models {
		key := normModelID(mod.ID)
		isExisting := rp.existing != nil && rp.existing[key]
		isChecked := rp.checked[key]
		switch {
		case isChecked && !isExisting:
			toAdd++
		case !isChecked && isExisting:
			toRemove++
		case isChecked && isExisting:
			kept++
		}
	}
	return toAdd, toRemove, kept
}

func (rp *remoteModelPickerState) checkedCount() int {
	if rp == nil {
		return 0
	}
	n := 0
	for _, mod := range rp.models {
		if rp.checked[normModelID(mod.ID)] {
			n++
		}
	}
	return n
}

type agentCfgEcoLoadedMsg struct {
	op  string
	eco appport.EcosystemSnapshot
	err error
}

type agentCfgRemoteModelsMsg struct {
	seq          uint64
	probe        formProbe
	refresh      *remoteModelPickerState
	res          appport.FetchModelsResult
	err          error
	testOnly     bool
	forFormDraft bool
	draftReq     *appport.ProviderUpsertRequest
	syncBatch    bool
}

type agentCfgModelMetaMsg struct {
	probe   formProbe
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
	action string // "add" | "fetch" | "test" | "sync" | "secrets" | "models" | "filter" | "fix_perms" | "close"
}

type agentCfgProvFilterHit struct {
	providerID string
}

type agentCfgBackHit struct{}

type remoteModelRowHit struct {
	index int
}

type remoteModelActionHit struct {
	action string // "apply" | "only_new" | "refresh" | "toggle_all" | "back"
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

func (m *Model) setAgentCfgStatus(text string, tone kit.BadgeTone) {
	m.cfgOverlay.statusText = strings.TrimSpace(text)
	m.cfgOverlay.statusTone = tone
}

func (m *Model) clearAgentCfgStatus() {
	m.cfgOverlay.statusText = ""
	m.cfgOverlay.statusTone = kit.ToneNeutral
}

func (m *Model) switchAgentCfgTab(tab agentCfgTab) {
	m.cfgOverlay.remoteFetchSeq++
	m.cfgOverlay.tab = tab
	m.cfgOverlay.selected = 0
	m.cfgOverlay.scroll = 0
	m.cfgOverlay.hoverRow = -1
	m.cfgOverlay.modelFilterActive = false
	m.cfgOverlay.safetyFilterActive = false
	m.clearAgentCfgStatus()
	m.rebuildAgentCfgRows()
}

func (m *Model) openAgentConfigOverlay(tab agentCfgTab) uirt.Cmd {
	m.cfgOverlay.remoteFetchSeq++
	if m.cfgOverlay.modal == nil {
		md := kit.NewModal("agent:cfg:"+m.paneUID, "Agent Configuration")
		md.WidthPct = 86
		md.HeightPct = 82
		md.MinWidth = 58
		md.MaxWidth = 118
		md.MinHeight = 16
		md.MaxHeight = 36
		m.cfgOverlay.modal = md
	}
	m.cfgOverlay.open = true
	m.cfgOverlay.tab = tab
	m.cfgOverlay.selected = 0
	m.cfgOverlay.scroll = 0
	m.cfgOverlay.hoverID = ""
	m.cfgOverlay.hoverRow = -1
	m.cfgOverlay.presetPicker = nil
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	m.cfgOverlay.draftModels = draftSelection{}
	m.cfgOverlay.remote = nil
	m.cfgOverlay.mcpSecrets = nil
	m.cfgOverlay.mcpDetail = nil
	m.cfgOverlay.modelProvFilter = ""
	m.cfgOverlay.modelFilterActive = false
	m.cfgOverlay.safetyFilterActive = false
	m.cfgOverlay.loading = true
	m.cfgOverlay.loadingText = "Loading configuration…"
	m.clearAgentCfgStatus()
	m.rebuildAgentCfgRows()
	return m.reloadAgentCfgCmd("load")
}

func (m *Model) closeAgentConfigOverlay() {
	m.cfgOverlay.remoteFetchSeq++
	m.cfgOverlay.open = false
	m.cfgOverlay.waitRelease = false
	m.cfgOverlay.loading = false
	m.cfgOverlay.loadingText = ""
	m.clearAgentCfgStatus()
	m.cfgOverlay.hoverID = ""
	m.cfgOverlay.hoverRow = -1
	m.cfgOverlay.presetPicker = nil
	m.cfgOverlay.form = nil
	m.cfgOverlay.formKind = agentCfgFormNone
	m.cfgOverlay.draftModels = draftSelection{}
	m.cfgOverlay.remote = nil
	m.cfgOverlay.mcpSecrets = nil
	m.cfgOverlay.mcpDetail = nil
	m.cfgOverlay.modelFilterActive = false
	m.cfgOverlay.safetyFilterActive = false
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
		m.cfgOverlay.loadingText = ""
		if ev.err != nil {
			errMsg := "Agent config " + ev.op + " failed: " + ev.err.Error()
			m.setAgentCfgStatus("✗ "+errMsg, kit.ToneError)
			m.setNotice(errMsg, kit.ToneError, ctx)
			return nil, true
		}
		m.cfgOverlay.eco = ev.eco
		m.cfgOverlay.hasEco = true
		wasEco := m.ecoLoaded
		prefsChanged := !wasEco ||
			m.showToolArgs != ev.eco.ShowToolArgs ||
			m.showTimestamps != ev.eco.ShowTimestamps ||
			m.showTokenSpeed != ev.eco.ShowTokenSpeed
		m.ecoLoaded = true
		m.showToolArgs = ev.eco.ShowToolArgs
		m.showTimestamps = ev.eco.ShowTimestamps
		m.showTokenSpeed = ev.eco.ShowTokenSpeed
		if ev.eco.ThinkingDisplay != "" && ev.eco.ThinkingDisplay != m.depth.thinkingDisplay {
			m.depth.thinkingDisplay = ev.eco.ThinkingDisplay
			prefsChanged = true
		}
		if ev.eco.AutoVerify != "" {
			m.depth.autoVerify = ev.eco.AutoVerify
		}
		if ev.eco.GoalMaxIterations > 0 {
			m.depth.goalMaxIters = ev.eco.GoalMaxIterations
		}
		if ev.eco.LoopDefaultMaxIters > 0 {
			m.depth.loopMaxIters = ev.eco.LoopDefaultMaxIters
		}
		if prefsChanged {
			m.invalidateAllCards()
		}
		m.rebuildAgentCfgRows()
		if m.cfgOverlay.mcpSecrets != nil {
			m.refreshMCPSecretsModal()
		}
		if ev.op != "" && ev.op != "load" {
			m.setAgentCfgStatus("✓ Updated "+ev.op, kit.ToneSuccess)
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
		m.cfgOverlay.loadingText = ""
		pendingPID := m.cfgOverlay.pendingPostProv
		m.cfgOverlay.pendingPostProv = ""
		if ev.err != nil {
			errMsg := "Agent config " + ev.op + " failed: " + ev.err.Error()
			m.setAgentCfgStatus("✗ "+errMsg, kit.ToneError)
			m.setNotice(errMsg, kit.ToneError, ctx)
			return nil, true
		}
		m.cfgOverlay.snap = ev.snap
		m.cfgOverlay.hasSnap = true
		m.cachedModels = ev.snap.Models
		m.rebuildAgentCfgRows()
		if ev.op != "" {
			m.setAgentCfgStatus("✓ "+ev.op, kit.ToneSuccess)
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
		m.cfgOverlay.loadingText = ""
		if ev.probe.stale(m.cfgOverlay.form) {
			return nil, true
		}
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
		if ev.seq != 0 && ev.seq != m.cfgOverlay.remoteFetchSeq {
			return nil, true
		}
		m.cfgOverlay.loading = false
		m.cfgOverlay.loadingText = ""
		if ev.probe.stale(m.cfgOverlay.form) {
			return nil, true
		}
		if ev.refresh != nil && ev.refresh != m.cfgOverlay.remote {
			return nil, true
		}
		if ev.testOnly {
			if ev.err != nil {
				msg := "✗ Connection failed: " + ev.err.Error()
				if ev.forFormDraft && m.cfgOverlay.form != nil {
					m.cfgOverlay.form.SetStatus(msg, kit.ToneError)
				}
				m.setAgentCfgStatus(msg, kit.ToneError)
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
			if ev.forFormDraft && m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus(msg, kit.ToneSuccess)
			}
			m.setAgentCfgStatus(msg, kit.ToneSuccess)
			m.setNotice(msg, kit.ToneSuccess, ctx)
			return nil, true
		}
		if ev.err != nil {
			errMsg := "Fetch /models failed: " + ev.err.Error()
			if ev.forFormDraft && m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus("✗ "+errMsg, kit.ToneError)
			}
			m.setAgentCfgStatus("✗ "+errMsg, kit.ToneError)
			m.setNotice(errMsg, kit.ToneError, ctx)
			return nil, true
		}
		if ev.syncBatch {
			existingIDs := make(map[string]bool)
			for _, mod := range m.cfgOverlay.snap.Models {
				if strings.EqualFold(mod.ProviderID, ev.res.ProviderID) {
					existingIDs[normModelID(mod.ModelID)] = true
				}
			}
			var matched []appport.RemoteModelInfo
			seen := make(map[string]bool)
			for _, rm := range ev.res.Models {
				k := normModelID(rm.ID)
				if k != "" && existingIDs[k] && !seen[k] {
					seen[k] = true
					matched = append(matched, rm)
				}
			}
			if len(matched) == 0 {
				msg := "No configured models matched remote list for " + ev.res.ProviderID
				m.setAgentCfgStatus(msg, kit.ToneInfo)
				m.setNotice(msg, kit.ToneInfo, ctx)
				return nil, true
			}
			return m.upsertAgentProviderCmd(fmt.Sprintf("synced %d model(s) on %s", len(matched), ev.res.ProviderID), appport.ProviderUpsertRequest{
				ID:                    ev.res.ProviderID,
				Models:                matched,
				RefreshExistingModels: true,
				MergeOnly:             true,
			}), true
		}
		if !m.cfgOverlay.open {
			return nil, true
		}
		if !ev.forFormDraft && ev.refresh == nil && (m.cfgOverlay.form != nil || m.cfgOverlay.remote != nil || m.cfgOverlay.presetPicker != nil || m.cfgOverlay.mcpSecrets != nil || m.cfgOverlay.mcpDetail != nil) {
			return nil, true
		}
		// Deduplicate remote models by trimmed lowercase ID so case-variants
		// never double-count or produce conflicting add+remove requests.
		dedupModels := make([]appport.RemoteModelInfo, 0, len(ev.res.Models))
		seenRemote := make(map[string]bool, len(ev.res.Models))
		for _, item := range ev.res.Models {
			item.ID = strings.TrimSpace(item.ID)
			k := normModelID(item.ID)
			if k == "" || seenRemote[k] {
				continue
			}
			seenRemote[k] = true
			dedupModels = append(dedupModels, item)
		}
		if len(dedupModels) == 0 {
			msg := "No models returned by " + ev.res.ProviderID
			if ev.forFormDraft && m.cfgOverlay.form != nil {
				m.cfgOverlay.form.SetStatus(msg, kit.ToneWarning)
			}
			m.setAgentCfgStatus(msg, kit.ToneWarning)
			m.setNotice(msg, kit.ToneInfo, ctx)
			return nil, true
		}
		existing := make(map[string]bool)
		for _, mod := range m.cfgOverlay.snap.Models {
			if strings.EqualFold(mod.ProviderID, ev.res.ProviderID) {
				if k := normModelID(mod.ModelID); k != "" {
					existing[k] = true
				}
			}
		}
		checked := make(map[string]bool)
		if ev.forFormDraft && m.cfgOverlay.form != nil {
			for _, part := range strings.Split(m.cfgOverlay.form.FieldValue("models"), ",") {
				if p := normModelID(part); p != "" {
					checked[p] = true
				}
			}
		}
		rm := kit.NewModal("agent:remote-models:"+m.paneUID, "Select Models · "+ev.res.ProviderID)
		finalChecked := make(map[string]bool, len(dedupModels))
		for _, item := range dedupModels {
			k := normModelID(item.ID)
			if ev.refresh != nil {
				if wasChecked, ok := ev.refresh.checked[k]; ok {
					finalChecked[k] = wasChecked
				} else if existing[k] {
					finalChecked[k] = true
				}
			} else if existing[k] || checked[k] {
				finalChecked[k] = true
			}
		}
		prevFilter := newRemoteModelFilterInput()
		prevOnlyNew := false
		if ev.refresh != nil {
			if ev.refresh.filter != nil {
				prevFilter = ev.refresh.filter
			}
			prevOnlyNew = ev.refresh.onlyNew
		}
		m.cfgOverlay.remote = &remoteModelPickerState{
			providerID:   ev.res.ProviderID,
			models:       dedupModels,
			checked:      finalChecked,
			existing:     existing,
			onlyNew:      prevOnlyNew,
			latencyMs:    ev.res.LatencyMs,
			enrichedFrom: ev.res.EnrichedFrom,
			forFormDraft: ev.forFormDraft,
			draftReq:     ev.draftReq,
			hoverRow:     -1,
			modal:        rm,
			filter:       prevFilter,
		}
		if ev.forFormDraft && m.cfgOverlay.form != nil {
			m.cfgOverlay.form.SetStatus(fmt.Sprintf("✓ Fetched %d models (%dms)", len(dedupModels), ev.res.LatencyMs), kit.ToneSuccess)
		}
		m.setNotice(fmt.Sprintf("Fetched %d models from %s", len(dedupModels), ev.res.ProviderID), kit.ToneSuccess, ctx)
		return nil, true
	}
	return nil, false
}
