package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
)

// RestoreOptions customizes how RestoreWorkbenchSnapshot reconstructs state.
type RestoreOptions struct {
	// AsyncAgents runs potentially slow session resumes and git branch probes in
	// a background goroutine so daemon startup never blocks SignalReady().
	AsyncAgents bool
	// AsyncViews restores file previews in the background and schedules visible shells first with up to four shell workers.
	AsyncViews bool
}

// SetSessionRestoredHandler registers a callback for successful restores,
// including restores inside mux.batch. It runs outside the workbench lock.
func (m *WorkspaceManager) SetSessionRestoredHandler(fn func()) {
	m.cbMu.Lock()
	m.onSessionRestored = fn
	m.cbMu.Unlock()
}

// SetSessionPausedHandler registers a callback invoked whenever SessionService
// enters a snapshot-protection pause state (e.g. Dispose("keep") or incompatible snapshot).
func (m *WorkspaceManager) SetSessionPausedHandler(fn func()) {
	m.cbMu.Lock()
	m.onSessionPaused = fn
	m.cbMu.Unlock()
}

// RestoreWorkbenchSnapshot reconstructs workspaces, tabs, BSP splits, hidden
// panels (preserving in-place sibling restoration), terminal CWDs/sub-tabs,
// open files, and Agent sessions. Arbitrary shell Cmd fields are intentionally
// never auto-executed during session resurrection for safety.
func (m *WorkspaceManager) RestoreWorkbenchSnapshot(ctx context.Context, snap daemon.WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return m.RestoreWorkbenchSnapshotWithOptions(ctx, snap, RestoreOptions{})
}

