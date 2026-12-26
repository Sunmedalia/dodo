package core

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/session"
	"dodo/internal/terminal"
)

// KernelPaneInfo is a lock-free, transport-free snapshot of a single pane's
// metadata, agent/terminal status, and optional terminal MetadataSnapshot for
// lock-free OS process inspection outside WorkspaceManager.mu.
type KernelPaneInfo struct {
	Ref                    string
	UID                    string
	WorkspaceRef           string
	TabRef                 string
	PaneID                 int
	WorkspaceID            int
	WorkspaceTitle         string
	TabID                  int
	TabIndex               int
	TabTitle               string
	Kind                   PaneKind
	Title                  string
	HasCustomTitle         bool
	Focused                bool
	Zoomed                 bool
	Collapsed              bool
	Width                  int
	Height                 int
	AltScreen              bool
	CWD                    string
	Branch                 string
	Worktree               bool
	Foreground             string
	Idle                   *bool
	Exited                 bool
	ExitCode               int
	ExitErr                string
	FeedSeq                uint64
	ShellState             string
	LastExitCode           *int
	AgentID                string
	AgentState             string
	AgentTurnActive        bool
	PendingPermissions     int
	ExternalAgent          string
	ExternalAgentState     string
	ExternalAgentTool      string
	ExternalAgentMsg       string
	ExternalAgentUpdatedMs int64
	ExternalAgentStale     bool
	DetectedAgent          *DetectedTerminalAgent
	Blocked                bool
	BlockSource            string
	BlockKind              string
	BlockSummary           string
	GroupID                string
	OwnerGroupID           string
	State                  string
	ShellIdle              bool
	ActiveTermTab          int
	TermTabs               []appport.TerminalTabInfo
	MetaSnapshot           *terminal.MetadataSnapshot
}

// KernelTabInfo is a lock-free snapshot of a workspace tab and its live layout tree.
type KernelTabInfo struct {
	Ref           string
	UID           string
	WorkspaceRef  string
	ActivePaneRef string
	ID            int
	WorkspaceID   int
	Index         int
	Title         string
	RawTitle      string
	Active        bool
	SyncInput     bool
	ActivePaneID  int
	ZoomedPaneID  int
	PaneCount     int
	HiddenCount   int
	Layout        *session.LayoutNodeSpec
}

// KernelWorkspaceInfo is a lock-free snapshot of a workspace, its tabs, and panes.
type KernelWorkspaceInfo struct {
	Ref            string
	UID            string
	ID             int
	Title          string
	Active         bool
	Worktree       bool
	Root           string
	Branch         string
	BaseRef        string
	ActiveTabID    int
	ActivePaneID   int
	ActivePaneUID  string
	ZoomedPaneID   int
	PendingReviews int
	SetupState     string
	SetupMessage   string
	CopiedFiles    []string
	Floating       *appport.FloatingPaneInfo
	Tabs           []KernelTabInfo
	Panes          []KernelPaneInfo
}

// KernelListSnapshot is a lock-free snapshot of all (or filtered) workspaces.
type KernelListSnapshot struct {
	DaemonID           string
	Root               string
	ActiveWSID         int
	ActivePaneID       int
	EventSeq           uint64
	StructuralRevision uint64
	Workspaces         []KernelWorkspaceInfo
}

