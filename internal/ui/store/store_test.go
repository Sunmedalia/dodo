package store

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
)

func sampleMultiWorkspaceSnapshot() appport.WorkspaceSnapshot {
	return appport.WorkspaceSnapshot{
		DaemonID:          "daemon-1",
		Version:           10,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "p1",
		Workspaces: []appport.WorkspaceInfo{
			{
				ID:            1,
				Ref:           "w1",
				Title:         "alpha",
				Active:        true,
				ActiveTabID:   10,
				ActivePaneID:  1,
				ActivePaneUID: "p1",
				Tabs: []appport.TabInfo{
					{
						ID:           10,
						WorkspaceID:  1,
						Index:        1,
						Title:        "main",
						Active:       true,
						ActivePaneID: 1,
						Layout: &appport.LayoutNodeSpec{
							Axis:  "horizontal",
							Ratio: 0.6,
							Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "p1"},
							Right: &appport.LayoutNodeSpec{
								Axis:  "vertical",
								Ratio: 0.5,
								Left:  &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "p2"},
								Right: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "p3"},
							},
						},
					},
					{
						ID:           11,
						WorkspaceID:  1,
						Index:        2,
						Title:        "logs",
						ActivePaneID: 4,
						Layout:       &appport.LayoutNodeSpec{PaneID: 4, PaneUID: "p4"},
					},
				},
			},
			{
				ID:            2,
				Ref:           "w2",
				Title:         "beta",
				ActiveTabID:   20,
				ActivePaneID:  5,
				ActivePaneUID: "p5",
				Tabs: []appport.TabInfo{
					{
						ID:           20,
						WorkspaceID:  2,
						Index:        1,
						Title:        "beta-main",
						Active:       true,
						ActivePaneID: 5,
						Layout:       &appport.LayoutNodeSpec{PaneID: 5, PaneUID: "p5"},
					},
				},
			},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 10, PaneID: 1, UID: "p1", Kind: "agent", Title: "Agent 1"},
			{WorkspaceID: 1, TabID: 10, PaneID: 2, UID: "p2", Kind: "terminal", Title: "Term 2"},
			{WorkspaceID: 1, TabID: 10, PaneID: 3, UID: "p3", Kind: "terminal", Title: "Term 3"},
			{WorkspaceID: 1, TabID: 10, PaneID: 9, UID: "p_hidden", Kind: "terminal", Title: "Hidden", Collapsed: true},
			{WorkspaceID: 1, TabID: 11, PaneID: 4, UID: "p4", Kind: "terminal", Title: "Logs"},
			{WorkspaceID: 2, TabID: 20, PaneID: 5, UID: "p5", Kind: "agent", Title: "Beta Agent"},
		},
	}
}

func TestClientStoreDefaultsAndSidebar(t *testing.T) {
	s := NewClientStore()
	if !s.SidebarOpen {
		t.Fatalf("expected SidebarOpen=true by default")
	}
	if s.SidebarWidth != DefaultSidebarWidth {
		t.Fatalf("expected SidebarWidth=%d, got %d", DefaultSidebarWidth, s.SidebarWidth)
	}
	if s.ConnState != ConnDisconnected {
		t.Fatalf("expected ConnDisconnected by default, got %q", s.ConnState)
	}

	if open := s.ToggleSidebar(); open || s.SidebarOpen {
		t.Fatalf("expected SidebarOpen=false after first toggle")
	}
	if open := s.ToggleSidebar(); !open || !s.SidebarOpen {
		t.Fatalf("expected SidebarOpen=true after second toggle")
	}

	if w := s.SetSidebarWidth(5); w != MinSidebarWidth || s.SidebarWidth != MinSidebarWidth {
		t.Fatalf("expected width clamped to %d, got %d", MinSidebarWidth, w)
	}
	if w := s.SetSidebarWidth(34); w != 34 || s.SidebarWidth != 34 {
		t.Fatalf("expected width 34, got %d", w)
	}
	if w := s.SetSidebarWidth(99); w != MaxSidebarWidth || s.SidebarWidth != MaxSidebarWidth {
		t.Fatalf("expected width clamped to %d, got %d", MaxSidebarWidth, w)
	}
}

