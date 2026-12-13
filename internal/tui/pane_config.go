package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type configPageKind uint8

const (
	configPageRoot configPageKind = iota
	configPageGeneral
	configPageDefaultAgent
	configPageActivityIcons
	configPageExtraPaths
	configPageTools
	configPageModel
	configPageMode
	configPageEffort
	configPageDisplay
	configPageThinking
	configPageAPIKeys
	configPageEndpoints
	configPageProviderDetail
	configPageSafety
	configPageAgents
	configPageAgentDetail
	configPageHooks
	configPageMCP
	configPageSkills
	configPageTheme
	configPageSessions
)

type configPageFrame struct {
	kind        configPageKind
	providerID  string
	agentID     string
	selected    int
	scroll      int
	filter      string
	filterInput TextInput
	filtering   bool
}

type configInlineEdit struct {
	title       string
	placeholder string
	value       string
	input       TextInput
	secret      bool
	onSubmit    func(string) bool
}

type configItem struct {
	label      string
	detail     string
	badge      string
	badgeStyle string // "" | "accent" | "success" | "warning" | "muted"
	action     func()
}

type configPaneView struct {
	stack             []configPageFrame
	edit              *configInlineEdit
	remotePID         string
	remoteModels      []llm.RemoteModel
	sessions          []harness.SessionSummary
	sessionsErr       string
	sessionsDone      bool
	sessionsLoading   bool
	sessionsSeq       uint64
	harnesses         []config.ExternalHarnessStatus
	harnessesDone     bool
	harnessesLoading  bool
	harnessesSeq      uint64
	hookProjectScope  bool
	skills            []skills.Skill
	skillsDone        bool
	skillsLoading     bool
	skillsSeq         uint64
	wsMCPCacheValid   bool
	wsMCPCacheRoot    string
	wsMCPCacheTrusted bool
	wsMCPCache        []config.DiscoveredMCPServer
	listRect          core.Rect
	firstRow          int
}

func newConfigPaneView() *configPaneView {
	return &configPaneView{
		stack: []configPageFrame{{kind: configPageRoot}},
	}
}

func (v *configPaneView) current() *configPageFrame {
	if len(v.stack) == 0 {
		v.stack = []configPageFrame{{kind: configPageRoot}}
	}
	return &v.stack[len(v.stack)-1]
}

func (v *configPaneView) push(frame configPageFrame) {
	v.edit = nil
	if frame.kind == configPageMCP {
		v.wsMCPCacheValid = false
	}
	v.stack = append(v.stack, frame)
}

func (v *configPaneView) pop() bool {
	if len(v.stack) <= 1 {
		return false
	}
	v.edit = nil
	v.stack = v.stack[:len(v.stack)-1]
	return true
}

func (a *App) configView(paneID int) *configPaneView {
	v, ok := a.configViews[paneID]
	if !ok {
		v = newConfigPaneView()
		a.configViews[paneID] = v
	}
	return v
}

func (a *App) hasLoadingConfig() bool {
	for _, cv := range a.configViews {
		if cv != nil && (cv.sessionsLoading || cv.harnessesLoading || cv.skillsLoading) {
			return true
		}
	}
	return false
}

// initConfigPane ensures a Settings pane kicks off its initial harness snapshot asynchronously.
func (a *App) initConfigPane(p *core.Pane) {
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	if !v.harnessesDone && !v.harnessesLoading {
		a.refreshConfigHarnessesAsync(v)
	}
}

// openConfigPane opens or focuses the interactive Settings pane in the active tab.
func (a *App) openConfigPane() {
	p := a.mgr.FocusKind(core.PaneConfig)
	a.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

// openHooksConfigPane opens the Settings pane directly on the Agent Hooks page.
func (a *App) openHooksConfigPane() {
	p := a.mgr.FocusKind(core.PaneConfig)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		a.refreshConfigHarnessesAsync(v)
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageHooks},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) refreshConfigSessionsAsync(v *configPaneView, ag *core.AgentController) {
	if v == nil {
		return
	}
	v.sessions = nil
	v.sessionsErr = ""
	v.sessionsDone = false
	if ag == nil {
		v.sessionsDone = true
		v.sessionsLoading = false
		return
	}
	v.sessionsSeq++
	seq := v.sessionsSeq
	v.sessionsLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		s, err := ag.ListSessions(30)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.sessionsSeq != seq {
				return
			}
			v.sessionsLoading = false
			v.sessionsDone = true
			if err != nil {
				v.sessionsErr = err.Error()
			} else {
				v.sessions = s
			}
		})
	})
}

func (a *App) refreshConfigSkillsAsync(v *configPaneView) {
	if v == nil {
		return
	}
	wsRoot := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		wsRoot = ws.Root
	}
	cfgDir := ""
	if a.cfg.FilePath != "" {
		cfgDir = filepath.Dir(a.cfg.FilePath)
	}
	backend := a.mgr.Backend()
	skillsCfg := a.cfg.NativeAgent.Skills
	v.skillsSeq++
	seq := v.skillsSeq
	v.skillsLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
		defer cancel()
		cat := skills.Discover(ctx, skills.DiscoverOptions{
			WorkspaceRoot: wsRoot,
			Backend:       backend,
			ConfigDir:     cfgDir,
			Config:        skillsCfg,
		})
		if bgCtx.Err() != nil {
			return
		}
		found := cat.All()
		a.Post(func() {
			if v.skillsSeq != seq {
				return
			}
			v.skills = found
			v.skillsDone = true
			v.skillsLoading = false
		})
	})
}

func (a *App) refreshConfigSkills(v *configPaneView) {
	if v == nil {
		return
	}
	// Bump skillsSeq so any earlier in-flight async discovery cannot overwrite this result.
	v.skillsSeq++
	wsRoot := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		wsRoot = ws.Root
	}
	cfgDir := ""
	if a.cfg.FilePath != "" {
		cfgDir = filepath.Dir(a.cfg.FilePath)
	}
	cat := skills.Discover(context.Background(), skills.DiscoverOptions{
		WorkspaceRoot: wsRoot,
		Backend:       a.mgr.Backend(),
		ConfigDir:     cfgDir,
		Config:        a.cfg.NativeAgent.Skills,
	})
	v.skills = cat.All()
	v.skillsDone = true
	v.skillsLoading = false
}

func (a *App) refreshConfigHarnessesAsync(v *configPaneView) {
	if v == nil {
		return
	}
	if a.harnessDetectFn != nil {
		// Injected deterministic detector (unit tests): execute immediately.
		a.refreshConfigHarnesses(v)
		return
	}
	projectDir := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		projectDir = ws.Root
	}
	opts := config.HarnessDetectOptions{
		ProjectDir: projectDir,
		Project:    v.hookProjectScope,
		ExtraPaths: append([]string(nil), a.cfg.ExtraPaths...),
	}
	v.harnessesSeq++
	seq := v.harnessesSeq
	v.harnessesLoading = true
	a.spawnBG(func(bgCtx context.Context) {
		detected := config.DetectExternalHarnesses(opts)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if v.harnessesSeq != seq {
				return
			}
			v.harnesses = detected
			v.harnessesDone = true
			v.harnessesLoading = false
		})
	})
}

func (a *App) refreshConfigHarnesses(v *configPaneView) {
	if v == nil {
		return
	}
	// Bump harnessesSeq so any earlier in-flight async scan cannot overwrite this result.
	v.harnessesSeq++
	projectDir := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		projectDir = ws.Root
	}
	detect := a.harnessDetectFn
	if detect == nil {
		detect = config.DetectExternalHarnesses
	}
	v.harnesses = detect(config.HarnessDetectOptions{
		ProjectDir: projectDir,
		Project:    v.hookProjectScope,
		ExtraPaths: a.cfg.ExtraPaths,
	})
	v.harnessesDone = true
	v.harnessesLoading = false
}

