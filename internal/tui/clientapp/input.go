package clientapp

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// OpenDiagnostics fetches a redacted DiagnosticsSummary and displays the overlay.
func (a *App) OpenDiagnostics(ctx context.Context) {
	if a.client.Diagnostics == nil {
		a.setError(appport.NewError(appport.CodeUnavailable, "diagnostics port unavailable"))
		return
	}
	diag, err := a.client.Diagnostics.Diagnostics(ctx)
	if err != nil {
		a.setError(err)
		return
	}
	a.mu.Lock()
	a.diagnostics = &diag
	a.view.Overlay = OverlayDiagnostics
	a.lastErr = ""
	a.mu.Unlock()
}

// OpenRestoreReport fetches the latest RestoreStatus and displays the overlay.
func (a *App) OpenRestoreReport(ctx context.Context) {
	if a.client.Restore == nil {
		a.setError(appport.NewError(appport.CodeUnavailable, "restore port unavailable"))
		return
	}
	st, err := a.client.Restore.RestoreReport(ctx)
	if err != nil {
		a.setError(err)
		return
	}
	a.mu.Lock()
	a.restoreStatus = &st
	a.view.Overlay = OverlayRestore
	a.lastErr = ""
	a.mu.Unlock()
}

func (a *App) handleKey(ctx context.Context, ev *tcell.EventKey) bool {
	if ev == nil {
		return false
	}
	a.mu.RLock()
	overlay := a.view.Overlay
	termFocus := a.view.TermFocusMode
	activeView := a.view.ActiveView
	draftEmpty := a.view.DraftText == ""
	searchActive := a.search.Active
	searchEditing := a.search.Editing
	focusedPane := a.paneByUIDLocked(a.view.FocusedPaneUID)
	focusedIsTerminal := focusedPane != nil && focusedPane.Kind == "terminal"
	a.mu.RUnlock()

	// 1. Active modal overlay takes priority.
	if overlay != OverlayNone {
		a.handleOverlayKey(ctx, overlay, ev)
		return false
	}

	// 2. Interactive terminal focus mode forwards keys directly to PTY until Ctrl+\ or Ctrl+].
	if termFocus {
		if ev.Key() == tcell.KeyFS || ev.Key() == tcell.KeyGS ||
			(ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl != 0 && (ev.Str() == `\` || ev.Str() == "]")) {
			a.ExitTerminalFocus()
			return false
		}
		_ = a.ForwardTerminalKey(ctx, ev)
		return false
	}

	// 3. Incremental search input mode captures typing until Enter locks or Esc clears.
	if searchEditing {
		quit, _ := a.handleSearchEditKey(ev)
		return quit
	}

	// 4. Global Alt-modified BSP / tab shortcuts.
	if ev.Modifiers()&tcell.ModAlt != 0 && ev.Key() == tcell.KeyRune {
		switch ev.Str() {
		case "h":
			_ = a.FocusDirection(ctx, "left")
			return false
		case "l":
			_ = a.FocusDirection(ctx, "right")
			return false
		case "k":
			_ = a.FocusDirection(ctx, "up")
			return false
		case "j":
			_ = a.FocusDirection(ctx, "down")
			return false
		case "H":
			_ = a.ResizeFocusedPane(ctx, "left", 0.05)
			return false
		case "L":
			_ = a.ResizeFocusedPane(ctx, "right", 0.05)
			return false
		case "K":
			_ = a.ResizeFocusedPane(ctx, "up", 0.05)
			return false
		case "J":
			_ = a.ResizeFocusedPane(ctx, "down", 0.05)
			return false
		case `\`:
			_, _ = a.SplitFocused(ctx, "right", "terminal")
			return false
		case "-":
			_, _ = a.SplitFocused(ctx, "down", "terminal")
			return false
		case "w":
			_ = a.CloseFocusedPane(ctx)
			return false
		case "z":
			_, _ = a.ZoomFocusedPane(ctx)
			return false
		case "t":
			_, _ = a.NewTab(ctx, "terminal", "Term")
			return false
		case "[":
			_ = a.SwitchTab(ctx, "prev")
			return false
		case "]":
			_ = a.SwitchTab(ctx, "next")
			return false
		case "y", "Y":
			_, _ = a.CopySelection()
			return false
		}
	}

	// 5. Global control keys.
	switch ev.Key() {
	case tcell.KeyEscape:
		if searchActive {
			a.ClearSearch()
		}
		return false
	case tcell.KeyCtrlC, tcell.KeyCtrlQ:
		return true
	case tcell.KeyCtrlF:
		a.StartSearch()
		return false
	case tcell.KeyCtrlP:
		a.mu.Lock()
		a.view.Overlay = OverlayPalette
		a.view.PaletteQuery = ""
		a.view.PaletteIdx = 0
		a.mu.Unlock()
		return false
	case tcell.KeyCtrlR:
		_ = a.Refresh(ctx)
		return false
	case tcell.KeyCtrlX:
		_ = a.CancelFocused(ctx)
		return false
	case tcell.KeyTab:
		switch activeView {
		case ViewAgent, ViewWorkbench:
			a.ToggleLatestBlock()
		case ViewGit:
			a.cycleGitTab(ctx)
		case ViewSettings:
			a.toggleSettingsSection()
		case ViewGroups:
			a.toggleGroupsFocus()
		}
		return false
	case tcell.KeyPgUp, tcell.KeyPgDn:
		delta := 6
		if ev.Key() == tcell.KeyPgUp {
			delta = -6
		}
		a.scrollActiveView(ctx, activeView, delta)
		return false
	case tcell.KeyUp:
		a.moveSelection(ctx, -1)
		return false
	case tcell.KeyDown:
		a.moveSelection(ctx, 1)
		return false
	case tcell.KeyEnter:
		if draftEmpty {
			switch {
			case activeView == ViewTerminal || (activeView == ViewWorkbench && focusedIsTerminal):
				a.EnterTerminalFocus()
				return false
			case activeView == ViewFiles:
				_ = a.ToggleSelectedFileOrDir(ctx)
				return false
			case activeView == ViewGit:
				a.handleGitEnter(ctx)
				return false
			case activeView == ViewSettings:
				_ = a.ActivateSelectedSetting(ctx)
				return false
			case activeView == ViewGroups:
				a.handleGroupsEnter(ctx)
				return false
			}
		}
		_ = a.SubmitDraft(ctx)
		return false
	case tcell.KeyLeft, tcell.KeyRight, tcell.KeyHome, tcell.KeyEnd,
		tcell.KeyBackspace, tcell.KeyDelete, tcell.KeyCtrlA, tcell.KeyCtrlE,
		tcell.KeyCtrlU, tcell.KeyCtrlW, tcell.KeyCtrlK, tcell.KeyCtrlD:
		a.mu.Lock()
		a.draftInput.SyncFrom(a.view.DraftText)
		if handled, changed := a.draftInput.HandleKey(ev, draftKeyName(ev)); handled {
			if changed {
				a.draftGen++
				a.view.DraftText = a.draftInput.Value()
			}
			a.saveViewToFocusedPaneStateLocked()
		}
		a.mu.Unlock()
		return false
	case tcell.KeyRune:
		str := ev.Str()
		if draftEmpty {
			if a.handleShortcutRune(ctx, activeView, str) {
				return false
			}
		}
		a.mu.Lock()
		a.draftInput.SyncFrom(a.view.DraftText)
		if a.draftInput.Insert(str) {
			a.draftGen++
		}
		a.view.DraftText = a.draftInput.Value()
		a.saveViewToFocusedPaneStateLocked()
		a.mu.Unlock()
	}
	return false
}

func (a *App) scrollActiveView(ctx context.Context, activeView ViewMode, delta int) {
	if activeView == ViewWorkbench {
		a.mu.RLock()
		p := a.paneByUIDLocked(a.view.FocusedPaneUID)
		kind := ""
		if p != nil {
			kind = p.Kind
		}
		a.mu.RUnlock()
		switch kind {
		case "terminal":
			a.scrollTerminal(-delta)
			return
		case "diff":
			a.scrollReview(delta < 0)
			return
		}
	}
	switch activeView {
	case ViewReview:
		a.scrollReview(delta < 0)
	case ViewTerminal:
		a.scrollTerminal(-delta)
	case ViewFiles:
		a.scrollFilePreview(delta)
	case ViewGit:
		a.scrollGitDiff(delta)
	default:
		a.moveSelection(ctx, delta)
	}
}

func (a *App) scrollTerminal(delta int) {
	a.mu.Lock()
	next := a.view.TermScrollOffset + delta
	if next < 0 {
		next = 0
	}
	if a.termBodyH > 0 {
		maxScroll := max(0, a.termLineCount-a.termBodyH)
		if next > maxScroll {
			next = maxScroll
		}
	}
	a.view.TermScrollOffset = next
	a.saveViewToFocusedPaneStateLocked()
	a.mu.Unlock()
}

func (a *App) handleShortcutRune(ctx context.Context, activeView ViewMode, str string) bool {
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
		_ = a.RefreshInbox(ctx)
		return true
	case "7":
		a.SetView(ViewGroups)
		_ = a.RefreshGroups(ctx)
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
		_ = a.RefreshConfig(ctx)
		return true
	case "[":
		a.cycleWorkspace(ctx, -1)
		return true
	case "]":
		a.cycleWorkspace(ctx, 1)
		return true
	}

	a.mu.RLock()
	searchLocked := a.search.Active && a.search.Locked && a.search.Query != ""
	focusedPane := a.paneByUIDLocked(a.view.FocusedPaneUID)
	focusedIsAgent := focusedPane == nil || focusedPane.Kind == "agent"
	isAgentFocus := activeView == ViewAgent || (activeView == ViewWorkbench && focusedIsAgent)
	hasPerms := len(a.agent.Permissions) > 0
	a.mu.RUnlock()

	// Do not intercept plain '/' or 'y' on Agent panes so users can freely type
	// slash commands (/compact, /help) and prompts starting with 'y'. Agent panes
	// expose search via Ctrl+F and copy via Alt+Y / command palette.
	if !isAgentFocus && str == "/" {
		if a.StartSearch() {
			return true
		}
	}

	if searchLocked {
		switch str {
		case "n":
			a.NextSearchMatch()
			return true
		case "N":
			a.PrevSearchMatch()
			return true
		case "y":
			if !isAgentFocus {
				_, _ = a.CopySelection()
				return true
			}
		}
	}

	// Pending agent tool permissions remain actionable on the Agent pane when not searching.
	if hasPerms && isAgentFocus {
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
		switch str {
		case "n":
			a.NextHunk()
			return true
		case "N":
			a.PrevHunk()
			return true
		case "e":
			_, _ = a.ExpandSelectedHunkContext(ctx, "both", 15)
			return true
		case "a":
			_, _ = a.DecideSelectedHunk(ctx, "accept_hunk")
			return true
		case "r":
			_, _ = a.DecideSelectedHunk(ctx, "reject_hunk")
			return true
		case "u":
			_, _ = a.DecideSelectedHunk(ctx, "undo_accept")
			return true
		case "A":
			_, _ = a.DecideSelectedReview(ctx, "accept")
			return true
		case "R":
			_, _ = a.DecideSelectedReview(ctx, "reject")
			return true
		}
	case ViewTasks:
		switch str {
		case "c":
			a.openPrompt("create_run", "New Orchestration Run Title", promptBinding{})
			return true
		case "t":
			if run, ok := a.selectedRun(); ok {
				a.openPrompt("create_task", "New task for "+run.ID, promptBinding{runID: run.ID})
			}
			return true
		case "s":
			_, _ = a.StartSelectedWorker(ctx)
			return true
		case "x":
			_ = a.StopSelectedWorker(ctx)
			return true
		case "R":
			_ = a.RetrySelectedTask(ctx)
			return true
		case "g":
			_ = a.ResolveSelectedGate(ctx, "")
			return true
		case "I":
			a.previewIntegration(ctx)
			return true
		case "V":
			if run, ok := a.selectedRun(); ok {
				a.openPrompt("verify_run", "Verify "+run.ID, promptBinding{runID: run.ID, lines: []string{run.Integration, "Enter a test command or leave blank for whitespace checks."}})
			}
			return true
		}
	case ViewTerminal:
		if str == "i" {
			a.EnterTerminalFocus()
			return true
		}
	case ViewInbox:
		switch str {
		case "a":
			_ = a.AckSelectedInbox(ctx)
			return true
		case "r":
			_ = a.RefreshInbox(ctx)
			return true
		}
	case ViewGroups:
		return a.handleGroupsKey(ctx, str)
	case ViewFiles:
		return a.handleFilesKey(ctx, str)
	case ViewGit:
		return a.handleGitKey(ctx, str)
	case ViewSettings:
		return a.handleSettingsKey(ctx, str)
	case ViewWorkbench:
		if str == "i" {
			a.mu.RLock()
			p := a.paneByUIDLocked(a.view.FocusedPaneUID)
			isTerm := p != nil && p.Kind == "terminal"
			a.mu.RUnlock()
			if isTerm {
				a.EnterTerminalFocus()
				return true
			}
		}
	}
	return false
}

func (a *App) moveSelection(ctx context.Context, delta int) {
	a.mu.RLock()
	av := a.view.ActiveView
	a.mu.RUnlock()
	switch av {
	case ViewGroups:
		a.moveGroupsSelection(ctx, delta)
		return
	case ViewFiles:
		a.moveFilesSelection(ctx, delta)
		return
	case ViewGit:
		a.moveGitSelection(ctx, delta)
		return
	case ViewSettings:
		a.moveSettingsSelection(delta)
		return
	}
	a.mu.Lock()
	switch a.view.ActiveView {
	case ViewAgent, ViewWorkbench:
		next := a.view.ScrollOffset + delta
		if next < 0 {
			next = 0
		}
		limit := a.agentLineCount
		if limit == 0 {
			limit = len(a.agent.Items)
		}
		maxScroll := max(0, limit-max(1, a.agentBodyH))
		if next > maxScroll {
			next = maxScroll
		}
		a.view.ScrollOffset = next
		a.saveViewToFocusedPaneStateLocked()
	case ViewTerminal:
		term := a.terminal
		if a.view.FocusedPaneUID != "" && a.terminals != nil {
			if cached, ok := a.terminals[a.view.FocusedPaneUID]; ok {
				term = cached
			}
		}
		if n := len(term.Lines); n > 0 {
			cur := a.view.TermSelectedLine
			if cur < 0 || cur >= n {
				cur = n - 1
			} else {
				cur = max(0, min(n-1, cur+delta))
			}
			a.view.TermSelectedLine = cur
			bodyH := a.termBodyH
			if bodyH <= 0 {
				bodyH = 16
			}
			start := max(0, n-bodyH-a.view.TermScrollOffset)
			if cur < start {
				a.view.TermScrollOffset = max(0, n-bodyH-cur)
			} else if cur >= start+bodyH {
				a.view.TermScrollOffset = max(0, n-cur-1)
			}
			a.saveViewToFocusedPaneStateLocked()
		}
	case ViewInbox:
		if n := len(a.inbox.Messages); n > 0 {
			a.view.SelectedInboxIdx = max(0, min(n-1, a.view.SelectedInboxIdx+delta))
		}
	case ViewReview:
		if n := len(a.review.Files); n > 0 {
			next := max(0, min(n-1, a.view.SelectedReviewIdx+delta))
			if next != a.view.SelectedReviewIdx {
				a.view.SelectedReviewIdx = next
				a.reviewScroll = 0
				a.view.SelectedHunkIdx = 0
			}
		}
	case ViewTasks:
		if len(a.runs) == 0 {
			a.mu.Unlock()
			return
		}
		run := a.runs[a.view.SelectedRunIdx]
		if delta > 0 && a.view.SelectedTaskIdx+1 < len(run.Tasks) {
			a.view.SelectedTaskIdx = min(len(run.Tasks)-1, a.view.SelectedTaskIdx+delta)
		} else if delta < 0 && a.view.SelectedTaskIdx > 0 {
			a.view.SelectedTaskIdx = max(0, a.view.SelectedTaskIdx+delta)
		} else {
			step := 1
			if delta < 0 {
				step = -1
			}
			nextRun := max(0, min(len(a.runs)-1, a.view.SelectedRunIdx+step))
			if nextRun != a.view.SelectedRunIdx {
				a.view.SelectedRunIdx = nextRun
				a.view.SelectedTaskIdx = 0
			}
		}
	}
	a.mu.Unlock()
}

func (a *App) handleMouse(ctx context.Context, ev *tcell.EventMouse) bool {
	if ev == nil {
		return false
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		a.mu.RLock()
		av := a.view.ActiveView
		a.mu.RUnlock()
		a.scrollActiveView(ctx, av, -3)
		return true
	}
	if btns&tcell.WheelDown != 0 {
		a.mu.RLock()
		av := a.view.ActiveView
		a.mu.RUnlock()
		a.scrollActiveView(ctx, av, 3)
		return true
	}
	if btns&tcell.Button1 == 0 {
		return false
	}
	mx, my := ev.Position()
	a.mu.RLock()
	rects := append([]PaneRect(nil), a.lastPaneRects...)
	a.mu.RUnlock()
	for _, pr := range rects {
		if pr.Rect.Contains(mx, my) && pr.PaneUID != "" {
			// Multi-client focus isolation: clicking a pane updates ONLY this
			// client's local focus without mutating server focus for other clients.
			a.mu.Lock()
			a.switchFocusedPaneLocked(pr.PaneUID)
			a.mu.Unlock()
			_ = a.RefreshFocused(ctx)
			return true
		}
	}
	return false
}

func (a *App) handlePasteEvent(ctx context.Context, ev *tcell.EventPaste) {
	if ev == nil {
		return
	}
	if ev.Start() {
		a.pasteBuf.Reset()
		a.pasteActive = true
		a.pastePrevCR = false
		return
	}
	if !a.pasteActive {
		return
	}
	text := a.pasteBuf.String()
	a.pasteBuf.Reset()
	a.pasteActive = false
	a.pastePrevCR = false
	if text == "" {
		return
	}
	a.mu.RLock()
	overlay := a.view.Overlay
	termFocus := a.view.TermFocusMode
	searchEditing := a.search.Editing
	a.mu.RUnlock()

	switch {
	case overlay == OverlayPrompt:
		a.mu.Lock()
		a.view.PromptValue += strings.ReplaceAll(text, "\n", " ")
		a.mu.Unlock()
	case overlay == OverlayPalette:
		a.mu.Lock()
		a.view.PaletteQuery += strings.ReplaceAll(text, "\n", " ")
		a.view.PaletteIdx = 0
		a.mu.Unlock()
	case overlay != OverlayNone:
		// Ignore pastes while viewing read-only overlays.
	case termFocus:
		_ = a.SendTerminalPaste(ctx, text)
	case searchEditing:
		a.mu.Lock()
		a.search.Query += strings.ReplaceAll(text, "\n", " ")
		a.recomputeSearchLocked(false)
		a.scrollToCurrentMatchLocked()
		a.syncSearchToViewLocked()
		a.mu.Unlock()
	default:
		a.mu.Lock()
		a.draftInput.SyncFrom(a.view.DraftText)
		if a.draftInput.Insert(text) {
			a.draftGen++
		}
		a.view.DraftText = a.draftInput.Value()
		a.saveViewToFocusedPaneStateLocked()
		a.mu.Unlock()
	}
}

func (a *App) appendPasteKey(ev *tcell.EventKey) {
	if ev == nil {
		return
	}
	switch ev.Key() {
	case tcell.KeyEnter:
		a.pasteBuf.WriteByte('\n')
		a.pastePrevCR = true
	case tcell.KeyCtrlJ:
		if a.pastePrevCR {
			a.pastePrevCR = false
			return
		}
		a.pasteBuf.WriteByte('\n')
	case tcell.KeyTab:
		a.pasteBuf.WriteByte('\t')
		a.pastePrevCR = false
	case tcell.KeyRune:
		a.pasteBuf.WriteString(ev.Str())
		a.pastePrevCR = false
	default:
		a.pastePrevCR = false
	}
}
