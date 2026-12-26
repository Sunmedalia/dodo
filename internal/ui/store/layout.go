package store

import (
	"math"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
)

// ActiveLayoutNode converts the active tab's authoritative BSP LayoutNodeSpec into
// a *layout.LayoutNode suitable for SplitView rendering, resolving UID-only leaves
// to their numeric PaneID.
func (s *ClientStore) ActiveLayoutNode() *layout.LayoutNode {
	tab := s.ActiveTab()
	if tab == nil || tab.Layout == nil {
		return nil
	}
	return s.layoutSpecToNode(tab.Layout)
}

func (s *ClientStore) layoutSpecToNode(spec *appport.LayoutNodeSpec) *layout.LayoutNode {
	if spec == nil {
		return nil
	}
	if spec.Left == nil && spec.Right == nil {
		id := spec.PaneID
		if id <= 0 && spec.PaneUID != "" {
			if p := s.PaneByUID(spec.PaneUID); p != nil {
				id = p.PaneID
			}
		}
		if id <= 0 {
			return nil
		}
		return &layout.LayoutNode{PaneID: id}
	}
	left := s.layoutSpecToNode(spec.Left)
	right := s.layoutSpecToNode(spec.Right)
	switch {
	case left == nil && right == nil:
		return nil
	case left == nil:
		return right
	case right == nil:
		return left
	}
	axis := layout.SplitHorizontal
	switch strings.ToLower(strings.TrimSpace(spec.Axis)) {
	case "vertical", "v":
		axis = layout.SplitVertical
	}
	ratio := spec.Ratio
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		ratio = 0.5
	} else {
		ratio = layout.ClampRatio(ratio)
	}
	return &layout.LayoutNode{
		Axis:  axis,
		Ratio: ratio,
		Left:  left,
		Right: right,
	}
}

// EffectiveZoomPaneUID returns the currently zoomed pane UID for the active tab,
// preferring LocalZoomPaneUID when set and otherwise mirroring server ZoomedPaneID.
func (s *ClientStore) EffectiveZoomPaneUID() string {
	if s == nil {
		return ""
	}
	ws := s.ActiveWorkspace()
	if ws == nil {
		return ""
	}
	tab := s.ActiveTab()
	tiled := s.activeTabTiledUIDs(ws, tab)
	if len(tiled) == 0 {
		return ""
	}
	inTiled := func(uid string) bool {
		for _, candidate := range tiled {
			if candidate == uid {
				return true
			}
		}
		return false
	}
	if s.LocalZoomPaneUID != "" && inTiled(s.LocalZoomPaneUID) {
		return s.LocalZoomPaneUID
	}
	// Never inherit shared server zoom once this client explicitly overrode it
	// or when multiple independent clients are attached to the same daemon.
	if s.LocalZoomExplicit || s.Snapshot.AttachedClients > 1 {
		return ""
	}
	if tab != nil && tab.ZoomedPaneID > 0 {
		if p := s.PaneByID(tab.ZoomedPaneID); p != nil && !p.Collapsed && inTiled(p.UID) {
			return p.UID
		}
	}
	if ws.ZoomedPaneID > 0 {
		if p := s.PaneByID(ws.ZoomedPaneID); p != nil && !p.Collapsed && inTiled(p.UID) {
			return p.UID
		}
	}
	return ""
}

