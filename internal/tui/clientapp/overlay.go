package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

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

// overlayController owns modal overlays (command palette, text prompt,
// diagnostics, and restore report), depending strictly on appport.DiagnosticsPort
// and appport.SessionRestorePort.
type overlayController struct {
	mu            sync.RWMutex
	diagPort      appport.DiagnosticsPort
	restorePort   appport.SessionRestorePort
	palette       *paletteController
	cb            viewCallbacks
	onPromptExec  func(ctx context.Context, action, val string, binding promptBinding)
	mode          OverlayMode
	paletteQuery  string
	paletteIdx    int
	promptAction  string
	promptTitle   string
	promptValue   string
	prompt        promptBinding
	diagnostics   *appport.DiagnosticsSummary
	restoreStatus *appport.RestoreStatus
}

func newOverlayController(
	diag appport.DiagnosticsPort,
	restore appport.SessionRestorePort,
	palette *paletteController,
	cb viewCallbacks,
	onPromptExec func(ctx context.Context, action, val string, binding promptBinding),
) *overlayController {
	return &overlayController{
		diagPort:     diag,
		restorePort:  restore,
		palette:      palette,
		cb:           cb,
		onPromptExec: onPromptExec,
	}
}

// Mode returns the currently active OverlayMode.
func (o *overlayController) Mode() OverlayMode {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.mode
}

// SetMode explicitly sets the active overlay mode.
func (o *overlayController) SetMode(mode OverlayMode) {
	o.mu.Lock()
	o.mode = mode
	if mode == OverlayNone {
		o.prompt = promptBinding{}
	}
	o.mu.Unlock()
}

// Close dismisses any active modal overlay.
func (o *overlayController) Close() {
	o.SetMode(OverlayNone)
}

// ApplyToViewState copies overlay state fields onto a LocalViewState snapshot.
func (o *overlayController) ApplyToViewState(v *LocalViewState) {
	o.mu.RLock()
	v.Overlay = o.mode
	v.PaletteQuery = o.paletteQuery
	v.PaletteIdx = o.paletteIdx
	v.PromptAction = o.promptAction
	v.PromptTitle = o.promptTitle
	v.PromptValue = o.promptValue
	o.mu.RUnlock()
}

// OpenPalette opens the fuzzy command palette overlay.
func (o *overlayController) OpenPalette() {
	o.mu.Lock()
	o.mode = OverlayPalette
	o.paletteQuery = ""
	o.paletteIdx = 0
	o.mu.Unlock()
}

// OpenPrompt opens a modal prompt overlay wrapped for screenWidth.
func (o *overlayController) OpenPrompt(screenWidth int, action, title string, binding promptBinding) {
	if screenWidth > 0 && len(binding.lines) > 0 {
		binding.lines = wrapPromptLines(binding.lines, max(1, min(screenWidth-4, 72)-2))
	}
	o.mu.Lock()
	o.prompt = binding
	o.mode = OverlayPrompt
	o.promptAction = action
	o.promptTitle = title
	o.promptValue = ""
	o.mu.Unlock()
}

// OpenDiagnostics fetches a redacted DiagnosticsSummary and displays the overlay.
func (o *overlayController) OpenDiagnostics(ctx context.Context) {
	if o.diagPort == nil {
		o.cb.err(appport.NewError(appport.CodeUnavailable, "diagnostics port unavailable"))
		return
	}
	diag, err := o.diagPort.Diagnostics(ctx)
	if err != nil {
		o.cb.err(err)
		return
	}
	o.mu.Lock()
	o.diagnostics = &diag
	o.mode = OverlayDiagnostics
	o.mu.Unlock()
	o.cb.clearErr()
}

// OpenRestoreReport fetches the latest RestoreStatus and displays the overlay.
func (o *overlayController) OpenRestoreReport(ctx context.Context) {
	if o.restorePort == nil {
		o.cb.err(appport.NewError(appport.CodeUnavailable, "restore port unavailable"))
		return
	}
	st, err := o.restorePort.RestoreReport(ctx)
	if err != nil {
		o.cb.err(err)
		return
	}
	o.mu.Lock()
	o.restoreStatus = &st
	o.mode = OverlayRestore
	o.mu.Unlock()
	o.cb.clearErr()
}

// HandlePaste delivers pasted text into prompt or palette overlays if open.
// Returns true if an overlay consumed (or suppressed) the paste.
func (o *overlayController) HandlePaste(text string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch o.mode {
	case OverlayNone:
		return false
	case OverlayPrompt:
		o.promptValue += strings.ReplaceAll(text, "\n", " ")
		return true
	case OverlayPalette:
		o.paletteQuery += strings.ReplaceAll(text, "\n", " ")
		o.paletteIdx = 0
		return true
	default:
		// Ignore pastes while viewing read-only overlays.
		return true
	}
}

