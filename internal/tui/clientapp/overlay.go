package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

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
				a.setToastLocked("Retried failed restore items")
				a.mu.Unlock()
			case "k":
				res, err := a.client.Restore.DisposeSession(ctx, "keep")
				if err != nil {
					a.setError(err)
					return
				}
				a.mu.Lock()
				a.lastErr = ""
				a.setToastLocked(res.Message)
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
				a.setToastLocked(res.Message)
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
	default:
		a.executeDomainPromptAction(ctx, action, val)
	}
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
	th := a.theme
	a.mu.RUnlock()

	if overlay == OverlayNone || w < 20 || h < 8 {
		return
	}
	if th.Name == "" {
		th = DarkTheme()
	}
	bw := min(w-4, 72)
	bh := min(h-4, 16)
	box := Rect{X: (w - bw) / 2, Y: (h - bh) / 2, W: bw, H: bh}
	for y := box.Y; y < box.Y+box.H; y++ {
		for x := box.X; x < box.X+box.W; x++ {
			a.screen.Put(x, y, " ", th.OverlayBG)
		}
	}
	switch overlay {
	case OverlayPalette:
		inner := drawBox(a.screen, box, "Command Palette (Esc to close)", true, th)
		drawClippedText(a.screen, inner.X, inner.Y, inner.W, "> "+pQuery, th.OverlayBG.Bold(true))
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
			st := th.OverlayBG
			mark := "  "
			if i == pIdx {
				mark = "▶ "
				st = th.OverlaySelection
			}
			drawClippedText(a.screen, inner.X, y, inner.W, mark+c.Label, st)
		}
	case OverlayPrompt:
		inner := drawBox(a.screen, box, prTitle, true, th)
		drawClippedText(a.screen, inner.X, inner.Y, inner.W, "> "+prVal, th.OverlayBG.Bold(true))
		hint := "Enter: confirm · Esc: cancel"
		if binding.treeHash != "" {
			hint = "Type yes to integrate · Esc: cancel"
		}
		if len(binding.lines) > inner.H-2 {
			hint += " · ↑/↓ scroll"
		}
		drawClippedText(a.screen, inner.X, inner.Y+1, inner.W, hint, th.Muted)
		for i, line := range binding.lines[binding.scroll:] {
			if i >= inner.H-2 {
				break
			}
			drawClippedText(a.screen, inner.X, inner.Y+2+i, inner.W, line, th.OverlayBG)
		}
	case OverlayDiagnostics:
		inner := drawBox(a.screen, box, "Diagnostics Summary (Esc to close)", true, th)
		if diag == nil {
			drawClippedText(a.screen, inner.X, inner.Y, inner.W, "No diagnostics data", th.OverlayBG)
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
			drawClippedText(a.screen, inner.X, inner.Y+i, inner.W, ln, th.OverlayBG)
		}
	case OverlayRestore:
		inner := drawBox(a.screen, box, "Session Restore Report (r:retry k:keep b:backup+clear Esc:close)", true, th)
		if rest == nil {
			drawClippedText(a.screen, inner.X, inner.Y, inner.W, "No restore report available", th.OverlayBG)
			return
		}
		y := inner.Y
		drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("Snapshot: %s (pauseAutoSave=%v)", rest.Path, rest.PauseAutoSave), th.OverlayBG.Bold(true))
		y++
		if rest.Report != nil {
			drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("Succeeded=%d Skipped=%d Failed=%d NeedsVerifyWorkers=%d",
				rest.Report.Succeeded, rest.Report.Skipped, rest.Report.Failed, rest.Report.NeedsVerifyWorkers), th.OverlayBG)
			y++
			for _, it := range rest.Report.Items {
				if y >= inner.Y+inner.H {
					break
				}
				drawClippedText(a.screen, inner.X, y, inner.W, fmt.Sprintf("[%s] %s · %s (%s)", it.Status, it.Category, it.Label, it.Detail), th.Muted)
				y++
			}
		}
	}
}
