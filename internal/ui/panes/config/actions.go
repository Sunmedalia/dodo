package config

import (
	"context"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.editForm != nil {
		res := m.editForm.HandleKey(ev)
		return m.handleEditResult(res, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.searchEdit {
		return m.handleSearchKey(ev, name)
	}

	switch name {
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(sections) {
			m.section = sections[idx].kind
			m.focusSection = false
			m.list.Top()
			m.rebuildRows()
		}
		return nil
	case "/":
		m.enterSearch()
		return nil
	case "m":
		m.modifiedOnly = !m.modifiedOnly
		m.rebuildRows()
		return nil
	case "r", "ctrl+r":
		return runtime.Batch(m.loadConfigCmd("reload"), m.loadEcosystemCmd("reload"))
	case "tab":
		if m.lastWidth >= responsiveSplitMin {
			m.focusSection = !m.focusSection
		}
		return nil
	case "escape":
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.searchRunes = nil
			m.searchCursor = 0
			m.rebuildRows()
		}
		m.noticeText = ""
		return nil
	}

	if m.focusSection {
		switch name {
		case "j", "down":
			m.section = sectionKind((int(m.section) + 1) % len(sections))
			m.list.Top()
			m.rebuildRows()
		case "k", "up":
			m.section = sectionKind((int(m.section) + len(sections) - 1) % len(sections))
			m.list.Top()
			m.rebuildRows()
		case "enter", "right", "l":
			m.focusSection = false
		}
		return nil
	}

	switch name {
	case "left", "h":
		if m.lastWidth >= responsiveSplitMin {
			m.focusSection = true
		}
	case "j", "down":
		m.list.SelectNext()
	case "k", "up":
		m.list.SelectPrev()
	case "pageup":
		m.list.PageUp()
	case "pagedown":
		m.list.PageDown()
	case "home", "g":
		m.list.Top()
	case "end", "G", "shift+g":
		m.list.Bottom()
	case "enter", "space":
		return m.activateSelectedRow(ctx)
	default:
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

func (m *Model) handleSearchKey(ev *tcell.EventKey, name string) runtime.Cmd {
	switch name {
	case "escape":
		m.searchEdit = false
		m.searchQuery = ""
		m.searchRunes = nil
		m.searchCursor = 0
		m.rebuildRows()
	case "enter":
		m.searchEdit = false
		m.searchQuery = string(m.searchRunes)
		m.rebuildRows()
	case "backspace":
		if m.searchCursor > 0 {
			m.searchRunes = append(m.searchRunes[:m.searchCursor-1], m.searchRunes[m.searchCursor:]...)
			m.searchCursor--
			m.searchQuery = string(m.searchRunes)
			m.rebuildRows()
		}
	case "ctrl+u":
		m.searchRunes = nil
		m.searchCursor = 0
		m.searchQuery = ""
		m.rebuildRows()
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
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
			m.insertSearchText(ev.Str())
		}
	}
	return nil
}

func (m *Model) activateSelectedRow(ctx pane.Context) runtime.Cmd {
	row, ok := m.selectedRow()
	if !ok {
		return nil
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
		if ctx.ApplyTheme != nil {
			ctx.ApplyTheme(themeName)
		}
		return m.patchStringSetting("themeName", themeName)
	case rowText, rowInt:
		initVal := row.value
		if initVal == "(auto)" || initVal == "(none)" {
			initVal = ""
		}
		fm := kit.NewFormModal(m.paneUID+":edit", "Edit "+row.label)
		fm.Open("Edit "+row.label, "Save", []kit.FormField{
			{ID: "value", Label: row.label, Kind: kit.FieldText, Value: initVal, Placeholder: row.description},
		}, row.id)
		cp := row
		m.editRow = &cp
		m.editForm = fm
		return nil
	}
	return nil
}

func (m *Model) handleEditResult(res kit.FormResult, ctx pane.Context) runtime.Cmd {
	if cmd, handled := m.finishEcoForm(res); handled {
		return cmd
	}
	if res.Canceled {
		m.editForm = nil
		m.editRow = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	row := m.editRow
	m.editForm = nil
	m.editRow = nil
	if row == nil {
		return nil
	}
	val := strings.TrimSpace(res.Values["value"])
	if row.kind == rowInt {
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			m.setNotice(kit.ToneError, "Invalid integer value: "+val, ctx)
			return nil
		}
		return m.patchIntSetting(row.id, n)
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
	case "trustWorkspace":
		req.TrustWorkspace = &v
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
	case "desktopNotifications":
		req.DesktopNotifications = &v
	case "activityIcons":
		req.ActivityIcons = &v
	case "defaultProvider":
		req.DefaultProvider = &v
	case "defaultModel":
		req.DefaultModel = &v
	case "defaultMode":
		req.DefaultMode = &v
	case "reasoningEffort":
		req.ReasoningEffort = &v
	default:
		return nil
	}
	return m.updateConfigCmd(req)
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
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
		return nil
	}
	switch target.ID {
	case m.btnID("modified"):
		m.modifiedOnly = !m.modifiedOnly
		m.rebuildRows()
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
		return configLoadedMsg{paneUID: paneUID, op: "update", snap: snap, err: err}
	}
}
