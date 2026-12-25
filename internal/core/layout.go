package core

import "dodo/internal/core/layout"

// Re-export BSP layout primitives from internal/core/layout for 100% API compatibility.
type (
	Rect         = layout.Rect
	PaneKind     = layout.PaneKind
	SplitAxis    = layout.SplitAxis
	NavDir       = layout.NavDir
	LayoutPreset = layout.LayoutPreset
	LayoutNode   = layout.LayoutNode
	Divider      = layout.Divider
)

const (
	PaneAgent    = layout.PaneAgent
	PaneTerminal = layout.PaneTerminal
	PaneDiff     = layout.PaneDiff
	PaneFiles    = layout.PaneFiles
	PaneConfig   = layout.PaneConfig
	PaneInbox    = layout.PaneInbox
	PaneGroup    = layout.PaneGroup

	SplitHorizontal = layout.SplitHorizontal
	SplitVertical   = layout.SplitVertical

	DirLeft  = layout.DirLeft
	DirRight = layout.DirRight
	DirUp    = layout.DirUp
	DirDown  = layout.DirDown

	PresetSingle   = layout.PresetSingle
	PresetMainLeft = layout.PresetMainLeft
	PresetEvenH    = layout.PresetEvenH
	PresetEvenV    = layout.PresetEvenV
	PresetGrid     = layout.PresetGrid
)

func NormalizePaneKind(raw string) (PaneKind, bool) {
	return layout.NormalizePaneKind(raw)
}

func clampRatio(r float64) float64 {
	return layout.ClampRatio(r)
}

func WrapRootWithNode(root *LayoutNode, axis SplitAxis, sibling *LayoutNode, ratio float64, siblingFirst bool) *LayoutNode {
	return layout.WrapRootWithNode(root, axis, sibling, ratio, siblingFirst)
}

func RemoveLeaf(root *LayoutNode, targetPaneID int) (*LayoutNode, bool) {
	return layout.RemoveLeaf(root, targetPaneID)
}

func ResizePane(root *LayoutNode, paneID int, dir NavDir, delta float64) bool {
	return layout.ResizePane(root, paneID, dir, delta)
}

func NavigateRects(rects map[int]Rect, activeID int, dir NavDir) (int, bool) {
	return layout.NavigateRects(rects, activeID, dir)
}

func BuildPresetLayout(paneIDs []int, preset LayoutPreset) (*LayoutNode, error) {
	return layout.BuildPresetLayout(paneIDs, preset)
}
