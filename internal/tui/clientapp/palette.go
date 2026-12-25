package clientapp

import (
	"context"
	"sort"
	"strings"

	"dodo/internal/tui/fuzzy"
)

type paletteCommand struct {
	ID    string
	Label string
	Run   func(ctx context.Context)
}

// paletteController owns command palette command registration and fuzzy filtering.
type paletteController struct {
	commands []paletteCommand
}

func newPaletteController(commands []paletteCommand) *paletteController {
	return &paletteController{commands: commands}
}

func (p *paletteController) Commands() []paletteCommand {
	if p == nil {
		return nil
	}
	return append([]paletteCommand(nil), p.commands...)
}

func (p *paletteController) FilteredCommands(query string) []paletteCommand {
	if p == nil {
		return nil
	}
	all := p.commands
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

type paletteActions struct {
	layout            *layoutController
	agent             *agentView
	settings          *settingsView
	search            *searchState
	focusedPane       func() string
	setView           func(ViewMode)
	refreshFocused    func(context.Context)
	refreshInbox      func(context.Context)
	refreshGroups     func(context.Context)
	refreshFiles      func(context.Context)
	refreshGit        func(context.Context)
	refreshConfig     func(context.Context)
	openPrompt        func(action, title string, binding promptBinding)
	copySelection     func()
	toggleTheme       func()
	openDiagnostics   func(context.Context)
	openRestoreReport func(context.Context)
	requestDetach     func()
	reconnectNow      func(context.Context)
}

func buildPaletteCommands(act paletteActions) []paletteCommand {
	pane := func() string {
		if act.focusedPane != nil {
			return act.focusedPane()
		}
		return ""
	}
	return []paletteCommand{
		{ID: "split-right-term", Label: "Split Pane Right (Terminal)", Run: func(ctx context.Context) { _, _ = act.layout.SplitFocused(ctx, "right", "terminal") }},
		{ID: "split-down-term", Label: "Split Pane Down (Terminal)", Run: func(ctx context.Context) { _, _ = act.layout.SplitFocused(ctx, "down", "terminal") }},
		{ID: "split-right-agent", Label: "Split Pane Right (Agent)", Run: func(ctx context.Context) { _, _ = act.layout.SplitFocused(ctx, "right", "agent") }},
		{ID: "close-pane", Label: "Close Focused Pane", Run: func(ctx context.Context) { _ = act.layout.CloseFocusedPane(ctx) }},
		{ID: "zoom-pane", Label: "Toggle Pane Zoom", Run: func(ctx context.Context) { _, _ = act.layout.ZoomFocusedPane(ctx) }},
		{ID: "balance-layout", Label: "Balance Split Layout", Run: func(ctx context.Context) { _ = act.layout.BalanceFocusedLayout(ctx) }},
		{ID: "resize-wider", Label: "Resize Focused Pane Wider (+5%)", Run: func(ctx context.Context) { _ = act.layout.ResizeFocusedPane(ctx, "right", 0.05) }},
		{ID: "resize-narrower", Label: "Resize Focused Pane Narrower (-5%)", Run: func(ctx context.Context) { _ = act.layout.ResizeFocusedPane(ctx, "left", 0.05) }},
		{ID: "hide-pane", Label: "Hide Focused Pane", Run: func(ctx context.Context) { _ = act.layout.HideFocusedPane(ctx) }},
		{ID: "show-pane", Label: "Show Hidden Pane", Run: func(ctx context.Context) { _ = act.layout.ShowFocusedPane(ctx) }},
		{ID: "rename-pane", Label: "Rename Focused Pane...", Run: func(context.Context) { act.openPrompt("rename_pane", "New Pane Title", promptBinding{}) }},
		{ID: "respawn-pane", Label: "Respawn Focused Pane", Run: func(ctx context.Context) { _ = act.layout.RespawnFocusedPane(ctx) }},
		{ID: "layout-even-h", Label: "Layout Preset: Even Horizontal", Run: func(ctx context.Context) { _ = act.layout.ApplyLayoutPreset(ctx, "even-h") }},
		{ID: "layout-even-v", Label: "Layout Preset: Even Vertical", Run: func(ctx context.Context) { _ = act.layout.ApplyLayoutPreset(ctx, "even-v") }},
		{ID: "layout-main-v", Label: "Layout Preset: Main Left", Run: func(ctx context.Context) { _ = act.layout.ApplyLayoutPreset(ctx, "main-left") }},
		{ID: "new-tab-term", Label: "New Tab (Terminal)", Run: func(ctx context.Context) { _, _ = act.layout.NewTab(ctx, "terminal", "Term") }},
		{ID: "new-tab-agent", Label: "New Tab (Agent)", Run: func(ctx context.Context) { _, _ = act.layout.NewTab(ctx, "agent", "Agent") }},
		{ID: "rename-tab", Label: "Rename Active Tab...", Run: func(context.Context) { act.openPrompt("rename_tab", "New Tab Title", promptBinding{}) }},
		{ID: "close-tab", Label: "Close Active Tab", Run: func(ctx context.Context) { _ = act.layout.CloseActiveTab(ctx) }},
		{ID: "new-workspace", Label: "New Workspace...", Run: func(context.Context) { act.openPrompt("new_workspace", "New Workspace Title", promptBinding{}) }},
		{ID: "rename-workspace", Label: "Rename Focused Workspace...", Run: func(context.Context) { act.openPrompt("rename_workspace", "New Workspace Title", promptBinding{}) }},
		{ID: "kill-workspace", Label: "Kill Focused Workspace", Run: func(ctx context.Context) { _ = act.layout.KillFocusedWorkspace(ctx) }},
		{ID: "view-workbench", Label: "View: Workbench (BSP Splits)", Run: func(context.Context) { act.setView(ViewWorkbench) }},
		{ID: "view-agent", Label: "View: Agent", Run: func(context.Context) { act.setView(ViewAgent) }},
		{ID: "view-review", Label: "View: Review Diff", Run: func(context.Context) { act.setView(ViewReview) }},
		{ID: "view-tasks", Label: "View: Orchestration Tasks", Run: func(context.Context) { act.setView(ViewTasks) }},
		{ID: "view-terminal", Label: "View: Terminal", Run: func(ctx context.Context) { act.setView(ViewTerminal); act.refreshFocused(ctx) }},
		{ID: "view-inbox", Label: "View: Shared Inbox", Run: func(ctx context.Context) { act.setView(ViewInbox); act.refreshInbox(ctx) }},
		{ID: "view-groups", Label: "View: Multi-Agent Groups", Run: func(ctx context.Context) { act.setView(ViewGroups); act.refreshGroups(ctx) }},
		{ID: "view-files", Label: "View: Workspace Files & Search", Run: func(ctx context.Context) { act.setView(ViewFiles); act.refreshFiles(ctx) }},
		{ID: "view-git", Label: "View: Git & Worktrees", Run: func(ctx context.Context) { act.setView(ViewGit); act.refreshGit(ctx) }},
		{ID: "view-settings", Label: "View: Settings & Models", Run: func(ctx context.Context) { act.setView(ViewSettings); act.refreshConfig(ctx) }},
		{ID: "files-search", Label: "Files: Search Workspace Content...", Run: func(context.Context) {
			act.setView(ViewFiles)
			act.openPrompt("files_search", "Search Workspace Content", promptBinding{})
		}},
		{ID: "git-commit", Label: "Git: Commit Staged Changes...", Run: func(context.Context) { act.openPrompt("git_commit", "Git Commit Message", promptBinding{}) }},
		{ID: "git-branch", Label: "Git: Create & Switch Branch...", Run: func(context.Context) {
			act.openPrompt("git_create_branch", "New Branch Name (creates & switches)", promptBinding{})
		}},
		{ID: "git-worktree", Label: "Git: Create Worktree Workspace...", Run: func(context.Context) { act.openPrompt("git_create_worktree", "New Worktree Name", promptBinding{}) }},
		{ID: "config-reload", Label: "Settings: Reload Config from Disk", Run: func(ctx context.Context) { _, _ = act.settings.Reload(ctx) }},
		{ID: "agent-mode", Label: "Agent: Cycle Mode (auto/plan/ask/bypass)", Run: func(ctx context.Context) { _ = act.agent.CycleMode(ctx, pane()) }},
		{ID: "agent-model", Label: "Agent: Switch Model (provider/model)...", Run: func(context.Context) {
			act.openPrompt("set_model", "Set Model (provider/model or model)", promptBinding{})
		}},
		{ID: "agent-sessions", Label: "Agent: List & Resume Saved Session...", Run: func(ctx context.Context) { act.agent.OpenResumeSessionPrompt(ctx, pane()) }},
		{ID: "agent-rewinds", Label: "Agent: List & Rewind Checkpoint...", Run: func(ctx context.Context) { act.agent.OpenRewindPointsPrompt(ctx, pane()) }},
		{ID: "agent-caps", Label: "Agent: Show Backend Capabilities", Run: func(ctx context.Context) { act.agent.ShowCapabilities(ctx, pane()) }},
		{ID: "agent-compact", Label: "Agent: Compact Conversation", Run: func(ctx context.Context) { _, _ = act.agent.Compact(ctx, pane(), "") }},
		{ID: "agent-rewind", Label: "Agent: Rewind Last Checkpoint", Run: func(ctx context.Context) { _, _ = act.agent.Rewind(ctx, pane(), "") }},
		{ID: "agent-clear", Label: "Agent: Clear Conversation", Run: func(ctx context.Context) { _ = act.agent.Clear(ctx, pane()) }},
		{ID: "group-create", Label: "Group: Create New Group...", Run: func(context.Context) { act.openPrompt("create_group", "New Group Name", promptBinding{}) }},
		{ID: "group-post", Label: "Group: Post Message to Selected Group...", Run: func(context.Context) { act.openPrompt("post_group", "Message to Group", promptBinding{}) }},
		{ID: "search-pane", Label: "Search: Find in Active Pane (Ctrl+F / /)", Run: func(context.Context) { act.search.Start() }},
		{ID: "copy-selection", Label: "Copy: Active Match / Turn / Hunk / Line (Alt+Y / y)", Run: func(context.Context) { act.copySelection() }},
		{ID: "theme-toggle", Label: "Theme: Toggle Dark / Light", Run: func(context.Context) { act.toggleTheme() }},
		{ID: "diagnostics", Label: "Diagnostics Summary", Run: func(ctx context.Context) { act.openDiagnostics(ctx) }},
		{ID: "restore-report", Label: "Session Restore Report", Run: func(ctx context.Context) { act.openRestoreReport(ctx) }},
		{ID: "client-reconnect", Label: "Connection: Reconnect / Resync Now [Ctrl+R]", Run: func(ctx context.Context) {
			if act.reconnectNow != nil {
				act.reconnectNow(ctx)
			}
		}},
		{ID: "client-detach", Label: "Session: Detach Client (Keep Daemon Running) [Ctrl+Q]", Run: func(context.Context) {
			if act.requestDetach != nil {
				act.requestDetach()
			}
		}},
		{ID: "daemon-shutdown", Label: "Session: Shutdown Daemon & Quit...", Run: func(context.Context) {
			act.openPrompt("shutdown_daemon", "Shutdown Backend Daemon (type 'yes' or 'force')", promptBinding{
				lines: []string{
					"Type 'yes' for graceful shutdown (refuses if agents/terminals are active),",
					"'force' to stop the backend daemon immediately, or press Esc to stay attached.",
					"Tip: Press Ctrl+Q anytime to detach while keeping the backend daemon running.",
				},
			})
		}},
	}
}
