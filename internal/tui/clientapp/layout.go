package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// Rect is a pure UI terminal cell rectangle.
type Rect struct {
	X, Y, W, H int
}

// Contains reports whether cell (x, y) lies inside r.
func (r Rect) Contains(x, y int) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// PaneRect binds one laid-out pane to its screen rectangle.
type PaneRect struct {
	PaneID  int
	PaneUID string
	Rect    Rect
}

// ComputeBSP recursively lays out a pure appport.LayoutNodeSpec BSP tree inside bounds.
func ComputeBSP(root *appport.LayoutNodeSpec, bounds Rect) []PaneRect {
	if root == nil || bounds.W <= 0 || bounds.H <= 0 {
		return nil
	}
	if root.Left == nil && root.Right == nil {
		return []PaneRect{{PaneID: root.PaneID, PaneUID: root.PaneUID, Rect: bounds}}
	}
	ratio := root.Ratio
	if ratio < 0.15 {
		ratio = 0.5
	}
	if ratio > 0.85 {
		ratio = 0.85
	}
	var leftR, rightR Rect
	if strings.EqualFold(root.Axis, "vertical") {
		topH := int(float64(bounds.H) * ratio)
		if topH < 3 {
			topH = min(3, bounds.H)
		}
		if bounds.H-topH < 3 && bounds.H >= 6 {
			topH = bounds.H - 3
		}
		leftR = Rect{X: bounds.X, Y: bounds.Y, W: bounds.W, H: topH}
		rightR = Rect{X: bounds.X, Y: bounds.Y + topH, W: bounds.W, H: max(0, bounds.H-topH)}
	} else {
		leftW := int(float64(bounds.W) * ratio)
		if leftW < 10 {
			leftW = min(10, bounds.W)
		}
		if bounds.W-leftW < 10 && bounds.W >= 20 {
			leftW = bounds.W - 10
		}
		leftR = Rect{X: bounds.X, Y: bounds.Y, W: leftW, H: bounds.H}
		rightR = Rect{X: bounds.X + leftW, Y: bounds.Y, W: max(0, bounds.W-leftW), H: bounds.H}
	}
	out := ComputeBSP(root.Left, leftR)
	out = append(out, ComputeBSP(root.Right, rightR)...)
	return out
}

