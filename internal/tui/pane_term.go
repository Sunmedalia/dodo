package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

func (ctrl *termController) drawTerminalPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := ctrl.a
	if p == nil {
		return
	}
	desc := a.paneDesc(p)
	paneID := desc.ID
	wsID := a.curView.WSID
	if wsID == 0 && ws != nil {
		wsID = workspaceBranchSummary(a, ws).WorkspaceID
	}
	tab := paneTerminalPort(p)
	det := desc.Detected
	ext := desc.External
	title := "› Terminal"
	if a.ascii {
		title = "$ Terminal"
	}
	v := ctrl.termView(paneID)
	termCount := desc.TermCount
	activeTab := desc.ActiveTerm
	var hdr core.TermHeaderSnapshot
	if tab != nil {
		hdr = tab.ViewHeaderSnapshot(focused)
		label, custom := hdr.Title, hdr.CustomTitle
		if ct := paneQueryPort(a).PaneCustomTitle(paneID); ct != "" {
			label = ct
			custom = true
		}
		if !custom {
			if ext != nil && ext.Agent != "" {
				label = terminal.AgentDisplayName(ext.Agent)
			} else if det != nil && det.AgentName != "" {
				label = det.AgentName
			}
		}
		title = "› " + label
		if a.ascii {
			title = "$ " + label
		}
		if termCount > 1 {
			title += fmt.Sprintf(" (%d/%d)", activeTab+1, termCount)
		}
	}
	badge := ""
	badgeSt := a.styles.Muted
	if v.isActive() {
		switch v.mode {
		case termModeHint:
			badge = "HINT"
			badgeSt = a.styles.WarningPill
		case termModeSearch:
			badge = "SEARCH"
			badgeSt = a.styles.AccentPill
		default:
			switch v.selMode {
			case termSelChar:
				badge = "VISUAL"
				badgeSt = a.styles.AccentPill
			case termSelLine:
				badge = "V-LINE"
				badgeSt = a.styles.AccentPill
			case termSelBlock:
				badge = "V-BLOCK"
				badgeSt = a.styles.AccentPill
			default:
				badge = "COPY"
				badgeSt = a.styles.WarningPill
			}
		}
	} else if tab != nil && hdr.Exited {
		if hdr.ExitErr != nil && hdr.ExitCode == 0 {
			badge = fmt.Sprintf("error%sEsc close%sr restart", a.dotSep(), a.dotSep())
		} else {
			badge = fmt.Sprintf("exit(%d)%sEsc close%sr restart", hdr.ExitCode, a.dotSep(), a.dotSep())
		}
		badgeSt = a.styles.Warning
	} else if tab != nil && hdr.Scroll > 0 {
		badge = fmt.Sprintf("scroll +%d", hdr.Scroll)
		badgeSt = a.styles.Info
	} else if tab != nil && hdr.UnreadAlert {
		badge = "notify"
		badgeSt = a.styles.WarningPill
	}
	// A terminal mode replaces the pane's lifecycle label, so the tab's
	// aggregate badge still carries independent agent information.
	terminalStatus := badge != ""
	if !terminalStatus {
		if ext != nil {
			switch ext.State {
			case "permission":
				badge, badgeSt = a.statusChip("permission", "Approval")
			case "running":
				label := ext.Tool
				if label == "" {
					label = "Running"
				}
				badge, badgeSt = a.statusChip("running", label)
			case "error":
				badge, badgeSt = a.statusChip("error", "Error")
			case "completed":
				badge, badgeSt = a.statusChip("done", "Done")
			case "idle":
				badge, badgeSt = a.statusChip("idle", "Idle")
			}
		} else if det.CodexDone() {
			badge, badgeSt = a.statusChip("done", "Done")
		} else if det.CodexRunning() {
			badge, badgeSt = a.statusChip("running", "Running")
		}
	}

	var inner core.Rect
	if a.curView.Floating != nil && a.curView.Floating.Pane == p && ws != nil {
		inner = a.drawFloatingPaneFrame(r, title, badge, badgeSt, focused, wsID)
	} else {
		inner = a.drawWorkbenchPaneFrameWithAttention(r, title, badge, badgeSt, focused, true, paneID, a.paneAttentionFor(paneID))
		if a.singlePaneTab() {
			a.tabPaneStatus.keepAgentBadge = terminalStatus
		}
	}
	if inner.W < 2 || inner.H < 2 {
		if a.paneContentRects != nil {
			delete(a.paneContentRects, paneID)
		}
		if !a.viewOverride {
			a.paneDescPort().SetPaneBodyRect(wsID, paneID, core.Rect{})
		}
		// Still drain bounded PTY output when collapsed too small to render,
		// so the 512 KiB backpressure buffer never stalls the child process.
		if tab != nil {
			drained, more := tab.DrainPendingOutput(core.TermDrainBudgetBytes)
			if more {
				a.moreTermOutput = true
			}
			if drained > 0 && ws != nil {
				a.termCtrlPort().PublishPaneOutput(wsID, a.curView.TabID, paneID)
			}
		}
		return
	}

	y := inner.Y
	h := inner.H

	// Show compact tab bar when multiple terminal tabs exist (or click [+] to add one)
	if termCount > 1 && h >= 4 {
		tabs, curActive := a.paneDescPort().PaneTerminalTabs(wsID, paneID)
		tabBarR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		a.fill(tabBarR, a.styles.Surface)
		tx := inner.X + 1
		for _, t := range tabs {
			lbl := fmt.Sprintf(" %d:%s ", t.Index+1, t.Title)
			w := displayWidth(lbl)
			if tx+w >= inner.X+inner.W-4 {
				break
			}
			st := a.styles.Surface.Foreground(a.palette.Muted)
			if t.Index == curActive {
				st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
			}
			a.drawPill(tx, y, lbl, st)
			idx := t.Index
			a.registerClick(core.Rect{X: tx, Y: y, W: w, H: 1}, func() {
				a.termCtrlPort().SetActiveTerminalTab(paneID, idx)
				ctrl.syncTerminalFocus()
			})
			tx += w + 1
		}
		a.drawPill(inner.X+inner.W-4, y, " + ", a.styles.Surface.Foreground(a.palette.Accent))
		a.registerClick(core.Rect{X: inner.X + inner.W - 4, Y: y, W: 3, H: 1}, func() {
			a.addTerminalTab()
			ctrl.syncTerminalFocus()
		})
		y++
		h--
	}

	bodyRect := core.Rect{X: inner.X, Y: y, W: inner.W, H: h}
	a.paneDescPort().SetPaneBodyRect(wsID, paneID, bodyRect)
	v.contentRect = bodyRect
	if a.paneContentRects != nil {
		a.paneContentRects[paneID] = bodyRect
	}

	if tab == nil {
		a.put(inner.X+1, y+1, max(0, inner.W-2), fitLabel("Terminal not running", max(0, inner.W-2)), a.styles.Muted)
		return
	}

	// Reserve 1 bottom status/search row while Copy Mode / Search / Quick-Hint is active.
	showOverlayBar := v.isActive() && h >= 3
	if showOverlayBar {
		h--
	}
	v.lastViewW = inner.W
	v.lastViewH = h
	v.lastInnerRect = core.Rect{X: inner.X, Y: y, W: inner.W, H: h}

	// Drain bounded PTY output and capture a lock-free VT cell snapshot inside core.
	cacheValid := !v.isActive() &&
		v.width == inner.W &&
		v.height == h &&
		v.palette == a.palette &&
		len(v.cells) == inner.W*h
	res := tab.RenderFrame(core.TermRenderRequest{
		Width:        inner.W,
		Height:       h,
		DrainBytes:   core.TermDrainBudgetBytes,
		CopyActive:   v.isActive(),
		CacheValid:   cacheValid,
		SessionToken: v.sessionToken,
		FeedSeq:      v.feedSeq,
		CachedScroll: v.scroll,
		CachedSBLen:  v.sbLen,
	}, v.snapCells)
	if res.Drained > 0 && ws != nil {
		defer a.termCtrlPort().PublishPaneOutput(wsID, a.curView.TabID, paneID)
	}
	if !res.HasSession {
		if !res.StartingAt.IsZero() {
			if time.Since(res.StartingAt) >= 150*time.Millisecond {
				a.put(inner.X+1, y+1, max(0, inner.W-2), "Starting terminal…", a.styles.Muted)
			}
			return
		}
		msg := "Terminal not running"
		if hdr.ExitErr != nil {
			msg = "Terminal error: " + hdr.ExitErr.Error()
		} else if res.ExitErr != nil {
			msg = "Terminal error: " + res.ExitErr.Error()
		}
		a.put(inner.X+1, y+1, max(0, inner.W-2), a.fit(msg, max(0, inner.W-2)), a.styles.Muted)
		return
	}
	if res.MoreOutput {
		a.moreTermOutput = true
	}

	scrollZero := res.Scroll == 0
	sbLen := res.ScrollbackLen
	topAbs := sbLen - res.Scroll

	if !res.CacheHit {
		snap := res.Snapshot
		v.snapCells = snap.Cells
		need := inner.W * h
		if cap(v.cells) < need {
			v.cells = make([]termCell, need)
		} else {
			v.cells = v.cells[:need]
		}
		var styleCache [4]struct {
			cs    terminal.CellStyle
			st    tcell.Style
			valid bool
		}
		styleCacheNext := 0
		for row := 0; row < h; row++ {
			rowOff := row * inner.W
			absRow := topAbs + row
			matchLo, matchHi := 0, 0
			if v.isActive() && len(v.matches) > 0 {
				matchLo = sort.Search(len(v.matches), func(i int) bool {
					return v.matches[i].AbsRow >= absRow
				})
				matchHi = matchLo
				for matchHi < len(v.matches) && v.matches[matchHi].AbsRow == absRow {
					matchHi++
				}
			}
			for col := 0; col < inner.W; col++ {
				sc := snap.Cells[rowOff+col]
				if sc.Width == 0 {
					v.cells[rowOff+col] = termCell{skip: true}
					continue
				}
				var st tcell.Style
				hit := false
				for ci := range styleCache {
					if styleCache[ci].valid && sc.Style == styleCache[ci].cs {
						st = styleCache[ci].st
						hit = true
						break
					}
				}
				if !hit {
					st = ctrl.termCellStyle(sc.Style)
					styleCache[styleCacheNext].cs = sc.Style
					styleCache[styleCacheNext].st = st
					styleCache[styleCacheNext].valid = true
					styleCacheNext = (styleCacheNext + 1) % len(styleCache)
				}
				if sc.LinkURL != "" {
					st = st.Url(sc.LinkURL)
					if sc.LinkID != "" {
						st = st.UrlId(sc.LinkID)
					}
				}
				if v.isActive() {
					if v.isCellSelected(absRow, col) {
						st = a.styles.Selection
					} else if matchLo < matchHi {
						for mi := matchLo; mi < matchHi; mi++ {
							m := v.matches[mi]
							if col >= m.StartCol && col < m.EndCol {
								if mi == v.matchIdx {
									st = a.styles.AccentPill
								} else {
									st = a.styles.Selection
								}
								break
							}
						}
					}
					if v.mode == termModeCopy && absRow == v.cursorAbsRow &&
						(col == v.cursorCol || (sc.Width == 2 && col+1 == v.cursorCol)) {
						st = a.styles.AccentPill
					}
				}
				v.cells[rowOff+col] = termCell{ch: sc.Content, st: st}
			}
		}
		v.cursorHidden = snap.CursorHidden
		// Track the VT cursor position even while hidden: TUI agents (Pi,
		// Claude Code, Qwen Code, Gemini CLI, ...) hide the hardware cursor
		// and draw their own caret, while the host terminal's IME still
		// anchors its composition / candidate window at the hidden cursor cell.
		v.cursorX = snap.CursorX
		v.cursorY = snap.CursorY
		if !v.cursorHidden {
			v.cursorExplicit = snap.CursorExplicit
			if snap.CursorExplicit {
				v.cursorStyle = termCursorShapeToTcell(snap.CursorShape, snap.CursorBlink)
			} else {
				v.cursorStyle = inputCursorStyle
			}
			curColor := a.defaultCursorColor()
			refBG := a.palette.BG
			if !refBG.IsRGB() && a.palette.ReferenceBG.IsRGB() {
				refBG = a.palette.ReferenceBG
			}
			if refBG.IsRGB() && !a.palette.NoColor {
				if vc := ctrl.termColorToTcell(snap.CursorColor); vc.IsRGB() && colorLuminanceDiff(vc, refBG) >= 40 {
					curColor = vc
				}
			}
			v.cursorColor = curColor
		}
		v.sessionToken = res.SessionToken
		v.feedSeq = snap.FeedSeq
		v.width = inner.W
		v.height = h
		v.scroll = res.Scroll
		v.palette = a.palette
		v.sbLen = sbLen
	}

	// Replay cached cell grid.
	for row := 0; row < h; row++ {
		rowOff := row * inner.W
		for col := 0; col < inner.W; col++ {
			c := v.cells[rowOff+col]
			if c.skip {
				continue
			}
			a.screen.Put(inner.X+col, y+row, c.ch, c.st)
		}
	}

	// Render Quick-Hint labels over visible URL / OSC 8 / file path targets.
	if v.mode == termModeHint {
		for _, hint := range v.hints {
			row := hint.absRow - topAbs
			if row < 0 || row >= h || hint.label == "" {
				continue
			}
			if v.hintInput != "" && !strings.HasPrefix(hint.label, v.hintInput) {
				continue
			}
			col := hint.startCol
			if col < 0 {
				col = 0
			}
			lbl := strings.ToUpper(hint.label)
			st := a.styles.WarningPill
			if hint.kind == termHintFile {
				st = a.styles.AccentPill
			}
			if col+len(lbl) <= inner.W {
				a.put(inner.X+col, y+row, len(lbl), lbl, st)
			}
		}
	}

	if showOverlayBar {
		barY := y + h
		a.fill(core.Rect{X: inner.X, Y: barY, W: inner.W, H: 1}, a.styles.Surface)
		var barText string
		barSt := a.styles.Surface.Foreground(a.palette.Accent)
		switch v.mode {
		case termModeSearch:
			prefix := "/"
			if v.searchBackward {
				prefix = "?"
			}
			matchStat := ""
			if len(v.matches) > 0 {
				matchStat = fmt.Sprintf("  (%d/%d)", v.matchIdx+1, len(v.matches))
			} else if v.searchQuery != "" {
				matchStat = "  (no match)"
			}
			barText = fmt.Sprintf(" %s%s_%s", prefix, v.searchQuery, matchStat)
		case termModeHint:
			barText = fmt.Sprintf(" HINT [%s]: type label to open · Shift+label send to Agent · Esc cancel", strings.ToUpper(v.hintInput))
		default:
			totalRows := max(1, sbLen+h)
			barText = fmt.Sprintf(" COPY %d/%d · hjkl/wb move · v/V/C-v select · y copy · / search · [/] prompt · o hints · q exit",
				v.cursorAbsRow+1, totalRows)
			barSt = a.styles.Surface.Foreground(a.palette.Muted)
		}
		a.put(inner.X, barY, inner.W, fitLabel(barText, inner.W), barSt)
	}

	if focused && !v.isActive() && scrollZero && a.modal == nil && a.formModal == nil {
		if v.cursorX >= 0 && v.cursorX < inner.W && v.cursorY >= 0 && v.cursorY < h {
			x, cy := inner.X+v.cursorX, y+v.cursorY
			if v.cursorHidden {
				a.setIMEAnchor(x, cy)
				return
			}
			codex := det != nil && det.Agent == "codex"
			if det == nil || det.Agent == "" {
				// Process detection can lag behind the first prompt redraw.
				// Ignore completed/error hooks that linger after Codex exits.
				row := v.cells[v.cursorY*inner.W:][:inner.W]
				extCodex := ext != nil && strings.EqualFold(ext.Agent, "codex") &&
					ext.State != "completed" && ext.State != "error"
				codex = extCodex ||
					(v.cursorX >= 2 && row[0].ch == "›" && row[0].st.GetAttributes()&tcell.AttrBold != 0 && row[1].ch == " ")
			}
			if codex && !v.cursorExplicit {
				a.showComposerCursor(x, cy)
			} else {
				a.showInputCursor(x, cy, v.cursorStyle, v.cursorColor)
			}
		}
	}
}

