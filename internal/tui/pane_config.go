package tui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/rivo/uniseg"
)

type configPageKind uint8

const (
	configPageRoot configPageKind = iota
	configPageGeneral
	configPageActivityIcons
	configPageExtraPaths
	configPageTools
	configPageTrustedFolders
	configPageAddModel
	configPageModelDetail
	configPageMode
	configPageEffort
	configPageDisplay
	configPageThinking
	configPageEndpoints
	configPageNewProvider
	configPageProviderDetail
	configPageProviderHeaders
	configPageSafety
	configPageHooks
	configPageMCP
	configPageMCPEnv
	configPageMCPHeaders
	configPageSkills
	configPageTheme
	configPageThemeOverrides
	configPageThemeAutoDark
	configPageThemeAutoLight
	configPageSessions
)

type configPageFrame struct {
	advanced       bool
	selectedModels map[string]bool
	kind           configPageKind
	providerID     string
	modelID        string
	mcpID          string
	filter         string
	filterInput    TextInput
	filtering      bool
	selected       int
	scroll         int
}

type configInlineEdit struct {
	title       string
	placeholder string
	value       string
	input       TextInput
	cursor      int // grapheme offset inside value
	scrollX     int // horizontal display-column scroll offset
	secret      bool
	errMsg      string
	onSubmit    func(string) bool
}

type configItem struct {
	id             string
	category       string
	label          string
	detail         string
	badge          string
	badgeStyle     string // "" | "accent" | "success" | "warning" | "muted"
	sourceTag      string // "" | "[project]" | "[env]" | "[cli]"
	modified       bool
	keywords       string
	action         func()
	editAction     func() // optional 'e' shortcut (e.g. edit model metadata)
	deleteAction   func() // optional 'd' shortcut (e.g. delete model)
	activateAction func() // optional 'a' shortcut (e.g. add & activate model)
	onHighlight    func()
	reset          func() // single-key Reset to Default ('r')
}

type newProviderDraft struct {
	id                string
	kind              string
	baseURL           string
	apiKey            string
	apiKeyEnv         string
	allowInsecureHTTP bool
}

func defaultNewProviderDraft() newProviderDraft {
	return newProviderDraft{

		kind: "openai-chat",
	}
}

type configPaneView struct {
	table              viewSettings
	stack              []configPageFrame
	edit               *configInlineEdit
	newProvider        newProviderDraft
	modifiedOnly       bool
	globalSearch       bool
	remotePID          string
	remoteModels       []llm.RemoteModel
	remoteLoading      bool
	remoteSeq          uint64
	sessions           []harness.SessionSummary
	sessionsErr        string
	sessionsDone       bool
	sessionsLoading    bool
	sessionsSeq        uint64
	harnesses          []config.ExternalHarnessStatus
	harnessesDone      bool
	harnessesLoading   bool
	harnessesSeq       uint64
	hookProjectScope   bool
	skills             []skills.Skill
	skillsDone         bool
	skillsLoading      bool
	skillsSeq          uint64
	wsMCP              []config.DiscoveredMCPServer
	wsMCPRoot          string
	wsMCPDone          bool
	secPermPath        string
	secPermWarn        string
	secPermInsecure    bool
	secPermDone        bool
	trustCacheKey      string
	trustCached        bool
	trustDirect        bool
	trustParent        string
	themePreviewActive bool
	themePresets       []config.ThemePreset
	themeChoices       []config.ThemePreset
	modifiedCount      int
	modCountKey        string
	searchableCache    []configItem
	searchableKey      string
	listRect           core.Rect
	firstRow           int
}

func splitGraphemes(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	gr := uniseg.NewGraphemes(s)
	for gr.Next() {
		out = append(out, gr.Str())
	}
	return out
}

func newConfigPaneView() *configPaneView {
	return &configPaneView{
		stack: []configPageFrame{{kind: configPageRoot}},
	}
}

