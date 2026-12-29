package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/terminal"
)

// KernelTerminalSpawnOpts specifies terminal creation parameters for Kernel mutations.
type KernelTerminalSpawnOpts struct {
	Program        string
	ProgramArgs    []string
	CleanupProgram func()
	Dir            string
	Title         string
	Cmd           string
	DirectCmd     bool
	ExtraEnv      []string
	BotID         string
	OwnerBotID    string
	ManagedHidden bool
}

func (o KernelTerminalSpawnOpts) toInternal() terminalSpawnOpts {
	return terminalSpawnOpts{
		program:        o.Program,
		programArgs:    append([]string(nil), o.ProgramArgs...),
		cleanupProgram: o.CleanupProgram,
		Dir:            o.Dir,
		Title:         o.Title,
		Cmd:           o.Cmd,
		DirectCmd:     o.DirectCmd,
		ExtraEnv:      append([]string(nil), o.ExtraEnv...),
		BotID:         strings.TrimSpace(o.BotID),
		OwnerBotID:    strings.TrimSpace(o.OwnerBotID),
		ManagedHidden: o.ManagedHidden,
	}
}

// KernelSplitOptions configures a lock-safe pane split mutation.
type KernelSplitOptions struct {
	Target   string
	Axis     SplitAxis
	Kind     PaneKind
	Ratio    float64
	Before   bool
	Focus    *bool
	TermOpts KernelTerminalSpawnOpts
}

// KernelExecPaneResult is returned by EnsureTerminalPaneForExec.
type KernelExecPaneResult struct {
	Pane    ResolvedPane
	Session *terminal.Session
	Created bool
}

// KernelZoomResult reports the resulting zoom state of a tab.
type KernelZoomResult struct {
	WorkspaceID  int
	PaneID       int
	Zoomed       bool
	ZoomedPaneID int
}

// --- Pane Creation, Split, and Exec Pane Setup ---

// SplitPane splits the resolved target pane and returns a snapshot of the newly created pane.
func (k *Kernel) SplitPane(opts KernelSplitOptions) (KernelPaneInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelPaneInfo{}, err
	}
	axis := opts.Axis
	if axis == 0 {
		axis = SplitHorizontal
	}
	kind := opts.Kind
	if kind == "" {
		kind = PaneTerminal
	}
	ratio := opts.Ratio
	if ratio <= 0 {
		ratio = 0.50
	}
	target := k.PreResolveAgentTarget(opts.Target)

	m := k.m
	m.mu.Lock()
	ws, targetPane, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return KernelPaneInfo{}, err
	}
	spawnOpts := opts.TermOpts.toInternal()
	spawnOpts.Title = strings.TrimSpace(spawnOpts.Title)
	spawnOpts.Cmd = strings.TrimSpace(spawnOpts.Cmd)
	if spawnDir := strings.TrimSpace(spawnOpts.Dir); spawnDir != "" {
		if !filepath.IsAbs(spawnDir) {
			spawnDir = filepath.Join(ws.Root, spawnDir)
		}
		spawnDir = filepath.Clean(spawnDir)
		st, statErr := os.Stat(spawnDir)
		if statErr != nil || !st.IsDir() {
			m.mu.Unlock()
			return KernelPaneInfo{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid directory %q", opts.TermOpts.Dir))
		}
		spawnOpts.Dir = spawnDir
	}
	tab := targetPane.tab
	if opts.TermOpts.ManagedHidden {
		p := m.newPaneWithOptsLocked(ws, tab, kind, spawnOpts)
		tab.Hidden = append(tab.Hidden, &HiddenPane{
			PaneID:       p.ID,
			Kind:         p.Kind,
			GroupManaged: true,
			Siblings:     []int{targetPane.ID},
			Axis:         axis,
			Ratio:        ratio,
		})
		info := k.paneInfoRLocked(ws, p, true)
		m.mu.Unlock()
		m.emitChange()
		return info, nil
	}
	prevActive := tab.ActivePaneID
	p := m.splitPaneWithOptsLocked(ws, targetPane, axis, kind, ratio, opts.Before, spawnOpts)
	if opts.Focus != nil && !*opts.Focus {
		tab.ActivePaneID = prevActive
	}
	info := k.paneInfoRLocked(ws, p, true)
	m.mu.Unlock()

	m.emitChange()
	return info, nil
}

