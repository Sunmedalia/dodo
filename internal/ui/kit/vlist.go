package kit

import (
	"sort"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// VirtualListRenderFunc draws a single list item inside itemRect onto the
// viewport-clipped Canvas c. When an item is partially scrolled past the top
// or bottom edge of the viewport, itemRect retains the item's full unclipped
// origin/height while c is clipped to the visible intersection.
type VirtualListRenderFunc func(c *render.Canvas, itemRect layout.Rect, index int, selected bool)

// VirtualList provides O(viewport) virtual scrolling for both fixed-height rows
// and variable-height measured items, with keyboard/wheel scrolling, HitMap
// click selection, and optional scrollbar rendering.
type VirtualList struct {
	ID            string
	HitKind       render.HitKind
	ZIndex        int
	RowHeight     int
	Measure       func(index int) int
	ShowScrollbar bool
	WheelStep     int
	FollowBottom  bool
	VimKeys       bool

	Selection    int
	ScrollOffset int

	count         int
	offsets       []int // prefix sums (len == count+1) when Measure != nil
	dirtyHeights  bool
	lastViewportH int
	lastRect      layout.Rect
	lastFirstVis  int
	lastLastVis   int
	lastRendered  int
}

// NewVirtualList constructs a VirtualList with sensible defaults.
func NewVirtualList(id string) *VirtualList {
	return &VirtualList{
		ID:            id,
		HitKind:       render.HitSidebarItem,
		RowHeight:     1,
		ShowScrollbar: true,
		WheelStep:     3,
	}
}

// Count returns the current number of logical items.
func (v *VirtualList) Count() int {
	if v == nil {
		return 0
	}
	return v.count
}

// SetCount updates the number of items, clamping selection and scroll bounds.
// When FollowBottom is enabled and the list was already at the bottom, the
// viewport stays pinned to the bottom as new items arrive.
func (v *VirtualList) SetCount(n int) {
	if v == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	prevCount := v.count
	wasAtBottom := false
	if v.FollowBottom {
		if prevCount == 0 {
			wasAtBottom = true
		} else if v.Measure == nil {
			wasAtBottom = v.AtBottom()
		} else if !v.dirtyHeights && len(v.offsets) == prevCount+1 {
			// Compute bottom status strictly from already-cached offsets so we never
			// invoke v.Measure on stale indices after a caller shrank its backing slice.
			prevTotal := v.offsets[prevCount]
			prevMax := max(0, prevTotal-v.effectiveViewportH())
			wasAtBottom = v.ScrollOffset >= prevMax
		}
	}
	v.count = n

	if v.Measure != nil {
		if n < prevCount || v.dirtyHeights || len(v.offsets) != prevCount+1 {
			v.dirtyHeights = true
		} else if n > prevCount {
			// Append only newly added items in O(delta).
			if len(v.offsets) == 0 {
				v.offsets = []int{0}
			}
			total := v.offsets[len(v.offsets)-1]
			for i := prevCount; i < n; i++ {
				h := v.Measure(i)
				if h < 1 {
					h = 1
				}
				total += h
				v.offsets = append(v.offsets, total)
			}
		}
	} else {
		v.offsets = nil
		v.dirtyHeights = false
	}

	if n == 0 {
		v.Selection = -1
		v.ScrollOffset = 0
		return
	}
	if v.Selection < 0 {
		v.Selection = 0
	} else if v.Selection >= n {
		v.Selection = n - 1
	}
	if wasAtBottom {
		v.ScrollToBottom()
	} else {
		v.clampScroll(v.effectiveViewportH())
	}
}

// InvalidateHeights marks cached variable item heights dirty so they are
// re-measured lazily before the next layout or render pass.
func (v *VirtualList) InvalidateHeights() {
	if v == nil {
		return
	}
	v.dirtyHeights = true
}

// InvalidateFrom marks variable item heights dirty starting at index so
// streaming tail updates do not re-measure earlier items.
func (v *VirtualList) InvalidateFrom(index int) {
	if v == nil || v.Measure == nil {
		return
	}
	if index >= v.count {
		return
	}
	wasAtBottom := false
	if v.FollowBottom {
		if !v.dirtyHeights && len(v.offsets) == v.count+1 {
			prevMax := max(0, v.offsets[v.count]-v.effectiveViewportH())
			wasAtBottom = v.ScrollOffset >= prevMax
		} else if v.count <= 1 && v.ScrollOffset == 0 {
			wasAtBottom = true
		}
	}
	if v.dirtyHeights || index <= 0 || len(v.offsets) < index+1 {
		v.dirtyHeights = true
		v.ensureOffsets()
	} else {
		v.offsets = v.offsets[:index+1]
		total := v.offsets[index]
		for i := index; i < v.count; i++ {
			h := v.Measure(i)
			if h < 1 {
				h = 1
			}
			total += h
			v.offsets = append(v.offsets, total)
		}
		v.dirtyHeights = false
	}
	if wasAtBottom {
		v.ScrollToBottom()
	} else {
		v.clampScroll(v.effectiveViewportH())
	}
}

// SetViewportHeight configures the viewport height used by paging and
// EnsureVisible before or between Render calls.
func (v *VirtualList) SetViewportHeight(h int) {
	if v == nil {
		return
	}
	if h < 0 {
		h = 0
	}
	v.lastViewportH = h
	v.clampScroll(h)
}

// ViewportHeight returns the last known viewport height in terminal rows.
func (v *VirtualList) ViewportHeight() int {
	if v == nil {
		return 0
	}
	return v.lastViewportH
}

// VisibleRange returns the inclusive [first, last] item indices drawn in the
// most recent Render call (or (-1, -1) when empty).
func (v *VirtualList) VisibleRange() (first, last int) {
	if v == nil || v.lastRendered == 0 {
		return -1, -1
	}
	return v.lastFirstVis, v.lastLastVis
}

// LastRenderedCount returns the number of items invoked during the latest Render.
func (v *VirtualList) LastRenderedCount() int {
	if v == nil {
		return 0
	}
	return v.lastRendered
}

func (v *VirtualList) fixedRowHeight() int {
	if v.RowHeight <= 0 {
		return 1
	}
	return v.RowHeight
}

func (v *VirtualList) ensureOffsets() {
	if v.Measure == nil {
		return
	}
	if !v.dirtyHeights && len(v.offsets) == v.count+1 {
		return
	}
	if cap(v.offsets) < v.count+1 {
		v.offsets = make([]int, v.count+1)
	} else {
		v.offsets = v.offsets[:v.count+1]
	}
	v.offsets[0] = 0
	total := 0
	for i := 0; i < v.count; i++ {
		h := v.Measure(i)
		if h < 1 {
			h = 1
		}
		total += h
		v.offsets[i+1] = total
	}
	v.dirtyHeights = false
}

// TotalHeight returns the total virtual content height in terminal rows.
func (v *VirtualList) TotalHeight() int {
	if v == nil || v.count <= 0 {
		return 0
	}
	if v.Measure == nil {
		return v.count * v.fixedRowHeight()
	}
	v.ensureOffsets()
	return v.offsets[v.count]
}

// ItemSpan returns the virtual [top, height] in terminal rows for item index.
func (v *VirtualList) ItemSpan(index int) (top, height int) {
	if v == nil || index < 0 || index >= v.count {
		return 0, 0
	}
	if v.Measure == nil {
		h := v.fixedRowHeight()
		return index * h, h
	}
	v.ensureOffsets()
	return v.offsets[index], v.offsets[index+1] - v.offsets[index]
}

// AtBottom reports whether ScrollOffset is at or beyond the maximum scroll offset.
func (v *VirtualList) AtBottom() bool {
	if v == nil || v.count == 0 {
		return true
	}
	vpH := v.effectiveViewportH()
	if vpH <= 0 {
		return true
	}
	return v.ScrollOffset >= v.maxScroll(vpH)
}

func (v *VirtualList) effectiveViewportH() int {
	if v.lastViewportH > 0 {
		return v.lastViewportH
	}
	return 1
}

func (v *VirtualList) maxScroll(viewportH int) int {
	if viewportH <= 0 {
		return 0
	}
	m := v.TotalHeight() - viewportH
	if m < 0 {
		return 0
	}
	return m
}

func (v *VirtualList) clampScroll(viewportH int) {
	if v.ScrollOffset < 0 {
		v.ScrollOffset = 0
	}
	if viewportH <= 0 {
		return
	}
	if maxOff := v.maxScroll(viewportH); v.ScrollOffset > maxOff {
		v.ScrollOffset = maxOff
	}
}

// Select sets the selected item index (clamped to valid range) and ensures it is visible.
func (v *VirtualList) Select(index int) bool {
	if v == nil || v.count <= 0 {
		if v != nil {
			v.Selection = -1
		}
		return false
	}
	if index < 0 {
		index = 0
	}
	if index >= v.count {
		index = v.count - 1
	}
	changed := v.Selection != index
	v.Selection = index
	v.EnsureVisible()
	return changed
}

// SelectNext moves selection down by one item and ensures visibility.
func (v *VirtualList) SelectNext() bool {
	if v == nil || v.count <= 0 {
		return false
	}
	if v.Selection < 0 {
		return v.Select(0)
	}
	return v.Select(v.Selection + 1)
}

// SelectPrev moves selection up by one item and ensures visibility.
func (v *VirtualList) SelectPrev() bool {
	if v == nil || v.count <= 0 {
		return false
	}
	if v.Selection < 0 {
		return v.Select(0)
	}
	return v.Select(v.Selection - 1)
}

// Top jumps selection and scroll offset to the first item.
func (v *VirtualList) Top() {
	if v == nil || v.count <= 0 {
		return
	}
	v.Selection = 0
	v.ScrollOffset = 0
}

// Bottom jumps selection to the last item and scrolls to the bottom.
func (v *VirtualList) Bottom() {
	if v == nil || v.count <= 0 {
		return
	}
	v.Selection = v.count - 1
	v.ScrollToBottom()
}

// ScrollToBottom scrolls to the maximum offset without changing selection.
func (v *VirtualList) ScrollToBottom() {
	if v == nil {
		return
	}
	v.ScrollOffset = v.maxScroll(v.effectiveViewportH())
}

// ScrollBy adjusts ScrollOffset by delta terminal rows, clamped to valid bounds.
func (v *VirtualList) ScrollBy(delta int) bool {
	if v == nil || v.count <= 0 || delta == 0 {
		return false
	}
	prev := v.ScrollOffset
	v.ScrollOffset += delta
	v.clampScroll(v.effectiveViewportH())
	return v.ScrollOffset != prev
}

// MouseWheel scrolls by steps * WheelStep (negative = up, positive = down).
func (v *VirtualList) MouseWheel(steps int) bool {
	if v == nil || steps == 0 {
		return false
	}
	step := v.WheelStep
	if step <= 0 {
		step = 3
	}
	return v.ScrollBy(steps * step)
}

// PageUp moves selection and viewport upward by one page.
func (v *VirtualList) PageUp() bool {
	if v == nil || v.count <= 0 {
		return false
	}
	vpH := max(1, v.effectiveViewportH())
	prevSel, prevOff := v.Selection, v.ScrollOffset
	prevTop := 0
	if prevSel >= 0 && prevSel < v.count {
		prevTop, _ = v.ItemSpan(prevSel)
	}
	v.ScrollOffset -= vpH
	v.clampScroll(vpH)
	if prevSel >= 0 {
		if v.ScrollOffset < prevOff && v.itemAtRow(v.ScrollOffset) == prevSel {
			// Scrolling upward inside an already-selected item taller than the viewport.
			v.Selection = prevSel
		} else if v.ScrollOffset == prevOff {
			v.Selection = 0
		} else {
			targetRow := max(0, min(v.ScrollOffset+vpH-1, prevTop-vpH))
			nextSel := v.itemAtRow(targetRow)
			if nextSel > prevSel {
				nextSel = prevSel
			}
			v.Selection = nextSel
		}
		if v.Selection != prevSel {
			top, h := v.ItemSpan(v.Selection)
			if h <= vpH {
				v.EnsureVisible()
			} else if v.ScrollOffset < top {
				v.ScrollOffset = top
			}
		}
	}
	return v.Selection != prevSel || v.ScrollOffset != prevOff
}

// PageDown moves selection and viewport downward by one page.
func (v *VirtualList) PageDown() bool {
	if v == nil || v.count <= 0 {
		return false
	}
	vpH := max(1, v.effectiveViewportH())
	prevSel, prevOff := v.Selection, v.ScrollOffset
	prevTop := 0
	if prevSel >= 0 && prevSel < v.count {
		prevTop, _ = v.ItemSpan(prevSel)
	}
	v.ScrollOffset += vpH
	v.clampScroll(vpH)
	if prevSel >= 0 {
		if v.ScrollOffset > prevOff && v.itemAtRow(v.ScrollOffset) == prevSel {
			// Scrolling downward inside an already-selected item taller than the viewport.
			v.Selection = prevSel
		} else if v.ScrollOffset == prevOff {
			v.Selection = v.count - 1
		} else {
			maxRow := max(0, v.TotalHeight()-1)
			targetRow := min(maxRow, max(v.ScrollOffset, prevTop+vpH))
			nextSel := v.itemAtRow(targetRow)
			if nextSel < prevSel {
				nextSel = prevSel
			}
			v.Selection = nextSel
		}
		if v.Selection != prevSel {
			top, h := v.ItemSpan(v.Selection)
			if h <= vpH {
				v.EnsureVisible()
			} else if v.ScrollOffset > top+h-1 {
				v.ScrollOffset = top
			}
		}
	}
	return v.Selection != prevSel || v.ScrollOffset != prevOff
}

// EnsureVisible adjusts ScrollOffset so the currently selected item is visible
// inside the last known viewport height.
func (v *VirtualList) EnsureVisible() {
	if v == nil || v.count <= 0 || v.Selection < 0 || v.Selection >= v.count {
		return
	}
	v.EnsureVisibleIn(v.effectiveViewportH())
}

// EnsureVisibleIn adjusts ScrollOffset so Selection is visible within viewportH rows.
func (v *VirtualList) EnsureVisibleIn(viewportH int) {
	if v == nil || v.count <= 0 || v.Selection < 0 || v.Selection >= v.count || viewportH <= 0 {
		return
	}
	top, h := v.ItemSpan(v.Selection)
	bot := top + h
	if top < v.ScrollOffset {
		v.ScrollOffset = top
	} else if bot > v.ScrollOffset+viewportH {
		if h >= viewportH {
			v.ScrollOffset = top
		} else {
			v.ScrollOffset = bot - viewportH
		}
	}
	v.clampScroll(viewportH)
}

func (v *VirtualList) itemAtRow(row int) int {
	if v.count <= 0 {
		return -1
	}
	if row <= 0 {
		return 0
	}
	if v.Measure == nil {
		idx := row / v.fixedRowHeight()
		if idx >= v.count {
			return v.count - 1
		}
		return idx
	}
	v.ensureOffsets()
	// First index i where offsets[i+1] > row.
	idx := sort.Search(v.count, func(i int) bool {
		return v.offsets[i+1] > row
	})
	if idx >= v.count {
		return v.count - 1
	}
	return idx
}

func (v *VirtualList) hitKind() render.HitKind {
	if v.HitKind == render.HitNone {
		return render.HitSidebarItem
	}
	return v.HitKind
}

// Render draws only the items overlapping rect in O(viewport) time, registers
// item and scrollbar HitTargets in hm, and renders an optional scrollbar.
func (v *VirtualList) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme, renderItem VirtualListRenderFunc) {
	if v == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	v.lastRect = rect
	v.lastViewportH = rect.H
	v.lastRendered = 0
	v.lastFirstVis = -1
	v.lastLastVis = -1

	if v.count <= 0 {
		v.Selection = -1
		v.ScrollOffset = 0
		return
	}
	if v.Selection >= v.count {
		v.Selection = v.count - 1
	}
	totalH := v.TotalHeight()
	v.clampScroll(rect.H)

	contentRect := rect
	hasScrollbar := v.ShowScrollbar && totalH > rect.H && rect.W > 1
	if hasScrollbar {
		contentRect.W--
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, totalH, rect.H, v.ScrollOffset, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     v.ID,
				Index:  -1,
				ZIndex: v.ZIndex,
			})
		}
	}

	if contentRect.W <= 0 || renderItem == nil {
		return
	}

	first := v.itemAtRow(v.ScrollOffset)
	if first < 0 {
		return
	}
	kind := v.hitKind()
	viewEnd := v.ScrollOffset + contentRect.H

	for i := first; i < v.count; i++ {
		top, h := v.ItemSpan(i)
		if top >= viewEnd {
			break
		}
		itemRect := layout.Rect{
			X: contentRect.X,
			Y: contentRect.Y + (top - v.ScrollOffset),
			W: contentRect.W,
			H: h,
		}
		visRect := render.IntersectRect(contentRect, itemRect)
		if visRect.W <= 0 || visRect.H <= 0 {
			continue
		}
		renderItem(c.Sub(visRect), itemRect, i, i == v.Selection)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   visRect,
				Kind:   kind,
				ID:     v.ID,
				Index:  i,
				Data:   i,
				ZIndex: v.ZIndex,
			})
		}
		if v.lastRendered == 0 {
			v.lastFirstVis = i
		}
		v.lastLastVis = i
		v.lastRendered++
	}
}

