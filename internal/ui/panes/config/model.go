package config

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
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
	secWorkspace
	secThemes
	secHooks
	secPaths
	secKeybindings
)

var sections = []struct {
	kind  sectionKind
	label string
}{
	{secGeneral, "General"},
	{secWorkspace, "Workspace"},
	{secThemes, "Themes"},
	{secHooks, "Hooks"},
	{secPaths, "PATH & Tools"},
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
	sourceTag   string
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

	rows           []settingRow
	list           *kit.VirtualList
	editForm       *kit.FormModal
	editRow        *settingRow
	confirmModal   *kit.ConfirmModal
	confirmReq     *appport.EcosystemMutationRequest
	confirmLabel   string
	confirmKind    string // "" | "mutate" | "repair_hook" | "diagnostics"
	confirmHarness *appport.EcosystemExternalHarnessInfo
	confirmScope   string
	eco            appport.EcosystemSnapshot
	ecoLoaded      bool
	ecoFormKind    ecoFormKind
	ecoEditIdx     int
	hookScope      string // "user" | "project"

	noticeText       string
	noticeTone       kit.BadgeTone
	hits             *render.HitMap
	lastMouseBtns    tcell.ButtonMask
	lastWidth        int
	lastHeight       int
	themePreviewing  bool
	lastPreviewTheme string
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
	return m.searchEdit || m.editForm != nil || m.confirmModal != nil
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
		{Key: fmt.Sprintf("1-%d", len(sections)), Label: "Section"},
		{Key: "j/k", Label: "Move"},
		{Key: "Enter", Label: "Edit/Toggle"},
		{Key: "a/d", Label: "Add/Del"},
		{Key: "/", Label: "Search"},
		{Key: "m", Label: "Modified"},
		{Key: "R", Label: "Reset"},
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
			switch strings.ToLower(strings.TrimSpace(ev.Action)) {
			case "search":
				m.enterSearch()
			case "section:hooks":
				m.section = secHooks
				m.focusSection = false
				m.searchQuery = ""
				m.searchEdit = false
				m.list.Top()
				m.rebuildRows()
				m.syncThemePreview(ctx)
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
			m.syncThemePreview(ctx)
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
	if !ctx.Focused && m.themePreviewing {
		m.themePreviewing = false
		m.lastPreviewTheme = ""
		if ctx.RestoreThemePreview != nil {
			ctx.RestoreThemePreview()
		}
	}
	return runtime.Batch(initCmd, cmd)
}

func (m *Model) syncThemePreview(ctx pane.Context) {
	if !ctx.Focused || m.focusSection {
		if m.themePreviewing {
			m.themePreviewing = false
			m.lastPreviewTheme = ""
			if ctx.RestoreThemePreview != nil {
				ctx.RestoreThemePreview()
			}
		}
		return
	}
	if m.editForm != nil {
		if m.editRow != nil && (m.editRow.id == "themeDark" || m.editRow.id == "themeLight") && len(m.editForm.Fields) > 0 {
			name := strings.TrimSpace(m.editForm.Fields[0].Value)
			if name != "" && !strings.EqualFold(name, "auto") && name != m.lastPreviewTheme && ctx.PreviewTheme != nil {
				m.themePreviewing = true
				m.lastPreviewTheme = name
				ctx.PreviewTheme(name)
			}
			return
		}
		if m.themePreviewing {
			m.themePreviewing = false
			m.lastPreviewTheme = ""
			if ctx.RestoreThemePreview != nil {
				ctx.RestoreThemePreview()
			}
		}
		return
	}
	row, ok := m.selectedRow()
	if ok && (row.kind == rowTheme || row.id == "themeDark" || row.id == "themeLight") {
		name := strings.TrimPrefix(row.id, "theme:")
		if row.id == "themeDark" || row.id == "themeLight" {
			name = strings.TrimSpace(row.value)
		}
		if name != "" && !strings.EqualFold(name, "auto") && name != m.lastPreviewTheme && ctx.PreviewTheme != nil {
			m.themePreviewing = true
			m.lastPreviewTheme = name
			ctx.PreviewTheme(name)
		}
		return
	}
	if m.themePreviewing {
		m.themePreviewing = false
		m.lastPreviewTheme = ""
		if ctx.RestoreThemePreview != nil {
			ctx.RestoreThemePreview()
		}
	}
}

func (m *Model) handleConfigLoaded(msg configLoadedMsg, ctx pane.Context) {
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		if m.themePreviewing {
			m.themePreviewing = false
			m.lastPreviewTheme = ""
			if ctx.RestoreThemePreview != nil {
				ctx.RestoreThemePreview()
			}
		}
		opLabel := msg.op
		if strings.HasPrefix(opLabel, "reset:") {
			opLabel = "reset"
		}
		m.setNotice(kit.ToneError, "Config "+opLabel+" failed: "+msg.err.Error(), ctx)
		return
	}
	m.snap = msg.snap
	m.rebuildRows()
	m.syncThemePreview(ctx)
	switch {
	case strings.HasPrefix(msg.op, "reset:"):
		m.setNotice(kit.ToneSuccess, "Reset "+strings.TrimPrefix(msg.op, "reset:")+" to default", ctx)
	case msg.op == "update":
		m.setNotice(kit.ToneSuccess, "Saved configuration", ctx)
	case msg.op == "reload":
		m.setNotice(kit.ToneSuccess, "Reloaded configuration from disk", ctx)
	}
}

