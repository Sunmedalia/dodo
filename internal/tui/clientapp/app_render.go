package clientapp

import (
	"context"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func wireAppCollaborators(a *App, opts Options, th Theme) {
	cb := viewCallbacks{
		setError: func(err error) {
			a.mu.Lock()
			if err != nil {
				a.status.lastErr = err.Error()
			} else {
				a.status.lastErr = ""
			}
			a.mu.Unlock()
		},
		setNotice: func(msg string) {
			a.mu.Lock()
			a.status.lastErr = ""
			a.status.setToast(&a.view, msg)
			a.mu.Unlock()
		},
		setPersistentNotice: func(msg string) {
			a.mu.Lock()
			a.status.setPersistentNotice(&a.view, msg)
			a.mu.Unlock()
		},
		openPrompt: func(action, title string, binding promptBinding) {
			w := 0
			if a.screen != nil {
				w, _ = a.screen.Size()
			}
			a.overlay.OpenPrompt(w, action, title, binding)
		},
		onSearchInvalidate: func(v ViewMode) {
			if a.search != nil {
				a.search.RecomputeForView(v, true)
			}
		},
	}

	a.reconnect = newReconnectController(opts.Client.Events, opts.ReconnectBaseDelay, opts.ReconnectMaxDelay, opts.MaxReconnectAttempts)
	a.agent = newAgentView(opts.Client.Agent, opts.Client.Approvals, th, cb, a.RefreshFocused)
	a.review = newReviewView(opts.Client.Review, cb, a.RefreshFocused)
	a.tasks = newTasksView(opts.Client.Tasks, cb, a.RefreshFocused)
	a.terminal = newTerminalView(opts.Client.Terminal, cb)
	a.files = newFilesView(opts.Client.Files, cb)
	a.git = newGitView(opts.Client.Git, opts.Client.Queries, cb, func(ctx context.Context, selectWSID int) {
		_ = a.Refresh(ctx)
		if selectWSID > 0 {
			_ = a.SelectWorkspace(ctx, selectWSID)
		}
	})
	a.settings = newSettingsView(opts.Client.Config, cb, a.SetTheme, func(ctx context.Context, prov, mod string) {
		a.mu.RLock()
		paneUID := a.view.FocusedPaneUID
		a.mu.RUnlock()
		if paneUID != "" && opts.Client.Agent != nil {
			_, _ = opts.Client.Agent.SetAgentModel(ctx, paneUID, prov, mod)
		}
	})
	a.groupsInbox = newGroupsInboxView(opts.Client.Groups, opts.Client.GroupMembers, opts.Client.Inbox, cb)

	a.layout = newLayoutController(opts.Client.Layout, cb, layoutHooks{
		snapshot: func() (appport.WorkspaceSnapshot, LocalViewState) {
			a.mu.RLock()
			ws := a.workspace
			view := a.view
			a.mu.RUnlock()
			return ws, view
		},
		onFocusPane: func(paneUID string) {
			a.switchFocusedPane(paneUID)
		},
		onFocusTab: func(tabID int, paneUID string) {
			a.mu.Lock()
			a.view.FocusedTabID = tabID
			a.mu.Unlock()
			if paneUID != "" || tabID == 0 {
				a.switchFocusedPane(paneUID)
			}
		},
		onFocusWorkspace: func(wsID int, paneUID string) {
			a.mu.Lock()
			a.view.FocusedWorkspaceID = wsID
			a.mu.Unlock()
			if paneUID != "" {
				a.switchFocusedPane(paneUID)
			}
		},
		onSetView:        a.SetView,
		onRefresh:        a.Refresh,
		onRefreshFocused: a.RefreshFocused,
	})

	a.search = newSearchState(searchHooks{
		activeTarget: func() (ViewMode, string) { return activeSearchTarget(a) },
		collectMatches: func(view ViewMode, paneUID, lowerQ string) []SearchMatch {
			if paneUID == "" {
				a.mu.RLock()
				paneUID = a.view.FocusedPaneUID
				a.mu.RUnlock()
			}
			switch view {
			case ViewAgent:
				return a.agent.CollectSearchMatches(paneUID, lowerQ, a.Theme())
			case ViewTerminal:
				return a.terminal.CollectSearchMatches(paneUID, lowerQ)
			case ViewReview:
				return a.review.CollectSearchMatches(lowerQ)
			}
			return nil
		},
		scrollToMatch: func(m SearchMatch) {
			switch m.View {
			case ViewAgent:
				a.agent.ScrollToMatch(m.PaneUID, m.LineIdx)
			case ViewTerminal:
				a.terminal.ScrollToMatch(m.PaneUID, m.LineIdx)
			case ViewReview:
				a.review.ScrollToMatch(m.FileIdx, m.HunkIdx, m.LineIdx)
			}
		},
	})

	a.palette = newPaletteController(buildPaletteCommands(paletteActions{
		layout:   a.layout,
		agent:    a.agent,
		settings: a.settings,
		search:   a.search,
		focusedPane: func() string {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.view.FocusedPaneUID
		},
		setView:           a.SetView,
		refreshFocused:    func(ctx context.Context) { _ = a.RefreshFocused(ctx) },
		refreshInbox:      func(ctx context.Context) { _ = a.RefreshInbox(ctx) },
		refreshGroups:     func(ctx context.Context) { _ = a.RefreshGroups(ctx) },
		refreshFiles:      func(ctx context.Context) { _ = a.RefreshFiles(ctx) },
		refreshGit:        func(ctx context.Context) { _ = a.RefreshGit(ctx) },
		refreshConfig:     func(ctx context.Context) { _ = a.RefreshConfig(ctx) },
		openPrompt:        cb.prompt,
		copySelection:     func() { _, _ = a.CopySelection() },
		toggleTheme:       func() { a.ToggleTheme() },
		openDiagnostics:   a.OpenDiagnostics,
		openRestoreReport: a.OpenRestoreReport,
		requestDetach:     a.RequestDetach,
		reconnectNow: func(ctx context.Context) {
			if err := a.ResyncPreservingLocalState(ctx); err != nil {
				cb.err(err)
			} else {
				cb.notice("Reconnected")
			}
		},
	}))

	a.overlay = newOverlayController(opts.Client.Diagnostics, opts.Client.Restore, a.palette, cb, func(ctx context.Context, action, val string, binding promptBinding) {
		executePromptAction(ctx, a, action, val, binding)
	})
}

func buildReconnectHooks(a *App) reconnectHooks {
	return reconnectHooks{
		screen:        a.screen,
		quitCh:        a.quitCh,
		setExitReason: a.setExitReasonIfUnset,
		viewState:     a.ViewState,
		paneInfo: func(uid string) (appport.PaneInfo, bool) {
			a.mu.RLock()
			defer a.mu.RUnlock()
			if p := findPaneByUID(a.workspace, uid); p != nil {
				return *p, true
			}
			return appport.PaneInfo{}, false
		},
		isTerminalExited:   a.terminal.IsExited,
		setFollowedPaneUID: a.terminal.SetFollowedPaneUID,
		startTerminalFollow: func(ctx context.Context, paneUID string, redrawCh chan<- struct{}, endedCh chan<- string) (func(), error) {
			a.mu.RLock()
			var hint *appport.PaneInfo
			if p := findPaneByUID(a.workspace, paneUID); p != nil {
				cp := *p
				hint = &cp
			}
			a.mu.RUnlock()
			return a.terminal.StartFollow(ctx, paneUID, hint, func() string {
				a.mu.RLock()
				defer a.mu.RUnlock()
				return a.view.FocusedPaneUID
			}, func(uid string) {
				a.mu.Lock()
				if p := findPaneByUID(a.workspace, uid); p != nil {
					p.State = "exited"
					p.Exited = true
				}
				a.mu.Unlock()
			}, redrawCh, endedCh)
		},
		startResizeWorker: a.terminal.StartResizeWorker,
		clearSyncedSizes:  a.terminal.ClearSyncedSizes,
		refresh:           a.Refresh,
		refreshFocused:    a.RefreshFocused,
		resyncPreserving:  a.ResyncPreservingLocalState,
		draw:              a.Draw,
		handleKey:         a.handleKey,
		handleMouse:       func(ctx context.Context, ev *tcell.EventMouse) bool { return handleMouseEvent(ctx, a, ev) },
		handlePaste:       func(ctx context.Context, ev *tcell.EventPaste) { handlePasteEvent(ctx, a, ev) },
		isPasteActive:     func() bool { return a.draft.pasteActive },
		appendPasteKey:    a.draft.appendPasteKey,
		recordEvent:       func(ev appport.EventEnvelope) (bool, bool, bool) { return recordAppEvent(a, ev) },
		setToastWake: func(ch chan struct{}) {
			a.mu.Lock()
			a.status.toastWake = ch
			a.mu.Unlock()
		},
		toastUntil: func() time.Time {
			a.mu.RLock()
			defer a.mu.RUnlock()
			return a.status.toastUntil
		},
		expireToast: func(now time.Time) {
			a.mu.Lock()
			a.status.expireToast(&a.view, now)
			a.mu.Unlock()
		},
		setToast: func(msg string) {
			a.mu.Lock()
			a.status.setToast(&a.view, msg)
			a.mu.Unlock()
		},
		setPersistentNotice: func(msg string) {
			a.mu.Lock()
			a.status.setPersistentNotice(&a.view, msg)
			a.mu.Unlock()
		},
		setError: func(msg string) {
			a.mu.Lock()
			a.status.lastErr = msg
			a.mu.Unlock()
		},
		canManualReconnect: func() bool {
			a.mu.RLock()
			paneUID := a.view.FocusedPaneUID
			a.mu.RUnlock()
			return a.overlay.Mode() == OverlayNone && !a.terminal.IsInputMode(paneUID) && !a.search.Editing()
		},
	}
}

func recordAppEvent(a *App, ev appport.EventEnvelope) (needFull bool, needFocused bool, needFollowReset bool) {
	followedUID := a.terminal.FollowedPaneUID()
	a.mu.Lock()
	defer a.mu.Unlock()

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
		a.status.setToast(&a.view, "Resynced: "+reason)
		return true, false, true
	}
	needFull, needFocused = classifyEventRefresh(ev, followedUID)
	return needFull, needFocused, false
}