// HandleKey processes vertical navigation keys for the list.
func (v *VirtualList) HandleKey(ev *tcell.EventKey) bool {
	if v == nil || ev == nil || v.count <= 0 {
		return false
	}
	switch NormalizeKey(ev) {
	case "up":
		v.SelectPrev()
		return true
	case "down":
		v.SelectNext()
		return true
	case "pageup":
		v.PageUp()
		return true
	case "pagedown":
		v.PageDown()
		return true
	case "home":
		v.Top()
		return true
	case "end":
		v.Bottom()
		return true
	case "k":
		if v.VimKeys {
			v.SelectPrev()
			return true
		}
	case "j":
		if v.VimKeys {
			v.SelectNext()
			return true
		}
	case "g":
		if v.VimKeys {
			v.Top()
			return true
		}
	case "G", "shift+g":
		if v.VimKeys {
			v.Bottom()
			return true
		}
	}
	return false
}

// SelectHit applies a previously hit-tested target belonging to this VirtualList.
func (v *VirtualList) SelectHit(target render.HitTarget) (int, bool) {
	if v == nil || target.ID != v.ID || target.Kind != v.hitKind() {
		return -1, false
	}
	if target.Index < 0 || target.Index >= v.count {
		return -1, false
	}
	v.Select(target.Index)
	return target.Index, true
}

