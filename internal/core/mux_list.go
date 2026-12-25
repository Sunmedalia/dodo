package core

import (
	"fmt"
	"strings"

	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
)

type paneInspectTask struct {
	wsIdx       int
	paneIdx     int
	customTitle bool
	detStatus   *DetectedTerminalAgent
	snap        terminal.MetadataSnapshot
	shellIdle   bool
}

func detectedAgentBadge(id, name string, det *DetectedTerminalAgent) *muxrpc.AgentBadge {
	badge := &muxrpc.AgentBadge{ID: id, Name: name}
	if det != nil && det.Agent == id {
		badge.Running = det.Running
		badge.Completed = det.CodexDone()
	}
	return badge
}

func applyInspectTasks(workspaces []*muxrpc.WorkspaceInfo, tasks []paneInspectTask) {
	for _, task := range tasks {
		if task.wsIdx < 0 || task.wsIdx >= len(workspaces) {
			continue
		}
		ws := workspaces[task.wsIdx]
		if task.paneIdx < 0 || task.paneIdx >= len(ws.Panes) {
			continue
		}
		insp := terminal.InspectSnapshot(task.snap)
		p := &ws.Panes[task.paneIdx]
		// Apply the same staleness rule as `mux wait --external-agent-ready`
		// so `ls` never reports a leftover hook state the waiter would ignore.
		applyExternalAgentStaleness(p, task.shellIdle, insp, task.detStatus)
		p.Foreground = insp.Foreground
		if insp.Agent != "" {
			p.DetectedAgent = detectedAgentBadge(insp.Agent, insp.AgentName, task.detStatus)
			if !task.customTitle {
				p.Title = insp.AgentName
			}
		} else if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
			// Live OS process inspection succeeded and confirmed no agent is running;
			// clear any stale cached DetectedAgent from the background inspector.
			p.DetectedAgent = nil
		}
		p.State = computeUnifiedPaneState(*p)
	}
}

// looksLikeHostCWDTitle reports whether an automatic shell OSC title is just
// a boilerplate "user@host:cwd" or raw directory path duplicating CWD.
func looksLikeHostCWDTitle(title, cwd string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	c := strings.TrimSpace(cwd)
	if c != "" && (t == c || strings.HasSuffix(t, ":"+c) || strings.HasSuffix(t, ": "+c)) {
		return true
	}
	if at := strings.IndexByte(t, '@'); at > 0 {
		if colon := strings.IndexByte(t[at:], ':'); colon > 0 {
			rest := strings.TrimSpace(t[at+colon+1:])
			if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "~") {
				return true
			}
		}
	}
	return false
}

// isGenericShellTitle reports whether a terminal pane title is just a bare
// shell name (e.g. "zsh", "bash") that duplicates the PROC/AGENT column.
func isGenericShellTitle(title string) bool {
	s := strings.ToLower(strings.TrimSpace(title))
	s = strings.TrimSuffix(s, ".exe")
	switch s {
	case "", "sh", "zsh", "bash", "fish", "dash", "ksh", "tcsh", "csh", "ash", "nu", "pwsh", "powershell", "cmd", "terminal", "term":
		return true
	default:
		return false
	}
}

func defaultTerminalPaneTitle(ref string, paneID int) string {
	if ref != "" {
		return "Term " + ref
	}
	return fmt.Sprintf("Term p%d", paneID)
}

func (mx *muxService) paneTabMetaLocked(ws *Workspace, tab *WorkspaceTab) (tabID, tabIdx int, tabTitle string) {
	if tab == nil {
		return 0, 0, ""
	}
	for i, t := range ws.tabs {
		if t == tab {
			return tab.ID, i + 1, tabTitleLocked(ws, tab)
		}
	}
	return tab.ID, 0, tabTitleLocked(ws, tab)
}

