package config

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

const responsiveSplitMin = 68

var _ pane.Model = (*Model)(nil)

type sectionKind uint8

const (
	secGeneral sectionKind = iota
	secAgent
	secWorkspace
	secThemes
	secProviders
	secHooks
	secMCP
	secSafety
	secKeybindings
)

var sections = []struct {
	kind  sectionKind
	label string
}{
	{secGeneral, "General"},
	{secAgent, "Agent"},
	{secWorkspace, "Workspace"},
	{secThemes, "Themes"},
	{secProviders, "Providers"},
	{secHooks, "Hooks"},
	{secMCP, "MCP & Skills"},
	{secSafety, "Safety & PATH"},
	{secKeybindings, "Keybindings"},
}

type settingRowKind uint8

const (
	rowText settingRowKind = iota
	rowInt
	rowBool
	rowEnum
	rowTheme
	rowReadOnly
)

type settingRow struct {
	id          string
	section     sectionKind
	label       string
	description string
	value       string
	boolVal     bool
	options     []string
	kind        settingRowKind
	modified    bool
	badge       string
}

type configLoadedMsg struct {
	paneUID string
	op      string
	snap    appport.ConfigSnapshot
	err     error
}

// Model implements pane.Model for the Workbench Settings / Config pane,
// backed strictly by appport.ConfigPort.
type Model struct {
	paneUID     string
	workspaceID int
	port        appport.ConfigPort

	initialized bool
	loading     bool
	hasLoaded   bool
	snap        appport.ConfigSnapshot

	section      sectionKind
	focusSection bool
	modifiedOnly bool
	searchQuery  string
	searchEdit   bool
	searchRunes  []rune
	searchCursor int

	rows        []settingRow
	list        *kit.VirtualList
	editForm    *kit.FormModal
	editRow     *settingRow
	eco         appport.EcosystemSnapshot
	ecoLoaded   bool
	ecoFormKind ecoFormKind

	noticeText    string
	noticeTone    kit.BadgeTone
	hits          *render.HitMap
	lastMouseBtns tcell.ButtonMask
	lastWidth     int
	lastHeight    int
}

// New constructs a Settings/Config pane backed strictly by appport.ConfigPort.
func New(paneUID string, workspaceID int, port appport.ConfigPort) *Model {
	prefix := paneUID
	if prefix == "" {
		prefix = "config"
	}
	vl := kit.NewVirtualList(prefix + ":rows")
	vl.HitKind = render.HitSidebarItem
	vl.ShowScrollbar = true

	return &Model{
		paneUID:     paneUID,
		workspaceID: workspaceID,
		port:        port,
		list:        vl,
		hits:        render.NewHitMap(),
	}
}

// Init triggers the initial asynchronous config load.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return runtime.Batch(m.loadConfigCmd("load"), m.loadEcosystemCmd("load"))
}

// Kind returns "config".
func (m *Model) Kind() string { return "config" }

// PaneUID returns this pane's unique identifier.
func (m *Model) PaneUID() string {
	if m == nil {
		return ""
	}
	return m.paneUID
}

// Title returns "Settings".
func (m *Model) Title() string { return "Settings" }

// Badge returns a concise active filter badge or empty string.
func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	if m.modifiedOnly {
		return "modified"
	}
	return ""
}

// AcceptsRawKeys reports whether search input or an edit modal owns keys.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.searchEdit || m.editForm != nil
}

// FooterHints returns concise key hints for the StatusBar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.searchEdit {
		return []pane.Hint{
			{Key: "Enter", Label: "Apply"},
			{Key: "Esc", Label: "Clear"},
		}
	}
	return []pane.Hint{
		{Key: "1-5", Label: "Section"},
		{Key: "j/k", Label: "Move"},
		{Key: "Enter", Label: "Edit/Toggle"},
		{Key: "/", Label: "Search"},
		{Key: "m", Label: "Modified"},
		{Key: "r", Label: "Reload"},
	}
}

// Update handles MVU messages and returns async commands.
func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if m == nil {
		return nil
	}
	if ctx.Width > 0 {
		m.lastWidth = ctx.Width
	}
	if ctx.Height > 0 {
		m.lastHeight = ctx.Height
	}

	var initCmd runtime.Cmd
	if !m.initialized {
		m.initialized = true
		initCmd = runtime.Batch(m.loadConfigCmd("load"), m.loadEcosystemCmd("load"))
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case configLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleConfigLoaded(ev, ctx)
		}
	case store.EventEnvelopeMsg:
		if ev.Event.NeedsResync() || strings.HasPrefix(ev.Event.Type, "config.") {
			cmd = runtime.Batch(m.loadConfigCmd("load"), m.loadEcosystemCmd("load"))
		}
	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			if strings.EqualFold(strings.TrimSpace(ev.Action), "search") {
				m.enterSearch()
			}
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		if m.editForm != nil {
			m.editForm.HandlePaste(ev.Text)
		} else if m.searchEdit {
			m.insertSearchText(ev.Text)
		}
	case runtime.MouseMsg:
		if ev.EventMouse != nil {
			cmd = m.handleMouse(ev.EventMouse, ctx)
		}
	case runtime.ResizeMsg:
		if ev.Width > 0 {
			m.lastWidth = ev.Width
		}
		if ev.Height > 0 {
			m.lastHeight = ev.Height
		}
	default:
		if ecmd, handled := m.handleEcoMsg(msg, ctx); handled {
			cmd = ecmd
		}
	}
	return runtime.Batch(initCmd, cmd)
}

