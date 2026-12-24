package tui

import (
	"strings"
	"unicode"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// drawFocusOutline runs after all tiles have drawn. A right or bottom
// divider belongs to the adjacent pane, so tint only the shared segment.
func (a *App) drawFocusOutline(r core.Rect) {
	if a.screen == nil || r.W < 4 || r.H < 3 || a.inPopupRender {
		return
	}
	g := a.glyphs()
	isSidebar := r == a.sidebarRect && a.sidebarRect.W > 0
	hasTop := (!isSidebar && !a.zen) || r.Y > a.canvasRect.Y
	hasRight := r.X+r.W < a.canvasRect.X+a.canvasRect.W
	hasBottom := r.Y+r.H < a.canvasRect.Y+a.canvasRect.H

	lx := r.X
	rx := r.X + r.W - 1
	if hasRight {
		rx = r.X + r.W
	}
	ty := r.Y
	by := r.Y + r.H - 1
	if hasBottom {
		by = r.Y + r.H
	}

	// Only recolor existing dividers. Preserve header backgrounds, including
	// the adjacent pane's, and leave content untouched.
	edge := func(x, y int, glyph string) {
		ch, st, _ := a.screen.Get(x, y)
		if ch != glyph || st != a.styles.Border.Background(st.GetBackground()) {
			return
		}
		a.screen.Put(x, y, ch, a.styles.BorderFocus.Background(st.GetBackground()))
	}
	// Left and top edges were already painted with this pane's frame.
	if hasRight {
		for y := ty; y <= by; y++ {
			edge(rx, y, g.v)
		}
	}
	if hasBottom {
		for x := lx + 1; x < rx; x++ {
			edge(x, by, g.h)
		}
	}

	isBorderCell := func(ch string) bool {
		switch ch {
		case "", " ", g.h, g.v, g.tl, g.tr, g.bl, g.br:
			return true
		}
		return false
	}
	hitsHeaderOrControl := func(x, y int) bool {
		for _, h := range a.paneHeaders {
			if h.rect.Contains(x, y) {
				return true
			}
		}
		for _, c := range a.clicks {
			if c.rect.Contains(x, y) {
				return true
			}
		}
		return false
	}

	putCorner := func(x, y int, glyph string) {
		ch, existingSt, _ := a.screen.Get(x, y)
		if !isBorderCell(ch) || hitsHeaderOrControl(x, y) {
			return
		}
		st := a.styles.BorderFocus
		a.put(x, y, 1, glyph, st.Background(existingSt.GetBackground()))
	}

	if hasTop {
		putCorner(lx, ty, g.tl)
		putCorner(rx, ty, g.tr)
	}
	if hasBottom {
		putCorner(lx, by, g.bl)
		putCorner(rx, by, g.br)
	}
}

// drawWorkbenchPaneFrame adds the split and close controls to a pane header.
func (a *App) drawWorkbenchPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused, closable bool, paneID int) core.Rect {
	return a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, closable, paneID, AttentionNone)
}

// splitDropdownOpenAt reports whether the anchored split picker is currently
// open for the button at btn, so the button can render in its pressed state.
func (a *App) splitDropdownOpenAt(btn core.Rect) bool {
	return a.modal != nil && a.modal.Dropdown && a.modal.Anchor != nil && *a.modal.Anchor == btn
}

// splitDropdownAnchoredIn reports whether an anchored split picker is open on
// the header row of the pane frame r.
func (a *App) splitDropdownAnchoredIn(r core.Rect) bool {
	if a.modal == nil || !a.modal.Dropdown || a.modal.Anchor == nil || !strings.HasPrefix(a.modal.Title, splitPickerTitlePrefix) {
		return false
	}
	an := *a.modal.Anchor
	return an.Y == r.Y && an.X >= r.X && an.X < r.X+r.W
}

