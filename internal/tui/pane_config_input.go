package tui

import (
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *settingsController) handleConfigKey(ev *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	if vs.WS == nil || vs.ActivePaneID == 0 {
		return
	}
	paneID := vs.ActivePaneID
	if sum, ok := paneQueryPort(a).PaneSummary(paneID); !ok || sum.Kind != core.PaneConfig {
		return
	}
	v := c.configView(paneID)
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
			c.syncConfigHighlight(v, paneID)
			return
		case "enter":
			cur.filtering = false
			c.syncConfigHighlight(v, paneID)
			return
		case "up", "ctrl+p":
			if cur.selected > 0 {
				cur.selected--
				c.syncConfigHighlight(v, paneID)
			}
			return
		case "down", "ctrl+n":
			visible := c.visibleConfigItems(v, paneID)
			if cur.selected+1 < len(visible) {
				cur.selected++
				c.syncConfigHighlight(v, paneID)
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
				c.syncConfigHighlight(v, paneID)
			}
			return
		default:
			cur.filterInput.SyncFrom(cur.filter)
			if handled, changed := cur.filterInput.HandleKey(ev, name); handled && changed {
				cur.filter = cur.filterInput.Value()
				cur.selected = 0
				cur.scroll = 0
				c.syncConfigHighlight(v, paneID)
			}
			return
		}
	}

	// 3. Normal Settings list navigation
	visible := c.visibleConfigItems(v, paneID)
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
			c.syncConfigHighlight(v, paneID)
			return
		}
		if v.modifiedOnly {
			v.modifiedOnly = false
			cur.selected = 0
			cur.scroll = 0
			c.syncConfigHighlight(v, paneID)
			return
		}
		if c.popConfigPage(v) {
			return
		}
		if paneQueryPort(a).CanClosePane(paneID) {
			a.closePane(paneID)
		}
	case "backspace", "left", "h":
		if v.globalSearch {
			v.globalSearch = false
			cur.filter = ""
			cur.filterInput.Clear()
			c.syncConfigHighlight(v, paneID)
			return
		}
		c.popConfigPage(v)
	case "up", "k":
		if cur.selected > 0 {
			cur.selected--
			c.syncConfigHighlightWithVisible(v, visible)
		}
	case "down", "j", "ctrl+n":
		if cur.selected+1 < len(visible) {
			cur.selected++
			c.syncConfigHighlightWithVisible(v, visible)
		}
	case "pageup", "pgup":
		cur.selected = max(0, cur.selected-8)
		c.syncConfigHighlightWithVisible(v, visible)
	case "pagedown", "pgdn":
		if len(visible) > 0 {
			cur.selected = min(len(visible)-1, cur.selected+8)
			c.syncConfigHighlightWithVisible(v, visible)
		}
	case "home":
		cur.selected = 0
		cur.scroll = 0
		c.syncConfigHighlightWithVisible(v, visible)
	case "g":
		if ev.Str() == "G" {
			if len(visible) > 0 {
				cur.selected = len(visible) - 1
			}
		} else {
			cur.selected = 0
			cur.scroll = 0
		}
		c.syncConfigHighlightWithVisible(v, visible)
	case "shift+g", "end":
		if len(visible) > 0 {
			cur.selected = len(visible) - 1
			c.syncConfigHighlightWithVisible(v, visible)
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
			c.fetchConfigPaneModels(paneID, cur.providerID)
		}
	case "/":
		cur.filtering = true
	case "m":
		v.modifiedOnly = !v.modifiedOnly
		cur.selected = 0
		cur.scroll = 0
		c.syncConfigHighlight(v, paneID)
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
func (c *settingsController) configThemePresets(v *configPaneView, active string) (all, visible []config.ThemePreset) {
	a := c.a
	if v.themePresets == nil {
		v.themePresets = config.AllThemePresets(a.cfg.FilePath)
		v.themeChoices = selectableThemes(v.themePresets, active)
	}
	return v.themePresets, v.themeChoices
}

func (c *settingsController) enterThemeConfigPage(v *configPaneView, kind configPageKind, selectedName string) {
	v.themePreviewActive = true
	v.themePresets = nil
	v.push(configPageFrame{kind: kind})
	_, visible := c.configThemePresets(v, selectedName)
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

func (c *settingsController) popConfigPage(v *configPaneView) bool {
	a := c.a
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

func (c *settingsController) cancelConfigPaneThemePreview(paneID int) {
	a := c.a
	if v, ok := a.configViews[paneID]; ok && v != nil && v.themePreviewActive {
		v.themePreviewActive = false
		v.themePresets = nil
		a.restoreThemePreview()
	}
}

func (c *settingsController) configCacheKey(v *configPaneView) string {
	a := c.a
	wsRoot := a.activeWorkspaceRoot()
	var agKey string
	if ag := a.modalCtrl.activeAgent(); ag != nil {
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

func (c *settingsController) cachedSearchableSettings(v *configPaneView, paneID int) []configItem {
	if v == nil {
		return c.allSearchableSettings(v, paneID)
	}
	key := c.configCacheKey(v)
	if v.searchableKey == key && v.searchableCache != nil {
		return v.searchableCache
	}
	items := c.allSearchableSettings(v, paneID)
	// Recompute key after building because allSearchableSettings lazily
	// populates cached flags (wsMCPDone, secPermDone) on first draw.
	key = c.configCacheKey(v)
	v.searchableCache = items
	v.searchableKey = key
	v.modifiedCount = len(filterConfigItems(items, "", true, true))
	v.modCountKey = key
	return items
}

func (c *settingsController) cachedModifiedCount(v *configPaneView, paneID int) int {
	if v == nil {
		return len(filterConfigItems(c.allSearchableSettings(v, paneID), "", true, true))
	}
	key := c.configCacheKey(v)
	if v.modCountKey == key {
		return v.modifiedCount
	}
	_ = c.cachedSearchableSettings(v, paneID)
	return v.modifiedCount
}

func (c *settingsController) syncConfigHighlight(v *configPaneView, paneID int) {
	if v == nil {
		return
	}
	cur := v.current()
	if !isThemeConfigPage(cur.kind) {
		return
	}
	c.syncConfigHighlightWithVisible(v, c.visibleConfigItems(v, paneID))
}

func (c *settingsController) syncConfigHighlightWithVisible(v *configPaneView, visible []configItem) {
	a := c.a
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
