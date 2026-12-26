package kit

import (
	"fmt"
	"math"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// SplitSpec is a pure declarative BSP tree specification that callers can
// build from config or transport structs and convert into *layout.LayoutNode
// via BuildTreeFromSpec without duplicating BSP split geometry math.
type SplitSpec struct {
	PaneID int
	Axis   layout.SplitAxis
	Ratio  float64
	Left   *SplitSpec
	Right  *SplitSpec
}

// BuildTreeFromSpec converts a declarative SplitSpec tree into a normalized
// *layout.LayoutNode tree. Degenerate one-sided branches collapse to their
// non-nil child, and branch ratios are clamped to [0.15, 0.85].
func BuildTreeFromSpec(spec *SplitSpec) *layout.LayoutNode {
	if spec == nil {
		return nil
	}
	if spec.Left == nil && spec.Right == nil {
		return &layout.LayoutNode{PaneID: spec.PaneID}
	}
	left := BuildTreeFromSpec(spec.Left)
	right := BuildTreeFromSpec(spec.Right)
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	ratio := spec.Ratio
	if ratio == 0 {
		ratio = 0.5
	}
	return &layout.LayoutNode{
		Axis:  spec.Axis,
		Ratio: layout.ClampRatio(ratio),
		Left:  left,
		Right: right,
	}
}

// SpecFromTree converts a *layout.LayoutNode tree back into a SplitSpec snapshot.
func SpecFromTree(node *layout.LayoutNode) *SplitSpec {
	if node == nil {
		return nil
	}
	if node.IsLeaf() {
		return &SplitSpec{PaneID: node.PaneID}
	}
	return &SplitSpec{
		Axis:  node.Axis,
		Ratio: layout.ClampRatio(node.Ratio),
		Left:  SpecFromTree(node.Left),
		Right: SpecFromTree(node.Right),
	}
}

// PresetTree builds a BSP *layout.LayoutNode tree for paneIDs using a named
// core/layout preset (single, main-left, even-h, even-v, grid).
func PresetTree(paneIDs []int, preset layout.LayoutPreset) (*layout.LayoutNode, error) {
	return layout.BuildPresetLayout(paneIDs, preset)
}

// SplitDivider describes a rendered 1-cell draggable divider between two BSP children.
type SplitDivider struct {
	ID           string
	Node         *layout.LayoutNode
	Axis         layout.SplitAxis
	Bounds       layout.Rect // parent split container bounds
	Rect         layout.Rect // 1-cell-wide (vertical bar) or 1-cell-tall (horizontal bar)
	SharedHeader bool        // true when a vertical split shares the lower pane's top header row
}

// SplitLayout holds the computed leaf rectangles and 1-cell dividers for a frame.
type SplitLayout struct {
	Bounds    layout.Rect
	Leaves    map[int]layout.Rect
	LeafOrder []int
	Dividers  []SplitDivider
}

// SplitPaneRenderFunc paints one leaf pane inside its clipped sub-canvas.
type SplitPaneRenderFunc func(c *render.Canvas, paneID int, rect layout.Rect, focused bool)

// SplitPaneHeader provides optional chrome metadata when DrawPaneFrames is enabled.
type SplitPaneHeader struct {
	Title    string
	Subtitle string
}

// SplitMouseResult reports state changes produced by SplitView.HandleMouse.
type SplitMouseResult struct {
	Handled       bool
	FocusedPaneID int
	Resized       bool
	HoverChanged  bool
}

// SplitView bridges a pure *layout.LayoutNode BSP tree to render.Canvas and
// render.HitMap with crisp 1-cell dividers, hover/drag accent highlighting,
// optional pane framing, and interactive divider dragging.
type SplitView struct {
	Root                         *layout.LayoutNode
	ZoomedPaneID                 int
	FocusedPaneID                int
	HoveredDivider               string
	DraggingDivider              string
	DrawPaneFrames               bool
	SharedHeaderVerticalDividers bool
	ASCII                        bool
	FrameBorder                  render.BorderStyle
	HeaderForPane                func(paneID int) SplitPaneHeader
	ZIndex                       int

	lastLayout SplitLayout
	dragDiv    *SplitDivider
}

// NewSplitView wraps root in a SplitView ready for rendering and interaction.
func NewSplitView(root *layout.LayoutNode) *SplitView {
	return &SplitView{
		Root:        root,
		FrameBorder: render.BorderRounded,
	}
}

// Compute partitions bounds across s.Root into non-overlapping leaf Rects and
// 1-cell dividers. When ZoomedPaneID matches a leaf, that leaf fills bounds
// with no dividers.
func (s *SplitView) Compute(bounds layout.Rect) SplitLayout {
	out := SplitLayout{
		Bounds: bounds,
		Leaves: make(map[int]layout.Rect),
	}
	if s == nil || s.Root == nil || bounds.W <= 0 || bounds.H <= 0 {
		return out
	}
	if s.ZoomedPaneID > 0 {
		if leaf := s.Root.FindLeaf(s.ZoomedPaneID); leaf != nil {
			leaf.Bounds = bounds
			out.Leaves[s.ZoomedPaneID] = bounds
			out.LeafOrder = []int{s.ZoomedPaneID}
			return out
		}
	}
	computeSplitRec(s.Root, bounds, "r", s.SharedHeaderVerticalDividers, &out)
	return out
}

func computeSplitRec(n *layout.LayoutNode, bounds layout.Rect, path string, sharedVert bool, out *SplitLayout) {
	if n == nil || bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	n.Bounds = bounds
	if n.IsLeaf() {
		out.Leaves[n.PaneID] = bounds
		out.LeafOrder = append(out.LeafOrder, n.PaneID)
		return
	}
	if n.Left == nil && n.Right == nil {
		return
	}
	if n.Left == nil {
		computeSplitRec(n.Right, bounds, path+"R", sharedVert, out)
		return
	}
	if n.Right == nil {
		computeSplitRec(n.Left, bounds, path+"L", sharedVert, out)
		return
	}
	ratio := layout.ClampRatio(n.Ratio)
	if n.Axis == layout.SplitHorizontal {
		if bounds.W < 3 {
			if bounds.W == 2 {
				computeSplitRec(n.Left, layout.Rect{X: bounds.X, Y: bounds.Y, W: 1, H: bounds.H}, path+"L", sharedVert, out)
				computeSplitRec(n.Right, layout.Rect{X: bounds.X + 1, Y: bounds.Y, W: 1, H: bounds.H}, path+"R", sharedVert, out)
				return
			}
			computeSplitRec(n.Left, bounds, path+"L", sharedVert, out)
			return
		}
		avail := bounds.W - 1 // reserve 1-cell divider
		leftW := int(math.Round(float64(avail) * ratio))
		if leftW < 1 {
			leftW = 1
		}
		if leftW >= avail {
			leftW = avail - 1
		}
		rightW := avail - leftW
		leftR := layout.Rect{X: bounds.X, Y: bounds.Y, W: leftW, H: bounds.H}
		divR := layout.Rect{X: bounds.X + leftW, Y: bounds.Y, W: 1, H: bounds.H}
		rightR := layout.Rect{X: bounds.X + leftW + 1, Y: bounds.Y, W: rightW, H: bounds.H}

		out.Dividers = append(out.Dividers, SplitDivider{
			ID:     "div:" + path,
			Node:   n,
			Axis:   layout.SplitHorizontal,
			Bounds: bounds,
			Rect:   divR,
		})
		computeSplitRec(n.Left, leftR, path+"L", sharedVert, out)
		computeSplitRec(n.Right, rightR, path+"R", sharedVert, out)
		return
	}

	// SplitVertical (top / bottom)
	if sharedVert {
		if bounds.H < 2 {
			computeSplitRec(n.Left, bounds, path+"L", sharedVert, out)
			return
		}
		topH := int(math.Round(float64(bounds.H) * ratio))
		minH := 1
		if bounds.H >= 4 {
			minH = 2
		}
		if topH < minH {
			topH = minH
		}
		if topH > bounds.H-minH {
			topH = bounds.H - minH
		}
		botH := bounds.H - topH
		topR := layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: topH}
		botR := layout.Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: botH}
		divR := layout.Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: 1}
		out.Dividers = append(out.Dividers, SplitDivider{
			ID:           "div:" + path,
			Node:         n,
			Axis:         layout.SplitVertical,
			Bounds:       bounds,
			Rect:         divR,
			SharedHeader: true,
		})
		computeSplitRec(n.Left, topR, path+"L", sharedVert, out)
		computeSplitRec(n.Right, botR, path+"R", sharedVert, out)
		return
	}

	if bounds.H < 3 {
		if bounds.H == 2 {
			computeSplitRec(n.Left, layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: 1}, path+"L", sharedVert, out)
			computeSplitRec(n.Right, layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: 1}, path+"R", sharedVert, out)
			return
		}
		computeSplitRec(n.Left, bounds, path+"L", sharedVert, out)
		return
	}
	avail := bounds.H - 1 // reserve 1-cell divider
	topH := int(math.Round(float64(avail) * ratio))
	if topH < 1 {
		topH = 1
	}
	if topH >= avail {
		topH = avail - 1
	}
	botH := avail - topH
	topR := layout.Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: topH}
	divR := layout.Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: 1}
	botR := layout.Rect{X: bounds.X, Y: bounds.Y + topH + 1, W: bounds.W, H: botH}

	out.Dividers = append(out.Dividers, SplitDivider{
		ID:     "div:" + path,
		Node:   n,
		Axis:   layout.SplitVertical,
		Bounds: bounds,
		Rect:   divR,
	})
	computeSplitRec(n.Left, topR, path+"L", sharedVert, out)
	computeSplitRec(n.Right, botR, path+"R", sharedVert, out)
}