func (mx *muxService) paneInfoLocked(ws *Workspace, p *Pane) (muxrpc.PaneInfo, *terminal.MetadataSnapshot) {
	m := mx.m
	tabID, tabIdx, tabTitle := mx.paneTabMetaLocked(ws, p.tab)
	info := muxrpc.PaneInfo{
		Ref:            PaneRef(ws.ID, tabID, p.ID),
		UID:            p.UID,
		WorkspaceRef:   WorkspaceRef(ws.ID),
		TabRef:         TabRef(ws.ID, tabID),
		PaneID:         p.ID,
		WorkspaceID:    ws.ID,
		WorkspaceTitle: ws.DisplayTitle(),
		TabID:          tabID,
		TabIndex:       tabIdx,
		TabTitle:       tabTitle,
		Kind:           string(p.Kind),
		Focused:        ws.ID == m.activeWSID && ws.WorkspaceTab == p.tab && ws.ActivePaneID == p.ID,
		Zoomed:         p.tab != nil && p.tab.ZoomedPaneID == p.ID,
		Collapsed:      p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0,
		Width:          p.Rect.W,
		Height:         p.Rect.H,
		CWD:            ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
	}
	var metaSnap *terminal.MetadataSnapshot
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			snap := p.Agent.Snapshot()
			info.Title = snap.AgentName
			info.AgentID = snap.AgentID
			info.AgentState = snap.State
			info.AgentTurnActive = snap.TurnActive
			info.PendingPermissions = len(snap.Permissions)
			info.FeedSeq = p.Agent.Revision()
			idle := !snap.TurnActive
			info.Idle = &idle
		} else {
			info.Title = "agent"
		}
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			tabTitle, tabCustom := t.TitleSnapshot()
			info.Title = tabTitle
			info.CWD = t.Dir
			exited, exitCode, _ := t.ExitStatus()
			info.Exited = exited
			info.ExitCode = exitCode
			if t.Session != nil {
				t.VTMu.Lock()
				info.Width = t.Session.Width
				info.Height = t.Session.Height
				info.AltScreen = t.Session.AltScreen
				if t.Session.CWD != "" {
					info.CWD = t.Session.CWD
				}
				if !t.CustomTitle && t.Session.Title != "" && !looksLikeHostCWDTitle(t.Session.Title, info.CWD) {
					info.Title = t.Session.Title
				}
				if !t.CustomTitle && isGenericShellTitle(info.Title) {
					info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
				}
				if !t.Exited {
					snap := t.Session.SnapshotMetadata(m.cfg.Shell)
					metaSnap = &snap
				}
				exited = t.Exited
				info.Exited = exited
				info.ExitCode = t.ExitCode
				t.VTMu.Unlock()

				info.FeedSeq = t.Session.CurrentFeedSeq()
				osc := t.Session.OSC133State()
				info.ShellState = osc.State
				if osc.HasExitCode {
					ec := osc.LastExitCode
					info.LastExitCode = &ec
				}
				idle := !exited && t.Session.IsShellIdle()
				info.Idle = &idle
			} else if !tabCustom && isGenericShellTitle(info.Title) {
				info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
			}
		} else {
			info.Title = defaultTerminalPaneTitle(info.Ref, p.ID)
		}
		if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
			info.DetectedAgent = detectedAgentBadge(det.Agent, det.AgentName, det)
			if info.Foreground == "" && det.Foreground != "" {
				info.Foreground = det.Foreground
			}
		}
		if ext := p.ExternalAgentStatus(); ext != nil {
			info.ExternalAgent = ext.Agent
			info.ExternalAgentState = ext.State
			info.ExternalAgentMsg = ext.Message
			if ext.State == "permission" {
				info.PendingPermissions = 1
			}
			if ext.State == "running" {
				busy := false
				info.Idle = &busy
			}
		}
		if blocked, src, kind, summary, _, _ := paneBlockStatus(p); blocked {
			info.Blocked = true
			info.BlockSource = src
			info.BlockKind = kind
			info.BlockSummary = summary
			if info.PendingPermissions == 0 {
				info.PendingPermissions = 1
			}
			busy := false
			info.Idle = &busy
		}
	case PaneDiff:
		sum := ws.Review.Summary()
		info.Title = fmt.Sprintf("Diff (%d)", sum.PendingFiles)
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		if snap.RelPath != "" {
			info.Title = snap.RelPath
		} else {
			info.Title = "Files"
		}
	case PaneConfig:
		info.Title = "Settings"
	case PaneInbox:
		info.Title = "Inbox"
	case PaneGroup:
		info.Title = "Group"
		info.GroupID = p.GroupID
	}
	if p.Kind == PaneAgent && info.PendingPermissions > 0 {
		if blocked, src, kind, summary, _, _ := paneBlockStatus(p); blocked {
			info.Blocked = true
			info.BlockSource = src
			info.BlockKind = kind
			info.BlockSummary = summary
		}
	}
	if ct := strings.TrimSpace(p.CustomTitle); ct != "" {
		info.Title = ct
	}
	info.State = computeUnifiedPaneState(info)
	return info, metaSnap
}