func shortenHomePath(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func (f configPageFrame) title() string {
	switch f.kind {
	case configPageRoot:
		return "Settings"
	case configPageGeneral:
		return "General & Workbench"
	case configPageDefaultAgent:
		return "Default Agent"
	case configPageActivityIcons:
		return "Activity Icons"
	case configPageExtraPaths:
		return "Extra PATH Directories"
	case configPageTools:
		return "Tool Path Overrides"
	case configPageModel:
		return "Model & Provider"
	case configPageMode:
		return "Default Mode"
	case configPageEffort:
		return "Reasoning Effort"
	case configPageDisplay:
		return "Display & Transcript"
	case configPageThinking:
		return "Thinking Display"
	case configPageAPIKeys:
		return "API Keys"
	case configPageEndpoints:
		return "Endpoints"
	case configPageProviderDetail:
		return f.providerID
	case configPageSafety:
		return "Safety & Budgets"
	case configPageAgents:
		return "ACP Agents"
	case configPageAgentDetail:
		return f.agentID
	case configPageHooks:
		return "Agent Hooks"
	case configPageMCP:
		return "MCP Servers"
	case configPageSkills:
		return "Skills"
	case configPageTheme:
		return "Theme"
	case configPageSessions:
		return "Sessions"
	default:
		return "Settings"
	}
}

func (a *App) configBreadcrumb(v *configPaneView) string {
	sep := " › "
	if a.ascii {
		sep = " > "
	}
	parts := make([]string, 0, len(v.stack))
	for _, f := range v.stack {
		parts = append(parts, f.title())
	}
	return strings.Join(parts, sep)
}

func (a *App) buildConfigItems(v *configPaneView, paneID int) []configItem {
	cur := v.current()
	ag := a.activeAgent()
	na := a.cfg.NativeAgent
	providers := na.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}

	switch cur.kind {
	case configPageRoot:
		effort := na.ReasoningEffort
		if effort == "" {
			effort = "default"
		}
		mode := na.EffectiveMode()
		provID, _, model := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
		if ag != nil {
			snap := ag.Snapshot()
			if snap.IsNative {
				if snap.ProviderID != "" {
					provID = snap.ProviderID
					model = snap.Model
				}
				if snap.ReasoningEffort != "" {
					effort = snap.ReasoningEffort
				}
				if snap.Mode != "" {
					mode = snap.Mode
				}
			}
		}
		modeBadgeSt := "accent"
		if mode == "bypass" {
			modeBadgeSt = "warning"
		}
		navGlyph := "›"
		if a.ascii {
			navGlyph = ">"
		}
		modelSummary := model
		if provID != "" && model != "" {
			modelSummary = provID + " / " + model
		}
		defaultAgent := fallback(a.cfg.DefaultAgent, config.NativeAgentID)

		// Summarize API keys configured across enabled providers.
		readyKeys, totalProviders := 0, 0
		for _, pid := range config.SortedProviderIDs(providers) {
			pc := providers[pid]
			if pc.Disabled {
				continue
			}
			totalProviders++
			if _, src := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets); src != "" || pid == "ollama" {
				readyKeys++
			}
		}
		keysBadge, keysStyle := "Keys", "muted"
		if totalProviders > 0 {
			keysBadge = fmt.Sprintf("%d/%d ready", readyKeys, totalProviders)
			if readyKeys > 0 {
				keysStyle = "success"
			}
		}

		// Summarize ACP agents.
		acpAgents := a.cfg.Agents
		if len(acpAgents) == 0 {
			acpAgents = config.DefaultAgents()
		}
		enabledAgents := 0
		for _, ac := range acpAgents {
			if !ac.Disabled {
				enabledAgents++
			}
		}
		agentsBadge := fmt.Sprintf("%d/%d", enabledAgents, len(acpAgents))

		// Summarize MCP servers.
		mcpBadge, mcpStyle := "none", "muted"
		if len(na.MCPServers) > 0 {
			activeMCP := 0
			for _, m := range na.MCPServers {
				if !m.Disabled {
					activeMCP++
				}
			}
			mcpBadge = fmt.Sprintf("%d/%d", activeMCP, len(na.MCPServers))
			if activeMCP > 0 {
				mcpStyle = "success"
			}
		}

		// Summarize Skills.
		skillsBadge, skillsStyle := "Skills", "muted"
		if v.skillsDone {
			enabledSkills := 0
			for _, sk := range v.skills {
				if !sk.Disabled && sk.ShadowedBy == "" {
					enabledSkills++
				}
			}
			skillsBadge = fmt.Sprintf("%d/%d", enabledSkills, len(v.skills))
			if enabledSkills > 0 {
				skillsStyle = "success"
			}
		} else if len(na.Skills.Disabled) > 0 {
			skillsBadge = fmt.Sprintf("%d disabled", len(na.Skills.Disabled))
		}

		return []configItem{
			{
				label:      "General & Workbench",
				detail:     fmt.Sprintf("Default agent (%s), icons (%s), mouse, scrollback, shell, PATH & Diff review", defaultAgent, fallback(a.cfg.ActivityIcons, "auto")),
				badge:      defaultAgent + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageGeneral}) },
			},
			{
				label:      "Model & Provider",
				detail:     fmt.Sprintf("Active: %s (saved to config.json)", fallback(modelSummary, "not configured")),
				badge:      fallback(model, "select") + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageModel}) },
			},
			{
				label:      "Default Mode",
				detail:     "auto | plan | ask | review | bypass (applies live & saves)",
				badge:      mode + " " + navGlyph,
				badgeStyle: modeBadgeSt,
				action:     func() { v.push(configPageFrame{kind: configPageMode}) },
			},
			{
				label:      "Reasoning Effort",
				detail:     "Thinking budget / effort sent to reasoning models",
				badge:      effort + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageEffort}) },
			},
			{
				label:      "Display & Transcript",
				detail:     fmt.Sprintf("Thinking: %s · Tool args: %s · Timestamps: %s", na.UI.EffectiveThinkingDisplay(), boolBadge(na.UI.EffectiveShowToolArgs()), boolBadge(na.UI.EffectiveShowTimestamps())),
				badge:      na.UI.EffectiveThinkingDisplay() + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageDisplay}) },
			},
			{
				label:      "API Keys (0600 Secrets)",
				detail:     "Set or clear provider API keys and hot-apply to live sessions",
				badge:      keysBadge + " " + navGlyph,
				badgeStyle: keysStyle,
				action:     func() { v.push(configPageFrame{kind: configPageAPIKeys}) },
			},
			{
				label:      "Provider Endpoints & Custom Models",
				detail:     "Edit BaseURL, allowInsecureHTTP (LAN), or add custom model IDs",
				badge:      fmt.Sprintf("%d providers %s", len(providers), navGlyph),
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageEndpoints}) },
			},
			{
				label:      "Safety, Context & Budgets",
				detail:     "AutoCompact, threshold, RepoMap, Sandbox, Sensitive files, Context/Output/Step/Cost & Subagent",
				badge:      na.EffectiveSensitiveFilePolicy() + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageSafety}) },
			},
			{
				label:      "ACP Agents",
				detail:     "Configure external ACP agents (command, args, permissions & inheritHooks)",
				badge:      agentsBadge + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageAgents}) },
			},
			a.rootHooksSummaryItem(v, navGlyph),
			{
				label:      "MCP Servers",
				detail:     "Manage stdio / HTTP Model Context Protocol servers (nativeAgent.mcpServers)",
				badge:      mcpBadge + " " + navGlyph,
				badgeStyle: mcpStyle,
				action:     func() { v.push(configPageFrame{kind: configPageMCP}) },
			},
			{
				label:      "Skills",
				detail:     "Enable/disable discovered SKILL.md skills, compat dirs & extra skill paths",
				badge:      skillsBadge + " " + navGlyph,
				badgeStyle: skillsStyle,
				action: func() {
					a.refreshConfigSkillsAsync(v)
					v.push(configPageFrame{kind: configPageSkills})
				},
			},
			{
				label:      "Theme",
				detail:     "Switch color palette live and persist to config.json",
				badge:      fallback(a.cfg.Theme.Name, "dodo") + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageTheme}) },
			},
			{
				label:      "Session History",
				detail:     "Browse and resume saved Native Agent conversations in this workspace",
				badge:      "Sessions " + navGlyph,
				badgeStyle: "muted",
				action: func() {
					a.refreshConfigSessionsAsync(v, ag)
					v.push(configPageFrame{kind: configPageSessions})
				},
			},
			{
				label:      "Reload Config from Disk",
				detail:     "Re-read config.json & secrets and hot-apply to all live sessions",
				badge:      "Reload",
				badgeStyle: "accent",
				action: func() {
					a.reloadConfig(true)
					a.refreshConfigHarnessesAsync(v)
					if v.skillsDone {
						a.refreshConfigSkillsAsync(v)
					}
				},
			},
		}

	case configPageGeneral:
		return a.buildGeneralConfigItems(v)

	case configPageDefaultAgent:
		return a.buildDefaultAgentConfigItems()

	case configPageActivityIcons:
		return a.buildActivityIconsConfigItems()

	case configPageExtraPaths:
		return a.buildExtraPathsConfigItems(v)

	case configPageTools:
		return a.buildToolsConfigItems(v)

	case configPageDisplay:
		navGlyph := "›"
		if a.ascii {
			navGlyph = ">"
		}
		return []configItem{
			{
				label:      "Thinking Display",
				detail:     "How thinking chains appear during & after streaming",
				badge:      na.UI.EffectiveThinkingDisplay() + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageThinking}) },
			},
			{
				label:      "Show Tool Arguments",
				detail:     "Include tool input arguments when expanding tool items",
				badge:      boolBadge(na.UI.EffectiveShowToolArgs()),
				badgeStyle: boolBadgeStyle(na.UI.EffectiveShowToolArgs()),
				action: func() {
					next := !na.UI.EffectiveShowToolArgs()
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.UI.ShowToolArgs = &next
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Show tool args: " + boolBadge(next))
				},
			},
			{
				label:      "Show Timestamps",
				detail:     "Display HH:MM timestamps next to user messages",
				badge:      boolBadge(na.UI.EffectiveShowTimestamps()),
				badgeStyle: boolBadgeStyle(na.UI.EffectiveShowTimestamps()),
				action: func() {
					next := !na.UI.EffectiveShowTimestamps()
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.UI.ShowTimestamps = &next
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Show timestamps: " + boolBadge(next))
				},
			},
		}

	case configPageMode:
		curMode := na.EffectiveMode()
		if ag != nil {
			if m := ag.Snapshot().Mode; m != "" {
				curMode = m
			}
		}
		modes := []struct {
			id, detail, badge, bStyle string
		}{
			{"auto", "Auto-approve low-risk commands & edits (ask on high-risk)", "", ""},
			{"plan", "Read-only planning & analysis (no file edits or commands)", "read-only", "muted"},
			{"ask", "Confirm before file edits & shell commands", "confirm", "muted"},
			{"review", "Read-only code review mode", "read-only", "muted"},
			{"bypass", "Skip interactive permission prompts in workspace (autonomous)", "bypass", "warning"},
		}
		items := make([]configItem, 0, len(modes))
		for _, m := range modes {
			val := m.id
			lbl := m.id
			badge := m.badge
			bStyle := m.bStyle
			if val == curMode {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
				if val == "bypass" {
					bStyle = "warning"
				}
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     m.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.DefaultMode = val
						return nil
					}); err != nil {
						a.Toast("Save mode failed: " + err.Error())
						return
					}
					if ag != nil {
						a.changeMode(ag, val)
					} else {
						a.Toast("Default mode: " + val)
					}
				},
			})
		}
		return items

	case configPageEffort:
		curEffort := na.ReasoningEffort
		if ag != nil {
			curEffort = ag.Snapshot().ReasoningEffort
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
		items := make([]configItem, 0, len(options))
		for _, opt := range options {
			val := opt.id
			lbl := opt.label
			badge, bStyle := "", ""
			if val == curEffort {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     opt.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.applyEffortPreference(ag, val) },
			})
		}
		return items

	case configPageThinking:
		curTD := na.UI.EffectiveThinkingDisplay()
		if ag != nil {
			if td := ag.Snapshot().ThinkingDisplay; td != "" {
				curTD = td
			}
		}
		options := []struct {
			id, detail string
		}{
			{config.ThinkingDisplayStreamCollapse, "Show compact 6-line live preview while thinking, then auto-fold"},
			{config.ThinkingDisplayExpanded, "Keep thinking chains expanded both during and after streaming"},
			{config.ThinkingDisplayCollapsed, "Keep thinking chains collapsed to a single summary line"},
			{config.ThinkingDisplayHidden, "Hide thinking chains from transcript"},
		}
		items := make([]configItem, 0, len(options))
		for _, opt := range options {
			val := opt.id
			lbl := val
			badge, bStyle := "", ""
			if val == curTD {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     opt.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.applyThinkingDisplayPreference(ag, val) },
			})
		}
		return items

	case configPageModel:
		activePID, _, activeModel := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
		if ag != nil {
			if snap := ag.Snapshot(); snap.IsNative && snap.ProviderID != "" {
				activePID, activeModel = snap.ProviderID, snap.Model
			}
		}
		var items []configItem
		for _, pid := range config.SortedProviderIDs(providers) {
			pc := providers[pid]
			if pc.Disabled {
				continue
			}
			models := append([]config.ModelConfig(nil), pc.Models...)
			include := func(id string, ctxWin int) {
				if id == "" {
					return
				}
				for _, m := range models {
					if strings.EqualFold(m.ID, id) {
						return
					}
				}
				models = append(models, config.ModelConfig{ID: id, ContextWindow: ctxWin})
			}
			include(pc.DefaultModel, 0)
			if activePID == pid {
				include(activeModel, 0)
			}
			for _, catID := range catalogModelsForProvider(pid, pc.Kind) {
				include(catID, 0)
			}
			if pid == v.remotePID {
				for _, rm := range v.remoteModels {
					include(rm.ID, rm.ContextWindow)
				}
			}
			_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
			badge, bStyle := "no key", "muted"
			if keySrc != "" {
				badge, bStyle = "ready", "success"
			} else if pid == "ollama" {
				badge, bStyle = "local", "accent"
			}
			for _, mod := range models {
				pID, mID := pid, mod.ID
				if mID == "" {
					continue
				}
				lbl := pID + " / " + mID
				rowBadge, rowStyle := badge, bStyle
				if pID == activePID && mID == activeModel {
					lbl = "* " + lbl
					rowBadge, rowStyle = "active", "success"
				}
				detail := pc.EffectiveName(pID)
				win := mod.ContextWindow
				if win == 0 {
					win = llm.KnownContextWindow(mID, pc, na.ContextWindow)
				}
				if win > 0 {
					detail = fmt.Sprintf("%s · %s", formatCompactTokens(win), detail)
				}
				items = append(items, configItem{
					label:      lbl,
					detail:     detail,
					badge:      rowBadge,
					badgeStyle: rowStyle,
					action: func() {
						if ag != nil {
							if err := ag.SetNativeProviderModel(pID, mID); err != nil {
								a.Toast(err.Error())
								return
							}
						}
						_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.DefaultProvider = pID
							c.DefaultModel = mID
							return nil
						})
						a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
					},
				})
			}
		}
		targetPID := fallback(activePID, "anthropic")
		items = append(items,
			configItem{
				label:      "↻ Fetch live models from " + targetPID + " API…",
				detail:     "Discover latest models dynamically via /models endpoint",
				badge:      "Live",
				badgeStyle: "accent",
				action:     func() { a.fetchConfigPaneModels(paneID, targetPID) },
			},
			configItem{
				label:      "+ Enter custom model ID…",
				detail:     "Add and switch to any model ID for " + targetPID,
				badge:      "Custom",
				badgeStyle: "accent",
				action:     func() { a.startConfigCustomModelEdit(v, ag, targetPID) },
			},
		)
		return items

	case configPageAPIKeys:
		var items []configItem
		for _, pid := range config.SortedProviderIDs(providers) {
			pID := pid
			pc := providers[pid]
			if pc.Disabled {
				continue
			}
			_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
			badge, bStyle := "missing", "muted"
			if keySrc != "" {
				badge, bStyle = keySrc, "success"
			} else if pID == "ollama" {
				badge, bStyle = "local", "accent"
			}
			items = append(items, configItem{
				label:      pID,
				detail:     pc.EffectiveName(pID),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					v.edit = &configInlineEdit{
						title:       "API Key for " + pID,
						placeholder: "Paste API key (empty clears saved key)…",
						secret:      true,
						onSubmit: func(raw string) bool {
							key := strings.TrimSpace(raw)
							if a.cfg.FilePath == "" {
								a.cfg.FilePath = config.Path()
							}
							if a.cfg.AgentSecrets == nil {
								a.cfg.AgentSecrets = map[string]string{}
							}
							if key == "" {
								delete(a.cfg.AgentSecrets, pID)
							} else {
								a.cfg.AgentSecrets[pID] = key
							}
							if err := config.SaveAgentSecrets(a.cfg.FilePath, a.cfg.AgentSecrets); err != nil {
								a.Toast("Save key failed: " + err.Error())
								return false
							}
							a.mgr.UpdateConfig(a.cfg)
							a.notifyConfigChanged(a.cfg.FilePath)
							if key == "" {
								a.Toast("Cleared saved API key for " + pID)
							} else {
								a.Toast("Saved API key for " + pID + " (applied live)")
							}
							return true
						},
					}
				},
			})
		}
		return items

	case configPageEndpoints:
		navGlyph := "›"
		if a.ascii {
			navGlyph = ">"
		}
		var items []configItem
		for _, pid := range config.SortedProviderIDs(providers) {
			pID := pid
			pc := providers[pid]
			badge, bStyle := pc.Kind+" "+navGlyph, "muted"
			if pc.Disabled {
				badge, bStyle = "disabled", "muted"
			}
			detail := pc.BaseURL
			if detail == "" {
				detail = "(default endpoint)"
			}
			if pc.AllowInsecureHTTP {
				detail += " · http-ok"
			}
			items = append(items, configItem{
				label:      pID + " — " + pc.EffectiveName(pID),
				detail:     detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID}) },
			})
		}
		return items

	case configPageProviderDetail:
		pID := cur.providerID
		pc := providers[pID]
		return []configItem{
			{
				label:      "Edit BaseURL",
				detail:     fallback(pc.BaseURL, "(default endpoint)"),
				badge:      "Edit",
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "BaseURL for " + pID,
						placeholder: "https://api.example.com/v1 (empty resets)",
						value:       pc.BaseURL,
						onSubmit: func(val string) bool {
							val = strings.TrimSpace(val)
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if c.Providers == nil {
									c.Providers = config.DefaultNativeAgentProviders()
								}
								curPC := c.Providers[pID]
								if curPC.Kind == "" {
									curPC = pc
								}
								curPC.BaseURL = val
								c.Providers[pID] = curPC
								return nil
							}); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							a.Toast("Updated BaseURL for " + pID)
							return true
						},
					}
				},
			},
			{
				label:      "Allow Insecure HTTP (LAN / Self-hosted)",
				detail:     "Permit plain http:// to non-localhost endpoints (e.g. LAN Ollama/vLLM)",
				badge:      boolBadge(pc.AllowInsecureHTTP),
				badgeStyle: boolBadgeStyle(pc.AllowInsecureHTTP),
				action: func() {
					next := !pc.AllowInsecureHTTP
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						if c.Providers == nil {
							c.Providers = config.DefaultNativeAgentProviders()
						}
						curPC := c.Providers[pID]
						if curPC.Kind == "" {
							curPC = pc
						}
						curPC.AllowInsecureHTTP = next
						c.Providers[pID] = curPC
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("%s allowInsecureHTTP: %s", pID, boolBadge(next)))
				},
			},
			{
				label:      "Add & Switch to Custom Model ID…",
				detail:     "Use any model ID supported by " + pID,
				badge:      "Custom",
				badgeStyle: "accent",
				action:     func() { a.startConfigCustomModelEdit(v, ag, pID) },
			},
			{
				label:      "Fetch Live Models from Provider API",
				detail:     "Query /models endpoint and open Model list",
				badge:      "Live",
				badgeStyle: "accent",
				action: func() {
					v.push(configPageFrame{kind: configPageModel})
					a.fetchConfigPaneModels(paneID, pID)
				},
			},
		}

	case configPageSafety:
		sens := na.EffectiveSensitiveFilePolicy()
		ctxLbl := "auto"
		if na.ContextWindow > 0 {
			ctxLbl = formatCompactTokens(na.ContextWindow)
		}
		outLbl := "auto"
		if na.MaxOutputTokens > 0 {
			outLbl = formatCompactTokens(na.MaxOutputTokens)
		}
		stepLbl := "unlimited"
		if na.MaxStepsPerTurn > 0 {
			stepLbl = strconv.Itoa(na.MaxStepsPerTurn)
		}
		costLbl := "unlimited"
		if na.MaxCostUSDPerTurn > 0 {
			costLbl = fmt.Sprintf("$%.2f", na.MaxCostUSDPerTurn)
		}
		timeoutLbl := fmt.Sprintf("%ds", na.EffectivePermissionTimeoutSec())
		thresholdPct := int(na.EffectiveCompactionThreshold()*100 + 0.5)
		subagentLbl := "inherit"
		if na.SubagentProvider != "" && na.SubagentModel != "" {
			subagentLbl = na.SubagentProvider + "/" + na.SubagentModel
		} else if na.SubagentModel != "" {
			subagentLbl = na.SubagentModel
		} else if na.SubagentProvider != "" {
			subagentLbl = na.SubagentProvider
		}
		return []configItem{
			{
				label:      "Auto-Compact Context",
				detail:     fmt.Sprintf("Automatically summarize history at %d%% context", thresholdPct),
				badge:      boolBadge(na.EffectiveAutoCompact()),
				badgeStyle: boolBadgeStyle(na.EffectiveAutoCompact()),
				action: func() {
					next := !na.EffectiveAutoCompact()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = &next; return nil })
					a.Toast("Auto-Compact: " + boolBadge(next))
				},
			},
			{
				label:      "Compaction Threshold (%)",
				detail:     "Context occupancy threshold for auto-compaction (40..95%, default 80%)",
				badge:      fmt.Sprintf("%d%%", thresholdPct),
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Compaction Threshold (%)",
						placeholder: "40..95 (e.g. 80) or 0.40..0.95; empty resets to 80%",
						value:       strconv.Itoa(thresholdPct),
						onSubmit: func(val string) bool {
							raw := strings.TrimSuffix(strings.TrimSpace(val), "%")
							if raw == "" {
								if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = 0; return nil }); err != nil {
									a.Toast("Save failed: " + err.Error())
									return false
								}
								a.Toast("Compaction threshold reset to default (80%)")
								return true
							}
							f, err := strconv.ParseFloat(raw, 64)
							if err != nil {
								a.Toast("Enter a percentage between 40 and 95 (or 0.40..0.95)")
								return false
							}
							if f > 1 {
								f = f / 100.0
							}
							if f < 0.40 || f > 0.95 {
								a.Toast("Threshold must be between 40% and 95%")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.CompactionThreshold = f; return nil }); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("Compaction threshold: %.0f%%", f*100))
							return true
						},
					}
				},
			},
			{
				label:      "Background Compaction",
				detail:     "Prepare context summaries asynchronously before hitting the threshold",
				badge:      boolBadge(na.BackgroundCompaction),
				badgeStyle: boolBadgeStyle(na.BackgroundCompaction),
				action: func() {
					next := !na.BackgroundCompaction
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.BackgroundCompaction = next; return nil }); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Background compaction: " + boolBadge(next))
				},
			},
			{
				label:      "Enable Repo Map",
				detail:     "Include compact codebase symbol map in Native Agent context",
				badge:      boolBadge(na.EffectiveEnableRepoMap()),
				badgeStyle: boolBadgeStyle(na.EffectiveEnableRepoMap()),
				action: func() {
					next := !na.EffectiveEnableRepoMap()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = &next; return nil })
					a.Toast("Repo Map: " + boolBadge(next))
				},
			},
			{
				label:      "Sandbox Commands",
				detail:     "Restrict shell execution to workspace sandbox where supported",
				badge:      boolBadge(na.SandboxCommands),
				badgeStyle: boolBadgeStyle(na.SandboxCommands),
				action: func() {
					next := !na.SandboxCommands
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = next; return nil })
					a.Toast("Sandbox Commands: " + boolBadge(next))
				},
			},
			{
				label:      "Require Command Permission",
				detail:     "Prompt before running shell commands in auto mode",
				badge:      boolBadge(na.EffectiveRequireCommandPermission()),
				badgeStyle: boolBadgeStyle(na.EffectiveRequireCommandPermission()),
				action: func() {
					next := !na.EffectiveRequireCommandPermission()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = &next; return nil })
					a.Toast("Command Permission: " + boolBadge(next))
				},
			},
			{
				label:      "Sensitive File Policy",
				detail:     "Cycle confirm → block → allow for .env / secrets / SSH files",
				badge:      sens,
				badgeStyle: "accent",
				action: func() {
					next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
					if next == "" {
						next = "confirm"
					}
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = next; return nil })
					a.Toast("Sensitive File Policy: " + next)
				},
			},
			{
				label:      "Context Window Override",
				detail:     "0 = use model default (or 8192..2000000 tokens)",
				badge:      ctxLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Context Window Override",
						placeholder: "0 = auto, or e.g. 200000, 1000000",
						value:       strconv.Itoa(na.ContextWindow),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || (n != 0 && (n < 8192 || n > 2_000_000)) {
								a.Toast("Enter 0 (auto) or an integer between 8192 and 2000000")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.ContextWindow = n; return nil }); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							if n == 0 {
								a.Toast("Context window override cleared (using model default)")
							} else {
								a.Toast("Context window override: " + formatCompactTokens(n))
							}
							return true
						},
					}
				},
			},
			{
				label:      "Max Output Tokens Override",
				detail:     "0 = use model default (or 256..200000 tokens)",
				badge:      outLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Max Output Tokens Override",
						placeholder: "0 = auto, or e.g. 8192, 16384",
						value:       strconv.Itoa(na.MaxOutputTokens),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || (n != 0 && (n < 256 || n > 200_000)) {
								a.Toast("Enter 0 (auto) or an integer between 256 and 200000")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxOutputTokens = n; return nil }); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							if n == 0 {
								a.Toast("Max output tokens reset to model default")
							} else {
								a.Toast("Max output tokens: " + formatCompactTokens(n))
							}
							return true
						},
					}
				},
			},
			{
				label:      "Max Steps per Turn",
				detail:     "0 = unlimited (pause turn after N LLM steps)",
				badge:      stepLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Max Steps per Turn",
						placeholder: "0 for unlimited (e.g. 25, 50, 100)",
						value:       strconv.Itoa(na.MaxStepsPerTurn),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
								a.Toast("Enter an integer between 0 and 10000")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = n; return nil })
							a.Toast(fmt.Sprintf("Max steps per turn: %d", n))
							return true
						},
					}
				},
			},
			{
				label:      "Max Cost (USD) per Turn",
				detail:     "0 = unlimited (pause turn when estimated cost exceeds limit)",
				badge:      costLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Max Cost USD per Turn",
						placeholder: "0 for unlimited (e.g. 0.50, 2.00)",
						value:       fmt.Sprintf("%.2f", na.MaxCostUSDPerTurn),
						onSubmit: func(val string) bool {
							f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
							if err != nil || f < 0 || f > 1000 {
								a.Toast("Enter a number between 0 and 1000")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = f; return nil })
							a.Toast(fmt.Sprintf("Max cost per turn: $%.2f", f))
							return true
						},
					}
				},
			},
			{
				label:      "Permission Prompt Timeout (sec)",
				detail:     "0 = default 600s; 30..3600s auto-cancels unanswered prompts",
				badge:      timeoutLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Permission Timeout (seconds)",
						placeholder: "0 = default 600s (or 30..3600)",
						value:       strconv.Itoa(na.PermissionTimeoutSec),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || n < 0 || n > 3600 {
								a.Toast("Enter seconds between 0 and 3600")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = n; return nil })
							a.Toast(fmt.Sprintf("Permission timeout: %ds", n))
							return true
						},
					}
				},
			},
			{
				label:      "Subagent Model Override",
				detail:     "Optional faster/cheaper provider/model for subagents (empty inherits main model)",
				badge:      subagentLbl,
				badgeStyle: "muted",
				action: func() {
					curVal := ""
					if na.SubagentProvider != "" && na.SubagentModel != "" {
						curVal = na.SubagentProvider + "/" + na.SubagentModel
					} else if na.SubagentModel != "" {
						curVal = na.SubagentModel
					}
					v.edit = &configInlineEdit{
						title:       "Subagent Model (provider/model or model)",
						placeholder: "e.g. anthropic/claude-haiku-4-5 (empty clears)",
						value:       curVal,
						onSubmit: func(val string) bool {
							raw := strings.TrimSpace(val)
							var sp, sm string
							if raw != "" {
								if slash := strings.IndexByte(raw, '/'); slash > 0 {
									sp = strings.TrimSpace(raw[:slash])
									sm = strings.TrimSpace(raw[slash+1:])
								} else {
									sm = raw
								}
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								c.SubagentProvider = sp
								c.SubagentModel = sm
								return nil
							}); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							if raw == "" {
								a.Toast("Subagent model reset to inherit main model")
							} else {
								a.Toast("Subagent model: " + raw)
							}
							return true
						},
					}
				},
			},
		}

	case configPageAgents:
		return a.buildAgentsConfigItems(v)

	case configPageAgentDetail:
		return a.buildAgentDetailConfigItems(v, cur.agentID)

	case configPageHooks:
		return a.buildHooksConfigItems(v)

	case configPageMCP:
		return a.buildMCPConfigItems(v)

	case configPageSkills:
		return a.buildSkillsConfigItems(v)

	case configPageTheme:
		presets := config.ThemePresets()
		items := make([]configItem, 0, len(presets))
		for _, pr := range presets {
			name := pr.Theme.Name
			lbl := pr.Label
			badge, bStyle := pr.Tone(), "muted"
			if strings.EqualFold(name, a.cfg.Theme.Name) {
				lbl = "* " + lbl
				badge, bStyle = "active", "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     pr.Description,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.SetTheme(name, true) },
			})
		}
		return items

	case configPageSessions:
		if v.sessionsLoading && !v.sessionsDone {
			return []configItem{{label: spinnerGlyph(a.animFrame, a.ascii) + " Loading saved sessions" + a.ellipsis(), detail: "Reading workspace session history"}}
		}
		if v.sessionsErr != "" {
			return []configItem{{label: "Failed to list sessions", detail: v.sessionsErr, badge: "error", badgeStyle: "warning"}}
		}
		if len(v.sessions) == 0 {
			return []configItem{{label: "No saved sessions in this workspace", detail: "Start a conversation in dodo to save history"}}
		}
		items := make([]configItem, 0, len(v.sessions))
		for _, s := range v.sessions {
			sid := s.SessionID
			title := s.Title
			if title == "" {
				title = s.PreviewSnippet
			}
			if title == "" {
				title = sid
			}
			detail := fmt.Sprintf("%s%s%d msg(s)%s%s", s.UpdatedAt.Local().Format("01-02 15:04"), a.dotSep(), s.MessageCount, a.dotSep(), s.Model)
			items = append(items, configItem{
				label:      a.fit(title, 48),
				detail:     detail,
				badge:      s.Mode,
				badgeStyle: "muted",
				action: func() {
					a.resumeSessionAsync(ag, sid)
				},
			})
		}
		return items
	}
	return nil
}