// HandleMouse handles mouse wheel scrolling, item clicks, and scrollbar clicks
// using the HitMap populated during Render. It returns whether the event was
// consumed and the clicked item index (or -1 if no item was clicked).
func (v *VirtualList) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) (handled bool, clickedIndex int) {
	if v == nil || ev == nil {
		return false, -1
	}
	x, y := ev.Position()
	btns := ev.Buttons()

	if btns&tcell.WheelUp != 0 {
		if v.lastRect.Contains(x, y) {
			v.MouseWheel(-1)
			return true, -1
		}
		return false, -1
	}
	if btns&tcell.WheelDown != 0 {
		if v.lastRect.Contains(x, y) {
			v.MouseWheel(1)
			return true, -1
		}
		return false, -1
	}

	if btns&tcell.ButtonPrimary != 0 && hm != nil {
		target, ok := hm.Hit(x, y)
		if !ok || target.ID != v.ID {
			return false, -1
		}
		if target.Kind == v.hitKind() {
			if idx, matched := v.SelectHit(target); matched {
				return true, idx
			}
			return false, -1
		}
		if target.Kind == render.HitScrollTrack && target.Rect.H > 0 {
			maxOff := v.maxScroll(v.effectiveViewportH())
			if maxOff <= 0 {
				v.ScrollOffset = 0
				return true, -1
			}
			relY := y - target.Rect.Y
			if target.Rect.H == 1 {
				v.ScrollOffset = 0
			} else {
				v.ScrollOffset = (relY*maxOff + (target.Rect.H-1)/2) / (target.Rect.H - 1)
			}
			v.clampScroll(v.effectiveViewportH())
			return true, -1
		}
	}
	return false, -1
}
