package core

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"time"

	"dodo/internal/core/events"
)

// PendingPermission describes a pending external CLI agent permission prompt
// surfaced via `dodo hook` on a workbench terminal pane.
type PendingPermission struct {
	ID        string
	AgentName string
	ToolName  string
	Title     string
	CreatedAt time.Time
}

func (s *LayoutCommandService) resolveWorkspaceTabLocked(wsID, tabID int) (*Workspace, *WorkspaceTab) {
	m := s.m
	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	}
	if ws == nil {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return nil, nil
	}
	var tab *WorkspaceTab
	if tabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == tabID {
				tab = t
				break
			}
		}
	}
	if tab == nil {
		tab = ws.WorkspaceTab
	}
	if tab == nil && len(ws.tabs) > 0 {
		tab = ws.tabs[0]
	}
	return ws, tab
}

func activePaneInTab(ws *Workspace, tab *WorkspaceTab) *Pane {
	if ws == nil || tab == nil {
		return nil
	}
	if p := ws.Panes[tab.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range tab.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			tab.ActivePaneID = id
			return p
		}
	}
	return nil
}

func findPaneByKindInTab(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
	if ws == nil || tab == nil {
		return nil
	}
	for _, id := range tab.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

func (s *LayoutCommandService) openKindInTabLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind, compact ...bool) *Pane {
	m := s.m
	tab.ZoomedPaneID = 0
	p := findPaneByKindInTab(ws, tab, kind)
	if p == nil {
		if idx := tab.hiddenIndexByKind(kind); idx >= 0 {
			p = ws.Panes[tab.Hidden[idx].PaneID]
			s.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		target, axis, ratio := s.companionSlotLocked(tab)
		if len(compact) > 0 && compact[0] && tab.Layout.IsLeaf() {
			axis = SplitVertical
		}
		p = m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{interactive: m.termDrain.UIAttached()})
		tab.Layout.SplitLeafAt(target, axis, p.ID, ratio, false)
	} else if kind == PaneDiff {
		go func() {
			_ = ws.Review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}
	tab.ActivePaneID = p.ID
	return p
}

// FocusPaneInTab focuses paneID inside its owning tab (restoring if hidden)
// WITHOUT changing global m.activeWSID or ws.WorkspaceTab.
func (s *LayoutCommandService) FocusPaneInTab(paneID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			s.ensureVisibleLocked(p)
			p.tab.ActivePaneID = p.ID
			if p.tab.ZoomedPaneID != p.ID {
				p.tab.ZoomedPaneID = 0
			}
			m.publishEvent(events.Event{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

// RestorePaneInTab brings a hidden pane back into its tab and focuses it
// without mutating global m.activeWSID or ws.WorkspaceTab.
func (s *LayoutCommandService) RestorePaneInTab(paneID int) bool {
	return s.FocusPaneInTab(paneID)
}

// FocusPaneByIDIn focuses paneID and returns its owning workspace, tab ID, and pane.
// When mutateGlobal is false (independent multi-client mode), global m.activeWSID and
// ws.WorkspaceTab are left untouched so other attached clients are not disturbed.
// Apply zoom under the same lock as focus so synced input never sees an
// intermediate unzoomed tab when returning from a notification.
func (s *LayoutCommandService) FocusPaneByIDIn(paneID int, mutateGlobal, zoom bool) (*Workspace, int, *Pane) {
	if s == nil || s.m == nil || paneID <= 0 {
		return nil, 0, nil
	}
	m := s.m
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			tabID := 0
			if p.tab != nil {
				tabID = p.tab.ID
			}
			if mutateGlobal {
				m.focusPaneLocked(ws, p)
			} else if p.tab != nil {
				s.ensureVisibleLocked(p)
				p.tab.ActivePaneID = p.ID
				m.publishEvent(events.Event{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
			}
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
				if zoom {
					p.tab.ZoomedPaneID = p.ID
				}
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, tabID, p
		}
	}
	m.mu.Unlock()
	return nil, 0, nil
}

// JumpToPendingPermissionIn locates the first pane with a pending permission request,
// focuses it inside its tab, and returns (ws, tabID, pane, perm). When mutateGlobal is
// false, global m.activeWSID and ws.WorkspaceTab are left untouched.
func (m *WorkspaceManager) JumpToPendingPermissionIn(mutateGlobal bool) (*Workspace, int, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				var perm *PendingPermission
				if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
					title := ext.Message
					if title == "" {
						title = ext.Agent + " waiting for approval"
					}
					perm = &PendingPermission{
						ID:        fmt.Sprintf("ext-perm-%d", p.ID),
						AgentName: ext.Agent,
						ToolName:  ext.Tool,
						Title:     title,
						CreatedAt: ext.UpdatedAt,
					}
				}
				if perm == nil {
					continue
				}
				if mutateGlobal {
					m.focusPaneLocked(ws, p)
				} else {
					m.Layouts().ensureVisibleLocked(p)
					tab.ActivePaneID = p.ID
				}
				tab.ZoomedPaneID = 0
				m.mu.Unlock()
				m.emitChange()
				return ws, tab.ID, p, perm
			}
		}
	}
	m.mu.Unlock()
	return nil, 0, nil, nil
}