func boolBadgeStyle(v bool) string {
	if v {
		return "success"
	}
	return "muted"
}

func (a *App) rootHooksSummaryItem(v *configPaneView, navGlyph string) configItem {
	badge := "Hooks"
	bStyle := "muted"
	lifecycleCount := len(a.cfg.NativeAgent.Hooks)
	if v.harnessesDone {
		hooked, detected, needsRepair := 0, 0, 0
		for _, h := range v.harnesses {
			if h.Hooked {
				hooked++
				if h.NeedsRepair {
					needsRepair++
				}
			}
			if h.Detected {
				detected++
			}
		}
		switch {
		case needsRepair > 0:
			badge = fmt.Sprintf("%d hooked · repair", hooked)
			bStyle = "warning"
		case hooked > 0:
			badge = fmt.Sprintf("%d hooked", hooked)
			bStyle = "success"
		case detected > 0:
			badge = fmt.Sprintf("%d detected", detected)
			bStyle = "accent"
		}
	}
	if lifecycleCount > 0 {
		ruleStr := fmt.Sprintf("%d rule", lifecycleCount)
		if lifecycleCount > 1 {
			ruleStr += "s"
		}
		if badge == "Hooks" {
			badge = ruleStr
			bStyle = "accent"
		} else {
			badge += " · " + ruleStr
		}
	}
	return configItem{
		label:      "Agent Hooks (Harnesses)",
		detail:     "External harnesses (Claude, Gemini, Codex, Cursor, OpenCode, Pi, AGY) & dodo lifecycle hooks",
		badge:      badge + " " + navGlyph,
		badgeStyle: bStyle,
		action: func() {
			a.refreshConfigHarnessesAsync(v)
			v.push(configPageFrame{kind: configPageHooks})
		},
	}
}

func (a *App) buildHooksConfigItems(v *configPaneView) []configItem {
	if !v.harnessesDone && !v.harnessesLoading {
		a.refreshConfigHarnessesAsync(v)
	}
	scope := "user"
	scopeDetail := "Global user settings (~/.claude, ~/.gemini, ~/.codex, ~/.cursor, ~/.pi, ~/.config/opencode) · Enter toggles project"
	if v.hookProjectScope {
		scope = "project"
		wsRoot := "."
		if ws := a.mgr.ActiveWorkspace(); ws != nil && ws.Root != "" {
			wsRoot = shortenHomePath(ws.Root)
		}
		scopeDetail = fmt.Sprintf("Project-local settings (%s) · Enter toggles user", wsRoot)
	}

	items := []configItem{
		{
			label:      "Hook Install Scope",
			detail:     scopeDetail,
			badge:      scope,
			badgeStyle: "accent",
			action: func() {
				v.hookProjectScope = !v.hookProjectScope
				a.refreshConfigHarnessesAsync(v)
				nextScope := "user"
				if v.hookProjectScope {
					nextScope = "project"
				}
				a.Toast("Hook scope: " + nextScope)
			},
		},
	}

	pendingInstall := 0
	hookedCount := 0
	repairCount := 0
	for _, h := range v.harnesses {
		st := h
		if st.SupportsHook {
			if st.Hooked {
				hookedCount++
				if st.NeedsRepair {
					repairCount++
				}
			} else if st.Detected {
				pendingInstall++
			}
			lbl := st.Name
			badge := "install"
			bStyle := "accent"
			if st.Hooked && st.NeedsRepair {
				lbl = "! " + lbl
				badge = "needs repair · manage"
				bStyle = "warning"
			} else if st.Hooked {
				lbl = "* " + lbl
				badge = "hooked · uninstall"
				bStyle = "success"
			} else if !st.Detected {
				badge = "not found · install"
				bStyle = "muted"
			}
			var parts []string
			if st.Hooked && st.NeedsRepair && len(st.HookIssues) > 0 {
				parts = append(parts, st.HookIssues[0])
			} else {
				switch {
				case st.BinaryPath != "":
					parts = append(parts, "installed: "+shortenHomePath(st.BinaryPath))
				case st.ConfigDirHit:
					parts = append(parts, "config dir found")
				default:
					parts = append(parts, "not found in PATH")
				}
			}
			if st.SettingsPath != "" {
				parts = append(parts, a.formatHookDisplayPath(st.SettingsPath))
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     strings.Join(parts, " · "),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if st.SettingsPath == "" {
						a.Toast("Could not resolve settings path for " + st.Name)
						return
					}
					if st.Hooked && st.NeedsRepair {
						a.openManageRepairHookModal(v, st, scope)
						return
					}
					if st.Hooked {
						a.confirmUninstallSingleHook(v, st, scope)
						return
					}
					a.installSingleHook(v, st)
				},
			})
			continue
		}

		// Detected non-hookable external CLI harness (e.g. OpenCode, Goose, Aider, Antigravity)
		detail := shortenHomePath(st.BinaryPath)
		if st.Note != "" {
			if detail != "" {
				detail += " · " + st.Note
			} else {
				detail = st.Note
			}
		}
		items = append(items, configItem{
			label:      st.Name + " (CLI)",
			detail:     detail,
			badge:      "detected",
			badgeStyle: "muted",
			action: func() {
				if st.ACPAgentID != "" {
					a.Toast(fmt.Sprintf("%s detected — use /agent %s or dodo hook emit --agent %s", st.Name, st.ACPAgentID, st.ID))
					return
				}
				a.Toast(fmt.Sprintf("%s detected (%s)", st.Name, shortenHomePath(st.BinaryPath)))
			},
		})
	}

	if repairCount > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("! Repair Outdated Hooks (%d)", repairCount),
			detail:     fmt.Sprintf("Upgrade invalid matchers & resolve dodo binary path in %s scope", scope),
			badge:      "Repair All",
			badgeStyle: "warning",
			action: func() {
				bin, resolved := config.ResolveDodoBinary("")
				repaired, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Hooked || !st.NeedsRepair || st.SettingsPath == "" {
						continue
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						failed++
					} else {
						repaired++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Repaired %d hook(s), %d failed", repaired, failed))
				} else if !resolved {
					a.Toast(fmt.Sprintf("Repaired %d hook(s) (warning: %q not in PATH)", repaired, bin))
				} else {
					a.Toast(fmt.Sprintf("Repaired %d harness hook(s) using %s", repaired, shortenHomePath(bin)))
				}
			},
		})
	}

	if pendingInstall > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("+ Install Hooks for All Detected (%d)", pendingInstall),
			detail:     fmt.Sprintf("Install Dodo hooks for all detected harnesses in %s scope", scope),
			badge:      "Install All",
			badgeStyle: "accent",
			action: func() {
				bin, resolved := config.ResolveDodoBinary("")
				installed, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Detected || st.Hooked || st.SettingsPath == "" {
						continue
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						failed++
					} else {
						installed++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Installed %d hook(s), %d failed", installed, failed))
				} else if !resolved {
					a.Toast(fmt.Sprintf("Installed hooks for %d harness(es) (warning: %q not in PATH)", installed, bin))
				} else {
					a.Toast(fmt.Sprintf("Installed hooks for %d detected harness(es)", installed))
				}
			},
		})
	}
	if hookedCount > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("▶ Test Installed Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Verify config schema, dodo binary path, and daemon status in %s scope", scope),
			badge:      "Test",
			badgeStyle: "accent",
			action: func() {
				var hooked []config.ExternalHarnessStatus
				for _, st := range v.harnesses {
					if st.SupportsHook && st.Hooked {
						hooked = append(hooked, st)
					}
				}
				a.openHookDiagnosticsModal(v, hooked)
			},
		})
		items = append(items, configItem{
			label:      fmt.Sprintf("× Uninstall All Dodo Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Preview & confirm removing Dodo hooks from all hooked harnesses (%s scope)", scope),
			badge:      "Uninstall All",
			badgeStyle: "warning",
			action: func() {
				a.confirmUninstallAllHooks(v, scope)
			},
		})
	}
	items = append(items, configItem{
		label:      "↻ Rescan Installed Harnesses",
		detail:     "Re-probe PATH, extraPaths, and hook settings files on this machine",
		badge:      "Rescan",
		badgeStyle: "muted",
		action: func() {
			a.refreshConfigHarnesses(v)
			det, hk, rep := 0, 0, 0
			for _, st := range v.harnesses {
				if st.Detected {
					det++
				}
				if st.Hooked {
					hk++
					if st.NeedsRepair {
						rep++
					}
				}
			}
			if rep > 0 {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked (%d need repair)", det, hk, rep))
			} else {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked", det, hk))
			}
		},
	})

	// Show configured config.json lifecycle hooks (nativeAgent.hooks) with full management.
	for i, hk := range a.cfg.NativeAgent.Hooks {
		idx := i
		h := hk
		tool := h.MatchTool
		if tool == "" {
			tool = "*"
		}
		cmdSummary := h.Command
		if len(h.Args) > 0 {
			cmdSummary += " " + strings.Join(h.Args, " ")
		}
		detail := fmt.Sprintf("%s · %ds", cmdSummary, h.EffectiveTimeoutSec())
		items = append(items, configItem{
			label:      fmt.Sprintf("[dodo] %s (%s)", h.Event, tool),
			detail:     detail,
			badge:      boolBadge(!h.Disabled),
			badgeStyle: boolBadgeStyle(!h.Disabled),
			action: func() {
				a.openManageLifecycleHookModal(v, idx, h)
			},
		})
	}
	items = append(items, configItem{
		label:      "+ Add Dodo Lifecycle Hook…",
		detail:     "Create a PreToolUse / PostToolUse / PostEdit / Stop shell hook in config.json",
		badge:      "Add Hook",
		badgeStyle: "accent",
		action: func() {
			a.openAddLifecycleHookModal(v)
		},
	})
	return items
}

