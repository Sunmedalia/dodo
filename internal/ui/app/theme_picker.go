package app

import (
	"context"
	"fmt"
	"os"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/term/tty"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
)

type shellConfigLoadedMsg struct {
	snap appport.ConfigSnapshot
	err  error
}

type themeRuntimeState struct {
	cfg        config.Theme
	configPath string
	presets    []config.ThemePreset
	picker     *kit.FuzzyPicker
	previewing bool
	termColors tty.DefaultColors
	scheme     tty.ColorScheme
	noColor    bool
	lowColor   bool
	configErr  string
}

func (m *WorkbenchModel) initThemeState() {
	st := &m.themeState
	st.configPath = strings.TrimSpace(m.opts.ConfigPath)
	st.noColor = m.opts.NoColor || os.Getenv("NO_COLOR") != ""
	st.lowColor = m.opts.LowColor
	st.termColors = tty.ColorsFromEnv()

	cfg := m.opts.ThemeConfig.Clone()
	if cfg.Name == "" && cfg.Mode == "" {
		name := normalizeThemeName(m.opts.ThemeName)
		cfg.Name = name
		if name == "auto" {
			cfg.Mode = "auto"
		}
	}
	st.cfg = cfg
	m.themeName = effectiveThemeLabel(st.cfg)

	st.picker = kit.NewFuzzyPicker("workbench:themepicker", "Switch Theme (Live Preview)")
	st.picker.Placeholder = "Search 47+ built-in & custom themes… (Esc cancels)"
	st.picker.HoverSelects = true
	st.picker.ClickConfirms = true
	st.picker.Modal.FooterHints = []kit.KeyHint{
		{Key: "↑/↓", Label: "Preview"},
		{Key: "Enter", Label: "Apply & Save"},
		{Key: "Esc", Label: "Revert"},
	}

	m.rebuildTheme()
}

func normalizeThemeName(name string) string {
	raw := strings.TrimSpace(name)
	switch strings.ToLower(raw) {
	case "", "auto":
		return "auto"
	case "dark":
		return "dark"
	case "light":
		return "light"
	case "high-contrast", "high_contrast", "highcontrast", "hc":
		return "high-contrast"
	default:
		return raw
	}
}