// PaneStateFor reports whether kind is visible, hidden, or absent in (wsID, tabID).
func (q *WorkspaceQueryService) PaneStateFor(wsID, tabID int, kind PaneKind) PaneVisibility {
	if q == nil || q.mgr == nil {
		return PaneAbsent
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, tab := m.Layouts().resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		return PaneAbsent
	}
	if findPaneByKindInTab(ws, tab, kind) != nil {
		return PaneVisible
	}
	if tab.hiddenIndexByKind(kind) >= 0 {
		return PaneHidden
	}
	return PaneAbsent
}

// HiddenPanesFor returns the hidden panes of (wsID, tabID), most recent last.
func (q *WorkspaceQueryService) HiddenPanesFor(wsID, tabID int) []HiddenPane {
	if q == nil || q.mgr == nil {
		return nil
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, tab := m.Layouts().resolveWorkspaceTabLocked(wsID, tabID)
	if tab == nil {
		return nil
	}
	out := make([]HiddenPane, 0, len(tab.Hidden))
	for _, h := range tab.Hidden {
		out = append(out, *h)
	}
	return out
}

// TogglePaneIn toggles kind within (wsID, tabID) without mutating global active context.
func (s *LayoutCommandService) TogglePaneIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	if s == nil || s.m == nil {
		return nil
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	if p := findPaneByKindInTab(ws, tab, kind); p != nil && tab.ActivePaneID == p.ID && len(tab.Layout.LeafIDs()) > 1 {
		_ = s.hidePaneLocked(p)
		active := activePaneInTab(ws, tab)
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := s.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// TogglePaneVisibilityIn toggles kind visibility within (wsID, tabID).
func (s *LayoutCommandService) TogglePaneVisibilityIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	if s == nil || s.m == nil {
		return nil
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	if p := findPaneByKindInTab(ws, tab, kind); p != nil && len(tab.Layout.LeafIDs()) > 1 {
		_ = s.hidePaneLocked(p)
		active := activePaneInTab(ws, tab)
		m.mu.Unlock()
		m.emitChange()
		return active
	}
	p := s.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// FocusKindIn ensures a pane of kind is visible and focused in (wsID, tabID).
func (s *LayoutCommandService) FocusKindIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	if s == nil || s.m == nil {
		return nil
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	p := s.openKindInTabLocked(ws, tab, kind, compact...)
	m.mu.Unlock()
	m.emitChange()
	return p
}

// HideActivePaneIn hides the focused pane of (wsID, tabID).
func (s *LayoutCommandService) HideActivePaneIn(wsID, tabID int) error {
	if s == nil || s.m == nil {
		return errLayoutUnavailable
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	p := ws.Panes[tab.ActivePaneID]
	if p == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane p%d not found", tab.ActivePaneID)
	}
	err := s.hidePaneLocked(p)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// ToggleZoomIn maximizes or restores the active pane in (wsID, tabID).
func (s *LayoutCommandService) ToggleZoomIn(wsID, tabID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return false
	}
	if tab.ZoomedPaneID == tab.ActivePaneID {
		tab.ZoomedPaneID = 0
	} else {
		tab.ZoomedPaneID = tab.ActivePaneID
	}
	zoomed := tab.ZoomedPaneID != 0
	m.mu.Unlock()
	m.emitChange()
	return zoomed
}

// NavigateIn moves pane focus spatially within (wsID, tabID).
func (s *LayoutCommandService) NavigateIn(wsID, tabID int, dir NavDir, canvas Rect) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil || tab.ZoomedPaneID != 0 {
		m.mu.Unlock()
		return false
	}
	// A narrow viewport or Zen may render only one leaf. Navigate the full
	// split tree using this client's geometry, not the last rendered pane rects.
	rects, _ := tab.Layout.Layout(canvas, 0)
	nextID, ok := NavigateRects(rects, tab.ActivePaneID, dir)
	if ok {
		if ws.ID == m.activeWSID && tab == ws.WorkspaceTab && tab.ActivePaneID != 0 && tab.ActivePaneID != nextID {
			m.lastPaneID = tab.ActivePaneID
		}
		tab.ActivePaneID = nextID
		m.publishEvent(events.Event{Type: "pane.focused", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: nextID})
	}
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

// ResizeActiveIn adjusts the focused pane's split ratio in (wsID, tabID).
func (s *LayoutCommandService) ResizeActiveIn(wsID, tabID int, dir NavDir, delta float64) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return false
	}
	ok := ResizePane(tab.Layout, tab.ActivePaneID, dir, delta)
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

// SetDividerRatio updates a live split LayoutNode's ratio under WorkspaceManager's
// lock, rejecting NaN/Inf, leaf nodes, and detached nodes before notifying listeners.
func (s *LayoutCommandService) SetDividerRatio(node *LayoutNode, ratio float64) bool {
	if s == nil || s.m == nil || node == nil || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return false
	}
	m := s.m
	ratio = clampRatio(ratio)
	m.mu.Lock()
	if node.IsLeaf() {
		m.mu.Unlock()
		return false
	}
	attached := false
	for _, ws := range m.workspaces {
		if ws == nil {
			continue
		}
		if ws.WorkspaceTab != nil && ws.Layout.ContainsNode(node) {
			attached = true
			break
		}
		for _, tab := range ws.tabs {
			if tab != nil && tab.Layout.ContainsNode(node) {
				attached = true
				break
			}
		}
		if attached {
			break
		}
	}
	if !attached || node.Ratio == ratio {
		m.mu.Unlock()
		return false
	}
	node.Ratio = ratio
	m.mu.Unlock()
	m.emitChange()
	return true
}

// SplitActiveIn splits the active pane of (wsID, tabID) along axis with kind.
func (s *LayoutCommandService) SplitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind) (*Pane, error) {
	if s == nil || s.m == nil {
		return nil, errLayoutUnavailable
	}
	return s.splitActiveIn(wsID, tabID, axis, kind, terminalSpawnOpts{})
}

// SplitProgramIn starts a resolved executable directly in a new terminal split.
func (m *WorkspaceManager) SplitProgramIn(wsID, tabID int, axis SplitAxis, path, title string) (*Pane, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("expected absolute program path")
	}
	return m.Layouts().splitActiveIn(wsID, tabID, axis, PaneTerminal, terminalSpawnOpts{program: path, Title: title})
}

