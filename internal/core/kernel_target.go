package core

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/terminal"
)

// ResolvedPane is an immutable, lock-free snapshot of a resolved pane target
// and its owning workspace and tab.
type ResolvedPane struct {
	WorkspaceID            int
	WorkspaceRef           string
	WorkspaceUID           string
	WorkspaceTitle         string
	WorkspaceRoot          string
	Branch                 string
	BaseRef                string
	IsWorktree             bool
	TabID                  int
	TabRef                 string
	TabUID                 string
	TabTitle               string
	PaneID                 int
	PaneRef                string
	PaneUID                string
	Kind                   PaneKind
	CustomTitle            string
	CWD                    string
	ExternalAgent          string
	ExternalAgentState     string
	ExternalAgentUpdatedMs int64
	LastOutputAt           time.Time
	Exited                 bool
	HasRunningTerm         bool
}

// StableTarget returns the most stable target locator for r (preferring opaque UID).
func (r ResolvedPane) StableTarget() string {
	if r.PaneUID != "" {
		return r.PaneUID
	}
	return r.PaneRef
}

// ResolvedWorkspace is an immutable, lock-free snapshot of a resolved workspace.
type ResolvedWorkspace struct {
	ID            int
	Ref           string
	UID           string
	Title         string
	Root          string
	Branch        string
	BaseRef       string
	IsWorktree    bool
	Active        bool
	ActiveTabID   int
	ActiveTabRef  string
	ActivePaneID  int
	ActivePaneRef string
	ActivePaneUID string
	ZoomedPaneID  int
	TabCount      int
	PaneCount     int
	SetupState    string
	SetupMessage  string
	CopiedFiles   []string
	Tabs          []KernelTabInfo
}

// KernelIOPane pairs a ResolvedPane with its thread-safe live I/O controllers
// and pre-operation event sequence captured atomically under a single RLock.
type KernelIOPane struct {
	Pane        ResolvedPane
	Agent       *AgentController
	Session     *terminal.Session
	PreEventSeq uint64
}

// KernelExecEnv captures the workspace/pane identity, effective working
// directory, and DODO_* environment slice for stateless host command execution.
type KernelExecEnv struct {
	WorkspaceID int
	PaneID      int
	CWD         string
	MuxEnv      []string
}

// PreResolveAgentTarget resolves `agent:<id>` selectors against live
// terminal-hosted CLI agents (e.g. Claude Code / Codex running inside a PTY)
// without holding WorkspaceManager.mu during OS process-table inspection.
func (k *Kernel) PreResolveAgentTarget(target string) string {
	if k == nil || k.m == nil {
		return target
	}
	trimmed := strings.TrimSpace(target)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || !strings.EqualFold(strings.TrimSpace(trimmed[:colon]), "agent") {
		return target
	}
	val := strings.TrimSpace(trimmed[colon+1:])
	if val == "" {
		return target
	}
	m := k.m
	m.mu.RLock()
	if _, _, err := k.resolveTargetRLocked(trimmed); err == nil {
		m.mu.RUnlock()
		return target
	}
	type termCand struct {
		paneUID string
		paneRef string
		snap    terminal.MetadataSnapshot
	}
	var cands []termCand
	for _, ws := range k.workspaceSearchOrderRLocked() {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				t := p.ActiveTerminal()
				if t == nil {
					continue
				}
				t.VTMu.Lock()
				var snap terminal.MetadataSnapshot
				ok := t.Session != nil && !t.Exited
				if ok {
					snap = t.Session.SnapshotMetadata(m.cfg.Shell)
				}
				t.VTMu.Unlock()
				if ok {
					cands = append(cands, termCand{
						paneUID: p.UID,
						paneRef: PaneRef(ws.ID, tab.ID, p.ID),
						snap:    snap,
					})
				}
			}
		}
	}
	m.mu.RUnlock()

	valLow := strings.ToLower(val)
	for _, c := range cands {
		insp := terminal.InspectSnapshot(c.snap)
		if insp.Agent != "" && (strings.EqualFold(insp.Agent, val) || strings.Contains(strings.ToLower(insp.AgentName), valLow)) {
			if c.paneUID != "" {
				return c.paneUID
			}
			if c.paneRef != "" {
				return c.paneRef
			}
		}
	}
	return target
}

// ResolvePaneTarget resolves a pane target (including live `agent:<id>` scan)
// and returns an immutable snapshot.
func (k *Kernel) ResolvePaneTarget(target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	return k.ResolvePaneTargetExact(target)
}

// ResolvePaneTargetExact resolves a pane target under RLock without live OS
// process scanning.
func (k *Kernel) ResolvePaneTargetExact(target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		return ResolvedPane{}, err
	}
	return k.resolvedPaneRLocked(ws, p), nil
}

