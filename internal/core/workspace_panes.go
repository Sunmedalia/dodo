package core

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

func (m *WorkspaceManager) ActiveWorkspace() *Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeWorkspaceLocked()
}

func (m *WorkspaceManager) activeWorkspaceLocked() *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == m.activeWSID {
			return ws
		}
	}
	if len(m.workspaces) > 0 {
		m.activeWSID = m.workspaces[0].ID
		return m.workspaces[0]
	}
	return nil
}

func (m *WorkspaceManager) Workspaces() []*Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Workspace, len(m.workspaces))
	copy(out, m.workspaces)
	return out
}

// WorkspacePane looks up a pane while background group launches and mux
// requests may be changing the workspace's pane map.
func (m *WorkspaceManager) WorkspacePane(ws *Workspace, id int) *Pane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ws.Panes[id]
}

// WorkspacePaneReferences snapshots membership for iteration outside the lock.
// Pane controllers and their live state are shared, as in PaneReferences.
func (m *WorkspaceManager) WorkspacePaneReferences(ws *Workspace) map[int]*Pane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return maps.Clone(ws.Panes)
}

// PaneReferences captures the pane set while mux clients may be changing
// the layout. Only thread-safe agent status accessors may be read afterwards.
func (m *WorkspaceManager) PaneReferences() map[int]*Pane {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[int]*Pane)
	for _, ws := range m.workspaces {
		for id, p := range ws.Panes {
			out[id] = p
		}
	}
	return out
}

func (m *WorkspaceManager) WorkspaceStatuses() []WorkspaceStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceStatus, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		st := WorkspaceStatus{
			WorkspaceID: ws.ID,
			Title:       ws.DisplayTitle(),
			Branch:      ws.Branch,
			IsWorktree:  ws.IsWorktree,
			Active:      ws.ID == m.activeWSID,
			PaneCount:   len(ws.Panes),
			TabCount:    len(ws.tabs),
			Tabs:        make([]WorkspaceTabStatus, 0, len(ws.tabs)),
		}
		if ws.Review != nil {
			st.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for i, tab := range ws.tabs {
			ts := tabStatusLocked(ws, tab, i)
			st.RunningCount += ts.RunningCount
			st.PermCount += ts.PermCount
			if ts.HasError {
				st.HasError = true
			}
			st.Tabs = append(st.Tabs, ts)
		}
		out = append(out, st)
	}
	return out
}

// EffectiveUserName returns the configured user display name, defaulting to "human".
func (m *WorkspaceManager) EffectiveUserName() string {
	if m == nil {
		return config.DefaultUserName
	}
	m.mu.RLock()
	name := m.cfg.EffectiveUserName()
	m.mu.RUnlock()
	return name
}

func (m *WorkspaceManager) GlobalStats() GlobalStats {
	m.mu.RLock()
	var g GlobalStats
	g.Workspaces = len(m.workspaces)
	for _, ws := range m.workspaces {
		g.TotalPanes += len(ws.Panes)
		if ws.Review != nil {
			g.PendingReviews += ws.Review.Summary().PendingFiles
		}
		for _, p := range ws.Panes {
			if p.Agent != nil {
				g.ActiveAgents++
				as := p.Agent.summary()
				if as.TurnActive {
					g.RunningAgents++
				}
				g.PendingPermissions += len(as.Permissions)
			}
			if p.Kind == PaneTerminal {
				if ext := p.ExternalAgentStatus(); ext != nil {
					g.ActiveAgents++
					switch ext.State {
					case "running":
						g.RunningAgents++
					case "permission":
						g.PendingPermissions++
					}
				}
				g.Terminals += len(p.Terms)
			}
		}
	}
	inb := m.inbox
	m.mu.RUnlock()
	if inb != nil {
		g.UnreadInbox = inb.UnreadCount("human", 0)
	}
	return g
}

