package app

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *WorkbenchModel) handleWorkspaceSnapshot(msg store.WorkspaceSnapshotMsg) runtime.Cmd {
	wasBanner := m.shouldShowReconnectBanner()
	prevFocused := m.store.FocusedPaneUID
	prevWSID := m.store.FocusedWorkspaceID
	applied := m.store.ApplyWorkspaceSnapshotMsg(msg)
	if msg.Err != nil {
		errCmd := m.pushNotification(kit.ToastError, "Sync", msg.Err.Error())
		if wasBanner != m.shouldShowReconnectBanner() {
			return runtime.Batch(m.syncPaneGeometries(true), errCmd)
		}
		return errCmd
	}
	if !applied {
		if wasBanner != m.shouldShowReconnectBanner() {
			return m.syncPaneGeometries(true)
		}
		return nil
	}
	if m.pendingFocusUID != "" {
		if m.store.FocusPane(m.pendingFocusUID) {
			m.pendingFocusUID = ""
		} else if p := m.findPaneByTarget(m.pendingFocusUID); p != nil {
			if m.store.FocusPane(p.UID) {
				m.pendingFocusUID = ""
			}
		}
	}
	if m.store.FocusedPaneUID != prevFocused {
		m.restoreThemePreview()
		m.clearTerminalProgressOnFocusChange()
	}
	m.reconcileLiveAgentOverlays(msg.Seq)
	m.pruneClosedPanes()
	wsChanged := false
	if ws := m.store.ActiveWorkspace(); ws != nil {
		m.recordRecentWorkspace(ws.ID)
		wsChanged = ws.ID != prevWSID || m.ops.gitStatusWSID != ws.ID
	}
	m.syncAttentionAndNotify()
	m.syncSplitTreeFromStore()
	if m.overlay == overlayWorkspaces {
		m.populateWorkspacePicker()
	}
	geoCmd := m.syncPaneGeometries(wasBanner != m.shouldShowReconnectBanner())
	bcastCmd := m.broadcastToVisiblePanes(msg)
	openCmd := m.flushPendingOpenFile()
	diffCmd := m.flushPendingDiffAction()
	grpCmd := m.flushPendingGroupSelect()
	cfgCmd := m.flushPendingConfigSection()
	agCmd := m.flushPendingAgentAction()
	var gitStatusCmd, scriptsCmd runtime.Cmd
	if wsChanged {
		gitStatusCmd = m.loadActiveWorkspaceGitStatusCmd()
		scriptsCmd = m.loadOpsScriptsSilentCmd()
	}
	var initFileCmd runtime.Cmd
	if m.pendingInitialFile != "" && len(m.store.Snapshot.Workspaces) > 0 {
		target := m.pendingInitialFile
		m.pendingInitialFile = ""
		initFileCmd = m.openFileInFilesPane(target, 0)
	}
	return runtime.Batch(geoCmd, bcastCmd, openCmd, diffCmd, grpCmd, cfgCmd, agCmd, gitStatusCmd, scriptsCmd, initFileCmd)
}