// LastLayout returns the most recently computed SplitLayout.
func (s *SplitView) LastLayout() SplitLayout {
	if s == nil {
		return SplitLayout{}
	}
	return s.lastLayout
}

// Render computes the BSP layout, renders every leaf pane and 1-cell divider
// with junction glyphs and hover/drag accent styling, and populates HitPane
// and HitDivider targets in hm.
func (s *SplitView) Render(c *render.Canvas, hm *render.HitMap, bounds layout.Rect, th theme.Theme, renderPane SplitPaneRenderFunc) SplitLayout {
	if s == nil || c == nil || bounds.W <= 0 || bounds.H <= 0 {
		return SplitLayout{}
	}
	sl := s.Compute(bounds)
	s.lastLayout = sl

	for _, paneID := range sl.LeafOrder {
		rect := sl.Leaves[paneID]
		focused := paneID == s.FocusedPaneID
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rect,
				Kind:   render.HitPane,
				ID:     fmt.Sprintf("pane:%d", paneID),
				Index:  paneID,
				Data:   paneID,
				ZIndex: s.ZIndex,
			})
		}
		paneCanvas := c.Sub(rect)
		contentRect := rect
		if s.DrawPaneFrames {
			var hdr SplitPaneHeader
			if s.HeaderForPane != nil {
				hdr = s.HeaderForPane(paneID)
			}
			contentRect = paneCanvas.DrawBox(rect, render.BoxOptions{
				Border:        s.FrameBorder,
				Focused:       focused,
				BorderStyle:   th.UnfocusedBorderStyle(),
				FocusedStyle:  th.FocusedBorderStyle(),
				Fill:          true,
				FillStyle:     th.BaseStyle(),
				Title:         hdr.Title,
				TitleStyle:    th.AccentStyle(),
				Subtitle:      hdr.Subtitle,
				SubtitleStyle: th.MutedStyle(),
			})
		}
		if renderPane != nil && contentRect.W > 0 && contentRect.H > 0 {
			renderPane(c.Sub(contentRect), paneID, contentRect, focused)
		}
	}

	s.renderDividers(c, hm, sl.Dividers, th)
	return sl
}