// SwitchWorkspaceByIndex activates 1-based workspace slot.
func (m *WorkspaceManager) SwitchWorkspaceByIndex(slot int) bool {
	m.mu.Lock()
	if slot < 1 || slot > len(m.workspaces) {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = m.workspaces[slot-1].ID
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) SwitchWorkspaceByID(id int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == id {
			m.activeWSID = ws.ID
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

func (m *WorkspaceManager) defaultShellBaseTitleLocked() string {
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	base := filepath.Base(shell)
	if base == "" {
		return "shell"
	}
	return base
}

func (m *WorkspaceManager) applyPaneRenameLocked(p *Pane, trimmed string) {
	if p == nil {
		return
	}
	p.CustomTitle = trimmed
	if p.Kind != PaneTerminal {
		return
	}
	if trimmed == "" {
		fallback := m.defaultShellBaseTitleLocked()
		for _, t := range p.Terms {
			if t == nil {
				continue
			}
			t.VTMu.Lock()
			t.CustomTitle = false
			if t.Session != nil && t.Session.Title != "" && !looksLikeHostCWDTitle(t.Session.Title, t.Session.CWD) {
				t.Title = t.Session.Title
			} else {
				t.Title = fallback
			}
			t.VTMu.Unlock()
		}
		return
	}
	if t := p.ActiveTerminal(); t != nil {
		t.SetTitleState(trimmed, true)
	}
}

func (m *WorkspaceManager) RenamePane(paneID int, title string) bool {
	if m == nil || paneID <= 0 {
		return false
	}
	trimmed := strings.TrimSpace(title)
	m.mu.Lock()
	var found bool
	for _, ws := range m.workspaces {
		p := ws.Panes[paneID]
		if p == nil {
			continue
		}
		m.applyPaneRenameLocked(p, trimmed)
		found = true
		break
	}
	m.mu.Unlock()
	if found {
		m.emitChange()
	}
	return found
}

// PaneCustomTitle returns the user-assigned custom title for paneID, or "".
func (m *WorkspaceManager) PaneCustomTitle(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			if p.CustomTitle != "" {
				return p.CustomTitle
			}
			if p.Kind == PaneTerminal {
				if t := p.ActiveTerminal(); t != nil {
					if title, custom := t.TitleSnapshot(); custom && strings.TrimSpace(title) != "" {
						return strings.TrimSpace(title)
					}
				}
			}
			return ""
		}
	}
	return ""
}

// PaneDisplayTitle returns the current display title of paneID (custom title if set, else auto title).
func (m *WorkspaceManager) PaneDisplayTitle(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			ps, _, _, _ := paneStatusLocked(p, false, false)
			return ps.Title
		}
	}
	return ""
}

func closePaneResources(p *Pane) {
	if p == nil {
		return
	}
	if p.Agent != nil {
		p.Agent.Close()
	}
	for _, t := range p.Terms {
		t.VTMu.Lock()
		sess := t.Session
		t.Session = nil
		t.VTMu.Unlock()
		if sess != nil {
			sess.Close()
		}
	}
}

// SplitActive splits the active pane along axis and creates a new pane of kind.
func (m *WorkspaceManager) SplitActive(axis SplitAxis, kind PaneKind) (*Pane, error) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active workspace")
	}
	p := m.splitPaneLocked(ws, ws.ActivePane(), axis, kind, 0.50)
	m.mu.Unlock()
	m.emitChange()
	return p, nil
}

func (m *WorkspaceManager) splitPaneLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64) *Pane {
	return m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, false, terminalSpawnOpts{})
}

func (m *WorkspaceManager) splitPaneWithOptsLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64, before bool, termOpts terminalSpawnOpts) *Pane {
	if kind == "" {
		kind = PaneTerminal
	}
	if ratio <= 0 {
		ratio = 0.50
	}
	tab := target.tab
	m.ensureVisibleLocked(target)
	tab.ZoomedPaneID = 0
	p := m.newPaneWithOptsLocked(ws, tab, kind, termOpts)
	tab.Layout.SplitLeafAt(target.ID, axis, p.ID, ratio, before)
	if ws.ID == m.activeWSID && tab.ActivePaneID != 0 && tab.ActivePaneID != p.ID {
		m.lastPaneID = tab.ActivePaneID
	}
	tab.ActivePaneID = p.ID
	return p
}

