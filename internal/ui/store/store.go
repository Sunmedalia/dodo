package store

import (
	"math"
	"strings"
	"sync/atomic"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
)

const (
	// DefaultSidebarWidth is the default sidebar column width for newly created stores.
	DefaultSidebarWidth = 28
	// MinSidebarWidth is the lower clamp bound for client-local sidebar width.
	MinSidebarWidth = 18
	// MaxSidebarWidth is the upper clamp bound for client-local sidebar width.
	MaxSidebarWidth = 52
)

// ClientStore holds canonical backend snapshots and client-isolated local view state.
// It is designed as pure single-owner state owned exclusively by the MVU UI loop,
// requiring zero mutexes for reads or writes.
type ClientStore struct {
	// Canonical backend state.
	Snapshot         appport.WorkspaceSnapshot
	HasSnapshot      bool
	ConnState        ConnState
	DaemonID         string
	LastEventSeq     uint64
	ResyncCount      int
	ReconnectAttempt int
	NextRetryIn      time.Duration
	LastError        error

	// Client-isolated local view state (independent across multiple attached clients).
	FocusedWorkspaceID int
	FocusedTabID       int
	FocusedPaneUID     string
	LastFocusedPaneUID string
	SidebarOpen        bool
	SidebarWidth       int
	LocalZoomPaneUID   string
	LocalZoomExplicit  bool

	// Internal sequence tracking and O(1) lookup indices rebuilt on snapshot apply.
	lastRefreshSeq uint64
	nextRefreshSeq atomic.Uint64
	wsIndexByID    map[int]int
	paneIndexByUID map[string]int
	paneIndexByID  map[int]int
}

// NewClientStore constructs a ClientStore initialized with default UI presentation settings.
func NewClientStore() *ClientStore {
	return &ClientStore{
		ConnState:    ConnDisconnected,
		SidebarOpen:  true,
		SidebarWidth: DefaultSidebarWidth,
	}
}

// LastRefreshSeq returns the highest sequenced snapshot applied to the store.
func (s *ClientStore) LastRefreshSeq() uint64 {
	if s == nil {
		return 0
	}
	return s.lastRefreshSeq
}

// NextRefreshSeq allocates the next strictly increasing refresh sequence number
// for passing to RefreshCmd. Safe for concurrent invocation from background resync workers.
func (s *ClientStore) NextRefreshSeq() uint64 {
	if s == nil {
		return 1
	}
	return s.nextRefreshSeq.Add(1)
}

func (s *ClientStore) advanceNextRefreshSeq(minVal uint64) {
	for {
		cur := s.nextRefreshSeq.Load()
		if cur >= minVal {
			return
		}
		if s.nextRefreshSeq.CompareAndSwap(cur, minVal) {
			return
		}
	}
}

// ApplyWorkspaceSnapshotMsg applies a WorkspaceSnapshotMsg to the store.
// When msg.Err != nil, the error is recorded without discarding the existing snapshot.
func (s *ClientStore) ApplyWorkspaceSnapshotMsg(msg WorkspaceSnapshotMsg) bool {
	if s == nil {
		return false
	}
	if msg.Err != nil {
		if msg.Seq == 0 || msg.Seq >= s.lastRefreshSeq {
			s.LastError = msg.Err
		}
		return false
	}
	return s.ApplyWorkspaceSnapshot(msg.Snapshot, msg.Seq)
}

// ApplyWorkspaceSnapshot applies snap to the store and reconciles client-local focus.
// Sequence numbers > 0 are strictly monotonic: any snapshot with 0 < seq <= LastRefreshSeq()
// is rejected as stale and returns false. A seq of 0 denotes an unsequenced or
// stream-triggered resync snapshot and is applied without mutating LastRefreshSeq().
func (s *ClientStore) ApplyWorkspaceSnapshot(snap appport.WorkspaceSnapshot, seq uint64) bool {
	if s == nil {
		return false
	}
	if seq > 0 && seq <= s.lastRefreshSeq {
		return false
	}
	if seq > s.lastRefreshSeq {
		s.lastRefreshSeq = seq
	}
	s.advanceNextRefreshSeq(s.lastRefreshSeq)

	prevFocused := s.FocusedPaneUID
	prevWS := s.FocusedWorkspaceID
	prevTab := s.FocusedTabID

	s.Snapshot = snap
	s.HasSnapshot = true
	s.LastError = nil

	if snap.DaemonID != "" {
		if s.DaemonID != "" && s.DaemonID != snap.DaemonID {
			s.LastEventSeq = 0
		}
		s.DaemonID = snap.DaemonID
	}
	if s.ConnState == "" || s.ConnState == ConnDisconnected || s.ConnState == ConnConnecting {
		s.ConnState = ConnConnected
	}

	s.rebuildIndices()
	s.reconcileWorkspaceAndTab()

	if s.FocusedWorkspaceID != prevWS || s.FocusedTabID != prevTab {
		s.LocalZoomPaneUID = ""
		s.LocalZoomExplicit = false
	}
	s.reconcileLocalZoom()
	s.reconcileFocusedPane(prevFocused)
	return true
}

