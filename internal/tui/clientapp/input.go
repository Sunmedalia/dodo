package clientapp

import (
	"context"
	"fmt"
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

// Keep the original target across background refreshes and list reordering.
type promptBinding struct {
	runID    string
	gate     appport.GateSummary
	treeHash string
	lines    []string
	scroll   int
}

func (a *App) openPrompt(action, title string, binding promptBinding) {
	if a.screen != nil && len(binding.lines) > 0 {
		w, _ := a.screen.Size()
		binding.lines = wrapPromptLines(binding.lines, max(1, min(w-4, 72)-2))
	}
	a.mu.Lock()
	a.prompt = binding
	a.view.Overlay = OverlayPrompt
	a.view.PromptAction = action
	a.view.PromptTitle = title
	a.view.PromptValue = ""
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

	// 3. Global Alt-modified BSP / tab shortcuts.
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
		}
	}

	// 4. Global control keys.
	switch ev.Key() {
	case tcell.KeyCtrlC, tcell.KeyCtrlQ:
		return true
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
		if activeView == ViewAgent || activeView == ViewWorkbench {
			a.ToggleLatestBlock()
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
		if draftEmpty && (activeView == ViewTerminal || (activeView == ViewWorkbench && focusedIsTerminal)) {
			a.EnterTerminalFocus()
			return false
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
		a.draftInput.Insert(str)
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
	case "[":
		a.cycleWorkspace(ctx, -1)
		return true
	case "]":
		a.cycleWorkspace(ctx, 1)
		return true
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
		switch str {
		case "c":
			a.openPrompt("create_group", "New Group Name", promptBinding{})
			return true
		case "p":
			a.openPrompt("post_group", "Message to Group", promptBinding{})
			return true
		case "r":
			_ = a.RefreshGroups(ctx)
			return true
		}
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

	if len(a.AgentSnapshot().Permissions) > 0 {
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
	return false
}

func (a *App) moveSelection(ctx context.Context, delta int) {
	groupChanged := false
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
	case ViewInbox:
		if n := len(a.inbox.Messages); n > 0 {
			a.view.SelectedInboxIdx = max(0, min(n-1, a.view.SelectedInboxIdx+delta))
		}
	case ViewGroups:
		if n := len(a.groups); n > 0 {
			next := max(0, min(n-1, a.view.SelectedGroupIdx+delta))
			if next != a.view.SelectedGroupIdx {
				a.view.SelectedGroupIdx = next
				groupChanged = true
			}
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
	if groupChanged {
		a.loadSelectedGroupDetail(ctx)
	}
}

func (a *App) handleOverlayKey(ctx context.Context, overlay OverlayMode, ev *tcell.EventKey) {
	if ev.Key() == tcell.KeyEscape || ev.Key() == tcell.KeyCtrlQ {
		a.mu.Lock()
		a.view.Overlay = OverlayNone
		a.prompt = promptBinding{}
		a.mu.Unlock()
		return
	}
	switch overlay {
	case OverlayPalette:
		a.mu.Lock()
		q := a.view.PaletteQuery
		idx := a.view.PaletteIdx
		a.mu.Unlock()
		cmds := a.filteredPaletteCommands(q)
		switch ev.Key() {
		case tcell.KeyUp:
			if idx > 0 {
				idx--
			}
		case tcell.KeyDown:
			if idx+1 < len(cmds) {
				idx++
			}
		case tcell.KeyBackspace:
			if len(q) > 0 {
				rs := []rune(q)
				q = string(rs[:len(rs)-1])
				idx = 0
			}
		case tcell.KeyEnter:
			a.mu.Lock()
			a.view.Overlay = OverlayNone
			a.mu.Unlock()
			if idx >= 0 && idx < len(cmds) {
				cmds[idx].Run(ctx)
			}
			return
		case tcell.KeyRune:
			q += ev.Str()
			idx = 0
		}
		a.mu.Lock()
		a.view.PaletteQuery = q
		a.view.PaletteIdx = idx
		a.mu.Unlock()
	case OverlayPrompt:
		switch ev.Key() {
		case tcell.KeyUp, tcell.KeyDown, tcell.KeyPgUp, tcell.KeyPgDn:
			step := 1
			if ev.Key() == tcell.KeyPgUp || ev.Key() == tcell.KeyPgDn {
				step = 8
			}
			if ev.Key() == tcell.KeyUp || ev.Key() == tcell.KeyPgUp {
				step = -step
			}
			a.mu.Lock()
			a.prompt.scroll = max(0, min(len(a.prompt.lines)-1, a.prompt.scroll+step))
			a.mu.Unlock()
		case tcell.KeyBackspace:
			a.mu.Lock()
			if len(a.view.PromptValue) > 0 {
				rs := []rune(a.view.PromptValue)
				a.view.PromptValue = string(rs[:len(rs)-1])
			}
			a.mu.Unlock()
		case tcell.KeyEnter:
			a.mu.Lock()
			action := a.view.PromptAction
			binding := a.prompt
			a.prompt = promptBinding{}
			val := strings.TrimSpace(a.view.PromptValue)
			a.view.Overlay = OverlayNone
			a.mu.Unlock()
			a.executePromptAction(ctx, action, val, binding)
		case tcell.KeyRune:
			a.mu.Lock()
			a.view.PromptValue += ev.Str()
			a.mu.Unlock()
		}
	case OverlayRestore:
		if ev.Key() == tcell.KeyRune && a.client.Restore != nil {
			switch ev.Str() {
			case "r":
				st, err := a.client.Restore.RetryFailedRestore(ctx)
				if err != nil {
					a.setError(err)
					return
				}
				a.mu.Lock()
				a.lastErr = ""
				a.restoreStatus = &st
				a.view.StatusNotice = "Retried failed restore items"
				a.mu.Unlock()
			case "k":
				res, err := a.client.Restore.DisposeSession(ctx, "keep")
				if err != nil {
					a.setError(err)
					return
				}
				a.mu.Lock()
				a.lastErr = ""
				a.view.StatusNotice = res.Message
				a.view.Overlay = OverlayNone
				a.mu.Unlock()
			case "b":
				res, err := a.client.Restore.DisposeSession(ctx, "backup_and_clear")
				if err != nil {
					a.setError(err)
					return
				}
				a.mu.Lock()
				a.lastErr = ""
				a.view.StatusNotice = res.Message
				a.view.Overlay = OverlayNone
				a.mu.Unlock()
			}
		}
	}
}

func (a *App) executePromptAction(ctx context.Context, action, val string, binding promptBinding) {
	switch action {
	case "new_workspace":
		if val != "" {
			_, _ = a.CreateWorkspace(ctx, val)
		}
	case "create_run":
		if val != "" {
			_, _ = a.CreateRun(ctx, val)
		}
	case "create_task":
		if val != "" {
			_, _ = a.createTask(ctx, binding.runID, val, "", "dodo")
		}
	case "verify_run":
		_, _ = a.verifyRun(ctx, binding.runID, val, val != "")
	case "integrate_run":
		if val == "yes" {
			_, _ = a.integrateRun(ctx, binding.runID, binding.treeHash)
		}
	case "resolve_gate":
		if val != "" {
			_ = a.resolveGate(ctx, binding.gate, val)
		}
	case "rename_pane":
		if val != "" {
			_ = a.RenameFocusedPane(ctx, val)
		}
	case "rename_tab":
		if val != "" {
			_ = a.RenameActiveTab(ctx, val)
		}
	case "rename_workspace":
		if val != "" {
			_ = a.RenameFocusedWorkspace(ctx, val)
		}
	case "set_model":
		if val != "" && a.client.Agent != nil {
			prov, mod := "", val
			if p, m, ok := strings.Cut(val, "/"); ok {
				prov, mod = strings.TrimSpace(p), strings.TrimSpace(m)
			}
			a.mu.RLock()
			target := a.view.FocusedPaneUID
			a.mu.RUnlock()
			if res, err := a.client.Agent.SetAgentModel(ctx, target, prov, mod); err != nil {
				a.setError(err)
			} else {
				shown := res.Model
				if shown == "" {
					shown = val
				}
				a.setNotice("Model: " + shown)
				_ = a.RefreshFocused(ctx)
			}
		}
	case "resume_session":
		if val != "" && a.client.Agent != nil {
			a.mu.RLock()
			target := a.view.FocusedPaneUID
			a.mu.RUnlock()
			if res, err := a.client.Agent.ResumeAgentSession(ctx, target, val); err != nil {
				a.setError(err)
			} else {
				msg := res.Message
				if msg == "" {
					msg = "Resumed session " + val
				}
				a.setNotice(msg)
				_ = a.RefreshFocused(ctx)
			}
		}
	case "rewind_checkpoint":
		_, _ = a.RewindFocused(ctx, val)
	case "create_group":
		if val != "" && a.client.Groups != nil {
			if _, err := a.client.Groups.CreateGroup(ctx, appport.GroupCreateRequest{Name: val}); err != nil {
				a.setError(err)
			} else {
				a.setNotice("Created group #" + val)
				_ = a.RefreshGroups(ctx)
			}
		}
	case "post_group":
		if val != "" {
			_ = a.PostSelectedGroupMessage(ctx, val)
		}
	}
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

func (a *App) drawOverlay(w, h int) {
	a.mu.RLock()
	overlay := a.view.Overlay
	pQuery := a.view.PaletteQuery
	pIdx := a.view.PaletteIdx
	prTitle := a.view.PromptTitle
	prVal := a.view.PromptValue
	binding := a.prompt
	diag := a.diagnostics
	rest := a.restoreStatus
	a.mu.RUnlock()

	if overlay == OverlayNone || w < 20 || h < 8 {
		return
	}
	bw := min(w-4, 72)
	bh := min(h-4, 16)
	box := Rect{X: (w - bw) / 2, Y: (h - bh) / 2, W: bw, H: bh}
	for y := box.Y; y < box.Y+box.H; y++ {
		for x := box.X; x < box.X+box.W; x++ {
			a.screen.Put(x, y, " ", tcell.StyleDefault)
		}
	}
	switch overlay {
	case OverlayPalette:
		inner := drawBox(a.screen, box, "Command Palette (Esc to close)", true)
		drawClippedText(a.screen, inner.X, inner.Y, inner.W, "> "+pQuery, tcell.StyleDefault.Bold(true))
		cmds := a.filteredPaletteCommands(pQuery)
		maxRows := max(1, inner.H-1)
		start := 0
		if pIdx >= maxRows {
			start = pIdx - maxRows + 1
		}
		if start > len(cmds) {
			start = len(cmds)
		}
		for i := start; i < len(cmds) && i-start < maxRows; i++ {
			c := cmds[i]
			y := inner.Y + 1 + (i - start)
			if y >= inner.Y+inner.H {
				break
			}
			st := tcell.StyleDefault
			mark := "  "
			if i == pIdx {
				mark = "▶ "
				st = st.Bold(true).Foreground(tcell.ColorAqua)
			}
			drawClippedText(a.screen, inner.X, y, inner.W, mark+c.Label, st)
		}
	case OverlayPrompt:
		inner := drawBox(a.screen, box, prTitle, true)
		drawClippedText(a.screen, inner.X, inner.Y, inner.W, "> "+prVal, tcell.StyleDefault.Bold(true))
		hint := "Enter: confirm · Esc: cancel"
		if binding.treeHash != "" {
			hint = "Type yes to integrate · Esc: cancel"
		}
		if len(binding.lines) > inner.H-2 {
			hint += " · ↑/↓ scroll"
		}
		drawClippedText(a.screen, inner.X, inner.Y+1, inner.W, hint, tcell.StyleDefault.Dim(true))
		for i, line := range binding.lines[binding.scroll:] {
			if i >= inner.H-2 {
				break
			}
			drawClippedText(a.screen, inner.X, inner.Y+2+i, inner.W, line, tcell.StyleDefault)
		}
	case OverlayDiagnostics:
		inner := drawBox(a.screen, box, "Diagnostics Summary (Esc to close)", true)
		if diag == nil {
			drawClippedText(a.screen, inner.X, inner.Y, inner.W, "No diagnostics data", tcell.StyleDefault)
			return
		}
		lines := []string{
			fmt.Sprintf("Version: %s (%s) · Daemon: %s · Project: %s", diag.Version, diag.BuildID, diag.DaemonID, diag.ProjectName),
			fmt.Sprintf("Workspaces: %d · EventSeq: %d · SeqGaps: %d · DaemonChanges: %d", diag.Workspaces, diag.Events.CurrentSeq, diag.Events.SeqGapCount, diag.Events.DaemonChangeCount),
			fmt.Sprintf("Restore: ok=%d skipped=%d failed=%d pauseAutoSave=%v", diag.Session.RestoreSucceeded, diag.Session.RestoreSkipped, diag.Session.RestoreFailed, diag.Session.PauseAutoSave),
			fmt.Sprintf("Inbox: total=%d unread=%d pendingRetries=%d", diag.Inbox.TotalMessages, diag.Inbox.UnreadCount, len(diag.Inbox.PendingScheduleRetries)),
			fmt.Sprintf("Orchestration: activeRuns=%d pendingNotices=%v blockedTasks=%d", diag.Orchestration.ActiveRuns, diag.Orchestration.PendingNotices, len(diag.Orchestration.BlockedTasks)),
		}
		for i, ln := range lines {
			if inner.Y+i >= inner.Y+inner.H {
				break
			}
			drawClippedText(a.screen, inner.X, inner.Y+i, inner.W, ln, tcell.StyleDefault)
		}
	case OverlayRestore:
		inner := drawBox(a.screen, box, "Session Restore Report (r:retry k:keep b:backup+clear Esc:close)", true)
		if rest == nil {
			drawClippedText(a.screen, inner.X, inner.Y, inner.W, "No restore report available", tcell.StyleDefault)
			return
		}
		y := inner.Y
		drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("Snapshot: %s (pauseAutoSave=%v)", rest.Path, rest.PauseAutoSave), tcell.StyleDefault.Bold(true))
		y++
		if rest.Report != nil {
			drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("Succeeded=%d Skipped=%d Failed=%d NeedsVerifyWorkers=%d",
				rest.Report.Succeeded, rest.Report.Skipped, rest.Report.Failed, rest.Report.NeedsVerifyWorkers), tcell.StyleDefault)
			y++
			for _, it := range rest.Report.Items {
				if y >= inner.Y+inner.H {
					break
				}
				drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("[%s] %s · %s (%s)", it.Status, it.Category, it.Label, it.Detail), tcell.StyleDefault.Dim(true))
				y++
			}
		}
	}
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
	default:
		a.mu.Lock()
		a.draftInput.SyncFrom(a.view.DraftText)
		a.draftInput.Insert(text)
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
