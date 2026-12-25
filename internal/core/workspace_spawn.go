package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

func (m *WorkspaceManager) newEmptyWorkspaceLocked(title, root string, isWT bool, branch, baseRef string) *Workspace {
	id := m.nextWSID
	m.nextWSID++
	ws := &Workspace{
		ID:         id,
		UID:        NewEntityUID(UIDPrefixWorkspace),
		Title:      title,
		Root:       filepath.Clean(root),
		IsWorktree: isWT,
		Branch:     branch,
		BaseRef:    baseRef,
		Panes:      map[int]*Pane{},
		nextTabID:  1,
		Review:     NewReviewController(root, m.backend, m.emitChange),
		Files:      NewFilesController(root, m.backend),
	}
	checkoutRoot := ws.Root
	ws.Review.SetOnCheckout(func(branch string) { m.syncCheckoutBranch(checkoutRoot, branch) })
	if ws.Files != nil {
		fc := ws.Files
		m.spawnBG(func(ctx context.Context) {
			if err := fc.RefreshTree(ctx); err != nil || ctx.Err() != nil {
				return
			}
			m.emitChange()
		})
	}
	return ws
}

func (m *WorkspaceManager) newWorkspaceLocked(title, root string, isWT bool, branch, baseRef string, kind PaneKind) (*Workspace, *Pane) {
	ws := m.newEmptyWorkspaceLocked(title, root, isWT, branch, baseRef)
	return ws, m.newWorkspaceTabLocked(ws, kind)
}

func (m *WorkspaceManager) newWorkspaceTabLocked(ws *Workspace, kind PaneKind) *Pane {
	return m.newWorkspaceTabWithOptsLocked(ws, kind, terminalSpawnOpts{})
}

func (m *WorkspaceManager) newWorkspaceTabWithOptsLocked(ws *Workspace, kind PaneKind, opts terminalSpawnOpts) *Pane {
	tab := &WorkspaceTab{
		ID:  ws.nextTabID,
		UID: NewEntityUID(UIDPrefixTab),
	}
	ws.nextTabID++
	p := m.newPaneWithOptsLocked(ws, tab, kind, opts)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	ws.WorkspaceTab = tab
	return p
}

func (m *WorkspaceManager) paneMuxEnvForLocked(ws *Workspace, tab *WorkspaceTab, p *Pane) []string {
	wsID, tabID, paneID := 0, 0, 0
	wsUID, paneUID := "", ""
	if ws != nil {
		wsID = ws.ID
		wsUID = ws.UID
	}
	if tab != nil {
		tabID = tab.ID
	} else if p != nil && p.tab != nil {
		tabID = p.tab.ID
	}
	if p != nil {
		paneID = p.ID
		paneUID = p.UID
	}
	env := []string{
		fmt.Sprintf("DODO_WORKSPACE_ID=%d", wsID),
	}
	if ref := WorkspaceRef(wsID); ref != "" {
		env = append(env, "DODO_WORKSPACE_REF="+ref)
	}
	if wsUID != "" {
		env = append(env, "DODO_WORKSPACE_UID="+wsUID)
	}
	if ref := TabRef(wsID, tabID); ref != "" {
		env = append(env, "DODO_TAB_REF="+ref)
	}
	if ref := PaneRef(wsID, tabID, paneID); ref != "" {
		env = append(env, "DODO_PANE_REF="+ref)
	}
	if paneUID != "" {
		env = append(env, "DODO_PANE_UID="+paneUID)
	}
	if m.daemonID != "" {
		env = append(env, "DODO_DAEMON_ID="+m.daemonID)
	}
	if m.daemonSock != "" {
		if exe, err := os.Executable(); err == nil {
			env = append(env, "DODO_CLI="+exe)
		}
		env = append(env, "DODO_DAEMON_SOCK="+m.daemonSock)
	}
	if m.inbox != nil && m.inbox.Path() != "" {
		env = append(env, "DODO_INBOX_FILE="+m.inbox.Path())
	}
	return env
}

