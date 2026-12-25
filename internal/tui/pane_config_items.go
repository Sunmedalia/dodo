package tui

import (
	"fmt"
	"os"
	"strings"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
	"dodo/internal/core"
)

func (c *settingsController) refreshConfigHarnesses(v *configPaneView) {
	a := c.a
	a.modalCtrl.invalidateHookedToolsCache()
	if v == nil {
		return
	}
	v.harnessesSeq++
	projectDir := a.activeWorkspaceRoot()
	detect := c.harnessDetectFn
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
	v.modCountKey = ""
	v.searchableKey = ""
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
	prefix := home + string(os.PathSeparator)
	if strings.HasPrefix(p, prefix) {
		return "~" + string(os.PathSeparator) + strings.TrimPrefix(p, prefix)
	}
	return p
}

func (kind configPageKind) title() string {
	return configPageFrame{kind: kind}.title()
}

func (f configPageFrame) title() string {
	switch f.kind {
	case configPageRoot:
		return "Settings"
	case configPageGeneral:
		return "General"
	case configPageActivityIcons:
		return "Icons"
	case configPageExtraPaths:
		return "PATH"
	case configPageTools:
		return "Tools"
	case configPageTrustedFolders:
		return "Trusted Folders"
	case configPageAddModel:
		if f.providerID != "" {
			return "Add Model (" + f.providerID + ")"
		}
		return "Add Model"
	case configPageModelDetail:
		return fallback(f.modelID, "Model")
	case configPageMode:
		return "Mode"
	case configPageEffort:
		return "Effort"
	case configPageDisplay:
		return "Display"
	case configPageThinking:
		return "Thinking"
	case configPageEndpoints:
		return "Providers"
	case configPageNewProvider:
		return "New Provider"
	case configPageProviderDetail:
		return fallback(f.providerID, "Provider")
	case configPageProviderHeaders:
		return fallback(f.providerID, "Provider") + " Headers"
	case configPageSafety:
		return "Safety"
	case configPageHooks:
		return "Hooks"
	case configPageMCP:
		return "MCP"
	case configPageMCPEnv:
		return fallback(f.mcpID, "MCP") + " Env"
	case configPageMCPHeaders:
		return fallback(f.mcpID, "MCP") + " Headers"
	case configPageSkills:
		return "Skills"
	case configPageTheme:
		return "Theme"
	case configPageThemeOverrides:
		return "Colors"
	case configPageThemeAutoDark:
		return "Auto Dark"
	case configPageThemeAutoLight:
		return "Auto Light"
	case configPageSessions:
		return "Sessions"
	default:
		return "Settings"
	}
}

func (c *settingsController) configBreadcrumb(v *configPaneView) string {
	a := c.a
	sep := " › "
	if a.ascii {
		sep = " > "
	}
	if v.globalSearch {
		return "Settings" + sep + "Global Search"
	}
	parts := make([]string, 0, len(v.stack))
	for _, f := range v.stack {
		parts = append(parts, f.title())
	}
	return strings.Join(parts, sep)
}