func (a *App) drawWorkbenchPaneFrameWithAttention(r core.Rect, title, badge string, badgeSt tcell.Style, focused, closable bool, paneID int, attn PaneAttention) core.Rect {
	if paneID > 0 && a.workspaceQueryPort() != nil {
		if custom := a.workspaceQueryPort().PaneCustomTitle(paneID); custom != "" {
			title = custom
		}
	}
	if a.singlePaneTab() && r == a.canvasRect {
		badge, badgeSt = a.paneAttentionBadge(badge, badgeSt, focused, attn)
		a.tabPaneStatus = paneBarStatus{title: a.cleanASCII(title), text: a.cleanASCII(badge), style: badgeSt}
		if a.sidebarRect.W > 0 {
			a.drawLeftDivider(r, a.styles.Border)
		}
		body := core.Rect{X: r.X + 1, Y: r.Y, W: r.W - 2, H: r.H}
		if a.paneContentRects != nil {
			a.paneContentRects[paneID] = body
		}
		return body
	}
	splitMenuHere := a.splitDropdownAnchoredIn(r)
	dragSource := a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) && a.dragPane.paneID == paneID
	dropBadge, dragTarget := a.paneHeaderDropBadge(paneID)
	if a.hasVisibleFloatingPopup() {
		focused = false
	}
	if a.dragPane != nil && a.dragPane.dragging && a.dragVisibleForDraw(a.dragPane.clientID) && a.dragPane.targetPaneID != 0 {
		focused = false
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) && a.dragTab.drop.kind.isLeafSplit() {
		focused = false
	}
	frameFocused := focused || dragTarget
	rawTitle := title
	if dragSource {
		if a.ascii {
			title = "<> " + title
		} else {
			title = "⇅ " + title
		}
	} else if dragTarget {
		if dropBadge != "" {
			badge = dropBadge
		}
		badgeSt = a.styles.AccentPill
	}
	toolbar := a.layoutPaneToolbar(r, paneID, badge, focused || splitMenuHere, closable)
	inner, titleRect := a.drawPaneFrameDetailed(r, title, badge, badgeSt, frameFocused, toolbar.width, attn, dragSource, true)
	if paneID > 0 && titleRect.W > 0 {
		a.paneHeaders = append(a.paneHeaders, paneHeaderHit{
			rect:   titleRect,
			wsID:   a.curView.WSID,
			tabID:  a.curView.TabID,
			paneID: paneID,
			label:  a.cleanASCII(rawTitle),
		})
	}
	a.drawPaneToolbar(r, paneID, toolbar)
	return inner
}

// drawFloatingPaneFrame draws a floating popup header with only a popup close
// control (× -> ClosePopup) and no BSP split buttons.
func (a *App) drawFloatingPaneFrame(r core.Rect, title, badge string, badgeSt tcell.Style, focused bool, wsID int) core.Rect {
	controlsW := 0
	if r.W >= 8 && r.H >= 3 {
		controlsW = paneButtonWidth
	}
	inner := a.drawPaneFrame(r, title, badge, badgeSt, focused, controlsW)
	if controlsW > 0 {
		x := r.X + r.W - 1 - controlsW
		a.drawIconButton(x, r.Y, a.closeButton(focused, a.styles.Raised), func(core.Rect) { a.layoutPort().ClosePopup(wsID) })
	}
	return inner
}

func scrollbarGeometry(h, total, offset, visible int) (thumbY, thumbH int) {
	if h <= 0 || total <= visible {
		return 0, h
	}
	thumbH = max(1, (h*visible)/total)
	maxOff := max(1, total-visible)
	off := max(0, min(maxOff, offset))
	// On a two-row track, flooring leaves the thumb at the top for
	// every offset except the very last one. Round to the nearer end.
	thumbY = (off*(h-thumbH) + maxOff/2) / maxOff
	return thumbY, thumbH
}

func (a *App) drawScrollbar(x, y, h, total, offset, visible int) {
	if h <= 0 || total <= visible {
		return
	}
	thumbY, thumbH := scrollbarGeometry(h, total, offset, visible)
	for row := 0; row < h; row++ {
		ch := "│"
		st := a.styles.Border
		if row >= thumbY && row < thumbY+thumbH {
			ch = "┃"
			st = a.styles.Accent
		}
		if a.ascii {
			ch = "|"
			if row >= thumbY && row < thumbY+thumbH {
				ch = "#"
			}
		}
		a.put(x, y+row, 1, ch, st)
	}
}

func (a *App) drawInteractiveScrollbar(x, y, h, total, offset, visible int, onScroll func(topOffset int)) {
	if h <= 0 || total <= visible {
		return
	}
	a.drawScrollbar(x, y, h, total, offset, visible)
	a.registerScrollbar(scrollbarTarget{
		rect:     core.Rect{X: x, Y: y, W: 1, H: h},
		total:    total,
		visible:  visible,
		offset:   offset,
		onScroll: onScroll,
	})
}

func displayWidth(s string) int {
	if isPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

func fitLabel(s string, maxW int) string {
	return fitLabelASCII(s, maxW, false)
}

func fitLabelASCII(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if isPrintableASCII(s) {
		if len(s) <= maxW {
			return s
		}
		if ascii {
			if maxW >= 3 {
				if maxW == 3 {
					return "..."
				}
				return s[:maxW-3] + "..."
			}
			if maxW == 1 {
				return "."
			}
			return s[:maxW-1] + "."
		}
		if maxW == 1 {
			return "…"
		}
		return s[:maxW-1] + "…"
	}
	if displayWidth(s) <= maxW {
		return s
	}
	ell := "…"
	ellW := 1
	if ascii {
		if maxW >= 3 {
			ell = "..."
			ellW = 3
		} else {
			ell = "."
			ellW = 1
		}
	}
	if maxW <= ellW {
		return ell
	}
	var b strings.Builder
	w := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := max(1, g.Width())
		if w+gw+ellW > maxW {
			break
		}
		b.WriteString(g.Str())
		w += gw
	}
	b.WriteString(ell)
	return b.String()
}

