package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// ViewMode selects which structured panel is displayed by the independent client.
type ViewMode string

const (
	ViewAgent    ViewMode = "agent"
	ViewReview   ViewMode = "review"
	ViewTasks    ViewMode = "tasks"
	ViewTerminal ViewMode = "terminal"
)

// LocalViewState holds per-client presentation state isolated strictly to this
// client instance (never shared with other connected clients).
type LocalViewState struct {
	ClientID           string
	ActiveView         ViewMode
	FocusedWorkspaceID int
	FocusedPaneUID     string
	ScrollOffset       int
	DraftText          string
	SelectedReviewIdx  int
	SelectedRunIdx     int
	LastEventSeq       uint64
	DaemonID           string
	ResyncCount        int
	StatusNotice       string
}

// Options configures an independent structured TUI client.
type Options struct {
	ClientID string
	Client   appport.WorkbenchClient
	Screen   tcell.Screen
}

// App is a standalone structured TUI client that depends strictly on
// internal/appport interfaces and tcell/v3, with ZERO compile or runtime
// dependencies on internal/core or internal/agent implementations.
type App struct {
	client appport.WorkbenchClient
	screen tcell.Screen

	mu        sync.RWMutex
	view      LocalViewState
	workspace appport.WorkspaceSnapshot
	agent     appport.AgentTranscriptSnapshot
	review    appport.ReviewSnapshot
	runs      []appport.RunSummary
	terminal  appport.TerminalCapture
	lastErr   string
}

// New constructs an independent structured TUI client.
func New(opts Options) *App {
	cid := strings.TrimSpace(opts.ClientID)
	if cid == "" {
		cid = "dodo-tui"
	}
	return &App{
		client: opts.Client,
		screen: opts.Screen,
		view: LocalViewState{
			ClientID:   cid,
			ActiveView: ViewAgent,
		},
	}
}

// ViewState returns a thread-safe copy of this client's isolated local state.
func (a *App) ViewState() LocalViewState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.view
}

// SetDraft updates this client's uncommitted prompt draft without touching other clients.
func (a *App) SetDraft(text string) {
	a.mu.Lock()
	a.view.DraftText = text
	a.mu.Unlock()
}

// SetScroll updates this client's local scroll offset independently of other clients.
func (a *App) SetScroll(offset int) {
	if offset < 0 {
		offset = 0
	}
	a.mu.Lock()
	a.view.ScrollOffset = offset
	a.mu.Unlock()
}

// SetView switches the active panel ("agent" | "review" | "tasks" | "terminal").
func (a *App) SetView(mode ViewMode) {
	a.mu.Lock()
	a.view.ActiveView = mode
	a.mu.Unlock()
}