// HandleKey processes keyboard input when an overlay is active.
func (o *overlayController) HandleKey(ctx context.Context, ev *tcell.EventKey) bool {
	o.mu.RLock()
	overlay := o.mode
	o.mu.RUnlock()
	if overlay == OverlayNone || ev == nil {
		return false
	}
	if ev.Key() == tcell.KeyEscape || ev.Key() == tcell.KeyCtrlQ {
		o.Close()
		return true
	}
	switch overlay {
	case OverlayPalette:
		o.mu.RLock()
		q := o.paletteQuery
		idx := o.paletteIdx
		o.mu.RUnlock()
		cmds := o.palette.FilteredCommands(q)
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
			o.Close()
			if idx >= 0 && idx < len(cmds) {
				cmds[idx].Run(ctx)
			}
			return true
		case tcell.KeyRune:
			q += ev.Str()
			idx = 0
		}
		o.mu.Lock()
		o.paletteQuery = q
		o.paletteIdx = idx
		o.mu.Unlock()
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
			o.mu.Lock()
			o.prompt.scroll = max(0, min(len(o.prompt.lines)-1, o.prompt.scroll+step))
			o.mu.Unlock()
		case tcell.KeyBackspace:
			o.mu.Lock()
			if len(o.promptValue) > 0 {
				rs := []rune(o.promptValue)
				o.promptValue = string(rs[:len(rs)-1])
			}
			o.mu.Unlock()
		case tcell.KeyEnter:
			o.mu.Lock()
			action := o.promptAction
			binding := o.prompt
			o.prompt = promptBinding{}
			val := strings.TrimSpace(o.promptValue)
			o.mode = OverlayNone
			o.mu.Unlock()
			if o.onPromptExec != nil {
				o.onPromptExec(ctx, action, val, binding)
			}
		case tcell.KeyRune:
			o.mu.Lock()
			o.promptValue += ev.Str()
			o.mu.Unlock()
		}
	case OverlayRestore:
		if ev.Key() == tcell.KeyRune && o.restorePort != nil {
			switch ev.Str() {
			case "r":
				st, err := o.restorePort.RetryFailedRestore(ctx)
				if err != nil {
					o.cb.err(err)
					return true
				}
				o.mu.Lock()
				o.restoreStatus = &st
				o.mu.Unlock()
				o.cb.clearErr()
				o.cb.notice("Retried failed restore items")
			case "k":
				res, err := o.restorePort.DisposeSession(ctx, "keep")
				if err != nil {
					o.cb.err(err)
					return true
				}
				o.Close()
				o.cb.clearErr()
				o.cb.notice(res.Message)
			case "b":
				res, err := o.restorePort.DisposeSession(ctx, "backup_and_clear")
				if err != nil {
					o.cb.err(err)
					return true
				}
				o.Close()
				o.cb.clearErr()
				o.cb.notice(res.Message)
			}
		}
	}
	return true
}

// Draw renders the active modal overlay centered inside (w, h).
func (o *overlayController) Draw(scr tcell.Screen, w, h int, th Theme) {
	if scr == nil || w < 20 || h < 8 {
		return
	}
	o.mu.RLock()
	overlay := o.mode
	pQuery := o.paletteQuery
	pIdx := o.paletteIdx
	prTitle := o.promptTitle
	prVal := o.promptValue
	binding := o.prompt
	diag := o.diagnostics
	rest := o.restoreStatus
	o.mu.RUnlock()

	if overlay == OverlayNone {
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
			scr.Put(x, y, " ", th.OverlayBG)
		}
	}
	switch overlay {
	case OverlayPalette:
		inner := drawBox(scr, box, "Command Palette (Esc to close)", true, th)
		drawClippedText(scr, inner.X, inner.Y, inner.W, "> "+pQuery, th.OverlayBG.Bold(true))
		cmds := o.palette.FilteredCommands(pQuery)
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
			st, mark := th.OverlayBG, "  "
			if i == pIdx {
				mark, st = "▶ ", th.OverlaySelection
			}
			drawClippedText(scr, inner.X, y, inner.W, mark+c.Label, st)
		}
	case OverlayPrompt:
		inner := drawBox(scr, box, prTitle, true, th)
		drawClippedText(scr, inner.X, inner.Y, inner.W, "> "+prVal, th.OverlayBG.Bold(true))
		hint := "Enter: confirm · Esc: cancel"
		if binding.treeHash != "" {
			hint = "Type yes to integrate · Esc: cancel"
		}
		if len(binding.lines) > inner.H-2 {
			hint += " · ↑/↓ scroll"
		}
		drawClippedText(scr, inner.X, inner.Y+1, inner.W, hint, th.Muted)
		for i, line := range binding.lines[binding.scroll:] {
			if i >= inner.H-2 {
				break
			}
			drawClippedText(scr, inner.X, inner.Y+2+i, inner.W, line, th.OverlayBG)
		}
	case OverlayDiagnostics:
		inner := drawBox(scr, box, "Diagnostics Summary (Esc to close)", true, th)
		if diag == nil {
			drawClippedText(scr, inner.X, inner.Y, inner.W, "No diagnostics data", th.OverlayBG)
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
			drawClippedText(scr, inner.X, inner.Y+i, inner.W, ln, th.OverlayBG)
		}
	case OverlayRestore:
		inner := drawBox(scr, box, "Session Restore Report (r:retry k:keep b:backup+clear Esc:close)", true, th)
		if rest == nil {
			drawClippedText(scr, inner.X, inner.Y, inner.W, "No restore report available", th.OverlayBG)
			return
		}
		y := inner.Y
		drawClippedText(scr, inner.X, y, inner.W, fmt.Sprintf("Snapshot: %s (pauseAutoSave=%v)", rest.Path, rest.PauseAutoSave), th.OverlayBG.Bold(true))
		y++
		if rest.Report != nil {
			drawClippedText(scr, inner.X, y, inner.W, fmt.Sprintf("Succeeded=%d Skipped=%d Failed=%d NeedsVerifyWorkers=%d",
				rest.Report.Succeeded, rest.Report.Skipped, rest.Report.Failed, rest.Report.NeedsVerifyWorkers), th.OverlayBG)
			y++
			for _, it := range rest.Report.Items {
				if y >= inner.Y+inner.H {
					break
				}
				drawClippedText(scr, inner.X, y, inner.W, fmt.Sprintf("[%s] %s · %s (%s)", it.Status, it.Category, it.Label, it.Detail), th.Muted)
				y++
			}
		}
	}
}
