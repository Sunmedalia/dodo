package config

import (
	"context"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.confirmModal != nil {
		return m.handleConfirmResult(m.confirmModal.HandleKey(ev), ctx)
	}
	if m.editForm != nil {
		res := m.editForm.HandleKey(ev)
		return m.handleEditResult(res, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.searchEdit {
		return m.handleSearchKey(ev, name, ctx)
	}

	switch name {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(sections) {
			m.section = sections[idx].kind
			m.focusSection = false
			m.list.Top()
			m.rebuildRows()
			m.syncThemePreview(ctx)
		}
		return nil
	case "/", "ctrl+f":
		m.enterSearch()
		return nil
	case "m":
		m.modifiedOnly = !m.modifiedOnly
		m.rebuildRows()
		m.syncThemePreview(ctx)
		return nil
	case "r", "ctrl+r":
		return runtime.Batch(m.loadConfigCmd("reload"), m.loadEcosystemCmd("reload"))
	case "R", "shift+r":
		return m.resetSelectedSetting(ctx)
	case "tab":
		if m.lastWidth >= responsiveSplitMin {
			m.focusSection = !m.focusSection
			m.syncThemePreview(ctx)
		}
		return nil
	case "escape":
		if m.themePreviewing {
			m.themePreviewing = false
			m.lastPreviewTheme = ""
			if ctx.RestoreThemePreview != nil {
				ctx.RestoreThemePreview()
			}
		}
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.searchRunes = nil
			m.searchCursor = 0
			m.rebuildRows()
			m.syncThemePreview(ctx)
			return nil
		}
		if m.modifiedOnly {
			m.modifiedOnly = false
			m.rebuildRows()
			m.syncThemePreview(ctx)
			return nil
		}
		if m.noticeText != "" {
			m.noticeText = ""
			return nil
		}
		if ctx.ClosePane != nil {
			ctx.ClosePane()
		}
		return nil
	}

	if m.focusSection {
		switch name {
		case "j", "down":
			m.section = sectionKind((int(m.section) + 1) % len(sections))
			m.list.Top()
			m.rebuildRows()
			m.syncThemePreview(ctx)
		case "k", "up":
			m.section = sectionKind((int(m.section) + len(sections) - 1) % len(sections))
			m.list.Top()
			m.rebuildRows()
			m.syncThemePreview(ctx)
		case "enter", "right", "l":
			m.focusSection = false
			m.syncThemePreview(ctx)
		}
		return nil
	}

	switch name {
	case "left", "h":
		if m.lastWidth >= responsiveSplitMin {
			m.focusSection = true
			m.syncThemePreview(ctx)
		}
	case "j", "down":
		m.list.SelectNext()
		m.syncThemePreview(ctx)
	case "k", "up":
		m.list.SelectPrev()
		m.syncThemePreview(ctx)
	case "pageup":
		m.list.PageUp()
		m.syncThemePreview(ctx)
	case "pagedown":
		m.list.PageDown()
		m.syncThemePreview(ctx)
	case "home", "g":
		m.list.Top()
		m.syncThemePreview(ctx)
	case "end", "G", "shift+g":
		m.list.Bottom()
		m.syncThemePreview(ctx)
	case "enter", "space":
		return m.activateSelectedRow(ctx)
	default:
		if cmd, ok := m.handleBotKey(name, ctx); ok {
			return cmd
		}
		if cmd, ok := m.handleEcoKey(name, ctx); ok {
			return cmd
		}
	}
	return nil
}

func (m *Model) enterSearch() {
	m.searchEdit = true
	m.searchRunes = []rune(m.searchQuery)
	m.searchCursor = len(m.searchRunes)
}

func (m *Model) insertSearchText(s string) {
	clean := strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
	add := []rune(clean)
	if len(add) == 0 {
		return
	}
	next := make([]rune, 0, len(m.searchRunes)+len(add))
	next = append(next, m.searchRunes[:m.searchCursor]...)
	next = append(next, add...)
	next = append(next, m.searchRunes[m.searchCursor:]...)
	m.searchRunes = next
	m.searchCursor += len(add)
	m.searchQuery = string(m.searchRunes)
	m.rebuildRows()
}

func (m *Model) handleSearchKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "escape":
		m.searchEdit = false
		m.searchQuery = ""
		m.searchRunes = nil
		m.searchCursor = 0
		m.rebuildRows()
		m.syncThemePreview(ctx)
	case "enter":
		m.searchEdit = false
		m.searchQuery = string(m.searchRunes)
		m.rebuildRows()
		m.syncThemePreview(ctx)
	case "up", "ctrl+p":
		m.list.SelectPrev()
		m.syncThemePreview(ctx)
	case "down", "ctrl+n":
		m.list.SelectNext()
		m.syncThemePreview(ctx)
	case "backspace":
		if len(m.searchRunes) == 0 {
			m.searchEdit = false
			return nil
		}
		if m.searchCursor > 0 {
			m.searchRunes = append(m.searchRunes[:m.searchCursor-1], m.searchRunes[m.searchCursor:]...)
			m.searchCursor--
			m.searchQuery = string(m.searchRunes)
			m.rebuildRows()
			m.syncThemePreview(ctx)
		}
	case "ctrl+u":
		m.searchRunes = nil
		m.searchCursor = 0
		m.searchQuery = ""
		m.rebuildRows()
		m.syncThemePreview(ctx)
	case "left":
		if m.searchCursor > 0 {
			m.searchCursor--
		}
	case "right":
		if m.searchCursor < len(m.searchRunes) {
			m.searchCursor++
		}
	case "space":
		m.insertSearchText(" ")
		m.syncThemePreview(ctx)
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
			m.insertSearchText(ev.Str())
			m.syncThemePreview(ctx)
		}
	}
	return nil
}

