package kit

import (
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (tb *TabBar) paintTabLeadingEdge(c *render.Canvas, x, y int, isFirst, active, hovered bool, tabSt tcell.Style, tabBG tcell.Color, th theme.Theme) {
	if tb.AlignLeftDivider && isFirst && (active || hovered) {
		// Box-drawing vertical dividers sit on the horizontal center (50%) of their cell.
		// Fill only the right half ('▐') with the tab background so the first tab's left edge
		// aligns pixel-for-pixel with the sidebar divider below it.
		if tb.ASCII || th.NoColor || !tabBG.Valid() || tabBG == tcell.ColorDefault || tabBG == th.Surface1 {
			c.SetCell(x, y, ' ', th.PanelStyle())
		} else {
			c.SetCell(x, y, '▐', tcell.StyleDefault.Foreground(tabBG).Background(th.Surface1))
		}
		return
	}
	c.SetCell(x, y, ' ', tabSt)
}

type tabOverflowHit struct {
	barID string
}

// HandleMouse detects tab selection, tab close, overflow dropdown, or "+" new-tab clicks via hm.
func (tb *TabBar) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) TabClickResult {
	if tb == nil || ev == nil || hm == nil {
		return TabClickResult{}
	}
	if ev.Buttons()&tcell.ButtonPrimary == 0 {
		return TabClickResult{}
	}
	x, y := ev.Position()
	target, ok := hm.Hit(x, y)
	if !ok {
		return TabClickResult{}
	}
	if oh, ok := target.Data.(tabOverflowHit); ok && oh.barID == tb.ID {
		return TabClickResult{Handled: true, Index: -1, ID: target.ID, Overflow: true}
	}
	if nh, ok := target.Data.(tabNewHit); ok && nh.barID == tb.ID {
		return TabClickResult{Handled: true, Index: -1, ID: target.ID, NewTab: true}
	}
	if ch, ok := target.Data.(tabCloseHit); ok && ch.barID == tb.ID {
		return TabClickResult{Handled: true, Index: ch.index, ID: ch.id, Close: true}
	}
	if sh, ok := target.Data.(tabSelectHit); ok && sh.barID == tb.ID {
		tb.ActiveIndex = sh.index
		return TabClickResult{Handled: true, Index: sh.index, ID: sh.id}
	}
	return TabClickResult{}
}

// measureTabItemWidth returns the ideal single-row terminal cell width for item.
func measureTabItemWidth(item TabItem, active, hovered bool) int {
	w := 1 // leading accent bar or space
	title := item.Title
	if item.Dirty {
		title = "● " + title
	}
	w += render.MeasureWidth(title)
	if item.Badge != "" {
		w += 1 + MeasureBadge(item.Badge)
	}
	if item.Closable && (active || hovered) {
		w += 2
	}
	w++ // trailing padding space
	return w
}

// computeTabWindow picks an active-centered contiguous slice [lo, hi) of items
// that fits inside maxW cells (accounting for 1-cell separators between tabs).
// It also reports whether any tabs were hidden by overflow.
func computeTabWindow(items []TabItem, activeIdx int, hoverID string, maxW int) (lo, hi int, overflow bool) {
	n := len(items)
	if n == 0 || maxW <= 0 {
		return 0, 0, false
	}
	widths := make([]int, n)
	total := 0
	for i, it := range items {
		hovered := hoverID != "" && (hoverID == it.ID || hoverID == it.ID+":close")
		widths[i] = measureTabItemWidth(it, i == activeIdx, hovered)
		total += widths[i]
		if i > 0 {
			total++ // '│' separator
		}
	}
	if total <= maxW {
		return 0, n, false
	}

	// Reserve space for the overflow button (" ▾ " = 3 cells + 1 gap = 4 cells).
	avail := max(4, maxW-4)
	anchor := activeIdx
	if anchor < 0 || anchor >= n {
		anchor = 0
	}
	lo, hi = anchor, anchor+1
	used := min(widths[anchor], avail)

	// Expand outward from the active tab, alternating right then left.
	for lo > 0 || hi < n {
		grew := false
		if hi < n && used+1+widths[hi] <= avail {
			used += 1 + widths[hi]
			hi++
			grew = true
		}
		if lo > 0 && used+1+widths[lo-1] <= avail {
			lo--
			used += 1 + widths[lo]
			grew = true
		}
		if !grew {
			break
		}
	}
	return lo, hi, lo > 0 || hi < n
}

// WindowOffset returns the 0-based index of ItemRects()[0] within Items when overflow scrolling is active.
func (tb *TabBar) WindowOffset() int {
	if tb == nil {
		return 0
	}
	return tb.lastWindowLo
}