func (s *SplitView) renderDividers(c *render.Canvas, hm *render.HitMap, dividers []SplitDivider, th theme.Theme) {
	if len(dividers) == 0 {
		return
	}
	// Draw resting dividers first so active hovered/dragged dividers always paint on top.
	for i, div := range dividers {
		active := div.ID == s.DraggingDivider || div.ID == s.HoveredDivider
		if !active {
			s.drawSingleDivider(c, div, dividers, th, false)
		}
		if hm != nil {
			divZ := s.ZIndex + 1
			if divZ < 20 {
				divZ = 20
			}
			hm.Add(render.HitTarget{
				Rect:   div.Rect,
				Kind:   render.HitDivider,
				ID:     div.ID,
				Index:  i,
				Data:   div,
				ZIndex: divZ,
			})
		}
	}
	for _, div := range dividers {
		active := div.ID == s.DraggingDivider || div.ID == s.HoveredDivider
		if active {
			s.drawSingleDivider(c, div, dividers, th, true)
		}
	}
}

func (s *SplitView) drawSingleDivider(c *render.Canvas, div SplitDivider, all []SplitDivider, th theme.Theme, active bool) {
	st := th.DividerStyle(active)
	if div.Axis == layout.SplitHorizontal {
		glyph := '│'
		if s.ASCII {
			glyph = '|'
		} else if active {
			glyph = '┃'
		}
		x := div.Rect.X
		for y := div.Rect.Y; y < div.Rect.Y+div.Rect.H; y++ {
			ch := glyph
			if !active {
				ch = dividerJunctionGlyph(x, y, layout.SplitHorizontal, div, all, s.SharedHeaderVerticalDividers, s.ASCII)
			}
			c.SetCell(x, y, ch, st)
		}
		return
	}

	if div.SharedHeader {
		if !active {
			return
		}
		hGlyph := '━'
		if s.ASCII {
			hGlyph = '-'
		}
		y := div.Rect.Y
		dragging := div.ID == s.DraggingDivider
		for x := div.Rect.X; x < div.Rect.X+div.Rect.W; x++ {
			if dragging {
				c.SetCell(x, y, hGlyph, st)
				continue
			}
			if cell, ok := c.CellAt(x, y); ok && (cell.Main == '─' || cell.Main == '-') &&
				(cell.Style.GetForeground() == th.Divider || cell.Style.GetForeground() == th.BorderFocused) {
				c.SetCell(x, y, hGlyph, st)
			}
		}
		return
	}

	glyph := '─'
	if s.ASCII {
		glyph = '-'
	} else if active {
		glyph = '━'
	}
	y := div.Rect.Y
	for x := div.Rect.X; x < div.Rect.X+div.Rect.W; x++ {
		ch := glyph
		if !active {
			ch = dividerJunctionGlyph(x, y, layout.SplitVertical, div, all, s.SharedHeaderVerticalDividers, s.ASCII)
		}
		c.SetCell(x, y, ch, st)
	}
}