func computeUnifiedPaneState(info muxrpc.PaneInfo) string {
	switch info.Kind {
	case string(PaneTerminal):
		if info.Exited {
			return "exited"
		}
		if info.Blocked || (info.ExternalAgentState == "permission" && !info.ExternalAgentStale) {
			return "blocked"
		}
		if info.ExternalAgent != "" && info.ExternalAgentState != "" && !info.ExternalAgentStale {
			return info.ExternalAgentState
		}
		if info.DetectedAgent != nil && info.DetectedAgent.ID != "" {
			if info.DetectedAgent.Completed {
				return "completed"
			}
			if info.DetectedAgent.Running {
				return "running"
			}
			return "idle"
		}
		if info.Idle != nil && *info.Idle {
			return "idle"
		}
		return "busy"
	case string(PaneAgent):
		if info.AgentTurnActive {
			return "running"
		}
		if info.Blocked || info.PendingPermissions > 0 {
			return "blocked"
		}
		if info.AgentState != "" {
			return info.AgentState
		}
		return "idle"
	default:
		return ""
	}
}

func (mx *muxService) wsTabsInfoLocked(ws *Workspace) []muxrpc.TabInfo {
	tabs := make([]muxrpc.TabInfo, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, muxrpc.TabInfo{
			Ref:           TabRef(ws.ID, tab.ID),
			UID:           tab.UID,
			WorkspaceRef:  WorkspaceRef(ws.ID),
			ActivePaneRef: PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
			ID:            tab.ID,
			WorkspaceID:   ws.ID,
			Index:         i + 1,
			Title:         tabTitleLocked(ws, tab),
			Active:        tab == ws.WorkspaceTab,
			ActivePaneID:  tab.ActivePaneID,
			ZoomedPaneID:  tab.ZoomedPaneID,
			PaneCount:     len(tab.allPaneIDs()),
			HiddenCount:   len(tab.Hidden),
			Layout:        dumpLiveLayoutTreeLocked(ws, tab.Layout),
		})
	}
	return tabs
}

func (mx *muxService) wsInfoWithInspectLocked(ws *Workspace) (muxrpc.WorkspaceInfo, []paneInspectTask) {
	m := mx.m
	panes := make([]muxrpc.PaneInfo, 0, len(ws.Panes))
	var tasks []paneInspectTask
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info, meta := mx.paneInfoLocked(ws, p)
				panes = append(panes, info)
				if meta != nil {
					custom := strings.TrimSpace(p.CustomTitle) != ""
					if !custom {
						if t := p.ActiveTerminal(); t != nil {
							_, custom = t.TitleSnapshot()
						}
					}
					tasks = append(tasks, paneInspectTask{
						wsIdx:       0,
						paneIdx:     len(panes) - 1,
						customTitle: custom,
						detStatus:   p.DetectedAgentStatus(),
						snap:        *meta,
						shellIdle:   paneShellIdle(p),
					})
				}
			}
		}
	}
	activeTabID := 0
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
	}
	pendingReviews := 0
	if ws.Review != nil {
		pendingReviews = ws.Review.Summary().PendingFiles
	}
	wi := muxrpc.WorkspaceInfo{
		Ref:            WorkspaceRef(ws.ID),
		UID:            ws.UID,
		ID:             ws.ID,
		Title:          ws.DisplayTitle(),
		Active:         ws.ID == m.activeWSID,
		Worktree:       ws.IsWorktree,
		WorkRoot:       ws.Root,
		Branch:         ws.Branch,
		ActiveTabID:    activeTabID,
		ActivePaneID:   ws.ActivePaneID,
		ZoomedPaneID:   ws.ZoomedPaneID,
		PendingReviews: pendingReviews,
		Tabs:           mx.wsTabsInfoLocked(ws),
		Panes:          panes,
	}
	if st := ws.SetupStatus(); st != nil {
		wi.SetupState = st.State
		wi.SetupMessage = st.Message
		if len(st.CopiedFiles) > 0 {
			wi.CopiedFiles = append([]string(nil), st.CopiedFiles...)
		}
	}
	return wi, tasks
}

