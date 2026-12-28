package core

import (
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/core/events"
)

// ApplyLayoutPresetIn rearranges visible panes in (wsID, tabID).
func (s *LayoutCommandService) ApplyLayoutPresetIn(wsID, tabID int, preset LayoutPreset) error {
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
	ids := tab.Layout.LeafIDs()
	if len(ids) == 0 {
		m.mu.Unlock()
		return fmt.Errorf("no visible panes")
	}
	next, err := BuildPresetLayout(ids, preset)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	tab.Layout = next
	if preset == PresetSingle {
		tab.ZoomedPaneID = tab.ActivePaneID
	} else {
		tab.ZoomedPaneID = 0
	}
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// BalanceLayoutIn equalizes split ratios across (wsID, tabID)'s BSP tree.
func (s *LayoutCommandService) BalanceLayoutIn(wsID, tabID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.Lock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil || tab.Layout == nil {
		m.mu.Unlock()
		return false
	}
	tab.Layout.BalanceRatios()
	tab.ZoomedPaneID = 0
	m.mu.Unlock()
	m.emitChange()
	return true
}

// SwapActivePaneCycleIn swaps the active pane of (wsID, tabID) with its neighbor.
func (s *LayoutCommandService) SwapActivePaneCycleIn(wsID, tabID int, delta int) bool {
	if s == nil || s.m == nil {
		return false
	}
	m := s.m
	m.mu.RLock()
	ws, tab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil || tab == nil {
		m.mu.RUnlock()
		return false
	}
	ids := tab.Layout.LeafIDs()
	if len(ids) < 2 {
		m.mu.RUnlock()
		return false
	}
	idx := 0
	for i, id := range ids {
		if id == tab.ActivePaneID {
			idx = i
			break
		}
	}
	otherIdx := ((idx+delta)%len(ids) + len(ids)) % len(ids)
	aID, bID := ids[idx], ids[otherIdx]
	m.mu.RUnlock()
	return s.SwapPanes(aID, bID) == nil
}

// ToggleSyncInputIn toggles synchronized terminal input broadcasting on (wsID, tabID).
func (s *LayoutCommandService) ToggleSyncInputIn(wsID, tabID int) bool {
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
	tab.SyncInput = !tab.SyncInput
	on := tab.SyncInput
	m.mu.Unlock()
	m.emitChange()
	return on
}

// RenameWorkspaceTabIn sets (wsID, tabID)'s custom title.
func (m *WorkspaceManager) RenameWorkspaceTabIn(wsID, tabID int, title string) {
	m.mu.Lock()
	ws, tab := m.Layouts().resolveWorkspaceTabLocked(wsID, tabID)
	if ws != nil && tab != nil {
		tab.Title = strings.TrimSpace(title)
	}
	m.mu.Unlock()
	if ws != nil && tab != nil {
		m.emitChange()
	}
}

// NewWorkspaceTabIn opens a new tab of kind in wsID. When activateGlobal is
// false (independent multi-client mode), ws.WorkspaceTab is left unchanged so
// other clients viewing wsID are not disrupted.
func (m *WorkspaceManager) NewWorkspaceTabIn(wsID int, kind PaneKind, activateGlobal bool) (*Pane, int) {
	return m.Layouts().newTabIn(wsID, kind, activateGlobal, terminalSpawnOpts{})
}

// NewProgramTabIn starts a resolved executable directly, without injecting
// keystrokes into a shell or interpreting the path as shell source.
func (m *WorkspaceManager) NewProgramTabIn(wsID int, path, title string, activateGlobal bool) (*Pane, int) {
	if !filepath.IsAbs(path) {
		return nil, 0
	}
	return m.Layouts().newTabIn(wsID, PaneTerminal, activateGlobal, terminalSpawnOpts{program: path, Title: title})
}

func (s *LayoutCommandService) newTabIn(wsID int, kind PaneKind, activateGlobal bool, opts terminalSpawnOpts) (*Pane, int) {
	if s == nil || s.m == nil {
		return nil, 0
	}
	if kind == "" {
		kind = PaneTerminal
	}
	m := s.m
	m.mu.Lock()
	ws, _ := s.resolveWorkspaceTabLocked(wsID, 0)
	if ws == nil {
		m.mu.Unlock()
		return nil, 0
	}
	tab := &WorkspaceTab{ID: ws.nextTabID}
	ws.nextTabID++
	opts.interactive = m.termDrain.UIAttached()
	p := m.newPaneWithOptsLocked(ws, tab, kind, opts)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	if activateGlobal {
		ws.WorkspaceTab = tab
	}
	newTabID := tab.ID
	m.mu.Unlock()
	m.emitChange()
	return p, newTabID
}

// BreakPaneIn moves paneID into a new tab of its workspace; when activateGlobal
// is false, global m.activeWSID and ws.WorkspaceTab are left untouched.
func (s *LayoutCommandService) BreakPaneIn(paneID int, tabTitle string, activateGlobal bool) (*WorkspaceTab, error) {
	if s == nil || s.m == nil {
		return nil, errLayoutUnavailable
	}
	m := s.m
	m.mu.Lock()
	ws, p, err := m.Kernel().findPaneByIDRLocked(paneID)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	srcTab := p.tab
	if srcTab == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("pane p%d is not attached to a tab", paneID)
	}
	if hi := srcTab.hiddenIndex(p.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			m.mu.Unlock()
			return nil, fmt.Errorf("cannot break the sole visible pane of a tab")
		}
		nextLayout, removed := RemoveLeaf(srcTab.Layout, p.ID)
		if !removed || nextLayout == nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("pane p%d not found in layout", paneID)
		}
		srcTab.Layout = nextLayout
		if srcTab.ActivePaneID == p.ID {
			if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
				srcTab.ActivePaneID = rem[0]
			}
		}
		if srcTab.ZoomedPaneID == p.ID {
			srcTab.ZoomedPaneID = 0
		}
	}

	newTab := &WorkspaceTab{
		ID:           ws.nextTabID,
		UID:          NewEntityUID(UIDPrefixTab),
		Title:        strings.TrimSpace(tabTitle),
		Layout:       &LayoutNode{PaneID: p.ID},
		ActivePaneID: p.ID,
	}
	ws.nextTabID++
	p.tab = newTab
	ws.tabs = append(ws.tabs, newTab)
	if activateGlobal {
		ws.WorkspaceTab = newTab
		m.activeWSID = ws.ID
	}
	wsID, newTabID := ws.ID, newTab.ID
	m.mu.Unlock()

	m.publishEvent(events.Event{Type: "tab.created", WorkspaceID: wsID, TabID: newTabID, PaneID: paneID})
	m.emitChange()
	return newTab, nil
}