// ApplyReconnectState updates connection lifecycle telemetry from a ReconnectStateMsg.
func (s *ClientStore) ApplyReconnectState(msg ReconnectStateMsg) {
	if s == nil {
		return
	}
	if msg.State != "" {
		s.ConnState = msg.State
	}
	s.ReconnectAttempt = msg.Attempt
	s.NextRetryIn = msg.NextRetryIn
	if msg.Err != nil {
		s.LastError = msg.Err
	} else if msg.State == ConnConnected {
		s.LastError = nil
	}
}

// ApplyEvent updates event cursor telemetry (DaemonID, LastEventSeq, ResyncCount)
// and reports whether a full workspace snapshot refresh is recommended for ev.
func (s *ClientStore) ApplyEvent(ev appport.EventEnvelope) bool {
	if s == nil {
		return false
	}
	if ev.DaemonID != "" {
		if s.DaemonID != "" && s.DaemonID != ev.DaemonID {
			s.LastEventSeq = 0
		}
		s.DaemonID = ev.DaemonID
	}
	if ev.NeedsResync() {
		s.ResyncCount++
		if ev.ResyncReason == appport.ResyncReasonDaemonChanged {
			s.LastEventSeq = ev.Seq
		} else if ev.Seq > s.LastEventSeq {
			s.LastEventSeq = ev.Seq
		}
		return true
	}
	if ev.Seq > s.LastEventSeq {
		s.LastEventSeq = ev.Seq
	}
	return NeedsWorkspaceRefresh(ev)
}

// NeedsWorkspaceRefresh reports whether ev represents a structural or resync change
// that requires fetching an updated WorkspaceSnapshot.
func NeedsWorkspaceRefresh(ev appport.EventEnvelope) bool {
	if ev.NeedsResync() {
		return true
	}
	switch {
	case strings.HasPrefix(ev.Type, "workspace."),
		strings.HasPrefix(ev.Type, "tab."),
		strings.HasPrefix(ev.Type, "popup."),
		strings.HasPrefix(ev.Type, "layout."),
		strings.HasPrefix(ev.Type, "agent."),
		strings.HasPrefix(ev.Type, "external_agent."),
		strings.HasPrefix(ev.Type, "review."),
		strings.HasPrefix(ev.Type, "git."),
		strings.HasPrefix(ev.Type, "task."):
		return true
	case ev.Type == "pane.output" || ev.Type == "pane.snapshot" || ev.Type == "pane.progress" || ev.Type == "pane.bell":
		return false
	case strings.HasPrefix(ev.Type, "pane."):
		return true
	default:
		return false
	}
}

// ActiveWorkspace returns a copy of the client's focused workspace, falling back to
// the snapshot's active workspace or first available workspace.
func (s *ClientStore) ActiveWorkspace() *appport.WorkspaceInfo {
	if s == nil || len(s.Snapshot.Workspaces) == 0 {
		return nil
	}
	if ws := s.workspaceByID(s.FocusedWorkspaceID); ws != nil {
		return ws
	}
	if ws := s.workspaceByID(s.Snapshot.ActiveWorkspaceID); ws != nil {
		return ws
	}
	for i := range s.Snapshot.Workspaces {
		if s.Snapshot.Workspaces[i].Active {
			cp := s.Snapshot.Workspaces[i]
			return &cp
		}
	}
	cp := s.Snapshot.Workspaces[0]
	return &cp
}

// ActiveTab returns a copy of the client's focused tab inside the active workspace.
func (s *ClientStore) ActiveTab() *appport.TabInfo {
	ws := s.ActiveWorkspace()
	if ws == nil || len(ws.Tabs) == 0 {
		return nil
	}
	if s.FocusedTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == s.FocusedTabID {
				cp := ws.Tabs[i]
				return &cp
			}
		}
	}
	if ws.ActiveTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == ws.ActiveTabID {
				cp := ws.Tabs[i]
				return &cp
			}
		}
	}
	for i := range ws.Tabs {
		if ws.Tabs[i].Active {
			cp := ws.Tabs[i]
			return &cp
		}
	}
	cp := ws.Tabs[0]
	return &cp
}