// ListWorkspacesDomain returns transport-free workspace, tab, and pane metadata.
func (mx *muxService) ListWorkspacesDomain(req muxrpc.ListRequest) muxrpc.ListResult {
	m := mx.m
	m.termDrain.FlushAll(req.Workspace)
	m.mu.RLock()
	res := muxrpc.ListResult{
		DaemonID:           m.daemonID,
		Root:               m.root,
		ActiveWSID:         m.activeWSID,
		EventSeq:           m.events.CurrentSeq(),
		StructuralRevision: m.structuralRev.Load(),
	}
	if aws := m.activeWorkspaceLocked(); aws != nil {
		res.ActivePaneID = aws.ActivePaneID
	}
	wantKind, hasKind := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	var allTasks []paneInspectTask
	for _, ws := range m.workspaces {
		if req.Workspace != "" {
			if mx.findWorkspaceByTargetLocked(req.Workspace) != ws {
				continue
			}
		}
		wi, wsTasks := mx.wsInfoWithInspectLocked(ws)
		wsIdx := len(res.Workspaces)
		if hasKind {
			var filtered []muxrpc.PaneInfo
			var filteredTasks []paneInspectTask
			taskByOldIdx := make(map[int]paneInspectTask, len(wsTasks))
			for _, tk := range wsTasks {
				taskByOldIdx[tk.paneIdx] = tk
			}
			for oldIdx, pi := range wi.Panes {
				if PaneKind(pi.Kind) == wantKind {
					newIdx := len(filtered)
					filtered = append(filtered, pi)
					if tk, ok := taskByOldIdx[oldIdx]; ok {
						tk.wsIdx = wsIdx
						tk.paneIdx = newIdx
						filteredTasks = append(filteredTasks, tk)
					}
				}
			}
			wi.Panes = filtered
			allTasks = append(allTasks, filteredTasks...)
		} else {
			for _, tk := range wsTasks {
				tk.wsIdx = wsIdx
				allTasks = append(allTasks, tk)
			}
		}
		for _, pi := range wi.Panes {
			res.TotalPanes++
			if pi.Kind == string(PaneTerminal) {
				res.TotalTerminals++
			}
			if pi.Kind == string(PaneAgent) {
				res.TotalAgents++
			}
		}
		res.Workspaces = append(res.Workspaces, wi)
	}
	m.mu.RUnlock()

	wsPtrs := make([]*muxrpc.WorkspaceInfo, len(res.Workspaces))
	for i := range res.Workspaces {
		wsPtrs[i] = &res.Workspaces[i]
	}
	applyInspectTasks(wsPtrs, allTasks)
	return res
}

// paneShellIdle reports whether a terminal pane's shell is back at its prompt
// (or exited). Called with the workspace lock held.
func paneShellIdle(p *Pane) bool {
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil {
		return false
	}
	return t.IsExited() || t.Session.IsShellIdle()
}

// applyExternalAgentStaleness marks cached hook state stale when contradicted
// by live terminal state, clearing hook-sourced permission blocks so unified
// State does not stay stuck in "blocked".
func applyExternalAgentStaleness(p *muxrpc.PaneInfo, shellIdle bool, insp terminal.Inspection, detStatus *DetectedTerminalAgent) {
	if p == nil || p.ExternalAgent == "" {
		return
	}
	if !shellIdle && !externalAgentStaleFromInspection(p.ExternalAgent, insp, detStatus) {
		return
	}
	p.ExternalAgentStale = true
	if p.BlockSource == "hook" {
		p.Blocked = false
		p.BlockSource = ""
		p.BlockKind = ""
		p.BlockSummary = ""
		p.PendingPermissions = 0
	}
	if (p.ExternalAgentState == "running" || p.ExternalAgentState == "permission") && !p.Blocked {
		idle := !p.Exited && shellIdle
		p.Idle = &idle
	}
}