func (m *Model) workspaceTrustInfo() (trusted, direct bool, parent string) {
	trusted = m.snap.WorkspaceTrusted
	if !trusted {
		return false, false, ""
	}
	if m.snap.WorkspaceTrustDirect || m.snap.WorkspaceTrustParent != "" {
		return true, m.snap.WorkspaceTrustDirect, m.snap.WorkspaceTrustParent
	}
	if m.ecoLoaded && (m.eco.WorkspaceTrustDirect || m.eco.WorkspaceTrustParent != "") {
		return true, m.eco.WorkspaceTrustDirect, m.eco.WorkspaceTrustParent
	}
	root := filepath.Clean(strings.TrimSpace(m.snap.WorkspaceRoot))
	if root == "" {
		return true, true, ""
	}
	folders := m.snap.TrustedFolders
	if len(folders) == 0 {
		folders = m.eco.TrustedFolders
	}
	if len(folders) == 0 {
		return true, true, ""
	}
	for _, tf := range folders {
		cleanTF := filepath.Clean(strings.TrimSpace(tf))
		if cleanTF == root {
			return true, true, ""
		}
		if rel, err := filepath.Rel(cleanTF, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if parent == "" || len(cleanTF) > len(filepath.Clean(parent)) {
				parent = tf
			}
		}
	}
	if parent != "" {
		return true, false, parent
	}
	return true, true, ""
}

func sectionLabel(sec sectionKind) string {
	for _, s := range sections {
		if s.kind == sec {
			return s.label
		}
	}
	return "Settings"
}

func (m *Model) modifiedCount() int {
	n := 0
	for _, r := range m.allRows() {
		if r.modified || r.sourceTag != "" {
			n++
		}
	}
	return n
}