func TestApplyWorkspaceSnapshotStaleSequenceRejection(t *testing.T) {
	s := NewClientStore()
	snap5 := sampleMultiWorkspaceSnapshot()
	snap5.Version = 50
	snap4 := sampleMultiWorkspaceSnapshot()
	snap4.Version = 40
	snap6 := sampleMultiWorkspaceSnapshot()
	snap6.Version = 60
	snapResync := sampleMultiWorkspaceSnapshot()
	snapResync.Version = 61

	if !s.ApplyWorkspaceSnapshot(snap5, 5) {
		t.Fatalf("expected seq 5 snapshot to be applied")
	}
	if s.LastRefreshSeq() != 5 || s.Snapshot.Version != 50 {
		t.Fatalf("unexpected state after seq 5: seq=%d version=%d", s.LastRefreshSeq(), s.Snapshot.Version)
	}

	// Out-of-order older seq must be rejected.
	if s.ApplyWorkspaceSnapshot(snap4, 4) {
		t.Fatalf("expected stale seq 4 snapshot to be rejected")
	}
	if s.Snapshot.Version != 50 || s.LastRefreshSeq() != 5 {
		t.Fatalf("stale snapshot mutated store: seq=%d version=%d", s.LastRefreshSeq(), s.Snapshot.Version)
	}

	// Duplicate seq must also be rejected.
	if s.ApplyWorkspaceSnapshot(snap4, 5) {
		t.Fatalf("expected duplicate seq 5 snapshot to be rejected")
	}

	// Newer seq applies cleanly.
	if !s.ApplyWorkspaceSnapshot(snap6, 6) {
		t.Fatalf("expected seq 6 snapshot to be applied")
	}
	if s.LastRefreshSeq() != 6 || s.Snapshot.Version != 60 {
		t.Fatalf("unexpected state after seq 6: seq=%d version=%d", s.LastRefreshSeq(), s.Snapshot.Version)
	}

	// Unsequenced (seq==0) resync snapshot applies without rolling back LastRefreshSeq.
	if !s.ApplyWorkspaceSnapshot(snapResync, 0) {
		t.Fatalf("expected unsequenced resync snapshot (seq=0) to apply")
	}
	if s.Snapshot.Version != 61 || s.LastRefreshSeq() != 6 {
		t.Fatalf("unexpected state after seq=0 resync: seq=%d version=%d", s.LastRefreshSeq(), s.Snapshot.Version)
	}

	// NextRefreshSeq must strictly advance beyond LastRefreshSeq.
	if next := s.NextRefreshSeq(); next != 7 {
		t.Fatalf("expected NextRefreshSeq=7, got %d", next)
	}
	if next := s.NextRefreshSeq(); next != 8 {
		t.Fatalf("expected NextRefreshSeq=8, got %d", next)
	}

	// Error message must record LastError without discarding snapshot or advancing seq.
	wantErr := errors.New("rpc timeout")
	if s.ApplyWorkspaceSnapshotMsg(WorkspaceSnapshotMsg{Seq: 9, Err: wantErr}) {
		t.Fatalf("expected error WorkspaceSnapshotMsg to return false")
	}
	if !errors.Is(s.LastError, wantErr) || s.Snapshot.Version != 61 || s.LastRefreshSeq() != 6 {
		t.Fatalf("error msg corrupted store: err=%v version=%d seq=%d", s.LastError, s.Snapshot.Version, s.LastRefreshSeq())
	}
}

