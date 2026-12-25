package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/session"
)

// KernelApplyLayoutOptions configures applying a declarative LayoutSpec.
type KernelApplyLayoutOptions struct {
	Workspace    string
	NewWorkspace bool
	Force        bool
	Spec         session.LayoutSpec
}

// KernelScriptPaneOptions configures creating or reusing a managed script terminal pane.
type KernelScriptPaneOptions struct {
	WorkspaceID int
	ScriptName  string
	Title       string
	Dir         string
	Cmd         string
	ExtraEnv    []string
	IsService   bool
	Restart     bool
}

// KernelScriptPaneResult reports the target pane and whether an existing pane was reused.
type KernelScriptPaneResult struct {
	Pane   ResolvedPane
	Reused bool
}

// ApplyWorkspaceLayoutSpec validates and applies a declarative LayoutSpec to an
// existing or newly created workspace, tearing down old panes and performing
// post-apply agent/file switches outside WorkspaceManager.mu.
func (k *Kernel) ApplyWorkspaceLayoutSpec(ctx context.Context, opts KernelApplyLayoutOptions) (KernelWorkspaceInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelWorkspaceInfo{}, err
	}
	spec := opts.Spec
	if len(spec.Tabs) == 0 {
		return KernelWorkspaceInfo{}, appport.NewError(appport.CodeInvalidArgument, "layout spec requires at least one tab")
	}
	m := k.m
	validateRoot := m.root
	if !opts.NewWorkspace {
		m.mu.RLock()
		existingWS := k.findWorkspaceByTargetRLocked(opts.Workspace)
		if existingWS != nil {
			validateRoot = existingWS.Root
		}
		m.mu.RUnlock()
		if existingWS == nil {
			return KernelWorkspaceInfo{}, appport.NewError(appport.CodeNotFound, "workspace not found")
		}
	}
	for i, ts := range spec.Tabs {
		checkRoot := validateRoot
		if opts.NewWorkspace && strings.TrimSpace(spec.Worktree) != "" {
			checkRoot = ""
		}
		if err := kernelValidateLayoutNodeSpec(ts.Layout, checkRoot); err != nil {
			return KernelWorkspaceInfo{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("tab %d: %v", i+1, err))
		}
	}

	var ws *Workspace
	var err error
	if opts.NewWorkspace {
		if strings.TrimSpace(spec.Worktree) != "" {
			ws, _, err = m.CreateWorktreeWorkspace(ctx, spec.Worktree, "", PaneAgent)
			if err != nil {
				return KernelWorkspaceInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
			if title := strings.TrimSpace(spec.Workspace); title != "" {
				m.RenameWorkspace(ws.ID, title)
			}
		} else {
			ws, _ = m.CreateSharedWorkspace(spec.Workspace, PaneAgent)
		}
	}

	type postOpenFile struct {
		fc   *FilesController
		path string
	}
	type postSwitchAgent struct {
		ag      *AgentController
		agentID string
	}
	var toClose []*Pane
	var filesToOpen []postOpenFile
	var agentsToSwitch []postSwitchAgent

	m.mu.Lock()
	if !opts.NewWorkspace {
		ws = k.findWorkspaceByTargetRLocked(opts.Workspace)
		if ws == nil {
			m.mu.Unlock()
			return KernelWorkspaceInfo{}, appport.NewError(appport.CodeNotFound, "workspace not found")
		}
		if !opts.Force {
			for _, oldPane := range ws.Panes {
				if busy, reason := kernelPaneBusyRLocked(oldPane); busy {
					m.mu.Unlock()
					return KernelWorkspaceInfo{}, appport.NewError(appport.CodeBusy, reason)
				}
			}
		}
	} else {
		stillPresent := false
		for _, cur := range m.workspaces {
			if cur == ws {
				stillPresent = true
				break
			}
		}
		if !stillPresent {
			m.mu.Unlock()
			return KernelWorkspaceInfo{}, appport.NewError(appport.CodeNotFound, "workspace was closed during layout apply")
		}
	}
	for _, oldPane := range ws.Panes {
		toClose = append(toClose, oldPane)
	}
	ws.Panes = map[int]*Pane{}
	ws.tabs = nil
	ws.WorkspaceTab = nil
	ws.nextTabID = 1

	var buildNode func(tab *WorkspaceTab, ns *session.LayoutNodeSpec) *LayoutNode
	buildNode = func(tab *WorkspaceTab, ns *session.LayoutNodeSpec) *LayoutNode {
		if ns.Left != nil && ns.Right != nil {
			axis := SplitHorizontal
			if strings.EqualFold(strings.TrimSpace(ns.Axis), "vertical") {
				axis = SplitVertical
			}
			ratio := ns.Ratio
			if ratio <= 0 {
				ratio = 0.50
			}
			return &LayoutNode{
				Axis:  axis,
				Ratio: clampRatio(ratio),
				Left:  buildNode(tab, ns.Left),
				Right: buildNode(tab, ns.Right),
			}
		}
		kind := PaneTerminal
		if ns.Kind != "" {
			if knd, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(ns.Kind))); ok {
				kind = knd
			}
		}
		p := m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{
			Dir:   ns.Dir,
			Title: ns.Title,
			Cmd:   ns.Cmd,
		})
		if ns.Focused || tab.ActivePaneID == 0 {
			tab.ActivePaneID = p.ID
		}
		if kind == PaneAgent && strings.TrimSpace(ns.AgentID) != "" && p.Agent != nil {
			agentsToSwitch = append(agentsToSwitch, postSwitchAgent{ag: p.Agent, agentID: strings.TrimSpace(ns.AgentID)})
		}
		if kind == PaneFiles && strings.TrimSpace(ns.File) != "" {
			fc := p.Files
			if fc == nil {
				fc = ws.Files
			}
			if fc != nil {
				filesToOpen = append(filesToOpen, postOpenFile{fc: fc, path: strings.TrimSpace(ns.File)})
			}
		}
		return &LayoutNode{PaneID: p.ID}
	}

	var activeTab *WorkspaceTab
	for _, ts := range spec.Tabs {
		tab := &WorkspaceTab{
			ID:    ws.nextTabID,
			UID:   NewEntityUID(UIDPrefixTab),
			Title: strings.TrimSpace(ts.Title),
		}
		ws.nextTabID++
		tab.Layout = buildNode(tab, ts.Layout)
		if tab.ActivePaneID == 0 {
			if leaves := tab.Layout.LeafIDs(); len(leaves) > 0 {
				tab.ActivePaneID = leaves[0]
			}
		}
		ws.tabs = append(ws.tabs, tab)
		if ts.Active || activeTab == nil {
			activeTab = tab
		}
	}
	ws.WorkspaceTab = activeTab
	m.activeWSID = ws.ID
	wi := k.workspaceInfoRLocked(ws, true)
	m.mu.Unlock()

	for _, old := range toClose {
		go closePaneResources(old)
	}
	for _, sw := range agentsToSwitch {
		_ = sw.ag.SwitchAgent(sw.agentID)
	}
	for _, fo := range filesToOpen {
		_ = fo.fc.OpenFile(ctx, fo.path)
	}
	m.emitChange()
	return wi, nil
}