func (a *App) openAddLifecycleHookModal(v *configPaneView) {
	events := []struct {
		id, detail string
	}{
		{"PreToolUse", "Run before a Native Agent tool executes"},
		{"PostToolUse", "Run after a Native Agent tool finishes"},
		{"PostEdit", "Run after file edits (e.g. gofmt / prettier / linter)"},
		{"Stop", "Run when a Native Agent turn finishes"},
	}
	items := make([]ModalItem, 0, len(events))
	for _, ev := range events {
		eventID := ev.id
		items = append(items, ModalItem{
			Label:  eventID,
			Detail: ev.detail,
			Action: func() {
				v.edit = &configInlineEdit{
					title:       "Hook Command (" + eventID + ")",
					placeholder: `e.g. gofmt -w $DODO_FILE  or  "/path/with space/hook.sh" "--dir" "/tmp/My Project"`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							a.Toast(err.Error())
							return false
						}
						if len(fields) == 0 || strings.TrimSpace(fields[0]) == "" {
							a.Toast("Enter a command to execute")
							return false
						}
						hk := config.AgentHookConfig{
							Event:   eventID,
							Command: fields[0],
							Args:    fields[1:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Hooks = append(c.Hooks, hk)
							return nil
						}); err != nil {
							a.Toast("Save hook failed: " + err.Error())
							return false
						}
						a.Toast("Added lifecycle hook: " + eventID)
						return true
					},
				}
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Add Dodo Lifecycle Hook",
		Placeholder: "Select hook event…",
		Hint:        "Enter chooses event · Esc cancels",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) openManageLifecycleHookModal(v *configPaneView, idx int, h config.AgentHookConfig) {
	tool := fallback(h.MatchTool, "*")
	argsJSON := formatArgsJSON(h.Args)
	cmdLine := h.Command
	if len(h.Args) > 0 {
		cmdLine += " " + argsJSON
	}
	toggleLbl := "Disable Hook"
	if h.Disabled {
		toggleLbl = "Enable Hook"
	}
	a.openModal(&Modal{
		Title: fmt.Sprintf("Lifecycle Hook: %s (%s)", h.Event, tool),
		BodyLines: []string{
			"Command: " + fallback(h.Command, "(unset)"),
			"Args:    " + argsJSON,
			fmt.Sprintf("Matcher: %s · Timeout: %ds · Status: %s", tool, h.EffectiveTimeoutSec(), boolBadge(!h.Disabled)),
		},
		Hint: "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  toggleLbl,
				Detail: "Switch this lifecycle hook ON / OFF in config.json",
				Badge:  boolBadge(h.Disabled),
				Action: func() {
					nextDisabled := !h.Disabled
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						if idx < 0 || idx >= len(c.Hooks) {
							return fmt.Errorf("hook index %d out of range", idx)
						}
						c.Hooks[idx].Disabled = nextDisabled
						return nil
					}); err != nil {
						a.Toast("Save hook failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("Hook %s: %s", h.Event, boolBadge(!nextDisabled)))
				},
			},
			{
				Label:  "Edit Command…",
				Detail: fallback(h.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "Hook Command (" + h.Event + ")",
						placeholder: "Executable path or command name",
						value:       h.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								a.Toast("Command is required")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Command = cmd
								return nil
							}); err != nil {
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook command")
							return true
						},
					}
				},
			},
			{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "Hook Arguments (" + h.Event + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].Args = args
								return nil
							}); err != nil {
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook arguments")
							return true
						},
					}
				},
			},
			{
				Label:  "Edit Tool Matcher…",
				Detail: "Exact tool name (e.g. Bash, Write, Edit) or * for all tools",
				Badge:  tool,
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "Tool Matcher (" + h.Event + ")",
						placeholder: "* or tool name (empty = all)",
						value:       h.MatchTool,
						onSubmit: func(raw string) bool {
							m := strings.TrimSpace(raw)
							if m == "*" {
								m = ""
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].MatchTool = m
								return nil
							}); err != nil {
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast("Updated hook matcher: " + fallback(m, "*"))
							return true
						},
					}
				},
			},
			{
				Label:  "Edit Timeout (sec)…",
				Detail: "0 = default 15s (1..120s)",
				Badge:  fmt.Sprintf("%ds", h.EffectiveTimeoutSec()),
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "Hook Timeout (seconds)",
						placeholder: "0 = default 15s (1..120)",
						value:       strconv.Itoa(h.TimeoutSec),
						onSubmit: func(raw string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(raw))
							if err != nil || n < 0 || n > 120 {
								a.Toast("Enter seconds between 0 and 120")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks[idx].TimeoutSec = n
								return nil
							}); err != nil {
								a.Toast("Save hook failed: " + err.Error())
								return false
							}
							a.Toast(fmt.Sprintf("Hook timeout: %ds", n))
							return true
						},
					}
				},
			},
			{
				Label:  "Delete Hook…",
				Detail: "Remove this hook from nativeAgent.hooks in config.json",
				Badge:  "Delete",
				Action: func() {
					a.openConfirmDetailsModal(
						"Delete Lifecycle Hook?",
						[]string{
							fmt.Sprintf("Event:   %s (%s)", h.Event, tool),
							fmt.Sprintf("Command: %s", cmdLine),
						},
						"Yes, delete hook",
						func() {
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if idx < 0 || idx >= len(c.Hooks) {
									return fmt.Errorf("hook index %d out of range", idx)
								}
								c.Hooks = append(c.Hooks[:idx], c.Hooks[idx+1:]...)
								return nil
							}); err != nil {
								a.Toast("Delete hook failed: " + err.Error())
								return
							}
							a.Toast("Deleted lifecycle hook: " + h.Event)
						},
					)
				},
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) buildGeneralConfigItems(v *configPaneView) []configItem {
	navGlyph := "›"
	if a.ascii {
		navGlyph = ">"
	}
	defaultAgent := fallback(a.cfg.DefaultAgent, config.NativeAgentID)
	iconMode := fallback(a.cfg.ActivityIcons, "auto")
	review := a.cfg.AgentReview
	viewMode := review.EffectiveViewMode()

	wsRoot := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		wsRoot = filepath.Clean(ws.Root)
	}
	wsTrusted := false
	for _, tf := range a.cfg.TrustedFolders {
		if filepath.Clean(tf) == wsRoot && wsRoot != "" {
			wsTrusted = true
			break
		}
	}
	trustDetail := fmt.Sprintf("%d trusted folder(s) in config.json", len(a.cfg.TrustedFolders))
	if wsRoot != "" {
		trustDetail = fmt.Sprintf("%s (%d total)", shortenHomePath(wsRoot), len(a.cfg.TrustedFolders))
	}

	extraSummary := "none"
	if len(a.cfg.ExtraPaths) > 0 {
		extraSummary = fmt.Sprintf("%d dir(s)", len(a.cfg.ExtraPaths))
	}
	toolsSummary := "none"
	if len(a.cfg.Tools) > 0 {
		toolsSummary = fmt.Sprintf("%d override(s)", len(a.cfg.Tools))
	}

	return []configItem{
		{
			label:      "Default Agent",
			detail:     "Agent launched in new workspaces & Agent panes (dodo or ACP agent)",
			badge:      defaultAgent + " " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.push(configPageFrame{kind: configPageDefaultAgent}) },
		},
		{
			label:      "Activity Icons",
			detail:     "Glyph set for UI chrome & badges (auto | nerd | unicode | ascii)",
			badge:      iconMode + " " + navGlyph,
			badgeStyle: "accent",
			action:     func() { v.push(configPageFrame{kind: configPageActivityIcons}) },
		},
		{
			label:      "Mouse Capture",
			detail:     "Enable terminal mouse clicks, wheel scrolling & drag-to-resize",
			badge:      boolBadge(a.cfg.MouseCapture),
			badgeStyle: boolBadgeStyle(a.cfg.MouseCapture),
			action: func() {
				next := !a.cfg.MouseCapture
				if err := a.persistMouseCapture(next); err != nil {
					a.Toast("Save mouseCapture failed: " + err.Error())
					return
				}
				a.Toast("Mouse capture: " + boolBadge(next))
			},
		},
		{
			label:      "Desktop Notifications",
			detail:     "System terminal alerts via OSC 9/99/777 (auto | always | off)",
			badge:      a.cfg.EffectiveDesktopNotifications(),
			badgeStyle: boolBadgeStyle(a.cfg.EffectiveDesktopNotifications() != "off"),
			action: func() {
				curMode := a.cfg.EffectiveDesktopNotifications()
				next := "always"
				switch curMode {
				case "auto":
					next = "always"
				case "always":
					next = "off"
				default:
					next = "auto"
				}
				if err := a.persistDesktopNotifications(next); err != nil {
					a.ToastWithLevel(ToastError, "Save desktopNotifications failed: "+err.Error(), 4*time.Second)
					return
				}
				a.ToastWithLevel(ToastSuccess, "Desktop notifications: "+next, 3*time.Second)
			},
		},
		{
			label:      "Terminal Scrollback (lines)",
			detail:     "Scrollback buffer size per terminal tab (500..100000, default 10000)",
			badge:      strconv.Itoa(a.cfg.TerminalScrollback),
			badgeStyle: "accent",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Terminal Scrollback (lines)",
					placeholder: "500..100000 (default 10000)",
					value:       strconv.Itoa(a.cfg.TerminalScrollback),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 500 || n > 100000 {
							a.Toast("Enter lines between 500 and 100000")
							return false
						}
						if err := a.persistTerminalScrollback(n); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("Terminal scrollback: %d lines", n))
						return true
					},
				}
			},
		},
		{
			label:      "Default Shell",
			detail:     "Shell binary for Terminal panes (empty resets to system default)",
			badge:      fallback(shortenHomePath(a.cfg.Shell), "default"),
			badgeStyle: "muted",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Default Shell",
					placeholder: "e.g. /bin/zsh, /bin/bash (empty resets)",
					value:       a.cfg.Shell,
					onSubmit: func(val string) bool {
						if err := a.persistShell(val); err != nil {
							a.Toast("Save shell failed: " + err.Error())
							return false
						}
						a.Toast("Default shell: " + a.cfg.Shell)
						return true
					},
				}
			},
		},
		{
			label:      "Extra PATH Directories",
			detail:     "Additional directories searched for CLI tools & external agent harnesses",
			badge:      extraSummary + " " + navGlyph,
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageExtraPaths}) },
		},
		{
			label:      "Tool Path Overrides",
			detail:     "Explicit binary paths for git, rg, gh, or acp:<agent> (config.tools)",
			badge:      toolsSummary + " " + navGlyph,
			badgeStyle: "muted",
			action:     func() { v.push(configPageFrame{kind: configPageTools}) },
		},
		{
			label:      "Diff Review: Default View",
			detail:     "Default diff presentation in Diff Review pane (unified ↔ split)",
			badge:      viewMode,
			badgeStyle: "accent",
			action: func() {
				next := a.cfg.AgentReview
				if viewMode == "split" {
					next.DefaultViewMode = "unified"
				} else {
					next.DefaultViewMode = "split"
				}
				if err := a.persistAgentReview(next); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Diff view mode: " + next.DefaultViewMode)
			},
		},
		{
			label:      "Trust Current Workspace",
			detail:     trustDetail,
			badge:      boolBadge(wsTrusted),
			badgeStyle: boolBadgeStyle(wsTrusted),
			action: func() {
				if wsRoot == "" {
					return
				}
				var next []string
				if wsTrusted {
					for _, tf := range a.cfg.TrustedFolders {
						if filepath.Clean(tf) != wsRoot {
							next = append(next, tf)
						}
					}
				} else {
					next = append(append([]string(nil), a.cfg.TrustedFolders...), wsRoot)
				}
				if err := a.persistTrustedFolders(next); err != nil {
					a.Toast("Save trustedFolders failed: " + err.Error())
					return
				}
				if wsTrusted {
					a.Toast("Removed workspace from trusted folders")
				} else {
					a.Toast("Trusted workspace: " + shortenHomePath(wsRoot))
				}
			},
		},
		{
			label:      "Config File",
			detail:     shortenHomePath(fallback(a.cfg.FilePath, config.Path())),
			badge:      "Reload",
			badgeStyle: "muted",
			action: func() {
				a.reloadConfig(true)
				a.refreshConfigHarnesses(v)
			},
		},
	}
}