// SelectWorkspace switches this client's focused workspace & pane locally without
// disturbing another client's focus.
func (a *App) SelectWorkspace(ctx context.Context, workspaceID int) error {
	a.mu.Lock()
	var targetPaneUID string
	for _, ws := range a.workspace.Workspaces {
		if ws.ID == workspaceID {
			targetPaneUID = ws.ActivePaneUID
			break
		}
	}
	if targetPaneUID == "" {
		for _, p := range a.workspace.Panes {
			if p.WorkspaceID == workspaceID && p.Kind == "agent" {
				targetPaneUID = p.UID
				break
			}
		}
	}
	a.view.FocusedWorkspaceID = workspaceID
	if targetPaneUID != "" {
		a.view.FocusedPaneUID = targetPaneUID
	}
	a.view.ScrollOffset = 0
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// Refresh fetches a complete structured snapshot of workspaces, the focused
// agent pane, review files, and orchestration tasks.
func (a *App) Refresh(ctx context.Context) error {
	if a.client.Queries == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace query port unavailable")
	}
	snap, err := a.client.Queries.ListWorkspaces(ctx)
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.workspace = snap
	if snap.DaemonID != "" {
		a.view.DaemonID = snap.DaemonID
	}
	wsExists := false
	for _, ws := range snap.Workspaces {
		if ws.ID == a.view.FocusedWorkspaceID {
			wsExists = true
			break
		}
	}
	if !wsExists {
		a.view.FocusedWorkspaceID = snap.ActiveWorkspaceID
		if a.view.FocusedWorkspaceID == 0 && len(snap.Workspaces) > 0 {
			a.view.FocusedWorkspaceID = snap.Workspaces[0].ID
		}
		a.view.FocusedPaneUID = ""
		a.view.ScrollOffset = 0
	}
	paneExists := false
	if a.view.FocusedPaneUID != "" {
		for _, p := range snap.Panes {
			if p.UID == a.view.FocusedPaneUID && (a.view.FocusedWorkspaceID == 0 || p.WorkspaceID == a.view.FocusedWorkspaceID) {
				paneExists = true
				break
			}
		}
	}
	if !paneExists {
		a.view.FocusedPaneUID = ""
		for _, ws := range snap.Workspaces {
			if ws.ID == a.view.FocusedWorkspaceID && ws.ActivePaneUID != "" {
				a.view.FocusedPaneUID = ws.ActivePaneUID
				break
			}
		}
		if a.view.FocusedPaneUID == "" && snap.ActivePaneUID != "" && a.view.FocusedWorkspaceID == snap.ActiveWorkspaceID {
			a.view.FocusedPaneUID = snap.ActivePaneUID
		}
		if a.view.FocusedPaneUID == "" {
			for _, p := range snap.Panes {
				if p.WorkspaceID == a.view.FocusedWorkspaceID && p.Kind == "agent" {
					a.view.FocusedPaneUID = p.UID
					break
				}
			}
		}
		if a.view.FocusedPaneUID == "" {
			for _, p := range snap.Panes {
				if p.Kind == "agent" {
					a.view.FocusedPaneUID = p.UID
					a.view.FocusedWorkspaceID = p.WorkspaceID
					break
				}
			}
		}
		if a.view.FocusedPaneUID == "" && len(snap.Panes) > 0 {
			a.view.FocusedPaneUID = snap.Panes[0].UID
			a.view.FocusedWorkspaceID = snap.Panes[0].WorkspaceID
		}
	}
	a.lastErr = ""
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// RefreshFocused reloads the focused agent transcript, review queue, and tasks.
func (a *App) RefreshFocused(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	wsID := a.view.FocusedWorkspaceID
	activeView := a.view.ActiveView
	a.mu.RUnlock()

	if a.client.Agent != nil {
		target := paneUID
		if target == "" {
			target = "agent"
		}
		if agSnap, err := a.client.Agent.AgentSnapshot(callCtx, target); err == nil {
			a.mu.Lock()
			a.agent = agSnap
			if agSnap.PaneUID != "" && a.view.FocusedPaneUID == "" {
				a.view.FocusedPaneUID = agSnap.PaneUID
			}
			if a.view.ScrollOffset > len(agSnap.Items) {
				a.view.ScrollOffset = len(agSnap.Items)
			}
			a.mu.Unlock()
		}
	}
	if a.client.Review != nil && wsID > 0 {
		if revSnap, err := a.client.Review.ListReviewFiles(callCtx, wsID); err == nil {
			a.mu.Lock()
			a.review = revSnap
			if len(revSnap.Files) == 0 {
				a.view.SelectedReviewIdx = 0
			} else if a.view.SelectedReviewIdx >= len(revSnap.Files) {
				a.view.SelectedReviewIdx = len(revSnap.Files) - 1
			}
			a.mu.Unlock()
		}
	}
	if a.client.Tasks != nil {
		if runs, err := a.client.Tasks.ListRuns(callCtx); err == nil {
			a.mu.Lock()
			a.runs = runs
			if len(runs) == 0 {
				a.view.SelectedRunIdx = 0
			} else if a.view.SelectedRunIdx >= len(runs) {
				a.view.SelectedRunIdx = len(runs) - 1
			}
			a.mu.Unlock()
		}
	}
	if activeView == ViewTerminal && a.client.Terminal != nil && paneUID != "" {
		if capSnap, err := a.client.Terminal.CapturePane(callCtx, paneUID, 40); err == nil {
			a.mu.Lock()
			a.terminal = capSnap
			a.mu.Unlock()
		}
	}
	return nil
}

// CancelFocused cancels the active turn on the focused Agent pane.
func (a *App) CancelFocused(ctx context.Context) error {
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	a.mu.RLock()
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if target == "" {
		target = "agent"
	}
	if err := a.client.Agent.CancelAgent(ctx, target); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Cancel requested"
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// SubmitDraft sends the client's local draft text to the focused Agent pane
// and clears the draft on success.
func (a *App) SubmitDraft(ctx context.Context) error {
	a.mu.RLock()
	draft := strings.TrimSpace(a.view.DraftText)
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if draft == "" {
		return nil
	}
	if a.client.Agent == nil {
		return appport.NewError(appport.CodeUnavailable, "agent port unavailable")
	}
	if target == "" {
		target = "agent"
	}
	if err := a.client.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target: target,
		Prompt: draft,
	}); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.DraftText = ""
	a.view.StatusNotice = "Prompt sent"
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// ResolveTopPermission resolves the first pending permission on the focused
// agent pane using this client's ClientID for multi-client deduplication.
func (a *App) ResolveTopPermission(ctx context.Context, decision string) (appport.ApprovalResult, error) {
	if a.client.Approvals == nil {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeUnavailable, "approval port unavailable")
	}
	a.mu.RLock()
	clientID := a.view.ClientID
	target := a.view.FocusedPaneUID
	var permID string
	if len(a.agent.Permissions) > 0 {
		permID = a.agent.Permissions[0].ID
	}
	a.mu.RUnlock()
	if permID == "" {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "no pending permission")
	}

	res, err := a.client.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		Target:       target,
		PermissionID: permID,
		Decision:     decision,
		ClientID:     clientID,
	})
	if err != nil {
		if appport.IsCode(err, appport.CodeAlreadyResolved) {
			a.mu.Lock()
			a.lastErr = ""
			a.view.StatusNotice = "Already resolved by " + res.ResolvedBy
			a.mu.Unlock()
			_ = a.RefreshFocused(ctx)
			return res, err
		}
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Permission " + decision
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// DecideSelectedReview accepts or rejects the selected review file using its
// snapshot revision and disk SHA-256 precondition so stale edits are caught.
func (a *App) DecideSelectedReview(ctx context.Context, action string) (appport.ReviewDecisionResult, error) {
	if a.client.Review == nil {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeUnavailable, "review port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	idx := a.view.SelectedReviewIdx
	files := a.review.Files
	a.mu.RUnlock()
	if idx < 0 || idx >= len(files) {
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "no review file selected")
	}
	f := files[idx]
	res, err := a.client.Review.DecideReviewFile(ctx, appport.ReviewDecision{
		WorkspaceID:      wsID,
		Path:             f.Path,
		Action:           action,
		ExpectedRevision: f.Revision,
		ExpectedHash:     f.ContentHash,
	})
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = fmt.Sprintf("Review %s: %s", action, f.RelPath)
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// ApplyEvent processes one EventEnvelope from SubscribeEvents, updating LastSeq
// and triggering a full snapshot Refresh whenever ResyncRequired or daemon
// instance changes are signaled.
func (a *App) ApplyEvent(ctx context.Context, ev appport.EventEnvelope) error {
	a.mu.Lock()
	needResync := ev.ResyncRequired
	daemonChanged := false
	if ev.DaemonID != "" {
		if a.view.DaemonID == "" {
			a.view.DaemonID = ev.DaemonID
		} else if ev.DaemonID != a.view.DaemonID {
			daemonChanged = true
			needResync = true
			a.view.DaemonID = ev.DaemonID
		}
	}
	if daemonChanged || (ev.ResyncRequired && ev.Seq > 0) {
		a.view.LastEventSeq = ev.Seq
	} else if ev.Seq > a.view.LastEventSeq {
		a.view.LastEventSeq = ev.Seq
	}
	if needResync {
		a.view.ResyncCount++
		reason := ev.ResyncReason
		if reason == "" && daemonChanged {
			reason = "daemon_changed"
		}
		a.view.StatusNotice = "Resynced: " + reason
	}
	a.mu.Unlock()

	if needResync || strings.HasPrefix(ev.Type, "workspace.") || strings.HasPrefix(ev.Type, "pane.") {
		return a.Refresh(ctx)
	}
	if strings.HasPrefix(ev.Type, "agent.") || strings.HasPrefix(ev.Type, "review.") || strings.HasPrefix(ev.Type, "task.") {
		return a.RefreshFocused(ctx)
	}
	return nil
}

// AgentSnapshot returns the latest cached AgentTranscriptSnapshot.
func (a *App) AgentSnapshot() appport.AgentTranscriptSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.agent
}

// ReviewSnapshot returns the latest cached ReviewSnapshot.
func (a *App) ReviewSnapshot() appport.ReviewSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.review
}