func TestClientStoreLocalFocusPreservationAcrossRefreshes(t *testing.T) {
	snap := sampleMultiWorkspaceSnapshot()

	clientA := NewClientStore()
	clientB := NewClientStore()
	clientA.ApplyWorkspaceSnapshot(snap, clientA.NextRefreshSeq())
	clientB.ApplyWorkspaceSnapshot(snap, clientB.NextRefreshSeq())

	// Client A focuses pane p2 in workspace 1; Client B focuses workspace 2 / pane p5.
	if !clientA.FocusPane("p2") {
		t.Fatalf("clientA failed to focus p2")
	}
	if clientA.LastFocusedPaneUID != "p1" || clientA.FocusedPaneUID != "p2" {
		t.Fatalf("clientA focus mismatch: cur=%q last=%q", clientA.FocusedPaneUID, clientA.LastFocusedPaneUID)
	}
	if !clientB.FocusWorkspace(2) {
		t.Fatalf("clientB failed to focus workspace 2")
	}
	if clientB.FocusedWorkspaceID != 2 || clientB.FocusedTabID != 20 || clientB.FocusedPaneUID != "p5" {
		t.Fatalf("clientB focus mismatch: ws=%d tab=%d pane=%q", clientB.FocusedWorkspaceID, clientB.FocusedTabID, clientB.FocusedPaneUID)
	}

	// Next server refresh reports server active focus on w1/p1, plus another tab update.
	updated := sampleMultiWorkspaceSnapshot()
	updated.Version = 11
	updated.ActiveWorkspaceID = 1
	updated.ActivePaneUID = "p1"

	clientA.ApplyWorkspaceSnapshot(updated, clientA.NextRefreshSeq())
	clientB.ApplyWorkspaceSnapshot(updated, clientB.NextRefreshSeq())

	if clientA.FocusedWorkspaceID != 1 || clientA.FocusedTabID != 10 || clientA.FocusedPaneUID != "p2" {
		t.Fatalf("clientA lost local focus across refresh: ws=%d tab=%d pane=%q", clientA.FocusedWorkspaceID, clientA.FocusedTabID, clientA.FocusedPaneUID)
	}
	if clientB.FocusedWorkspaceID != 2 || clientB.FocusedTabID != 20 || clientB.FocusedPaneUID != "p5" {
		t.Fatalf("clientB lost local focus across refresh: ws=%d tab=%d pane=%q", clientB.FocusedWorkspaceID, clientB.FocusedTabID, clientB.FocusedPaneUID)
	}
}

func TestClientStoreFallbackOnClosedPaneAndWorkspace(t *testing.T) {
	s := NewClientStore()
	snap := sampleMultiWorkspaceSnapshot()
	s.ApplyWorkspaceSnapshot(snap, s.NextRefreshSeq())

	// Move focus p1 -> p2 so LastFocusedPaneUID="p1", FocusedPaneUID="p2".
	if !s.FocusPane("p2") {
		t.Fatalf("failed to focus p2")
	}

	// Close p2 on server -> must gracefully fall back to valid LastFocusedPaneUID ("p1").
	snapNoP2 := sampleMultiWorkspaceSnapshot()
	snapNoP2.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "p1"},
		Right: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "p3"},
	}
	snapNoP2.Panes = []appport.PaneInfo{
		{WorkspaceID: 1, TabID: 10, PaneID: 1, UID: "p1", Kind: "agent", Title: "Agent 1"},
		{WorkspaceID: 1, TabID: 10, PaneID: 3, UID: "p3", Kind: "terminal", Title: "Term 3"},
		{WorkspaceID: 1, TabID: 11, PaneID: 4, UID: "p4", Kind: "terminal", Title: "Logs"},
		{WorkspaceID: 2, TabID: 20, PaneID: 5, UID: "p5", Kind: "agent", Title: "Beta Agent"},
	}
	s.ApplyWorkspaceSnapshot(snapNoP2, s.NextRefreshSeq())

	if s.FocusedPaneUID != "p1" {
		t.Fatalf("expected fallback to LastFocusedPaneUID p1, got %q", s.FocusedPaneUID)
	}
	if s.LastFocusedPaneUID != "" {
		t.Fatalf("expected closed pane p2 cleared from LastFocusedPaneUID, got %q", s.LastFocusedPaneUID)
	}

	// Close p1 as well -> must fall back to remaining pane p3 in active tab.
	snapOnlyP3 := sampleMultiWorkspaceSnapshot()
	snapOnlyP3.Workspaces[0].Tabs[0].ActivePaneID = 3
	snapOnlyP3.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "p3"}
	snapOnlyP3.Panes = []appport.PaneInfo{
		{WorkspaceID: 1, TabID: 10, PaneID: 3, UID: "p3", Kind: "terminal", Title: "Term 3"},
		{WorkspaceID: 2, TabID: 20, PaneID: 5, UID: "p5", Kind: "agent", Title: "Beta Agent"},
	}
	s.ApplyWorkspaceSnapshot(snapOnlyP3, s.NextRefreshSeq())
	if s.FocusedPaneUID != "p3" {
		t.Fatalf("expected fallback to p3, got %q", s.FocusedPaneUID)
	}

	// Focus workspace 2, then remove workspace 2 -> must fall back to workspace 1 / p3.
	if !s.FocusWorkspace(2) || s.FocusedPaneUID != "p5" {
		t.Fatalf("failed to focus workspace 2")
	}
	snapOnlyWS1 := snapOnlyP3
	snapOnlyWS1.Workspaces = snapOnlyP3.Workspaces[:1]
	snapOnlyWS1.Panes = snapOnlyP3.Panes[:1]
	s.ApplyWorkspaceSnapshot(snapOnlyWS1, s.NextRefreshSeq())
	if s.FocusedWorkspaceID != 1 || s.FocusedTabID != 10 || s.FocusedPaneUID != "p3" {
		t.Fatalf("expected fallback to ws=1 tab=10 pane=p3, got ws=%d tab=%d pane=%q", s.FocusedWorkspaceID, s.FocusedTabID, s.FocusedPaneUID)
	}
}