// FindDirectionalNeighbor finds the closest laid-out pane in dir ("left"|"right"|"up"|"down").
func FindDirectionalNeighbor(rects []PaneRect, focusedUID string, dir string) (PaneRect, bool) {
	var cur *PaneRect
	for i := range rects {
		if rects[i].PaneUID == focusedUID {
			cur = &rects[i]
			break
		}
	}
	if cur == nil {
		return PaneRect{}, false
	}
	cx := cur.Rect.X + cur.Rect.W/2
	cy := cur.Rect.Y + cur.Rect.H/2
	overlapLen := func(a0, a1, b0, b1 int) int {
		lo := max(a0, b0)
		hi := min(a1, b1)
		if hi > lo {
			return hi - lo
		}
		return 0
	}
	bestScore := int(1 << 30)
	bestIdx := -1
	for i, cand := range rects {
		if cand.PaneUID == focusedUID {
			continue
		}
		nx := cand.Rect.X + cand.Rect.W/2
		ny := cand.Rect.Y + cand.Rect.H/2
		var primary, secondary, ov int
		switch dir {
		case "left":
			if cand.Rect.X+cand.Rect.W > cur.Rect.X {
				continue
			}
			primary = cur.Rect.X - (cand.Rect.X + cand.Rect.W)
			secondary = absInt(ny - cy)
			ov = overlapLen(cur.Rect.Y, cur.Rect.Y+cur.Rect.H, cand.Rect.Y, cand.Rect.Y+cand.Rect.H)
		case "right":
			if cand.Rect.X < cur.Rect.X+cur.Rect.W {
				continue
			}
			primary = cand.Rect.X - (cur.Rect.X + cur.Rect.W)
			secondary = absInt(ny - cy)
			ov = overlapLen(cur.Rect.Y, cur.Rect.Y+cur.Rect.H, cand.Rect.Y, cand.Rect.Y+cand.Rect.H)
		case "up":
			if cand.Rect.Y+cand.Rect.H > cur.Rect.Y {
				continue
			}
			primary = cur.Rect.Y - (cand.Rect.Y + cand.Rect.H)
			secondary = absInt(nx - cx)
			ov = overlapLen(cur.Rect.X, cur.Rect.X+cur.Rect.W, cand.Rect.X, cand.Rect.X+cand.Rect.W)
		case "down":
			if cand.Rect.Y < cur.Rect.Y+cur.Rect.H {
				continue
			}
			primary = cand.Rect.Y - (cur.Rect.Y + cur.Rect.H)
			secondary = absInt(nx - cx)
			ov = overlapLen(cur.Rect.X, cur.Rect.X+cur.Rect.W, cand.Rect.X, cand.Rect.X+cand.Rect.W)
		default:
			return PaneRect{}, false
		}
		score := primary*100 + secondary
		if ov == 0 {
			score += 1_000_000
		}
		if score < bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return PaneRect{}, false
	}
	return rects[bestIdx], true
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type layoutHooks struct {
	snapshot         func() (appport.WorkspaceSnapshot, LocalViewState)
	onFocusPane      func(paneUID string)
	onFocusTab       func(tabID int, paneUID string)
	onFocusWorkspace func(wsID int, paneUID string)
	onSetView        func(mode ViewMode)
	onRefresh        func(context.Context) error
	onRefreshFocused func(context.Context) error
}

// layoutController owns BSP layout geometry, hit-testing, and workspace/tab/pane
// mutations depending strictly on appport.LayoutCommandPort.
type layoutController struct {
	mu            sync.RWMutex
	port          appport.LayoutCommandPort
	cb            viewCallbacks
	hooks         layoutHooks
	lastPaneRects []PaneRect
}

func newLayoutController(port appport.LayoutCommandPort, cb viewCallbacks, hooks layoutHooks) *layoutController {
	return &layoutController{
		port:  port,
		cb:    cb,
		hooks: hooks,
	}
}

func (c *layoutController) SetLastPaneRects(rects []PaneRect) {
	c.mu.Lock()
	c.lastPaneRects = rects
	c.mu.Unlock()
}

func (c *layoutController) LastPaneRects() []PaneRect {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]PaneRect(nil), c.lastPaneRects...)
}

// PaneAt returns the PaneUID under screen coordinates (x, y), if any.
func (c *layoutController) PaneAt(x, y int) (string, bool) {
	c.mu.RLock()
	rects := append([]PaneRect(nil), c.lastPaneRects...)
	c.mu.RUnlock()
	for _, pr := range rects {
		if pr.Rect.Contains(x, y) && pr.PaneUID != "" {
			return pr.PaneUID, true
		}
	}
	return "", false
}