// Draw renders the structured client state onto the configured tcell.Screen.
func (a *App) Draw() {
	if a.screen == nil {
		return
	}
	a.mu.RLock()
	view := a.view
	ws := a.workspace
	ag := a.agent
	rev := a.review
	runs := a.runs
	term := a.terminal
	lastErr := a.lastErr
	a.mu.RUnlock()

	w, h := a.screen.Size()
	a.screen.Clear()
	putLine := func(y int, text string, style tcell.Style) {
		if y < 0 || y >= h {
			return
		}
		x := 0
		g := uniseg.NewGraphemes(text)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = " "
			}
			for _, r := range str {
				if r < 32 || r == 127 {
					str = " "
					break
				}
			}
			gw := g.Width()
			if gw < 1 {
				gw = 1
			}
			if x+gw > w {
				break
			}
			a.screen.Put(x, y, str, style)
			x += gw
		}
	}

	hdrStyle := tcell.StyleDefault.Bold(true)
	header := fmt.Sprintf("dodo-tui [%s] · view:%s · ws:%d · daemon:%s · seq:%d",
		view.ClientID, view.ActiveView, view.FocusedWorkspaceID, view.DaemonID, view.LastEventSeq)
	putLine(0, header, hdrStyle)

	var wsLabels []string
	for _, item := range ws.Workspaces {
		mark := " "
		if item.ID == view.FocusedWorkspaceID {
			mark = "*"
		}
		branch := ""
		if item.Branch != "" {
			branch = " (" + item.Branch + ")"
		}
		wsLabels = append(wsLabels, fmt.Sprintf("[%s%d:%s%s]", mark, item.ID, item.Title, branch))
	}
	putLine(1, "Workspaces: "+strings.Join(wsLabels, " "), tcell.StyleDefault)

	y := 3
	switch view.ActiveView {
	case ViewAgent:
		putLine(y, fmt.Sprintf("Agent %s (%s) state=%s items=%d perms=%d", ag.Model, ag.Mode, ag.State, len(ag.Items), len(ag.Permissions)), hdrStyle)
		y++
		for _, p := range ag.Permissions {
			putLine(y, fmt.Sprintf("[PERMISSION %s] %s (%s) — y:once a:always n:deny", p.ID, p.Title, p.ToolName), tcell.StyleDefault.Bold(true))
			y++
		}
		start := view.ScrollOffset
		if start > len(ag.Items) {
			start = len(ag.Items)
		}
		for i := start; i < len(ag.Items) && y < h-2; i++ {
			it := ag.Items[i]
			putLine(y, fmt.Sprintf("%s: %s", it.Kind, strings.ReplaceAll(it.Text, "\n", " ")), tcell.StyleDefault)
			y++
		}
	case ViewReview:
		putLine(y, fmt.Sprintf("Review files (%d) — a:accept r:reject", len(rev.Files)), hdrStyle)
		y++
		for i, f := range rev.Files {
			if y >= h-2 {
				break
			}
			cur := "  "
			if i == view.SelectedReviewIdx {
				cur = "> "
			}
			putLine(y, fmt.Sprintf("%s%s [%s +%d/-%d]", cur, f.RelPath, f.Status, f.Added, f.Removed), tcell.StyleDefault)
			y++
		}
	case ViewTasks:
		putLine(y, fmt.Sprintf("Orchestration runs (%d)", len(runs)), hdrStyle)
		y++
		for i, r := range runs {
			if y >= h-2 {
				break
			}
			cur := "  "
			if i == view.SelectedRunIdx {
				cur = "> "
			}
			putLine(y, fmt.Sprintf("%s%s · %s [%s] (%d tasks)", cur, r.ID, r.Title, r.Status, len(r.Tasks)), tcell.StyleDefault)
			y++
		}
	case ViewTerminal:
		putLine(y, "Terminal capture", hdrStyle)
		y++
		for _, ln := range term.Lines {
			if y >= h-2 {
				break
			}
			putLine(y, ln, tcell.StyleDefault)
			y++
		}
	}

	if h >= 2 {
		putLine(h-2, "Draft> "+view.DraftText, tcell.StyleDefault)
	}
	status := view.StatusNotice
	if lastErr != "" {
		status = "Error: " + lastErr
	}
	if h >= 1 {
		putLine(h-1, "1:Agent 2:Review 3:Tasks 4:Term | [/]:WS | Ctrl+X:Cancel | Ctrl+R:Refresh | Ctrl+Q:Quit | "+status, tcell.StyleDefault)
	}
	a.screen.Show()
}