// EnsureTerminalPaneForExec resolves (or creates when create=true) a terminal
// pane suitable for interactive command execution and returns its live session.
func (k *Kernel) EnsureTerminalPaneForExec(target string, create bool) (KernelExecPaneResult, error) {
	if err := k.requireManager(); err != nil {
		return KernelExecPaneResult{}, err
	}
	if strings.TrimSpace(target) != "" {
		target = k.PreResolveAgentTarget(target)
	}
	m := k.m
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	var err error
	created := false
	if strings.TrimSpace(target) != "" {
		ws, p, err = k.resolveTargetRLocked(target)
		if err != nil {
			if !create {
				m.mu.Unlock()
				return KernelExecPaneResult{}, err
			}
			ws = m.activeWorkspaceLocked()
			if ws == nil {
				m.mu.Unlock()
				return KernelExecPaneResult{}, appport.NewError(appport.CodeNotFound, "no active workspace")
			}
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return KernelExecPaneResult{}, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
		p = nil
		if ws.WorkspaceTab != nil {
			for _, cand := range ws.WorkspaceTab.allPaneIDs() {
				cp := ws.Panes[cand]
				if cp != nil && cp.Kind == PaneTerminal && cp.OwnerBotID == "" && cp.OwnerGroupID == "" {
					p = cp
					break
				}
			}
		}
		if p == nil {
			for _, tab := range ws.tabs {
				for _, cand := range tab.allPaneIDs() {
					cp := ws.Panes[cand]
					if cp != nil && cp.Kind == PaneTerminal && cp.OwnerBotID == "" && cp.OwnerGroupID == "" {
						p = cp
						break
					}
				}
				if p != nil {
					break
				}
			}
		}
		if p == nil && create {
			p = m.splitPaneLocked(ws, ws.ActivePane(), SplitHorizontal, PaneTerminal, 0.50)
			created = true
		}
		if p == nil {
			m.mu.Unlock()
			return KernelExecPaneResult{}, appport.NewError(appport.CodeNotFound, "no terminal pane found (pass --create to open one)")
		}
	}
	if p.Kind != PaneTerminal {
		if create {
			p = m.splitPaneLocked(ws, p, SplitHorizontal, PaneTerminal, 0.50)
			created = true
		} else {
			ref := p.ScopeRef(ws.ID)
			kind := p.Kind
			m.mu.Unlock()
			return KernelExecPaneResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("pane %s is %s, not a terminal pane", ref, kind))
		}
	}
	sess := p.ActiveTerminal().ActiveSession()
	if sess == nil {
		m.mu.Unlock()
		return KernelExecPaneResult{}, appport.NewError(appport.CodeInvalidArgument, "target terminal pane has no running shell")
	}
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()

	if created {
		m.emitChange()
	}
	return KernelExecPaneResult{
		Pane:    rp,
		Session: sess,
		Created: created,
	}, nil
}

// --- Focus, Zoom, Resize, Visibility, Lifecycle ---