func TestClientStoreLookupsAndIsolation(t *testing.T) {
	s := NewClientStore()
	s.ApplyWorkspaceSnapshot(sampleMultiWorkspaceSnapshot(), 1)

	ws := s.ActiveWorkspace()
	if ws == nil || ws.ID != 1 {
		t.Fatalf("expected active workspace 1, got %+v", ws)
	}
	tab := s.ActiveTab()
	if tab == nil || tab.ID != 10 {
		t.Fatalf("expected active tab 10, got %+v", tab)
	}
	p := s.FocusedPane()
	if p == nil || p.UID != "p1" {
		t.Fatalf("expected focused pane p1, got %+v", p)
	}
	p2 := s.PaneByUID("p2")
	if p2 == nil || p2.PaneID != 2 {
		t.Fatalf("expected PaneByUID(p2) -> ID 2, got %+v", p2)
	}
	p3 := s.PaneByID(3)
	if p3 == nil || p3.UID != "p3" {
		t.Fatalf("expected PaneByID(3) -> p3, got %+v", p3)
	}
	if s.PaneByUID("missing") != nil || s.PaneByID(999) != nil {
		t.Fatalf("expected nil for missing panes")
	}

	// Mutating returned copies must not mutate canonical store snapshot.
	p2.Title = "mutated"
	if got := s.PaneByUID("p2"); got.Title != "Term 2" {
		t.Fatalf("store snapshot mutated through returned pointer: %q", got.Title)
	}

	// Collapsed pane cannot be focused.
	if s.FocusPane("p_hidden") {
		t.Fatalf("expected collapsed pane focus to fail")
	}
}

