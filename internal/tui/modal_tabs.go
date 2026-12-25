package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func (c *modalController) openWorkspaceTabsModal() {
	c.openWorkspaceTabsPicker(nil)
}

func (c *modalController) openWorkspaceTabsDropdown(anchor core.Rect) {
	c.openWorkspaceTabsPicker(&anchor)
}

func (ctrl *modalController) openWorkspaceTabsPicker(anchor *core.Rect) {
	a := ctrl.a
	wsID, tabs := a.currentWorkspaceTabs()
	items := make([]ModalItem, 0, len(tabs))
	selected := 0
	for i, tab := range tabs {
		tabID := tab.ID
		label := tab.Label()
		badge := ""
		if tab.Active {
			selected = i
			label = "* " + label
			badge = "active"
		}
		detail := ""
		if tab.Hidden > 0 {
			detail = fmt.Sprintf("%d hidden", tab.Hidden)
		}
		items = append(items, ModalItem{
			Label:  label,
			Detail: detail,
			Badge:  badge,
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
			},
		})
	}
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	title := "Switch Tab"
	if anchorCopy != nil {
		title = "Tabs"
	}
	ctrl.openModal(&Modal{
		Title:       title,
		Placeholder: "Filter tabs…",
		Hint:        "Click or Enter to switch · Alt+, / Alt+. cycle · Esc cancels",
		Filterable:  true,
		Dropdown:    anchorCopy != nil,
		Anchor:      anchorCopy,
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (c *modalController) openRenameTabModal() {
	a := c.a
	vs := a.currentView()
	c.openRenameTabModalFor(vs.WSID, vs.TabID)
}

func (c *modalController) openRenameTabModalFor(wsID, tabID int) {
	a := c.a
	current := ""
	_, tabs := a.workspaceQueryPort().WorkspaceTabsFor(wsID, tabID)
	for _, t := range tabs {
		if t.ID == tabID || (tabID == 0 && t.Active) {
			if t.CustomTitle {
				current = t.RawTitle
			} else {
				current = t.Title
			}
			if tabID == 0 {
				tabID = t.ID
			}
			break
		}
	}
	m := &Modal{
		Title:       "Rename Tab",
		Input:       current,
		Placeholder: "Tab name (empty = auto)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(title string) {
			a.wsOpsPort().RenameWorkspaceTabIn(wsID, tabID, title)
		},
	}
	m.textInput.SetValueSelected(current)
	c.openModal(m)
}

// openRenamePaneModal renames a pane; an empty name restores its automatic title.
func (c *modalController) openRenamePaneModal(paneID int) {
	a := c.a
	if paneID <= 0 {
		return
	}
	current := a.workspaceQueryPort().PaneCustomTitle(paneID)
	if current == "" {
		current = a.workspaceQueryPort().PaneDisplayTitle(paneID)
	}
	m := &Modal{
		Title:       "Rename Pane",
		Input:       current,
		Placeholder: "Pane name (empty = auto)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(title string) {
			if a.wsOpsPort().RenamePane(paneID, title) {
				if strings.TrimSpace(title) == "" {
					a.Toast("Restored auto pane title")
				} else {
					a.Toast("Renamed pane to " + strings.TrimSpace(title))
				}
			}
		},
	}
	m.textInput.SetValueSelected(current)
	c.openModal(m)
}

// openRenameWorkspaceModal renames a workspace; an empty name restores the auto name.
func (c *modalController) openRenameWorkspaceModal(wsID int) {
	a := c.a
	current := ""
	if desc, ok := a.workspaceDescByID(wsID); ok {
		current = desc.Title
	}
	m := &Modal{
		Title:       "Rename Workspace",
		Input:       current,
		Placeholder: "Workspace name (empty = branch / folder name)…",
		Hint:        "Enter saves · ←/→ edit existing · Esc cancels",
		OnSubmit: func(name string) {
			a.wsOpsPort().RenameWorkspace(wsID, name)
		},
	}
	m.textInput.SetValueSelected(current)
	c.openModal(m)
}

