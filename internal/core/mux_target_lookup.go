package core

import (
	"fmt"
	"strings"

	"dodo/internal/terminal"
)

func (mx *muxService) findPaneByTitleInWorkspaceLocked(ws *Workspace, title string) *Pane {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return nil
	}
	var partial *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			info, _ := mx.paneInfoLocked(ws, p)
			tLow := strings.ToLower(info.Title)
			if tLow == low {
				return p
			}
			if partial == nil && len(low) >= 2 && strings.Contains(tLow, low) {
				partial = p
			}
		}
	}
	return partial
}

func isExplicitTabLocator(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if ValidEntityUID(s, UIDPrefixTab) {
		return true
	}
	if _, ok := parsePrefixedPositiveInt(s, 't'); ok {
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

func (mx *muxService) findTabInWorkspaceLocked(ws *Workspace, spec string) *WorkspaceTab {
	tab, _ := mx.findTabInWorkspaceStrictLocked(ws, spec)
	return tab
}

func (mx *muxService) findTabInWorkspaceStrictLocked(ws *Workspace, spec string) (*WorkspaceTab, error) {
	if ws == nil {
		return nil, notFoundControl("workspace not found")
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		if ws.WorkspaceTab == nil {
			return nil, notFoundControl("no active tab")
		}
		return ws.WorkspaceTab, nil
	}
	// Canonical opaque tab UID (tb_<hex>).
	if ValidEntityUID(s, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, s) {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical scoped tab ref (w<N>:t<M>).
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		if ref.WorkspaceID != ws.ID {
			return nil, notFoundControl("tab " + s + " not found in workspace " + ws.ScopeRef())
		}
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical local tab ref (t<M>).
	if id, ok := parsePrefixedPositiveInt(s, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + TabRef(ws.ID, id) + " not found")
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" || low == "previous" {
		if len(ws.tabs) == 0 {
			return nil, notFoundControl("workspace has no tabs")
		}
		cur := 0
		for i, tab := range ws.tabs {
			if tab == ws.WorkspaceTab {
				cur = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "previous" {
			delta = -1
		}
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)], nil
	}
	// Title match — reject ambiguous duplicate titles so destructive commands
	// like `kill-tab Term` never silently destroy the wrong tab.
	var matches []*WorkspaceTab
	var matchDescs []string
	for _, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			matches = append(matches, tab)
			matchDescs = append(matchDescs, tab.ScopeRef(ws.ID))
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, invalidControl(fmt.Sprintf("ambiguous tab title %q matches %d tabs (%s); specify tab ref (e.g. %s)", s, len(matches), strings.Join(matchDescs, ", "), matchDescs[0]))
	}
	return nil, notFoundControl("tab " + s + " not found")
}

// resolveWorkspaceAndTabLocked resolves a (workspace, tab) pair. When wsSpec is
// omitted and tabSpec is a globally unambiguous canonical tab handle ("w2:t1"
// or "tb_<hex>"), it locates the owning workspace across all workspaces rather
// than restricting lookup to the currently active workspace.
func (mx *muxService) resolveWorkspaceAndTabLocked(wsSpec, tabSpec string) (*Workspace, *WorkspaceTab, error) {
	m := mx.m
	wsTrim := strings.TrimSpace(wsSpec)
	tabTrim := strings.TrimSpace(tabSpec)
	if wsTrim == "" && tabTrim != "" {
		if ValidEntityUID(tabTrim, UIDPrefixTab) {
			for _, ws := range m.workspaces {
				for _, tab := range ws.tabs {
					if tab != nil && strings.EqualFold(tab.UID, tabTrim) {
						return ws, tab, nil
					}
				}
			}
			return nil, nil, notFoundControl("tab " + tabTrim + " not found")
		}
		if ref, ok := ParseScopedRef(tabTrim); ok && ref.Kind == ScopedRefTab {
			ws := mx.findWorkspaceByIDLocked(ref.WorkspaceID)
			if ws == nil {
				return nil, nil, notFoundControl("workspace " + WorkspaceRef(ref.WorkspaceID) + " not found")
			}
			for _, tab := range ws.tabs {
				if tab.ID == ref.TabID {
					return ws, tab, nil
				}
			}
			return nil, nil, notFoundControl("tab " + tabTrim + " not found")
		}
	}
	ws := mx.findWorkspaceByTargetLocked(wsTrim)
	if ws == nil {
		return nil, nil, notFoundControl("workspace not found")
	}
	tab, err := mx.findTabInWorkspaceStrictLocked(ws, tabTrim)
	if err != nil {
		return nil, nil, err
	}
	return ws, tab, nil
}

func (mx *muxService) findWorkspaceByIDLocked(id int) *Workspace {
	m := mx.m
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

func (mx *muxService) resolveWorkspaceTargetLocked(target string) (*Workspace, error) {
	t := strings.TrimSpace(target)
	ws := mx.findWorkspaceByTargetLocked(t)
	if ws == nil {
		if t == "" {
			return nil, notFoundControl("no active workspace")
		}
		return nil, notFoundControl("workspace " + t + " not found")
	}
	return ws, nil
}

func (mx *muxService) findWorkspaceByTargetLocked(target string) *Workspace {
	m := mx.m
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		return m.activeWorkspaceLocked()
	}
	// Canonical opaque workspace UID (ws_<hex>).
	if ValidEntityUID(t, UIDPrefixWorkspace) {
		for _, ws := range m.workspaces {
			if strings.EqualFold(ws.UID, t) {
				return ws
			}
		}
		return nil
	}
	// Canonical workspace ref (w<N>).
	if id, ok := parsePrefixedPositiveInt(t, 'w'); ok {
		return mx.findWorkspaceByIDLocked(id)
	}
	low := strings.ToLower(t)
	for _, ws := range m.workspaces {
		if strings.ToLower(ws.DisplayTitle()) == low || strings.ToLower(ws.Branch) == low {
			return ws
		}
	}
	return nil
}

func paneBusyForMuxLocked(p *Pane) (bool, string) {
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
			if t.Session != nil && !t.IsExited() && !t.Session.IsShellIdle() {
				if extIdle && t == activeTab && activeTerminalMatchesExternalAgent(p, t, ext.Agent) {
					continue
				}
				return true, fmt.Sprintf("terminal pane p%d has a running foreground command (use -f/--force to close)", p.ID)
			}
		}
	}
	return false, ""
}