func effectiveThemeLabel(cfg config.Theme) string {
	if cfg.IsAuto() {
		return "auto"
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	name := strings.TrimSpace(cfg.Name)
	if (mode == "dark" || mode == "light") && (name == "" || strings.EqualFold(name, "auto") || strings.EqualFold(name, "dark") || strings.EqualFold(name, "light")) {
		return mode
	}
	if name != "" {
		return name
	}
	if mode != "" {
		return mode
	}
	return "auto"
}

func (m *WorkbenchModel) themeBuildOpts() theme.BuildOptions {
	st := &m.themeState
	return theme.BuildOptions{
		TermColors:         st.termColors,
		Scheme:             st.scheme,
		TerminalIsLight:    m.terminalIsLight,
		HasTerminalIsLight: true,
		NoColor:            st.noColor,
		LowColor:           st.lowColor,
		ConfigPath:         st.configPath,
		Presets:            st.presets,
		DefaultTransparent: true,
	}
}

func (m *WorkbenchModel) rebuildTheme() {
	m.theme = theme.Build(m.themeState.cfg, m.themeBuildOpts())
}

func (m *WorkbenchModel) setTerminalEnv(colors tty.DefaultColors, scheme tty.ColorScheme, noColor, lowColor bool) {
	m.themeState.termColors = colors
	m.themeState.scheme = scheme
	m.themeState.noColor = noColor || os.Getenv("NO_COLOR") != ""
	m.themeState.lowColor = lowColor
	if isLight, known := tty.DetectedLightMode(scheme, colors, tty.ColorsFromEnv()); known {
		m.terminalIsLight = isLight
	}
	if !m.themeState.previewing {
		m.rebuildTheme()
	}
}

func (m *WorkbenchModel) setTerminalLight(isLight bool) {
	m.terminalIsLight = isLight
	if isLight {
		m.themeState.scheme = tty.ColorSchemeLight
	} else {
		m.themeState.scheme = tty.ColorSchemeDark
	}
	if !m.themeState.previewing {
		m.rebuildTheme()
	}
}

func (m *WorkbenchModel) setThemeName(name string) {
	norm := normalizeThemeName(name)
	m.themeName = norm
	m.themeState.previewing = false
	next := m.mergedThemeConfigForName(norm)
	m.themeState.cfg = next
	m.rebuildTheme()
}

func (m *WorkbenchModel) mergedThemeConfigForName(name string) config.Theme {
	norm := normalizeThemeName(name)
	cur := m.themeState.cfg
	var next config.Theme
	if preset, ok := m.findThemePreset(norm); ok {
		next = preset.Theme.Clone()
	} else {
		next = config.Theme{Name: norm}
	}
	if strings.EqualFold(norm, "auto") {
		next.Name = "auto"
		next.Mode = "auto"
	} else {
		next.Mode = ""
	}
	if strings.TrimSpace(cur.Dark) != "" {
		next.Dark = cur.Dark
	}
	if strings.TrimSpace(cur.Light) != "" {
		next.Light = cur.Light
	}
	if cur.IsTransparent() && !strings.EqualFold(norm, "terminal-default") {
		next.Background = "transparent"
	} else if cur.IsOpaque() && !strings.EqualFold(norm, "terminal-default") {
		next.Background = "opaque"
	}
	if len(cur.Overrides) > 0 {
		next.Overrides = cur.Clone().Overrides
	}
	return next
}

func (m *WorkbenchModel) loadThemePresets() []config.ThemePreset {
	if len(m.themeState.presets) > 0 {
		return m.themeState.presets
	}
	if m.themeState.configPath != "" {
		m.themeState.presets = config.AllThemePresets(m.themeState.configPath)
	} else {
		m.themeState.presets = config.ThemePresets()
	}
	return m.themeState.presets
}

func (m *WorkbenchModel) findThemePreset(name string) (config.ThemePreset, bool) {
	for _, p := range m.loadThemePresets() {
		if strings.EqualFold(p.Theme.Name, name) {
			return p, true
		}
	}
	return config.FindTheme(name)
}

func (m *WorkbenchModel) previewThemeByName(name string) {
	norm := normalizeThemeName(name)
	if norm == "" {
		return
	}
	m.themeState.previewing = true
	cand := m.mergedThemeConfigForName(norm)
	m.theme = theme.Build(cand, m.themeBuildOpts())
}

func (m *WorkbenchModel) restoreThemePreview() {
	if !m.themeState.previewing {
		return
	}
	m.themeState.previewing = false
	m.rebuildTheme()
}

func (m *WorkbenchModel) openThemePicker() {
	m.themeState.presets = nil
	all := m.loadThemePresets()
	active := m.themeName
	featured := config.SelectableThemePresets(all, active)

	seen := make(map[string]bool, len(all)+4)
	items := make([]kit.PickerItem, 0, len(all)+4)
	addItem := func(p config.ThemePreset, category string) {
		key := strings.ToLower(strings.TrimSpace(p.Theme.Name))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		title := strings.TrimSpace(p.Label)
		if title == "" {
			title = p.Theme.Name
		}
		if strings.EqualFold(p.Theme.Name, active) {
			title = "* " + title
		}
		cat := category
		if cat == "" {
			cat = strings.ToUpper(p.Tone())
		}
		if p.Custom {
			cat = "CUSTOM"
		}
		tone := kit.ToneNeutral
		switch p.Tone() {
		case "light":
			tone = kit.ToneWarning
		case "terminal":
			tone = kit.ToneInfo
		}
		items = append(items, kit.PickerItem{
			ID:           p.Theme.Name,
			Title:        title,
			Category:     cat,
			CategoryTone: tone,
			Detail:       p.Description,
			Keywords:     p.Theme.Name + " " + p.Tone() + " " + p.Source,
			Data:         p.Theme.Name,
		})
	}
	for _, p := range featured {
		addItem(p, "")
	}
	for _, p := range all {
		addItem(p, "")
	}
	// Ensure classic v2 quick themes are also searchable.
	for _, classic := range []struct {
		id, label, desc, cat string
	}{
		{"dark", "Classic Dark", "Dark · restrained monochrome slate", "DARK"},
		{"light", "Classic Light", "Light · restrained monochrome paper", "LIGHT"},
	} {
		if !seen[classic.id] {
			seen[classic.id] = true
			title := classic.label
			if strings.EqualFold(classic.id, active) {
				title = "* " + title
			}
			items = append(items, kit.PickerItem{
				ID:           classic.id,
				Title:        title,
				Category:     classic.cat,
				CategoryTone: kit.ToneNeutral,
				Detail:       classic.desc,
				Keywords:     classic.id,
				Data:         classic.id,
			})
		}
	}

	m.themeState.picker.SetItems(items)
	m.themeState.picker.Reset()
	for i, it := range items {
		if strings.EqualFold(it.ID, active) {
			m.themeState.picker.List.Select(i)
			break
		}
	}
	m.prefixArmed = false
	m.overlay = overlayThemePicker
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) handleThemePickerAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.restoreThemePreview()
		m.closeOverlay()
		return nil
	}
	if act.Confirmed {
		name, _ := act.Item.Data.(string)
		if name == "" {
			name = act.Item.ID
		}
		m.themeState.previewing = false
		m.closeOverlay()
		if name != "" {
			return m.setAndPersistTheme(name)
		}
		return nil
	}
	if act.SelectionChanged {
		name, _ := act.Item.Data.(string)
		if name == "" {
			name = act.Item.ID
		}
		if name != "" {
			m.previewThemeByName(name)
		} else {
			m.restoreThemePreview()
		}
	} else if act.Changed {
		if _, ok := m.themeState.picker.Selected(); !ok {
			m.restoreThemePreview()
		}
	}
	return nil
}