// JoinPaneIn moves srcPaneID into dstPaneID's tab and returns dstTabID. When
// activateGlobal is false, global m.activeWSID and wsDst.WorkspaceTab are left
// unchanged (unless srcTab became empty and was removed while active globally).
func (s *LayoutCommandService) JoinPaneIn(srcPaneID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	if s == nil || s.m == nil {
		return 0, errLayoutUnavailable
	}
	if srcPaneID == dstPaneID {
		return 0, fmt.Errorf("cannot join a pane with itself")
	}
	m := s.m
	m.mu.Lock()
	wsSrc, pSrc, err := m.Kernel().findPaneByIDRLocked(srcPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	wsDst, pDst, err := m.Kernel().findPaneByIDRLocked(dstPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	if wsSrc.ID != wsDst.ID {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot join panes across different workspaces")
	}
	srcTab := pSrc.tab
	dstTab := pDst.tab
	if srcTab == nil || dstTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("pane is not attached to a tab")
	}
	if srcTab == dstTab && len(srcTab.Layout.LeafIDs()) <= 1 {
		m.mu.Unlock()
		return 0, fmt.Errorf("source and destination are in the same single-pane tab")
	}
	s.ensureVisibleLocked(pDst)

	emptySrcTab := false
	if hi := srcTab.hiddenIndex(pSrc.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			if len(srcTab.Hidden) > 0 {
				promoted := srcTab.Hidden[0]
				srcTab.Hidden = srcTab.Hidden[1:]
				srcTab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				srcTab.ActivePaneID = promoted.PaneID
				srcTab.ZoomedPaneID = 0
			} else {
				emptySrcTab = true
			}
		} else {
			nextLayout, removed := RemoveLeaf(srcTab.Layout, pSrc.ID)
			if !removed || nextLayout == nil {
				m.mu.Unlock()
				return 0, fmt.Errorf("source pane p%d not found in layout", srcPaneID)
			}
			srcTab.Layout = nextLayout
			if srcTab.ActivePaneID == pSrc.ID {
				if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
					srcTab.ActivePaneID = rem[0]
				}
			}
			if srcTab.ZoomedPaneID == pSrc.ID {
				srcTab.ZoomedPaneID = 0
			}
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	if !dstTab.Layout.SplitLeafAt(pDst.ID, axis, pSrc.ID, clampRatio(ratio), before) {
		m.mu.Unlock()
		return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
	}
	pSrc.tab = dstTab
	dstTab.ActivePaneID = pSrc.ID
	dstTab.ZoomedPaneID = 0

	if emptySrcTab && srcTab != dstTab {
		for i, t := range wsSrc.tabs {
			if t == srcTab {
				wsSrc.tabs = append(wsSrc.tabs[:i], wsSrc.tabs[i+1:]...)
				break
			}
		}
		if wsSrc.WorkspaceTab == srcTab {
			wsSrc.WorkspaceTab = dstTab
		}
	}
	if activateGlobal {
		wsDst.WorkspaceTab = dstTab
		m.activeWSID = wsDst.ID
	}
	dstTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return dstTabID, nil
}

// MovePaneToRootSplitIn moves srcPaneID (from the same tab or another tab in
// the same workspace) to wrap the root layout of (dstWSID, dstTabID) along axis.
func (s *LayoutCommandService) MovePaneToRootSplitIn(srcPaneID, dstWSID, dstTabID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	if s == nil || s.m == nil {
		return 0, errLayoutUnavailable
	}
	m := s.m
	m.mu.Lock()
	wsSrc, pSrc, err := m.Kernel().findPaneByIDRLocked(srcPaneID)
	if err != nil {
		m.mu.Unlock()
		return 0, err
	}
	wsDst, dstTab := s.resolveWorkspaceTabLocked(dstWSID, dstTabID)
	if wsDst == nil || dstTab == nil || dstTab.Layout == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("destination tab not found")
	}
	if dstTabID > 0 && dstTab.ID != dstTabID {
		m.mu.Unlock()
		return 0, fmt.Errorf("destination tab t%d not found", dstTabID)
	}
	if wsSrc.ID != wsDst.ID {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot move pane across different workspaces")
	}
	srcTab := pSrc.tab
	if srcTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("pane is not attached to a tab")
	}
	if srcTab == dstTab && srcTab.hiddenIndex(pSrc.ID) < 0 && len(srcTab.Layout.LeafIDs()) < 2 {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot root-split the sole visible pane of a tab")
	}

	emptySrcTab := false
	if hi := srcTab.hiddenIndex(pSrc.ID); hi >= 0 {
		srcTab.Hidden = append(srcTab.Hidden[:hi], srcTab.Hidden[hi+1:]...)
	} else {
		leaves := srcTab.Layout.LeafIDs()
		if len(leaves) <= 1 {
			if len(srcTab.Hidden) > 0 {
				promoted := srcTab.Hidden[0]
				srcTab.Hidden = srcTab.Hidden[1:]
				srcTab.Layout = &LayoutNode{PaneID: promoted.PaneID}
				srcTab.ActivePaneID = promoted.PaneID
				srcTab.ZoomedPaneID = 0
			} else {
				emptySrcTab = true
			}
		} else {
			nextLayout, removed := RemoveLeaf(srcTab.Layout, pSrc.ID)
			if !removed || nextLayout == nil {
				m.mu.Unlock()
				return 0, fmt.Errorf("source pane p%d not found in layout", srcPaneID)
			}
			srcTab.Layout = nextLayout
			if srcTab.ActivePaneID == pSrc.ID {
				if rem := srcTab.Layout.LeafIDs(); len(rem) > 0 {
					srcTab.ActivePaneID = rem[0]
				}
			}
			if srcTab.ZoomedPaneID == pSrc.ID {
				srcTab.ZoomedPaneID = 0
			}
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	dstTab.Layout = WrapRootWithNode(dstTab.Layout, axis, &LayoutNode{PaneID: pSrc.ID}, ratio, before)
	pSrc.tab = dstTab
	dstTab.ActivePaneID = pSrc.ID
	dstTab.ZoomedPaneID = 0

	if emptySrcTab && srcTab != dstTab {
		for i, t := range wsSrc.tabs {
			if t == srcTab {
				wsSrc.tabs = append(wsSrc.tabs[:i], wsSrc.tabs[i+1:]...)
				break
			}
		}
		if wsSrc.WorkspaceTab == srcTab {
			wsSrc.WorkspaceTab = dstTab
		}
	}
	if activateGlobal {
		wsDst.WorkspaceTab = dstTab
		m.activeWSID = wsDst.ID
	}
	resTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return resTabID, nil
}

// MergeTabIntoPaneIn merges all panes and layout structure of srcTabID into
// dstTabID within wsID, splitting dstPaneID (or wrapping dstTab's root when
// dstPaneID == 0), then removes srcTabID from the workspace.
func (s *LayoutCommandService) MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	if s == nil || s.m == nil {
		return 0, errLayoutUnavailable
	}
	m := s.m
	if srcTabID <= 0 || dstTabID <= 0 {
		return 0, fmt.Errorf("source and destination tabs are required")
	}
	if srcTabID == dstTabID {
		return 0, fmt.Errorf("cannot merge a tab into itself")
	}
	m.mu.Lock()
	var ws *Workspace
	for _, cand := range m.workspaces {
		if cand.ID == wsID {
			ws = cand
			break
		}
	}
	if ws == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("workspace %d not found", wsID)
	}
	var srcTab, dstTab *WorkspaceTab
	for _, t := range ws.tabs {
		if t.ID == srcTabID {
			srcTab = t
		}
		if t.ID == dstTabID {
			dstTab = t
		}
	}
	if srcTab == nil || dstTab == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("source or destination tab not found")
	}
	if srcTab.Layout == nil || dstTab.Layout == nil {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot merge empty tab layout")
	}
	srcLeaves := srcTab.Layout.LeafIDs()
	if len(srcLeaves) == 0 {
		m.mu.Unlock()
		return 0, fmt.Errorf("source tab has no visible panes")
	}

	if dstPaneID > 0 {
		pDst := ws.Panes[dstPaneID]
		if pDst == nil || pDst.tab != dstTab {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in destination tab", dstPaneID)
		}
		s.ensureVisibleLocked(pDst)
		if dstTab.Layout.FindLeaf(dstPaneID) == nil {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
		}
	}

	if ratio <= 0 {
		ratio = 0.50
	}
	if dstPaneID > 0 {
		if !dstTab.Layout.SplitLeafWithNode(dstPaneID, axis, srcTab.Layout, clampRatio(ratio), before) {
			m.mu.Unlock()
			return 0, fmt.Errorf("target pane p%d not found in layout", dstPaneID)
		}
	} else {
		dstTab.Layout = WrapRootWithNode(dstTab.Layout, axis, srcTab.Layout, clampRatio(ratio), before)
	}

	for _, id := range srcLeaves {
		if p := ws.Panes[id]; p != nil {
			p.tab = dstTab
		}
	}
	for _, h := range srcTab.Hidden {
		if p := ws.Panes[h.PaneID]; p != nil {
			p.tab = dstTab
		}
		if dstTab.hiddenIndex(h.PaneID) < 0 {
			dstTab.Hidden = append(dstTab.Hidden, h)
		}
	}

	focusID := srcLeaves[0]
	if srcTab.ActivePaneID > 0 && dstTab.Layout.FindLeaf(srcTab.ActivePaneID) != nil {
		focusID = srcTab.ActivePaneID
	}
	dstTab.ActivePaneID = focusID
	dstTab.ZoomedPaneID = 0

	for i, t := range ws.tabs {
		if t == srcTab {
			ws.tabs = append(ws.tabs[:i], ws.tabs[i+1:]...)
			break
		}
	}
	if ws.WorkspaceTab == srcTab || activateGlobal {
		ws.WorkspaceTab = dstTab
	}
	if activateGlobal {
		m.activeWSID = ws.ID
	}
	resTabID := dstTab.ID
	m.mu.Unlock()

	m.emitChange()
	return resTabID, nil
}