func (a *App) buildDefaultAgentConfigItems() []configItem {
	cur := fallback(a.cfg.DefaultAgent, config.NativeAgentID)
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	items := []configItem{
		{
			label:      config.NativeAgentID + " — Built-in Go Agent",
			detail:     "Native multi-provider harness (Anthropic / OpenAI / Gemini / DeepSeek / Ollama)",
			badge:      "Built-in",
			badgeStyle: "muted",
			action: func() {
				if err := a.persistDefaultAgent(config.NativeAgentID); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Default agent: " + config.NativeAgentID)
			},
		},
	}
	if config.SelectsNativeAgent(agents, cur) {
		items[0].label = "* " + items[0].label
		items[0].badge = "active"
		items[0].badgeStyle = "success"
	}
	for _, id := range config.SortedAgentIDs(agents) {
		aid := id
		ac := agents[id]
		if ac.Disabled {
			continue
		}
		lbl := aid + " — " + ac.EffectiveName(aid)
		badge, bStyle := "ACP", "muted"
		if strings.EqualFold(cur, aid) {
			lbl = "* " + lbl
			badge, bStyle = "active", "success"
		}
		items = append(items, configItem{
			label:      lbl,
			detail:     ac.Command,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				if err := a.persistDefaultAgent(aid); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Default agent: " + aid)
			},
		})
	}
	return items
}

func (a *App) buildActivityIconsConfigItems() []configItem {
	cur := fallback(a.cfg.ActivityIcons, "auto")
	options := []struct {
		id, detail string
	}{
		{"auto", "Detect terminal capabilities automatically"},
		{"nerd", "Use Nerd Font icons when supported"},
		{"unicode", "Use standard Unicode box & status glyphs"},
		{"ascii", "Use plain ASCII characters only"},
	}
	items := make([]configItem, 0, len(options))
	for _, opt := range options {
		val := opt.id
		lbl := val
		badge, bStyle := "", ""
		if strings.EqualFold(cur, val) {
			lbl = "* " + lbl
			badge, bStyle = "active", "success"
		}
		items = append(items, configItem{
			label:      lbl,
			detail:     opt.detail,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				if err := a.persistActivityIcons(val); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Activity icons: " + val)
			},
		})
	}
	return items
}

func (a *App) buildExtraPathsConfigItems(v *configPaneView) []configItem {
	items := make([]configItem, 0, len(a.cfg.ExtraPaths)+1)
	for i, dir := range a.cfg.ExtraPaths {
		idx := i
		d := dir
		items = append(items, configItem{
			label:      shortenHomePath(d),
			detail:     "Press Enter to remove from extraPaths",
			badge:      "Remove",
			badgeStyle: "warning",
			action: func() {
				next := make([]string, 0, len(a.cfg.ExtraPaths)-1)
				for j, p := range a.cfg.ExtraPaths {
					if j != idx {
						next = append(next, p)
					}
				}
				if err := a.persistExtraPaths(next); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.refreshConfigHarnesses(v)
				a.Toast("Removed extraPath: " + shortenHomePath(d))
			},
		})
	}
	items = append(items, configItem{
		label:      "+ Add Directory to extraPaths…",
		detail:     "Add a bin directory (e.g. ~/.local/bin, /opt/homebrew/bin) for CLI & harness discovery",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.edit = &configInlineEdit{
				title:       "Add Extra PATH Directory",
				placeholder: "e.g. ~/.local/bin or /opt/homebrew/bin",
				onSubmit: func(raw string) bool {
					dir := strings.TrimSpace(raw)
					if dir == "" {
						return false
					}
					next := append(append([]string(nil), a.cfg.ExtraPaths...), dir)
					if err := a.persistExtraPaths(next); err != nil {
						a.Toast("Save failed: " + err.Error())
						return false
					}
					a.refreshConfigHarnesses(v)
					a.Toast("Added extraPath: " + shortenHomePath(dir))
					return true
				},
			}
		},
	})
	return items
}

func parseToolOverrideInput(raw string) (toolID, target string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	idx := strings.IndexAny(s, " \t\r\n")
	if idx <= 0 {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	toolID = strings.TrimSpace(s[:idx])
	rest := strings.TrimSpace(s[idx:])
	if toolID == "" || rest == "" {
		return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
	}
	if rest[0] == '"' || rest[0] == '\'' {
		quote := rest[0]
		if len(rest) < 2 || rest[len(rest)-1] != quote || strings.IndexByte(rest[1:len(rest)-1], quote) >= 0 {
			return "", "", fmt.Errorf("unterminated or invalid quotes in tool path")
		}
		rest = strings.TrimSpace(rest[1 : len(rest)-1])
		if rest == "" {
			return "", "", fmt.Errorf("Format: <toolID> <path-or-command>")
		}
	}
	return toolID, rest, nil
}

func (a *App) buildToolsConfigItems(v *configPaneView) []configItem {
	ids := make([]string, 0, len(a.cfg.Tools))
	for id := range a.cfg.Tools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]configItem, 0, len(ids)+1)
	for _, id := range ids {
		tid := id
		target := a.cfg.Tools[id]
		items = append(items, configItem{
			label:      tid,
			detail:     shortenHomePath(target) + " · Enter to remove",
			badge:      "Remove",
			badgeStyle: "warning",
			action: func() {
				next := make(map[string]string, len(a.cfg.Tools))
				for k, val := range a.cfg.Tools {
					if k != tid {
						next[k] = val
					}
				}
				if err := a.persistTools(next); err != nil {
					a.Toast("Save tools failed: " + err.Error())
					return
				}
				a.Toast("Removed tool override: " + tid)
			},
		})
	}
	items = append(items, configItem{
		label:      "+ Set Tool Override…",
		detail:     "Format: <toolID> <path|command> (e.g. git /opt/homebrew/bin/git, acp:claude ~/bin/claude-acp)",
		badge:      "Add",
		badgeStyle: "accent",
		action: func() {
			v.edit = &configInlineEdit{
				title:       "Set Tool Override",
				placeholder: "<toolID> <absolute-path | ~/path | command>",
				onSubmit: func(raw string) bool {
					toolID, target, err := parseToolOverrideInput(raw)
					if err != nil {
						a.Toast(err.Error())
						return false
					}
					next := make(map[string]string, len(a.cfg.Tools)+1)
					for k, val := range a.cfg.Tools {
						next[k] = val
					}
					next[toolID] = target
					if err := a.persistTools(next); err != nil {
						a.Toast("Save tools failed: " + err.Error())
						return false
					}
					a.Toast("Set tool override: " + toolID)
					return true
				},
			}
		},
	})
	return items
}

func (a *App) buildAgentsConfigItems(v *configPaneView) []configItem {
	navGlyph := "›"
	if a.ascii {
		navGlyph = ">"
	}
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	curDef := fallback(a.cfg.DefaultAgent, config.NativeAgentID)
	items := make([]configItem, 0, len(agents))
	for _, id := range config.SortedAgentIDs(agents) {
		aid := id
		ac := agents[id]
		lbl := aid + " — " + ac.EffectiveName(aid)
		badge, bStyle := "enabled "+navGlyph, "success"
		if ac.Disabled {
			badge, bStyle = "disabled "+navGlyph, "muted"
		} else if strings.EqualFold(curDef, aid) {
			lbl = "* " + lbl
			badge, bStyle = "default "+navGlyph, "accent"
		}
		detail := ac.Command
		if len(ac.Args) > 0 {
			detail += " " + strings.Join(ac.Args, " ")
		}
		if ac.InheritHooks {
			detail += " · inheritHooks"
		}
		if len(ac.Hooks) > 0 {
			detail += fmt.Sprintf(" · %d hook(s)", len(ac.Hooks))
		}
		items = append(items, configItem{
			label:      lbl,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				v.push(configPageFrame{kind: configPageAgentDetail, agentID: aid})
			},
		})
	}
	return items
}

func (a *App) buildAgentDetailConfigItems(v *configPaneView, agentID string) []configItem {
	agents := a.cfg.Agents
	if len(agents) == 0 {
		agents = config.DefaultAgents()
	}
	ac, ok := agents[agentID]
	if !ok {
		return []configItem{{label: "Agent not found: " + agentID}}
	}
	isDefault := strings.EqualFold(a.cfg.DefaultAgent, agentID)
	defBadge, defStyle := "Set Default", "accent"
	if isDefault {
		defBadge, defStyle = "active", "success"
	}
	sens := ac.EffectiveSensitiveFilePolicy()
	argsJSON := formatArgsJSON(ac.Args)
	argsDetail := "(none)"
	if len(ac.Args) > 0 {
		argsDetail = argsJSON
	}
	mutateAgent := func(fn func(*config.AgentConfig)) error {
		return a.persistAgentsConfig(func(all map[string]config.AgentConfig) error {
			cur, ok := all[agentID]
			if !ok {
				return fmt.Errorf("agent %q not found", agentID)
			}
			fn(&cur)
			all[agentID] = cur
			return nil
		})
	}
	return []configItem{
		{
			label:      "Set as Default Agent",
			detail:     "Launch " + ac.EffectiveName(agentID) + " by default in new Agent panes",
			badge:      defBadge,
			badgeStyle: defStyle,
			action: func() {
				if ac.Disabled {
					a.Toast("Enable this agent before setting it as default")
					return
				}
				if err := a.persistDefaultAgent(agentID); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Default agent: " + agentID)
			},
		},
		{
			label:      "Enabled",
			detail:     "Show this ACP agent in /agent picker and allow launching it",
			badge:      boolBadge(!ac.Disabled),
			badgeStyle: boolBadgeStyle(!ac.Disabled),
			action: func() {
				nextDisabled := !ac.Disabled
				if err := mutateAgent(func(c *config.AgentConfig) { c.Disabled = nextDisabled }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s: %s", agentID, boolBadge(!nextDisabled)))
			},
		},
		{
			label:      "Command",
			detail:     fallback(ac.Command, "(unset)"),
			badge:      "Edit",
			badgeStyle: "accent",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Command for " + agentID,
					placeholder: "e.g. claude-agent-acp, gemini, codex-acp",
					value:       ac.Command,
					onSubmit: func(val string) bool {
						cmd := strings.TrimSpace(val)
						if err := mutateAgent(func(c *config.AgentConfig) { c.Command = cmd }); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast("Updated command for " + agentID)
						return true
					},
				}
			},
		},
		{
			label:      "Arguments",
			detail:     argsDetail,
			badge:      "JSON",
			badgeStyle: "muted",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Args for " + agentID,
					placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
					value:       argsJSON,
					onSubmit: func(val string) bool {
						args, err := parseArgsJSON(val)
						if err != nil {
							a.Toast("Invalid args: " + err.Error())
							return false
						}
						if err := mutateAgent(func(c *config.AgentConfig) { c.Args = args }); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast("Updated args for " + agentID)
						return true
					},
				}
			},
		},
		{
			label:      "Sensitive File Policy",
			detail:     "Cycle confirm → block → allow for .env / secrets / SSH files",
			badge:      sens,
			badgeStyle: "accent",
			action: func() {
				next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
				if err := mutateAgent(func(c *config.AgentConfig) { c.SensitiveFilePolicy = next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s sensitiveFilePolicy: %s", agentID, next))
			},
		},
		{
			label:      "Permission Timeout (sec)",
			detail:     "0 = default 600s (30..3600s)",
			badge:      fmt.Sprintf("%ds", ac.EffectivePermissionTimeoutSec()),
			badgeStyle: "accent",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Permission Timeout (" + agentID + ")",
					placeholder: "0 = default 600s (30..3600)",
					value:       strconv.Itoa(ac.PermissionTimeoutSec),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > 3600 {
							a.Toast("Enter seconds between 0 and 3600")
							return false
						}
						if err := mutateAgent(func(c *config.AgentConfig) { c.PermissionTimeoutSec = n }); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("%s permission timeout: %ds", agentID, n))
						return true
					},
				}
			},
		},
		{
			label:      "Init Handshake Timeout (sec)",
			detail:     "0 = default 20s (5..120s)",
			badge:      fmt.Sprintf("%ds", ac.EffectiveInitTimeoutSec()),
			badgeStyle: "muted",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Init Timeout (" + agentID + ")",
					placeholder: "0 = default 20s (5..120)",
					value:       strconv.Itoa(ac.InitTimeoutSec),
					onSubmit: func(val string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > 120 {
							a.Toast("Enter seconds between 0 and 120")
							return false
						}
						if err := mutateAgent(func(c *config.AgentConfig) { c.InitTimeoutSec = n }); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("%s init timeout: %ds", agentID, n))
						return true
					},
				}
			},
		},
		{
			label:      "Enable File System Tools",
			detail:     "Advertise fs/read_text_file & fs/write_text_file capabilities",
			badge:      boolBadge(ac.FSEnabled()),
			badgeStyle: boolBadgeStyle(ac.FSEnabled()),
			action: func() {
				next := !ac.FSEnabled()
				if err := mutateAgent(func(c *config.AgentConfig) { c.EnableFS = &next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s enableFS: %s", agentID, boolBadge(next)))
			},
		},
		{
			label:      "Enable Terminal Tools",
			detail:     "Advertise terminal/* capabilities to this ACP agent",
			badge:      boolBadge(ac.TerminalEnabled()),
			badgeStyle: boolBadgeStyle(ac.TerminalEnabled()),
			action: func() {
				next := !ac.TerminalEnabled()
				if err := mutateAgent(func(c *config.AgentConfig) { c.EnableTerminal = &next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s enableTerminal: %s", agentID, boolBadge(next)))
			},
		},
		{
			label:      "Require Terminal Permission",
			detail:     "Ask confirmation before executing unprompted terminal commands",
			badge:      boolBadge(ac.RequiresTerminalPermission()),
			badgeStyle: boolBadgeStyle(ac.RequiresTerminalPermission()),
			action: func() {
				next := !ac.RequiresTerminalPermission()
				if err := mutateAgent(func(c *config.AgentConfig) { c.RequireTerminalPermission = &next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s requireTerminalPermission: %s", agentID, boolBadge(next)))
			},
		},
		{
			label:      "Inherit Native Lifecycle Hooks",
			detail:     "Also run nativeAgent.hooks when this ACP agent executes tools",
			badge:      boolBadge(ac.InheritHooks),
			badgeStyle: boolBadgeStyle(ac.InheritHooks),
			action: func() {
				next := !ac.InheritHooks
				if err := mutateAgent(func(c *config.AgentConfig) { c.InheritHooks = next }); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s inheritHooks: %s", agentID, boolBadge(next)))
			},
		},
	}
}

func (a *App) invalidateConfigMCPCache() {
	for _, v := range a.configViews {
		if v != nil {
			v.wsMCPCacheValid = false
			v.wsMCPCache = nil
		}
	}
}

func (a *App) buildMCPConfigItems(v *configPaneView) []configItem {
	var wsMCP []config.DiscoveredMCPServer
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		trusted := config.IsLocalFolderTrusted(a.cfg.TrustedFolders, ws.Root)
		if !v.wsMCPCacheValid || v.wsMCPCacheRoot != ws.Root || v.wsMCPCacheTrusted != trusted {
			if trusted {
				v.wsMCPCache = tools.DiscoverWorkspaceMCP(context.Background(), a.mgr.Backend(), ws.Root, false)
			} else {
				v.wsMCPCache = nil
			}
			v.wsMCPCacheRoot = ws.Root
			v.wsMCPCacheTrusted = trusted
			v.wsMCPCacheValid = true
		}
		wsMCP = v.wsMCPCache
	}
	entries := config.MergeMCPServers(a.cfg.NativeAgent.MCPServers, wsMCP)

	liveByID := map[string]tools.MCPServerStatus{}
	if ag := a.activeAgent(); ag != nil {
		for _, st := range ag.MCPStatus() {
			liveByID[st.ID] = st
		}
	}

	items := make([]configItem, 0, len(entries)+2)
	for _, entry := range entries {
		ent := entry
		sid := ent.ID
		srv := ent.Config
		tr := srv.EffectiveTransport()
		target := srv.Command
		if len(srv.Args) > 0 {
			target += " " + strings.Join(srv.Args, " ")
		}
		if tr == "http" {
			target = srv.URL
		}
		boundSec, rebindNeeded := config.ResolveBoundMCPSecrets(ent, a.cfg.AgentMCPSecrets)
		live, hasLive := liveByID[sid]
		if hasLive && live.SecretRebindRequired {
			rebindNeeded = true
		}

		lbl := sid
		if !srv.Disabled {
			lbl = "* " + lbl
		}
		detailParts := []string{tr, fallback(target, "(unset)"), fmt.Sprintf("%ds", srv.EffectiveTimeoutSec())}
		if ent.EffectiveSource() != "global" {
			detailParts = append(detailParts, ent.EffectiveSource())
		}
		if rebindNeeded {
			detailParts = append(detailParts, "! rebind secret")
		} else if len(boundSec) > 0 {
			detailParts = append(detailParts, fmt.Sprintf("%d secret(s)", len(boundSec)))
		}
		badge := boolBadge(!srv.Disabled)
		badgeSt := boolBadgeStyle(!srv.Disabled)
		if hasLive && !srv.Disabled {
			switch live.State {
			case tools.MCPStateConnected:
				badge = fmt.Sprintf("connected (%d)", len(live.Tools))
				badgeSt = "success"
			case tools.MCPStateConnecting:
				badge = "connecting"
				badgeSt = "accent"
			case tools.MCPStateError:
				badge = "error"
				badgeSt = "warning"
			}
		}
		if rebindNeeded {
			badge = "rebind"
			badgeSt = "warning"
		}

		items = append(items, configItem{
			label:      lbl,
			detail:     strings.Join(detailParts, " · "),
			badge:      badge,
			badgeStyle: badgeSt,
			action: func() {
				a.openManageMCPServerModal(v, ent, live, hasLive)
			},
		})
	}
	items = append(items,
		configItem{
			label:      "+ Add Stdio MCP Server…",
			detail:     "Format: <name> <command> [args…] (supports quotes for spaces)",
			badge:      "Stdio",
			badgeStyle: "accent",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Add Stdio MCP Server",
					placeholder: `<name> <command> [args…]`,
					onSubmit: func(raw string) bool {
						fields, err := splitCommandArgs(raw)
						if err != nil {
							a.Toast(err.Error())
							return false
						}
						if len(fields) < 2 || strings.TrimSpace(fields[0]) == "" || strings.TrimSpace(fields[1]) == "" {
							a.Toast("Format: <name> <command> [args…]")
							return false
						}
						name := fields[0]
						srv := config.MCPServerConfig{
							Transport: "stdio",
							Command:   fields[1],
							Args:      fields[2:],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added MCP server: " + name)
						return true
					},
				}
			},
		},
		configItem{
			label:      "+ Add HTTP MCP Server…",
			detail:     "Format: <name> <https://endpoint> (Streamable HTTP MCP server)",
			badge:      "HTTP",
			badgeStyle: "accent",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Add HTTP MCP Server",
					placeholder: "<name> <https://example.com/mcp>",
					onSubmit: func(raw string) bool {
						fields := strings.Fields(strings.TrimSpace(raw))
						if len(fields) != 2 {
							a.Toast("Format: <name> <https://endpoint>")
							return false
						}
						name := fields[0]
						srv := config.MCPServerConfig{
							Transport: "http",
							URL:       fields[1],
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							if c.MCPServers == nil {
								c.MCPServers = map[string]config.MCPServerConfig{}
							}
							if _, exists := c.MCPServers[name]; exists {
								return fmt.Errorf("MCP server %q already exists — select it above to edit", name)
							}
							c.MCPServers[name] = srv
							return nil
						}); err != nil {
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Added HTTP MCP server: " + name)
						return true
					},
				}
			},
		},
	)
	return items
}

