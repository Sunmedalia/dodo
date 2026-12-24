package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"dodo/internal/tui/composer"
	"dodo/internal/tui/md"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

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

	mu                 sync.RWMutex
	listSeq            uint64
	focusSeq           uint64
	view               LocalViewState
	draftInput         composer.TextInput
	mdRenderer         *md.Renderer
	paneStates         map[string]*PaneViewState
	workspace          appport.WorkspaceSnapshot
	agent              appport.AgentTranscriptSnapshot
	agents             map[string]appport.AgentTranscriptSnapshot
	agentLineCount     int
	agentBodyH         int
	reviewScroll       int
	reviewBodyH        int
	review             appport.ReviewSnapshot
	expandedHunks      map[string]expandedHunkContext
	runs               []appport.RunSummary
	taskScroll         int
	inbox              appport.InboxListResult
	groups             []appport.GroupSummary
	groupDetail        appport.GroupDetailResult
	terminal           appport.TerminalCapture
	terminals          map[string]appport.TerminalCapture
	termLineCount      int
	termBodyH          int
	termVTs            map[string]*clientVTBuffer
	termSyncedSizes    map[string][2]int
	pendingResizes     map[string][2]int
	resizeWakeCh       chan struct{}
	resizeWorkerActive bool
	followedPaneUID    string
	diagnostics        *appport.DiagnosticsSummary
	restoreStatus      *appport.RestoreStatus
	lastPaneRects      []PaneRect
	lastErr            string
	prompt             promptBinding

	// Bracketed paste accumulator (accessed strictly on Run's UI goroutine).
	pasteActive bool
	pastePrevCR bool
	pasteBuf    strings.Builder
}