func (m *Model) activateSelectedRow(ctx pane.Context) runtime.Cmd {
	row, ok := m.selectedRow()
	if !ok {
		return nil
	}
	if cmd, handled := m.activateBotRow(row, ctx); handled {
		return cmd
	}
	if cmd, handled := m.activateEcoRow(row, ctx); handled {
		return cmd
	}
	switch row.kind {
	case rowReadOnly:
		if row.value != "" && ctx.CopyText != nil {
			ctx.CopyText(row.value)
			m.setNotice(kit.ToneInfo, "Copied "+row.label, ctx)
		}
		return nil
	case rowBool:
		if row.id == "trustWorkspace" {
			trusted, direct, parent := m.workspaceTrustInfo()
			if trusted && !direct {
				msg := "Trusted via parent folder — remove it in Trusted Folders below"
				if parent != "" {
					msg = "Trusted via parent " + parent + " — remove it in Trusted Folders below"
				}
				m.setNotice(kit.ToneWarning, msg, ctx)
				if parent != "" {
					targetID := "eco:trusted:" + parent
					for i, r := range m.rows {
						if r.id == targetID {
							m.list.Select(i)
							break
						}
					}
				}
				return nil
			}
		}
		next := !row.boolVal
		return m.patchBoolSetting(row.id, next)
	case rowEnum:
		if len(row.options) == 0 {
			return nil
		}
		curIdx := 0
		for i, opt := range row.options {
			if strings.EqualFold(opt, row.value) {
				curIdx = i
				break
			}
		}
		nextVal := row.options[(curIdx+1)%len(row.options)]
		return m.patchStringSetting(row.id, nextVal)
	case rowTheme:
		themeName := strings.TrimPrefix(row.id, "theme:")
		m.themePreviewing = false
		m.lastPreviewTheme = ""
		if ctx.ApplyTheme != nil {
			ctx.ApplyTheme(themeName)
			return nil
		}
		return m.patchStringSetting("themeName", themeName)
	case rowText, rowInt:
		if row.id == "themeOpenPicker" {
			if m.themePreviewing {
				m.themePreviewing = false
				m.lastPreviewTheme = ""
				if ctx.RestoreThemePreview != nil {
					ctx.RestoreThemePreview()
				}
			}
			if ctx.OpenThemePicker != nil {
				ctx.OpenThemePicker()
			}
			return nil
		}
		if row.id == "themeResetOverrides" {
			return m.updateConfigCmd(appport.ConfigUpdateRequest{ResetThemeOverrides: true, Persist: true})
		}
		initVal := row.value
		if initVal == "(auto)" || initVal == "(none)" || initVal == "(system default)" || initVal == "(theme default)" || initVal == "(transparent default)" || initVal == "(protocol default)" || initVal == "(default for protocol)" || initVal == "(not set)" {
			initVal = ""
		}
		fm := kit.NewFormModal(m.paneUID+":edit", "Edit "+row.label)
		field := kit.FormField{ID: "value", Label: row.label, Kind: kit.FieldText, Value: initVal, Placeholder: row.description}
		if row.id == "themeDark" || row.id == "themeLight" {
			opts := m.themePresetChoices(initVal)
			if len(opts) > 0 {
				idx := 0
				for i, o := range opts {
					if strings.EqualFold(o, initVal) {
						idx = i
						break
					}
				}
				field = kit.FormField{
					ID:        "value",
					Label:     row.label,
					Kind:      kit.FieldSelect,
					Options:   opts,
					OptionIdx: idx,
					Value:     opts[idx],
				}
			}
		}
		fm.Open("Edit "+row.label, "Save", []kit.FormField{field}, row.id)
		cp := row
		m.editRow = &cp
		m.editForm = fm
		m.syncThemePreview(ctx)
		return nil
	}
	return nil
}

