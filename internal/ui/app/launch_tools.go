package app

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

const hookedLaunchToolsCacheTTL = 5 * time.Second

type launchToolItem struct {
	ID     string
	Label  string
	Path   string
	Hooked bool
	Scope  string
}

type launchToolsState struct {
	root       string
	checked    bool
	loading    bool
	at         time.Time
	seq        uint64
	items      []launchToolItem
	menuKind   string // "newtab" | "split" | ""
	menuUID    string
	menuDir    string
	recentWS   []int
	refreshing bool
}

type launchToolsLoadedMsg struct {
	root  string
	seq   uint64
	items []launchToolItem
	err   error
}

type newTabChoice struct {
	Kind  string
	Agent string
	Title string
}

func (m *WorkbenchModel) activeWorkspaceRoot() string {
	if ws := m.store.ActiveWorkspace(); ws != nil && strings.TrimSpace(ws.Root) != "" {
		return strings.TrimSpace(ws.Root)
	}
	if len(m.store.Snapshot.Workspaces) > 0 {
		return strings.TrimSpace(m.store.Snapshot.Workspaces[0].Root)
	}
	return ""
}

func (m *WorkbenchModel) invalidateLaunchToolsCache() {
	lt := &m.ops.launchTools
	lt.seq++
	lt.checked = false
	lt.loading = false
	lt.refreshing = false
	lt.items = nil
}

func (m *WorkbenchModel) launchToolsFresh(root string) bool {
	lt := &m.ops.launchTools
	return lt.checked && lt.root == root && !lt.at.IsZero() && time.Since(lt.at) < hookedLaunchToolsCacheTTL
}

func (m *WorkbenchModel) hookedLaunchTools() []launchToolItem {
	lt := &m.ops.launchTools
	if lt.root != "" && m.activeWorkspaceRoot() != lt.root {
		return nil
	}
	out := make([]launchToolItem, 0, len(lt.items))
	for _, it := range lt.items {
		if it.Hooked && filepath.IsAbs(it.Path) {
			out = append(out, it)
		}
	}
	return out
}

func (m *WorkbenchModel) refreshLaunchToolsCmd() runtime.Cmd {
	adv, ok := m.opts.Client.Config.(appport.ConfigAdvancedPort)
	if !ok || adv == nil {
		return nil
	}
	root := m.activeWorkspaceRoot()
	if m.launchToolsFresh(root) {
		return nil
	}
	lt := &m.ops.launchTools
	if lt.loading && lt.root == root {
		return nil
	}
	lt.seq++
	seq := lt.seq
	lt.root = root
	lt.loading = true
	return func(ctx context.Context) runtime.Msg {
		eco, err := adv.InspectEcosystem(ctx)
		if err != nil {
			return launchToolsLoadedMsg{root: root, seq: seq, err: err}
		}
		items := mergeLaunchableHarnesses(eco.ExternalHarnesses)
		return launchToolsLoadedMsg{root: root, seq: seq, items: items}
	}
}

func mergeLaunchableHarnesses(list []appport.EcosystemExternalHarnessInfo) []launchToolItem {
	if len(list) == 0 {
		return nil
	}
	byID := make(map[string]launchToolItem, len(list))
	order := make([]string, 0, len(list))
	// ExternalHarnesses lists user scope before project scope. Preserve
	// user-scope hooked tools first matching config.LaunchableHarnesses, while
	// still allowing a valid project hook when user scope isn't hooked.
	for _, h := range list {
		if h.ID == "" {
			continue
		}
		label := strings.TrimSpace(h.Name)
		if label == "" {
			label = h.ID
		}
		item := launchToolItem{
			ID:     h.ID,
			Label:  label,
			Path:   strings.TrimSpace(h.BinaryPath),
			Hooked: h.Hooked && filepath.IsAbs(h.BinaryPath),
			Scope:  h.Scope,
		}
		prev, seen := byID[h.ID]
		if !seen {
			byID[h.ID] = item
			order = append(order, h.ID)
			continue
		}
		if (!prev.Hooked && item.Hooked) || (prev.Path == "" && item.Path != "") {
			byID[h.ID] = item
		}
	}
	out := make([]launchToolItem, 0, len(order))
	for _, id := range order {
		if it := byID[id]; it.Hooked {
			out = append(out, it)
		}
	}
	return out
}

func (m *WorkbenchModel) handleLaunchToolsLoaded(msg launchToolsLoadedMsg) {
	lt := &m.ops.launchTools
	if msg.seq != lt.seq || msg.root != m.activeWorkspaceRoot() {
		return
	}
	lt.loading = false
	if msg.err != nil {
		return
	}
	lt.root = msg.root
	lt.items = msg.items
	lt.checked = true
	lt.at = time.Now()
	if m.nowFn != nil {
		lt.at = m.nowFn()
	}

	m.rebuildNewTabPickerItems()
	if m.overlay == overlayMenu && m.contextMenu != nil {
		switch lt.menuKind {
		case "newtab":
			m.contextMenu.SetItems(m.newTabDropdownItems())
		case "split":
			m.contextMenu.SetItems(m.splitDropdownItems(lt.menuUID, lt.menuDir))
		}
	}
}