// activeTerminalMatchesExternalAgent verifies that a busy terminal's foreground
// process is still the hooked external agent (and not a subsequent shell command
// like `make` started after the agent exited with stale `completed` state).
func activeTerminalMatchesExternalAgent(p *Pane, t *TerminalTab, extAgent string) bool {
	if p == nil || t == nil || t.Session == nil || strings.TrimSpace(extAgent) == "" {
		return false
	}
	det := p.DetectedAgentStatus()
	t.VTMu.Lock()
	snap := t.Session.SnapshotMetadata("")
	t.VTMu.Unlock()

	insp := terminal.InspectSnapshot(snap)
	if insp.Agent != "" {
		if det != nil && strings.EqualFold(det.Agent, insp.Agent) && det.Running {
			return false
		}
		return strings.EqualFold(insp.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
		// Live OS process inspection succeeded and confirmed no agent is in the foreground.
		return false
	}
	// No live OS PID (e.g. stub PTY backend in tests): require cached DetectedAgent
	// to match the external agent and not be actively running.
	if det != nil && det.Agent != "" {
		if det.Running {
			return false
		}
		return strings.EqualFold(det.Agent, extAgent) || strings.EqualFold(extAgent, "external")
	}
	return false
}

// preResolveAgentPredicate resolves `agent:<id>` selectors against live
// terminal-hosted AI agents (e.g. Claude Code / Codex running inside a PTY)
// without holding m.mu during OS process-table inspection.
func (mx *muxService) preResolveAgentPredicate(target string) string {
	m := mx.m
	trimmed := strings.TrimSpace(target)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || !strings.EqualFold(strings.TrimSpace(trimmed[:colon]), "agent") {
		return target
	}
	val := strings.TrimSpace(trimmed[colon+1:])
	if val == "" {
		return target
	}
	// Fast path: already matches a PaneAgent or pane title under lock.
	m.mu.RLock()
	if _, _, err := mx.resolveTargetLocked(trimmed); err == nil {
		m.mu.RUnlock()
		return target
	}
	type termCand struct {
		paneUID string
		paneRef string
		snap    terminal.MetadataSnapshot
	}
	var cands []termCand
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				t := p.ActiveTerminal()
				if t == nil || t.Session == nil || t.IsExited() {
					continue
				}
				t.VTMu.Lock()
				snap := t.Session.SnapshotMetadata(m.cfg.Shell)
				t.VTMu.Unlock()
				cands = append(cands, termCand{paneUID: p.UID, paneRef: PaneRef(ws.ID, tab.ID, p.ID), snap: snap})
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