// ClosePane closes a specific pane by ID in any workspace.
func (m *WorkspaceManager) ClosePane(paneID int) error {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if _, ok := ws.Panes[paneID]; ok {
			err := m.closePaneLocked(ws, paneID)
			m.mu.Unlock()
			if err == nil {
				m.emitChange()
			}
			return err
		}
	}
	m.mu.Unlock()
	return fmt.Errorf("pane p%d not found", paneID)
}

// CloseActiveTerminalTab closes the active tab inside a terminal pane; if it was the
// last tab, cascades to closing the pane, its workspace tab, its workspace, or
// invoking the last-pane exit handler when it was the sole remaining pane.
func (m *WorkspaceManager) CloseActiveTerminalTab(paneID int) error {
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cp := cand.Panes[paneID]; cp != nil {
			ws, p = cand, cp
			break
		}
	}
	if ws == nil || p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return fmt.Errorf("terminal pane not found")
	}
	tab := p.ActiveTerminal()
	lastPane, err := m.closeTerminalTabCascadeLocked(ws, p, tab)
	m.mu.Unlock()
	if lastPane && m.emitLastPaneExited() {
		return nil
	}
	if err == nil {
		m.emitChange()
	}
	return err
}

// RestartActiveTerminalTab replaces an exited terminal tab with a fresh shell.
func (m *WorkspaceManager) RestartActiveTerminalTab(paneID int) {
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	for _, cand := range m.workspaces {
		if cp := cand.Panes[paneID]; cp != nil {
			ws, p = cand, cp
			break
		}
	}
	if ws == nil || p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return
	}
	if old := p.ActiveTerminal(); old != nil {
		for i, t := range p.Terms {
			if t == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				if old.Session != nil {
					go old.Session.Close()
				}
				break
			}
		}
	}
	m.spawnTerminalTabLocked(ws, p, "")
	m.mu.Unlock()
	m.emitChange()
}

func (m *WorkspaceManager) workspaceIndexLocked(ws *Workspace) int {
	for i, cand := range m.workspaces {
		if cand == ws {
			return i
		}
	}
	return -1
}

func (m *WorkspaceManager) closeTerminalTabLocked(ws *Workspace, p *Pane, target *TerminalTab) error {
	_, err := m.closeTerminalTabCascadeLocked(ws, p, target)
	return err
}

