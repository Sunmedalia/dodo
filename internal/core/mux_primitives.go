package core

import "fmt"

// SwapPanes swaps the layout slots of paneAID and paneBID within the same
// workspace (including across different tabs of that workspace).
func (s *LayoutCommandService) SwapPanes(paneAID, paneBID int) error {
	if s == nil || s.m == nil {
		return errLayoutUnavailable
	}
	if paneAID == paneBID || paneAID <= 0 || paneBID <= 0 {
		return nil
	}
	m := s.m
	m.mu.Lock()
	wsA, pA, err := m.Kernel().findPaneByIDRLocked(paneAID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	wsB, pB, err := m.Kernel().findPaneByIDRLocked(paneBID)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if wsA.ID != wsB.ID {
		m.mu.Unlock()
		return fmt.Errorf("cannot swap panes across different workspaces")
	}
	s.ensureVisibleLocked(pA)
	s.ensureVisibleLocked(pB)
	if pA.tab == nil || pB.tab == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane is not attached to a tab")
	}
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		m.mu.Unlock()
		return fmt.Errorf("pane not found in layout")
	}
	leafA.PaneID, leafB.PaneID = leafB.PaneID, leafA.PaneID
	tabA, tabB := pA.tab, pB.tab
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
	m.mu.Unlock()
	m.emitChange()
	return nil
}

// SwapActivePaneCycle swaps the active pane with the next (+1) or previous (-1)
// visible leaf in the active tab's layout order.
func (s *LayoutCommandService) SwapActivePaneCycle(delta int) bool {
	return s.SwapActivePaneCycleIn(0, 0, delta)
}

// BreakPane moves paneID out of its current tab into a brand-new WorkspaceTab
// in the same workspace, keeping its live PTY/Agent/Files resources intact.
func (s *LayoutCommandService) BreakPane(paneID int, tabTitle string) (*WorkspaceTab, error) {
	return s.BreakPaneIn(paneID, tabTitle, true)
}

// JoinPane moves srcPaneID from its current tab into dstPaneID's tab as a new
// BSP split sibling, cleaning up the source tab if it becomes empty.
func (s *LayoutCommandService) JoinPane(srcPaneID, dstPaneID int, axis SplitAxis, ratio float64, before bool) error {
	_, err := s.JoinPaneIn(srcPaneID, dstPaneID, axis, ratio, before, true)
	return err
}