// Run executes the interactive event loop until ctx cancels or the user quits.
// All tcell.Screen mutations occur exclusively on Run's main goroutine.
func (a *App) Run(ctx context.Context) error {
	if a.screen == nil {
		return appport.NewError(appport.CodeInvalidArgument, "screen is required")
	}
	if err := a.Refresh(ctx); err != nil {
		return err
	}
	a.Draw()

	var (
		evCh             <-chan appport.EventEnvelope
		unsub            func()
		reconnectTimer   *time.Timer
		reconnectCh      <-chan time.Time
		reconnectBackoff = 250 * time.Millisecond
		disconnected     bool
	)
	const maxBackoff = 5 * time.Second

	stopReconnect := func() {
		if reconnectTimer != nil {
			if !reconnectTimer.Stop() {
				select {
				case <-reconnectTimer.C:
				default:
				}
			}
			reconnectTimer = nil
			reconnectCh = nil
		}
	}
	defer func() {
		stopReconnect()
		if unsub != nil {
			unsub()
		}
	}()

	scheduleReconnect := func(err error) {
		if a.client.Events == nil {
			return
		}
		disconnected = true
		if unsub != nil {
			unsub()
			unsub = nil
		}
		evCh = nil
		a.mu.Lock()
		a.view.StatusNotice = "Disconnected; reconnecting..."
		if err != nil {
			a.lastErr = err.Error()
		}
		a.mu.Unlock()
		stopReconnect()
		reconnectTimer = time.NewTimer(reconnectBackoff)
		reconnectCh = reconnectTimer.C
		reconnectBackoff *= 2
		if reconnectBackoff > maxBackoff {
			reconnectBackoff = maxBackoff
		}
	}

	subscribe := func() bool {
		if a.client.Events == nil {
			return false
		}
		vs := a.ViewState()
		ch, cancel, err := a.client.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
			SinceSeq:         vs.LastEventSeq,
			ExpectedDaemonID: vs.DaemonID,
			Replay:           true,
		})
		if err != nil {
			scheduleReconnect(err)
			return false
		}
		evCh = ch
		unsub = cancel
		reconnectBackoff = 250 * time.Millisecond
		if disconnected {
			disconnected = false
			a.mu.Lock()
			a.view.StatusNotice = "Reconnected"
			a.lastErr = ""
			a.mu.Unlock()
			_ = a.Refresh(ctx)
		}
		return true
	}

	if a.client.Events != nil {
		if !subscribe() {
			a.Draw()
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-reconnectCh:
			reconnectCh = nil
			reconnectTimer = nil
			subscribe()
			a.Draw()
		case ev, ok := <-evCh:
			if !ok {
				scheduleReconnect(nil)
				a.Draw()
				continue
			}
			_ = a.ApplyEvent(ctx, ev)
			a.Draw()
		case ev, ok := <-a.screen.EventQ():
			if !ok {
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				a.screen.Sync()
				a.Draw()
			case *tcell.EventKey:
				if quit := a.handleKey(ctx, e); quit {
					return nil
				}
				a.Draw()
			}
		}
	}
}