// FocusedPane returns a copy of the client's currently focused pane, if present.
func (s *ClientStore) FocusedPane() *appport.PaneInfo {
	if s == nil {
		return nil
	}
	if s.FocusedPaneUID != "" {
		if p := s.PaneByUID(s.FocusedPaneUID); p != nil {
			return p
		}
		if ws := s.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.Visible && ws.Floating.PaneUID == s.FocusedPaneUID {
			p := floatingToPaneInfo(ws, ws.Floating)
			return &p
		}
		return nil
	}
	if tab := s.ActiveTab(); tab != nil && tab.ActivePaneID > 0 {
		if p := s.PaneByID(tab.ActivePaneID); p != nil {
			return p
		}
	}
	if ws := s.ActiveWorkspace(); ws != nil && ws.ActivePaneUID != "" {
		if p := s.PaneByUID(ws.ActivePaneUID); p != nil {
			return p
		}
	}
	if s.Snapshot.ActivePaneUID != "" {
		return s.PaneByUID(s.Snapshot.ActivePaneUID)
	}
	return nil
}

// PaneByUID looks up a pane by its opaque UID.
func (s *ClientStore) PaneByUID(uid string) *appport.PaneInfo {
	if s == nil || uid == "" || len(s.Snapshot.Panes) == 0 {
		return nil
	}
	if idx, ok := s.paneIndexByUID[uid]; ok && idx >= 0 && idx < len(s.Snapshot.Panes) && s.Snapshot.Panes[idx].UID == uid {
		cp := s.Snapshot.Panes[idx]
		return &cp
	}
	for i := range s.Snapshot.Panes {
		if s.Snapshot.Panes[i].UID == uid {
			cp := s.Snapshot.Panes[i]
			return &cp
		}
	}
	return nil
}

// PaneByID looks up a pane by its numeric pane ID.
func (s *ClientStore) PaneByID(id int) *appport.PaneInfo {
	if s == nil || id <= 0 || len(s.Snapshot.Panes) == 0 {
		return nil
	}
	if idx, ok := s.paneIndexByID[id]; ok && idx >= 0 && idx < len(s.Snapshot.Panes) && s.Snapshot.Panes[idx].PaneID == id {
		cp := s.Snapshot.Panes[idx]
		return &cp
	}
	for i := range s.Snapshot.Panes {
		if s.Snapshot.Panes[i].PaneID == id {
			cp := s.Snapshot.Panes[i]
			return &cp
		}
	}
	return nil
}

// ToggleSidebar flips client-local sidebar visibility and returns the new open state.
func (s *ClientStore) ToggleSidebar() bool {
	if s == nil {
		return false
	}
	s.SidebarOpen = !s.SidebarOpen
	return s.SidebarOpen
}

// SetSidebarWidth updates the client-local sidebar width clamped to [18, 52].
func (s *ClientStore) SetSidebarWidth(w int) int {
	if s == nil {
		return DefaultSidebarWidth
	}
	if w < MinSidebarWidth {
		w = MinSidebarWidth
	}
	if w > MaxSidebarWidth {
		w = MaxSidebarWidth
	}
	s.SidebarWidth = w
	return s.SidebarWidth
}

// SetLocalZoom sets or clears the client-local zoom override pane UID and marks
// zoom as explicitly overridden for this client.
func (s *ClientStore) SetLocalZoom(uid string) {
	if s == nil {
		return
	}
	s.LocalZoomPaneUID = strings.TrimSpace(uid)
	s.LocalZoomExplicit = true
}

// ToggleLocalZoom toggles client-local zoom on uid (or the currently focused pane when uid == "")
// and reports whether local zoom is now active.
func (s *ClientStore) ToggleLocalZoom(uid string) bool {
	if s == nil {
		return false
	}
	target := strings.TrimSpace(uid)
	if target == "" {
		target = s.FocusedPaneUID
	}
	s.LocalZoomExplicit = true
	if target == "" {
		s.LocalZoomPaneUID = ""
		return false
	}
	if s.LocalZoomPaneUID == target {
		s.LocalZoomPaneUID = ""
		return false
	}
	s.LocalZoomPaneUID = target
	return true
}