func (m *WorkbenchModel) handleEventEnvelope(msg store.EventEnvelopeMsg) runtime.Cmd {
	needsRefresh := m.store.ApplyEvent(msg.Event)
	var cmds []runtime.Cmd
	if msg.Event.Type == "pane.bell" && msg.Event.PaneUID != "" {
		isFocused := msg.Event.PaneUID == m.store.FocusedPaneUID && m.windowFocused && !m.sidebarFocused && m.overlay == overlayNone
		title := "Dodo · Bell"
		body := "Terminal bell"
		if p := m.lookupPaneInfo(msg.Event.PaneUID); p != nil {
			lbl := displayPaneTitle(*p, m.panes[p.UID])
			title = "Dodo · " + lbl
			body = lbl + " rang terminal bell"
		}
		m.sendDesktopNotificationFor(notifyBell, "bell:"+msg.Event.PaneUID, title, body, isFocused, !isFocused)
	}
	if strings.HasPrefix(msg.Event.Type, "external_agent.") {
		m.handleExternalAgentEvent(msg.Event)
	}
	if strings.HasPrefix(msg.Event.Type, "git.") {
		if gcmd := m.loadActiveWorkspaceGitStatusCmd(); gcmd != nil {
			cmds = append(cmds, gcmd)
		}
	}
	if msg.Event.PaneUID != "" {
		if cmd := m.forwardToPaneUID(msg.Event.PaneUID, msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if msg.Event.PaneUID == "" ||
		strings.HasPrefix(msg.Event.Type, "inbox.") ||
		strings.HasPrefix(msg.Event.Type, "config.") ||
		strings.HasPrefix(msg.Event.Type, "group.") ||
		strings.HasPrefix(msg.Event.Type, "task.") {
		if cmd := m.handleGlobalDomainEvent(msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if needsRefresh {
		cmds = append(cmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) handleTerminalFrame(msg store.TerminalFrameMsg) runtime.Cmd {
	var cmds []runtime.Cmd
	if msg.Frame.ClipboardOSC52 != "" {
		if cmd := m.copyText(msg.Frame.ClipboardOSC52); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if msg.Frame.NotifyBody != "" || msg.Frame.NotifyTitle != "" {
		title := msg.Frame.NotifyTitle
		if title == "" {
			title = "Terminal"
		}
		m.sendDesktopNotification("term:"+msg.PaneUID, title, msg.Frame.NotifyBody)
		if cmd := m.pushNotification(kit.ToastInfo, title, msg.Frame.NotifyBody); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	m.forwardTerminalProgress(msg.PaneUID, msg.Frame.ProgressState, msg.Frame.ProgressValue)
	forwarded := msg
	forwarded.Frame.ClipboardOSC52 = ""
	// Keep NotifyTitle/NotifyBody on forwarded frame so terminal.Model updates
	// its unfocused notify badge (m.hasNotify), while suppressing duplicate
	// ctx.Notify toast emission inside forwardToPaneUIDNoNotify.
	if cmd := m.forwardToPaneUIDNoNotify(msg.PaneUID, forwarded); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) handleAgentStream(msg store.AgentStreamMsg) runtime.Cmd {
	stale := false
	if msg.PaneUID != "" {
		if msg.Event.ResyncRequired || msg.Event.Kind == "resync_required" {
			m.agentRevisions[msg.PaneUID] = 0
		} else {
			rev := msg.Event.Revision
			if msg.Event.Snapshot != nil && msg.Event.Snapshot.Revision > rev {
				rev = msg.Event.Snapshot.Revision
			}
			if rev > 0 && rev < m.agentRevisions[msg.PaneUID] {
				stale = true
			} else if rev > m.agentRevisions[msg.PaneUID] {
				m.agentRevisions[msg.PaneUID] = rev
			}
		}
	}
	if !stale {
		m.syncAgentStreamIntoStore(msg)
	}
	return m.forwardToPaneUID(msg.PaneUID, msg)
}

func (m *WorkbenchModel) handleActionResult(msg store.ActionResultMsg) runtime.Cmd {
	if msg.Err != nil {
		toastCmd := m.pushToast(kit.ToastError, msg.Action, msg.Err.Error())
		if msg.Action == "set_split_ratio" || msg.Action == "move_tab" {
			return runtime.Batch(toastCmd, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
		}
		return toastCmd
	}
	var cmds []runtime.Cmd
	if msg.Notice != "" && !isSilentActionResult(msg.Action) {
		cmds = append(cmds, m.pushToast(kit.ToastSuccess, "", msg.Notice))
	}
	switch msg.Action {
	case "zoom_pane":
		if msg.Zoomed != nil {
			if *msg.Zoomed {
				if msg.PaneUID != "" {
					m.store.SetLocalZoom(msg.PaneUID)
				}
			} else {
				m.store.SetLocalZoom("")
				if !m.isMultiClient() {
					m.clearActiveTabServerZoom()
				}
			}
		}
	case "toggle_popup":
		if msg.Popup != nil {
			m.applyOptimisticPopup(msg.Popup)
			if msg.Popup.Visible && msg.PaneUID != "" {
				m.pendingFocusUID = msg.PaneUID
				m.store.FocusPane(msg.PaneUID)
				m.sidebarFocused = false
			}
			if geoCmd := m.syncPaneGeometries(false); geoCmd != nil {
				cmds = append(cmds, geoCmd)
			}
		}
	case "close_popup":
		m.applyOptimisticPopup(&appport.PopupResult{OK: true, Visible: false})
	case "split_pane":
		if m.store.EffectiveZoomPaneUID() != "" {
			m.store.SetLocalZoom("")
			m.clearActiveTabServerZoom()
		}
		if msg.PaneUID != "" {
			m.pendingFocusUID = msg.PaneUID
		}
	case "new_tab", "new_workspace":
		if msg.PaneUID != "" {
			m.pendingFocusUID = msg.PaneUID
		}
	}
	if actionRequiresRefresh(msg.Action) && !m.isDragActive() {
		cmds = append(cmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
	}
	return runtime.Batch(cmds...)
}

func isSilentActionResult(action string) bool {
	switch action {
	case "focus_pane", "resize_pane", "set_split_ratio", "move_tab",
		"split_pane", "close_pane", "zoom_pane", "swap_pane",
		"apply_preset", "balance_layout", "show_pane", "rename_pane",
		"new_workspace", "switch_workspace", "kill_workspace", "rename_workspace",
		"new_tab", "switch_tab", "close_tab", "rename_tab",
		"toggle_popup", "close_popup":
		return true
	}
	return false
}

func actionRequiresRefresh(action string) bool {
	switch action {
	case "split_pane", "close_pane", "resize_pane", "set_split_ratio",
		"zoom_pane", "swap_pane", "apply_preset", "balance_layout",
		"hide_pane", "show_pane", "rename_pane", "respawn_pane",
		"new_workspace", "switch_workspace", "kill_workspace", "rename_workspace",
		"new_tab", "switch_tab", "close_tab", "rename_tab", "move_tab",
		"break_pane", "join_pane", "move_pane_root", "merge_tab",
		"toggle_popup", "close_popup", "toggle_sync_input":
		return true
	}
	return false
}

func (m *WorkbenchModel) applyOptimisticPopup(res *appport.PopupResult) {
	if res == nil {
		return
	}
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return
	}
	for i := range m.store.Snapshot.Workspaces {
		if m.store.Snapshot.Workspaces[i].ID == ws.ID {
			if !res.Visible {
				if m.store.Snapshot.Workspaces[i].Floating != nil {
					m.store.Snapshot.Workspaces[i].Floating.Visible = false
				}
			} else if res.Floating != nil {
				cp := *res.Floating
				cp.Visible = true
				m.store.Snapshot.Workspaces[i].Floating = &cp
			}
			break
		}
	}
}

func (m *WorkbenchModel) clearActiveTabServerZoom() {
	ws := m.store.ActiveWorkspace()
	tab := m.store.ActiveTab()
	if ws == nil {
		return
	}
	for i := range m.store.Snapshot.Workspaces {
		w := &m.store.Snapshot.Workspaces[i]
		if w.ID != ws.ID {
			continue
		}
		w.ZoomedPaneID = 0
		if tab != nil {
			for j := range w.Tabs {
				if w.Tabs[j].ID == tab.ID {
					w.Tabs[j].ZoomedPaneID = 0
					break
				}
			}
		}
		break
	}
}