func dividerJunctionGlyph(x, y int, axis layout.SplitAxis, self SplitDivider, all []SplitDivider, sharedVert, ascii bool) rune {
	var left, right, up, down bool
	if axis == layout.SplitHorizontal {
		up, down = true, true
		if sharedVert && y == self.Rect.Y {
			// Both flanking panes start their top border header on self.Rect.Y.
			up = false
			left, right = true, true
			for _, other := range all {
				if other.Axis == layout.SplitHorizontal && other.Rect.X == x && other.Rect.Y+other.Rect.H == y {
					up = true
					break
				}
			}
		}
		for _, other := range all {
			if other.Axis != layout.SplitVertical || other.Rect.Y != y {
				continue
			}
			if other.Rect.X+other.Rect.W == x {
				left = true
			}
			if other.Rect.X == x+1 {
				right = true
			}
		}
	} else {
		left, right = true, true
		for _, other := range all {
			if other.Axis != layout.SplitHorizontal || other.Rect.X != x {
				continue
			}
			if other.Rect.Y+other.Rect.H == y {
				up = true
			}
			if other.Rect.Y == y+1 {
				down = true
			}
		}
	}
	if ascii {
		if (left || right) && (up || down) {
			return '+'
		}
		if axis == layout.SplitHorizontal {
			return '|'
		}
		return '-'
	}
	switch {
	case left && right && up && down:
		return '┼'
	case up && down && right:
		return '├'
	case up && down && left:
		return '┤'
	case left && right && down:
		return '┬'
	case left && right && up:
		return '┴'
	case axis == layout.SplitHorizontal:
		return '│'
	default:
		return '─'
	}
}