func (s *LayoutCommandService) splitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind, opts terminalSpawnOpts) (*Pane, error) {
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active workspace")
	}
	target := activePaneInTab(ws, tab)
	if target == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active pane")
	}
	opts.interactive = m.termDrain.UIAttached()
	p := m.splitPaneWithOptsLocked(ws, target, axis, kind, 0.50, false, opts)
	m.mu.Unlock()
	m.emitChange()
	return p, nil
}

// AddTerminalTabIn adds a new shell sub-tab to the active/first terminal in (wsID, tabID).
func (m *WorkspaceManager) AddTerminalTabIn(wsID, tabID int) *TerminalTab {
	m.mu.Lock()
	ws, tab := m.Layouts().resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.Unlock()
		return nil
	}
	p := activePaneInTab(ws, tab)
	if p == nil || p.Kind != PaneTerminal {
		p = findPaneByKindInTab(ws, tab, PaneTerminal)
	}
	if p == nil {
		if idx := tab.hiddenIndexByKind(PaneTerminal); idx >= 0 {
			p = ws.Panes[tab.Hidden[idx].PaneID]
			m.Layouts().ensureVisibleLocked(p)
		}
	}
	if p == nil {
		p = m.Layouts().openKindInTabLocked(ws, tab, PaneTerminal)
		m.mu.Unlock()
		m.emitChange()
		if p == nil {
			return nil
		}
		return p.ActiveTerminal()
	}
	tt := m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{interactive: m.termDrain.UIAttached()})
	tab.ActivePaneID = p.ID
	m.mu.Unlock()
	m.emitChange()
	return tt
}