func (m *WorkbenchModel) openThemeDropdown(anchorX, anchorY int) {
	isTrans := m.theme.IsTransparent()
	transDetail := "ON"
	if !isTrans {
		transDetail = "OFF"
	}
	items := []kit.MenuItem{
		{ID: "theme_auto", Label: "Auto", Detail: m.theme.ResolvedName, Checked: strings.EqualFold(m.themeName, "auto")},
		{ID: "theme_dark", Label: "Dark", Checked: strings.EqualFold(m.themeName, "dark")},
		{ID: "theme_light", Label: "Light", Checked: strings.EqualFold(m.themeName, "light")},
		{ID: "theme_hc", Label: "High Contrast", Checked: strings.EqualFold(m.themeName, "high-contrast")},
		{Divider: true},
		{ID: "theme:preset:dodo", Label: "Dodo Dark", Checked: strings.EqualFold(m.themeName, "dodo")},
		{ID: "theme:preset:tokyo-night", Label: "Tokyo Night", Checked: strings.EqualFold(m.themeName, "tokyo-night")},
		{ID: "theme:preset:catppuccin-mocha", Label: "Catppuccin Mocha", Checked: strings.EqualFold(m.themeName, "catppuccin-mocha")},
		{ID: "theme:preset:github-light", Label: "GitHub Light", Checked: strings.EqualFold(m.themeName, "github-light")},
		{ID: "theme:preset:terminal-default", Label: "Terminal Default", Checked: strings.EqualFold(m.themeName, "terminal-default")},
		{Divider: true},
		{ID: "toggle_theme_transparent", Label: "Transparent Background", Detail: transDetail, Checked: isTrans},
		{ID: "open_theme_picker", Label: "Browse All Themes (47+)…", Icon: "◐"},
	}
	m.contextMenu.Open("Theme", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) setAndPersistTheme(name string) runtime.Cmd {
	m.setThemeName(name)
	label := m.themeName
	if strings.EqualFold(m.themeName, "auto") {
		label = fmt.Sprintf("auto (%s)", m.theme.ResolvedName)
	}
	return runtime.Batch(
		m.persistThemeCmd(m.themeName),
		m.pushToast(kit.ToastInfo, "Theme", "Switched to "+label),
	)
}

func (m *WorkbenchModel) toggleThemeTransparent() runtime.Cmd {
	nextTransparent := !m.theme.IsTransparent()
	bg := "opaque"
	label := "Opaque preset canvas"
	if nextTransparent {
		bg = "transparent"
		label = "Transparent terminal canvas"
	}
	m.themeState.cfg.Background = bg
	if len(m.themeState.cfg.Overrides) > 0 {
		delete(m.themeState.cfg.Overrides, "background")
	}
	m.themeState.previewing = false
	m.rebuildTheme()

	var persistCmd runtime.Cmd
	if m.opts.Client.Config != nil {
		port := m.opts.Client.Config
		val := bg
		persistCmd = func(ctx context.Context) runtime.Msg {
			_, err := port.UpdateConfig(ctx, appport.ConfigUpdateRequest{
				ThemeBackground: &val,
				Persist:         true,
			})
			return themePersistResultMsg{Err: err}
		}
	}
	return runtime.Batch(persistCmd, m.pushToast(kit.ToastInfo, "Theme", label))
}

func (m *WorkbenchModel) persistThemeCmd(name string) runtime.Cmd {
	if m.opts.Client.Config == nil {
		return nil
	}
	port := m.opts.Client.Config
	val := name
	return func(ctx context.Context) runtime.Msg {
		req := appport.ConfigUpdateRequest{Persist: true}
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "auto":
			req.ThemeMode = &val
			req.ThemeName = &val
		case "dark", "light":
			req.ThemeMode = &val
		case "high-contrast":
			req.ThemeName = &val
		default:
			req.ThemeName = &val
		}
		_, err := port.UpdateConfig(ctx, req)
		return themePersistResultMsg{Err: err}
	}
}

func (m *WorkbenchModel) cycleTheme() runtime.Cmd {
	order := []string{"dark", "light", "high-contrast", "auto"}
	idx := 0
	for i, name := range order {
		if strings.EqualFold(name, m.themeName) {
			idx = (i + 1) % len(order)
			break
		}
	}
	return m.setAndPersistTheme(order[idx])
}