func (m *WorkspaceManager) paneMuxEnvLocked(wsID, paneID int) []string {
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cand.ID == wsID {
			ws = cand
			if paneID > 0 {
				p = cand.Panes[paneID]
			}
			break
		}
	}
	if ws != nil && p != nil {
		return m.paneMuxEnvForLocked(ws, p.tab, p)
	}
	var tab *WorkspaceTab
	if ws != nil {
		tab = ws.WorkspaceTab
	}
	env := m.paneMuxEnvForLocked(ws, tab, p)
	if ws == nil && wsID > 0 {
		env = append(env, "DODO_WORKSPACE_REF="+WorkspaceRef(wsID))
	}
	return env
}

func (m *WorkspaceManager) newPaneLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
	return m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{})
}

func (m *WorkspaceManager) newPaneWithOptsLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind, termOpts terminalSpawnOpts) *Pane {
	id := m.nextPaneID
	if termOpts.PresetPaneID > 0 {
		used := false
		for _, existingWS := range m.workspaces {
			if existingWS.Panes[termOpts.PresetPaneID] != nil {
				used = true
				break
			}
		}
		if !used && ws.Panes[termOpts.PresetPaneID] == nil {
			id = termOpts.PresetPaneID
		}
	}
	if id >= m.nextPaneID {
		m.nextPaneID = id + 1
	}
	uid := termOpts.PresetUID
	if !ValidEntityUID(uid, UIDPrefixPane) {
		uid = NewEntityUID(UIDPrefixPane)
	}
	p := &Pane{
		ID:        id,
		UID:       uid,
		Kind:      kind,
		tab:       tab,
		NextTabID: 1,
	}
	switch kind {
	case PaneAgent:
		p.Agent = NewAgentController(ws.Root, m.cfg, m.backend, ws.Review, m.emitChange)
		if m.agentBackend != nil {
			p.Agent.SetAgentBackend(m.agentBackend)
		}
		p.Agent.SetStreamNotify(m.emitStreamPaint)
		wsID := ws.ID
		tabID := tab.ID
		paneID := id
		paneUID := p.UID
		p.Agent.SetOnFullCompact(func() {
			m.Groups().clearGroupPaneSessionDigest(paneUID)
		})
		p.Agent.SetOrchestrationTools(append(m.Orchestration().workerTools(paneUID, termOpts.ExtraEnv), m.Groups().groupTools(paneUID)...))
		isGroupMember := envVarValue(termOpts.ExtraEnv, "DODO_GROUP_ID") != ""
		isDispatchedWorker := envVarValue(termOpts.ExtraEnv, "DODO_DISPATCH_ID") != ""
		p.Agent.ConfigureToolScope(isGroupMember, false, isDispatchedWorker)
		p.Agent.SetCommandPIDHook(func(pid int) func() {
			return m.Groups().registerAgentCmdPID(pid, paneUID)
		})
		p.Agent.SetInboxHandler(func(ctx context.Context, req agentport.InboxRequest) (string, error) {
			agName := config.NativeAgentID
			if snap := p.Agent.Summary(); snap.AgentID != "" {
				agName = snap.AgentID
			}
			return m.Inbox().HandleAgentTool(ctx, wsID, paneID, agName, req)
		})
		p.Agent.SetMuxHooks(append(m.paneMuxEnvForLocked(ws, tab, p), termOpts.ExtraEnv...), func(evType, detail string) {
			m.publishEvent(events.Event{
				Type:        evType,
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				PaneUID:     paneUID,
				Detail:      detail,
			})
			switch evType {
			case "agent.permission":
				agID := config.NativeAgentID
				if snap := p.Agent.Summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Permission requested"
				if strings.TrimSpace(detail) != "" {
					title = "Permission: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "human",
					Kind:        "permission",
					Event:       "PermissionRequest",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			case "agent.error":
				agID := config.NativeAgentID
				if snap := p.Agent.Summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Agent error"
				if strings.TrimSpace(detail) != "" {
					title = "Error: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "human",
					Kind:        "error",
					Event:       "Error",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			}
		})
	case PaneTerminal:
		m.spawnTerminalTabWithOptsLocked(ws, p, termOpts)
	case PaneDiff:
		rev := ws.Review
		m.spawnBG(func(ctx context.Context) {
			_ = rev.RefreshFromGit(ctx)
			if ctx.Err() == nil {
				m.emitChange()
			}
		})
	case PaneFiles:
		fc := NewFilesController(ws.Root, m.backend)
		p.Files = fc
		m.spawnBG(func(ctx context.Context) {
			_ = fc.RefreshTree(ctx)
			if ctx.Err() == nil {
				m.emitChange()
			}
		})
	}
	if ct := strings.TrimSpace(termOpts.Title); ct != "" {
		p.CustomTitle = ct
	}
	ws.Panes[id] = p
	m.publishEvent(events.Event{
		Type:        "pane.created",
		WorkspaceID: ws.ID,
		TabID:       tab.ID,
		PaneID:      id,
		PaneUID:     p.UID,
		Detail:      string(kind),
	})
	return p
}

func (m *WorkspaceManager) spawnTerminalTabLocked(ws *Workspace, p *Pane, cmdOverride string) *TerminalTab {
	return m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Cmd: cmdOverride})
}