// buildConfigItems dispatches to the declarative registry, shared pickers,
// collection pages, or hooks page for the active navigation frame.
func (c *settingsController) buildConfigItems(v *configPaneView, paneID int) []configItem {
	a := c.a
	cur := v.current()
	ag := a.modalCtrl.activeAgent()

	switch cur.kind {
	case configPageRoot:
		return c.buildRootConfigItems(v, ag)
	case configPageGeneral:
		return c.buildGeneralConfigItems(v)
	case configPageActivityIcons:
		return c.buildActivityIconsConfigItems()
	case configPageExtraPaths:
		return c.buildExtraPathsConfigItems(v)
	case configPageTools:
		return c.buildToolsConfigItems(v)
	case configPageTrustedFolders:
		return c.buildTrustedFoldersConfigItems(v)
	case configPageDisplay:
		return c.buildDisplayConfigItems(v)
	case configPageMode:
		choices, _ := c.buildModeChoices(ag, true)
		return choicesToConfigItems(choices, "Mode")
	case configPageEffort:
		choices, _ := c.buildEffortChoices(ag)
		return choicesToConfigItems(choices, "Effort")
	case configPageThinking:
		choices, _ := c.buildThinkingDisplayChoices(ag)
		return choicesToConfigItems(choices, "Display")
	case configPageAddModel:
		return c.buildAddModelConfigItems(v, paneID, cur.providerID, ag)
	case configPageModelDetail:
		return c.buildModelDetailConfigItems(v, cur.providerID, cur.modelID, ag)
	case configPageEndpoints:
		return c.buildEndpointsConfigItems(v)
	case configPageNewProvider:
		return c.buildNewProviderConfigItems(v)
	case configPageProviderDetail:
		return c.buildProviderDetailConfigItems(v, cur.providerID)
	case configPageProviderHeaders:
		return c.buildProviderHeadersConfigItems(v, cur.providerID)
	case configPageSafety:
		return c.buildSafetyConfigItems(v)
	case configPageHooks:
		return c.buildHooksConfigItems(v)
	case configPageMCP:
		return c.buildMCPConfigItems(v)
	case configPageMCPEnv:
		return c.buildMCPEnvConfigItems(v, cur.mcpID)
	case configPageMCPHeaders:
		return c.buildMCPHeadersConfigItems(v, cur.mcpID)
	case configPageSkills:
		return c.buildSkillsConfigItems(v)
	case configPageTheme:
		return c.buildThemeConfigItems(v)
	case configPageThemeOverrides:
		return c.buildThemeOverridesConfigItems(v)
	case configPageThemeAutoDark:
		return c.buildThemeAutoPairConfigItems(v, false)
	case configPageThemeAutoLight:
		return c.buildThemeAutoPairConfigItems(v, true)
	case configPageSessions:
		if v.sessionsLoading && !v.sessionsDone {
			return []configItem{{label: spinnerGlyph(a.animFrame, a.ascii) + " Loading saved sessions" + a.ellipsis(), detail: "Reading workspace session history"}}
		}
		if v.sessionsErr != "" {
			return []configItem{{label: "Failed to list sessions", detail: v.sessionsErr, badge: "Error", badgeStyle: "warning"}}
		}
		if len(v.sessions) == 0 {
			return []configItem{{label: "No saved sessions in this workspace", detail: "Start a chat to save history", badge: "Empty", badgeStyle: "muted"}}
		}
		return choicesToConfigItems(c.buildSessionChoices(ag, v.sessions), "Sessions")
	}
	return nil
}

func choicesToConfigItems(choices []pickerChoice, category string) []configItem {
	items := make([]configItem, 0, len(choices))
	for _, c := range choices {
		items = append(items, c.toConfigItem(category))
	}
	return items
}

func (c *settingsController) fetchConfigPaneModels(paneID int, targetProvider string) {
	v := c.configView(paneID)
	v.remoteSeq++
	seq := v.remoteSeq
	v.remotePID = targetProvider
	v.remoteLoading = true
	c.fetchProviderModelsAsync(targetProvider, func(pid string, remote []contract.RemoteModel, err error) {
		if v.remoteSeq != seq {
			return
		}
		v.remoteLoading = false
		if err != nil || len(remote) == 0 {
			return
		}
		v.remotePID = pid
		v.remoteModels = remote
	})
}