func (m *Model) themePresetChoices(cur string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || strings.EqualFold(name, "auto") || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	if cur != "" {
		add(cur)
	}
	for _, p := range m.snap.ThemePresets {
		add(p.Name)
	}
	for _, n := range m.snap.AvailableThemes {
		add(n)
	}
	return out
}

func isValidHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (m *Model) handleEditResult(res kit.FormResult, ctx pane.Context) runtime.Cmd {
	if cmd, handled := m.finishEcoForm(res); handled {
		return cmd
	}
	if res.Canceled {
		m.editForm = nil
		m.editRow = nil
		m.syncThemePreview(ctx)
		return nil
	}
	if !res.Submitted {
		m.syncThemePreview(ctx)
		return nil
	}
	row := m.editRow
	if row == nil {
		m.editForm = nil
		return nil
	}
	val := strings.TrimSpace(res.Values["value"])
	setErr := func(msg string) runtime.Cmd {
		if m.editForm != nil {
			m.editForm.Error = msg
		}
		return nil
	}
	if bcmd, errMsg, handled := m.finishBotEdit(*row, val); handled {
		if errMsg != "" {
			return setErr(errMsg)
		}
		m.editForm = nil
		m.editRow = nil
		return bcmd
	}
	if row.kind == rowInt {
		n, err := strconv.Atoi(val)
		if row.id == "terminalScrollback" {
			if err != nil || n < 500 || n > 100000 {
				return setErr("Enter scrollback lines between 500 and 100000")
			}
		} else if err != nil || n < 0 {
			return setErr("Invalid integer value: " + val)
		}
		m.editForm = nil
		m.editRow = nil
		return m.patchIntSetting(row.id, n)
	}
	switch row.id {
	case "themeBackground":
		if val != "" && !strings.EqualFold(val, "transparent") && !strings.EqualFold(val, "none") && !strings.EqualFold(val, "opaque") && !isValidHexColor(val) {
			return setErr("Enter #RRGGBB, transparent, opaque, or blank")
		}
	case "themeForeground", "themeAccent":
		if val != "" && !isValidHexColor(val) {
			return setErr("Enter a valid #RRGGBB hex color (or blank to reset)")
		}
	}
	m.editForm = nil
	m.editRow = nil
	if (row.id == "themeDark" || row.id == "themeLight") && m.themePreviewing {
		m.themePreviewing = false
		m.lastPreviewTheme = ""
		if ctx.RestoreThemePreview != nil {
			ctx.RestoreThemePreview()
		}
	}
	return m.patchStringSetting(row.id, val)
}

func (m *Model) patchBoolSetting(id string, v bool) runtime.Cmd {
	req := appport.ConfigUpdateRequest{Persist: true}
	switch id {
	case "mouseCapture":
		req.MouseCapture = &v
	case "sidebarShowPanes":
		req.SidebarShowPanes = &v
	case "terminalNotificationsInbox":
		req.TerminalNotificationsInbox = &v
	case "trustWorkspace":
		req.TrustWorkspace = &v
	case "themeTransparent":
		bg := "opaque"
		if v {
			bg = "transparent"
		}
		req.ThemeBackground = &bg
	default:
		return nil
	}
	return m.updateConfigCmd(req)
}

func (m *Model) patchIntSetting(id string, v int) runtime.Cmd {
	req := appport.ConfigUpdateRequest{Persist: true}
	switch id {
	case "terminalScrollback":
		req.TerminalScrollback = &v
	default:
		return nil
	}
	return m.updateConfigCmd(req)
}

func (m *Model) patchStringSetting(id, v string) runtime.Cmd {
	req := appport.ConfigUpdateRequest{Persist: true}
	switch id {
	case "userName":
		req.UserName = &v
	case "themeName":
		req.ThemeName = &v
	case "themeMode":
		req.ThemeMode = &v
	case "themeDark":
		req.ThemeDark = &v
	case "themeLight":
		req.ThemeLight = &v
	case "themeBackground":
		req.ThemeBackground = &v
	case "themeForeground":
		req.ThemeForeground = &v
	case "themeAccent":
		req.ThemeAccent = &v
	case "themeSyntax":
		req.ThemeSyntax = &v
	case "desktopNotifications":
		req.DesktopNotifications = &v
	case "sidebarLayout":
		req.SidebarLayout = &v
	case "activityIcons":
		req.ActivityIcons = &v
	case "reviewDefaultViewMode":
		req.ReviewDefaultViewMode = &v
	case "shell":
		req.Shell = &v
	case "shellArgs":
		args := textutil.ParseShellArgs(v)
		req.ShellArgs = &args
	case "sessionRestore":
		req.SessionRestore = &v
	default:
		return nil
	}
	return m.updateConfigCmd(req)
}