// FocusOrOpenTabWithKindIn focuses an existing pane of kind in wsID (starting
// at tabID) or opens a new tab, returning (pane, targetTabID, prevTabID, openedNew).
func (m *WorkspaceManager) FocusOrOpenTabWithKindIn(wsID, tabID int, kind PaneKind, activateGlobal bool) (pane *Pane, targetTabID int, prevTabID int, openedNewTab bool) {
	return m.Layouts().focusOrOpenTab(wsID, tabID, kind, "", activateGlobal)
}

// FocusOrOpenGroupIn reuses only a tab bound to the requested group.
// An empty group ID (Alt+G) still prefers the current group.
func (m *WorkspaceManager) FocusOrOpenGroupIn(wsID, tabID int, groupID string, activateGlobal bool) (*Pane, int, int, bool) {
	return m.Layouts().focusOrOpenTab(wsID, tabID, PaneGroup, groupID, activateGlobal)
}

func (s *LayoutCommandService) focusOrOpenTab(wsID, tabID int, kind PaneKind, groupID string, activateGlobal bool) (*Pane, int, int, bool) {
	if s == nil || s.m == nil {
		return nil, 0, 0, false
	}
	if kind == "" {
		kind = PaneTerminal
	}
	m := s.m
	m.mu.Lock()
	ws, curTab := s.resolveWorkspaceTabLocked(wsID, tabID)
	if ws == nil {
		m.mu.Unlock()
		return nil, 0, 0, false
	}
	curTabID := 0
	if curTab != nil {
		curTabID = curTab.ID
	}

	findInTab := func(tab *WorkspaceTab) *Pane {
		if tab == nil {
			return nil
		}
		for _, id := range tab.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind && (groupID == "" || p.GroupID == groupID) {
				return p
			}
		}
		for _, h := range tab.Hidden {
			if h == nil {
				continue
			}
			if p := ws.Panes[h.PaneID]; p != nil && p.Kind == kind && (groupID == "" || p.GroupID == groupID) {
				s.ensureVisibleLocked(p)
				return p
			}
		}
		return nil
	}

	if p := findInTab(curTab); p != nil {
		if curTab.ZoomedPaneID != 0 && curTab.ZoomedPaneID != p.ID {
			curTab.ZoomedPaneID = 0
		}
		curTab.ActivePaneID = p.ID
		m.mu.Unlock()
		m.emitChange()
		return p, curTabID, 0, false
	}

	for _, tab := range ws.tabs {
		if tab == curTab {
			continue
		}
		if p := findInTab(tab); p != nil {
			if activateGlobal {
				ws.WorkspaceTab = tab
			}
			if tab.ZoomedPaneID != 0 && tab.ZoomedPaneID != p.ID {
				tab.ZoomedPaneID = 0
			}
			tab.ActivePaneID = p.ID
			tid := tab.ID
			m.mu.Unlock()
			m.emitChange()
			return p, tid, curTabID, false
		}
	}

	newTab := &WorkspaceTab{ID: ws.nextTabID}
	ws.nextTabID++
	p := m.newPaneWithOptsLocked(ws, newTab, kind, terminalSpawnOpts{interactive: m.termDrain.UIAttached()})
	p.GroupID = groupID
	newTab.Layout = &LayoutNode{PaneID: p.ID}
	newTab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, newTab)
	if activateGlobal {
		ws.WorkspaceTab = newTab
	}
	tid := newTab.ID
	m.mu.Unlock()
	m.emitChange()
	return p, tid, curTabID, true
}