func filterConfigItems(items []configItem, q string, modifiedOnly bool, prefixCategory bool) []configItem {
	q = strings.ToLower(strings.TrimSpace(q))
	tokens := strings.Fields(q)
	out := make([]configItem, 0, len(items))
	for _, it := range items {
		if modifiedOnly && !it.modified && it.sourceTag == "" {
			continue
		}
		if len(tokens) > 0 && it.id != "addModel.save" {
			hay := strings.ToLower(it.category + " " + it.id + " " + it.label + " " + it.detail + " " + it.badge + " " + it.keywords)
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
		if prefixCategory && it.category != "" && !strings.HasPrefix(it.label, "[") {
			it.label = "[" + it.category + "] " + it.label
		}
		out = append(out, it)
	}
	return out
}

func (c *settingsController) visibleConfigItems(v *configPaneView, paneID int) []configItem {
	cur := v.current()
	useGlobal := v.globalSearch || (cur.kind == configPageRoot && strings.TrimSpace(cur.filter) != "") || (cur.kind == configPageRoot && v.modifiedOnly)
	if useGlobal {
		all := c.cachedSearchableSettings(v, paneID)
		return filterConfigItems(all, cur.filter, v.modifiedOnly, true)
	}
	all := c.buildConfigItems(v, paneID)
	return filterConfigItems(all, cur.filter, v.modifiedOnly, false)
}

func (c *settingsController) drawConfigPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := c.a
	if p == nil {
		return
	}
	paneID := a.paneDesc(p).ID
	v := c.configView(paneID)
	cur := v.current()

	title := "⚙ Settings"
	if a.ascii {
		title = "* Settings"
	}
	canClose := paneQueryPort(a).CanClosePane(paneID)
	badge := "Esc close"
	if v.edit != nil || cur.filtering || cur.filter != "" || v.globalSearch || v.modifiedOnly || len(v.stack) > 1 {
		badge = "Esc back"
	} else if !canClose {
		badge = ""
	}
	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, true, paneID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	// 1. Breadcrumb + Back button + [Modified: N] toggle pill
	hdrR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(hdrR, a.styles.Surface)
	hx := inner.X + 1
	if len(v.stack) > 1 || v.globalSearch {
		backLbl := " ← Back "
		if a.ascii {
			backLbl = " <- Back "
		}
		bw := a.drawPill(hx, inner.Y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: inner.Y, W: bw, H: 1}, func() {
			a.focusPane(paneID)
			a.SyncFocusWithActivePane()
			if v.globalSearch {
				v.globalSearch = false
				cur.filter = ""
				cur.filtering = false
				return
			}
			c.popConfigPage(v)
		})
		hx += bw + 1
	}

	// Reuse cached Modified:N count and searchable items so routine navigation,
	// theme live preview, and spinner ticks never rebuild all 14 categories or
	// run disk stats on every frame.
	useGlobal := v.globalSearch || (cur.kind == configPageRoot && strings.TrimSpace(cur.filter) != "") || (cur.kind == configPageRoot && v.modifiedOnly)
	var allSearchable []configItem
	var modCount int
	if useGlobal {
		allSearchable = c.cachedSearchableSettings(v, paneID)
		modCount = c.cachedModifiedCount(v, paneID)
	} else {
		modCount = c.cachedModifiedCount(v, paneID)
	}
	modLbl := fmt.Sprintf(" Modified:%d ", modCount)
	modW := displayWidth(modLbl)
	modSt := a.styles.Surface.Foreground(a.palette.Muted)
	if v.modifiedOnly {
		modSt = a.styles.AccentPill
	}
	rightEdge := inner.X + inner.W - 1
	if rightEdge-modW > hx+6 {
		mx := rightEdge - modW
		a.drawPill(mx, inner.Y, modLbl, modSt)
		a.registerClick(core.Rect{X: mx, Y: inner.Y, W: modW, H: 1}, func() {
			a.focusPane(paneID)
			a.SyncFocusWithActivePane()
			v.modifiedOnly = !v.modifiedOnly
			cur.selected = 0
			cur.scroll = 0
		})
		rightEdge = mx - 1
	}
	crumb := c.configBreadcrumb(v)
	availHdr := max(0, rightEdge-hx)
	a.put(hx, inner.Y, availHdr, fitLabel(crumb, availHdr), a.styles.Surface.Bold(true))

	y := inner.Y + 1
	bottomLimit := inner.Y + inner.H - 1

	// Non-destructive config watch/validation error banner
	if c.configWatchErr != "" && y < bottomLimit-2 {
		errR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		errSt := a.styles.Raised.Foreground(a.palette.Danger).Bold(true)
		a.fill(errR, errSt)
		a.put(errR.X+1, errR.Y, max(0, errR.W-2), fitLabel("! Config error (active last-good): "+c.configWatchErr, max(0, errR.W-2)), errSt)
		y++
	}

	// Reserve inline editor card at bottom when active (5 rows if validation error shown, else 4)
	editH := 0
	if v.edit != nil && bottomLimit-y >= 5 {
		editH = 4
		if v.edit.errMsg != "" && bottomLimit-y >= 6 {
			editH = 5
		}
	}

	var visible []configItem
	var rawPageCount int
	if useGlobal {
		visible = filterConfigItems(allSearchable, cur.filter, v.modifiedOnly, true)
		rawPageCount = len(visible)
	} else {
		pageItems := c.buildConfigItems(v, paneID)
		rawPageCount = len(pageItems)
		visible = filterConfigItems(pageItems, cur.filter, v.modifiedOnly, false)
	}
	availRowsNoSearch := max(1, bottomLimit-editH-y)
	autoSearch := isThemeConfigPage(cur.kind) || ((cur.kind == configPageProviderDetail || cur.kind == configPageAddModel) && rawPageCount > availRowsNoSearch)

	// Search / filter bar (supports global cross-category search from Root or Ctrl+F anywhere)
	if (cur.filtering || cur.filter != "" || v.globalSearch || autoSearch) && y < bottomLimit-editH-1 {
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
		ph := "Filter settings… (/ to search)"
		if isThemeConfigPage(cur.kind) {
			ph = "Search all themes… (/ to search)"
		}
		if v.globalSearch || cur.kind == configPageRoot {
			ph = "Search all settings across categories… (/ or Ctrl+F)"
		} else if cur.kind == configPageProviderDetail || cur.kind == configPageAddModel {
			ph = "Search models… (/ to search)"
		}
		if cur.filtering {
			if cur.kind == configPageProviderDetail || cur.kind == configPageAddModel {
				ph = "Search models…"
			} else if v.globalSearch || cur.kind == configPageRoot {
				ph = "Global search…"
			} else {
				ph = "Filter…"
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
			a.focusPane(paneID)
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
		emptyMsg := "No matching settings"
		if v.modifiedOnly {
			emptyMsg = "No modified settings (press m to show all)"
		}
		a.put(inner.X+2, y, max(0, contentW-3), emptyMsg, a.styles.Muted)
	} else {
		rows := visible[cur.scroll:min(len(visible), cur.scroll+listH)]
		a.drawSettingsTable(v, rows, cur.selected-cur.scroll)
		for row, it := range rows {
			idx := cur.scroll + row
			rowY := y + row
			clickIdx := idx
			clickAction := it.action
			a.registerClick(core.Rect{X: inner.X, Y: rowY, W: contentW, H: 1}, func() {
				a.focusPane(paneID)
				a.SyncFocusWithActivePane()
				cur.selected = clickIdx
				if clickAction != nil {
					clickAction()
				}
			})
		}
	}

	if hasSB {
		a.drawScrollbar(inner.X+inner.W-1, y, listH, len(visible), cur.scroll, listH)
	}

	// 3. Upgraded inline editor card (cursor movement + horizontal scroll + validation error bar)
	if editH > 0 && v.edit != nil {
		eR := core.Rect{X: inner.X, Y: listBottom, W: inner.W, H: editH}
		a.fill(eR, a.styles.Surface)
		a.put(eR.X+1, eR.Y, max(0, eR.W-2), fitLabel("✎ "+v.edit.title, max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Accent).Bold(true))

		inR := core.Rect{X: eR.X + 1, Y: eR.Y + 1, W: max(4, eR.W-2), H: 1}
		a.fill(inR, a.styles.Raised)
		fieldW := max(1, inR.W-2)

		v.edit.input.SyncFrom(v.edit.value)
		cx := v.edit.input.Render(
			a,
			inR.X+1, inR.Y, fieldW,
			a.styles.Raised.Foreground(a.palette.FG),
			a.styles.Raised.Foreground(a.palette.Muted),
			v.edit.placeholder,
			v.edit.secret,
		)
		if focused && a.screen != nil && a.modal == nil {
			a.screen.ShowCursor(cx, inR.Y)
		}

		nextY := eR.Y + 2
		if v.edit.errMsg != "" && editH >= 5 {
			a.put(eR.X+1, nextY, max(0, eR.W-2), fitLabel("! "+v.edit.errMsg, max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Danger).Bold(true))
			nextY++
		}
		a.put(eR.X+1, nextY, max(0, eR.W-2), fitLabel("Enter save · ←/→/Home/End move · Ctrl+U clear · Esc cancel", max(0, eR.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
	}

	// 4. Footer hint bar
	hintY := inner.Y + inner.H - 1
	a.fill(core.Rect{X: inner.X, Y: hintY, W: inner.W, H: 1}, a.styles.Surface)
	hint := "↑/↓ nav · Enter edit · r reset · m modified · / search · Ctrl+F global · Esc back"
	if v.edit != nil {
		hint = "Editing value · Enter save · Esc cancel"
	} else if cur.filtering {
		hint = "Type to filter · Enter done · Esc clear"
	} else if len(v.stack) == 1 && !v.globalSearch {
		hint = "↑/↓ nav · Enter open · / global search · m modified · Esc close"
	} else if cur.kind == configPageAddModel {
		hint = "↑/↓ nav · Enter select · Save Selected to add · f fetch /models · / filter · Esc done"

	}
	a.put(inner.X+1, hintY, max(0, inner.W-2), fitLabel(hint, max(0, inner.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
}