// Draw renders the structured client state onto the configured tcell.Screen.
func (a *App) Draw() {
	if a.screen == nil {
		return
	}
	view := a.ViewState()
	conn := a.reconnect.Status()
	searchSt := a.search.Snapshot()

	a.mu.RLock()
	th := a.theme
	ws := appport.WorkspaceSnapshot{
		DaemonID:          a.workspace.DaemonID,
		Version:           a.workspace.Version,
		ActiveWorkspaceID: a.workspace.ActiveWorkspaceID,
		ActivePaneUID:     a.workspace.ActivePaneUID,
		Workspaces:        append([]appport.WorkspaceInfo(nil), a.workspace.Workspaces...),
		Panes:             append([]appport.PaneInfo(nil), a.workspace.Panes...),
	}
	draftText := a.view.DraftText
	cursorPos := a.draft.input.Cursor()
	toast := a.status.activeToast(a.view.StatusNotice, time.Now())
	lastErr := a.status.lastErr
	a.mu.RUnlock()

	if th.Name == "" {
		th = DarkTheme()
	}
	var activeTabs []appport.TabInfo
	if activeWS := findWorkspace(ws, view.FocusedWorkspaceID); activeWS != nil {
		activeTabs = append([]appport.TabInfo(nil), activeWS.Tabs...)
	}

	w, h := a.screen.Size()
	a.screen.Clear()

	drawHeaderBar(a.screen, w, view, conn, searchSt, th)
	drawWorkspaceTabBar(a.screen, w, view, ws.Workspaces, activeTabs, th)
	if h > 2 {
		if searchSt.Active {
			drawSearchBar(a.screen, 2, w, searchSt, th)
		} else {
			drawConnectionBanner(a.screen, 2, w, conn, th)
		}
	}

	connected := conn.State == ConnConnected
	body := Rect{X: 0, Y: 3, W: w, H: max(0, h-5)}
	if view.ActiveView == ViewWorkbench {
		a.layout.DrawWorkbenchBSP(a.screen, body, ws, view, th, func(kind, uid string, inner Rect, focused bool) {
			drawPaneByKind(a, kind, uid, inner, focused, connected, th)
		}, func(r Rect) {
			drawActiveView(a, r, view.ActiveView, view.FocusedPaneUID, connected, th)
		})
	} else {
		drawActiveView(a, body, view.ActiveView, view.FocusedPaneUID, connected, th)
		a.layout.SetLastPaneRects(nil)
	}

	showCursor := view.Overlay == OverlayNone && !view.TermFocusMode && !searchSt.Editing
	drawDraftBar(a.screen, w, h, draftText, cursorPos, showCursor, th)

	if h >= 1 {
		focusedKind := ""
		if p := findPaneByUID(ws, view.FocusedPaneUID); p != nil {
			focusedKind = p.Kind
		}
		hints := contextualFooterHints(view, searchSt, focusedKind, a.agent.HasPermissions())
		drawFooterBar(a.screen, w, h, hints, toast, lastErr, searchSt, view.ModeLabel, conn, th)
	}

	a.overlay.Draw(a.screen, w, h, th)
	a.screen.Show()
}