func TestLayoutSpecToNodeConversion(t *testing.T) {
	if LayoutSpecToNode(nil) != nil {
		t.Fatalf("expected nil for nil spec")
	}

	spec := &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.6,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "p1"},
		Right: &appport.LayoutNodeSpec{
			Axis:  "vertical",
			Ratio: 0.0, // unset -> defaults to 0.5
			Left:  &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "p2"},
			Right: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "p3"},
		},
	}

	node := LayoutSpecToNode(spec)
	if node == nil || node.IsLeaf() {
		t.Fatalf("expected branch root node, got %+v", node)
	}
	if node.Axis != layout.SplitHorizontal || node.Ratio != 0.6 {
		t.Fatalf("unexpected root axis/ratio: axis=%v ratio=%v", node.Axis, node.Ratio)
	}
	if node.Left == nil || !node.Left.IsLeaf() || node.Left.PaneID != 1 {
		t.Fatalf("unexpected left leaf: %+v", node.Left)
	}
	if node.Right == nil || node.Right.Axis != layout.SplitVertical || node.Right.Ratio != 0.5 {
		t.Fatalf("unexpected right branch: %+v", node.Right)
	}
	if !reflect.DeepEqual(node.LeafIDs(), []int{1, 2, 3}) {
		t.Fatalf("unexpected leaf IDs: %v", node.LeafIDs())
	}

	// Verify layout.LayoutNode.Layout works directly on converted tree.
	rects, dividers := node.Layout(layout.Rect{X: 0, Y: 0, W: 100, H: 40}, 0)
	if len(rects) != 3 || len(dividers) != 2 {
		t.Fatalf("expected 3 rects and 2 dividers, got %d rects and %d dividers", len(rects), len(dividers))
	}
	if rects[1].W != 60 || rects[2].W != 40 || rects[2].H != 20 || rects[3].H != 20 {
		t.Fatalf("unexpected computed rects: %+v", rects)
	}

	// Verify ratio clamping and NaN/Inf safety.
	clamped := LayoutSpecToNode(&appport.LayoutNodeSpec{
		Axis:  "vertical",
		Ratio: 0.02,
		Left:  &appport.LayoutNodeSpec{PaneID: 1},
		Right: &appport.LayoutNodeSpec{
			Axis:  "horizontal",
			Ratio: 0.99,
			Left:  &appport.LayoutNodeSpec{PaneID: 2},
			Right: &appport.LayoutNodeSpec{
				Axis:  "horizontal",
				Ratio: math.NaN(),
				Left:  &appport.LayoutNodeSpec{PaneID: 3},
				Right: &appport.LayoutNodeSpec{PaneID: 4},
			},
		},
	})
	if clamped.Ratio != 0.15 {
		t.Fatalf("expected 0.02 clamped to 0.15, got %v", clamped.Ratio)
	}
	if clamped.Right.Ratio != 0.85 {
		t.Fatalf("expected 0.99 clamped to 0.85, got %v", clamped.Right.Ratio)
	}
	if clamped.Right.Right.Ratio != 0.5 {
		t.Fatalf("expected NaN ratio defaulted to 0.5, got %v", clamped.Right.Right.Ratio)
	}

	// Degenerate single-sided branch collapses to surviving child.
	collapsed := LayoutSpecToNode(&appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Right: &appport.LayoutNodeSpec{PaneID: 7},
	})
	if collapsed == nil || !collapsed.IsLeaf() || collapsed.PaneID != 7 {
		t.Fatalf("expected degenerate branch to collapse to leaf 7, got %+v", collapsed)
	}
}

