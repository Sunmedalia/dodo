package clientapp

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// Options configures an independent structured TUI client.
type Options struct {
	ClientID             string
	ModeLabel            string
	Client               appport.WorkbenchClient
	Screen               tcell.Screen
	Theme                ThemeName
	ClipboardCopy        func(text string) error
	OSC52Writer          io.Writer
	OnShutdownDaemon     func(ctx context.Context, force bool) error
	ReconnectBaseDelay   time.Duration
	ReconnectMaxDelay    time.Duration
	MaxReconnectAttempts int
}

// App is a standalone structured TUI client that depends strictly on
// internal/appport interfaces and tcell/v3, with ZERO compile or runtime
// dependencies on internal/core or internal/agent implementations.
type App struct {
	screen  tcell.Screen
	queries appport.WorkspaceQueryPort

	mu               sync.RWMutex
	theme            Theme
	view             LocalViewState
	workspace        appport.WorkspaceSnapshot
	draft            draftController
	status           statusController
	onShutdownDaemon func(ctx context.Context, force bool) error
	exitReason       ExitReason
	quitCh           chan struct{}

	// Cohesive sub-views (each depends ONLY on its narrow appport interface(s)).
	agent       *agentView
	review      *reviewView
	tasks       *tasksView
	terminal    *terminalView
	files       *filesView
	git         *gitView
	settings    *settingsView
	groupsInbox *groupsInboxView

	// Cohesive UI and lifecycle collaborators.
	layout    *layoutController
	search    *searchState
	overlay   *overlayController
	palette   *paletteController
	reconnect *reconnectController
}

// New constructs an independent structured TUI client and wires each narrow
// appport interface strictly to the sub-view or collaborator that needs it.
func New(opts Options) *App {
	cid := strings.TrimSpace(opts.ClientID)
	if cid == "" {
		cid = "dodo-tui"
	}
	th := ResolveTheme(opts.Theme)
	a := &App{
		screen:  opts.Screen,
		queries: opts.Client.Queries,
		theme:   th,
		status: statusController{
			clipboardCopy: opts.ClipboardCopy,
			osc52Writer:   opts.OSC52Writer,
		},
		onShutdownDaemon: opts.OnShutdownDaemon,
		quitCh:           make(chan struct{}, 1),
		view: LocalViewState{
			ClientID:         cid,
			ModeLabel:        normalizeModeLabel(opts.ModeLabel),
			ActiveView:       ViewAgent,
			TermSelectedLine: -1,
			ConnState:        ConnDisconnected,
		},
	}
	wireAppCollaborators(a, opts, th)
	return a
}

// ViewState returns a thread-safe copy of this client's isolated local state.
func (a *App) ViewState() LocalViewState {
	a.mu.RLock()
	v := a.view
	a.mu.RUnlock()

	v.ScrollOffset = a.agent.ScrollOffset(v.FocusedPaneUID)
	v.TermScrollOffset, v.TermSelectedLine, v.TermFocusMode = a.terminal.PaneState(v.FocusedPaneUID)
	v.SelectedReviewIdx, v.SelectedHunkIdx = a.review.Selection()
	v.SelectedRunIdx, v.SelectedTaskIdx = a.tasks.Selection()
	v.SelectedInboxIdx, v.SelectedGroupIdx = a.groupsInbox.Selection()
	a.overlay.ApplyToViewState(&v)
	a.search.ApplyToViewState(&v)
	cs := a.reconnect.Status()
	v.ConnState = cs.State
	v.ConnRetryAttempt = cs.RetryAttempt
	v.ConnMaxAttempts = cs.MaxAttempts
	v.ConnNextRetry = cs.NextRetryIn
	v.ConnLastError = cs.LastError
	v.ExitReason = a.ExitReason()
	return v
}

// SetDraft updates this client's uncommitted prompt draft without touching other clients.
func (a *App) SetDraft(text string) {
	a.mu.Lock()
	a.view.DraftText = a.draft.setValue(text)
	a.mu.Unlock()
}

// SetScroll updates this client's local scroll offset independently of other clients.
func (a *App) SetScroll(offset int) {
	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()
	a.agent.SetScroll(paneUID, offset)
}

// SetView switches the active panel.
func (a *App) SetView(mode ViewMode) {
	a.mu.Lock()
	changed := a.view.ActiveView != mode
	a.view.ActiveView = mode
	a.mu.Unlock()
	if changed {
		target, _ := activeSearchTarget(a)
		a.search.ClearIfViewMismatch(target)
	}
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
	a.mu.Unlock()

	if targetPaneUID != "" {
		a.switchFocusedPane(targetPaneUID)
	}
	a.agent.SetScroll(targetPaneUID, 0)
	return a.RefreshFocused(ctx)
}