func (m *Model) handleConfigLoaded(msg configLoadedMsg, ctx pane.Context) {
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Config "+msg.op+" failed: "+msg.err.Error(), ctx)
		return
	}
	m.snap = msg.snap
	m.rebuildRows()
	switch msg.op {
	case "update":
		m.setNotice(kit.ToneSuccess, "Saved configuration", ctx)
	case "reload":
		m.setNotice(kit.ToneSuccess, "Reloaded configuration from disk", ctx)
	}
}

func (m *Model) allRows() []settingRow {
	s := m.snap
	var rows []settingRow

	// General
	rows = append(rows,
		settingRow{id: "userName", section: secGeneral, label: "User Name", description: "Display name for messages and groups", value: s.UserName, kind: rowText, modified: s.UserName != "" && s.UserName != "user"},
		settingRow{id: "terminalScrollback", section: secGeneral, label: "Terminal Scrollback", description: "Lines kept per terminal pane", value: strconv.Itoa(s.TerminalScrollback), kind: rowInt, modified: s.TerminalScrollback != 0 && s.TerminalScrollback != 10000},
		settingRow{id: "mouseCapture", section: secGeneral, label: "Mouse Capture", description: "Enable mouse click, hover, wheel, and drag", value: boolLabel(s.MouseCapture), boolVal: s.MouseCapture, kind: rowBool, modified: !s.MouseCapture},
		settingRow{id: "sidebarShowPanes", section: secGeneral, label: "Sidebar Show Panes", description: "Display individual panes inside sidebar tree", value: boolLabel(s.SidebarShowPanes), boolVal: s.SidebarShowPanes, kind: rowBool, modified: !s.SidebarShowPanes},
		settingRow{id: "desktopNotifications", section: secGeneral, label: "Desktop Notifications", description: "Host OSC notifications when unfocused", value: nonEmpty(s.DesktopNotifications, "auto"), options: []string{"auto", "always", "off"}, kind: rowEnum, modified: s.DesktopNotifications != "" && s.DesktopNotifications != "auto"},
		settingRow{id: "activityIcons", section: secGeneral, label: "Activity Icons", description: "Glyph set for chrome & status indicators", value: nonEmpty(s.ActivityIcons, "unicode"), options: []string{"unicode", "ascii"}, kind: rowEnum, modified: s.ActivityIcons != "" && s.ActivityIcons != "unicode"},
		settingRow{id: "sessionRestore", section: secGeneral, label: "Session Restore", description: "Startup session recovery policy", value: nonEmpty(s.SessionRestore, "prompt"), kind: rowReadOnly},
		settingRow{id: "shell", section: secGeneral, label: "Default Shell", description: "Shell binary for new terminal panes", value: nonEmpty(s.Shell, "(system default)"), kind: rowReadOnly},
	)

	// Agent
	rows = append(rows,
		settingRow{id: "defaultProvider", section: secAgent, label: "Default Provider", description: "Preferred LLM provider ID for native agent", value: nonEmpty(s.DefaultProvider, "(auto)"), kind: rowText, modified: s.DefaultProvider != ""},
		settingRow{id: "defaultModel", section: secAgent, label: "Default Model", description: "Default model ID for new native agent sessions", value: nonEmpty(s.DefaultModel, "(auto)"), kind: rowText, modified: s.DefaultModel != ""},
		settingRow{id: "defaultMode", section: secAgent, label: "Default Agent Mode", description: "Approval policy for tool calls", value: nonEmpty(s.DefaultMode, "auto"), options: []string{"auto", "plan", "ask", "bypass"}, kind: rowEnum, modified: s.DefaultMode != "" && s.DefaultMode != "auto"},
		settingRow{id: "reasoningEffort", section: secAgent, label: "Reasoning Effort", description: "Default thinking/reasoning effort level", value: nonEmpty(s.ReasoningEffort, "default"), options: []string{"default", "off", "low", "medium", "high", "max"}, kind: rowEnum, modified: s.ReasoningEffort != "" && s.ReasoningEffort != "default"},
		settingRow{id: "defaultAgent", section: secAgent, label: "Default Agent", description: "Initial agent preset on workspace creation", value: nonEmpty(s.DefaultAgent, "dodo"), kind: rowReadOnly},
	)

	// Workspace
	rows = append(rows,
		settingRow{id: "trustWorkspace", section: secWorkspace, label: "Trust Current Workspace", description: "Allow auto-running project scripts & hooks", value: boolLabel(s.WorkspaceTrusted), boolVal: s.WorkspaceTrusted, kind: rowBool, modified: s.WorkspaceTrusted},
		settingRow{id: "workspaceRoot", section: secWorkspace, label: "Workspace Root", description: "Active project directory", value: nonEmpty(s.WorkspaceRoot, "(none)"), kind: rowReadOnly},
		settingRow{id: "configPath", section: secWorkspace, label: "User Config File", description: "Global configuration file path", value: nonEmpty(s.ConfigPath, "(default)"), kind: rowReadOnly},
		settingRow{id: "projectConfigPath", section: secWorkspace, label: "Project Config File", description: "Per-repository override config path", value: nonEmpty(s.ProjectConfigPath, "(none)"), kind: rowReadOnly},
	)

	// Themes
	rows = append(rows,
		settingRow{id: "themeMode", section: secThemes, label: "Theme Mode", description: "Follow terminal color scheme or force dark/light", value: nonEmpty(s.ThemeMode, "auto"), options: []string{"auto", "dark", "light"}, kind: rowEnum, modified: s.ThemeMode != "" && s.ThemeMode != "auto"},
	)
	themes := s.AvailableThemes
	if len(themes) == 0 {
		themes = []string{"dark", "light", "high-contrast"}
	}
	for _, tn := range themes {
		active := strings.EqualFold(tn, s.ThemeName)
		val := ""
		if active {
			val = "✓ active"
		}
		rows = append(rows, settingRow{
			id:          "theme:" + tn,
			section:     secThemes,
			label:       tn,
			description: "Press Enter to apply and persist theme",
			value:       val,
			boolVal:     active,
			kind:        rowTheme,
			modified:    active,
		})
	}

	// Providers & Models
	if len(s.Providers) == 0 {
		rows = append(rows, settingRow{id: "providers:empty", section: secProviders, label: "No LLM Providers Configured", description: "Add providers in config.jsonc", kind: rowReadOnly})
	} else {
		for _, p := range s.Providers {
			keyBadge := "○ no key"
			if p.HasAPIKey {
				keyBadge = "✓ key set"
			}
			if p.Disabled {
				keyBadge = "disabled"
			}
			desc := fmt.Sprintf("%s · %d models", p.Kind, p.ModelCount)
			if p.APIKeyEnv != "" {
				desc += " · env:" + p.APIKeyEnv
			}
			rows = append(rows, settingRow{
				id:          "provider:" + p.ID,
				section:     secProviders,
				label:       nonEmpty(p.Name, p.ID),
				description: desc,
				value:       keyBadge,
				kind:        rowReadOnly,
				badge:       p.ID,
			})
		}
	}
	for _, mod := range s.Models {
		var caps []string
		if mod.ContextWindow > 0 {
			caps = append(caps, fmt.Sprintf("%dk ctx", mod.ContextWindow/1000))
		}
		if mod.SupportsThinking {
			caps = append(caps, "thinking")
		}
		if mod.SupportsTools {
			caps = append(caps, "tools")
		}
		val := mod.ProviderID
		if mod.IsDefault {
			val += " ★"
		}
		rows = append(rows, settingRow{
			id:          "model:" + mod.ProviderID + "/" + mod.ModelID,
			section:     secProviders,
			label:       "  " + nonEmpty(mod.Name, mod.ModelID),
			description: strings.Join(caps, " · "),
			value:       val,
			kind:        rowReadOnly,
		})
	}

	rows = m.appendEcosystemRows(rows)
	return rows
}