// RestoreWorkbenchSnapshotWithOptions reconstructs the workbench snapshot using opts.
func (m *WorkspaceManager) RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	if len(snap.Workspaces) == 0 {
		return nil, fmt.Errorf("snapshot has no workspaces")
	}
	res := &WorkbenchRestoreResult{
		SidebarOpen:  snap.SidebarOpen,
		SidebarWidth: snap.SidebarWidth,
	}

	type agentRestoreTask struct {
		ag         *AgentController
		agentID    string
		sessionID  string
		providerID string
		model      string
		mode       string
		wsRoot     string
		wsID       int
		paneID     int
	}
	type fileOpenTask struct {
		fc     *FilesController
		path   string
		wsID   int
		paneID int
	}
	var agentTasks []agentRestoreTask
	var agentPanes []*Pane
	var fileTasks []fileOpenTask
	var starts []terminalStart
	var queue *[]terminalStart
	if opts.AsyncViews {
		queue = &starts
	}
	var toClose []*Pane

	m.mu.Lock()
	// Collect existing panes (including floating popup panes) to close after releasing lock.
	for _, oldWS := range m.workspaces {
		for _, p := range oldWS.Panes {
			toClose = append(toClose, p)
		}
		if oldWS.Floating != nil && oldWS.Floating.Pane != nil {
			toClose = append(toClose, oldWS.Floating.Pane)
			oldWS.Floating = nil
		}
	}
	m.workspaces = nil
	m.nextWSID = 1
	m.nextPaneID = 1
	m.lastPaneID = 0

	var createdWS []*Workspace
	for wsIdx, wsSpec := range snap.Workspaces {
		wsRoot := strings.TrimSpace(wsSpec.Root)
		if wsRoot == "" {
			wsRoot = m.root
		}
		wsRoot = filepath.Clean(wsRoot)
		isWT := wsSpec.IsWorktree || (wsSpec.Worktree != "" && wsRoot != m.root)
		if isWT {
			if st, err := os.Stat(wsRoot); err != nil || !st.IsDir() {
				msg := fmt.Sprintf("skipped missing worktree %q (%s)", wsSpec.Workspace, wsRoot)
				res.Warnings = append(res.Warnings, msg)
				res.Report.Add(RestoreReportItem{
					Category: "layout",
					ID:       fmt.Sprintf("ws-%d", wsIdx+1),
					Label:    wsSpec.Workspace,
					Status:   "skipped",
					Detail:   msg,
				})
				continue
			}
		} else {
			if st, err := os.Stat(wsRoot); err != nil || !st.IsDir() {
				wsRoot = m.root
			}
		}

		title := strings.TrimSpace(wsSpec.Workspace)
		if title == "" {
			if wsIdx == 0 {
				title = "main"
			} else {
				title = fmt.Sprintf("workspace-%d", m.nextWSID)
			}
		}
		branch := wsSpec.Worktree
		ws := m.newEmptyWorkspaceLocked(title, wsRoot, isWT, branch, wsSpec.BaseRef)
		if wsSpec.WorkspaceID > 0 {
			usedWSID := false
			for _, existing := range m.workspaces {
				if existing.ID == wsSpec.WorkspaceID {
					usedWSID = true
					break
				}
			}
			if !usedWSID {
				ws.ID = wsSpec.WorkspaceID
				if ws.ID >= m.nextWSID {
					m.nextWSID = ws.ID + 1
				}
			}
		}
		if ValidEntityUID(wsSpec.UID, UIDPrefixWorkspace) {
			ws.UID = wsSpec.UID
		}

		tabs := wsSpec.Tabs
		if len(tabs) == 0 {
			tabs = []daemon.MuxTabLayoutSpec{{
				Active: true,
				Layout: &daemon.MuxLayoutNodeSpec{Kind: string(PaneAgent), Focused: true},
			}}
		}

		var activeTab *WorkspaceTab
		usedTabIDs := map[int]bool{}
		for _, ts := range tabs {
			if ts.Layout == nil {
				continue
			}
			tabID := ws.nextTabID
			if ts.TabID > 0 && !usedTabIDs[ts.TabID] {
				tabID = ts.TabID
			}
			usedTabIDs[tabID] = true
			if tabID >= ws.nextTabID {
				ws.nextTabID = tabID + 1
			}
			tabUID := ts.UID
			if !ValidEntityUID(tabUID, UIDPrefixTab) {
				tabUID = NewEntityUID(UIDPrefixTab)
			}
			tab := &WorkspaceTab{
				ID:        tabID,
				UID:       tabUID,
				Title:     strings.TrimSpace(ts.Title),
				SyncInput: ts.SyncInput,
			}

			nodeToPane := map[int]int{}
			focusedPaneID := 0

			spawnLeaf := func(leaf *daemon.MuxLayoutNodeSpec) *Pane {
				kind, ok := NormalizePaneKind(leaf.Kind)
				if !ok || kind == "" {
					kind = PaneTerminal
				}
				spawnDir := strings.TrimSpace(leaf.TerminalCWD)
				if kind == PaneTerminal && len(leaf.Terms) > 0 && strings.TrimSpace(leaf.Terms[0].Dir) != "" {
					spawnDir = strings.TrimSpace(leaf.Terms[0].Dir)
				}
				if spawnDir == "" {
					spawnDir = strings.TrimSpace(leaf.Dir)
				}
				if spawnDir != "" {
					if !filepath.IsAbs(spawnDir) {
						spawnDir = filepath.Join(ws.Root, spawnDir)
					}
					if st, err := os.Stat(spawnDir); err != nil || !st.IsDir() {
						spawnDir = ws.Root
					}
				}
				spawnTitle := leaf.Title
				if kind == PaneTerminal && len(leaf.Terms) > 0 {
					if leaf.Terms[0].CustomTitle {
						spawnTitle = leaf.Terms[0].Title
					} else {
						spawnTitle = ""
					}
				}
				// Never execute leaf.Cmd on resurrection for safety.
				p := m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{
					startQueue:   queue,
					Dir:          spawnDir,
					Title:        spawnTitle,
					PresetPaneID: leaf.PaneID,
					PresetUID:    leaf.UID,
				})
				if kind == PaneGroup && leaf.GroupID != "" {
					p.GroupID = leaf.GroupID
				}
				res.Panes++
				if leaf.NodeID > 0 {
					nodeToPane[leaf.NodeID] = p.ID
				}
				// Restore additional terminal sub-tabs if recorded.
				if kind == PaneTerminal && len(leaf.Terms) > 1 {
					activeTermIdx := 0
					for ti, tspec := range leaf.Terms {
						if tspec.Active {
							activeTermIdx = ti
						}
						if ti == 0 {
							if len(p.Terms) > 0 && tspec.CustomTitle && tspec.Title != "" {
								p.Terms[0].SetTitleState(tspec.Title, true)
							}
							continue
						}
						tdir := strings.TrimSpace(tspec.Dir)
						if tdir != "" {
							if !filepath.IsAbs(tdir) {
								tdir = filepath.Join(ws.Root, tdir)
							}
							if st, err := os.Stat(tdir); err != nil || !st.IsDir() {
								tdir = ws.Root
							}
						}
						tTitle := ""
						if tspec.CustomTitle {
							tTitle = tspec.Title
						}
						m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{
							startQueue: queue,
							Dir:        tdir,
							Title:      tTitle,
						})
					}
					if activeTermIdx >= 0 && activeTermIdx < len(p.Terms) {
						p.ActiveTab = activeTermIdx
					}
				}
				if kind == PaneAgent && p.Agent != nil {
					agentPanes = append(agentPanes, p)
					agentTasks = append(agentTasks, agentRestoreTask{
						ag:         p.Agent,
						agentID:    strings.TrimSpace(leaf.AgentID),
						sessionID:  strings.TrimSpace(leaf.AgentSessionID),
						providerID: strings.TrimSpace(leaf.ProviderID),
						model:      strings.TrimSpace(leaf.Model),
						mode:       strings.TrimSpace(leaf.Mode),
						wsRoot:     ws.Root,
						wsID:       ws.ID,
						paneID:     p.ID,
					})
				}
				p.CustomTitle = strings.TrimSpace(leaf.Title)
				if kind == PaneTerminal {
					res.Report.Add(RestoreReportItem{
						Category:    "pty",
						ID:          fmt.Sprintf("pane-%d", p.ID),
						Label:       p.CustomTitle,
						Status:      "succeeded",
						Detail:      "PTY restarted in " + spawnDir + " (saved command not auto-executed)",
						WorkspaceID: ws.ID,
						PaneID:      p.ID,
					})
				}
				if kind == PaneFiles && strings.TrimSpace(leaf.File) != "" {
					fc := p.Files
					if fc == nil {
						fc = ws.Files
					}
					if fc != nil {
						fileTasks = append(fileTasks, fileOpenTask{fc: fc, path: strings.TrimSpace(leaf.File), wsID: ws.ID, paneID: p.ID})
					}
				}
				return p
			}

			var buildNode func(spec *daemon.MuxLayoutNodeSpec) *LayoutNode
			buildNode = func(spec *daemon.MuxLayoutNodeSpec) *LayoutNode {
				if spec.Left != nil && spec.Right != nil {
					axis := SplitHorizontal
					if strings.EqualFold(spec.Axis, "vertical") {
						axis = SplitVertical
					}
					ratio := spec.Ratio
					if ratio <= 0 {
						ratio = 0.50
					}
					return &LayoutNode{
						Axis:  axis,
						Ratio: clampRatio(ratio),
						Left:  buildNode(spec.Left),
						Right: buildNode(spec.Right),
					}
				}
				p := spawnLeaf(spec)
				if spec.Focused && focusedPaneID == 0 {
					focusedPaneID = p.ID
				}
				return &LayoutNode{PaneID: p.ID}
			}

			tab.Layout = buildNode(ts.Layout)
			if focusedPaneID == 0 {
				if ids := tab.Layout.LeafIDs(); len(ids) > 0 {
					focusedPaneID = ids[0]
				}
			}
			tab.ActivePaneID = focusedPaneID
			if ts.ZoomedNode > 0 {
				if pid, ok := nodeToPane[ts.ZoomedNode]; ok {
					tab.ZoomedPaneID = pid
				}
			}

			// Reconstruct hidden keep-alive panes with remapped sibling PaneIDs.
			for _, hs := range ts.HiddenPanes {
				paneCopy := hs.Pane
				p := spawnLeaf(&paneCopy)
				sibIDs := make([]int, 0, len(hs.Siblings))
				for _, snid := range hs.Siblings {
					if pid, ok := nodeToPane[snid]; ok {
						sibIDs = append(sibIDs, pid)
					}
				}
				axis := SplitHorizontal
				if strings.EqualFold(hs.Axis, "vertical") {
					axis = SplitVertical
				}
				ratio := hs.Ratio
				if ratio <= 0 {
					ratio = 0.50
				}
				tab.Hidden = append(tab.Hidden, &HiddenPane{
					GroupManaged: hs.GroupManaged,
					PaneID:       p.ID,
					Kind:         p.Kind,
					Siblings:     sibIDs,
					Axis:         axis,
					Ratio:        clampRatio(ratio),
					First:        hs.First,
				})
				res.HiddenPanes++
			}

			ws.tabs = append(ws.tabs, tab)
			res.Tabs++
			if ts.Active || activeTab == nil {
				activeTab = tab
			}
		}

		if len(ws.tabs) == 0 {
			t := &WorkspaceTab{ID: 1, UID: NewEntityUID(UIDPrefixTab)}
			p := m.newPaneLocked(ws, t, PaneAgent)
			t.Layout = &LayoutNode{PaneID: p.ID}
			t.ActivePaneID = p.ID
			ws.tabs = []*WorkspaceTab{t}
			activeTab = t
		}
		if wsSpec.NextTabID > ws.nextTabID {
			ws.nextTabID = wsSpec.NextTabID
		}
		ws.WorkspaceTab = activeTab
		m.workspaces = append(m.workspaces, ws)
		createdWS = append(createdWS, ws)
		res.Workspaces++
		res.Report.Add(RestoreReportItem{
			Category:    "layout",
			ID:          fmt.Sprintf("ws-%d", ws.ID),
			Label:       ws.Title,
			Status:      "succeeded",
			Detail:      fmt.Sprintf("%d tab(s)", len(ws.tabs)),
			WorkspaceID: ws.ID,
		})
	}
	if snap.NextWSID > m.nextWSID {
		m.nextWSID = snap.NextWSID
	}
	if snap.NextPaneID > m.nextPaneID {
		m.nextPaneID = snap.NextPaneID
	}

	// Safety net: ensure at least 1 main workspace exists even if every snapshot workspace vanished.
	if len(m.workspaces) == 0 {
		ws, _ := m.newWorkspaceLocked("main", m.root, false, "", "", PaneAgent)
		m.workspaces = append(m.workspaces, ws)
		createdWS = append(createdWS, ws)
		res.Workspaces = 1
		res.Tabs = 1
		res.Panes = 1
	}

	activeIdx := snap.ActiveWorkspace
	if activeIdx < 0 || activeIdx >= len(createdWS) {
		activeIdx = 0
	}
	m.activeWSID = createdWS[activeIdx].ID
	// Order after the full layout (including hidden and zoomed panes) is known.
	if len(starts) > 0 {
		jobs := make(chan func(context.Context), len(starts))
		for _, visible := range []bool{true, false} {
			for _, s := range starts {
				if m.isTabVisibleLocked(s.ws, s.pane, s.tab) == visible {
					jobs <- s.run
				}
			}
		}
		close(jobs)
		for range min(4, len(starts)) {
			m.spawnBG(func(ctx context.Context) {
				for job := range jobs {
					if ctx.Err() != nil {
						return
					}
					job(ctx)
				}
			})
		}
	}
	m.mu.Unlock()

	// Bind before asynchronous replay so Clear and the first new turn both
	// update the group member's saved session.
	if err := m.bindRestoredGroupSessions(agentPanes); err != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("restore group memory: %v", err))
	}

	// Tear down old panes asynchronously.
	for _, old := range toClose {
		go closePaneResources(old)
	}

	// Reserve generations before returning so a late restore cannot supersede
	// a file the user opens immediately after attaching.
	var restoreGen uint64
	if m.sessionSvc != nil {
		restoreGen = m.sessionSvc.currentRestoreGen()
	}
	for _, fo := range fileTasks {
		if opts.AsyncViews {
			gen := fo.fc.NextOpenGen()
			fo := fo
			m.spawnBG(func(ctx context.Context) {
				err := fo.fc.OpenFileWithGen(ctx, fo.path, gen)
				if m.sessionSvc != nil {
					item := RestoreReportItem{
						Category:    "layout",
						ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
						Label:       fo.path,
						Status:      "succeeded",
						WorkspaceID: fo.wsID,
						PaneID:      fo.paneID,
						FilePath:    fo.path,
					}
					if err != nil {
						item.Status = "failed"
						item.Detail = err.Error()
						item.Retryable = true
					}
					m.sessionSvc.recordAsyncRestoreItem(restoreGen, item)
				}
				if ctx.Err() == nil {
					m.emitChange()
				}
			})
		} else {
			if err := fo.fc.OpenFile(ctx, fo.path); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("open file %s: %v", fo.path, err))
				res.Report.Add(RestoreReportItem{
					Category:    "layout",
					ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
					Label:       fo.path,
					Status:      "failed",
					Detail:      err.Error(),
					Retryable:   true,
					WorkspaceID: fo.wsID,
					PaneID:      fo.paneID,
					FilePath:    fo.path,
				})
			} else {
				res.Report.Add(RestoreReportItem{
					Category:    "layout",
					ID:          fmt.Sprintf("file-%d-%s", fo.paneID, fo.path),
					Label:       fo.path,
					Status:      "succeeded",
					WorkspaceID: fo.wsID,
					PaneID:      fo.paneID,
					FilePath:    fo.path,
				})
			}
		}
	}

	runSlowTasks := func(taskCtx context.Context, recordRes bool) {
		for _, ws := range createdWS {
			if m.drainClosed.Load() {
				return
			}
			if st, err := m.backend.GitReadStatus(taskCtx, ws.Root); err == nil && st.Branch != "" {
				m.SetWorkspaceBranch(ws.ID, st.Branch)
			}
		}
		for _, at := range agentTasks {
			if m.drainClosed.Load() {
				return
			}
			if at.agentID != "" && at.agentID != at.ag.Snapshot().AgentID {
				if err := at.ag.SwitchAgent(at.agentID); err != nil && recordRes {
					res.Warnings = append(res.Warnings, fmt.Sprintf("agent switch %q: %v", at.agentID, err))
				}
			}
			if at.mode != "" {
				_ = at.ag.SetMode(at.mode)
			}
			if at.providerID != "" && at.model != "" && at.ag.Snapshot().IsNative {
				_ = at.ag.SetNativeProviderModel(at.providerID, at.model)
			}
			if at.sessionID != "" {
				if at.ag.BackendCapabilities().SupportsResume {
					exists, existErr := at.ag.SessionExists(at.sessionID)
					if existErr != nil {
						item := RestoreReportItem{
							Category:    "session",
							ID:          fmt.Sprintf("session-%d", at.paneID),
							Label:       at.sessionID,
							Status:      "failed",
							Detail:      existErr.Error(),
							Retryable:   true,
							WorkspaceID: at.wsID,
							PaneID:      at.paneID,
							SessionID:   at.sessionID,
						}
						if recordRes {
							res.Warnings = append(res.Warnings, fmt.Sprintf("check agent session %s: %v", at.sessionID, existErr))
							res.Report.Add(item)
						} else if m.sessionSvc != nil {
							m.sessionSvc.recordAsyncRestoreItem(restoreGen, item)
						}
						continue
					}
					if !exists {
						item := RestoreReportItem{
							Category:    "session",
							ID:          fmt.Sprintf("session-%d", at.paneID),
							Label:       at.sessionID,
							Status:      "skipped",
							Detail:      "saved agent session no longer exists in storage",
							WorkspaceID: at.wsID,
							PaneID:      at.paneID,
							SessionID:   at.sessionID,
						}
						if recordRes {
							res.Warnings = append(res.Warnings, fmt.Sprintf("agent session %s no longer exists in storage", at.sessionID))
							res.Report.Add(item)
						} else if m.sessionSvc != nil {
							m.sessionSvc.recordAsyncRestoreItem(restoreGen, item)
						}
						continue
					}
				}
				if err := at.ag.ResumeSession(at.sessionID); err != nil {
					item := RestoreReportItem{
						Category:    "session",
						ID:          fmt.Sprintf("session-%d", at.paneID),
						Label:       at.sessionID,
						Status:      "failed",
						Detail:      err.Error(),
						Retryable:   true,
						WorkspaceID: at.wsID,
						PaneID:      at.paneID,
						SessionID:   at.sessionID,
					}
					if recordRes {
						res.Warnings = append(res.Warnings, fmt.Sprintf("resume agent session %s: %v", at.sessionID, err))
						res.Report.Add(item)
					} else if m.sessionSvc != nil {
						m.sessionSvc.recordAsyncRestoreItem(restoreGen, item)
					}
				} else {
					item := RestoreReportItem{
						Category:    "session",
						ID:          fmt.Sprintf("session-%d", at.paneID),
						Label:       at.sessionID,
						Status:      "succeeded",
						WorkspaceID: at.wsID,
						PaneID:      at.paneID,
						SessionID:   at.sessionID,
					}
					if recordRes {
						res.ResumedAgent++
						res.Report.Add(item)
					} else if m.sessionSvc != nil {
						m.sessionSvc.recordAsyncRestoreItem(restoreGen, item)
					}
				}
			}
		}
		if !recordRes {
			m.emitChange()
		}
	}

	if opts.AsyncAgents {
		m.spawnBG(func(ctx context.Context) { runSlowTasks(ctx, false) })
	} else {
		runSlowTasks(ctx, true)
	}

	m.recordRestoredWorkerVerification(ctx, &res.Report)

	m.cbMu.RLock()
	restored := m.onSessionRestored
	m.cbMu.RUnlock()
	if restored != nil {
		restored()
	}
	m.emitChange()
	return res, nil
}