func (m *WorkspaceManager) closeTerminalTabCascadeLocked(ws *Workspace, p *Pane, target *TerminalTab) (bool, error) {
	if ws == nil || p == nil {
		return false, fmt.Errorf("terminal pane not found")
	}
	wsIdx := m.workspaceIndexLocked(ws)
	if wsIdx < 0 {
		return false, nil
	}
	if _, stillExists := ws.Panes[p.ID]; !stillExists {
		return false, nil
	}
	if target != nil {
		targetIdx := -1
		for i, t := range p.Terms {
			if t == target {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			// Stale callback for a terminal tab that was already closed or restarted.
			return false, nil
		}
		if len(p.Terms) > 1 {
			t := p.Terms[targetIdx]
			p.Terms = append(p.Terms[:targetIdx], p.Terms[targetIdx+1:]...)
			if p.ActiveTab >= len(p.Terms) {
				p.ActiveTab = len(p.Terms) - 1
			}
			t.VTMu.Lock()
			sess := t.Session
			t.Session = nil
			t.VTMu.Unlock()
			if sess != nil {
				go sess.Close()
			}
			return false, nil
		}
	}
	if p.tab != nil && (p.tab.hiddenIndex(p.ID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1) {
		return false, m.closePaneLocked(ws, p.ID)
	}
	// If this pane is the only visible pane in its tab but valid hidden panes exist,
	// promote the first valid hidden pane instead of destroying hidden work.
	if p.tab != nil && len(p.tab.Hidden) > 0 {
		tab := p.tab
		var promoted *HiddenPane
		for len(tab.Hidden) > 0 {
			cand := tab.Hidden[0]
			tab.Hidden = tab.Hidden[1:]
			if cand != nil && ws.Panes[cand.PaneID] != nil {
				promoted = cand
				break
			}
		}
		if promoted != nil {
			delete(ws.Panes, p.ID)
			tab.Layout = &LayoutNode{PaneID: promoted.PaneID}
			tab.ActivePaneID = promoted.PaneID
			tab.ZoomedPaneID = 0
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: p.ID, PaneUID: p.UID})
			go closePaneResources(p)
			return false, nil
		}
	}
	// If this pane is the sole pane in a workspace tab and other tabs exist, close the tab.
	if p.tab != nil && len(ws.tabs) > 1 {
		tab := p.tab
		idx := -1
		for i, t := range ws.tabs {
			if t == tab {
				idx = i
				break
			}
		}
		if idx >= 0 {
			delete(ws.Panes, p.ID)
			ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
			if tab == ws.WorkspaceTab {
				ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
			}
			m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: p.ID, PaneUID: p.UID})
			go closePaneResources(p)
			return false, nil
		}
	}
	// Keep the workspace alive if a floating popup is currently open in it so a
	// background terminal exiting cannot kill the active popup or quit the app.
	if ws.Floating != nil {
		return false, fmt.Errorf("cannot close workspace while popup is open")
	}
	// If this pane is the sole pane in the workspace and other workspaces exist, close the workspace.
	if len(m.workspaces) > 1 {
		panes := make([]*Pane, 0, len(ws.Panes))
		for _, wp := range ws.Panes {
			panes = append(panes, wp)
		}
		m.workspaces = append(m.workspaces[:wsIdx], m.workspaces[wsIdx+1:]...)
		if m.activeWSID == ws.ID {
			m.activeWSID = m.workspaces[min(wsIdx, len(m.workspaces)-1)].ID
		}
		for _, wp := range panes {
			if wp != nil {
				var wpTabID int
				if wp.tab != nil {
					wpTabID = wp.tab.ID
				}
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: wpTabID, PaneID: wp.ID, PaneUID: wp.UID})
			}
		}
		m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: ws.ID})
		for _, wp := range panes {
			go closePaneResources(wp)
		}
		return false, nil
	}
	return true, fmt.Errorf("cannot close the only pane in workspace")
}

func (m *WorkspaceManager) closePaneLocked(ws *Workspace, paneID int) error {
	p := ws.Panes[paneID]
	if p == nil {
		return fmt.Errorf("pane p%d not found", paneID)
	}
	tab := p.tab
	if idx := tab.hiddenIndex(paneID); idx >= 0 {
		tab.Hidden = append(tab.Hidden[:idx], tab.Hidden[idx+1:]...)
		delete(ws.Panes, paneID)
		m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
		go closePaneResources(p)
		return nil
	}
	leaves := tab.Layout.LeafIDs()
	if len(leaves) <= 1 {
		// Promote the first valid hidden pane if this tab still has hidden panes.
		if len(tab.Hidden) > 0 {
			var promoted *HiddenPane
			for len(tab.Hidden) > 0 {
				cand := tab.Hidden[0]
				tab.Hidden = tab.Hidden[1:]
				if cand != nil && ws.Panes[cand.PaneID] != nil {
					promoted = cand
					break
				}
			}
			if promoted != nil {
				delete(ws.Panes, paneID)
				tab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				tab.ActivePaneID = promoted.PaneID
				tab.ZoomedPaneID = 0
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
				go closePaneResources(p)
				return nil
			}
		}
		// If this pane is the sole pane in its tab and other tabs exist, close the tab.
		if len(ws.tabs) > 1 {
			idx := -1
			for i, t := range ws.tabs {
				if t == tab {
					idx = i
					break
				}
			}
			if idx >= 0 {
				delete(ws.Panes, paneID)
				ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
				if tab == ws.WorkspaceTab {
					ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
				}
				m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
				go closePaneResources(p)
				return nil
			}
		}
		return fmt.Errorf("cannot close the only pane in workspace")
	}
	newRoot, ok := RemoveLeaf(tab.Layout, paneID)
	if !ok || newRoot == nil {
		return fmt.Errorf("pane p%d not found", paneID)
	}
	delete(ws.Panes, paneID)
	tab.Layout = newRoot
	if tab.ZoomedPaneID == paneID || (tab.ZoomedPaneID > 0 && tab.Layout.FindLeaf(tab.ZoomedPaneID) == nil) {
		tab.ZoomedPaneID = 0
	}
	if tab.ActivePaneID == paneID {
		tab.ActivePaneID = tab.Layout.LeafIDs()[0]
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID, PaneUID: p.UID})
	go closePaneResources(p)
	return nil
}