func (m *WorkbenchModel) loadShellConfigCmd() runtime.Cmd {
	if m.opts.Client.Config == nil {
		return nil
	}
	port := m.opts.Client.Config
	return func(ctx context.Context) runtime.Msg {
		snap, err := port.GetConfig(ctx)
		return shellConfigLoadedMsg{snap: snap, err: err}
	}
}

func (m *WorkbenchModel) applyShellConfigSnapshot(snap appport.ConfigSnapshot) runtime.Cmd {
	m.themeState.configErr = strings.TrimSpace(snap.ConfigWatchError)
	if strings.TrimSpace(snap.UserName) != "" {
		m.ops.userName = strings.TrimSpace(snap.UserName)
	}
	if snap.ConfigPath != "" && snap.ConfigPath != m.themeState.configPath {
		m.themeState.configPath = snap.ConfigPath
		m.themeState.presets = nil
		m.prefs.mruLoadedKey = ""
	}
	m.ensureMRULoaded()
	// Sync live workbench behavior preferences from config reload.
	if strings.TrimSpace(snap.DesktopNotifications) != "" {
		m.opts.DesktopNotifications = snap.DesktopNotifications
	}
	if rawIcons := strings.TrimSpace(snap.ActivityIcons); rawIcons != "" {
		resolvedIcons := rawIcons
		if strings.EqualFold(rawIcons, "auto") {
			if strings.TrimSpace(m.opts.AutoIconMode) != "" {
				resolvedIcons = strings.TrimSpace(m.opts.AutoIconMode)
			} else {
				resolvedIcons = "unicode"
			}
		}
		m.opts.IconMode = resolvedIcons
		m.opts.ASCII = strings.EqualFold(resolvedIcons, "ascii")
		if m.splitView != nil {
			m.splitView.ASCII = m.opts.ASCII
		}
	}
	if snap.ConfigPath != "" || snap.ThemeName != "" || snap.ThemeMode != "" || snap.DesktopNotifications != "" || snap.ActivityIcons != "" {
		m.sidebarShowPanes = snap.SidebarShowPanes
	}
	if layoutMode := strings.TrimSpace(snap.SidebarLayout); layoutMode != "" {
		m.sidebarLayout = parseSidebarLayout(layoutMode)
	}
	if snap.Keybindings != nil {
		m.keys = newKeybindingMap(snap.Keybindings)
	}
	if mode := strings.ToLower(strings.TrimSpace(snap.ReviewDefaultViewMode)); mode != "" {
		changed := m.prefs.reviewDefaultMode != "" && mode != m.prefs.reviewDefaultMode
		m.prefs.reviewDefaultMode = mode
		for _, pm := range m.panes {
			applyReviewDefaultViewMode(pm, mode, changed)
		}
	}

	var cmds []runtime.Cmd
	if snap.Keybindings != nil && m.keys != nil && len(m.keys.warnings) > 0 {
		cmds = append(cmds, m.pushToast(kit.ToastWarning, "Keybindings", strings.Join(m.keys.warnings, "; ")))
	}
	if (snap.ConfigPath != "" || m.prefs.mouseCaptureSet) && (!m.prefs.mouseCaptureSet || m.prefs.mouseCapture != snap.MouseCapture) {
		m.prefs.mouseCapture = snap.MouseCapture
		m.prefs.mouseCaptureSet = true
		enabled := snap.MouseCapture
		cmds = append(cmds, func(context.Context) runtime.Msg {
			return runtime.MouseCaptureMsg{Enabled: enabled}
		})
	}

	// Sync theme config when snapshot carries theme info.
	if snap.ThemeName != "" || snap.ThemeMode != "" || snap.ThemeBackground != "" || snap.ThemeForeground != "" || snap.ThemeAccent != "" || len(snap.ThemeOverrides) > 0 {
		cfg := config.Theme{
			Name:       snap.ThemeName,
			Mode:       snap.ThemeMode,
			Dark:       snap.ThemeDark,
			Light:      snap.ThemeLight,
			Background: snap.ThemeBackground,
			Foreground: snap.ThemeForeground,
			Accent:     snap.ThemeAccent,
			Syntax:     snap.ThemeSyntax,
		}
		if len(snap.ThemeOverrides) > 0 {
			cfg.Overrides = make(map[string]string, len(snap.ThemeOverrides))
			for k, v := range snap.ThemeOverrides {
				cfg.Overrides[k] = v
			}
		}
		m.themeState.cfg = cfg
		m.themeName = effectiveThemeLabel(cfg)
		if !m.themeState.previewing {
			m.rebuildTheme()
		}
	}

	if !m.prefs.userNamePrompted && m.opts.ConfigPath != "" && snap.ConfigPath != "" && !snap.UserNameConfigured && m.overlay == overlayNone {
		m.prefs.userNamePrompted = true
		m.openPrompt(promptUserName)
	}
	if len(cmds) == 0 {
		return nil
	}
	return runtime.Batch(cmds...)
}
