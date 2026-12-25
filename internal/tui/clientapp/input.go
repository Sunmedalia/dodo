package clientapp

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func (a *App) handleKey(ctx context.Context, ev *tcell.EventKey) bool {
	if ev == nil {
		return false
	}
	// 1. Active modal overlay takes priority.
	if a.overlay.Mode() != OverlayNone {
		a.overlay.HandleKey(ctx, ev)
		return false
	}

	a.mu.RLock()
	activeView := a.view.ActiveView
	paneUID := a.view.FocusedPaneUID
	wsID := a.view.FocusedWorkspaceID
	draftEmpty := a.view.DraftText == ""
	focusedPane := findPaneByUID(a.workspace, paneUID)
	focusedIsTerminal := focusedPane != nil && focusedPane.Kind == "terminal"
	a.mu.RUnlock()

	// 2. Interactive terminal focus mode forwards keys directly to PTY until Ctrl+\ or Ctrl+].
	if a.terminal.IsInputMode(paneUID) {
		if ev.Key() == tcell.KeyFS || ev.Key() == tcell.KeyGS ||
			(ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl != 0 && (ev.Str() == `\` || ev.Str() == "]")) {
			a.terminal.ExitFocus(paneUID)
			return false
		}
		_ = a.terminal.ForwardKey(ctx, paneUID, ev)
		return false
	}

	// 3. Incremental search input mode captures typing until Enter locks or Esc clears.
	if a.search.Editing() {
		quit, _ := a.search.HandleEditKey(ev)
		return quit
	}

	// 4. Global Alt-modified BSP / tab shortcuts.
	if ev.Modifiers()&tcell.ModAlt != 0 && ev.Key() == tcell.KeyRune {
		switch ev.Str() {
		case "h":
			_ = a.layout.FocusDirection(ctx, "left")
			return false
		case "l":
			_ = a.layout.FocusDirection(ctx, "right")
			return false
		case "k":
			_ = a.layout.FocusDirection(ctx, "up")
			return false
		case "j":
			_ = a.layout.FocusDirection(ctx, "down")
			return false
		case "H":
			_ = a.layout.ResizeFocusedPane(ctx, "left", 0.05)
			return false
		case "L":
			_ = a.layout.ResizeFocusedPane(ctx, "right", 0.05)
			return false
		case "K":
			_ = a.layout.ResizeFocusedPane(ctx, "up", 0.05)
			return false
		case "J":
			_ = a.layout.ResizeFocusedPane(ctx, "down", 0.05)
			return false
		case `\`:
			_, _ = a.layout.SplitFocused(ctx, "right", "terminal")
			return false
		case "-":
			_, _ = a.layout.SplitFocused(ctx, "down", "terminal")
			return false
		case "w":
			_ = a.layout.CloseFocusedPane(ctx)
			return false
		case "z":
			_, _ = a.layout.ZoomFocusedPane(ctx)
			return false
		case "t":
			_, _ = a.layout.NewTab(ctx, "terminal", "Term")
			return false
		case "[":
			_ = a.layout.SwitchTab(ctx, "prev")
			return false
		case "]":
			_ = a.layout.SwitchTab(ctx, "next")
			return false
		case "y", "Y":
			_, _ = a.CopySelection()
			return false
		case "q", "Q":
			a.RequestDetach()
			return true
		}
	}

	// 5. Global control keys.
	switch ev.Key() {
	case tcell.KeyEscape:
		if a.search.Active() {
			a.search.Clear()
		}
		return false
	case tcell.KeyCtrlC, tcell.KeyCtrlQ:
		a.RequestDetach()
		return true
	case tcell.KeyCtrlF:
		a.search.Start()
		return false
	case tcell.KeyCtrlP:
		a.overlay.OpenPalette()
		return false
	case tcell.KeyCtrlR:
		_ = a.Refresh(ctx)
		return false
	case tcell.KeyCtrlX:
		_ = a.agent.Cancel(ctx, paneUID)
		return false
	case tcell.KeyTab:
		switch activeView {
		case ViewAgent, ViewWorkbench:
			a.agent.ToggleLatestBlock(paneUID)
		case ViewGit:
			a.git.CycleTab(ctx, wsID)
		case ViewSettings:
			a.settings.ToggleSection()
		case ViewGroups:
			a.groupsInbox.ToggleGroupsFocus()
		}
		return false
	case tcell.KeyPgUp, tcell.KeyPgDn:
		delta := 6
		if ev.Key() == tcell.KeyPgUp {
			delta = -6
		}
		scrollActiveView(ctx, a, activeView, paneUID, delta)
		return false
	case tcell.KeyUp:
		moveActiveSelection(ctx, a, -1)
		return false
	case tcell.KeyDown:
		moveActiveSelection(ctx, a, 1)
		return false
	case tcell.KeyEnter:
		if draftEmpty {
			switch {
			case activeView == ViewTerminal || (activeView == ViewWorkbench && focusedIsTerminal):
				a.EnterTerminalFocus()
				return false
			case activeView == ViewFiles:
				_ = a.files.ToggleSelected(ctx, wsID)
				return false
			case activeView == ViewGit:
				a.git.HandleEnter(ctx, wsID)
				return false
			case activeView == ViewSettings:
				_ = a.settings.ActivateSelected(ctx)
				return false
			case activeView == ViewGroups:
				a.groupsInbox.HandleGroupsEnter(ctx)
				return false
			}
		}
		_ = a.SubmitDraft(ctx)
		return false
	case tcell.KeyLeft, tcell.KeyRight, tcell.KeyHome, tcell.KeyEnd,
		tcell.KeyBackspace, tcell.KeyDelete, tcell.KeyCtrlA, tcell.KeyCtrlE,
		tcell.KeyCtrlU, tcell.KeyCtrlW, tcell.KeyCtrlK, tcell.KeyCtrlD:
		a.mu.Lock()
		if val, handled := a.draft.handleEditKey(a.view.DraftText, ev); handled {
			a.view.DraftText = val
		}
		a.mu.Unlock()
		return false
	case tcell.KeyRune:
		str := ev.Str()
		if draftEmpty && handleShortcutRune(ctx, a, activeView, str) {
			return false
		}
		a.mu.Lock()
		a.view.DraftText = a.draft.insert(a.view.DraftText, str)
		a.mu.Unlock()
	}
	return false
}

func scrollActiveView(ctx context.Context, a *App, activeView ViewMode, paneUID string, delta int) {
	screenH := 0
	if a.screen != nil {
		_, screenH = a.screen.Size()
	}
	if activeView == ViewWorkbench {
		a.mu.RLock()
		p := findPaneByUID(a.workspace, paneUID)
		kind := ""
		if p != nil {
			kind = p.Kind
		}
		a.mu.RUnlock()
		switch kind {
		case "terminal":
			a.terminal.Scroll(paneUID, -delta)
			return
		case "diff":
			a.review.Scroll(delta < 0, screenH)
			return
		}
	}
	switch activeView {
	case ViewReview:
		a.review.Scroll(delta < 0, screenH)
	case ViewTerminal:
		a.terminal.Scroll(paneUID, -delta)
	case ViewFiles:
		a.files.ScrollPreview(delta)
	case ViewGit:
		a.git.ScrollDiff(delta)
	default:
		moveActiveSelection(ctx, a, delta)
	}
}

func handleShortcutRune(ctx context.Context, a *App, activeView ViewMode, str string) bool {
	switch str {
	case "1":
		a.SetView(ViewAgent)
		return true
	case "2":
		a.SetView(ViewReview)
		return true
	case "3":
		a.SetView(ViewTasks)
		return true
	case "4":
		a.SetView(ViewTerminal)
		_ = a.RefreshFocused(ctx)
		return true
	case "5":
		a.SetView(ViewWorkbench)
		return true
	case "6":
		a.SetView(ViewInbox)
		_ = a.groupsInbox.RefreshInbox(ctx)
		return true
	case "7":
		a.SetView(ViewGroups)
		_ = a.groupsInbox.RefreshGroups(ctx)
		return true
	case "8":
		a.SetView(ViewFiles)
		_ = a.RefreshFiles(ctx)
		return true
	case "9":
		a.SetView(ViewGit)
		_ = a.RefreshGit(ctx)
		return true
	case "0":
		a.SetView(ViewSettings)
		_ = a.settings.Refresh(ctx)
		return true
	case "[":
		cycleWorkspace(ctx, a, -1)
		return true
	case "]":
		cycleWorkspace(ctx, a, 1)
		return true
	}

	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	paneUID := a.view.FocusedPaneUID
	focusedPane := findPaneByUID(a.workspace, paneUID)
	focusedIsAgent := focusedPane == nil || focusedPane.Kind == "agent"
	focusedIsTerminal := focusedPane != nil && focusedPane.Kind == "terminal"
	a.mu.RUnlock()

	isAgentFocus := activeView == ViewAgent || (activeView == ViewWorkbench && focusedIsAgent)

	// Do not intercept plain '/' or 'y' on Agent panes so users can freely type
	// slash commands (/compact, /help) and prompts starting with 'y'.
	if !isAgentFocus && str == "/" {
		if a.search.Start() {
			return true
		}
	}

	if a.search.Locked() {
		switch str {
		case "n":
			a.search.Next()
			return true
		case "N":
			a.search.Prev()
			return true
		case "y":
			if !isAgentFocus {
				_, _ = a.CopySelection()
				return true
			}
		}
	}

	if a.agent.HasPermissions() && isAgentFocus {
		switch str {
		case "y":
			_, _ = a.ResolveTopPermission(ctx, "allow_once")
			return true
		case "a":
			_, _ = a.ResolveTopPermission(ctx, "allow_always")
			return true
		case "n":
			_, _ = a.ResolveTopPermission(ctx, "reject")
			return true
		}
	}

	if str == "y" && !isAgentFocus {
		switch activeView {
		case ViewReview, ViewTerminal, ViewWorkbench:
			_, _ = a.CopySelection()
			return true
		}
	}

	switch activeView {
	case ViewReview:
		return a.review.HandleKey(ctx, wsID, str)
	case ViewTasks:
		return a.tasks.HandleKey(ctx, str)
	case ViewTerminal:
		if str == "i" {
			a.EnterTerminalFocus()
			return true
		}
	case ViewInbox:
		return a.groupsInbox.HandleInboxKey(ctx, str)
	case ViewGroups:
		return a.groupsInbox.HandleGroupsKey(ctx, str)
	case ViewFiles:
		return a.files.HandleKey(ctx, wsID, str)
	case ViewGit:
		return a.git.HandleKey(ctx, wsID, str)
	case ViewSettings:
		return a.settings.HandleKey(ctx, str)
	case ViewWorkbench:
		if str == "i" && focusedIsTerminal {
			a.EnterTerminalFocus()
			return true
		}
	}
	return false
}

func moveActiveSelection(ctx context.Context, a *App, delta int) {
	a.mu.RLock()
	av := a.view.ActiveView
	wsID := a.view.FocusedWorkspaceID
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()

	switch av {
	case ViewGroups:
		a.groupsInbox.MoveGroupsSelection(ctx, delta)
	case ViewFiles:
		a.files.MoveSelection(ctx, wsID, delta)
	case ViewGit:
		a.git.MoveSelection(ctx, wsID, delta)
	case ViewSettings:
		a.settings.MoveSelection(delta)
	case ViewAgent, ViewWorkbench:
		a.agent.ScrollDelta(paneUID, delta)
	case ViewTerminal:
		a.terminal.MoveSelection(paneUID, delta)
	case ViewInbox:
		a.groupsInbox.MoveInboxSelection(delta)
	case ViewReview:
		a.review.MoveFileSelection(delta)
	case ViewTasks:
		a.tasks.MoveSelection(delta)
	}
}

func handleMouseEvent(ctx context.Context, a *App, ev *tcell.EventMouse) bool {
	if ev == nil {
		return false
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
		delta := 3
		if btns&tcell.WheelUp != 0 {
			delta = -3
		}
		a.mu.RLock()
		av := a.view.ActiveView
		paneUID := a.view.FocusedPaneUID
		a.mu.RUnlock()
		scrollActiveView(ctx, a, av, paneUID, delta)
		return true
	}
	if btns&tcell.Button1 == 0 {
		return false
	}
	mx, my := ev.Position()
	if paneUID, ok := a.layout.PaneAt(mx, my); ok {
		// Multi-client focus isolation: clicking a pane updates ONLY this client's local focus.
		a.switchFocusedPane(paneUID)
		_ = a.RefreshFocused(ctx)
		return true
	}
	return false
}

func handlePasteEvent(ctx context.Context, a *App, ev *tcell.EventPaste) {
	if ev == nil {
		return
	}
	if ev.Start() {
		a.draft.startPaste()
		return
	}
	text, ok := a.draft.finishPaste()
	if !ok {
		return
	}
	if a.overlay.HandlePaste(text) {
		return
	}
	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()
	switch {
	case a.terminal.IsInputMode(paneUID):
		_ = a.terminal.SendPaste(ctx, paneUID, text)
	case a.search.Editing():
		a.search.AppendQuery(text)
	default:
		a.mu.Lock()
		a.view.DraftText = a.draft.insert(a.view.DraftText, text)
		a.mu.Unlock()
	}
}

func executePromptAction(ctx context.Context, a *App, action, val string, binding promptBinding) {
	if a.settings.ApplyPrompt(ctx, action, val) {
		return
	}
	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()

	switch action {
	case "new_workspace":
		if val != "" {
			_, _ = a.layout.CreateWorkspace(ctx, val)
		}
	case "create_run":
		if val != "" {
			_, _ = a.tasks.CreateRun(ctx, val)
		}
	case "create_task":
		if val != "" {
			_, _ = a.tasks.CreateTaskForRun(ctx, binding.runID, val, "", "dodo")
		}
	case "verify_run":
		_, _ = a.tasks.VerifyRun(ctx, binding.runID, val, val != "")
	case "integrate_run":
		if val == "yes" {
			_, _ = a.tasks.IntegrateRun(ctx, binding.runID, binding.treeHash)
		}
	case "resolve_gate":
		if val != "" {
			_ = a.tasks.ResolveGate(ctx, binding.gate, val)
		}
	case "rename_pane":
		if val != "" {
			_ = a.layout.RenameFocusedPane(ctx, val)
		}
	case "rename_tab":
		if val != "" {
			_ = a.layout.RenameActiveTab(ctx, val)
		}
	case "rename_workspace":
		if val != "" {
			_ = a.layout.RenameFocusedWorkspace(ctx, val)
		}
	case "set_model":
		if val != "" {
			_ = a.agent.SetModel(ctx, paneUID, val)
		}
	case "resume_session":
		if val != "" {
			_ = a.agent.ResumeSession(ctx, paneUID, val)
		}
	case "rewind_checkpoint":
		_, _ = a.agent.Rewind(ctx, paneUID, val)
	case "create_group":
		if val != "" {
			_ = a.groupsInbox.CreateGroup(ctx, val)
		}
	case "post_group":
		if val != "" {
			_ = a.groupsInbox.PostSelectedGroupMessage(ctx, val)
		}
	case "files_filter":
		_ = a.files.Filter(ctx, wsID, val)
	case "files_search":
		_ = a.files.Search(ctx, wsID, val)
	case "git_commit":
		if val != "" {
			_ = a.git.Commit(ctx, wsID, val)
		}
	case "git_create_branch":
		if val != "" {
			_ = a.git.CreateBranch(ctx, wsID, val, true)
		}
	case "git_create_worktree":
		if val != "" {
			_, _ = a.git.CreateWorktree(ctx, val)
		}
	case "group_topic":
		_ = a.groupsInbox.UpdateSelectedGroupTopic(ctx, val)
	case "group_add_member":
		if val != "" {
			alias, agentID := "", val
			if left, right, ok := strings.Cut(val, "="); ok {
				alias = strings.TrimSpace(left)
				agentID = strings.TrimSpace(right)
			}
			_, _ = a.groupsInbox.AddMemberToSelectedGroup(ctx, appport.GroupAddMemberRequest{
				AgentID:         agentID,
				Alias:           alias,
				AutoSuffixAlias: true,
			})
		}
	case "shutdown_daemon":
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "yes", "y":
			_ = a.ShutdownDaemon(ctx, false)
		case "force", "f":
			_ = a.ShutdownDaemon(ctx, true)
		default:
			a.mu.Lock()
			a.status.setToast(&a.view, "Shutdown cancelled (type 'yes' or 'force' to stop daemon; Ctrl+Q detaches)")
			a.mu.Unlock()
		}
	}
}

func cycleWorkspace(ctx context.Context, a *App, delta int) {
	a.mu.RLock()
	wss := a.workspace.Workspaces
	curID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()
	if len(wss) < 2 {
		return
	}
	idx := 0
	for i, ws := range wss {
		if ws.ID == curID {
			idx = i
			break
		}
	}
	next := (idx + delta + len(wss)) % len(wss)
	_ = a.SelectWorkspace(ctx, wss[next].ID)
}