func (a *App) openManageMCPServerModal(v *configPaneView, entry config.DiscoveredMCPServer, live tools.MCPServerStatus, hasLive bool) {
	id := entry.ID
	srv := entry.Config
	isGlobal := entry.EffectiveSource() == "global"
	tr := srv.EffectiveTransport()
	argsJSON := formatArgsJSON(srv.Args)
	target := srv.Command
	if len(srv.Args) > 0 {
		target += " " + argsJSON
	}
	if tr == "http" {
		target = srv.URL
	}
	boundSec, rebindNeeded := config.ResolveBoundMCPSecrets(entry, a.cfg.AgentMCPSecrets)
	if hasLive && live.SecretRebindRequired {
		rebindNeeded = true
	}

	secretSummary := "none"
	if len(boundSec) > 0 {
		keys := make([]string, 0, len(boundSec))
		for k := range boundSec {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		secretSummary = strings.Join(keys, ", ") + " (bound, 0600)"
	} else if rebindNeeded {
		secretSummary = "! rebind required (source or target changed)"
	}

	bodyLines := []string{
		fmt.Sprintf("Source: %s · Transport: %s · Timeout: %ds · Status: %s", entry.EffectiveSource(), tr, srv.EffectiveTimeoutSec(), boolBadge(!srv.Disabled)),
	}
	if tr == "http" {
		bodyLines = append(bodyLines, "Endpoint:  "+fallback(srv.URL, "(unset)"))
	} else {
		bodyLines = append(bodyLines, "Command:   "+fallback(srv.Command, "(unset)"))
		bodyLines = append(bodyLines, "Args:      "+argsJSON)
	}
	bodyLines = append(bodyLines, "Secrets:   "+secretSummary)
	if hasLive {
		liveLine := fmt.Sprintf("Runtime:   %s (%d tool(s), %d resource(s), %d prompt(s))", live.State, len(live.Tools), len(live.Resources), len(live.Prompts))
		if live.LastError != "" {
			liveLine += " · " + live.LastError
		}
		bodyLines = append(bodyLines, liveLine)
	}

	var items []ModalItem
	if isGlobal {
		toggleLbl := "Disable Server"
		if srv.Disabled {
			toggleLbl = "Enable Server"
		}
		items = append(items, ModalItem{
			Label:  toggleLbl,
			Detail: "Toggle this MCP server ON / OFF in config.json",
			Badge:  boolBadge(srv.Disabled),
			Action: func() {
				nextDisabled := !srv.Disabled
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					cur, ok := c.MCPServers[id]
					if !ok {
						return fmt.Errorf("MCP server %q not found", id)
					}
					cur.Disabled = nextDisabled
					c.MCPServers[id] = cur
					return nil
				}); err != nil {
					a.Toast("Save MCP failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("MCP %s: %s", id, boolBadge(!nextDisabled)))
			},
		})
	}
	if isGlobal && tr == "http" {
		items = append(items, ModalItem{
			Label:  "Edit Endpoint URL…",
			Detail: fallback(srv.URL, "(unset)"),
			Badge:  "Edit",
			Action: func() {
				v.edit = &configInlineEdit{
					title:       "MCP " + id + " (http)",
					placeholder: "https://example.com/mcp",
					value:       srv.URL,
					onSubmit: func(raw string) bool {
						raw = strings.TrimSpace(raw)
						if raw == "" {
							a.Toast("Endpoint URL cannot be empty")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							cur, ok := c.MCPServers[id]
							if !ok {
								return fmt.Errorf("MCP server %q not found", id)
							}
							cur.URL = raw
							c.MCPServers[id] = cur
							return nil
						}); err != nil {
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast("Updated MCP server: " + id)
						return true
					},
				}
			},
		})
	} else if isGlobal {
		items = append(items,
			ModalItem{
				Label:  "Edit Command…",
				Detail: fallback(srv.Command, "(unset)"),
				Badge:  "Edit",
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "MCP Command (" + id + ")",
						placeholder: "Executable path or command name",
						value:       srv.Command,
						onSubmit: func(raw string) bool {
							cmd := strings.TrimSpace(raw)
							if cmd == "" {
								a.Toast("Command cannot be empty")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								cur, ok := c.MCPServers[id]
								if !ok {
									return fmt.Errorf("MCP server %q not found", id)
								}
								cur.Command = cmd
								c.MCPServers[id] = cur
								return nil
							}); err != nil {
								a.Toast("Save MCP failed: " + err.Error())
								return false
							}
							a.Toast("Updated MCP command: " + id)
							return true
						},
					}
				},
			},
			ModalItem{
				Label:  "Edit Arguments…",
				Detail: argsJSON,
				Badge:  "JSON",
				Action: func() {
					v.edit = &configInlineEdit{
						title:       "MCP Arguments (" + id + ")",
						placeholder: `JSON array e.g. ["--dir","/tmp/My Project",""] (empty clears)`,
						value:       argsJSON,
						onSubmit: func(raw string) bool {
							args, err := parseArgsJSON(raw)
							if err != nil {
								a.Toast("Invalid args: " + err.Error())
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								cur, ok := c.MCPServers[id]
								if !ok {
									return fmt.Errorf("MCP server %q not found", id)
								}
								cur.Args = args
								c.MCPServers[id] = cur
								return nil
							}); err != nil {
								a.Toast("Save MCP failed: " + err.Error())
								return false
							}
							a.Toast("Updated MCP arguments: " + id)
							return true
						},
					}
				},
			},
		)
	}
	if isGlobal {
		items = append(items, ModalItem{
			Label:  "Edit Timeout (sec)…",
			Detail: "0 = default 30s (2..300s)",
			Badge:  fmt.Sprintf("%ds", srv.EffectiveTimeoutSec()),
			Action: func() {
				v.edit = &configInlineEdit{
					title:       "MCP Timeout (" + id + ")",
					placeholder: "0 = default 30s (2..300)",
					value:       strconv.Itoa(srv.TimeoutSec),
					onSubmit: func(raw string) bool {
						n, err := strconv.Atoi(strings.TrimSpace(raw))
						if err != nil || n < 0 || n > 300 {
							a.Toast("Enter seconds between 0 and 300")
							return false
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							cur, ok := c.MCPServers[id]
							if !ok {
								return fmt.Errorf("MCP server %q not found", id)
							}
							cur.TimeoutSec = n
							c.MCPServers[id] = cur
							return nil
						}); err != nil {
							a.Toast("Save MCP failed: " + err.Error())
							return false
						}
						a.Toast(fmt.Sprintf("MCP %s timeout: %ds", id, n))
						return true
					},
				}
			},
		})
	}

	defaultSecretKey := "MCP_API_TOKEN"
	secretPlaceholder := "Token value (or KEY=VALUE for ${secret:KEY})"
	if tr == "http" {
		defaultSecretKey = "Authorization"
		secretPlaceholder = "Bearer <token> (or KEY=VALUE for ${secret:KEY})"
	}
	secretBadge := "0600"
	if rebindNeeded {
		secretBadge = "rebind"
	} else if len(boundSec) > 0 {
		secretBadge = fmt.Sprintf("%d set", len(boundSec))
	}
	items = append(items, ModalItem{
		Label:  "Set Bound Secret / Token…",
		Detail: fmt.Sprintf("Bound to %s target in 0600 .agent-secrets.json (default key: %s)", entry.EffectiveSource(), defaultSecretKey),
		Badge:  secretBadge,
		Action: func() {
			v.edit = &configInlineEdit{
				title:       "MCP Secret (" + id + ")",
				placeholder: secretPlaceholder,
				secret:      true,
				onSubmit: func(raw string) bool {
					secKey, secVal, ok := parseMCPSecretInput(raw, defaultSecretKey)
					if !ok {
						a.Toast("Secret value cannot be empty")
						return false
					}
					if err := a.persistMCPSecrets(func(store map[string]config.BoundMCPSecret) map[string]config.BoundMCPSecret {
						return config.SetBoundMCPSecret(store, entry, secKey, secVal)
					}); err != nil {
						a.Toast("Save MCP secret failed: " + err.Error())
						return false
					}
					a.Toast(fmt.Sprintf("Saved bound MCP secret %s for %s (0600)", secKey, id))
					return true
				},
			}
		},
	})
	entrySrc := entry.EffectiveSource()
	entryScope := entry.EffectiveBindingScope()
	hasScopedStale := false
	if rebindNeeded {
		for _, rec := range a.cfg.AgentMCPSecrets {
			if rec.ServerID == id && rec.Source == entrySrc && rec.Scope == entryScope && len(rec.Secrets) > 0 {
				hasScopedStale = true
				break
			}
		}
	}
	if len(boundSec) > 0 || hasScopedStale {
		items = append(items, ModalItem{
			Label:  "Clear Bound Secrets",
			Detail: "Remove saved credentials bound to this MCP server from .agent-secrets.json",
			Badge:  "Clear",
			Action: func() {
				if err := a.persistMCPSecrets(func(store map[string]config.BoundMCPSecret) map[string]config.BoundMCPSecret {
					config.DeleteBoundMCPSecret(store, entry)
					if hasScopedStale {
						for bk, rec := range store {
							if rec.ServerID == id && rec.Source == entrySrc && rec.Scope == entryScope {
								delete(store, bk)
							}
						}
					}
					return store
				}); err != nil {
					a.Toast("Clear MCP secret failed: " + err.Error())
					return
				}
				a.Toast("Cleared bound MCP secrets for " + id)
			},
		})
	}
	if ag := a.activeAgent(); ag != nil && !srv.Disabled {
		items = append(items, ModalItem{
			Label:  "Reconnect Server",
			Detail: "Reconnect this MCP server in the active native agent session",
			Badge:  "Live",
			Action: func() {
				a.Toast("Reconnecting MCP " + id + "…")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					msg, err := ag.ReconnectMCPServer(ctx, id)
					a.Post(func() {
						if err != nil {
							a.Toast("MCP reconnect failed: " + err.Error())
						} else if strings.TrimSpace(msg) != "" {
							a.Toast(msg)
						} else {
							a.Toast("Reconnected MCP: " + id)
						}
					})
				}()
			},
		})
	}
	if isGlobal {
		items = append(items, ModalItem{
			Label:  "Delete Server…",
			Detail: "Remove this server from nativeAgent.mcpServers in config.json",
			Badge:  "Delete",
			Action: func() {
				a.openConfirmDetailsModal(
					"Delete MCP Server?",
					[]string{
						"Server: " + id,
						"Target: " + fallback(target, "(unset)"),
					},
					"Yes, delete "+id,
					func() {
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							delete(c.MCPServers, id)
							return nil
						}); err != nil {
							a.Toast("Delete MCP failed: " + err.Error())
							return
						}
						_ = a.persistMCPSecrets(func(store map[string]config.BoundMCPSecret) map[string]config.BoundMCPSecret {
							config.DeleteBoundMCPSecret(store, entry)
							return store
						})
						a.Toast("Deleted MCP server: " + id)
					},
				)
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Cancel",
		Badge:  "Esc",
		Action: func() {},
	})
	a.openModal(&Modal{
		Title:       "MCP Server: " + id,
		BodyLines:   bodyLines,
		Hint:        "Enter select · Esc cancel",
		Items:       items,
		NoBack:      true,
		mouseSelect: true,
	})
}