// ResolvePaneByID resolves a pane by numeric paneID under RLock.
func (k *Kernel) ResolvePaneByID(paneID int) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws, p, err := k.findPaneByIDRLocked(paneID)
	if err != nil {
		return ResolvedPane{}, err
	}
	return k.resolvedPaneRLocked(ws, p), nil
}

// ResolvePaneForIO atomically resolves target and returns its immutable
// metadata alongside its live thread-safe AgentController or terminal.Session.
func (k *Kernel) ResolvePaneForIO(target string) (KernelIOPane, error) {
	if err := k.requireManager(); err != nil {
		return KernelIOPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	k.m.mu.RLock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		k.m.mu.RUnlock()
		return KernelIOPane{}, err
	}
	rp := k.resolvedPaneRLocked(ws, p)
	ag := p.Agent
	var sess *terminal.Session
	if p.Kind == PaneTerminal {
		sess = p.ActiveTerminal().ActiveSession()
	}
	k.m.mu.RUnlock()
	return KernelIOPane{
		Pane:        rp,
		Agent:       ag,
		Session:     sess,
		PreEventSeq: k.CurrentEventSeq(),
	}, nil
}

// ResolveExecEnv resolves target (or the active workspace/pane when empty) and
// returns its effective CWD and DODO_* mux environment slice.
func (k *Kernel) ResolveExecEnv(target string) (KernelExecEnv, error) {
	if err := k.requireManager(); err != nil {
		return KernelExecEnv{}, err
	}
	if strings.TrimSpace(target) != "" {
		target = k.PreResolveAgentTarget(target)
	}
	m := k.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	var ws *Workspace
	var p *Pane
	var err error
	if strings.TrimSpace(target) != "" {
		ws, p, err = k.resolveTargetRLocked(target)
		if err != nil {
			return KernelExecEnv{}, err
		}
	} else {
		ws = k.activeWorkspaceRLocked()
		if ws == nil {
			return KernelExecEnv{}, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
		p = activePaneRLocked(ws)
	}
	cwd := ws.Root
	wsID := ws.ID
	paneID := 0
	if p != nil {
		paneID = p.ID
		cwd = paneEffectiveCWDRLocked(ws, p)
	}
	muxEnv := append([]string(nil), m.paneMuxEnvLocked(wsID, paneID)...)
	return KernelExecEnv{
		WorkspaceID: wsID,
		PaneID:      paneID,
		CWD:         cwd,
		MuxEnv:      muxEnv,
	}, nil
}

// ResolveWorkspaceTarget resolves a workspace by target spec (empty/active/wN/ws_uid/title/branch).
func (k *Kernel) ResolveWorkspaceTarget(target string) (ResolvedWorkspace, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedWorkspace{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws, err := k.resolveWorkspaceTargetRLocked(target)
	if err != nil {
		return ResolvedWorkspace{}, err
	}
	return k.resolvedWorkspaceRLocked(ws), nil
}

// ResolveWorkspaceByID resolves a workspace by numeric ID.
func (k *Kernel) ResolveWorkspaceByID(wsID int) (ResolvedWorkspace, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedWorkspace{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return ResolvedWorkspace{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workspace w%d not found", wsID))
	}
	return k.resolvedWorkspaceRLocked(ws), nil
}

// ResolveWorkspaceAndTab resolves a (workspace, tab) pair with strict ambiguity checks.
func (k *Kernel) ResolveWorkspaceAndTab(wsSpec, tabSpec string) (ResolvedWorkspace, KernelTabInfo, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedWorkspace{}, KernelTabInfo{}, err
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws, tab, err := k.resolveWorkspaceAndTabRLocked(wsSpec, tabSpec)
	if err != nil {
		return ResolvedWorkspace{}, KernelTabInfo{}, err
	}
	return k.resolvedWorkspaceRLocked(ws), k.tabInfoRLocked(ws, tab), nil
}

// IsPaneBusy reports whether paneID has an active agent turn, pending
// permission, or running foreground command.
func (k *Kernel) IsPaneBusy(paneID int) (bool, string) {
	if k == nil || k.m == nil || paneID <= 0 {
		return false, ""
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	_, p, err := k.findPaneByIDRLocked(paneID)
	if err != nil || p == nil {
		return false, ""
	}
	return kernelPaneBusyRLocked(p)
}

// IsTabBusy reports whether any pane in (wsID, tabID) is busy.
func (k *Kernel) IsTabBusy(wsID, tabID int) (bool, string) {
	if k == nil || k.m == nil || wsID <= 0 || tabID <= 0 {
		return false, ""
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return false, ""
	}
	for _, tab := range ws.tabs {
		if tab != nil && tab.ID == tabID {
			for _, id := range tab.allPaneIDs() {
				if busy, reason := kernelPaneBusyRLocked(ws.Panes[id]); busy {
					return true, reason
				}
			}
			return false, ""
		}
	}
	return false, ""
}

// IsWorkspaceBusy reports whether any pane in wsID is busy.
func (k *Kernel) IsWorkspaceBusy(wsID int) (bool, string) {
	if k == nil || k.m == nil || wsID <= 0 {
		return false, ""
	}
	k.m.mu.RLock()
	defer k.m.mu.RUnlock()
	ws := k.findWorkspaceByIDRLocked(wsID)
	if ws == nil {
		return false, ""
	}
	for _, p := range ws.Panes {
		if busy, reason := kernelPaneBusyRLocked(p); busy {
			return true, reason
		}
	}
	return false, ""
}

// --- Read-Only Snapshot Builders & Busy Checks ---

func (k *Kernel) resolvedPaneRLocked(ws *Workspace, p *Pane) ResolvedPane {
	if ws == nil || p == nil {
		return ResolvedPane{}
	}
	tabID := 0
	tabUID := ""
	tabTitle := ""
	if p.tab != nil {
		tabID = p.tab.ID
		tabUID = p.tab.UID
		tabTitle = tabTitleLocked(ws, p.tab)
	}
	rp := ResolvedPane{
		WorkspaceID:    ws.ID,
		WorkspaceRef:   ws.ScopeRef(),
		WorkspaceUID:   ws.UID,
		WorkspaceTitle: ws.DisplayTitle(),
		WorkspaceRoot:  filepath.Clean(ws.Root),
		Branch:         ws.Branch,
		BaseRef:        ws.BaseRef,
		IsWorktree:     ws.IsWorktree,
		TabID:          tabID,
		TabRef:         TabRef(ws.ID, tabID),
		TabUID:         tabUID,
		TabTitle:       tabTitle,
		PaneID:         p.ID,
		PaneRef:        PaneRef(ws.ID, tabID, p.ID),
		PaneUID:        p.UID,
		Kind:           p.Kind,
		CustomTitle:    p.CustomTitle,
		CWD:            paneEffectiveCWDRLocked(ws, p),
	}
	if p.Kind == PaneTerminal {
		if ext := p.ExternalAgentStatus(); ext != nil {
			rp.ExternalAgent = ext.Agent
			rp.ExternalAgentState = ext.State
			if !ext.UpdatedAt.IsZero() {
				rp.ExternalAgentUpdatedMs = ext.UpdatedAt.UnixMilli()
			}
		}
		if t := p.ActiveTerminal(); t != nil {
			t.VTMu.Lock()
			rp.Exited = t.Exited
			sess := t.Session
			t.VTMu.Unlock()
			if sess != nil {
				rp.HasRunningTerm = !rp.Exited
				rp.LastOutputAt = sess.LastOutputAt()
			}
		}
	}
	return rp
}

func (k *Kernel) resolvedWorkspaceRLocked(ws *Workspace) ResolvedWorkspace {
	if ws == nil {
		return ResolvedWorkspace{}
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
	rw := ResolvedWorkspace{
		ID:            ws.ID,
		Ref:           ws.ScopeRef(),
		UID:           ws.UID,
		Title:         ws.DisplayTitle(),
		Root:          filepath.Clean(ws.Root),
		Branch:        ws.Branch,
		BaseRef:       ws.BaseRef,
		IsWorktree:    ws.IsWorktree,
		Active:        ws.ID == k.m.activeWSID,
		ActiveTabID:   activeTabID,
		ActiveTabRef:  TabRef(ws.ID, activeTabID),
		ActivePaneID:  activePaneID,
		ActivePaneRef: PaneRef(ws.ID, activeTabID, activePaneID),
		ActivePaneUID: activePaneUID,
		ZoomedPaneID:  zoomedPaneID,
		TabCount:      len(ws.tabs),
		PaneCount:     len(ws.Panes),
		Tabs:          k.tabsInfoRLocked(ws),
	}
	if st := ws.SetupStatus(); st != nil {
		rw.SetupState = st.State
		rw.SetupMessage = st.Message
		if len(st.CopiedFiles) > 0 {
			rw.CopiedFiles = append([]string(nil), st.CopiedFiles...)
		}
	}
	return rw
}

func paneEffectiveCWDRLocked(ws *Workspace, p *Pane) string {
	cwd := ""
	if ws != nil {
		cwd = ws.Root
	}
	if p == nil || p.Kind != PaneTerminal {
		return cwd
	}
	if t := p.ActiveTerminal(); t != nil {
		t.VTMu.Lock()
		if t.Session != nil && t.Session.CWD != "" {
			cwd = t.Session.CWD
		} else if t.Dir != "" {
			cwd = t.Dir
		}
		t.VTMu.Unlock()
	}
	return cwd
}

func kernelPaneBusyRLocked(p *Pane) (bool, string) {
	if p == nil {
		return false, ""
	}
	if p.Agent != nil {
		snap := p.Agent.Summary()
		if snap.TurnActive {
			return true, fmt.Sprintf("agent pane p%d has an active turn (use -f/--force to close)", p.ID)
		}
		if len(snap.Permissions) > 0 {
			return true, fmt.Sprintf("agent pane p%d has %d pending permission(s) (use -f/--force to close)", p.ID, len(snap.Permissions))
		}
	}
	if p.Kind == PaneTerminal {
		ext := p.ExternalAgentStatus()
		if ext != nil {
			switch ext.State {
			case "running":
				return true, fmt.Sprintf("terminal pane p%d has an active %s turn (use -f/--force to close)", p.ID, ext.Agent)
			case "permission":
				return true, fmt.Sprintf("terminal pane p%d has %s waiting for permission (use -f/--force to close)", p.ID, ext.Agent)
			}
		}
		extIdle := ext != nil && (ext.State == "idle" || ext.State == "completed")
		activeTab := p.ActiveTerminal()
		for _, t := range p.Terms {
			if t == nil {
				continue
			}
			t.VTMu.Lock()
			sess := t.Session
			exited := t.Exited
			var snap terminal.MetadataSnapshot
			needMatch := extIdle && t == activeTab && sess != nil && !exited && !sess.IsShellIdle()
			if needMatch {
				snap = sess.SnapshotMetadata("")
			}
			t.VTMu.Unlock()
			if sess != nil && !exited && !sess.IsShellIdle() {
				if needMatch && kernelActiveTerminalMatchesExternalAgent(p, snap, ext.Agent) {
					continue
				}
				return true, fmt.Sprintf("terminal pane p%d has a running foreground command (use -f/--force to close)", p.ID)
			}
		}
	}
	return false, ""
}

func kernelActiveTerminalMatchesExternalAgent(p *Pane, snap terminal.MetadataSnapshot, extAgent string) bool {
	if p == nil || strings.TrimSpace(extAgent) == "" {
		return false
	}
	det := p.DetectedAgentStatus()
	insp := terminal.InspectSnapshot(snap)
	if insp.Agent != "" {
		if det != nil && strings.EqualFold(det.Agent, insp.Agent) && det.Running {
			return false
		}
		return strings.EqualFold(insp.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
		return false
	}
	if det != nil && det.Agent != "" {
		if det.Running {
			return false
		}
		return strings.EqualFold(det.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	return false
}

// --- Core Read-Only Entity Lookups & Target Parsing Helpers ---

func (k *Kernel) activeWorkspaceRLocked() *Workspace {
	for _, ws := range k.m.workspaces {
		if ws.ID == k.m.activeWSID {
			return ws
		}
	}
	if len(k.m.workspaces) > 0 {
		return k.m.workspaces[0]
	}
	return nil
}

func activePaneRLocked(ws *Workspace) *Pane {
	if ws == nil || ws.WorkspaceTab == nil {
		return nil
	}
	if p := ws.Panes[ws.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			return p
		}
	}
	return nil
}

func tabActivePaneRLocked(ws *Workspace, tab *WorkspaceTab) (*Pane, error) {
	if ws == nil || tab == nil {
		return nil, appport.NewError(appport.CodeNotFound, "tab not found")
	}
	if p := ws.Panes[tab.ActivePaneID]; p != nil {
		return p, nil
	}
	if ids := tab.allPaneIDs(); len(ids) > 0 {
		if p := ws.Panes[ids[0]]; p != nil {
			return p, nil
		}
	}
	return nil, appport.NewError(appport.CodeNotFound, "tab has no panes")
}

func (k *Kernel) workspaceSearchOrderRLocked() []*Workspace {
	order := make([]*Workspace, 0, len(k.m.workspaces))
	if aws := k.activeWorkspaceRLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range k.m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	return order
}

func (k *Kernel) findWorkspaceByIDRLocked(id int) *Workspace {
	for _, ws := range k.m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

func (k *Kernel) findPaneByIDRLocked(id int) (*Workspace, *Pane, error) {
	for _, ws := range k.m.workspaces {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("pane p%d not found", id))
}

func kernelIsAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func kernelParsePrefixedPositiveInt(raw string, prefix byte) (int, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 {
		return 0, false
	}
	c := s[0]
	if c != prefix && c != prefix-('a'-'A') {
		return 0, false
	}
	if !kernelIsAllDigits(s[1:]) {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func kernelIsExplicitTabLocator(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if ValidEntityUID(s, UIDPrefixTab) {
		return true
	}
	if _, ok := kernelParsePrefixedPositiveInt(s, 't'); ok {
		return true
	}
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		return true
	}
	switch strings.ToLower(s) {
	case "active", "next", "prev", "previous":
		return true
	}
	return false
}