func (m *Model) allRows() []settingRow {
	s := m.snap
	var rows []settingRow
	srcBadge := func(key string) string {
		if src := strings.TrimSpace(s.SettingSources[key]); src != "" && src != "default" && src != "global" {
			return "[" + src + "]"
		}
		return ""
	}

	// 1. General (Pure Workbench & Terminal settings)
	shellArgsVal := textutil.FormatShellCommand("", s.ShellArgs)
	rows = append(rows,
		settingRow{id: "userName", section: secGeneral, label: "User Name", description: "Display name for inbox messages and groups", value: s.UserName, kind: rowText, modified: s.UserName != "" && s.UserName != "human", badge: srcBadge("userName"), sourceTag: srcBadge("userName")},
		settingRow{id: "desktopNotifications", section: secGeneral, label: "Desktop Notifications", description: "Host terminal OSC notifications (auto|always|off)", value: nonEmpty(s.DesktopNotifications, "auto"), options: []string{"auto", "always", "off"}, kind: rowEnum, modified: s.DesktopNotifications != "" && s.DesktopNotifications != "auto", badge: srcBadge("desktopNotifications"), sourceTag: srcBadge("desktopNotifications")},
		settingRow{id: "terminalNotificationsInbox", section: secGeneral, label: "Terminal Alerts to Inbox", description: "Route PTY OSC 9/99/777 notifications into Inbox", value: boolLabel(s.TerminalNotificationsInbox), boolVal: s.TerminalNotificationsInbox, kind: rowBool, modified: !s.TerminalNotificationsInbox, badge: srcBadge("terminalNotificationsInbox"), sourceTag: srcBadge("terminalNotificationsInbox")},
		settingRow{id: "activityIcons", section: secGeneral, label: "Activity Icons", description: "Glyph set for chrome & status indicators", value: nonEmpty(s.ActivityIcons, "auto"), options: []string{"auto", "nerd", "unicode", "ascii"}, kind: rowEnum, modified: s.ActivityIcons != "" && s.ActivityIcons != "auto", badge: srcBadge("activityIcons"), sourceTag: srcBadge("activityIcons")},
		settingRow{id: "mouseCapture", section: secGeneral, label: "Mouse Capture", description: "Enable mouse click, hover, wheel, and drag", value: boolLabel(s.MouseCapture), boolVal: s.MouseCapture, kind: rowBool, modified: !s.MouseCapture, badge: srcBadge("mouseCapture"), sourceTag: srcBadge("mouseCapture")},
		settingRow{id: "sidebarShowPanes", section: secGeneral, label: "Sidebar Show Panes", description: "Display individual panes inside sidebar tree", value: boolLabel(s.SidebarShowPanes), boolVal: s.SidebarShowPanes, kind: rowBool, modified: s.SidebarShowPanes, badge: srcBadge("sidebarShowPanes"), sourceTag: srcBadge("sidebarShowPanes")},
		settingRow{id: "sidebarLayout", section: secGeneral, label: "Sidebar Layout", description: "Sidebar section arrangement (stacked|tabs)", value: nonEmpty(s.SidebarLayout, "stacked"), options: []string{"stacked", "tabs"}, kind: rowEnum, modified: s.SidebarLayout != "" && s.SidebarLayout != "stacked", badge: srcBadge("sidebarLayout"), sourceTag: srcBadge("sidebarLayout")},
		settingRow{id: "reviewDefaultViewMode", section: secGeneral, label: "Diff Default View", description: "Default diff layout in Review pane (unified|split)", value: nonEmpty(s.ReviewDefaultViewMode, "unified"), options: []string{"unified", "split"}, kind: rowEnum, modified: s.ReviewDefaultViewMode == "split", badge: srcBadge("agentReview.defaultViewMode"), sourceTag: srcBadge("agentReview.defaultViewMode")},
		settingRow{id: "terminalScrollback", section: secGeneral, label: "Terminal Scrollback", description: "Lines kept per terminal pane (500–100000)", value: strconv.Itoa(s.TerminalScrollback), kind: rowInt, modified: s.TerminalScrollback != 0 && s.TerminalScrollback != 10000, badge: srcBadge("terminalScrollback"), sourceTag: srcBadge("terminalScrollback")},
		settingRow{id: "shell", section: secGeneral, label: "Default Shell", description: "Shell binary for new terminal panes", value: nonEmpty(s.Shell, "(system default)"), kind: rowText, modified: s.Shell != "", badge: srcBadge("shell"), sourceTag: srcBadge("shell")},
		settingRow{id: "shellArgs", section: secGeneral, label: "Shell Arguments", description: "Shell-quoted arguments passed to default shell", value: nonEmpty(shellArgsVal, "(none)"), kind: rowText, modified: len(s.ShellArgs) > 0, badge: srcBadge("shellArgs"), sourceTag: srcBadge("shellArgs")},
		settingRow{id: "sessionRestore", section: secGeneral, label: "Session Restore", description: "Startup session recovery policy (prompt|auto|off)", value: nonEmpty(s.SessionRestore, "prompt"), options: []string{"prompt", "auto", "off"}, kind: rowEnum, modified: s.SessionRestore != "" && s.SessionRestore != "prompt", badge: srcBadge("sessionRestore"), sourceTag: srcBadge("sessionRestore")},
		// Agent Configuration shortcuts (opens Agent pane config overlay directly)
		settingRow{id: "agentcfg:providers", section: secGeneral, label: "Agent · Providers", description: "Open Agent Configuration › LLM Providers & Endpoints", value: "Open…", kind: rowText},
		settingRow{id: "agentcfg:models", section: secGeneral, label: "Agent · Models", description: "Open Agent Configuration › Custom Models & Limits", value: "Open…", kind: rowText},
		settingRow{id: "agentcfg:apikeys", section: secGeneral, label: "Agent · API Keys", description: "Open Agent Configuration › API Keys & Secret Backend", value: "Open…", kind: rowText},
		settingRow{id: "agentcfg:mcp", section: secGeneral, label: "Agent · MCP Servers", description: "Open Agent Configuration › MCP Tool Servers & Secrets", value: "Open…", kind: rowText},
		settingRow{id: "agentcfg:skills", section: secGeneral, label: "Agent · Skills", description: "Open Agent Configuration › SKILL.md Modules", value: "Open…", kind: rowText},
		settingRow{id: "agentcfg:safety", section: secGeneral, label: "Agent · Safety & Display", description: "Open Agent Configuration › Modes, Budgets, Sandbox & UI", value: "Open…", kind: rowText},
	)

	// 2. Workspace & Trust
	wsTrusted, wsDirect, wsParent := m.workspaceTrustInfo()
	trustVal := boolLabel(wsTrusted)
	trustDesc := "Allow auto-running project scripts & hooks"
	if wsTrusted && !wsDirect {
		trustVal = "ON (parent)"
		if wsParent != "" {
			trustDesc = "Inherited from " + wsParent + " — manage in Trusted Folders below"
		} else {
			trustDesc = "Inherited from parent folder — manage in Trusted Folders below"
		}
	}
	rows = append(rows,
		settingRow{id: "trustWorkspace", section: secWorkspace, label: "Trust Current Workspace", description: trustDesc, value: trustVal, boolVal: wsTrusted, kind: rowBool, modified: wsTrusted},
		settingRow{id: "workspaceRoot", section: secWorkspace, label: "Workspace Root", description: "Active project directory (Enter to copy)", value: nonEmpty(s.WorkspaceRoot, "(none)"), kind: rowReadOnly},
		settingRow{id: "configPath", section: secWorkspace, label: "User Config File", description: "Global configuration file path (Enter to copy)", value: nonEmpty(s.ConfigPath, "(default)"), kind: rowReadOnly},
		settingRow{id: "projectConfigPath", section: secWorkspace, label: "Project Config File", description: "Per-repository override config path", value: nonEmpty(s.ProjectConfigPath, "(none)"), kind: rowReadOnly},
	)

	// 3. Themes
	isTransparent := !strings.EqualFold(strings.TrimSpace(s.ThemeBackground), "opaque") && !strings.HasPrefix(strings.TrimSpace(s.ThemeBackground), "#")
	rows = append(rows,
		settingRow{id: "themeOpenPicker", section: secThemes, label: "Theme Picker (Live Preview)", description: "Fuzzy-search and preview all built-in & custom themes", value: "Open…", kind: rowText},
		settingRow{id: "themeMode", section: secThemes, label: "Theme Mode", description: "Follow terminal color scheme or force dark/light", value: nonEmpty(s.ThemeMode, "auto"), options: []string{"auto", "dark", "light"}, kind: rowEnum, modified: s.ThemeMode != "" && s.ThemeMode != "auto"},
		settingRow{id: "themeTransparent", section: secThemes, label: "Transparent Background", description: "Keep native terminal background (OFF uses preset canvas color)", value: boolLabel(isTransparent), boolVal: isTransparent, kind: rowBool, modified: !isTransparent},
		settingRow{id: "themeDark", section: secThemes, label: "Auto Dark Preset", description: "Theme preset used when Auto resolves to dark", value: nonEmpty(s.ThemeDark, "dodo"), kind: rowText, modified: s.ThemeDark != "" && s.ThemeDark != "dodo"},
		settingRow{id: "themeLight", section: secThemes, label: "Auto Light Preset", description: "Theme preset used when Auto resolves to light", value: nonEmpty(s.ThemeLight, "github-light"), kind: rowText, modified: s.ThemeLight != "" && s.ThemeLight != "github-light"},
		settingRow{id: "themeBackground", section: secThemes, label: "Custom Background Color", description: "#rrggbb, transparent, opaque, or blank for default", value: nonEmpty(s.ThemeBackground, "(transparent default)"), kind: rowText, modified: s.ThemeBackground != ""},
		settingRow{id: "themeForeground", section: secThemes, label: "Custom Foreground Color", description: "Hex override (#rrggbb) for primary text", value: nonEmpty(s.ThemeForeground, "(theme default)"), kind: rowText, modified: s.ThemeForeground != ""},
		settingRow{id: "themeAccent", section: secThemes, label: "Custom Accent Color", description: "Hex override (#rrggbb) for focus & highlight accent", value: nonEmpty(s.ThemeAccent, "(theme default)"), kind: rowText, modified: s.ThemeAccent != ""},
		settingRow{id: "themeSyntax", section: secThemes, label: "Custom Syntax Palette", description: "Syntax theme override (blank = match active theme)", value: nonEmpty(s.ThemeSyntax, "(theme default)"), kind: rowText, modified: s.ThemeSyntax != ""},
		settingRow{id: "themeResetOverrides", section: secThemes, label: "Reset All Color Overrides", description: "Clear custom background/foreground/accent/syntax overrides", value: "reset", kind: rowText},
	)
	if len(s.ThemePresets) > 0 {
		for _, tp := range s.ThemePresets {
			active := strings.EqualFold(tp.Name, s.ThemeName)
			val := tp.Tone
			if active {
				val = "✓ active"
			}
			desc := tp.Description
			if tp.Custom {
				desc = "[custom] " + desc
			}
			rows = append(rows, settingRow{
				id:          "theme:" + tp.Name,
				section:     secThemes,
				label:       nonEmpty(tp.Label, tp.Name),
				description: desc,
				value:       val,
				boolVal:     active,
				kind:        rowTheme,
				modified:    active,
				badge:       tp.Name,
			})
		}
	} else {
		themes := s.AvailableThemes
		if len(themes) == 0 {
			themes = []string{"dodo", "tokyo-night", "catppuccin-mocha", "github-light", "high-contrast", "auto"}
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
	}

	rows = m.appendEcosystemRows(rows)
	return rows
}

func (m *Model) rebuildRows() {
	all := m.allRows()
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	tokens := strings.Fields(q)
	crossSection := len(tokens) > 0 || m.modifiedOnly
	var out []settingRow
	for _, r := range all {
		if !crossSection && r.section != m.section {
			continue
		}
		if m.modifiedOnly && !r.modified && r.sourceTag == "" {
			continue
		}
		if len(tokens) > 0 {
			hay := strings.ToLower(sectionLabel(r.section) + " " + r.label + " " + r.description + " " + r.value + " " + r.id + " " + r.sourceTag)
			matched := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		if crossSection && !strings.HasPrefix(r.label, "[") {
			r.label = "[" + sectionLabel(r.section) + "] " + r.label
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