// DrawWorkbenchBSP renders the active tab's BSP tree and caches pane hit rects.
func (c *layoutController) DrawWorkbenchBSP(
	scr tcell.Screen,
	body Rect,
	ws appport.WorkspaceSnapshot,
	view LocalViewState,
	th Theme,
	drawPane func(kind, uid string, inner Rect, focused bool),
	fallback func(Rect),
) []PaneRect {
	if th.Name == "" {
		th = DarkTheme()
	}
	activeWS := findWorkspace(ws, view.FocusedWorkspaceID)
	wsActivePaneID := 0
	if activeWS != nil {
		wsActivePaneID = activeWS.ActivePaneID
	}
	tab := findActiveTab(activeWS, view.FocusedTabID)
	if tab == nil || tab.Layout == nil {
		if fallback != nil {
			fallback(body)
		}
		c.SetLastPaneRects(nil)
		return nil
	}

	var rects []PaneRect
	if tab.ZoomedPaneID > 0 {
		if zp := findPaneByID(ws, tab.ZoomedPaneID); zp != nil {
			rects = []PaneRect{{PaneID: zp.PaneID, PaneUID: zp.UID, Rect: body}}
		}
	}
	if len(rects) == 0 {
		rects = ComputeBSP(tab.Layout, body)
	}

	for _, pr := range rects {
		p := findPaneByUID(ws, pr.PaneUID)
		if p == nil && pr.PaneID > 0 {
			p = findPaneByID(ws, pr.PaneID)
		}
		if p == nil {
			continue
		}
		isFocused := p.UID == view.FocusedPaneUID || (view.FocusedPaneUID == "" && wsActivePaneID > 0 && p.PaneID == wsActivePaneID)
		zoomMark := ""
		if p.Zoomed {
			zoomMark = " [Z]"
		}
		title := fmt.Sprintf("%s (%s · %s)%s", p.Title, p.Kind, p.State, zoomMark)
		inner := drawBox(scr, pr.Rect, title, isFocused, th)
		if inner.W <= 0 || inner.H <= 0 {
			continue
		}
		if drawPane != nil {
			drawPane(p.Kind, p.UID, inner, isFocused)
		}
	}
	c.SetLastPaneRects(rects)
	return rects
}

// --- Screen Drawing Primitives ---

func drawClippedText(scr tcell.Screen, x0, y, maxW int, text string, style tcell.Style) {
	if scr == nil || maxW <= 0 || y < 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh || x0 >= sw {
		return
	}
	limit := min(x0+maxW, sw)
	x := x0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		if str == "\t" {
			str = " "
		}
		for _, r := range str {
			if r < 32 || r == 127 {
				str = " "
				break
			}
		}
		gw := g.Width()
		if gw < 1 {
			gw = 1
		}
		if x+gw > limit {
			break
		}
		if x >= 0 {
			scr.Put(x, y, str, style)
		}
		x += gw
	}
}

// Preserve the ends of long patch lines and gate options in the scrollable prompt.
func wrapPromptLines(lines []string, width int) []string {
	var out []string
	for _, line := range lines {
		for _, row := range strings.Split(line, "\n") {
			start, cols := 0, 0
			g := uniseg.NewGraphemes(row)
			for g.Next() {
				w := max(1, g.Width())
				if cols > 0 && cols+w > width {
					at, _ := g.Positions()
					out = append(out, row[start:at])
					start, cols = at, 0
				}
				cols += w
			}
			out = append(out, row[start:])
		}
	}
	return out
}

func drawBox(scr tcell.Screen, r Rect, title string, focused bool, th Theme) Rect {
	if r.W < 2 || r.H < 2 {
		return Rect{}
	}
	if th.Name == "" {
		th = DarkTheme()
	}
	border := th.BorderInactive
	titleStyle := th.TitleInactive
	tl, tr, bl, br := "┌", "┐", "└", "┘"
	if focused {
		border = th.BorderActive
		titleStyle = th.TitleActive
		tl, tr, bl, br = "╭", "╮", "╰", "╯"
	}
	for x := r.X + 1; x < r.X+r.W-1; x++ {
		scr.Put(x, r.Y, "─", border)
		scr.Put(x, r.Y+r.H-1, "─", border)
	}
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		scr.Put(r.X, y, "│", border)
		scr.Put(r.X+r.W-1, y, "│", border)
	}
	scr.Put(r.X, r.Y, tl, border)
	scr.Put(r.X+r.W-1, r.Y, tr, border)
	scr.Put(r.X, r.Y+r.H-1, bl, border)
	scr.Put(r.X+r.W-1, r.Y+r.H-1, br, border)
	if title != "" && r.W > 4 {
		drawClippedText(scr, r.X+2, r.Y, r.W-4, " "+title+" ", titleStyle)
	}
	return Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: r.H - 2}
}
