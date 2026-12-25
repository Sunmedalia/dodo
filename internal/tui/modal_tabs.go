package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func (a *App) openWorkspaceTabsModal() {
	a.openWorkspaceTabsPicker(nil)
}

func (a *App) openWorkspaceTabsDropdown(anchor core.Rect) {
	a.openWorkspaceTabsPicker(&anchor)
}

func (a *App) openWorkspaceTabsPicker(anchor *core.Rect) {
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
	a.openModal(&Modal{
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

func (a *App) openRenameTabModal() {
	vs := a.currentView()
	a.openRenameTabModalFor(vs.WSID, vs.TabID)
}

func (a *App) openRenameTabModalFor(wsID, tabID int) {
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
	a.openModal(m)
}

// openRenamePaneModal renames a pane; an empty name restores its automatic title.
func (a *App) openRenamePaneModal(paneID int) {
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
	a.openModal(m)
}

// openRenameWorkspaceModal renames a workspace; an empty name restores the auto name.
func (a *App) openRenameWorkspaceModal(wsID int) {
	current := ""
	for _, ws := range a.workspaceQueryPort().Workspaces() {
		if ws.ID == wsID {
			current = ws.DisplayTitle()
			break
		}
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
	a.openModal(m)
}

func (a *App) openTabContextMenu(anchor core.Rect, wsID, tabID int) {
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Tab…",
			Detail: "Edit custom title for this tab",
			Action: func() { a.openRenameTabModalFor(wsID, tabID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				a.openNewTabPickerModal()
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
	a.openModal(&Modal{
		Title:       "Tab Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openWorkspaceContextMenu(anchor core.Rect, wsID int) {
	anchorCopy := anchor
	items := []ModalItem{
		{
			Label:  "Rename Workspace…",
			Detail: "Edit custom name for this workspace",
			Action: func() { a.openRenameWorkspaceModal(wsID) },
		},
		{
			Label:  "New Tab…",
			Detail: "Open a new tab in this workspace",
			Action: func() {
				a.switchWorkspaceByID(wsID)
				a.openNewTabPickerModal()
			},
		},
		{
			Label: "Close Workspace", warning: true,
			Detail: "Close this workspace and its tabs",
			Action: func() { a.closeWorkspace(wsID) },
		},
	}
	a.openModal(&Modal{
		Title:       "Workspace Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openPaneContextMenu(anchor core.Rect, wsID, tabID, paneID int, hidden bool) {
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
		Action: func() { a.openRenamePaneModal(paneID) },
	})
	if a.workspaceQueryPort().CanClosePane(paneID) {
		items = append(items, ModalItem{
			Label: "Close Pane", warning: true,
			Detail: "Close this pane (prompts only if running)",
			Action: func() { a.closePane(paneID) },
		})
	}
	a.openModal(&Modal{
		Title:       "Pane Actions",
		Dropdown:    true,
		Anchor:      &anchorCopy,
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openJumpPaneModal() {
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
	a.openModal(&Modal{
		Title:       "Jump to Pane",
		Placeholder: "Type pane ref (e.g. w1:t1:p2) or name…",
		Filterable:  true,
		Items:       items,
	})
}

func (a *App) openHiddenPanesModal() {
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
	a.openModal(&Modal{
		Title:       "Restore Hidden Pane",
		Placeholder: "Filter…",
		Hint:        "Enter restores to its previous slot · Esc cancels",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

// openConfirmModal asks before a destructive action. Extra items offer alternative actions.
func (a *App) openConfirmModal(title, detail, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Detail: detail, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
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
func (a *App) openConfirmDetailsModal(title string, bodyLines []string, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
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
func (a *App) openInfoModal(title string, bodyLines []string) {
	a.openModal(&Modal{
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

func (a *App) openQuickOpenModal() {
	ws := a.currentWorkspace()
	fc := workspaceFilesPort(ws)
	if ws == nil || fc == nil {
		return
	}
	files := fc.AllFiles()
	wsRoot := ws.Root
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
				fv := a.filesView(fp.ID)
				a.focus = FocusFiles
				a.openFileAsync(fc, fp.ID, r, func() {
					fv.focusTree = false
					fv.codeLine = 0
					fv.codeScroll = 0
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Quick Open File (Read-Only)",
		Placeholder: "Fuzzy filter workspace files" + a.ellipsis(),
		Hint:        "Click or Enter opens file in Read-Only preview" + a.dotSep() + "Esc cancels",
		Filterable:  true,
		IsFilePath:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) paneTypePickerItems(onPick func(core.PaneKind), onLaunch func(launchTool), hooked []launchTool) []ModalItem {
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

func (a *App) invalidateHookedToolsCache() {
	// Also invalidate in-flight probes, including hook changes that leave
	// cfgRevision unchanged. Never offer a stale launch path while refreshing.
	a.hookedProbe++
	a.launchProbe++
	a.launchChecked = false
	a.launchTools = nil
	a.hookedTools = nil
	a.hookedChecked = false
}

func (a *App) setHookedLaunchTools(root string, hooked []launchTool) {
	a.hookedRoot = root
	a.hookedTools = hooked
	a.hookedCfgRev = a.cfgRevision
	a.hookedAt = time.Now()
	a.hookedChecked = true
}

func (a *App) hookedLaunchToolsFresh(root string) ([]launchTool, bool) {
	if a.harnessDetectFn != nil {
		return nil, false
	}
	if a.hookedChecked && a.hookedRoot == root && a.hookedCfgRev == a.cfgRevision && time.Since(a.hookedAt) < hookedLaunchToolsCacheTTL {
		return a.hookedTools, true
	}
	return nil, false
}

func (a *App) openPaneTypePicker(m *Modal, onPick func(core.PaneKind), onLaunch func(launchTool)) {
	root := a.activeWorkspaceRoot()
	if cached, fresh := a.hookedLaunchToolsFresh(root); fresh {
		m.Items = a.paneTypePickerItems(onPick, onLaunch, cached)
		a.openModal(m)
		return
	}
	a.hookedProbe++
	probe, rev := a.hookedProbe, a.cfgRevision
	extra := append([]string(nil), a.cfg.ExtraPaths...)
	resolver := a.toolResolver()
	detect := a.harnessDetectFn
	if !a.loopRunning.Load() {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		a.setHookedLaunchTools(root, hooked)
		m.Items = a.paneTypePickerItems(onPick, onLaunch, hooked)
		a.openModal(m)
		return
	}
	var cached []launchTool
	if a.hookedRoot == root {
		cached = a.hookedTools
	}
	m.Items = a.paneTypePickerItems(onPick, onLaunch, cached)
	a.openModal(m)
	clientID := a.activeClientID
	a.spawnBG(func(ctx context.Context) {
		hooked := probeHookedLaunchTools(root, extra, resolver, detect)
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			a.runForModalClient(clientID, func() {
				if probe != a.hookedProbe || rev != a.cfgRevision || a.activeWorkspaceRoot() != root {
					return
				}
				a.setHookedLaunchTools(root, hooked)
				if a.modal != m {
					return
				}
				var selLabel string
				if m.Selected >= 0 && m.Selected < len(m.Visible) {
					selLabel = m.Visible[m.Selected].Label
				}
				m.Items = a.paneTypePickerItems(onPick, onLaunch, hooked)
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

func (a *App) openNewTabPickerModal() {
	a.openNewTabPicker(nil)
}

func (a *App) openNewTabDropdown(anchor core.Rect) {
	a.openNewTabPicker(&anchor)
}