// FocusTarget focuses the resolved pane target and returns its snapshot.
func (k *Kernel) FocusTarget(target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	if p != nil {
		m.focusPaneLocked(ws, p)
	}
	active := ws.Panes[ws.ActivePaneID]
	if active == nil {
		active = p
	}
	rp := k.resolvedPaneRLocked(ws, active)
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// ZoomPane sets ("on"/"off") or toggles zoom on the resolved pane target.
func (k *Kernel) ZoomPane(target, mode string) (KernelZoomResult, error) {
	if err := k.requireManager(); err != nil {
		return KernelZoomResult{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return KernelZoomResult{}, err
	}
	m.Layouts().ensureVisibleLocked(p)
	tab := p.tab
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on":
		tab.ZoomedPaneID = p.ID
	case "off":
		tab.ZoomedPaneID = 0
	default:
		if tab.ZoomedPaneID == p.ID {
			tab.ZoomedPaneID = 0
		} else {
			tab.ZoomedPaneID = p.ID
		}
	}
	if tab.ZoomedPaneID > 0 {
		tab.ActivePaneID = tab.ZoomedPaneID
	}
	res := KernelZoomResult{
		WorkspaceID:  ws.ID,
		PaneID:       p.ID,
		Zoomed:       tab.ZoomedPaneID != 0,
		ZoomedPaneID: tab.ZoomedPaneID,
	}
	m.mu.Unlock()
	m.emitChange()
	return res, nil
}

// ResizePaneLayout adjusts BSP split ratios around the resolved pane target.
func (k *Kernel) ResizePaneLayout(target string, dir NavDir, step float64) (ResolvedPane, bool, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, false, err
	}
	if step <= 0 {
		step = 0.05
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, false, err
	}
	ok := ResizePane(p.tab.Layout, p.ID, dir, step)
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return rp, ok, nil
}

// ResizeTerminalPane resizes the PTY of the resolved terminal pane to cols x rows.
// Acquires VTMu only AFTER releasing WorkspaceManager.mu.
func (k *Kernel) ResizeTerminalPane(target string, cols, rows int) (ResolvedPane, error) {
	return k.ResizeTerminalPaneForClient(target, "", cols, rows)
}

// ResizeTerminalPaneForClient records clientID's viewport size on the active
// terminal tab of target and resizes the underlying PTY according to
// cfg.WindowSizePolicy ("smallest" default, or "latest").
// Acquires VTMu only AFTER releasing WorkspaceManager.mu.
func (k *Kernel) ResizeTerminalPaneForClient(target, clientID string, cols, rows int) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	if cols <= 0 || rows <= 0 || cols > 65535 || rows > 65535 {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid terminal dimensions %dx%d (expected 1..65535)", cols, rows))
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.RLock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return ResolvedPane{}, err
	}
	rp := k.resolvedPaneRLocked(ws, p)
	policy := m.cfg.WindowSizePolicy
	var termTab *TerminalTab
	if p.Kind == PaneTerminal {
		termTab = p.ActiveTerminal()
	}
	m.mu.RUnlock()

	if termTab == nil {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, "target pane has no resizable terminal")
	}
	termTab.VTMu.Lock()
	termSess := termTab.Session
	var resizeErr error
	if termSess != nil {
		targetCols, targetRows, shouldResize := termTab.NegotiateViewportResize(clientID, cols, rows, policy)
		if shouldResize && targetCols > 0 && targetRows > 0 {
			resizeErr = termSess.Resize(targetCols, targetRows)
		}
	}
	termTab.VTMu.Unlock()
	if termSess == nil {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, "target pane has no resizable terminal")
	}
	if resizeErr != nil {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, resizeErr.Error())
	}
	m.PublishPaneOutput(rp.WorkspaceID, rp.TabID, rp.PaneID)
	return rp, nil
}

// ReleaseTerminalClientViewport removes clientID from all terminal tabs on
// paneID and re-negotiates PTY dimensions across any remaining active clients.
func (k *Kernel) ReleaseTerminalClientViewport(paneID int, clientID string) {
	if clientID == "" || k.requireManager() != nil || paneID <= 0 {
		return
	}
	m := k.m
	m.mu.RLock()
	policy := m.cfg.WindowSizePolicy
	ws, p, err := k.findPaneByIDRLocked(paneID)
	if err != nil || ws == nil || p == nil || p.Kind != PaneTerminal {
		m.mu.RUnlock()
		return
	}
	rp := k.resolvedPaneRLocked(ws, p)
	wsID, tabID := rp.WorkspaceID, rp.TabID
	tabs := append([]*TerminalTab(nil), p.Terms...)
	m.mu.RUnlock()

	resized := false
	for _, termTab := range tabs {
		if termTab == nil {
			continue
		}
		termTab.VTMu.Lock()
		termSess := termTab.Session
		targetCols, targetRows, shouldResize := termTab.ReleaseClientViewport(clientID, policy)
		if shouldResize && termSess != nil && targetCols > 0 && targetRows > 0 {
			if err := termSess.Resize(targetCols, targetRows); err == nil {
				resized = true
			}
		}
		termTab.VTMu.Unlock()
	}
	if resized {
		m.PublishPaneOutput(wsID, tabID, paneID)
	}
}