func TestVisiblePaneUIDsWithBSPZoomAndFloatingPopup(t *testing.T) {
	s := NewClientStore()
	snap := sampleMultiWorkspaceSnapshot()
	snap.Workspaces[0].Floating = &appport.FloatingPaneInfo{
		PaneID:  99,
		PaneUID: "p_popup",
		Kind:    "terminal",
		Title:   "Scratch Popup",
		Visible: false,
		Width:   80,
		Height:  24,
	}
	s.ApplyWorkspaceSnapshot(snap, 1)

	// 1. Unzoomed, popup hidden -> exact BSP pre-order, excluding collapsed & other tabs & hidden popup.
	got := s.VisiblePaneUIDs()
	want := []string{"p1", "p2", "p3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unzoomed visible panes = %v, want %v", got, want)
	}

	// 2. Server zoom on tab (ZoomedPaneID = 2 -> p2) hides sibling tiled panes.
	snapServerZoom := snap
	snapServerZoom.Workspaces = append([]appport.WorkspaceInfo(nil), snap.Workspaces...)
	snapServerZoom.Workspaces[0].Tabs = append([]appport.TabInfo(nil), snap.Workspaces[0].Tabs...)
	snapServerZoom.Workspaces[0].Tabs[0].ZoomedPaneID = 2
	s.ApplyWorkspaceSnapshot(snapServerZoom, 2)
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p2"}) {
		t.Fatalf("server-zoomed visible panes = %v, want [p2]", got)
	}
	if s.EffectiveZoomPaneUID() != "p2" {
		t.Fatalf("expected EffectiveZoomPaneUID=p2, got %q", s.EffectiveZoomPaneUID())
	}

	// 3. Client-local zoom override takes precedence over server zoom.
	s.SetLocalZoom("p3")
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p3"}) {
		t.Fatalf("local-zoomed visible panes = %v, want [p3]", got)
	}

	// 4. Floating popup becomes visible -> BOTH zoomed pane AND floating popup are visible!
	snapPopup := snapServerZoom
	snapPopup.Workspaces = append([]appport.WorkspaceInfo(nil), snapServerZoom.Workspaces...)
	snapPopup.Workspaces[0].Floating = &appport.FloatingPaneInfo{
		PaneID:  99,
		PaneUID: "p_popup",
		Kind:    "terminal",
		Title:   "Scratch Popup",
		Visible: true,
		Width:   90,
		Height:  26,
	}
	s.ApplyWorkspaceSnapshot(snapPopup, 3)
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p3", "p_popup"}) {
		t.Fatalf("zoomed + visible popup = %v, want [p3 p_popup]", got)
	}

	// VisiblePanes synthesizes PaneInfo for visible floating popup not duplicated in Snapshot.Panes.
	visPanes := s.VisiblePanes()
	if len(visPanes) != 2 || visPanes[1].UID != "p_popup" || visPanes[1].Kind != "terminal" || visPanes[1].Width != 90 {
		t.Fatalf("unexpected VisiblePanes with popup: %+v", visPanes)
	}

	// 5. Clear zoom (both local and server) while popup stays visible -> all tiled panes + popup.
	s.SetLocalZoom("")
	snapUnzoomPopup := snapPopup
	snapUnzoomPopup.Workspaces = append([]appport.WorkspaceInfo(nil), snapPopup.Workspaces...)
	snapUnzoomPopup.Workspaces[0].Tabs = append([]appport.TabInfo(nil), snapPopup.Workspaces[0].Tabs...)
	snapUnzoomPopup.Workspaces[0].Tabs[0].ZoomedPaneID = 0
	s.ApplyWorkspaceSnapshot(snapUnzoomPopup, 4)
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p1", "p2", "p3", "p_popup"}) {
		t.Fatalf("unzoomed + visible popup = %v, want [p1 p2 p3 p_popup]", got)
	}

	// 6. Focus floating popup, then close popup -> falls back to previous tiled pane.
	if !s.FocusPane("p_popup") || s.FocusedPaneUID != "p_popup" {
		t.Fatalf("expected to focus visible popup p_popup")
	}
	snapPopupClosed := snapUnzoomPopup
	snapPopupClosed.Workspaces = append([]appport.WorkspaceInfo(nil), snapUnzoomPopup.Workspaces...)
	snapPopupClosed.Workspaces[0].Floating = nil
	s.ApplyWorkspaceSnapshot(snapPopupClosed, 5)
	if s.FocusedPaneUID != "p1" {
		t.Fatalf("expected focus fallback to p1 after popup closed, got %q", s.FocusedPaneUID)
	}

	// 7. Switching to tab 2 updates VisiblePaneUIDs to tab 2's panes.
	if !s.FocusTab(11) {
		t.Fatalf("expected FocusTab(11) to succeed")
	}
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p4"}) {
		t.Fatalf("tab 2 visible panes = %v, want [p4]", got)
	}
}