func (c *termController) handleTerminalKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	ws := vs.WS
	if ws == nil || vs.ActivePaneID == 0 {
		return
	}
	paneID := vs.ActivePaneID
	p := vs.ActivePane
	if p == nil {
		return
	}
	if sum, ok := paneQueryPort(a).PaneSummary(paneID); !ok || sum.Kind != core.PaneTerminal {
		return
	}
	tab := paneTerminalPort(p)
	if tab == nil {
		return
	}

	// When the shell has exited, let the user close the pane or restart with a single key.
	if tab.IsDead() {
		switch name {
		case "enter", "escape", "q", "ctrl+d":
			if err := a.termCtrlPort().CloseActiveTerminalTab(paneID); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
			}
		case "r":
			a.termCtrlPort().RestartActiveTerminalTab(paneID)
			a.Toast("Restarted terminal")
		}
		return
	}

	// Route to Copy Mode / Search / Quick-Hint when active.
	if v := c.termView(paneID); v.isActive() {
		c.handleTerminalCopyModeKey(ws, p, tab, v, e, name)
		return
	}

	// Scrollback navigation in terminal (disabled while AltScreen is active).
	switch name {
	case "shift+pageup":
		if tab.ScrollBy(10, true) {
			return
		}
	case "shift+pagedown":
		if tab.ScrollBy(-10, true) {
			return
		}
	}

	// Any interactive key snaps back to live bottom and forwards directly to PTY
	// (or broadcasts across all visible terminal panes in the tab when SyncInput
	// is on and the tab is not zoomed onto a single pane).
	uk, ok := tcellEventToUVKey(e)
	if !ok {
		return
	}
	if !vs.SyncInput || vs.ZoomedPaneID != 0 {
		if tab.IsDead() {
			return
		}
		if !tab.SendKey(uk) {
			a.Toast("Terminal input buffer full — pending input cancelled")
		}
		return
	}
	for _, id := range vs.LeafIDs {
		tp := paneQueryPort(a).WorkspacePane(ws, id)
		if tp == nil {
			continue
		}
		if tt := paneTerminalPort(tp); tt != nil && !tt.IsDead() {
			if !tt.SendKey(uk) {
				a.Toast("Terminal input buffer full — pending input cancelled")
			}
		}
	}
}