// MoveLocalTab optimistically reorders tabID inside workspaceID to 0-based newIndex
// so tab dragging renders smoothly at 60fps before the final MoveTab RPC persists it.
func (s *ClientStore) MoveLocalTab(wsID, tabID, newIndex int) bool {
	if s == nil || tabID <= 0 {
		return false
	}
	for i := range s.Snapshot.Workspaces {
		ws := &s.Snapshot.Workspaces[i]
		if ws.ID != wsID {
			continue
		}
		oldIdx := -1
		for j, t := range ws.Tabs {
			if t.ID == tabID {
				oldIdx = j
				break
			}
		}
		if oldIdx < 0 || len(ws.Tabs) < 2 {
			return false
		}
		if newIndex < 0 {
			newIndex = 0
		}
		if newIndex >= len(ws.Tabs) {
			newIndex = len(ws.Tabs) - 1
		}
		if newIndex == oldIdx {
			return false
		}
		tab := ws.Tabs[oldIdx]
		tabs := make([]appport.TabInfo, 0, len(ws.Tabs))
		tabs = append(tabs, ws.Tabs[:oldIdx]...)
		tabs = append(tabs, ws.Tabs[oldIdx+1:]...)
		reordered := make([]appport.TabInfo, 0, len(ws.Tabs))
		reordered = append(reordered, tabs[:newIndex]...)
		reordered = append(reordered, tab)
		reordered = append(reordered, tabs[newIndex:]...)
		for k := range reordered {
			reordered[k].Index = k + 1
		}
		ws.Tabs = reordered
		return true
	}
	return false
}

// SetLocalSplitRatio optimistically updates the matching split node ratio in
// the active tab's Snapshot layout tree so releasing a dragged divider never
// snaps back while the SetSplitRatio RPC is in flight.
func (s *ClientStore) SetLocalSplitRatio(leftPaneID, rightPaneID int, ratio float64) bool {
	if s == nil || leftPaneID <= 0 || rightPaneID <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return false
	}
	ratio = layout.ClampRatio(ratio)
	ws := s.ActiveWorkspace()
	tab := s.ActiveTab()
	if ws == nil || tab == nil {
		return false
	}
	for i := range s.Snapshot.Workspaces {
		if s.Snapshot.Workspaces[i].ID != ws.ID {
			continue
		}
		w := &s.Snapshot.Workspaces[i]
		for j := range w.Tabs {
			if w.Tabs[j].ID == tab.ID {
				return updateLayoutNodeRatio(w.Tabs[j].Layout, leftPaneID, rightPaneID, ratio)
			}
		}
	}
	return false
}

func updateLayoutNodeRatio(n *appport.LayoutNodeSpec, leftID, rightID int, ratio float64) bool {
	if n == nil || n.PaneID > 0 {
		return false
	}
	leftHasL := layoutInfoContains(n.Left, leftID)
	rightHasR := layoutInfoContains(n.Right, rightID)
	leftHasR := layoutInfoContains(n.Left, rightID)
	rightHasL := layoutInfoContains(n.Right, leftID)
	if (leftHasL && rightHasR) || (leftHasR && rightHasL) {
		n.Ratio = ratio
		return true
	}
	return updateLayoutNodeRatio(n.Left, leftID, rightID, ratio) ||
		updateLayoutNodeRatio(n.Right, leftID, rightID, ratio)
}

func layoutInfoContains(n *appport.LayoutNodeSpec, paneID int) bool {
	if n == nil {
		return false
	}
	if n.PaneID == paneID {
		return true
	}
	return layoutInfoContains(n.Left, paneID) || layoutInfoContains(n.Right, paneID)
}

// --- Internal helpers ---

func (s *ClientStore) rebuildIndices() {
	if s.wsIndexByID == nil {
		s.wsIndexByID = make(map[int]int, len(s.Snapshot.Workspaces))
	} else {
		clear(s.wsIndexByID)
	}
	for i, ws := range s.Snapshot.Workspaces {
		s.wsIndexByID[ws.ID] = i
	}

	if s.paneIndexByUID == nil {
		s.paneIndexByUID = make(map[string]int, len(s.Snapshot.Panes))
	} else {
		clear(s.paneIndexByUID)
	}
	if s.paneIndexByID == nil {
		s.paneIndexByID = make(map[int]int, len(s.Snapshot.Panes))
	} else {
		clear(s.paneIndexByID)
	}
	for i, p := range s.Snapshot.Panes {
		if p.UID != "" {
			s.paneIndexByUID[p.UID] = i
		}
		if p.PaneID > 0 {
			s.paneIndexByID[p.PaneID] = i
		}
	}
}

func (s *ClientStore) workspaceByID(id int) *appport.WorkspaceInfo {
	if id <= 0 || len(s.Snapshot.Workspaces) == 0 {
		return nil
	}
	if idx, ok := s.wsIndexByID[id]; ok && idx >= 0 && idx < len(s.Snapshot.Workspaces) && s.Snapshot.Workspaces[idx].ID == id {
		cp := s.Snapshot.Workspaces[idx]
		return &cp
	}
	for i := range s.Snapshot.Workspaces {
		if s.Snapshot.Workspaces[i].ID == id {
			cp := s.Snapshot.Workspaces[i]
			return &cp
		}
	}
	return nil
}