func (v *configPaneView) startEdit(ed *configInlineEdit) {
	if ed == nil {
		v.edit = nil
		return
	}
	ed.input.SetValue(ed.value)
	ed.cursor = len(splitGraphemes(ed.value))
	ed.errMsg = ""
	v.edit = ed
}

func (a *App) invalidateConfigMCPCache() {
	for _, cv := range a.configViews {
		if cv != nil {
			cv.wsMCPDone = false
			cv.wsMCP = nil
		}
	}
}

func (v *configPaneView) setEditError(msg string) {
	if v != nil && v.edit != nil {
		v.edit.errMsg = strings.TrimSpace(msg)
	}
}

func (v *configPaneView) current() *configPageFrame {
	if len(v.stack) == 0 {
		v.stack = []configPageFrame{{kind: configPageRoot}}
	}
	return &v.stack[len(v.stack)-1]
}

func (v *configPaneView) push(f configPageFrame) {
	v.edit = nil
	v.globalSearch = false
	v.stack = append(v.stack, f)
}

func (v *configPaneView) pop() bool {
	v.edit = nil
	if len(v.stack) <= 1 {
		return false
	}
	v.stack = v.stack[:len(v.stack)-1]
	return true
}

func (v *configPaneView) openNewProviderPage() {
	v.modifiedOnly = false
	v.newProvider = defaultNewProviderDraft()
	v.push(configPageFrame{kind: configPageNewProvider})
}

func (v *configPaneView) openAddModelPage(providerID string) {
	v.modifiedOnly = false
	v.remoteSeq++
	v.remoteLoading = false
	v.remotePID = ""
	v.remoteModels = nil
	v.push(configPageFrame{kind: configPageAddModel, providerID: providerID})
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
		if cv != nil && (cv.sessionsLoading || cv.harnessesLoading || cv.skillsLoading || cv.remoteLoading) {
			return true
		}
	}
	return false
}

func (a *App) initConfigPane(p *core.Pane) {
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	if !v.harnessesDone && !v.harnessesLoading {
		a.refreshConfigHarnessesAsync(v)
	}
}

func (a *App) openConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

func (a *App) openHooksConfigPane() {
	p := a.focusKind(core.PaneConfig)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		a.refreshConfigHarnessesAsync(v)
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageHooks},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openNewProviderConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.newProvider = defaultNewProviderDraft()
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
			{kind: configPageNewProvider},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openModelsConfigPane() {
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) openAddModelConfigPane(providerID string) {
	enabled := a.enabledProviderIDs()
	if len(enabled) == 0 {
		a.openNewProviderConfigPane()
		a.Toast("Add a provider first before adding models")
		return
	}
	target := strings.TrimSpace(providerID)
	found := false
	for _, id := range enabled {
		if id == target {
			found = true
			break
		}
	}
	if !found {
		if len(enabled) > 1 {
			a.openAddModelProviderPicker("")
			return
		}
		target = enabled[0]
	}
	p := a.focusKind(core.PaneConfig)
	a.initConfigPane(p)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		v.globalSearch = false
		v.modifiedOnly = false
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageEndpoints},
			{kind: configPageProviderDetail, providerID: target},
		}
		v.openAddModelPage(target)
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
	wsRoot := a.activeWorkspaceRoot()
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
			v.modCountKey = ""
			v.searchableKey = ""
		})
	})
}

func (a *App) refreshConfigSkills(v *configPaneView) {
	if v == nil {
		return
	}
	v.skillsSeq++
	wsRoot := a.activeWorkspaceRoot()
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
	v.modCountKey = ""
	v.searchableKey = ""
}

func (a *App) refreshConfigHarnessesAsync(v *configPaneView) {
	if v == nil {
		return
	}
	if a.harnessDetectFn != nil {
		a.refreshConfigHarnesses(v)
		return
	}
	projectDir := a.activeWorkspaceRoot()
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
			v.modCountKey = ""
			v.searchableKey = ""
		})
	})
}
