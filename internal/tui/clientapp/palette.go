package clientapp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/tui/fuzzy"
)

type paletteCommand struct {
	ID    string
	Label string
	Run   func(ctx context.Context)
}

func (a *App) paletteCommands() []paletteCommand {
	return []paletteCommand{
		{ID: "split-right-term", Label: "Split Pane Right (Terminal)", Run: func(ctx context.Context) { _, _ = a.SplitFocused(ctx, "right", "terminal") }},
		{ID: "split-down-term", Label: "Split Pane Down (Terminal)", Run: func(ctx context.Context) { _, _ = a.SplitFocused(ctx, "down", "terminal") }},
		{ID: "split-right-agent", Label: "Split Pane Right (Agent)", Run: func(ctx context.Context) { _, _ = a.SplitFocused(ctx, "right", "agent") }},
		{ID: "close-pane", Label: "Close Focused Pane", Run: func(ctx context.Context) { _ = a.CloseFocusedPane(ctx) }},
		{ID: "zoom-pane", Label: "Toggle Pane Zoom", Run: func(ctx context.Context) { _, _ = a.ZoomFocusedPane(ctx) }},
		{ID: "balance-layout", Label: "Balance Split Layout", Run: func(ctx context.Context) { _ = a.BalanceFocusedLayout(ctx) }},
		{ID: "resize-wider", Label: "Resize Focused Pane Wider (+5%)", Run: func(ctx context.Context) { _ = a.ResizeFocusedPane(ctx, "right", 0.05) }},
		{ID: "resize-narrower", Label: "Resize Focused Pane Narrower (-5%)", Run: func(ctx context.Context) { _ = a.ResizeFocusedPane(ctx, "left", 0.05) }},
		{ID: "hide-pane", Label: "Hide Focused Pane", Run: func(ctx context.Context) { _ = a.HideFocusedPane(ctx) }},
		{ID: "show-pane", Label: "Show Hidden Pane", Run: func(ctx context.Context) { _ = a.ShowFocusedPane(ctx) }},
		{ID: "rename-pane", Label: "Rename Focused Pane...", Run: func(context.Context) { a.openPrompt("rename_pane", "New Pane Title", promptBinding{}) }},
		{ID: "respawn-pane", Label: "Respawn Focused Pane", Run: func(ctx context.Context) { _ = a.RespawnFocusedPane(ctx) }},
		{ID: "layout-even-h", Label: "Layout Preset: Even Horizontal", Run: func(ctx context.Context) { _ = a.ApplyLayoutPreset(ctx, "even-h") }},
		{ID: "layout-even-v", Label: "Layout Preset: Even Vertical", Run: func(ctx context.Context) { _ = a.ApplyLayoutPreset(ctx, "even-v") }},
		{ID: "layout-main-v", Label: "Layout Preset: Main Left", Run: func(ctx context.Context) { _ = a.ApplyLayoutPreset(ctx, "main-left") }},
		{ID: "new-tab-term", Label: "New Tab (Terminal)", Run: func(ctx context.Context) { _, _ = a.NewTab(ctx, "terminal", "Term") }},
		{ID: "new-tab-agent", Label: "New Tab (Agent)", Run: func(ctx context.Context) { _, _ = a.NewTab(ctx, "agent", "Agent") }},
		{ID: "rename-tab", Label: "Rename Active Tab...", Run: func(context.Context) { a.openPrompt("rename_tab", "New Tab Title", promptBinding{}) }},
		{ID: "close-tab", Label: "Close Active Tab", Run: func(ctx context.Context) { _ = a.CloseActiveTab(ctx) }},
		{ID: "new-workspace", Label: "New Workspace...", Run: func(context.Context) { a.openPrompt("new_workspace", "New Workspace Title", promptBinding{}) }},
		{ID: "rename-workspace", Label: "Rename Focused Workspace...", Run: func(context.Context) { a.openPrompt("rename_workspace", "New Workspace Title", promptBinding{}) }},
		{ID: "kill-workspace", Label: "Kill Focused Workspace", Run: func(ctx context.Context) { _ = a.KillFocusedWorkspace(ctx) }},
		{ID: "view-workbench", Label: "View: Workbench (BSP Splits)", Run: func(context.Context) { a.SetView(ViewWorkbench) }},
		{ID: "view-agent", Label: "View: Agent", Run: func(context.Context) { a.SetView(ViewAgent) }},
		{ID: "view-review", Label: "View: Review Diff", Run: func(context.Context) { a.SetView(ViewReview) }},
		{ID: "view-tasks", Label: "View: Orchestration Tasks", Run: func(context.Context) { a.SetView(ViewTasks) }},
		{ID: "view-terminal", Label: "View: Terminal", Run: func(ctx context.Context) { a.SetView(ViewTerminal); _ = a.RefreshFocused(ctx) }},
		{ID: "view-inbox", Label: "View: Shared Inbox", Run: func(ctx context.Context) { a.SetView(ViewInbox); _ = a.RefreshInbox(ctx) }},
		{ID: "view-groups", Label: "View: Multi-Agent Groups", Run: func(ctx context.Context) { a.SetView(ViewGroups); _ = a.RefreshGroups(ctx) }},
		{ID: "view-files", Label: "View: Workspace Files & Search", Run: func(ctx context.Context) { a.SetView(ViewFiles); _ = a.RefreshFiles(ctx) }},
		{ID: "view-git", Label: "View: Git & Worktrees", Run: func(ctx context.Context) { a.SetView(ViewGit); _ = a.RefreshGit(ctx) }},
		{ID: "view-settings", Label: "View: Settings & Models", Run: func(ctx context.Context) { a.SetView(ViewSettings); _ = a.RefreshConfig(ctx) }},
		{ID: "files-search", Label: "Files: Search Workspace Content...", Run: func(context.Context) { a.SetView(ViewFiles); a.openPrompt("files_search", "Search Workspace Content", promptBinding{}) }},
		{ID: "git-commit", Label: "Git: Commit Staged Changes...", Run: func(context.Context) { a.openPrompt("git_commit", "Git Commit Message", promptBinding{}) }},
		{ID: "git-branch", Label: "Git: Create & Switch Branch...", Run: func(context.Context) { a.openPrompt("git_create_branch", "New Branch Name (creates & switches)", promptBinding{}) }},
		{ID: "git-worktree", Label: "Git: Create Worktree Workspace...", Run: func(context.Context) { a.openPrompt("git_create_worktree", "New Worktree Name", promptBinding{}) }},
		{ID: "config-reload", Label: "Settings: Reload Config from Disk", Run: func(ctx context.Context) { _, _ = a.ReloadServerConfig(ctx) }},
		{ID: "agent-mode", Label: "Agent: Cycle Mode (auto/plan/ask/bypass)", Run: func(ctx context.Context) { _ = a.CycleAgentMode(ctx) }},
		{ID: "agent-model", Label: "Agent: Switch Model (provider/model)...", Run: func(context.Context) {
			a.openPrompt("set_model", "Set Model (provider/model or model)", promptBinding{})
		}},
		{ID: "agent-sessions", Label: "Agent: List & Resume Saved Session...", Run: func(ctx context.Context) { a.openResumeSessionPrompt(ctx) }},
		{ID: "agent-rewinds", Label: "Agent: List & Rewind Checkpoint...", Run: func(ctx context.Context) { a.openRewindPointsPrompt(ctx) }},
		{ID: "agent-caps", Label: "Agent: Show Backend Capabilities", Run: func(ctx context.Context) { a.showAgentCapabilities(ctx) }},
		{ID: "agent-compact", Label: "Agent: Compact Conversation", Run: func(ctx context.Context) { _, _ = a.CompactFocused(ctx, "") }},
		{ID: "agent-rewind", Label: "Agent: Rewind Last Checkpoint", Run: func(ctx context.Context) { _, _ = a.RewindFocused(ctx, "") }},
		{ID: "agent-clear", Label: "Agent: Clear Conversation", Run: func(ctx context.Context) { _ = a.ClearFocusedAgent(ctx) }},
		{ID: "group-create", Label: "Group: Create New Group...", Run: func(context.Context) { a.openPrompt("create_group", "New Group Name", promptBinding{}) }},
		{ID: "group-post", Label: "Group: Post Message to Selected Group...", Run: func(context.Context) { a.openPrompt("post_group", "Message to Group", promptBinding{}) }},
		{ID: "search-pane", Label: "Search: Find in Active Pane (Ctrl+F / /)", Run: func(context.Context) { a.StartSearch() }},
		{ID: "copy-selection", Label: "Copy: Active Match / Turn / Hunk / Line (Alt+Y / y)", Run: func(context.Context) { _, _ = a.CopySelection() }},
		{ID: "theme-toggle", Label: "Theme: Toggle Dark / Light", Run: func(context.Context) { a.ToggleTheme() }},
		{ID: "diagnostics", Label: "Diagnostics Summary", Run: func(ctx context.Context) { a.OpenDiagnostics(ctx) }},
		{ID: "restore-report", Label: "Session Restore Report", Run: func(ctx context.Context) { a.OpenRestoreReport(ctx) }},
	}
}