// DividerRatioForPoint computes the clamped split ratio for dragging div to (x, y).
func DividerRatioForPoint(div SplitDivider, x, y int) float64 {
	if div.Axis == layout.SplitHorizontal {
		avail := div.Bounds.W - 1
		if avail <= 0 {
			return 0.5
		}
		return layout.ClampRatio(float64(x-div.Bounds.X) / float64(avail))
	}
	avail := div.Bounds.H - 1
	if div.SharedHeader {
		avail = div.Bounds.H
	}
	if avail <= 0 {
		return 0.5
	}
	return layout.ClampRatio(float64(y-div.Bounds.Y) / float64(avail))
}

// HandleMouse processes divider hover, divider drag-resizing, and pane click-focus.
func (s *SplitView) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) SplitMouseResult {
	if s == nil || ev == nil {
		return SplitMouseResult{}
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	primary := btns&tcell.ButtonPrimary != 0

	// Active divider drag continues until primary button is released.
	if s.DraggingDivider != "" {
		if !primary {
			s.DraggingDivider = ""
			s.dragDiv = nil
			return SplitMouseResult{Handled: true}
		}
		if s.dragDiv != nil && s.dragDiv.Node != nil {
			next := DividerRatioForPoint(*s.dragDiv, x, y)
			if math.Abs(next-s.dragDiv.Node.Ratio) > 1e-6 {
				s.dragDiv.Node.Ratio = next
				return SplitMouseResult{Handled: true, Resized: true}
			}
		}
		return SplitMouseResult{Handled: true}
	}

	if hm == nil {
		return SplitMouseResult{}
	}
	target, ok := hm.Hit(x, y)

	// Update divider hover state on motion/buttonless events.
	if !primary {
		newHover := ""
		if ok && target.Kind == render.HitDivider {
			if div, isOurs := target.Data.(SplitDivider); isOurs && s.ownsNode(div.Node) {
				newHover = target.ID
			}
		}
		if newHover != s.HoveredDivider {
			s.HoveredDivider = newHover
			return SplitMouseResult{Handled: true, HoverChanged: true}
		}
		return SplitMouseResult{}
	}

	if !ok {
		return SplitMouseResult{}
	}

	switch target.Kind {
	case render.HitDivider:
		div, ok := target.Data.(SplitDivider)
		if !ok || div.Node == nil || !s.ownsNode(div.Node) {
			return SplitMouseResult{}
		}
		s.DraggingDivider = div.ID
		s.HoveredDivider = div.ID
		divCopy := div
		s.dragDiv = &divCopy
		next := DividerRatioForPoint(divCopy, x, y)
		resized := math.Abs(next-divCopy.Node.Ratio) > 1e-6
		divCopy.Node.Ratio = next
		return SplitMouseResult{Handled: true, Resized: resized}

	case render.HitPane:
		paneID, ok := target.Data.(int)
		if !ok {
			paneID = target.Index
		}
		if s.Root == nil || s.Root.FindLeaf(paneID) == nil {
			return SplitMouseResult{}
		}
		if paneID > 0 {
			s.FocusedPaneID = paneID
			return SplitMouseResult{Handled: true, FocusedPaneID: paneID}
		}
	}
	return SplitMouseResult{}
}

// Navigate moves focus to the best adjacent pane in direction dir using the
// latest computed layout rectangles.
func (s *SplitView) Navigate(dir layout.NavDir) (int, bool) {
	if s == nil || len(s.lastLayout.Leaves) == 0 {
		return 0, false
	}
	nextID, ok := layout.NavigateRects(s.lastLayout.Leaves, s.FocusedPaneID, dir)
	if ok {
		s.FocusedPaneID = nextID
	}
	return nextID, ok
}

// ResizeFocused adjusts the nearest ancestor split ratio of FocusedPaneID along dir.
func (s *SplitView) ResizeFocused(dir layout.NavDir, delta float64) bool {
	if s == nil || s.Root == nil || s.FocusedPaneID <= 0 {
		return false
	}
	return layout.ResizePane(s.Root, s.FocusedPaneID, dir, delta)
}

func (s *SplitView) ownsNode(target *layout.LayoutNode) bool {
	if s == nil || s.Root == nil || target == nil {
		return false
	}
	return treeContainsNode(s.Root, target)
}

func treeContainsNode(cur, target *layout.LayoutNode) bool {
	if cur == nil {
		return false
	}
	if cur == target {
		return true
	}
	return treeContainsNode(cur.Left, target) || treeContainsNode(cur.Right, target)
}