// ClosePaneTarget closes the resolved pane target unless busy (when force=false).
func (k *Kernel) ClosePaneTarget(target string, force bool) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	if !force {
		if busy, reason := kernelPaneBusyRLocked(p); busy {
			m.mu.Unlock()
			return ResolvedPane{}, appport.NewError(appport.CodeBusy, reason)
		}
	}
	rp := k.resolvedPaneRLocked(ws, p)
	err = m.closePaneLocked(ws, p.ID)
	m.mu.Unlock()
	if err != nil {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	m.emitChange()
	return rp, nil
}

// HidePaneTarget hides the resolved pane while keeping its live resources running.
func (k *Kernel) HidePaneTarget(target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	rp := k.resolvedPaneRLocked(ws, p)
	if err := m.Layouts().hidePaneLocked(p); err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// ShowPaneTarget restores (if hidden) and focuses the resolved pane target.
func (k *Kernel) ShowPaneTarget(target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	m.focusPaneLocked(ws, p)
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// TogglePaneKind hides a visible pane of kind (when >1 panes exist) or
// restores/opens one, returning the affected pane and action ("hidden" or "shown").
func (k *Kernel) TogglePaneKind(wsTarget string, kind PaneKind) (ResolvedPane, string, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, "", err
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(wsTarget)
	if ws == nil {
		m.mu.Unlock()
		return ResolvedPane{}, "", appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	var action string
	var p *Pane
	if existing := ws.FindPaneByKind(kind); existing != nil && len(ws.Layout.LeafIDs()) > 1 {
		p = existing
		if err := m.Layouts().hidePaneLocked(existing); err != nil {
			m.mu.Unlock()
			return ResolvedPane{}, "", appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		action = "hidden"
	} else {
		p = m.Layouts().openKindLocked(ws, kind)
		action = "shown"
	}
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()
	m.emitChange()
	return rp, action, nil
}

// RenamePaneTarget assigns (or clears when empty) the custom title on target.
func (k *Kernel) RenamePaneTarget(target, title string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	m.applyPaneRenameLocked(p, strings.TrimSpace(title))
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// RespawnPaneTarget replaces the active terminal session in a terminal pane
// with a fresh shell while preserving its working directory and custom title.
func (k *Kernel) RespawnPaneTarget(target string, force bool) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	ws, p, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, "respawn-pane only supports terminal panes")
	}
	if !force {
		if busy, reason := kernelPaneBusyRLocked(p); busy {
			m.mu.Unlock()
			return ResolvedPane{}, appport.NewError(appport.CodeBusy, reason)
		}
	}
	var dir, title string
	var oldSess *terminal.Session
	if old := p.ActiveTerminal(); old != nil {
		dir = old.Dir
		if tTitle, tCustom := old.TitleSnapshot(); tCustom {
			title = tTitle
		}
		for i, tab := range p.Terms {
			if tab == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				old.VTMu.Lock()
				oldSess = old.Session
				old.Session = nil
				old.VTMu.Unlock()
				break
			}
		}
	}
	m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Dir: dir, Title: title})
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()
	if oldSess != nil {
		go oldSess.Close()
	}
	m.emitChange()
	return rp, nil
}