func (a *App) cycleWorkspace(ctx context.Context, delta int) {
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

func (a *App) handleKey(ctx context.Context, ev *tcell.EventKey) bool {
	switch ev.Key() {
	case tcell.KeyCtrlC, tcell.KeyCtrlQ:
		return true
	case tcell.KeyCtrlR:
		_ = a.Refresh(ctx)
		return false
	case tcell.KeyCtrlX:
		_ = a.CancelFocused(ctx)
		return false
	case tcell.KeyUp:
		a.mu.Lock()
		switch a.view.ActiveView {
		case ViewAgent:
			if a.view.ScrollOffset > 0 {
				a.view.ScrollOffset--
			}
		case ViewReview:
			if a.view.SelectedReviewIdx > 0 {
				a.view.SelectedReviewIdx--
			}
		case ViewTasks:
			if a.view.SelectedRunIdx > 0 {
				a.view.SelectedRunIdx--
			}
		}
		a.mu.Unlock()
		return false
	case tcell.KeyDown:
		a.mu.Lock()
		switch a.view.ActiveView {
		case ViewAgent:
			if a.view.ScrollOffset+1 < len(a.agent.Items) {
				a.view.ScrollOffset++
			}
		case ViewReview:
			if a.view.SelectedReviewIdx+1 < len(a.review.Files) {
				a.view.SelectedReviewIdx++
			}
		case ViewTasks:
			if a.view.SelectedRunIdx+1 < len(a.runs) {
				a.view.SelectedRunIdx++
			}
		}
		a.mu.Unlock()
		return false
	case tcell.KeyEnter:
		_ = a.SubmitDraft(ctx)
		return false
	case tcell.KeyBackspace:
		a.mu.Lock()
		if len(a.view.DraftText) > 0 {
			rs := []rune(a.view.DraftText)
			a.view.DraftText = string(rs[:len(rs)-1])
		}
		a.mu.Unlock()
		return false
	case tcell.KeyRune:
		str := ev.Str()
		if a.ViewState().DraftText == "" {
			switch str {
			case "1":
				a.SetView(ViewAgent)
				return false
			case "2":
				a.SetView(ViewReview)
				return false
			case "3":
				a.SetView(ViewTasks)
				return false
			case "4":
				a.SetView(ViewTerminal)
				_ = a.RefreshFocused(ctx)
				return false
			case "[":
				a.cycleWorkspace(ctx, -1)
				return false
			case "]":
				a.cycleWorkspace(ctx, 1)
				return false
			case "y":
				if len(a.AgentSnapshot().Permissions) > 0 {
					_, _ = a.ResolveTopPermission(ctx, "allow_once")
					return false
				}
			case "a":
				if a.ViewState().ActiveView == ViewReview {
					_, _ = a.DecideSelectedReview(ctx, "accept")
					return false
				}
				if len(a.AgentSnapshot().Permissions) > 0 {
					_, _ = a.ResolveTopPermission(ctx, "allow_always")
					return false
				}
			case "n":
				if len(a.AgentSnapshot().Permissions) > 0 {
					_, _ = a.ResolveTopPermission(ctx, "reject")
					return false
				}
			case "r":
				if a.ViewState().ActiveView == ViewReview {
					_, _ = a.DecideSelectedReview(ctx, "reject")
					return false
				}
			}
		}
		a.mu.Lock()
		a.view.DraftText += str
		a.mu.Unlock()
	}
	return false
}

func (a *App) setError(err error) {
	a.mu.Lock()
	if err != nil {
		a.lastErr = err.Error()
	} else {
		a.lastErr = ""
	}
	a.mu.Unlock()
}