func (a *App) filteredPaletteCommands(query string) []paletteCommand {
	all := a.paletteCommands()
	query = strings.TrimSpace(query)
	if query == "" {
		return all
	}
	type scored struct {
		cmd   paletteCommand
		score int
	}
	q := fuzzy.Prepare(query)
	var hits []scored
	for _, c := range all {
		res := q.Score(c.Label, false)
		if res.Matched {
			hits = append(hits, scored{cmd: c, score: res.Score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]paletteCommand, len(hits))
	for i := range hits {
		out[i] = hits[i].cmd
	}
	return out
}

func (a *App) HideFocusedPane(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if err := a.client.Layout.HidePane(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.switchFocusedPaneLocked("")
	a.setPersistentNoticeLocked("Hid pane")
	a.mu.Unlock()
	return a.Refresh(ctx)
}

func (a *App) ShowFocusedPane(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	tabID := a.view.FocusedTabID
	target := ""
	for _, p := range a.workspace.Panes {
		if p.Collapsed && p.WorkspaceID == wsID && (tabID == 0 || p.TabID == tabID) {
			target = p.UID
			break
		}
	}
	if target == "" {
		for _, p := range a.workspace.Panes {
			if p.Collapsed && p.WorkspaceID == wsID {
				target = p.UID
				break
			}
		}
	}
	if target == "" {
		for _, p := range a.workspace.Panes {
			if p.Collapsed {
				target = p.UID
				break
			}
		}
	}
	a.mu.RUnlock()
	if target == "" {
		a.setNotice("No hidden panes to show")
		return nil
	}
	if err := a.client.Layout.ShowPane(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Restored hidden pane")
	return a.Refresh(ctx)
}

func (a *App) RenameFocusedPane(ctx context.Context, title string) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if err := a.client.Layout.RenamePane(ctx, target, title); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Renamed pane")
	return a.Refresh(ctx)
}

func (a *App) RespawnFocusedPane(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if err := a.client.Layout.RespawnPane(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Respawned pane")
	return a.Refresh(ctx)
}

func (a *App) ApplyLayoutPreset(ctx context.Context, preset string) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	tabRef := ""
	if tab := a.activeTabLocked(); tab != nil {
		tabRef = tab.Ref
		if tabRef == "" && tab.ID > 0 {
			tabRef = fmt.Sprintf("t%d", tab.ID)
		}
	}
	a.mu.RUnlock()
	if err := a.client.Layout.ApplyLayoutPreset(ctx, wsRef, tabRef, preset); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Applied layout: " + preset)
	return a.Refresh(ctx)
}

func (a *App) RenameActiveTab(ctx context.Context, title string) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	tabRef := ""
	if tab := a.activeTabLocked(); tab != nil {
		tabRef = tab.Ref
		if tabRef == "" && tab.ID > 0 {
			tabRef = fmt.Sprintf("t%d", tab.ID)
		}
	}
	a.mu.RUnlock()
	if _, err := a.client.Layout.RenameTab(ctx, wsRef, tabRef, title); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Renamed tab")
	return a.Refresh(ctx)
}

func (a *App) RenameFocusedWorkspace(ctx context.Context, title string) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	a.mu.RUnlock()
	if err := a.client.Layout.RenameWorkspace(ctx, wsRef, title); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Renamed workspace")
	return a.Refresh(ctx)
}

func (a *App) KillFocusedWorkspace(ctx context.Context) error {
	if a.client.Layout == nil {
		return appport.NewError(appport.CodeUnavailable, "layout port unavailable")
	}
	a.mu.RLock()
	wsRef := a.focusedWorkspaceRefLocked()
	a.mu.RUnlock()
	if err := a.client.Layout.KillWorkspace(ctx, wsRef, false); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Closed workspace")
	return a.Refresh(ctx)
}

func (a *App) openResumeSessionPrompt(ctx context.Context) {
	if a.client.Agent == nil {
		return
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	sessions, err := a.client.Agent.ListAgentSessions(ctx, target)
	if err != nil {
		a.setError(err)
		return
	}
	lines := make([]string, 0, len(sessions))
	for _, s := range sessions {
		lines = append(lines, fmt.Sprintf("%s · %s (%d msgs)", s.ID, s.Title, s.MessageCount))
	}
	if len(lines) == 0 {
		lines = []string{"(no saved sessions)"}
	}
	a.openPrompt("resume_session", "Resume Session ID", promptBinding{lines: lines})
}

func (a *App) openRewindPointsPrompt(ctx context.Context) {
	if a.client.Agent == nil {
		return
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	pts, err := a.client.Agent.ListRewindPoints(ctx, target)
	if err != nil {
		a.setError(err)
		return
	}
	lines := make([]string, 0, len(pts))
	for _, pt := range pts {
		lines = append(lines, fmt.Sprintf("%s · %d files · %s", pt.ID, pt.FilesCount, oneLinePreview(pt.Prompt, 42)))
	}
	if len(lines) == 0 {
		lines = []string{"(no rewind points)"}
	}
	a.openPrompt("rewind_checkpoint", "Rewind Checkpoint ID (blank = latest)", promptBinding{lines: lines})
}

func (a *App) showAgentCapabilities(ctx context.Context) {
	if a.client.Agent == nil {
		return
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	caps, err := a.client.Agent.AgentCapabilities(ctx, target)
	if err != nil {
		a.setError(err)
		return
	}
	a.setNotice(fmt.Sprintf("%s (%s) resume=%v rewind=%v compact=%v goal=%v loop=%v",
		caps.Name, caps.Kind, caps.SupportsResume, caps.SupportsRewind, caps.SupportsCompact, caps.SupportsGoal, caps.SupportsLoop))
}

func (a *App) setNotice(msg string) {
	a.mu.Lock()
	a.lastErr = ""
	a.setToastLocked(msg)
	a.mu.Unlock()
}