// SwapPaneTargets swaps the layout positions of source and target within the same workspace.
func (k *Kernel) SwapPaneTargets(source, target string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	if strings.TrimSpace(target) == "" {
		return ResolvedPane{}, appport.NewError(appport.CodeInvalidArgument, "swap-pane requires a target pane")
	}
	source = k.PreResolveAgentTarget(source)
	target = k.PreResolveAgentTarget(target)
	m := k.m
	m.mu.Lock()
	wsA, pA, err := k.resolveTargetRLocked(source)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	wsB, pB, err := k.resolveTargetRLocked(target)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	if err := k.swapPanesLocked(wsA, pA, wsB, pB); err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	rp := k.resolvedPaneRLocked(wsA, pA)
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// SwapPaneIDs swaps the layout positions of paneAID and paneBID within the same workspace.
func (k *Kernel) SwapPaneIDs(paneAID, paneBID int) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	if paneAID == paneBID || paneAID <= 0 || paneBID <= 0 {
		return nil
	}
	m := k.m
	m.mu.Lock()
	wsA, pA, err := k.findPaneByIDRLocked(paneAID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	wsB, pB, err := k.findPaneByIDRLocked(paneBID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if err := k.swapPanesLocked(wsA, pA, wsB, pB); err != nil {
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

func (k *Kernel) swapPanesLocked(wsA *Workspace, pA *Pane, wsB *Workspace, pB *Pane) error {
	if wsA.ID != wsB.ID {
		return appport.NewError(appport.CodeInvalidArgument, "cannot swap panes across different workspaces")
	}
	if pA.ID == pB.ID {
		return nil
	}
	k.m.Layouts().ensureVisibleLocked(pA)
	k.m.Layouts().ensureVisibleLocked(pB)
	if pA.tab == nil || pB.tab == nil {
		return appport.NewError(appport.CodeInvalidArgument, "pane is not attached to a tab")
	}
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		return appport.NewError(appport.CodeInvalidArgument, "cannot locate panes in layout")
	}
	tabA, tabB := pA.tab, pB.tab
	leafA.PaneID, leafB.PaneID = pB.ID, pA.ID
	pA.tab, pB.tab = tabB, tabA
	if tabA != tabB {
		if tabA.ActivePaneID == pA.ID {
			tabA.ActivePaneID = pB.ID
		}
		if tabB.ActivePaneID == pB.ID {
			tabB.ActivePaneID = pA.ID
		}
		if tabA.ZoomedPaneID == pA.ID {
			tabA.ZoomedPaneID = 0
		}
		if tabB.ZoomedPaneID == pB.ID {
			tabB.ZoomedPaneID = 0
		}
	}
	return nil
}

// OpenFileInPane opens or focuses a Files pane in target's workspace and loads
// path outside WorkspaceManager.mu.
func (k *Kernel) OpenFileInPane(ctx context.Context, target, path string) (ResolvedPane, string, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, "", err
	}
	if strings.TrimSpace(path) == "" {
		return ResolvedPane{}, "", appport.NewError(appport.CodeInvalidArgument, "file path is required")
	}
	m := k.m
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	if strings.TrimSpace(target) != "" {
		var err error
		ws, p, err = k.resolveTargetRLocked(target)
		if err != nil {
			m.mu.Unlock()
			return ResolvedPane{}, "", err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return ResolvedPane{}, "", appport.NewError(appport.CodeNotFound, "no active workspace")
		}
	}
	if p == nil || p.Kind != PaneFiles {
		p = m.Layouts().openKindLocked(ws, PaneFiles)
	} else {
		m.focusPaneLocked(ws, p)
	}
	fc := p.Files
	if fc == nil {
		fc = ws.Files
	}
	rp := k.resolvedPaneRLocked(ws, p)
	m.mu.Unlock()

	if fc == nil {
		return ResolvedPane{}, "", appport.NewError(appport.CodeUnavailable, "files controller unavailable")
	}
	if err := fc.OpenFile(ctx, path); err != nil {
		return ResolvedPane{}, "", appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	m.emitChange()
	return rp, fc.Snapshot().RelPath, nil
}