func (m *Model) rebuildRows() {
	all := m.allRows()
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	var out []settingRow
	for _, r := range all {
		if q == "" && r.section != m.section {
			continue
		}
		if m.modifiedOnly && !r.modified {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(r.label), q) &&
			!strings.Contains(strings.ToLower(r.description), q) &&
			!strings.Contains(strings.ToLower(r.value), q) &&
			!strings.Contains(strings.ToLower(r.id), q) {
			continue
		}
		out = append(out, r)
	}
	m.rows = out
	m.list.SetCount(len(out))
}

func (m *Model) selectedRow() (settingRow, bool) {
	idx := m.list.Selection
	if idx < 0 || idx >= len(m.rows) {
		return settingRow{}, false
	}
	return m.rows[idx], true
}

func (m *Model) setNotice(tone kit.BadgeTone, text string, ctx pane.Context) {
	m.noticeTone = tone
	m.noticeText = text
	if ctx.Notify != nil && text != "" {
		kind := "info"
		switch tone {
		case kit.ToneSuccess:
			kind = "success"
		case kit.ToneWarning:
			kind = "warning"
		case kit.ToneError:
			kind = "error"
		}
		ctx.Notify(kind, text)
	}
}

func boolLabel(b bool) string {
	if b {
		return "ON"
	}
	return "OFF"
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