func drawPaneByKind(a *App, kind, uid string, inner Rect, focused, connected bool, th Theme) {
	switch kind {
	case "agent":
		ov := a.search.OverlayFor(ViewAgent, uid, func() SearchViewOverlay {
			a.search.RecomputeForView(ViewAgent, true)
			return a.search.OverlayFor(ViewAgent, uid, nil)
		})
		a.agent.Draw(a.screen, inner, uid, focused, connected, th, ov)
	case "diff":
		a.review.Draw(a.screen, inner, th, a.search.OverlayFor(ViewReview, "", nil))
	case "terminal":
		a.terminal.Draw(a.screen, inner, uid, focused, th, a.search.OverlayFor(ViewTerminal, uid, nil))
	case "files":
		a.files.Draw(a.screen, inner, th)
	case "config":
		a.settings.Draw(a.screen, inner, th)
	case "group":
		a.groupsInbox.DrawGroups(a.screen, inner, th)
	default:
		drawClippedText(a.screen, inner.X, inner.Y, inner.W, "Pane ("+kind+")", th.Base)
	}
}

func drawActiveView(a *App, body Rect, mode ViewMode, paneUID string, connected bool, th Theme) {
	switch mode {
	case ViewAgent:
		drawPaneByKind(a, "agent", paneUID, body, true, connected, th)
	case ViewReview:
		a.review.Draw(a.screen, body, th, a.search.OverlayFor(ViewReview, "", nil))
	case ViewTasks:
		a.tasks.Draw(a.screen, body, th)
	case ViewTerminal:
		a.terminal.Draw(a.screen, body, paneUID, true, th, a.search.OverlayFor(ViewTerminal, paneUID, nil))
	case ViewInbox:
		a.groupsInbox.DrawInbox(a.screen, body, th)
	case ViewGroups:
		a.groupsInbox.DrawGroups(a.screen, body, th)
	case ViewFiles:
		a.files.Draw(a.screen, body, th)
	case ViewGit:
		a.git.Draw(a.screen, body, th)
	case ViewSettings:
		a.settings.Draw(a.screen, body, th)
	default:
		drawPaneByKind(a, "agent", paneUID, body, true, connected, th)
	}
}

func activeSearchTarget(a *App) (ViewMode, string) {
	a.mu.RLock()
	activeView := a.view.ActiveView
	paneUID := a.view.FocusedPaneUID
	var paneKind string
	if p := findPaneByUID(a.workspace, paneUID); p != nil {
		paneKind = p.Kind
	}
	a.mu.RUnlock()

	switch activeView {
	case ViewAgent, ViewTerminal, ViewReview:
		return activeView, paneUID
	case ViewWorkbench:
		switch paneKind {
		case "terminal":
			return ViewTerminal, paneUID
		case "diff":
			return ViewReview, paneUID
		default:
			return ViewAgent, paneUID
		}
	default:
		return "", ""
	}
}
