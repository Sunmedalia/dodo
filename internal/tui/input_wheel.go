package tui

import (
	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

func (a *App) focusSidebar() {
	a.focus = FocusSidebar
	a.syncTerminalFocus()
}

func (a *App) handleMouseWheel(x, y int, btns tcell.ButtonMask, mods tcell.ModMask) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	shiftHeld := mods&tcell.ModShift != 0
	var delta int
	var uvWheel uv.MouseButton
	switch {
	case btns&tcell.WheelUp != 0:
		delta = -3
		uvWheel = uv.MouseWheelUp
	case btns&tcell.WheelDown != 0:
		delta = 3
		uvWheel = uv.MouseWheelDown
	case btns&tcell.WheelLeft != 0:
		uvWheel = uv.MouseWheelLeft
	case btns&tcell.WheelRight != 0:
		uvWheel = uv.MouseWheelRight
	default:
		return
	}

	if a.sidebarRect.W > 0 && a.sidebarRect.Contains(x, y) && delta != 0 {
		maxScroll := max(0, a.sidebarTotalRows-max(1, a.sidebarListRect.H))
		if maxScroll > 0 {
			step := 2
			if delta < 0 {
				step = -2
			}
			a.sidebarScroll = max(0, min(maxScroll, a.sidebarScroll+step))
			a.sidebarFollowCursor = false
		}
		return
	}

	wc := PaneWheelContext{
		Delta:     delta,
		X:         x,
		Y:         y,
		ShiftHeld: shiftHeld,
		Mods:      mods,
		UVWheel:   uvWheel,
	}
	for _, id := range vs.LeafIDs {
		p := a.workspaceQueryPort().WorkspacePane(ws, id)
		if p == nil || !a.paneRect(p).Contains(x, y) {
			continue
		}
		if ctrl := a.paneController(p.Kind); ctrl != nil {
			ctrl.HandleWheel(a, ws, p, wc)
		}
		return
	}
}

func handleAgentWheel(a *App, p *core.Pane, w PaneWheelContext) {
	delta, x, y := w.Delta, w.X, w.Y
	if delta == 0 {
		return
	}
	v := a.agentView(p.ID)
	if v.histSearchActive && len(v.histSearchHits) > 0 && v.histSearchRect.Contains(x, y) {
		if delta < 0 && v.histSearchIdx > 0 {
			v.histSearchIdx--
		} else if delta > 0 && v.histSearchIdx+1 < len(v.histSearchHits) {
			v.histSearchIdx++
		}
		return
	}
	if v.acMode != "" && len(v.acItems) > 0 && v.acRect.Contains(x, y) {
		if delta < 0 && v.acIdx > 0 {
			v.acIdx--
		} else if delta > 0 && v.acIdx+1 < len(v.acItems) {
			v.acIdx++
		}
		return
	}
	if v.pastePreviewRect.Contains(x, y) && v.pastePreviewID != 0 {
		if ch := v.pastedChunkByID(v.pastePreviewID); ch != nil {
			bodyW := max(8, v.pastePreviewRect.W-4)
			bodyH := max(1, v.pastePreviewRect.H-3)
			lines, _ := wrapPastePreviewVisualLines(ch.Content, bodyW, bodyH)
			maxScroll := max(0, len(lines)-bodyH)
			step := 2
			if delta < 0 {
				step = -2
			}
			v.pastePreviewScroll = max(0, min(maxScroll, v.pastePreviewScroll+step))
			return
		}
	}
	if v.inputAreaRect.Contains(x, y) {
		lines, _, _ := v.wrapComposerCached(max(1, v.composerWidth))
		maxScroll := max(0, len(lines)-v.visibleInputRows())
		if maxScroll > 0 {
			step := 1
			if delta < 0 {
				step = -1
			}
			v.inputScroll = max(0, min(maxScroll, v.inputScroll+step))
			v.inputScrollManual = true
			return
		}
	}
	v.scrollBy(-delta) // wheel up -> increase scroll offset from bottom
}

func handleTermWheel(a *App, p *core.Pane, w PaneWheelContext) {
	delta, x, y := w.Delta, w.X, w.Y
	t := p.ActiveTerminal()
	if t == nil {
		return
	}
	r := a.paneContentRect(p)
	t.VTMu.Lock()
	if t.Session == nil {
		t.VTMu.Unlock()
		return
	}
	if t.Session.MouseReporting && !w.ShiftHeld && r.Contains(x, y) {
		t.Session.Mouse(uv.MouseWheelEvent{
			X:      x - r.X,
			Y:      y - r.Y,
			Button: w.UVWheel,
			Mod:    tcellMouseModsToUV(w.Mods),
		})
		t.VTMu.Unlock()
		return
	}
	if t.Session.AltScreen {
		if t.Session.AltScroll && delta != 0 {
			key := uv.KeyUp
			if delta > 0 {
				key = uv.KeyDown
			}
			for range 3 {
				t.Session.Key(uv.Key{Code: key})
			}
		}
		t.VTMu.Unlock()
		return
	}
	if delta != 0 {
		sbLen := t.Session.VT.ScrollbackLen()
		t.Scroll = max(0, min(sbLen, t.Scroll-delta))
	}
	t.VTMu.Unlock()
}