func (m *WorkbenchModel) rebuildNewTabPickerItems() {
	if m.newTabPicker == nil {
		return
	}
	items := []kit.PickerItem{
		{ID: "terminal", Title: "Terminal Tab", Category: "TERM", CategoryTone: kit.ToneSuccess, Detail: "Interactive shell pane", Keywords: "shell sh", Data: newTabChoice{Kind: "terminal"}},
		{ID: "agent", Title: "dodo", Category: "AGENT", CategoryTone: kit.ToneAccent, Detail: "Built-in AI coding agent pane", Keywords: "ai chat agent dodo", Data: newTabChoice{Kind: "agent"}},
		{ID: "files", Title: "Files Tab", Category: "FILES", CategoryTone: kit.ToneInfo, Detail: "Workspace file browser & preview", Keywords: "code tree", Data: newTabChoice{Kind: "files"}},
		{ID: "diff", Title: "Diff & Git Review Tab", Category: "DIFF", CategoryTone: kit.ToneWarning, Detail: "Pending reviews, Git changes & history", Keywords: "review git", Data: newTabChoice{Kind: "diff"}},
		{ID: "inbox", Title: "Inbox Tab", Category: "INBOX", CategoryTone: kit.ToneInfo, Detail: "Shared multi-agent inbox & notifications", Keywords: "messages handoff", Data: newTabChoice{Kind: "inbox"}},
		{ID: "group", Title: "Group Chat Tab", Category: "GROUP", CategoryTone: kit.ToneAccent, Detail: "Multi-agent @mention group room", Keywords: "room discuss", Data: newTabChoice{Kind: "group"}},
		{ID: "config", Title: "Settings Tab", Category: "CFG", CategoryTone: kit.ToneNeutral, Detail: "Workbench settings & configuration", Keywords: "config preferences theme hooks keybindings", Data: newTabChoice{Kind: "config"}},
	}
	for _, tool := range m.hookedLaunchTools() {
		items = append(items, kit.PickerItem{
			ID:           "agent:" + tool.ID,
			Title:        tool.Label,
			Category:     "CLI",
			CategoryTone: kit.ToneAccent,
			Detail:       tool.Path,
			Keywords:     tool.ID + " " + tool.Label + " cli external",
			Data:         newTabChoice{Kind: "terminal", Agent: tool.ID, Title: tool.Label},
		})
	}
	m.newTabPicker.SetItems(items)
}

func (m *WorkbenchModel) recordRecentWorkspace(wsID int) {
	if wsID <= 0 {
		return
	}
	lt := &m.ops.launchTools
	if len(lt.recentWS) > 0 && lt.recentWS[0] == wsID {
		return
	}
	next := make([]int, 0, 8)
	next = append(next, wsID)
	for _, prev := range lt.recentWS {
		if prev > 0 && prev != wsID && !slices.Contains(next, prev) {
			next = append(next, prev)
			if len(next) >= 8 {
				break
			}
		}
	}
	lt.recentWS = next
}

func (m *WorkbenchModel) recentWorkspaceChoices(excludeID int) []pane.WorkspaceChoice {
	lt := &m.ops.launchTools
	if len(lt.recentWS) == 0 {
		return nil
	}
	out := make([]pane.WorkspaceChoice, 0, 4)
	for _, id := range lt.recentWS {
		if id <= 0 || id == excludeID {
			continue
		}
		ws := m.workspaceByID(id)
		if ws == nil {
			continue
		}
		title := strings.TrimSpace(ws.Title)
		if title == "" {
			title = ws.Ref
		}
		if title == "" {
			title = fmt.Sprintf("w%d", ws.ID)
		}
		ref := ws.Ref
		if ref == "" {
			ref = fmt.Sprintf("w%d", ws.ID)
		}
		out = append(out, pane.WorkspaceChoice{ID: ws.ID, Ref: ref, Title: title})
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func (m *WorkbenchModel) handlePaneHostAction(act pane.HostAction) runtime.Cmd {
	switch act.Kind {
	case "new_tab":
		kind := strings.TrimSpace(act.Target)
		if kind == "" {
			kind = "terminal"
		}
		focus := true
		return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
			Workspace: m.activeWorkspaceRef(),
			Kind:      kind,
			Title:     act.Title,
			Focus:     &focus,
		})
	case "launch_cli":
		agentID := strings.TrimSpace(act.Target)
		if agentID == "" {
			return nil
		}
		focus := true
		return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
			Workspace: m.activeWorkspaceRef(),
			Kind:      "terminal",
			Agent:     agentID,
			Title:     act.Title,
			Focus:     &focus,
		})
	case "new_workspace":
		m.openNewWorkspaceForm(false)
		return nil
	case "switch_workspace":
		if ws := m.workspaceByID(act.WorkspaceID); ws != nil {
			return m.switchToWorkspace(*ws)
		}
		if strings.TrimSpace(act.Target) != "" {
			return store.SwitchWorkspaceCmd(m.opts.Client, strings.TrimSpace(act.Target))
		}
		return nil
	case "open_palette":
		m.openCommandPalette()
		return nil
	case "open_worktrees":
		return m.openWorktreesModal()
	case "open_tasks":
		return m.openTasksModal()
	case "open_settings":
		cmd := m.focusOrSplitKind("config")
		if act.Target != "" {
			sec := "section:" + strings.TrimSpace(act.Target)
			var cmds []runtime.Cmd
			if cmd != nil {
				cmds = append(cmds, cmd)
			}
			for _, p := range m.activeTabAllPanes() {
				if canonicalKind(p.Kind) == "config" {
					cmds = append(cmds, m.forwardToPaneUID(p.UID, pane.FocusActionMsg{PaneUID: p.UID, Action: sec}))
					break
				}
			}
			return runtime.Batch(cmds...)
		}
		return cmd
	case "open_group":
		return m.openGroupPaneWithID(strings.TrimSpace(act.Target))
	case "hide_pane":
		return m.hidePaneWithGroupSupport(act.Target)
	case "mru_file":
		m.recordMRUFile(act.Target)
		return nil
	}
	return nil
}
