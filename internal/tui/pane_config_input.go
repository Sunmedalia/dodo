package tui

import (
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) handleConfigKey(ev *tcell.EventKey, name string) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	cur := v.current()

	// 1. Inline editor active — full grapheme-safe cursor navigation & mid-string editing via TextInput
	if v.edit != nil {
		switch name {
		case "escape":
			v.edit = nil
		case "enter":
			ed := v.edit
			ed.errMsg = ""
			if ed.onSubmit == nil || ed.onSubmit(ed.value) {
				v.edit = nil
			}
		default:
			v.edit.input.SyncFrom(v.edit.value)
			if handled, changed := v.edit.input.HandleKey(ev, name); handled {
				if changed {
					v.edit.value = v.edit.input.Value()
					v.edit.errMsg = ""
				}
				v.edit.cursor = v.edit.input.Cursor()
			}
		}
		return
	}

	// 2. Search / filter input active
	if cur.filtering {
		switch name {
		case "escape":
			cur.filter = ""
			cur.filterInput.Clear()
			cur.filtering = false
			v.globalSearch = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		case "enter":
			cur.filtering = false
			a.syncConfigHighlight(v, p.ID)
			return
		case "up", "ctrl+p":
			if cur.selected > 0 {
				cur.selected--
				a.syncConfigHighlight(v, p.ID)
			}
			return
		case "down", "ctrl+n":
			visible := a.visibleConfigItems(v, p.ID)
			if cur.selected+1 < len(visible) {
				cur.selected++
				a.syncConfigHighlight(v, p.ID)
			}
			return
		case "backspace":
			cur.filterInput.SyncFrom(cur.filter)
			if cur.filterInput.Empty() {
				cur.filtering = false
			} else if cur.filterInput.Backspace() {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
				a.syncConfigHighlight(v, p.ID)
			}
			return
		default:
			cur.filterInput.SyncFrom(cur.filter)
			if handled, changed := cur.filterInput.HandleKey(ev, name); handled && changed {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
				a.syncConfigHighlight(v, p.ID)
			}
			return
		}
	}

	// 3. Normal Settings list navigation
	visible := a.visibleConfigItems(v, p.ID)
	if cur.selected >= len(visible) {
		cur.selected = max(0, len(visible)-1)
	}
	if cur.selected < 0 {
		cur.selected = 0
	}

	switch name {
	case "ctrl+f":
		v.globalSearch = true
		cur.filtering = true
		cur.selected = 0
		cur.scroll = 0
	case "escape":
		if cur.filter != "" || v.globalSearch {
			cur.filter = ""
			cur.filterInput.Clear()
			v.globalSearch = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		}
		if v.modifiedOnly {
			v.modifiedOnly = false
			cur.selected = 0
			cur.scroll = 0
			a.syncConfigHighlight(v, p.ID)
			return
		}
		if a.popConfigPage(v) {
			return
		}
		if a.workspaceQueryPort().CanClosePane(p.ID) {
			a.closePane(p.ID)
		}
	case "backspace", "left", "h":
		if v.globalSearch {
			v.globalSearch = false
			cur.filter = ""
			cur.filterInput.Clear()
			a.syncConfigHighlight(v, p.ID)
			return
		}
		a.popConfigPage(v)
	case "up", "k":
		if cur.selected > 0 {
			cur.selected--
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "down", "j", "ctrl+n":
		if cur.selected+1 < len(visible) {
			cur.selected++
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "pageup", "pgup":
		cur.selected = max(0, cur.selected-8)
		a.syncConfigHighlightWithVisible(v, visible)
	case "pagedown", "pgdn":
		if len(visible) > 0 {
			cur.selected = min(len(visible)-1, cur.selected+8)
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "home":
		cur.selected = 0
		cur.scroll = 0
		a.syncConfigHighlightWithVisible(v, visible)
	case "g":
		if ev.Str() == "G" {
			if len(visible) > 0 {
				cur.selected = len(visible) - 1
			}
		} else {
			cur.selected = 0
			cur.scroll = 0
		}
		a.syncConfigHighlightWithVisible(v, visible)
	case "shift+g", "end":
		if len(visible) > 0 {
			cur.selected = len(visible) - 1
			a.syncConfigHighlightWithVisible(v, visible)
		}
	case "enter", "right", "l", " ":
		if len(visible) > 0 && visible[cur.selected].action != nil {
			visible[cur.selected].action()
		}
	case "e":
		if len(visible) > 0 && visible[cur.selected].editAction != nil {
			visible[cur.selected].editAction()
		}
	case "d":
		if len(visible) > 0 && visible[cur.selected].deleteAction != nil {
			visible[cur.selected].deleteAction()
		}
	case "a":
		if len(visible) > 0 && visible[cur.selected].activateAction != nil {
			visible[cur.selected].activateAction()
		}
	case "f":
		if cur.kind == configPageAddModel && cur.providerID != "" {
			a.fetchConfigPaneModels(p.ID, cur.providerID)
		}
	case "/":
		cur.filtering = true
	case "m":
		v.modifiedOnly = !v.modifiedOnly
		cur.selected = 0
		cur.scroll = 0
		a.syncConfigHighlight(v, p.ID)
	case "r":
		if len(visible) > 0 {
			if visible[cur.selected].reset != nil {
				visible[cur.selected].reset()
			} else {
				a.Toast("This entry cannot be reset individually")
			}
		}
	}
}

func isThemeConfigPage(k configPageKind) bool {
	return k == configPageTheme || k == configPageThemeAutoDark || k == configPageThemeAutoLight
}

// Keep the full catalog for legacy Auto targets, even when filtering the picker.
func (a *App) configThemePresets(v *configPaneView, active string) (all, visible []config.ThemePreset) {
	if v.themePresets == nil {
		v.themePresets = config.AllThemePresets(a.cfg.FilePath)
		v.themeChoices = selectableThemes(v.themePresets, active)
	}
	return v.themePresets, v.themeChoices
}

func (a *App) enterThemeConfigPage(v *configPaneView, kind configPageKind, selectedName string) {
	v.themePreviewActive = true
	v.themePresets = nil
	v.push(configPageFrame{kind: kind})
	_, visible := a.configThemePresets(v, selectedName)
	idx := 0
	for _, pr := range visible {
		if kind != configPageTheme && strings.EqualFold(pr.Theme.Name, "auto") {
			continue
		}
		if strings.EqualFold(pr.Theme.Name, selectedName) {
			v.current().selected = idx
			break
		}
		idx++
	}
}

func (a *App) popConfigPage(v *configPaneView) bool {
	if v == nil {
		return false
	}
	wasTheme := isThemeConfigPage(v.current().kind)
	if !v.pop() {
		return false
	}
	if wasTheme {
		v.themePresets = nil
	}
	if wasTheme && v.themePreviewActive {
		a.restoreThemePreview()
		if !isThemeConfigPage(v.current().kind) {
			v.themePreviewActive = false
		}
	}
	return true
}

func (a *App) cancelConfigPaneThemePreview(paneID int) {
	if v, ok := a.configViews[paneID]; ok && v != nil && v.themePreviewActive {
		v.themePreviewActive = false
		v.themePresets = nil
		a.restoreThemePreview()
	}
}

func (a *App) configCacheKey(v *configPaneView) string {
	wsRoot := a.activeWorkspaceRoot()
	var agKey string
	if ag := a.activeAgent(); ag != nil {
		snap := ag.Snapshot()
		var mcpSig strings.Builder
		for _, st := range ag.MCPStatus() {
			mcpSig.WriteString(st.ID)
			mcpSig.WriteByte(':')
			mcpSig.WriteString(string(st.State))
			mcpSig.WriteByte(',')
		}
		agKey = snap.ProviderID + "/" + snap.Model + "/" + snap.Mode + "/" + snap.ReasoningEffort + "/" + snap.ThinkingDisplay + "/" + mcpSig.String()
	}
	return fmt.Sprintf("%d|%s|%s|%t|%d|%t|%d|%t|%t|%t|%t|%s|%d|%t|%s|%s",
		a.cfgRevision,
		a.cfg.Theme.Name,
		wsRoot,
		a.ascii,
		v.harnessesSeq,
		v.harnessesDone,
		v.skillsSeq,
		v.skillsDone,
		v.wsMCPDone,
		v.secPermDone,
		v.hookProjectScope,
		v.remotePID,
		len(v.remoteModels),
		v.remoteLoading,
		agKey,
		a.cfg.Theme.Background,
	)
}

func (a *App) cachedSearchableSettings(v *configPaneView, paneID int) []configItem {
	if v == nil {
		return a.allSearchableSettings(v, paneID)
	}
	key := a.configCacheKey(v)
	if v.searchableKey == key && v.searchableCache != nil {
		return v.searchableCache
	}
	items := a.allSearchableSettings(v, paneID)
	// Recompute key after building because allSearchableSettings lazily
	// populates cached flags (wsMCPDone, secPermDone) on first draw.
	key = a.configCacheKey(v)
	v.searchableCache = items
	v.searchableKey = key
	v.modifiedCount = len(filterConfigItems(items, "", true, true))
	v.modCountKey = key
	return items
}

func (a *App) cachedModifiedCount(v *configPaneView, paneID int) int {
	if v == nil {
		return len(filterConfigItems(a.allSearchableSettings(v, paneID), "", true, true))
	}
	key := a.configCacheKey(v)
	if v.modCountKey == key {
		return v.modifiedCount
	}
	_ = a.cachedSearchableSettings(v, paneID)
	return v.modifiedCount
}

func (a *App) syncConfigHighlight(v *configPaneView, paneID int) {
	if v == nil {
		return
	}
	cur := v.current()
	if !isThemeConfigPage(cur.kind) {
		return
	}
	a.syncConfigHighlightWithVisible(v, a.visibleConfigItems(v, paneID))
}

func (a *App) syncConfigHighlightWithVisible(v *configPaneView, visible []configItem) {
	if v == nil {
		return
	}
	cur := v.current()
	if !isThemeConfigPage(cur.kind) {
		return
	}
	if len(visible) == 0 {
		if v.themePreviewActive {
			v.themePreviewActive = false
			a.restoreThemePreview()
		}
		return
	}
	if cur.selected < 0 {
		cur.selected = 0
	}
	if cur.selected >= len(visible) {
		cur.selected = len(visible) - 1
	}
	if visible[cur.selected].onHighlight != nil {
		visible[cur.selected].onHighlight()
	}
}