func (m *WorkspaceManager) recordRestoredWorkerVerification(ctx context.Context, report *RestoreReport) {
	if m == nil || report == nil {
		return
	}
	m.orch.mu.Lock()
	eng := m.orch.engine
	m.orch.mu.Unlock()
	var out o.Response
	var err error
	if eng != nil {
		out, err = eng.Do(ctx, o.Request{Op: "run.active"})
	} else if path := m.orchestrationPath(); path != "" {
		if _, statErr := os.Stat(path); statErr == nil {
			if st, openErr := o.OpenReadOnly(path); openErr == nil {
				defer st.Close()
				out, err = st.Do(ctx, o.Request{Op: "run.active"})
			} else {
				return
			}
		} else {
			return
		}
	} else {
		return
	}
	if err != nil {
		return
	}
	for _, r := range out.Runs {
		for _, t := range r.Tasks {
			d := t.Current()
			if d == nil {
				continue
			}
			if d.Status == "unknown" || d.Status == "running" || d.Status == "dispatching" {
				report.Add(RestoreReportItem{
					Category: "worker",
					ID:       d.ID,
					Label:    fmt.Sprintf("%s/%s (%s)", r.ID, t.ID, d.Agent),
					Status:   "needs_verify",
					Detail:   "verify external worker status before retrying or cancelling",
				})
			}
		}
	}
}