func (c *modalController) openTabContextMenu(anchor core.Rect, wsID, tabID int) {
	a := c.a
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Tab…",
			Detail: "Edit custom title for this tab",
			Action: func() { c.openRenameTabModalFor(wsID, tabID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				c.openNewTabPickerModal()
			},
		},
	}
	if a.workspaceQueryPort().CanCloseWorkspaceTab(wsID, tabID) {
		items = append(items, ModalItem{
			Label: "Close Tab", warning: true,
			Detail: "Close this tab (prompts only if running)",
			Action: func() { a.closeWorkspaceTab(wsID, tabID) },
		})
	}
	c.openModal(&Modal{
		Title:       "Tab Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (c *modalController) openWorkspaceContextMenu(anchor core.Rect, wsID int) {
	a := c.a
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Workspace…",
			Detail: "Edit custom name for this workspace",
			Action: func() { c.openRenameWorkspaceModal(wsID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				c.openNewTabPickerModal()
			},
		},
		{
			Label: "Close Workspace", warning: true,
			Detail: "Close this workspace and its tabs",
			Action: func() { a.closeWorkspace(wsID) },
		},
	}
	c.openModal(&Modal{
		Title:       "Workspace Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (c *modalController) openPaneContextMenu(anchor core.Rect, wsID, tabID, paneID int, hidden bool) {
	a := c.a
	anchorCopy := anchor
	var items []ModalItem
	if hidden {
		items = append(items, ModalItem{
			Label:  "Restore Pane",
			Detail: "Bring this hidden pane back into layout",
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
				a.restorePane(paneID)
				a.SyncFocusWithActivePane()
			},
		})
	} else {
		items = append(items, ModalItem{
			Label:  "Focus Pane",
			Detail: "Switch focus to this pane",
			Action: func() {
				a.switchWorkspaceTab(wsID, tabID)
				a.focusPane(paneID)
				a.SyncFocusWithActivePane()
			},
		})
		if a.workspaceQueryPort().CanHidePane(paneID) {
			items = append(items, ModalItem{
				Label:  "Hide Pane",
				Detail: "Keep running out of view (Menu / Ctrl+K restores)",
				Action: func() {
					if err := a.layoutPort().HidePane(paneID); err != nil {
						a.Toast(err.Error())
					}
					a.reconcileThemePreview()
					a.SyncFocusWithActivePane()
				},
			})
		}
	}
	items = append(items, ModalItem{
		Label:  "Rename Pane…",
		Detail: "Set or clear a custom title for this pane",
		Action: func() { c.openRenamePaneModal(paneID) },
	})
	if a.workspaceQueryPort().CanClosePane(paneID) {
		items = append(items, ModalItem{
			Label: "Close Pane", warning: true,
			Detail: "Close this pane (prompts only if running)",
			Action: func() { a.closePane(paneID) },
		})
	}
	c.openModal(&Modal{
		Title:       "Pane Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (c *modalController) openJumpPaneModal() {
	a := c.a
	if a.workspaceQueryPort() == nil {
		return
	}
	statuses := a.workspaceQueryPort().WorkspaceStatuses()
	var items []ModalItem
	for _, ws := range statuses {
		for _, tab := range ws.Tabs {
			for _, ps := range tab.Panes {
				ref := ps.Ref
				if ref == "" {
					ref = core.PaneRef(ws.WorkspaceID, tab.ID, ps.ID)
				}
				name := ps.Title
				if !ps.CustomTitle && ps.AgentName != "" {
					name = ps.AgentName
				}
				state := ps.State
				if ps.Hidden {
					state = "hidden"
				}
				detail := fmt.Sprintf("%s · %s", ws.Title, tab.Label())
				if state != "" {
					detail += " · " + state
				}
				wsID, tabID, paneID, hidden := ws.WorkspaceID, tab.ID, ps.ID, ps.Hidden
				items = append(items, ModalItem{
					Label:  name,
					Detail: detail,
					Badge:  ref,
					Action: func() {
						a.switchWorkspaceTab(wsID, tabID)
						if hidden {
							a.restorePane(paneID)
						} else {
							a.focusPane(paneID)
						}
						a.SyncFocusWithActivePane()
					},
				})
			}
		}
	}
	if len(items) == 0 {
		a.Toast("No panes available")
		return
	}
	c.openModal(&Modal{
		Title:       "Jump to Pane",
		Placeholder: "Type pane ref (e.g. w1:t1:p2) or name…",
		Filterable:  true,
		Items:       items,
	})
}

func (c *modalController) openHiddenPanesModal() {
	a := c.a
	hidden := a.hiddenPanes()
	if len(hidden) == 0 {
		a.Toast("No hidden panes in this tab")
		return
	}
	items := make([]ModalItem, 0, len(hidden))
	for i := len(hidden) - 1; i >= 0; i-- {
		h := hidden[i]
		pRef := a.workspaceQueryPort().PaneRefByID(h.PaneID)
		if pRef == "" {
			pRef = fmt.Sprintf("p%d", h.PaneID)
		}
		items = append(items, ModalItem{
			Label:  paneKindLabel(h.Kind),
			Detail: fmt.Sprintf("%s · kept alive", pRef),
			Action: func() {
				a.restorePane(h.PaneID)
				a.SyncFocusWithActivePane()
			},
		})
	}
	c.openModal(&Modal{
		Title:       "Restore Hidden Pane",
		Placeholder: "Filter…",
		Hint:        "Enter restores to its previous slot · Esc cancels",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

// openConfirmModal asks before a destructive action. Extra items offer alternative actions.
func (c *modalController) openConfirmModal(title, detail, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Detail: detail, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	c.openModal(&Modal{
		Title:       title,
		Placeholder: detail,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		mouseSelect: true,
	})
}

// openConfirmDetailsModal asks before a destructive action while showing a
// multi-line breakdown of the affected files/items above the confirm buttons.
func (c *modalController) openConfirmDetailsModal(title string, bodyLines []string, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	c.openModal(&Modal{
		Title:       title,
		BodyLines:   bodyLines,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

// openInfoModal displays a multi-line operation summary or diagnostic report
// that can be dismissed with Enter, Esc, y, or n.
func (c *modalController) openInfoModal(title string, bodyLines []string) {
	c.openModal(&Modal{
		Title:     title,
		BodyLines: bodyLines,
		Hint:      "Enter / Esc close",
		Items: []ModalItem{
			{Label: "OK", Badge: "Enter", Action: func() {}},
		},
		Confirm:     true,
		NoBack:      true,
		mouseSelect: true,
	})
}

func paneKindLabel(kind core.PaneKind) string {
	switch kind {
	case core.PaneAgent:
		return config.NativeAgentID
	case core.PaneTerminal:
		return "Terminal"
	case core.PaneDiff:
		return "Diff Review"
	case core.PaneFiles:
		return "Files"
	case core.PaneConfig:
		return "Settings"
	case core.PaneInbox:
		return "Inbox"
	}
	return string(kind)
}

func (c *modalController) openQuickOpenModal() {
	a := c.a
	ws := a.currentWorkspace()
	fc := workspaceFilesPort(ws)
	if ws == nil || fc == nil {
		return
	}
	files := fc.AllFiles()
	wsRoot := workspaceRootOf(a, ws)
	items := make([]ModalItem, 0, len(files))
	for _, rel := range files {
		r := rel
		boost := a.fileMRUBoost(wsRoot, r)
		badge := ""
		if boost > 0 {
			badge = "recent"
		}
		items = append(items, ModalItem{
			Label:    r,
			Badge:    badge,
			MRUBoost: boost,
			Action: func() {
				a.recordMRUFile(wsRoot, r)
				fp := a.focusKind(core.PaneFiles)
				if fp == nil {
					return
				}
				fc := paneFilesCtrl(ws, fp)
				fpID := a.paneDesc(fp).ID
				fv := a.filesView(fpID)
				a.focus = FocusFiles
				a.filesCtrl.openFileAsync(fc, fpID, r, func() {
					fv.focusTree = false
					fv.codeLine = 0
					fv.codeScroll = 0
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			},
		})
	}
	c.openModal(&Modal{
		Title:       "Quick Open File (Read-Only)",
		Placeholder: "Fuzzy filter workspace files" + a.ellipsis(),
		Hint:        "Click or Enter opens file in Read-Only preview" + a.dotSep() + "Esc cancels",
		Filterable:  true,
		IsFilePath:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (c *modalController) paneTypePickerItems(onPick func(core.PaneKind), onLaunch func(launchTool), hooked []launchTool) []ModalItem {
	choices := []struct {
		label string
		kind  core.PaneKind
	}{
		{"Terminal", core.PaneTerminal},
		{"Files", core.PaneFiles},
		{"Diff", core.PaneDiff},
		{"Settings", core.PaneConfig},
		{"Inbox", core.PaneInbox},
		{"Group", core.PaneGroup},
		{config.NativeAgentID, core.PaneAgent},
	}
	items := make([]ModalItem, 0, len(choices)+len(hooked))
	for _, ch := range choices {
		kind := ch.kind
		items = append(items, ModalItem{
			Label: ch.label,
			Action: func() {
				onPick(kind)
			},
		})
	}
	for _, tool := range hooked {
		t := tool
		items = append(items, ModalItem{Label: t.label, Action: func() { onLaunch(t) }})
	}
	return items
}

const hookedLaunchToolsCacheTTL = 5 * time.Second

func (c *modalController) invalidateHookedToolsCache() {
	// Also invalidate in-flight probes, including hook changes that leave
	// cfgRevision unchanged. Never offer a stale launch path while refreshing.
	c.hookedProbe++
	c.launchProbe++
	c.launchChecked = false
	c.launchTools = nil
	c.hookedTools = nil
	c.hookedChecked = false
}

func (c *modalController) setHookedLaunchTools(root string, hooked []launchTool) {
	a := c.a
	c.hookedRoot = root
	c.hookedTools = hooked
	c.hookedCfgRev = a.cfgRevision
	c.hookedAt = time.Now()
	c.hookedChecked = true
}

func (c *modalController) hookedLaunchToolsFresh(root string) ([]launchTool, bool) {
	a := c.a
	if a.settingsCtrl.harnessDetectFn != nil {
		return nil, false
	}
	if c.hookedChecked && c.hookedRoot == root && c.hookedCfgRev == a.cfgRevision && time.Since(c.hookedAt) < hookedLaunchToolsCacheTTL {
		return c.hookedTools, true
	}
	return nil, false
}

func (c *modalController) openPaneTypePicker(m *Modal, onPick func(core.PaneKind), onLaunch func(launchTool)) {
	a := c.a
	root := a.activeWorkspaceRoot()
	if cached, fresh := c.hookedLaunchToolsFresh(root); fresh {
		m.Items = c.paneTypePickerItems(onPick, onLaunch, cached)
		c.openModal(m)
		return
	}
	c.hookedProbe++
	probe, rev := c.hookedProbe, a.cfgRevision
	extra := append([]string(nil), a.cfg.ExtraPaths...)
	resolver := a.toolResolver()
	detect := a.settingsCtrl.harnessDetectFn
	if !a.loopRunning.Load() {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		c.setHookedLaunchTools(root, hooked)
		m.Items = c.paneTypePickerItems(onPick, onLaunch, hooked)
		c.openModal(m)
		return
	}
	var cached []launchTool
	if c.hookedRoot == root {
		cached = c.hookedTools
	}
	m.Items = c.paneTypePickerItems(onPick, onLaunch, cached)
	c.openModal(m)
	clientID := a.activeClientID
	a.spawnBG(func(ctx context.Context) {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			c.runForModalClient(clientID, func() {
				if probe != c.hookedProbe || rev != a.cfgRevision || a.activeWorkspaceRoot() != root {
					return
				}
				c.setHookedLaunchTools(root, hooked)
				if a.modal != m {
					return
				}
				var selLabel string
				if m.Selected >= 0 && m.Selected < len(m.Visible) {
					selLabel = m.Visible[m.Selected].Label
				}
				m.Items = c.paneTypePickerItems(onPick, onLaunch, hooked)
				m.refilter()
				if selLabel != "" {
					for i, it := range m.Visible {
						if it.Label == selLabel {
							m.Selected = i
							break
						}
					}
				}
			})
		})
	})
}

func (c *modalController) openNewTabPickerModal() {
	c.openNewTabPicker(nil)
}

func (c *modalController) openNewTabDropdown(anchor core.Rect) {
	c.openNewTabPicker(&anchor)
}