func formatArgsJSON(args []string) string {
	if len(args) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func isValidMCPSecretKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter && c != '_' {
			return false
		}
		if !isLetter && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func parseMCPSecretInput(raw, defaultKey string) (key, value string, ok bool) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", "", false
	}
	if k, rhs, hasEq := strings.Cut(val, "="); hasEq {
		k = strings.TrimSpace(k)
		rhs = strings.TrimSpace(rhs)
		// Avoid misinterpreting base64 padding (e.g. "dGVzdA==") as KEY=VALUE.
		if isValidMCPSecretKey(k) && rhs != "" && strings.Trim(rhs, "=") != "" {
			return k, rhs, true
		}
	}
	return defaultKey, val, true
}

func parseArgsJSON(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" {
		return nil, nil
	}
	if strings.HasPrefix(s, "[") {
		var ptrs []*string
		if err := json.Unmarshal([]byte(s), &ptrs); err != nil {
			return nil, fmt.Errorf("invalid JSON string array: %w", err)
		}
		if len(ptrs) == 0 {
			return nil, nil
		}
		out := make([]string, len(ptrs))
		for i, p := range ptrs {
			if p == nil {
				return nil, fmt.Errorf("argument %d must be a JSON string, not null", i)
			}
			out[i] = *p
		}
		return out, nil
	}
	return splitCommandArgs(s)
}

// splitCommandArgs tokenizes a command line while honoring single/double quotes,
// backslash escapes, and explicit empty quoted tokens ("" or ”).
func splitCommandArgs(raw string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		switch quote {
		case '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			inToken = true
		case '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
			inToken = true
		default:
			switch r {
			case ' ', '\t', '\n', '\r':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			case '\'', '"':
				quote = r
				inToken = true
			case '\\':
				escaped = true
				inToken = true
			default:
				cur.WriteRune(r)
				inToken = true
			}
		}
	}
	if escaped {
		return nil, fmt.Errorf("trailing backslash escape")
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func (a *App) buildSkillsConfigItems(v *configPaneView) []configItem {
	if !v.skillsDone && !v.skillsLoading {
		a.refreshConfigSkillsAsync(v)
	}
	skCfg := a.cfg.NativeAgent.Skills
	extraStr := strings.Join(skCfg.ExtraDirs, ", ")
	items := []configItem{
		{
			label:      "Disable Compat Skill Dirs",
			detail:     "Ignore ~/.claude/skills, ~/.agents/skills & workspace compat directories",
			badge:      boolBadge(skCfg.DisableCompatDirs),
			badgeStyle: boolBadgeStyle(skCfg.DisableCompatDirs),
			action: func() {
				next := !skCfg.DisableCompatDirs
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.Skills.DisableCompatDirs = next
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.refreshConfigSkillsAsync(v)
				a.Toast("Disable compat skill dirs: " + boolBadge(next))
			},
		},
		{
			label:      "Extra Skill Directories",
			detail:     fallback(extraStr, "(none) — comma-separated directories containing SKILL.md folders"),
			badge:      fmt.Sprintf("%d dir(s)", len(skCfg.ExtraDirs)),
			badgeStyle: "muted",
			action: func() {
				v.edit = &configInlineEdit{
					title:       "Extra Skill Directories",
					placeholder: "Comma-separated paths (empty clears)",
					value:       extraStr,
					onSubmit: func(raw string) bool {
						var dirs []string
						for _, part := range strings.Split(raw, ",") {
							if p := strings.TrimSpace(part); p != "" {
								dirs = append(dirs, p)
							}
						}
						if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.Skills.ExtraDirs = dirs
							return nil
						}); err != nil {
							a.Toast("Save failed: " + err.Error())
							return false
						}
						a.refreshConfigSkills(v)
						a.Toast(fmt.Sprintf("Saved %d extra skill dir(s)", len(dirs)))
						return true
					},
				}
			},
		},
		{
			label:      "↻ Rescan Skills",
			detail:     "Re-scan workspace, user, compat & extra skill directories",
			badge:      fmt.Sprintf("%d found", len(v.skills)),
			badgeStyle: "muted",
			action: func() {
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Found %d skill(s)", len(v.skills)))
			},
		},
	}
	for _, sk := range v.skills {
		s := sk
		lbl := s.Name
		if lbl == "" {
			lbl = s.ID
		}
		if !s.Disabled && s.ShadowedBy == "" {
			lbl = "* " + lbl
		}
		detail := fmt.Sprintf("[%s] %s", s.ScopeTag(), fallback(s.Description, shortenHomePath(s.FilePath)))
		badge, bStyle := boolBadge(!s.Disabled), boolBadgeStyle(!s.Disabled)
		if s.ShadowedBy != "" {
			detail = fmt.Sprintf("[%s] shadowed by %s", s.ScopeTag(), s.ShadowedBy)
			badge, bStyle = "shadowed", "muted"
		}
		items = append(items, configItem{
			label:      lbl,
			detail:     detail,
			badge:      badge,
			badgeStyle: bStyle,
			action: func() {
				if s.ShadowedBy != "" {
					a.Toast(fmt.Sprintf("Skill %s is shadowed by %s", s.Name, s.ShadowedBy))
					return
				}
				nextDisable := !s.Disabled
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					var out []string
					for _, d := range c.Skills.Disabled {
						if !strings.EqualFold(strings.TrimSpace(d), s.ID) && !strings.EqualFold(strings.TrimSpace(d), s.Name) {
							out = append(out, d)
						}
					}
					if nextDisable {
						out = append(out, s.ID)
					}
					c.Skills.Disabled = out
					return nil
				}); err != nil {
					a.Toast("Save skills failed: " + err.Error())
					return
				}
				a.refreshConfigSkills(v)
				a.Toast(fmt.Sprintf("Skill %s: %s", s.Name, boolBadge(!nextDisable)))
			},
		})
	}
	return items
}

func (a *App) installSingleHook(v *configPaneView, st config.ExternalHarnessStatus) {
	bin, resolved := config.ResolveDodoBinary("")
	res, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false)
	if err != nil {
		a.Toast("Install failed: " + err.Error())
		return
	}
	a.refreshConfigHarnesses(v)
	if res.AlreadyInstalled {
		a.Toast(st.Name + " hook already installed and up to date")
		return
	}
	msg := fmt.Sprintf("Installed %s hooks (%s)", st.Name, a.formatHookDisplayPath(res.Path))
	if res.Updated > 0 && res.Added == 0 {
		msg = fmt.Sprintf("Repaired %d %s hook(s) (%s)", res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	} else if res.Updated > 0 {
		msg = fmt.Sprintf("Installed %d & repaired %d %s hook(s) (%s)", res.Added, res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	}
	if !resolved {
		msg += fmt.Sprintf(" · warning: %q not in PATH", bin)
	}
	a.Toast(msg)
}

func (a *App) openManageRepairHookModal(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(st.SettingsPath)),
		"Detected issue(s):",
	}
	for _, issue := range st.HookIssues {
		lines = append(lines, "  ! "+issue)
	}
	a.openModal(&Modal{
		Title:     "Manage " + st.Name + " Hooks",
		BodyLines: lines,
		Hint:      "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  "Repair / Upgrade Hooks",
				Detail: "Fix invalid matchers, missing events, and resolve dodo binary path",
				Badge:  "Repair",
				Action: func() {
					a.installSingleHook(v, st)
				},
			},
			{
				Label:  "Test Hook Diagnostics",
				Detail: "Check settings file, binary path, and daemon reachability",
				Badge:  "Test",
				Action: func() {
					a.openHookDiagnosticsModal(v, []config.ExternalHarnessStatus{st})
				},
			},
			{
				Label:  "Uninstall Hooks…",
				Detail: "Preview entries to remove and confirm",
				Badge:  "Uninstall",
				Action: func() {
					a.confirmUninstallSingleHook(v, st, scope)
				},
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) confirmUninstallSingleHook(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
	if err != nil {
		a.Toast("Uninstall preview failed: " + err.Error())
		return
	}
	if plan.NotFound || plan.Removed == 0 {
		a.refreshConfigHarnesses(v)
		a.Toast("No removable Dodo hooks found for " + st.Name)
		return
	}
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(plan.Path)),
		fmt.Sprintf("Will remove %d Dodo hook(s):", plan.Removed),
	}
	lines = append(lines, wrapHookEventLines(plan.RemovedEvents, 64)...)
	if cmd := uniqueHookCommandsSummary(plan.RemovedEntries); cmd != "" {
		lines = append(lines, "Command: "+cmd)
	}
	if plan.PreservedUser {
		lines = append(lines, "(Other user settings & custom hooks will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d combined shell command(s) will be kept untouched.", plan.SkippedCombined))
	}

	a.openConfirmDetailsModal(
		"Confirm Uninstall: "+st.Name+" Hooks",
		lines,
		fmt.Sprintf("Yes, remove %d hook(s)", plan.Removed),
		func() {
			res, uErr := config.UninstallExternalHook(st.ID, st.SettingsPath)
			if uErr != nil {
				a.Toast("Uninstall failed: " + uErr.Error())
				return
			}
			a.refreshConfigHarnesses(v)
			if res.Removed == 0 {
				a.Toast("No Dodo hook removed for " + st.Name)
				return
			}
			dispPath := a.formatHookDisplayPath(res.Path)
			evSummary := strings.Join(res.RemovedEvents, ", ")
			a.Toast(fmt.Sprintf("Uninstalled %s (%d hook(s)) from %s [%s]", st.Name, res.Removed, dispPath, evSummary))
			summaryLines := []string{
				fmt.Sprintf("Deleted %d Dodo hook(s) for %s:", res.Removed, st.Name),
				fmt.Sprintf("File: %s", dispPath),
				"Removed events:",
			}
			summaryLines = append(summaryLines, wrapHookEventLines(res.RemovedEvents, 64)...)
			if res.PreservedUser {
				summaryLines = append(summaryLines, "(Other user settings & custom hooks were preserved.)")
			}
			a.openInfoModal("Uninstalled "+st.Name+" Hooks", summaryLines)
		},
	)
}

func (a *App) confirmUninstallAllHooks(v *configPaneView, scope string) {
	type plannedHarness struct {
		status config.ExternalHarnessStatus
		plan   config.UninstallHookResult
	}
	var planned []plannedHarness
	var skipped []string
	totalEntries := 0
	for _, st := range v.harnesses {
		if !st.SupportsHook || !st.Hooked || st.SettingsPath == "" {
			continue
		}
		plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", st.Name, err))
			continue
		}
		if plan.Removed == 0 {
			continue
		}
		planned = append(planned, plannedHarness{status: st, plan: plan})
		totalEntries += plan.Removed
	}
	if len(planned) == 0 {
		if len(skipped) > 0 {
			a.Toast("Cannot auto-uninstall: " + skipped[0])
		} else {
			a.Toast("No removable Dodo hooks found")
		}
		return
	}

	lines := []string{
		fmt.Sprintf("Will remove %d Dodo hook(s) across %d file(s) (%s scope):", totalEntries, len(planned), scope),
	}
	for _, item := range planned {
		lines = append(lines, fmt.Sprintf("  • %s — %s (%d: %s)",
			item.status.Name,
			a.formatHookDisplayPath(item.plan.Path),
			item.plan.Removed,
			strings.Join(item.plan.RemovedEvents, ", "),
		))
	}
	for _, sk := range skipped {
		lines = append(lines, "  ! Skipped "+sk)
	}
	lines = append(lines, "(Other user settings & custom hooks will be preserved.)")

	a.openConfirmDetailsModal(
		fmt.Sprintf("Confirm Uninstall All (%d harness(es))", len(planned)),
		lines,
		fmt.Sprintf("Yes, remove %d hook(s) from %d file(s)", totalEntries, len(planned)),
		func() {
			var deletedLines []string
			var failedLines []string
			removedFiles := 0
			removedEntries := 0
			for _, item := range planned {
				res, err := config.UninstallExternalHook(item.status.ID, item.status.SettingsPath)
				if err != nil {
					failedLines = append(failedLines, fmt.Sprintf("  ! %s: %v", item.status.Name, err))
					continue
				}
				if res.Removed > 0 {
					removedFiles++
					removedEntries += res.Removed
					deletedLines = append(deletedLines, fmt.Sprintf("  • %s — %s (%d: %s)",
						item.status.Name,
						a.formatHookDisplayPath(res.Path),
						res.Removed,
						strings.Join(res.RemovedEvents, ", "),
					))
				}
			}
			a.refreshConfigHarnesses(v)
			if len(failedLines) > 0 {
				a.Toast(fmt.Sprintf("Uninstalled %d hook(s) from %d file(s), %d failed", removedEntries, removedFiles, len(failedLines)))
			} else {
				a.Toast(fmt.Sprintf("Uninstalled %d Dodo hook(s) from %d file(s)", removedEntries, removedFiles))
			}
			summary := []string{
				fmt.Sprintf("Removed %d Dodo hook(s) from %d file(s):", removedEntries, removedFiles),
			}
			summary = append(summary, deletedLines...)
			summary = append(summary, failedLines...)
			summary = append(summary, "(Other user settings & custom hooks were preserved.)")
			a.openInfoModal("Uninstall Complete", summary)
		},
	)
}