// New constructs an independent structured TUI client.
func New(opts Options) *App {
	cid := strings.TrimSpace(opts.ClientID)
	if cid == "" {
		cid = "dodo-tui"
	}
	return &App{
		client:          opts.Client,
		screen:          opts.Screen,
		mdRenderer:      newClientMDRenderer(),
		paneStates:      make(map[string]*PaneViewState),
		agents:          make(map[string]appport.AgentTranscriptSnapshot),
		expandedHunks:   make(map[string]expandedHunkContext),
		terminals:       make(map[string]appport.TerminalCapture),
		termVTs:         make(map[string]*clientVTBuffer),
		termSyncedSizes: make(map[string][2]int),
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
	a.draftInput.SetValue(text)
	a.view.DraftText = a.draftInput.Value()
	a.saveViewToFocusedPaneStateLocked()
	a.mu.Unlock()
}

// SetScroll updates this client's local scroll offset independently of other clients.
func (a *App) SetScroll(offset int) {
	if offset < 0 {
		offset = 0
	}
	a.mu.Lock()
	a.view.ScrollOffset = offset
	a.saveViewToFocusedPaneStateLocked()
	a.mu.Unlock()
}

// SetView switches the active panel ("agent" | "review" | "tasks" | "terminal" | "workbench").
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
	var targetTabID int
	for _, ws := range a.workspace.Workspaces {
		if ws.ID == workspaceID {
			targetPaneUID = ws.ActivePaneUID
			targetTabID = ws.ActiveTabID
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
	if targetPaneUID == "" {
		for _, p := range a.workspace.Panes {
			if p.WorkspaceID == workspaceID {
				targetPaneUID = p.UID
				break
			}
		}
	}
	a.view.FocusedWorkspaceID = workspaceID
	a.view.FocusedTabID = targetTabID
	if targetPaneUID != "" {
		a.switchFocusedPaneLocked(targetPaneUID)
	}
	a.view.ScrollOffset = 0
	a.saveViewToFocusedPaneStateLocked()
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// Refresh fetches a complete structured snapshot of workspaces, the focused
// agent pane, review files, and orchestration tasks.
func (a *App) Refresh(ctx context.Context) error {
	if a.client.Queries == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace query port unavailable")
	}
	a.mu.Lock()
	a.listSeq++
	seq := a.listSeq
	a.mu.Unlock()
	snap, err := a.client.Queries.ListWorkspaces(ctx)
	a.mu.Lock()
	if seq != a.listSeq {
		a.mu.Unlock()
		return nil
	}
	if err != nil {
		a.lastErr = err.Error()
		a.mu.Unlock()
		return err
	}
	a.workspace = snap
	if snap.DaemonID != "" {
		a.view.DaemonID = snap.DaemonID
	}
	wsExists := false
	for _, ws := range snap.Workspaces {
		if ws.ID == a.view.FocusedWorkspaceID {
			wsExists = true
			if a.view.FocusedTabID == 0 {
				a.view.FocusedTabID = ws.ActiveTabID
			} else if len(ws.Tabs) > 0 {
				tabExists := false
				for _, tab := range ws.Tabs {
					if tab.ID == a.view.FocusedTabID {
						tabExists = true
						break
					}
				}
				if !tabExists {
					a.view.FocusedTabID = ws.ActiveTabID
				}
			}
			break
		}
	}
	if !wsExists {
		a.view.FocusedWorkspaceID = snap.ActiveWorkspaceID
		if a.view.FocusedWorkspaceID == 0 && len(snap.Workspaces) > 0 {
			a.view.FocusedWorkspaceID = snap.Workspaces[0].ID
		}
		if ws := a.focusedWorkspaceLocked(); ws != nil {
			a.view.FocusedTabID = ws.ActiveTabID
		} else {
			a.view.FocusedTabID = 0
		}
		a.switchFocusedPaneLocked("")
		a.view.ScrollOffset = 0
	}
	paneExists := false
	if a.view.FocusedPaneUID != "" {
		for _, p := range snap.Panes {
			if p.UID == a.view.FocusedPaneUID && !p.Collapsed &&
				(a.view.FocusedWorkspaceID == 0 || p.WorkspaceID == a.view.FocusedWorkspaceID) &&
				(a.view.FocusedTabID == 0 || p.TabID == 0 || p.TabID == a.view.FocusedTabID) {
				paneExists = true
				break
			}
		}
	}
	if !paneExists {
		nextUID := ""
		if tab := a.activeTabLocked(); tab != nil {
			if tab.ActivePaneID > 0 {
				for _, p := range snap.Panes {
					if !p.Collapsed && p.WorkspaceID == a.view.FocusedWorkspaceID && p.TabID == tab.ID && p.PaneID == tab.ActivePaneID {
						nextUID = p.UID
						break
					}
				}
			}
			if nextUID == "" {
				for _, p := range snap.Panes {
					if !p.Collapsed && p.WorkspaceID == a.view.FocusedWorkspaceID && p.TabID == tab.ID {
						nextUID = p.UID
						break
					}
				}
			}
		}
		if nextUID == "" {
			for _, ws := range snap.Workspaces {
				if ws.ID == a.view.FocusedWorkspaceID && ws.ActivePaneUID != "" {
					if p := a.paneByUIDLocked(ws.ActivePaneUID); p != nil && !p.Collapsed {
						nextUID = ws.ActivePaneUID
					}
					break
				}
			}
		}
		if nextUID == "" && snap.ActivePaneUID != "" && a.view.FocusedWorkspaceID == snap.ActiveWorkspaceID {
			if p := a.paneByUIDLocked(snap.ActivePaneUID); p != nil && !p.Collapsed {
				nextUID = snap.ActivePaneUID
			}
		}
		if nextUID == "" {
			for _, p := range snap.Panes {
				if !p.Collapsed && p.WorkspaceID == a.view.FocusedWorkspaceID && p.Kind == "agent" {
					nextUID = p.UID
					break
				}
			}
		}
		if nextUID == "" {
			for _, p := range snap.Panes {
				if !p.Collapsed && p.WorkspaceID == a.view.FocusedWorkspaceID {
					nextUID = p.UID
					break
				}
			}
		}
		if nextUID == "" {
			for _, p := range snap.Panes {
				if !p.Collapsed && p.Kind == "agent" {
					nextUID = p.UID
					a.view.FocusedWorkspaceID = p.WorkspaceID
					break
				}
			}
		}
		if nextUID == "" {
			for _, p := range snap.Panes {
				if !p.Collapsed {
					nextUID = p.UID
					a.view.FocusedWorkspaceID = p.WorkspaceID
					break
				}
			}
		}
		if nextUID == "" && len(snap.Panes) > 0 {
			nextUID = snap.Panes[0].UID
			a.view.FocusedWorkspaceID = snap.Panes[0].WorkspaceID
		}
		a.switchFocusedPaneLocked(nextUID)
	}
	a.lastErr = ""
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// RefreshFocused reloads the focused agent transcript, review queue, tasks, and terminal capture.
func (a *App) RefreshFocused(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	a.mu.Lock()
	a.focusSeq++
	seq := a.focusSeq
	paneUID := a.view.FocusedPaneUID
	wsID := a.view.FocusedWorkspaceID
	if a.review.WorkspaceID != wsID {
		a.review = appport.ReviewSnapshot{WorkspaceID: wsID}
		a.view.SelectedReviewIdx, a.view.SelectedHunkIdx, a.reviewScroll = 0, 0, 0
		clear(a.expandedHunks)
	}
	activeView := a.view.ActiveView
	var visibleTerminals []string
	var visibleAgents []string
	for _, p := range a.workspace.Panes {
		if p.WorkspaceID != wsID {
			continue
		}
		if p.Kind == "terminal" && (activeView == ViewWorkbench || p.UID == paneUID) {
			visibleTerminals = append(visibleTerminals, p.UID)
		}
		if p.Kind == "agent" && (activeView == ViewWorkbench || p.UID == paneUID) {
			visibleAgents = append(visibleAgents, p.UID)
		}
	}
	a.mu.Unlock()

	// Background and interactive refreshes can overlap. Only the newest
	// request for the current focus may publish results. On success the
	// caller holds a.mu until it has applied the snapshot.
	lockCurrent := func() bool {
		a.mu.Lock()
		if a.focusSeq != seq || a.view.FocusedWorkspaceID != wsID ||
			(paneUID != "" && a.view.FocusedPaneUID != paneUID) {
			a.mu.Unlock()
			return false
		}
		return true
	}

	if a.client.Agent != nil {
		if len(visibleAgents) == 0 {
			target := paneUID
			if target == "" {
				target = "agent"
			}
			visibleAgents = []string{target}
		}
		for _, target := range visibleAgents {
			if agSnap, err := a.client.Agent.AgentSnapshot(callCtx, target); err == nil {
				if !lockCurrent() {
					return nil
				}
				if agSnap.PaneUID != "" {
					a.agents[agSnap.PaneUID] = agSnap
				}
				if target == paneUID || paneUID == "" || target == "agent" {
					a.agent = agSnap
					if agSnap.PaneUID != "" && a.view.FocusedPaneUID == "" {
						a.switchFocusedPaneLocked(agSnap.PaneUID)
					}
					if len(agSnap.Items) == 0 && a.view.ScrollOffset != 0 {
						a.view.ScrollOffset = 0
						a.saveViewToFocusedPaneStateLocked()
					}
				}
				a.mu.Unlock()
			}
		}
	}
	if a.client.Review != nil && wsID > 0 {
		if revSnap, err := a.client.Review.ListReviewFiles(callCtx, wsID); err == nil {
			if !lockCurrent() {
				return nil
			}
			if a.review.WorkspaceID != revSnap.WorkspaceID || a.review.StateGen != revSnap.StateGen {
				a.reviewScroll = 0
			}
			a.review = revSnap
			if len(a.expandedHunks) > 0 {
				valid := make(map[string]struct{}, len(revSnap.Files)*2)
				for _, rf := range revSnap.Files {
					for hi := range rf.Hunks {
						valid[reviewExpandKey(rf.Path, rf.Revision, hi)] = struct{}{}
					}
				}
				for k := range a.expandedHunks {
					if _, ok := valid[k]; !ok {
						delete(a.expandedHunks, k)
					}
				}
			}
			if len(revSnap.Files) == 0 {
				a.view.SelectedReviewIdx = 0
				a.view.SelectedHunkIdx = 0
			} else {
				if a.view.SelectedReviewIdx >= len(revSnap.Files) {
					a.view.SelectedReviewIdx = len(revSnap.Files) - 1
				}
				f := revSnap.Files[a.view.SelectedReviewIdx]
				if len(f.Hunks) == 0 {
					a.view.SelectedHunkIdx = 0
				} else if a.view.SelectedHunkIdx >= len(f.Hunks) {
					a.view.SelectedHunkIdx = len(f.Hunks) - 1
				}
			}
			a.mu.Unlock()
		}
	}
	if a.client.Tasks != nil {
		if runs, err := a.client.Tasks.ListRuns(callCtx); err == nil {
			if !lockCurrent() {
				return nil
			}
			a.runs = runs
			if len(runs) == 0 {
				a.view.SelectedRunIdx = 0
				a.view.SelectedTaskIdx = 0
			} else {
				if a.view.SelectedRunIdx >= len(runs) {
					a.view.SelectedRunIdx = len(runs) - 1
				}
				tasks := runs[a.view.SelectedRunIdx].Tasks
				if len(tasks) == 0 {
					a.view.SelectedTaskIdx = 0
				} else if a.view.SelectedTaskIdx >= len(tasks) {
					a.view.SelectedTaskIdx = len(tasks) - 1
				}
			}
			a.mu.Unlock()
		}
	}
	if a.client.Terminal != nil && (activeView == ViewTerminal || activeView == ViewWorkbench) {
		targets := visibleTerminals
		if len(targets) == 0 && paneUID != "" {
			targets = []string{paneUID}
		}
		for _, target := range targets {
			// Skip short capture overwrite when FollowPane owns this pane's live VT buffer.
			a.mu.RLock()
			followedWithVT := target != "" && target == a.followedPaneUID && a.termVTs[target] != nil
			a.mu.RUnlock()
			if followedWithVT {
				continue
			}
			capSnap, err := a.client.Terminal.CapturePaneANSI(callCtx, target, 40)
			if err != nil {
				capSnap, err = a.client.Terminal.CapturePane(callCtx, target, 40)
			}
			if err == nil {
				if !lockCurrent() {
					return nil
				}
				if target == a.followedPaneUID && a.termVTs[target] != nil {
					a.mu.Unlock()
					continue
				}
				a.terminals[target] = capSnap
				if target == paneUID || paneUID == "" {
					a.terminal = capSnap
				}
				a.mu.Unlock()
			}
		}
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

// RunsSnapshot returns the latest cached orchestration runs.
func (a *App) RunsSnapshot() []appport.RunSummary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]appport.RunSummary(nil), a.runs...)
}

// Draw renders the structured client state onto the configured tcell.Screen.
func (a *App) Draw() {
	if a.screen == nil {
		return
	}
	a.mu.RLock()
	view := a.view
	ws := a.workspace
	lastErr := a.lastErr
	activeWS := a.focusedWorkspaceLocked()
	a.mu.RUnlock()

	w, h := a.screen.Size()
	a.screen.Clear()

	hdrStyle := tcell.StyleDefault.Bold(true)
	header := fmt.Sprintf("dodo-tui [%s] · view:%s · ws:%d · daemon:%s · seq:%d",
		view.ClientID, view.ActiveView, view.FocusedWorkspaceID, view.DaemonID, view.LastEventSeq)
	drawClippedText(a.screen, 0, 0, w, header, hdrStyle)

	// Row 1: Workspaces strip + active workspace Tabs strip.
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
	barLine := "Workspaces: " + strings.Join(wsLabels, " ")
	if activeWS != nil && len(activeWS.Tabs) > 0 {
		var tabLabels []string
		for _, t := range activeWS.Tabs {
			tMark := " "
			if t.ID == view.FocusedTabID || (view.FocusedTabID == 0 && t.Active) {
				tMark = "*"
			}
			tabLabels = append(tabLabels, fmt.Sprintf("(%s%d:%s)", tMark, t.Index, t.Title))
		}
		barLine += "  | Tabs: " + strings.Join(tabLabels, " ")
	}
	drawClippedText(a.screen, 0, 1, w, barLine, tcell.StyleDefault)

	body := Rect{X: 0, Y: 3, W: w, H: max(0, h-5)}
	var paneRects []PaneRect
	if view.ActiveView == ViewWorkbench {
		paneRects = a.drawWorkbenchBSP(body)
	} else {
		a.drawSingleActiveView(body)
	}
	a.mu.Lock()
	a.lastPaneRects = paneRects
	a.mu.Unlock()

	if h >= 2 {
		a.mu.RLock()
		draftText := a.view.DraftText
		cursorPos := a.draftInput.Cursor()
		a.mu.RUnlock()
		prefix := "Draft> "
		availW := max(1, w-len(prefix))
		runes := []rune(draftText)
		if cursorPos < 0 {
			cursorPos = 0
		}
		if cursorPos > len(runes) {
			cursorPos = len(runes)
		}
		cursorCol := uniseg.StringWidth(string(runes[:cursorPos]))
		scrollCols := 0
		if cursorCol >= availW {
			scrollCols = cursorCol - availW + 1
		}
		visibleText, droppedCols := sliceFromDisplayCol(draftText, scrollCols)
		drawClippedText(a.screen, 0, h-2, w, prefix+visibleText, tcell.StyleDefault)
		cx := len(prefix) + cursorCol - droppedCols
		if cx >= len(prefix) && cx < w && view.Overlay == OverlayNone && !view.TermFocusMode {
			ch, st, _ := a.screen.Get(cx, h-2)
			if ch == "" {
				ch = " "
			}
			a.screen.Put(cx, h-2, ch, st.Reverse(true))
		}
	}
	status := view.StatusNotice
	if lastErr != "" {
		status = "Error: " + lastErr
	}
	if h >= 1 {
		drawClippedText(a.screen, 0, h-1, w, "1:Agent 2:Review 3:Tasks 4:Term 5:BSP 6:Inbox 7:Groups | Ctrl+P:Cmd | [/]:WS | Alt+hjkl:Nav | Ctrl+Q:Quit | "+status, tcell.StyleDefault)
	}

	a.drawOverlay(w, h)
	a.screen.Show()
}

func (a *App) drawSingleActiveView(body Rect) {
	a.mu.RLock()
	mode := a.view.ActiveView
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()
	switch mode {
	case ViewAgent:
		a.drawAgentInRect(body, paneUID, true)
	case ViewReview:
		a.drawReviewInRect(body)
	case ViewTasks:
		a.drawTasksInRect(body)
	case ViewTerminal:
		a.drawTerminalInRect(body, paneUID, true)
	case ViewInbox:
		a.drawInboxInRect(body)
	case ViewGroups:
		a.drawGroupsInRect(body)
	default:
		a.drawAgentInRect(body, paneUID, true)
	}
}

// Run executes the interactive event loop until ctx cancels or the user quits.
// All tcell.Screen mutations occur exclusively on Run's main goroutine while
// coalesced snapshot refreshes execute off-thread so input stays responsive.
func (a *App) Run(ctx context.Context) error {
	if a.screen == nil {
		return appport.NewError(appport.CodeInvalidArgument, "screen is required")
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	coalescer := newRefreshCoalescer()
	redrawCh := make(chan struct{}, 4)
	followEndedCh := make(chan string, 4)
	a.startAsyncRefreshWorker(runCtx, coalescer, redrawCh)
	a.startTerminalResizeWorker(runCtx)

	if err := a.Refresh(runCtx); err != nil {
		return err
	}
	a.Draw()

	requestRefresh := func(full bool) {
		coalescer.Request(full)
	}

	var (
		evCh             <-chan appport.EventEnvelope
		unsub            func()
		followCancel     func()
		followedPaneUID  string
		reconnectTimer   *time.Timer
		reconnectCh      <-chan time.Time
		reconnectBackoff = 250 * time.Millisecond
		disconnected     bool
	)
	const maxBackoff = 5 * time.Second

	stopFollow := func() {
		if followCancel != nil {
			followCancel()
			followCancel = nil
		}
		followedPaneUID = ""
		a.mu.Lock()
		a.followedPaneUID = ""
		a.mu.Unlock()
	}

	syncFollow := func() {
		a.mu.RLock()
		view := a.view
		p := a.paneByUIDLocked(view.FocusedPaneUID)
		termExited := false
		if p != nil {
			termExited = p.Exited || p.State == "exited" || a.terminals[p.UID].Exited
		}
		a.mu.RUnlock()
		wantUID := ""
		if p != nil && p.Kind == "terminal" && !termExited && (view.ActiveView == ViewTerminal || view.ActiveView == ViewWorkbench) {
			wantUID = p.UID
		}
		if wantUID == followedPaneUID {
			return
		}
		stopFollow()
		if wantUID != "" {
			if cancel, ok := a.startTerminalFollow(runCtx, wantUID, redrawCh, followEndedCh); ok {
				followCancel = cancel
				followedPaneUID = wantUID
				a.mu.Lock()
				a.followedPaneUID = wantUID
				a.mu.Unlock()
			}
		}
	}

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
		stopFollow()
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
		ch, cancel, err := a.client.Events.SubscribeEvents(runCtx, appport.SubscribeRequest{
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
			stopFollow()
			a.mu.Lock()
			clear(a.termSyncedSizes)
			a.view.StatusNotice = "Reconnected"
			a.lastErr = ""
			a.mu.Unlock()
			requestRefresh(true)
			syncFollow()
		}
		return true
	}

	if a.client.Events != nil {
		if !subscribe() {
			a.Draw()
		}
	}
	syncFollow()

	for {
		select {
		case <-runCtx.Done():
			return nil
		case endedUID := <-followEndedCh:
			if endedUID == followedPaneUID {
				stopFollow()
				// Refresh workspace state asynchronously (coalesced) instead of
				// immediately re-subscribing in a tight loop on exited terminals.
				requestRefresh(true)
			}
			a.Draw()
		case <-redrawCh:
			syncFollow()
			a.Draw()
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
			needFull, needFocused := a.recordEvent(ev)
			if needFull {
				requestRefresh(true)
			} else if needFocused {
				requestRefresh(false)
			}
		case ev, ok := <-a.screen.EventQ():
			if !ok {
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				a.screen.Sync()
				a.Draw()
			case *tcell.EventPaste:
				a.handlePasteEvent(runCtx, e)
				a.Draw()
			case *tcell.EventMouse:
				if a.handleMouse(runCtx, e) {
					syncFollow()
					a.Draw()
				}
			case *tcell.EventKey:
				if a.pasteActive {
					a.appendPasteKey(e)
					continue
				}
				if quit := a.handleKey(runCtx, e); quit {
					return nil
				}
				syncFollow()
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

func (a *App) setError(err error) {
	a.mu.Lock()
	if err != nil {
		a.lastErr = err.Error()
	} else {
		a.lastErr = ""
	}
	a.mu.Unlock()
}