func (m *WorkspaceManager) spawnTerminalTabWithOptsLocked(ws *Workspace, p *Pane, spawnOpts terminalSpawnOpts) *TerminalTab {
	tabID := p.NextTabID
	p.NextTabID++
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	if spawnOpts.program != "" {
		shell = spawnOpts.program
	}
	title := strings.TrimSpace(spawnOpts.Title)
	customTitle := title != ""
	if title == "" {
		title = filepath.Base(shell)
		if title == "" {
			title = "shell"
		}
	}
	dir := strings.TrimSpace(spawnOpts.Dir)
	if dir == "" {
		dir = ws.Root
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(ws.Root, dir)
	}
	dir = filepath.Clean(dir)
	wsTabID := 0
	if p.tab != nil {
		wsTabID = p.tab.ID
	}
	tab := &TerminalTab{
		ID:          tabID,
		Title:       title,
		CustomTitle: customTitle,
		Dir:         dir,
		wsID:        ws.ID,
		wsTabID:     wsTabID,
		paneID:      p.ID,
	}
	if !m.skipTermPTY {
		env := m.paneMuxEnvForLocked(ws, p.tab, p)
		if len(spawnOpts.ExtraEnv) > 0 {
			env = append(env, spawnOpts.ExtraEnv...)
		}
		wsID := ws.ID
		paneID := p.ID
		tc := m.effectiveTerminalColorsLocked()
		isLight := tc.IsLight
		var isLightPtr *bool
		if tc.BG != nil || tc.IsLightKnown {
			isLightPtr = &isLight
		}
		shellArgs := m.cfg.ShellArgs
		disableSI := !m.cfg.ShellIntegrationEnabled()
		if spawnOpts.program != "" {
			shellArgs = spawnOpts.programArgs
			disableSI = true
		}
		directCmd := spawnOpts.DirectCmd && strings.TrimSpace(spawnOpts.Cmd) != ""
		if directCmd {
			shellArgs = shellDirectCommandArgs(shell, strings.TrimSpace(spawnOpts.Cmd))
			disableSI = true
		}
		sessionReady := make(chan struct{})
		discarded := false // published by closing sessionReady
		opts := terminal.StartOptions{
			Shell:                   shell,
			Args:                    shellArgs,
			Dir:                     dir,
			Width:                   100,
			Height:                  30,
			ScrollbackLines:         m.cfg.TerminalScrollback,
			DefaultFG:               tc.FG,
			DefaultBG:               tc.BG,
			Palette:                 tc.Palette,
			IsLight:                 isLightPtr,
			Env:                     env,
			DisableShellIntegration: disableSI,
			DirectProgram:           spawnOpts.program != "",
			OnDataReady: func() {
				m.termDrain.OnDataReady(wsID, paneID, tab)
				m.cbMu.RLock()
				fn := m.onTermDataReady
				m.cbMu.RUnlock()
				if fn != nil && !m.closed.Load() {
					fn(tab)
				}
			},
			OnClipboard: func(text string) {
				m.emitClipboard(text)
				if m.onTermClipboard != nil {
					m.termEvents.EnqueueHigh(func() {
						m.onTermClipboard(text)
					})
				}
			},
			OnProgress: func(info terminal.ProgressInfo) {
				m.termEvents.Enqueue(func() {
					m.publishEvent(events.Event{
						Type:        "pane.progress",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
						Detail:      fmt.Sprintf("%d:%d", int(info.State), info.Percent),
					})
					if m.onTermProgress != nil {
						m.onTermProgress(info)
					}
					m.emitTermOutput()
				})
			},
			OnNotification: func(n terminal.Notification) {
				tab.UnreadAlert.Store(true)
				title := n.Title
				if title == "" {
					if ref := PaneRef(wsID, wsTabID, paneID); ref != "" {
						title = "Terminal " + ref
					} else {
						title = "Terminal p" + strconv.Itoa(paneID)
					}
				}
				m.termEvents.EnqueueHigh(func() {
					m.publishEvent(events.Event{
						Type:        "pane.notify",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
						Detail:      n.Source,
						Text:        strings.TrimSpace(title + ": " + n.Body),
					})
					if m.Config().TerminalNotificationsToInbox() {
						_ = m.PostInbox(inbox.Message{
							WorkspaceID: wsID,
							PaneID:      paneID,
							From:        "terminal",
							To:          "human",
							Kind:        "alert",
							Event:       "terminal.notify",
							Title:       title,
							Body:        n.Body,
						})
					}
					if m.onTermNotify != nil {
						m.onTermNotify(title, n.Body)
					}
					m.emitChange()
				})
			},
			OnBell: func() {
				m.termEvents.Enqueue(func() {
					m.publishEvent(events.Event{
						Type:        "pane.bell",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
					})
				})
			},
			OnCommandFinished: func(exitCode int, hasCode bool) {
				clearedExt := p.externalAgent.Swap(nil) != nil
				clearedDet := p.detectedAgent.Swap(nil) != nil
				m.termEvents.EnqueueHigh(func() {
					ev := events.Event{
						Type:        "pane.cmd_done",
						WorkspaceID: wsID,
						TabID:       wsTabID,
						PaneID:      paneID,
					}
					if hasCode {
						ec := exitCode
						ev.ExitCode = &ec
					}
					m.publishEvent(ev)
					if clearedExt || clearedDet {
						m.emitChange()
					}
				})
			},
			OnExited: func(info terminal.ExitInfo) {
				if spawnOpts.cleanupProgram != nil {
					spawnOpts.cleanupProgram()
				}
				var closeFloating *Pane
				var closeLastApp bool
				// Wait until tab.Session is populated so fast-exiting commands
				// never skip the final FlushTerminalTab and lose output.
				<-sessionReady
				// A late start may have been discarded after close or restart.
				// Do not report an exit for the replacement pane.
				if discarded {
					return
				}
				// Drain any final buffered output before marking the tab exited.
				m.FlushTerminalTab(tab)
				tab.SetExited(info.Code, info.Err)
				m.mu.Lock()
				p.SetExternalAgent(nil)
				p.SetDetectedAgent(nil)
				if !m.closed.Load() && m.workspaceIndexLocked(ws) >= 0 {
					if ws.Floating != nil && ws.Floating.Pane == p {
						if info.Code == 0 && info.Err == nil && ws.Floating.CloseOnExit && p.ActiveTerminal() == tab {
							closeFloating = ws.Floating.Pane
							ws.Floating = nil
						}
					} else if info.Code == 0 && info.Err == nil {
						closeLastApp, _ = m.closeTerminalTabCascadeLocked(ws, p, tab)
					}
				}
				m.mu.Unlock()
				if closeFloating != nil {
					go closePaneResources(closeFloating)
				}
				ec := info.Code
				m.publishEvent(events.Event{
					Type:        "pane.exited",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
					ExitCode:    &ec,
				})
				m.emitChange()
				if closeLastApp {
					m.emitLastPaneExited()
				}
			},
		}
		if spawnOpts.interactive || spawnOpts.startQueue != nil {
			tab.startingAt = time.Now()
			p.Terms = append(p.Terms, tab)
			p.ActiveTab = len(p.Terms) - 1
			// Publish the layout immediately. Queued starts run after releasing
			// m.mu so restoration and worker dispatch can wait for the actual PTY.
			live := func() bool {
				return !m.closed.Load() && m.workspaceIndexLocked(ws) >= 0 && ws.Panes[p.ID] == p && slices.Contains(p.Terms, tab)
			}
			start := func(ctx context.Context) {
				m.mu.RLock()
				ok := live()
				m.mu.RUnlock()
				if !ok || ctx.Err() != nil {
					return
				}
				timer := time.AfterFunc(150*time.Millisecond, m.emitChange)
				sess, err := m.startTerminalWithOptions(ctx, opts)
				timer.Stop()
				m.mu.Lock()
				if !live() {
					discarded = true
					m.mu.Unlock()
					close(sessionReady)
					if sess != nil {
						sess.Close()
					}
					return
				}
				tab.VTMu.Lock()
				tab.startingAt = time.Time{}
				if err != nil {
					tab.Exited, tab.ExitErr = true, err
				} else {
					tab.Session = sess
					for _, in := range tab.pendingInput {
						in.send(sess)
					}
				}
				tab.pendingInput = nil
				tab.VTMu.Unlock()
				close(sessionReady)
				if sess != nil && sess.HasPendingOutput() {
					m.termDrain.OnDataReadyLocked(ws, p, tab)
				}
				m.mu.Unlock()
				m.emitChange()
			}
			if q := spawnOpts.startQueue; q != nil {
				*q = append(*q, terminalStart{ws, p, tab, start})
			} else {
				m.spawnBG(start)
			}
			return tab
		}
		var startedSess *terminal.Session
		if sess, err := m.startTerminalWithOptions(context.Background(), opts); err == nil {
			m.termDrain.StartBackground()
			tab.VTMu.Lock()
			tab.Session = sess
			tab.VTMu.Unlock()
			startedSess = sess
			close(sessionReady)
			if !directCmd && strings.TrimSpace(spawnOpts.Cmd) != "" {
				_ = sess.SendInput(spawnOpts.Cmd, terminal.InputOptions{Submit: true})
			}
		} else {
			close(sessionReady)
			tab.SetExited(0, err)
		}
		p.Terms = append(p.Terms, tab)
		p.ActiveTab = len(p.Terms) - 1
		if startedSess != nil && startedSess.HasPendingOutput() {
			m.termDrain.OnDataReadyLocked(ws, p, tab)
		}
		return tab
	}
	p.Terms = append(p.Terms, tab)
	p.ActiveTab = len(p.Terms) - 1
	return tab
}

func (m *WorkspaceManager) startTerminalWithOptions(ctx context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	if m.termStarter != nil {
		return m.termStarter.StartTerminalWithOptions(ctx, opts)
	}
	if ts, ok := m.backend.(TerminalStarter); ok {
		return ts.StartTerminalWithOptions(ctx, opts)
	}
	return terminal.StartWithOptions(opts)
}