// SnapshotWorkspaces flushes pending terminal output for wsFilter and returns a
// consistent lock-free snapshot of matching workspaces, tabs, and panes.
func (k *Kernel) SnapshotWorkspaces(wsFilter string, kindFilter PaneKind) KernelListSnapshot {
	if k == nil || k.m == nil {
		return KernelListSnapshot{}
	}
	k.FlushAllTerminals(wsFilter)
	m := k.m
	m.mu.RLock()
	defer m.mu.RUnlock()

	var eventSeq uint64
	if m.events != nil {
		eventSeq = m.events.CurrentSeq()
	}
	res := KernelListSnapshot{
		DaemonID:           m.daemonID,
		Root:               m.root,
		ActiveWSID:         m.activeWSID,
		EventSeq:           eventSeq,
		StructuralRevision: m.structuralRev.Load(),
	}
	if aws := k.activeWorkspaceRLocked(); aws != nil {
		res.ActivePaneID = aws.ActivePaneID
	}
	var targetWS *Workspace
	if strings.TrimSpace(wsFilter) != "" {
		targetWS = k.findWorkspaceByTargetRLocked(wsFilter)
		if targetWS == nil {
			return res
		}
	}
	for _, ws := range m.workspaces {
		if targetWS != nil && ws != targetWS {
			continue
		}
		wi := k.workspaceInfoRLocked(ws, true)
		if kindFilter != "" {
			filtered := make([]KernelPaneInfo, 0, len(wi.Panes))
			for _, pi := range wi.Panes {
				if pi.Kind == kindFilter {
					filtered = append(filtered, pi)
				}
			}
			wi.Panes = filtered
		}
		res.Workspaces = append(res.Workspaces, wi)
	}
	return res
}

// SnapshotWorkspace resolves wsTarget and returns its lock-free workspace snapshot.
func (k *Kernel) SnapshotWorkspace(wsTarget string) (KernelWorkspaceInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelWorkspaceInfo{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws, err := k.resolveWorkspaceTargetRLocked(wsTarget)
	if err != nil {
		return KernelWorkspaceInfo{}, err
	}
	return k.workspaceInfoRLocked(ws, true), nil
}

// SnapshotWorkspaceByID returns a lock-free workspace snapshot by numeric ID.
func (k *Kernel) SnapshotWorkspaceByID(wsID int) (KernelWorkspaceInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelWorkspaceInfo{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return KernelWorkspaceInfo{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace w%d not found", wsID))
	}
	return k.workspaceInfoRLocked(ws, true), nil
}

// WorkspaceAppPortInfo returns an appport.WorkspaceInfo snapshot for wsID.
func (k *Kernel) WorkspaceAppPortInfo(wsID int) (appport.WorkspaceInfo, error) {
	if err := k.requireManager(); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace w%d not found", wsID))
	}
	tabs := make([]appport.TabInfo, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		if tab == nil {
			continue
		}
		tabs = append(tabs, appport.TabInfo{
			ID:           tab.ID,
			WorkspaceID:  ws.ID,
			Index:        i + 1,
			Ref:          tab.ScopeRef(ws.ID),
			UID:          tab.UID,
			Title:        tab.Title,
			Active:       tab == ws.WorkspaceTab,
			ActivePaneID: tab.ActivePaneID,
			ZoomedPaneID: tab.ZoomedPaneID,
			PaneCount:    len(tab.allPaneIDs()),
			HiddenCount:  len(tab.Hidden),
			SyncInput:    tab.SyncInput,
		})
	}
	var activeTabID, activePaneID, zoomedPaneID int
	var activePaneUID string
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
		activePaneID = ws.WorkspaceTab.ActivePaneID
		zoomedPaneID = ws.WorkspaceTab.ZoomedPaneID
		if p := ws.Panes[activePaneID]; p != nil {
			activePaneUID = p.UID
		}
	}
	var setupState, setupMsg string
	if st := ws.SetupStatus(); st != nil {
		setupState = st.State
		setupMsg = st.Message
	}
	var floating *appport.FloatingPaneInfo
	if ws.Floating != nil && ws.Floating.Pane != nil {
		floating = &appport.FloatingPaneInfo{
			PaneID:  ws.Floating.Pane.ID,
			PaneUID: ws.Floating.Pane.UID,
			Kind:    string(ws.Floating.Pane.Kind),
			Title:   ws.Floating.Title,
			Visible: ws.Floating.Visible,
			Width:   ws.Floating.WidthPct,
			Height:  ws.Floating.HeightPct,
		}
	}
	return appport.WorkspaceInfo{
		ID:            ws.ID,
		Ref:           ws.ScopeRef(),
		UID:           ws.UID,
		Title:         ws.DisplayTitle(),
		Root:          ws.Root,
		Branch:        ws.Branch,
		IsWorktree:    ws.IsWorktree,
		Active:        ws.ID == k.m.activeWSID,
		ActiveTabID:   activeTabID,
		ActivePaneID:  activePaneID,
		ActivePaneUID: activePaneUID,
		ZoomedPaneID:  zoomedPaneID,
		SetupState:    setupState,
		SetupMessage:  setupMsg,
		Floating:      floating,
		Tabs:          tabs,
	}, nil
}