func (a *App) fit(s string, maxW int) string {
	return fitLabelASCII(s, maxW, a.ascii)
}

func (a *App) dotSep() string {
	if a.ascii {
		return " | "
	}
	return " · "
}

func (a *App) ellipsis() string {
	if a.ascii {
		return "..."
	}
	return "…"
}

func (a *App) arrowRight() string {
	if a.ascii {
		return "->"
	}
	return "→"
}

func (a *App) arrowLeft() string {
	if a.ascii {
		return "<-"
	}
	return "←"
}

func (a *App) warnGlyph() string {
	if a.ascii {
		return "!"
	}
	return "⚠"
}

func (a *App) checkGlyph() string {
	if a.ascii {
		return "ok"
	}
	return "✓"
}

func (a *App) crossGlyph() string {
	if a.ascii {
		return "x"
	}
	return "✕"
}

func (a *App) caretRight() string {
	if a.ascii {
		return ">"
	}
	return "▸"
}

func (a *App) caretDown() string {
	if a.ascii {
		return "v"
	}
	return "▾"
}

func (a *App) secretMask() string {
	if a.ascii {
		return "*"
	}
	return "•"
}

func (a *App) emDash() string {
	if a.ascii {
		return "--"
	}
	return "—"
}

var asciiUIReplacer = strings.NewReplacer(
	"·", "|",
	"—", "--",
	"–", "-",
	"…", "...",
	"→", "->",
	"←", "<-",
	"↔", "<->",
	"↑", "^",
	"↓", "v",
	"×", "x",
	"✕", "x",
	"✓", "ok",
	"✗", "x",
	"⚠", "!",
	"●", "*",
	"•", "*",
	"▸", ">",
	"▾", "v",
	"▴", "^",
	"▶", ">",
	"↻", "~",
	"✎", "*",
	"↵", "\\n",
	"◆", "*",
	"◇", "#",
	"Δ", "D",
	"✉", "M",
	"◧", "[|]",
	"☰", "=",
	"⧉", "",
	"⎇", "git:",
	"▤", "t",
	"◫", "|",
	"⊟", "-",
	"□", "Z",
	"⇄", "<->",
	"⌕", "/",
	"‹", "<",
	"›", ">",
	"┃", "|",
	"━", "-",
	"▎", ">",
	"│", "|",
	"─", "-",
	"╭", "+",
	"╮", "+",
	"╰", "+",
	"╯", "+",
	"├", "|",
	"└", "\\",
)

// cleanASCII converts UI chrome Unicode glyphs to readable 7-bit ASCII when
// a.ascii is enabled, while leaving arbitrary text untouched in Unicode mode.
func (a *App) cleanASCII(s string) string {
	if !a.ascii || s == "" {
		return s
	}
	return asciiUIReplacer.Replace(s)
}

// wrapText wraps text into visual lines of at most width cells, preserving explicit newlines.
func wrapText(text string, width int) []string {
	if width <= 1 {
		return []string{text}
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		g := uniseg.NewGraphemes(raw)
		for g.Next() {
			str := g.Str()
			if str == "\t" {
				str = "  "
			}
			gw := max(1, uniseg.StringWidth(str))
			if curW+gw > width && curW > 0 {
				out = append(out, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteString(str)
			curW += gw
		}
		out = append(out, cur.String())
	}
	return out
}

func expandTabs(s string, tabWidth int) string {
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	if tabWidth <= 0 {
		tabWidth = 2
	}
	return strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
}

func isSpaceGrapheme(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func isBreakAfterGrapheme(s string) bool {
	if len(s) != 1 {
		return false
	}
	switch s[0] {
	case '-', '/', '\\', ',', ';', ':', '.', '?', '!':
		return true
	}
	return false
}

// wrapWordText wraps text into visual lines of at most width cells, preferring
// word boundaries for Latin text while allowing natural CJK wide-char breaks.
func wrapWordText(text string, width int) []string {
	if width <= 1 {
		return wrapText(text, width)
	}
	rawLines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		wrapped := wrapStyledRuns([]styledRun{{text: expandTabs(raw, 2)}}, width, width)
		for _, lineRuns := range wrapped {
			var sb strings.Builder
			for _, r := range lineRuns {
				sb.WriteString(r.text)
			}
			out = append(out, sb.String())
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}