func handleDiffWheel(a *App, p *core.Pane, w PaneWheelContext) {
	delta, x, y := w.Delta, w.X, w.Y
	if delta == 0 {
		return
	}
	dv := a.diffView(p.ID)
	switch dv.tab {
	case gitTabPRs:
		if dv.prListRect.Contains(x, y) {
			dv.prListManualScroll = true
			dv.prListScroll = max(0, dv.prListScroll+delta)
		} else if dv.prShowDiff {
			dv.prDiffScroll = max(0, dv.prDiffScroll+delta)
		} else {
			dv.prScroll = max(0, dv.prScroll+delta)
		}
	case gitTabIssues:
		if dv.issueListRect.Contains(x, y) {
			dv.issueListManualScroll = true
			dv.issueListScroll = max(0, dv.issueListScroll+delta)
		} else {
			dv.issueScroll = max(0, dv.issueScroll+delta)
		}
	case gitTabHistory:
		switch {
		case dv.histDiffRect.Contains(x, y):
			dv.histDiffScr = max(0, dv.histDiffScr+delta)
		case dv.histFilesRect.Contains(x, y):
			dv.histFileManualScr = true
			dv.histFileScr = max(0, dv.histFileScr+delta)
		default:
			switch dv.histSub {
			case historySubBranches:
				dv.histBranchManualScr = true
				dv.histBranchScr = max(0, dv.histBranchScr+delta)
			case historySubStashes:
				dv.histStashManualScr = true
				dv.histStashScr = max(0, dv.histStashScr+delta)
			default:
				dv.histCommitManualScr = true
				dv.histCommitScr = max(0, dv.histCommitScr+delta)
			}
		}
	default:
		if dv.fileRect.Contains(x, y) || (dv.diffRect.W == 0 && dv.focusFiles) {
			dv.followFiles = false
			dv.fileScroll = max(0, dv.fileScroll+delta)
		} else {
			dv.scroll = max(0, dv.scroll+delta)
		}
	}
}

func handleFilesWheel(a *App, ws *core.Workspace, p *core.Pane, w PaneWheelContext) {
	delta, x, y := w.Delta, w.X, w.Y
	if delta == 0 {
		return
	}
	fv := a.filesView(p.ID)
	scrollTree := fv.focusTree
	if fv.treeRect.Contains(x, y) {
		scrollTree = true
	} else if fv.codeRect.Contains(x, y) {
		scrollTree = false
	}
	if scrollTree {
		fv.followTree = false
		fv.treeScroll = max(0, fv.treeScroll+delta)
	} else if fc := paneFilesCtrl(ws, p); fc != nil && isMarkdownFile(fc.Snapshot().RelPath) && !fv.mdRawMode {
		fv.mdScroll = max(0, fv.mdScroll+delta)
	} else {
		fv.followCode = false
		fv.codeScroll = max(0, fv.codeScroll+delta)
	}
}

func handleConfigWheel(a *App, p *core.Pane, w PaneWheelContext) {
	if w.Delta == 0 {
		return
	}
	cv := a.configView(p.ID)
	cur := cv.current()
	cur.selected = max(0, cur.selected+w.Delta)
	a.syncConfigHighlight(cv, p.ID)
}

func handleInboxWheel(a *App, p *core.Pane, w PaneWheelContext) {
	if w.Delta == 0 {
		return
	}
	iv := a.inboxView(p.ID)
	if iv.detailID != 0 {
		iv.detailScroll = max(0, iv.detailScroll+w.Delta)
	} else {
		filtered := filterInboxMessages(a.inboxAllNewestFirst(), iv.filterKind, iv.search)
		iv.syncSelection(filtered)
		step := 1
		if w.Delta < 0 {
			step = -1
		}
		iv.setSelectedIndex(filtered, iv.selected+step)
	}
}

func handleGroupWheel(a *App, p *core.Pane, w PaneWheelContext) {
	delta, x, y := w.Delta, w.X, w.Y
	if delta == 0 {
		return
	}
	gv := a.groupView(p.ID)
	if gv.histSearchActive && gv.histSearchRect.Contains(x, y) {
		if delta < 0 && gv.histSearchIdx > 0 {
			gv.histSearchIdx--
		} else if delta > 0 && gv.histSearchIdx+1 < len(gv.histSearchHits) {
			gv.histSearchIdx++
		}
		return
	}
	if gv.acRect.Contains(x, y) && len(gv.acItems) > 0 {
		if delta < 0 {
			gv.acIdx = max(0, gv.acIdx-1)
		} else {
			gv.acIdx = min(len(gv.acItems)-1, gv.acIdx+1)
		}
		return
	}
	if gv.pastePreviewRect.Contains(x, y) && gv.pastePreviewID != 0 {
		if ch := gv.pastedChunkByID(gv.pastePreviewID); ch != nil {
			bodyW := max(8, gv.pastePreviewRect.W-4)
			bodyH := max(1, gv.pastePreviewRect.H-3)
			lines, _ := wrapPastePreviewVisualLines(ch.Content, bodyW, bodyH)
			maxScroll := max(0, len(lines)-bodyH)
			step := 2
			if delta < 0 {
				step = -2
			}
			gv.pastePreviewScroll = max(0, min(maxScroll, gv.pastePreviewScroll+step))
			return
		}
	}
	if gv.inputAreaRect.Contains(x, y) {
		lines, _, _ := wrapComposerLines(gv.input, gv.cursor, max(1, gv.composerWidth))
		maxScroll := max(0, len(lines)-gv.visibleInputRows())
		if maxScroll > 0 {
			step := 1
			if delta < 0 {
				step = -1
			}
			gv.inputScroll = max(0, min(maxScroll, gv.inputScroll+step))
			gv.inputScrollManual = true
			return
		}
	}
	if gv.railRect.H > 1 && gv.railRect.Contains(x, y) {
		maxScroll := max(0, gv.railTotalH-gv.railViewH)
		gv.railScroll = max(0, min(maxScroll, gv.railScroll+delta))
		return
	}
	if gv.logRect.Contains(x, y) {
		gv.scrollLines = max(0, gv.scrollLines-delta)
	}
}