// SnapshotTabs returns all tabs of the workspace matching wsTarget.
func (k *Kernel) SnapshotTabs(wsTarget string) (int, []KernelTabInfo, error) {
	if err := k.requireManager(); err != nil {
		return 0, nil, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByTargetRLocked(wsTarget)
	if ws == nil {
		return 0, nil, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	return ws.ID, k.tabsInfoRLocked(ws), nil
}

// SnapshotTabByID returns snapshots of tabID and paneID within wsID.
func (k *Kernel) SnapshotTabByID(wsID, tabID, paneID int) (KernelTabInfo, KernelPaneInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelTabInfo{}, KernelPaneInfo{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return KernelTabInfo{}, KernelPaneInfo{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace w%d not found", wsID))
	}
	var tabInfo KernelTabInfo
	foundTab := false
	for _, tab := range ws.tabs {
		if tab != nil && tab.ID == tabID {
			tabInfo = k.tabInfoRLocked(ws, tab)
			foundTab = true
			break
		}
	}
	if !foundTab {
		return KernelTabInfo{}, KernelPaneInfo{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("tab %s not found", TabRef(wsID, tabID)))
	}
	var paneInfo KernelPaneInfo
	if paneID > 0 {
		if p := ws.Panes[paneID]; p != nil {
			paneInfo = k.paneInfoRLocked(ws, p, false)
		}
	}
	return tabInfo, paneInfo, nil
}

// DumpWorkspaceLayoutSpec flushes terminals for target and returns the live
// workspace layout specification.
func (k *Kernel) DumpWorkspaceLayoutSpec(target string) (session.LayoutSpec, error) {
	if err := k.requireManager(); err != nil {
		return session.LayoutSpec{}, err
	}
	k.FlushAllTerminals(target)
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByTargetRLocked(target)
	if ws == nil {
		return session.LayoutSpec{}, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	spec := dumpWorkspaceSpecLocked(ws)
	if spec.Workspace == "" {
		spec.Workspace = ws.DisplayTitle()
	}
	return spec, nil
}

// --- Internal Locked Snapshot Builders ---

func (k *Kernel) tabInfoRLocked(ws *Workspace, tab *WorkspaceTab) KernelTabInfo {
	if ws == nil || tab == nil {
		return KernelTabInfo{}
	}
	idx := 0
	for i, cand := range ws.tabs {
		if cand == tab {
			idx = i + 1
			break
		}
	}
	return KernelTabInfo{
		Ref:           TabRef(ws.ID, tab.ID),
		UID:           tab.UID,
		WorkspaceRef:  WorkspaceRef(ws.ID),
		ActivePaneRef: PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
		ID:            tab.ID,
		WorkspaceID:   ws.ID,
		Index:         idx,
		Title:         tabTitleLocked(ws, tab),
		RawTitle:      tab.Title,
		Active:        tab == ws.WorkspaceTab,
		SyncInput:     tab.SyncInput,
		ActivePaneID:  tab.ActivePaneID,
		ZoomedPaneID:  tab.ZoomedPaneID,
		PaneCount:     len(tab.allPaneIDs()),
		HiddenCount:   len(tab.Hidden),
		Layout:        dumpLiveLayoutTreeLocked(ws, tab.Layout),
	}
}

func (k *Kernel) tabsInfoRLocked(ws *Workspace) []KernelTabInfo {
	tabs := make([]KernelTabInfo, 0, len(ws.tabs))
	for _, tab := range ws.tabs {
		if tab != nil {
			tabs = append(tabs, k.tabInfoRLocked(ws, tab))
		}
	}
	return tabs
}

func (k *Kernel) workspaceInfoRLocked(ws *Workspace, withMetaSnap bool) KernelWorkspaceInfo {
	panes := make([]KernelPaneInfo, 0, len(ws.Panes))
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				panes = append(panes, k.paneInfoRLocked(ws, p, withMetaSnap))
			}
		}
	}
	var activeTabID, activePaneID, zoomedPaneID int
	var activePaneUID string
	if ws.WorkspaceTab != nil {
		activeTabID = ws.WorkspaceTab.ID
		activePaneID = ws.WorkspaceTab.ActivePaneID
		zoomedPaneID = ws.WorkspaceTab.ZoomedPaneID
		if p := ws.Panes[activePaneID]; p != nil {
			activePaneUID = p.UID
		}
	}
	pendingReviews := 0
	if ws.Review != nil {
		pendingReviews = ws.Review.Summary().PendingFiles
	}
	wi := KernelWorkspaceInfo{
		Ref:            WorkspaceRef(ws.ID),
		UID:            ws.UID,
		ID:             ws.ID,
		Title:          ws.DisplayTitle(),
		Active:         ws.ID == k.m.activeWSID,
		Worktree:       ws.IsWorktree,
		Root:           ws.Root,
		Branch:         ws.Branch,
		BaseRef:        ws.BaseRef,
		ActiveTabID:    activeTabID,
		ActivePaneID:   activePaneID,
		ActivePaneUID:  activePaneUID,
		ZoomedPaneID:   zoomedPaneID,
		PendingReviews: pendingReviews,
		Tabs:           k.tabsInfoRLocked(ws),
		Panes:          panes,
	}
	if ws.Floating != nil && ws.Floating.Pane != nil {
		wi.Floating = &appport.FloatingPaneInfo{
			PaneID:  ws.Floating.Pane.ID,
			PaneUID: ws.Floating.Pane.UID,
			Kind:    string(ws.Floating.Pane.Kind),
			Title:   ws.Floating.Title,
			Visible: ws.Floating.Visible,
			Width:   ws.Floating.WidthPct,
			Height:  ws.Floating.HeightPct,
		}
	}
	if st := ws.SetupStatus(); st != nil {
		wi.SetupState = st.State
		wi.SetupMessage = st.Message
		if len(st.CopiedFiles) > 0 {
			wi.CopiedFiles = append([]string(nil), st.CopiedFiles...)
		}
	}
	return wi
}

func (k *Kernel) paneTabMetaRLocked(ws *Workspace, tab *WorkspaceTab) (tabID, tabIdx int, tabTitle string) {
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

func (k *Kernel) paneInfoRLocked(ws *Workspace, p *Pane, withMetaSnap bool) KernelPaneInfo {
	tabID, tabIdx, tabTitle := k.paneTabMetaRLocked(ws, p.tab)
	info := KernelPaneInfo{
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
		Kind:           p.Kind,
		GroupID:        p.GroupID,
		OwnerGroupID:   p.OwnerGroupID,
		HasCustomTitle: strings.TrimSpace(p.CustomTitle) != "",
		Focused:        ws.ID == k.m.activeWSID && ws.WorkspaceTab == p.tab && ws.ActivePaneID == p.ID,
		Zoomed:         p.tab != nil && p.tab.ZoomedPaneID == p.ID,
		Collapsed:      p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0,
		Width:          p.Rect.W,
		Height:         p.Rect.H,
		CWD:            ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
	}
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
		info.ActiveTermTab, info.TermTabs = terminalTabsSnapshotRLocked(p)
		if t := p.ActiveTerminal(); t != nil {
			tabT, tabCustom := t.TitleSnapshot()
			if tabCustom {
				info.HasCustomTitle = true
			}
			info.Title = tabT
			info.CWD = t.Dir
			t.VTMu.Lock()
			sess := t.Session
			exited := t.Exited
			exitCode := t.ExitCode
			info.Exited = exited
			info.ExitCode = exitCode
			if t.ExitErr != nil {
				info.ExitErr = t.ExitErr.Error()
			}
			if sess != nil {
				info.Width = sess.Width
				info.Height = sess.Height
				info.AltScreen = sess.AltScreen
				if sess.CWD != "" {
					info.CWD = sess.CWD
				}
				if !t.CustomTitle && sess.Title != "" && !kernelLooksLikeHostCWDTitle(sess.Title, info.CWD) {
					info.Title = sess.Title
				}
				if !t.CustomTitle && kernelIsGenericShellTitle(info.Title) {
					info.Title = kernelDefaultTerminalPaneTitle(info.Ref, p.ID)
				}
				if withMetaSnap && !exited {
					snap := sess.SnapshotMetadata(k.m.cfg.Shell)
					info.MetaSnapshot = &snap
				}
			} else if !tabCustom && kernelIsGenericShellTitle(info.Title) {
				info.Title = kernelDefaultTerminalPaneTitle(info.Ref, p.ID)
			}
			t.VTMu.Unlock()

			if sess != nil {
				info.FeedSeq = sess.CurrentFeedSeq()
				osc := sess.OSC133State()
				info.ShellState = osc.State
				if osc.HasExitCode {
					ec := osc.LastExitCode
					info.LastExitCode = &ec
				}
				info.ShellIdle = exited || sess.IsShellIdle()
				idle := !exited && sess.IsShellIdle()
				info.Idle = &idle
			}
		} else {
			info.Title = kernelDefaultTerminalPaneTitle(info.Ref, p.ID)
		}
		if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
			info.DetectedAgent = det
			if info.Foreground == "" && det.Foreground != "" {
				info.Foreground = det.Foreground
			}
		}
		if ext := p.ExternalAgentStatus(); ext != nil {
			info.ExternalAgent = ext.Agent
			info.ExternalAgentState = ext.State
			info.ExternalAgentTool = ext.Tool
			info.ExternalAgentMsg = ext.Message
			if !ext.UpdatedAt.IsZero() {
				info.ExternalAgentUpdatedMs = ext.UpdatedAt.UnixMilli()
			}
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
		if ws.Review != nil {
			sum := ws.Review.Summary()
			info.Title = fmt.Sprintf("Diff (%d)", sum.PendingFiles)
		} else {
			info.Title = "Diff (0)"
		}
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		if fc != nil {
			if rel := fc.Snapshot().RelPath; rel != "" {
				info.Title = rel
			} else {
				info.Title = "Files"
			}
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
	info.State = kernelComputeUnifiedPaneState(info)
	return info
}

func kernelComputeUnifiedPaneState(info KernelPaneInfo) string {
	switch info.Kind {
	case PaneTerminal:
		if info.Exited {
			return "exited"
		}
		if info.Blocked || (info.ExternalAgentState == "permission" && !info.ExternalAgentStale) {
			return "blocked"
		}
		if info.ExternalAgent != "" && info.ExternalAgentState != "" && !info.ExternalAgentStale {
			return info.ExternalAgentState
		}
		if info.DetectedAgent != nil && info.DetectedAgent.Agent != "" {
			if info.DetectedAgent.CodexDone() {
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
	case PaneAgent:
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

func kernelLooksLikeHostCWDTitle(title, cwd string) bool {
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

func kernelIsGenericShellTitle(title string) bool {
	s := strings.ToLower(strings.TrimSpace(title))
	s = strings.TrimSuffix(s, ".exe")
	switch s {
	case "", "sh", "zsh", "bash", "fish", "dash", "ksh", "tcsh", "csh", "ash", "nu", "pwsh", "powershell", "cmd", "terminal", "term":
		return true
	default:
		return false
	}
}

func kernelDefaultTerminalPaneTitle(ref string, paneID int) string {
	if ref != "" {
		return "Term " + ref
	}
	return fmt.Sprintf("Term p%d", paneID)
}