func (m *WorkspaceManager) ToggleZoom() bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return false
	}
	if ws.ZoomedPaneID == ws.ActivePaneID {
		ws.ZoomedPaneID = 0
	} else {
		ws.ZoomedPaneID = ws.ActivePaneID
	}
	zoomed := ws.ZoomedPaneID != 0
	m.mu.Unlock()
	m.emitChange()
	return zoomed
}

func (m *WorkspaceManager) FocusPane(paneID int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

func (m *WorkspaceManager) focusPaneLocked(ws *Workspace, p *Pane) {
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.ActivePaneID != 0 && aws.ActivePaneID != p.ID {
		m.lastPaneID = aws.ActivePaneID
	}
	m.ensureVisibleLocked(p)
	m.activeWSID = ws.ID
	ws.WorkspaceTab = p.tab
	ws.ActivePaneID = p.ID
	if ws.ZoomedPaneID != p.ID {
		ws.ZoomedPaneID = 0
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
}

// AddTerminalTab adds a new shell tab to the active (or first) terminal pane.
func (m *WorkspaceManager) AddTerminalTab() *TerminalTab {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != PaneTerminal {
		p = ws.FindPaneByKind(PaneTerminal)
	}
	if p == nil {
		if idx := ws.hiddenIndexByKind(PaneTerminal); idx >= 0 {
			p = ws.Panes[ws.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		m.mu.Unlock()
		p = m.FocusKind(PaneTerminal)
		if p == nil {
			return nil
		}
		return p.ActiveTerminal()
	}
	tab := m.spawnTerminalTabLocked(ws, p, "")
	ws.ActivePaneID = p.ID
	m.mu.Unlock()
	m.emitChange()
	return tab
}

// JumpToPendingPermission focuses the first workspace & pane (Agent or Terminal
// with an external agent hook) that has a pending permission request.
func (m *WorkspaceManager) JumpToPendingPermission() (*Workspace, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					snap := p.Agent.summary()
					if len(snap.Permissions) > 0 {
						m.focusPaneLocked(ws, p)
						tab.ZoomedPaneID = 0
						m.mu.Unlock()
						m.emitChange()
						return ws, p, snap.Permissions[0]
					}
				}
				if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
					title := ext.Message
					if title == "" {
						title = ext.Agent + " waiting for approval"
					}
					perm := &PendingPermission{
						ID:        fmt.Sprintf("ext-perm-%d", p.ID),
						AgentName: ext.Agent,
						ToolName:  ext.Tool,
						Title:     title,
						CreatedAt: ext.UpdatedAt,
					}
					m.focusPaneLocked(ws, p)
					tab.ZoomedPaneID = 0
					m.mu.Unlock()
					m.emitChange()
					return ws, p, perm
				}
			}
		}
	}
	m.mu.Unlock()
	return nil, nil, nil
}

// SetActiveTerminalTab switches the active sub-tab within terminal paneID
// under WorkspaceManager's lock and nudges background drain for newly hidden tabs.
func (m *WorkspaceManager) SetActiveTerminalTab(paneID, idx int) bool {
	m.mu.Lock()
	changed := false
	for _, ws := range m.workspaces {
		p := ws.Panes[paneID]
		if p == nil && ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
			p = ws.Floating.Pane
		}
		if p != nil && p.Kind == PaneTerminal && idx >= 0 && idx < len(p.Terms) {
			if p.ActiveTab != idx {
				p.ActiveTab = idx
				changed = true
			}
			break
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
	return changed
}