func (a *App) openHookDiagnosticsModal(v *configPaneView, targets []config.ExternalHarnessStatus) {
	a.refreshConfigHarnesses(v)
	byID := map[string]config.ExternalHarnessStatus{}
	for _, h := range v.harnesses {
		byID[h.ID] = h
	}
	var lines []string
	if a.daemon != nil {
		lines = append(lines, "[OK] Dodo daemon active (external hooks can reach this session)")
	} else {
		lines = append(lines, "! Running without daemon (--no-daemon): external hooks cannot connect")
	}
	for _, orig := range targets {
		st := orig
		if refreshed, ok := byID[orig.ID]; ok {
			st = refreshed
		}
		if !st.Hooked {
			lines = append(lines, fmt.Sprintf("! %s: not installed (%s)", st.Name, a.formatHookDisplayPath(st.SettingsPath)))
			continue
		}
		if st.NeedsRepair && len(st.HookIssues) > 0 {
			lines = append(lines, fmt.Sprintf("[FAIL] %s (%s): %s", st.Name, a.formatHookDisplayPath(st.SettingsPath), st.HookIssues[0]))
		} else {
			lines = append(lines, fmt.Sprintf("[OK] %s (%s): %d event(s) healthy", st.Name, a.formatHookDisplayPath(st.SettingsPath), len(st.HookEvents)))
		}
	}
	lines = append(lines, "(Tip: run `dodo hook test claude` in terminal for a full live round-trip.)")
	a.openInfoModal("Agent Hook Diagnostics", lines)
}

func (a *App) formatHookDisplayPath(p string) string {
	if p == "" {
		return ""
	}
	if a.mgr != nil {
		if ws := a.mgr.ActiveWorkspace(); ws != nil && ws.Root != "" {
			prefix := ws.Root
			if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
				prefix += string(os.PathSeparator)
			}
			if strings.HasPrefix(p, prefix) {
				return "./" + strings.TrimPrefix(p, prefix)
			}
		}
	}
	short := shortenHomePath(p)
	if len(short) <= 56 {
		return short
	}
	// Preserve the trailing config dir + filename (e.g. "…/.claude/settings.json").
	sep := string(os.PathSeparator)
	parts := strings.Split(short, sep)
	if len(parts) >= 3 {
		tail := strings.Join(parts[len(parts)-2:], sep)
		return "…" + sep + tail
	}
	return short
}

func wrapHookEventLines(events []string, maxWidth int) []string {
	if len(events) == 0 {
		return nil
	}
	var lines []string
	cur := "  • "
	for i, ev := range events {
		sep := ""
		if cur != "  • " {
			sep = ", "
		}
		if cur != "  • " && len(cur)+len(sep)+len(ev) > maxWidth {
			lines = append(lines, cur)
			cur = "  • " + ev
		} else {
			cur += sep + ev
		}
		if i == len(events)-1 {
			lines = append(lines, cur)
		}
	}
	return lines
}

func uniqueHookCommandsSummary(entries []config.RemovedHookEntry) string {
	var cmds []string
	seen := map[string]bool{}
	for _, e := range entries {
		c := strings.TrimSpace(e.Command)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return fmt.Sprintf("%s (+%d more)", cmds[0], len(cmds)-1)
}

func (a *App) startConfigCustomModelEdit(v *configPaneView, ag *core.AgentController, pID string) {
	v.edit = &configInlineEdit{
		title:       "Custom Model ID (" + pID + ")",
		placeholder: "e.g. deepseek-reasoner, claude-opus-4-6, qwen3:32b…",
		onSubmit: func(raw string) bool {
			mID := strings.TrimSpace(raw)
			if mID == "" {
				return false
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
				return false
			}
			if ag != nil {
				if err := ag.SetNativeProviderModel(pID, mID); err != nil {
					a.Toast(err.Error())
					return false
				}
			}
			a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
			return true
		},
	}
}

func (a *App) fetchConfigPaneModels(paneID int, targetProvider string) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc, ok := providers[targetProvider]
	if !ok || pc.Disabled {
		a.Toast("No active provider to query models")
		return
	}
	key, _ := config.ResolveProviderAPIKey(targetProvider, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + targetProvider + "…")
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
			v := a.configView(paneID)
			v.remotePID = targetProvider
			v.remoteModels = remote
			a.Toast(fmt.Sprintf("Loaded %d model(s) from %s", len(remote), targetProvider))
		})
	})
}

func filterConfigItems(items []configItem, q string) []configItem {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return items
	}
	out := make([]configItem, 0, len(items))
	for _, it := range items {
		hay := strings.ToLower(it.label + " " + it.detail + " " + it.badge)
		if strings.Contains(hay, q) {
			out = append(out, it)
		}
	}
	return out
}

func (a *App) drawConfigPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	v := a.configView(p.ID)
	cur := v.current()

	title := "⚙ Settings"
	if a.ascii {
		title = "* Settings"
	}
	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	badge := "Esc close"
	if v.edit != nil || cur.filtering || cur.filter != "" || len(v.stack) > 1 {
		badge = "Esc back"
	} else if !closable {
		badge = ""
	}
	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, closable, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	// 1. Breadcrumb / back navigation header bar
	hdrR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(hdrR, a.styles.Surface)
	hx := inner.X + 1
	if len(v.stack) > 1 {
		backLbl := " ← Back "
		if a.ascii {
			backLbl = " <- Back "
		}
		bw := a.drawPill(hx, inner.Y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: inner.Y, W: bw, H: 1}, func() {
			a.mgr.FocusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.pop()
		})
		hx += bw + 1
	}
	crumb := a.cleanASCII(a.configBreadcrumb(v))
	availHdr := max(0, inner.X+inner.W-hx-1)
	a.put(hx, inner.Y, availHdr, a.fit(crumb, availHdr), a.styles.Surface.Bold(true))

	y := inner.Y + 1
	bottomLimit := inner.Y + inner.H - 1 // reserve 1 row for bottom hint

	// Reserve inline editor card at bottom when active
	editH := 0
	if v.edit != nil && bottomLimit-y >= 5 {
		editH = 4
	}
	allItems := a.buildConfigItems(v, p.ID)
	availRowsNoSearch := max(1, bottomLimit-editH-y)
	autoSearch := cur.kind == configPageModel && len(allItems) > availRowsNoSearch

	// Search / filter bar (shown automatically on overflow in Model & Provider, or when filtering)
	if (cur.filtering || cur.filter != "" || autoSearch) && y < bottomLimit-editH-1 {
		fR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		barSt := a.styles.Surface
		if cur.filtering {
			barSt = a.styles.Raised
		}
		a.fill(fR, barSt)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		pw := a.put(fR.X+1, fR.Y, max(0, fR.W-2), prefix, barSt.Foreground(a.palette.Accent))
		textX := fR.X + 1 + pw
		textAvail := max(0, fR.X+fR.W-1-textX)
		ph := "Filter settings" + a.ellipsis() + " (/ to search)"
		if cur.kind == configPageModel {
			ph = "Search models" + a.ellipsis() + " (/ to search)"
		}
		if cur.filtering {
			if cur.kind == configPageModel {
				ph = "Search models" + a.ellipsis()
			} else {
				ph = "Filter" + a.ellipsis()
			}
		}
		cur.filterInput.SyncFrom(cur.filter)
		cx := cur.filterInput.Render(
			a,
			textX, fR.Y, textAvail,
			barSt.Foreground(a.palette.FG),
			barSt.Foreground(a.palette.Muted),
			ph,
			false,
		)
		a.registerClick(fR, func() {
			a.mgr.FocusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.edit = nil
			cur.filtering = true
		})
		if focused && cur.filtering && v.edit == nil && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, fR.Y)
		}
		y++
	}

	listBottom := bottomLimit - editH
	listH := max(1, listBottom-y)

	// 2. Settings items list
	visible := filterConfigItems(allItems, cur.filter)
	if cur.selected >= len(visible) {
		cur.selected = max(0, len(visible)-1)
	}
	if cur.selected < 0 {
		cur.selected = 0
	}
	if cur.selected < cur.scroll {
		cur.scroll = cur.selected
	}
	if cur.selected >= cur.scroll+listH {
		cur.scroll = cur.selected - listH + 1
	}
	maxScroll := max(0, len(visible)-listH)
	if cur.scroll > maxScroll {
		cur.scroll = maxScroll
	}

	hasSB := len(visible) > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	v.listRect = core.Rect{X: inner.X, Y: y, W: contentW, H: listH}
	v.firstRow = cur.scroll

	if len(visible) == 0 {
		a.put(inner.X+2, y, max(0, contentW-3), "No matching settings", a.styles.Muted)
	} else {
		sep := "  ·  "
		if a.ascii {
			sep = "  |  "
		}
		rows := min(listH, len(visible)-cur.scroll)
		for row := 0; row < rows; row++ {
			idx := cur.scroll + row
			it := visible[idx]
			rowY := y + row
			rowR := core.Rect{X: inner.X, Y: rowY, W: contentW, H: 1}
			st := a.styles.Base
			if idx == cur.selected {
				st = a.styles.Selection.Bold(true)
				a.fill(rowR, st)
			}
			bw := 0
			badge := a.cleanASCII(it.badge)
			if badge != "" {
				bw = displayWidth(badge) + 2
				bSt := st.Foreground(a.palette.Muted)
				switch it.badgeStyle {
				case "accent":
					bSt = st.Foreground(a.palette.Accent)
				case "success":
					bSt = st.Foreground(a.palette.Success).Bold(true)
				case "warning":
					bSt = st.Foreground(a.palette.Warning).Bold(true)
				}
				if bw < contentW-6 {
					a.put(rowR.X+rowR.W-bw, rowY, bw, " "+badge+" ", bSt)
				} else {
					bw = 0
				}
			}
			avail := max(4, contentW-bw-3)
			lbl := a.cleanASCII(it.label)
			det := a.cleanASCII(it.detail)
			lw := displayWidth(lbl)
			if det != "" && lw+displayWidth(sep)+4 < avail {
				a.put(rowR.X+2, rowY, avail, a.fit(lbl, avail), st)
				detSt := st.Foreground(a.palette.Muted)
				if idx == cur.selected {
					detSt = st
				}
				a.put(rowR.X+2+lw, rowY, avail-lw, a.fit(sep+det, avail-lw), detSt)
			} else {
				a.put(rowR.X+2, rowY, avail, a.fit(lbl, avail), st)
			}

			clickIdx := idx
			clickAction := it.action
			a.registerClick(rowR, func() {
				a.mgr.FocusPane(p.ID)
				a.SyncFocusWithActivePane()
				v.edit = nil
				cur.filtering = false
				cur.selected = clickIdx
				if clickAction != nil {
					clickAction()
				}
			})
		}
		if hasSB {
			a.drawScrollbar(inner.X+inner.W-1, y, listH, len(visible), cur.scroll, listH)
		}
	}

	// 3. Inline editor panel (when editing text/number/secret)
	if editH > 0 && v.edit != nil {
		ey := listBottom
		g := a.glyphs()
		a.put(inner.X, ey, inner.W, strings.Repeat(g.h, inner.W), a.styles.BorderFocus)
		a.fill(core.Rect{X: inner.X, Y: ey + 1, W: inner.W, H: editH - 1}, a.styles.Raised)
		a.put(inner.X+1, ey+1, max(0, inner.W-2), a.fit(a.cleanASCII(v.edit.title), max(0, inner.W-2)), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		inR := core.Rect{X: inner.X + 1, Y: ey + 2, W: max(0, inner.W-2), H: 1}
		a.fill(inR, a.styles.Surface)
		v.edit.input.SyncFrom(v.edit.value)
		cx := v.edit.input.Render(
			a,
			inR.X+1, inR.Y, max(0, inR.W-2),
			a.styles.Surface.Foreground(a.palette.FG),
			a.styles.Surface.Foreground(a.palette.Muted),
			a.cleanASCII(v.edit.placeholder),
			v.edit.secret,
		)
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, inR.Y)
		}
		a.put(inner.X+1, ey+3, max(0, inner.W-2), a.fit(a.cleanASCII("Enter save · Esc cancel edit"), max(0, inner.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	// 4. Footer hint line
	hint := "j/k move · Enter select · / filter · Esc close"
	if !closable {
		hint = "j/k move · Enter select · / filter"
	}
	if v.edit != nil {
		hint = "Editing value · Enter save · Esc back to " + cur.title()
	} else if cur.filtering {
		hint = "Filtering · Enter keep · Esc clear"
	} else if len(v.stack) > 1 {
		hint = "j/k move · Enter select · / filter · Esc back"
	}
	a.put(inner.X+1, bottomLimit, max(0, inner.W-2), a.fit(a.cleanASCII(hint), max(0, inner.W-2)), a.styles.Muted)
}

func (a *App) handleConfigKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	cur := v.current()

	// 1. Inline editor active: Esc steps back to the current config page.
	if v.edit != nil {
		switch name {
		case "escape":
			v.edit = nil
		case "enter":
			ed := v.edit
			if ed.onSubmit == nil || ed.onSubmit(ed.value) {
				v.edit = nil
			}
		default:
			v.edit.input.SyncFrom(v.edit.value)
			if handled, changed := v.edit.input.HandleKey(e, name); handled && changed {
				v.edit.value = v.edit.input.Value()
			}
		}
		return
	}

	allItems := a.buildConfigItems(v, p.ID)
	visible := filterConfigItems(allItems, cur.filter)

	// 2. Inline filter typing active: Esc clears filter first.
	if cur.filtering {
		switch name {
		case "escape":
			cur.filtering = false
			cur.filter = ""
			cur.filterInput.Clear()
			cur.selected = 0
			cur.scroll = 0
		case "enter":
			cur.filtering = false
		case "up", "ctrl+p":
			if cur.selected > 0 {
				cur.selected--
			}
		case "down", "ctrl+n":
			if cur.selected+1 < len(visible) {
				cur.selected++
			}
		case "backspace":
			cur.filterInput.SyncFrom(cur.filter)
			if cur.filterInput.Empty() {
				cur.filtering = false
			} else if cur.filterInput.Backspace() {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
			}
		default:
			cur.filterInput.SyncFrom(cur.filter)
			if handled, changed := cur.filterInput.HandleKey(e, name); handled && changed {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
			}
		}
		return
	}

	// 3. Normal list navigation: Esc steps back one level (filter -> parent page -> close pane).
	switch name {
	case "escape":
		if cur.filter != "" {
			cur.filter = ""
			cur.filterInput.Clear()
			cur.selected = 0
			cur.scroll = 0
			return
		}
		if v.pop() {
			return
		}
		if a.mgr.CanClosePane(p.ID) {
			a.closePane(p.ID)
		}
	case "backspace", "h", "left":
		v.pop()
	case "/":
		cur.filtering = true
	case "j", "down", "ctrl+n":
		if cur.selected+1 < len(visible) {
			cur.selected++
		}
	case "k", "up":
		if cur.selected > 0 {
			cur.selected--
		}
	case "pageup":
		cur.selected = max(0, cur.selected-8)
	case "pagedown":
		if len(visible) > 0 {
			cur.selected = min(len(visible)-1, cur.selected+8)
		}
	case "home":
		cur.selected = 0
		cur.scroll = 0
	case "g":
		if e.Str() == "G" {
			if len(visible) > 0 {
				cur.selected = len(visible) - 1
			}
		} else {
			cur.selected = 0
			cur.scroll = 0
		}
	case "shift+g", "end":
		if len(visible) > 0 {
			cur.selected = len(visible) - 1
		}
	case "enter", "space", "l", "right":
		if cur.selected >= 0 && cur.selected < len(visible) && visible[cur.selected].action != nil {
			visible[cur.selected].action()
		}
	}
}