// LaunchScriptPane launches or reuses a managed terminal pane for a project script.
func (k *Kernel) LaunchScriptPane(opts KernelScriptPaneOptions) (KernelScriptPaneResult, error) {
	if err := k.requireManager(); err != nil {
		return KernelScriptPaneResult{}, err
	}
	m := k.m
	m.mu.Lock()
	ws := m.workspaceByIDLocked(opts.WorkspaceID)
	if ws == nil {
		m.mu.Unlock()
		return KernelScriptPaneResult{}, appport.NewError(appport.CodeNotFound, "workspace not found")
	}

	var existing *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(p.CustomTitle), opts.Title) {
				existing = p
				break
			}
		}
		if existing != nil {
			break
		}
	}

	var targetPane *Pane
	reused := false
	var oldTerms []*TerminalTab
	spawnOpts := terminalSpawnOpts{
		Dir:      opts.Dir,
		Title:    opts.Title,
		Cmd:      opts.Cmd,
		ExtraEnv: append([]string(nil), opts.ExtraEnv...),
	}

	if existing != nil {
		activeTerm := existing.ActiveTerminal()
		alive := activeTerm != nil && !activeTerm.IsExited()
		if opts.IsService && alive && !opts.Restart {
			m.focusPaneLocked(ws, existing)
			targetPane = existing
			reused = true
		} else {
			oldTerms = append([]*TerminalTab(nil), existing.Terms...)
			existing.Terms = nil
			existing.ActiveTab = 0
			m.spawnTerminalTabWithOptsLocked(ws, existing, spawnOpts)
			existing.CustomTitle = opts.Title
			m.focusPaneLocked(ws, existing)
			targetPane = existing
			reused = true
		}
	} else {
		anchor := ws.ActivePane()
		if anchor == nil {
			targetPane = m.newWorkspaceTabLocked(ws, PaneTerminal)
			oldTerms = append([]*TerminalTab(nil), targetPane.Terms...)
			targetPane.Terms = nil
			targetPane.ActiveTab = 0
			m.spawnTerminalTabWithOptsLocked(ws, targetPane, spawnOpts)
			targetPane.CustomTitle = opts.Title
		} else {
			axis := SplitVertical
			if anchor.Kind == PaneAgent {
				axis = SplitHorizontal
			}
			targetPane = m.splitPaneWithOptsLocked(ws, anchor, axis, PaneTerminal, 0.45, false, spawnOpts)
			targetPane.CustomTitle = opts.Title
		}
		m.focusPaneLocked(ws, targetPane)
	}

	rp := k.resolvedPaneRLocked(ws, targetPane)
	m.mu.Unlock()

	for _, ot := range oldTerms {
		if ot == nil {
			continue
		}
		ot.VTMu.Lock()
		sess := ot.Session
		ot.Session = nil
		ot.VTMu.Unlock()
		if sess != nil {
			go sess.Close()
		}
	}
	m.publishEvent(events.Event{
		Type:        "script.started",
		WorkspaceID: opts.WorkspaceID,
		TabID:       rp.TabID,
		PaneID:      rp.PaneID,
		PaneRef:     rp.PaneRef,
		PaneUID:     rp.PaneUID,
		Detail:      opts.ScriptName,
	})
	m.emitChange()
	return KernelScriptPaneResult{
		Pane:   rp,
		Reused: reused,
	}, nil
}

func kernelValidateLayoutNodeSpec(n *session.LayoutNodeSpec, baseRoot string) error {
	if n == nil {
		return fmt.Errorf("layout node cannot be nil")
	}
	if n.Left != nil || n.Right != nil {
		if n.Left == nil || n.Right == nil {
			return fmt.Errorf("split layout node must specify both left and right")
		}
		if err := kernelValidateLayoutNodeSpec(n.Left, baseRoot); err != nil {
			return err
		}
		return kernelValidateLayoutNodeSpec(n.Right, baseRoot)
	}
	if n.Kind != "" {
		if _, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(n.Kind))); !ok {
			return fmt.Errorf("unknown pane kind %q", n.Kind)
		}
	}
	if d := strings.TrimSpace(n.Dir); d != "" && baseRoot != "" {
		resolved := d
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(baseRoot, resolved)
		}
		st, err := os.Stat(filepath.Clean(resolved))
		if err != nil || !st.IsDir() {
			return fmt.Errorf("invalid pane directory %q", n.Dir)
		}
	}
	return nil
}