// Refresh fetches a complete structured snapshot of workspaces, the focused
// agent pane, review files, and orchestration tasks.
func (a *App) Refresh(ctx context.Context) error {
	if a.queries == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace query port unavailable")
	}
	seq := a.reconnect.NextListSeq()
	snap, err := a.queries.ListWorkspaces(ctx)
	if seq != a.reconnect.CurrentListSeq() {
		return nil
	}
	if err != nil {
		a.mu.Lock()
		a.status.lastErr = err.Error()
		a.mu.Unlock()
		a.reconnect.MarkRefreshError(err)
		return err
	}

	a.reconnect.MarkConnectedIfInitial()

	var (
		needSwitchPane bool
		nextUID        string
		resetScroll    bool
	)
	a.mu.Lock()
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
		if ws := findWorkspace(snap, a.view.FocusedWorkspaceID); ws != nil {
			a.view.FocusedTabID = ws.ActiveTabID
		} else {
			a.view.FocusedTabID = 0
		}
		needSwitchPane = true
		nextUID = ""
		resetScroll = true
	}

	curPaneUID := a.view.FocusedPaneUID
	if needSwitchPane {
		curPaneUID = ""
	}
	paneExists := false
	if curPaneUID != "" {
		for _, p := range snap.Panes {
			if p.UID == curPaneUID && !p.Collapsed &&
				(a.view.FocusedWorkspaceID == 0 || p.WorkspaceID == a.view.FocusedWorkspaceID) &&
				(a.view.FocusedTabID == 0 || p.TabID == 0 || p.TabID == a.view.FocusedTabID) {
				paneExists = true
				break
			}
		}
	}
	if !paneExists {
		needSwitchPane = true
		nextUID, a.view.FocusedWorkspaceID = selectFallbackPane(snap, a.view.FocusedWorkspaceID, a.view.FocusedTabID)
	}
	a.status.lastErr = ""
	a.mu.Unlock()

	if needSwitchPane {
		a.switchFocusedPane(nextUID)
	}
	if resetScroll {
		a.agent.SetScroll(nextUID, 0)
	}
	return a.RefreshFocused(ctx)
}

func selectFallbackPane(snap appport.WorkspaceSnapshot, wsID, tabID int) (string, int) {
	if ws := findWorkspace(snap, wsID); ws != nil {
		if tab := findActiveTab(ws, tabID); tab != nil {
			if tab.ActivePaneID > 0 {
				for _, p := range snap.Panes {
					if !p.Collapsed && p.WorkspaceID == wsID && p.TabID == tab.ID && p.PaneID == tab.ActivePaneID {
						return p.UID, wsID
					}
				}
			}
			for _, p := range snap.Panes {
				if !p.Collapsed && p.WorkspaceID == wsID && p.TabID == tab.ID {
					return p.UID, wsID
				}
			}
		}
		if ws.ID == wsID && ws.ActivePaneUID != "" {
			if p := findPaneByUID(snap, ws.ActivePaneUID); p != nil && !p.Collapsed {
				return ws.ActivePaneUID, wsID
			}
		}
	}
	if snap.ActivePaneUID != "" && wsID == snap.ActiveWorkspaceID {
		if p := findPaneByUID(snap, snap.ActivePaneUID); p != nil && !p.Collapsed {
			return snap.ActivePaneUID, wsID
		}
	}
	for _, p := range snap.Panes {
		if !p.Collapsed && p.WorkspaceID == wsID && p.Kind == "agent" {
			return p.UID, wsID
		}
	}
	for _, p := range snap.Panes {
		if !p.Collapsed && p.WorkspaceID == wsID {
			return p.UID, wsID
		}
	}
	for _, p := range snap.Panes {
		if !p.Collapsed && p.Kind == "agent" {
			return p.UID, p.WorkspaceID
		}
	}
	for _, p := range snap.Panes {
		if !p.Collapsed {
			return p.UID, p.WorkspaceID
		}
	}
	if len(snap.Panes) > 0 {
		return snap.Panes[0].UID, snap.Panes[0].WorkspaceID
	}
	return "", wsID
}