func (ctrl *termController) anyWindowFocused() bool {
	a := ctrl.a
	if a.mirror != nil {
		if len(a.mirror.clients) == 0 {
			return false
		}
		for _, c := range a.mirror.clients {
			if c.focused {
				return true
			}
		}
		return false
	}
	return a.windowFocused
}

// syncTerminalFocus delivers DEC ?1004 Focus/Blur notifications whenever focus
// moves into or out of a live terminal session (pane switch, modal open/close,
// terminal tab switch, or outer terminal window focus change).
func (c *termController) syncTerminalFocus() {
	a := c.a
	var desiredTab TerminalTabPort
	var desiredSess any
	if c.anyWindowFocused() && a.focus == FocusTerminal && a.modal == nil && viewSnapPort(a) != nil {
		if p := viewSnapPort(a).ViewSnapshotFor(0, 0).ActivePane; p != nil {
			if tab := paneTerminalPort(p); tab != nil {
				if tok := tab.LiveSessionToken(); tok != nil {
					desiredTab = tab
					desiredSess = tok
				}
			}
		}
	}
	if desiredSess == c.focusedSess {
		return
	}
	if c.focusedSess != nil && c.focusedTab != nil {
		c.focusedTab.BlurSession(c.focusedSess)
	}
	c.focusedTab = desiredTab
	c.focusedSess = desiredSess
	if desiredSess != nil && desiredTab != nil {
		desiredTab.FocusSession(desiredSess)
	}
}