// RetryFailedRestoreItems re-attempts every retryable failed item in report
// (such as reopened file previews or agent session resumes) and returns an
// updated RestoreReport.
func (m *WorkspaceManager) RetryFailedRestoreItems(ctx context.Context, report *RestoreReport) RestoreReport {
	var updated RestoreReport
	if report == nil {
		return updated
	}
	updated.MigratedFrom = report.MigratedFrom
	updated.MigrationBackup = report.MigrationBackup
	for _, item := range report.Items {
		if item.Status != "failed" || !item.Retryable {
			updated.Add(item)
			continue
		}
		var err error
		wsByIDLocked := func(wsID int) *Workspace {
			for _, ws := range m.workspaces {
				if ws.ID == wsID {
					return ws
				}
			}
			return nil
		}
		switch {
		case item.Category == "layout" && item.FilePath != "":
			m.mu.RLock()
			var fc *FilesController
			if ws := wsByIDLocked(item.WorkspaceID); ws != nil {
				if p := ws.Panes[item.PaneID]; p != nil && p.Files != nil {
					fc = p.Files
				} else {
					fc = ws.Files
				}
			}
			m.mu.RUnlock()
			if fc == nil {
				err = fmt.Errorf("files controller unavailable for pane %d", item.PaneID)
			} else {
				err = fc.OpenFile(ctx, item.FilePath)
			}
		case item.Category == "session" && item.SessionID != "":
			m.mu.RLock()
			var ag *AgentController
			if ws := wsByIDLocked(item.WorkspaceID); ws != nil {
				if p := ws.Panes[item.PaneID]; p != nil {
					ag = p.Agent
				}
			}
			m.mu.RUnlock()
			if ag == nil {
				err = fmt.Errorf("agent pane %d unavailable", item.PaneID)
			} else {
				err = ag.ResumeSession(item.SessionID)
			}
		default:
			updated.Add(item)
			continue
		}
		next := item
		if err != nil {
			next.Status = "failed"
			next.Detail = err.Error()
		} else {
			next.Status = "succeeded"
			next.Detail = "retried successfully"
			next.Retryable = false
		}
		updated.Add(next)
	}
	m.emitChange()
	return updated
}