// RefreshFocused reloads the focused agent transcript, review queue, tasks,
// terminal capture, and active domain panel.
func (a *App) RefreshFocused(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	seq := a.reconnect.NextFocusSeq()

	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	wsID := a.view.FocusedWorkspaceID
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
	a.mu.RUnlock()

	a.agent.BeginFocus(seq)
	a.review.BeginFocus(seq, wsID)
	a.tasks.BeginFocus(seq)
	a.terminal.BeginFocus(seq)

	var transientErr error
	if discoveredUID, err := a.agent.RefreshPanes(callCtx, visibleAgents, paneUID, seq); err != nil {
		transientErr = err
	} else if discoveredUID != "" && paneUID == "" {
		a.mu.Lock()
		if a.view.FocusedPaneUID == "" {
			a.view.FocusedPaneUID = discoveredUID
		}
		a.mu.Unlock()
	}

	if err := a.review.Refresh(callCtx, wsID, seq); err != nil && transientErr == nil && isTransientRPCError(err) {
		transientErr = err
	}
	if err := a.tasks.Refresh(callCtx, seq); err != nil && transientErr == nil && isTransientRPCError(err) {
		transientErr = err
	}
	if activeView == ViewTerminal || activeView == ViewWorkbench {
		if err := a.terminal.RefreshPanes(callCtx, visibleTerminals, paneUID, seq); err != nil && transientErr == nil && isTransientRPCError(err) {
			transientErr = err
		}
	}

	switch activeView {
	case ViewFiles:
		_ = a.files.Refresh(callCtx, wsID)
	case ViewGit:
		_ = a.git.Refresh(callCtx, wsID)
	case ViewSettings:
		_ = a.settings.Refresh(callCtx)
	case ViewGroups:
		_ = a.groupsInbox.RefreshGroups(callCtx)
	case ViewInbox:
		_ = a.groupsInbox.RefreshInbox(callCtx)
	}
	return transientErr
}

// ResyncPreservingLocalState performs a full snapshot refresh after reconnect or
// daemon restart while strictly preserving client-local draft text, cursor,
// focus, view mode, and scroll offsets.
func (a *App) ResyncPreservingLocalState(ctx context.Context) error {
	a.mu.RLock()
	savedDraftGen := a.draft.gen
	savedDraft := a.view.DraftText
	savedCursor := a.draft.input.Cursor()
	savedView := a.view.ActiveView
	savedWS := a.view.FocusedWorkspaceID
	savedTab := a.view.FocusedTabID
	savedPane := a.view.FocusedPaneUID
	a.mu.RUnlock()

	savedScroll := a.agent.ScrollOffset(savedPane)
	savedTermScroll, savedTermSel, _ := a.terminal.PaneState(savedPane)
	savedReviewScroll := a.review.ScrollOffset()

	if err := a.Refresh(ctx); err != nil {
		return err
	}

	a.mu.Lock()
	if a.draft.gen == savedDraftGen {
		if a.draft.input.Value() != savedDraft {
			a.draft.input.SetValue(savedDraft)
		}
		a.draft.input.SetCursor(savedCursor)
		a.view.DraftText = a.draft.input.Value()
	}
	a.view.ActiveView = savedView
	if savedWS != 0 && a.view.FocusedWorkspaceID == savedWS && savedTab != 0 {
		for _, ws := range a.workspace.Workspaces {
			if ws.ID == savedWS {
				for _, tab := range ws.Tabs {
					if tab.ID == savedTab {
						a.view.FocusedTabID = savedTab
						break
					}
				}
				break
			}
		}
	}
	curPane := a.view.FocusedPaneUID
	a.view.ResyncCount++
	a.status.lastErr = ""
	a.mu.Unlock()

	if savedPane != "" && curPane == savedPane {
		a.agent.SetScroll(savedPane, savedScroll)
		a.terminal.SetScrollOffset(savedPane, savedTermScroll)
		a.terminal.SetSelectedLine(savedPane, savedTermSel)
	}
	a.review.RestoreScrollIfZero(savedReviewScroll)
	a.terminal.ClearSyncedSizes()
	a.reconnect.SetStatus(ConnConnected, 0, "")
	return nil
}

// ApplyEvent processes one EventEnvelope synchronously, updating LastEventSeq
// and refreshing snapshots.
func (a *App) ApplyEvent(ctx context.Context, ev appport.EventEnvelope) error {
	needFull, needFocused, _ := recordAppEvent(a, ev)
	if needFull {
		return a.Refresh(ctx)
	}
	if needFocused {
		return a.RefreshFocused(ctx)
	}
	return nil
}

// Run executes the interactive event loop until ctx cancels or the user quits.
func (a *App) Run(ctx context.Context) error {
	return a.reconnect.RunEventLoop(ctx, buildReconnectHooks(a))
}

func (a *App) switchFocusedPane(paneUID string) {
	a.mu.Lock()
	if paneUID == a.view.FocusedPaneUID {
		a.mu.Unlock()
		return
	}
	a.view.FocusedPaneUID = paneUID
	a.mu.Unlock()

	seq := a.reconnect.NextFocusSeq()
	a.agent.SelectPane(paneUID, seq)
	a.terminal.SelectPane(paneUID)
	a.search.ClearIfPaneChanged(paneUID)
}