func (m *Model) resetSelectedSetting(ctx pane.Context) runtime.Cmd {
	row, ok := m.selectedRow()
	if !ok {
		return nil
	}
	resetMap := map[string]string{
		"userName":                   "userName",
		"desktopNotifications":       "desktopNotifications",
		"terminalNotificationsInbox": "terminalNotificationsInbox",
		"activityIcons":              "activityIcons",
		"mouseCapture":               "mouseCapture",
		"sidebarShowPanes":           "sidebarShowPanes",
		"sidebarLayout":              "sidebarLayout",
		"reviewDefaultViewMode":      "agentReview.defaultViewMode",
		"terminalScrollback":         "terminalScrollback",
		"shell":                      "shell",
		"shellArgs":                  "shellArgs",
		"sessionRestore":             "sessionRestore",
		"themeMode":                  "theme.mode",
		"themeTransparent":           "theme.background",
		"themeDark":                  "theme.dark",
		"themeLight":                 "theme.light",
		"themeBackground":            "theme.background",
		"themeForeground":            "theme.foreground",
		"themeAccent":                "theme.accent",
		"themeSyntax":                "theme.syntax",
		"bot:enabled":                "bot.enabled",
		"bot:kind":                   "bot.kind",
		"bot:baseUrl":                "bot.baseURL",
		"bot:model":                  "bot.model",
		"bot:apiKeyEnv":              "bot.apiKeyEnv",
		"bot:confirmDestructive":     "bot.confirmDestructive",
		"bot:maxSteps":               "bot.maxSteps",
		"bot:timeoutSec":             "bot.timeoutSec",
		"bot:allowInsecureHttp":      "bot.allowInsecureHTTP",
		"bot:promptCacheTtl":         "bot.promptCacheTTL",
		"bot:messageCacheTtl":        "bot.messageCacheTTL",
	}
	key, ok := resetMap[row.id]
	if !ok {
		m.setNotice(kit.ToneInfo, "This entry cannot be reset individually", ctx)
		return nil
	}
	return m.updateConfigCmdWithOp("reset:"+row.label, appport.ConfigUpdateRequest{ResetSettingKey: key, Persist: true})
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if m.confirmModal != nil {
		return m.handleConfirmResult(m.confirmModal.HandleMouse(ev, m.hits), ctx)
	}
	if m.editForm != nil {
		return m.handleEditResult(m.editForm.HandleMouse(ev, m.hits), ctx)
	}
	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	isWheel := btns&(tcell.WheelUp|tcell.WheelDown) != 0

	if isWheel || primaryPressed {
		if handled, idx := m.list.HandleMouse(ev, m.hits); handled {
			m.focusSection = false
			m.syncThemePreview(ctx)
			if primaryPressed && idx >= 0 && idx < len(m.rows) {
				return m.activateSelectedRow(ctx)
			}
			return nil
		}
	}
	if !primaryPressed {
		return nil
	}
	x, y := ev.Position()
	target, ok := m.hits.Hit(x, y)
	if !ok || target.Kind != render.HitButton {
		return nil
	}
	if sec, ok := target.Data.(sectionKind); ok {
		m.section = sec
		m.focusSection = false
		m.list.Top()
		m.rebuildRows()
		m.syncThemePreview(ctx)
		return nil
	}
	switch target.ID {
	case m.btnID("modified"):
		m.modifiedOnly = !m.modifiedOnly
		m.rebuildRows()
		m.syncThemePreview(ctx)
	case m.btnID("reload"):
		return runtime.Batch(m.loadConfigCmd("reload"), m.loadEcosystemCmd("reload"))
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "config"
	}
	return prefix + ":btn:" + name
}

func (m *Model) loadConfigCmd(op string) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.loading = true
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		var (
			snap appport.ConfigSnapshot
			err  error
		)
		if op == "reload" {
			snap, err = port.ReloadConfig(ctx)
		} else {
			snap, err = port.GetConfig(ctx)
		}
		return configLoadedMsg{paneUID: paneUID, op: op, snap: snap, err: err}
	}
}

func (m *Model) updateConfigCmd(req appport.ConfigUpdateRequest) runtime.Cmd {
	return m.updateConfigCmdWithOp("update", req)
}

func (m *Model) updateConfigCmdWithOp(op string, req appport.ConfigUpdateRequest) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.UpdateConfig(ctx, req)
		return configLoadedMsg{paneUID: paneUID, op: op, snap: snap, err: err}
	}
}