// VisiblePaneUIDs computes the exact ordered list of currently visible pane UIDs
// from the active tab's BSP layout (respecting local or server zoom) plus the active
// workspace's floating popup pane if visible.
func (s *ClientStore) VisiblePaneUIDs() []string {
	if s == nil {
		return nil
	}
	ws := s.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	tab := s.ActiveTab()

	var out []string
	seen := make(map[string]struct{})
	add := func(uid string) {
		if uid == "" {
			return
		}
		if _, dup := seen[uid]; dup {
			return
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}

	if zoomUID := s.EffectiveZoomPaneUID(); zoomUID != "" {
		add(zoomUID)
	} else {
		for _, uid := range s.activeTabTiledUIDs(ws, tab) {
			add(uid)
		}
	}

	if popupUID := s.visibleFloatingPaneUID(ws); popupUID != "" {
		add(popupUID)
	}
	return out
}

// VisiblePanes returns the PaneInfo values corresponding to VisiblePaneUIDs(),
// synthesizing a PaneInfo from WorkspaceInfo.Floating when a visible popup is not
// duplicated in Snapshot.Panes.
func (s *ClientStore) VisiblePanes() []appport.PaneInfo {
	uids := s.VisiblePaneUIDs()
	if len(uids) == 0 {
		return nil
	}
	ws := s.ActiveWorkspace()
	out := make([]appport.PaneInfo, 0, len(uids))
	for _, uid := range uids {
		if p := s.PaneByUID(uid); p != nil {
			out = append(out, *p)
			continue
		}
		if ws != nil && ws.Floating != nil && ws.Floating.Visible && s.visibleFloatingPaneUID(ws) == uid {
			out = append(out, floatingToPaneInfo(ws, ws.Floating))
		}
	}
	return out
}

// LayoutSpecToNode converts a transport-agnostic appport.LayoutNodeSpec BSP tree
// into a *layout.LayoutNode so SplitView can render the authoritative server layout directly.
func LayoutSpecToNode(spec *appport.LayoutNodeSpec) *layout.LayoutNode {
	if spec == nil {
		return nil
	}
	if spec.Left == nil && spec.Right == nil {
		if spec.PaneID <= 0 {
			return nil
		}
		return &layout.LayoutNode{PaneID: spec.PaneID}
	}
	left := LayoutSpecToNode(spec.Left)
	right := LayoutSpecToNode(spec.Right)
	switch {
	case left == nil && right == nil:
		return nil
	case left == nil:
		return right
	case right == nil:
		return left
	}
	axis := layout.SplitHorizontal
	switch strings.ToLower(strings.TrimSpace(spec.Axis)) {
	case "vertical", "v":
		axis = layout.SplitVertical
	}
	ratio := spec.Ratio
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		ratio = 0.5
	} else {
		ratio = layout.ClampRatio(ratio)
	}
	return &layout.LayoutNode{
		Axis:  axis,
		Ratio: ratio,
		Left:  left,
		Right: right,
	}
}

func (s *ClientStore) activeTabTiledUIDs(ws *appport.WorkspaceInfo, tab *appport.TabInfo) []string {
	if ws == nil {
		return nil
	}
	var out []string
	seen := make(map[string]struct{})
	add := func(uid string) {
		if uid == "" {
			return
		}
		if _, dup := seen[uid]; dup {
			return
		}
		if p := s.PaneByUID(uid); p != nil && p.Collapsed {
			return
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}

	if tab != nil && tab.Layout != nil {
		var walk func(*appport.LayoutNodeSpec)
		walk = func(n *appport.LayoutNodeSpec) {
			if n == nil {
				return
			}
			if n.Left == nil && n.Right == nil {
				uid := n.PaneUID
				if uid == "" && n.PaneID > 0 {
					if p := s.PaneByID(n.PaneID); p != nil {
						uid = p.UID
					}
				}
				add(uid)
				return
			}
			walk(n.Left)
			walk(n.Right)
		}
		walk(tab.Layout)
		return out
	}

	floatingUID := ""
	floatingID := 0
	if ws.Floating != nil {
		floatingUID = ws.Floating.PaneUID
		floatingID = ws.Floating.PaneID
	}
	for _, p := range s.Snapshot.Panes {
		if p.Collapsed || p.WorkspaceID != ws.ID {
			continue
		}
		if tab != nil && tab.ID > 0 && p.TabID > 0 && p.TabID != tab.ID {
			continue
		}
		if (floatingUID != "" && p.UID == floatingUID) || (floatingID > 0 && p.PaneID == floatingID) {
			continue
		}
		add(p.UID)
	}
	return out
}

func (s *ClientStore) visibleFloatingPaneUID(ws *appport.WorkspaceInfo) string {
	if ws == nil || ws.Floating == nil || !ws.Floating.Visible {
		return ""
	}
	if ws.Floating.PaneUID != "" {
		return ws.Floating.PaneUID
	}
	if ws.Floating.PaneID > 0 {
		if p := s.PaneByID(ws.Floating.PaneID); p != nil {
			return p.UID
		}
	}
	return ""
}

func floatingToPaneInfo(ws *appport.WorkspaceInfo, f *appport.FloatingPaneInfo) appport.PaneInfo {
	wsID := 0
	wsTitle := ""
	if ws != nil {
		wsID = ws.ID
		wsTitle = ws.Title
	}
	return appport.PaneInfo{
		WorkspaceID:    wsID,
		WorkspaceTitle: wsTitle,
		PaneID:         f.PaneID,
		UID:            f.PaneUID,
		Kind:           f.Kind,
		Title:          f.Title,
		Width:          f.Width,
		Height:         f.Height,
	}
}