func TestApplyEventAndReconnectState(t *testing.T) {
	s := NewClientStore()

	s.ApplyReconnectState(ReconnectStateMsg{
		State:       ConnReconnecting,
		Attempt:     2,
		NextRetryIn: 500 * time.Millisecond,
		Err:         errors.New("dial refused"),
	})
	if s.ConnState != ConnReconnecting || s.ReconnectAttempt != 2 || s.NextRetryIn != 500*time.Millisecond || s.LastError == nil {
		t.Fatalf("unexpected reconnect state: %+v", s)
	}

	s.ApplyReconnectState(ReconnectStateMsg{State: ConnConnected})
	if s.ConnState != ConnConnected || s.ReconnectAttempt != 0 || s.LastError != nil {
		t.Fatalf("expected clean connected state, got state=%q attempt=%d err=%v", s.ConnState, s.ReconnectAttempt, s.LastError)
	}

	if s.ApplyEvent(appport.EventEnvelope{DaemonID: "d1", Seq: 5, Type: "pane.output"}) {
		t.Fatalf("pane.output should not require full workspace refresh")
	}
	if s.DaemonID != "d1" || s.LastEventSeq != 5 {
		t.Fatalf("unexpected event cursor: daemon=%q seq=%d", s.DaemonID, s.LastEventSeq)
	}

	if !s.ApplyEvent(appport.EventEnvelope{DaemonID: "d1", Seq: 6, Type: "pane.created"}) {
		t.Fatalf("pane.created should require workspace refresh")
	}

	if !s.ApplyEvent(appport.EventEnvelope{
		DaemonID:       "d2",
		Seq:            1,
		Type:           appport.EventTypeResyncRequired,
		ResyncRequired: true,
		ResyncReason:   appport.ResyncReasonDaemonChanged,
	}) {
		t.Fatalf("resync_required must require workspace refresh")
	}
	if s.DaemonID != "d2" || s.LastEventSeq != 1 || s.ResyncCount != 1 {
		t.Fatalf("unexpected post-resync cursor: daemon=%q seq=%d resyncs=%d", s.DaemonID, s.LastEventSeq, s.ResyncCount)
	}
}

func TestActiveLayoutNodeToggleLocalZoomAndFallbacks(t *testing.T) {
	s := NewClientStore()
	snap := sampleMultiWorkspaceSnapshot()
	// Strip PaneUID from LayoutNodeSpec leaves to verify PaneID->PaneUID resolution.
	snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1},
		Right: &appport.LayoutNodeSpec{PaneID: 2},
	}
	s.ApplyWorkspaceSnapshot(snap, 1)

	node := s.ActiveLayoutNode()
	if node == nil || !reflect.DeepEqual(node.LeafIDs(), []int{1, 2}) {
		t.Fatalf("unexpected ActiveLayoutNode: %+v", node)
	}
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p1", "p2"}) {
		t.Fatalf("PaneID-only layout visible panes = %v, want [p1 p2]", got)
	}

	// ToggleLocalZoom with empty arg targets FocusedPaneUID ("p1") and toggles off cleanly.
	if !s.ToggleLocalZoom("") || s.EffectiveZoomPaneUID() != "p1" {
		t.Fatalf("expected ToggleLocalZoom to zoom p1, got %q", s.EffectiveZoomPaneUID())
	}
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p1"}) {
		t.Fatalf("expected [p1] while locally zoomed, got %v", got)
	}
	if s.ToggleLocalZoom("") || s.EffectiveZoomPaneUID() != "" {
		t.Fatalf("expected second ToggleLocalZoom to clear zoom, got %q", s.EffectiveZoomPaneUID())
	}

	// Layout-less tab falls back to non-collapsed panes in active workspace/tab, excluding hidden popup.
	snapNoLayout := sampleMultiWorkspaceSnapshot()
	snapNoLayout.Workspaces[0].Tabs[0].Layout = nil
	snapNoLayout.Workspaces[0].Floating = &appport.FloatingPaneInfo{
		PaneID:  99,
		PaneUID: "p_popup",
		Kind:    "terminal",
		Visible: false,
	}
	snapNoLayout.Panes = append(snapNoLayout.Panes, appport.PaneInfo{
		WorkspaceID: 1, TabID: 10, PaneID: 99, UID: "p_popup", Kind: "terminal",
	})
	s.ApplyWorkspaceSnapshot(snapNoLayout, 2)
	if s.ActiveLayoutNode() != nil {
		t.Fatalf("expected nil ActiveLayoutNode when tab.Layout == nil")
	}
	if got := s.VisiblePaneUIDs(); !reflect.DeepEqual(got, []string{"p1", "p2", "p3"}) {
		t.Fatalf("layout-less VisiblePaneUIDs = %v, want [p1 p2 p3]", got)
	}
}
