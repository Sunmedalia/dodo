package tui

import (
	"context"
	"strings"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"github.com/gdamore/tcell/v3"
)

func matchGitHunkForLine(hunks []gitservice.Hunk, oneBasedLine int) (gitservice.Hunk, bool) {
	if len(hunks) == 0 {
		return gitservice.Hunk{}, false
	}
	bestIdx := -1
	bestDist := 1 << 30
	for i, h := range hunks {
		lo := h.NewStart
		hi := h.NewStart + max(1, h.NewCount) - 1
		if oneBasedLine >= lo && oneBasedLine <= hi {
			return h, true
		}
		d := lo - oneBasedLine
		if d < 0 {
			d = oneBasedLine - hi
		}
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	if bestIdx >= 0 && bestDist <= 6 {
		return hunks[bestIdx], true
	}
	return gitservice.Hunk{}, false
}

func (c *diffController) confirmDiscardFile(ws *core.Workspace, v *diffPaneView, f *review.File) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || f == nil || v.mutating {
		return
	}
	if rev.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	gf, ok := rev.GitFileStatus(f.RelPath)
	if ok && gf.Staged() && !gf.Changed() {
		a.Toast("File has only staged changes; press s to unstage first")
		return
	}
	if !ok {
		gf = gitservice.File{Path: f.RelPath, Index: " ", Worktree: "M"}
	}
	detail := "Restore " + f.RelPath + " from index/HEAD (unstaged changes will be lost)"
	if gf.Untracked() {
		detail = "Permanently delete untracked file " + f.RelPath
	}
	a.modalCtrl.openConfirmModal("Discard File Changes?", detail, "Discard "+f.RelPath, func() {
		if v.mutating || rev.Reloading() {
			a.Toast("Another Git operation is already running")
			return
		}
		root := workspaceRootOf(a, ws)
		backend := a.gitStagingPort()
		if backend == nil {
			return
		}
		v.mutating = true
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, diffAsyncTimeout)
			defer cancel()
			err := backend.DiscardFile(ctx, root, gf)
			if err == nil {
				_ = rev.RefreshFromGit(ctx)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				v.mutating = false
				v.rowsValid = false
				if err != nil {
					a.ToastError("Discard failed: " + err.Error())
				} else {
					a.Toast("Discarded " + f.RelPath)
				}
			})
		})
	})
}

func (c *diffController) runReviewMutationAsync(ws *core.Workspace, v *diffPaneView, target *review.File, hunkIdx int, action string) {
	a := c.a
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil || target == nil || v == nil {
		return
	}
	if rev.Reloading() {
		a.Toast("Review baseline is reloading after a branch switch")
		return
	}
	if v.mutating || v.refreshing {
		return
	}
	absPath := target.AbsPath
	fileRev := target.Rev
	startFile, startFilter := v.fileIdx, v.filterQuery
	v.mutating = true
	a.spawnBG(func(bgCtx context.Context) {
		var (
			ok  bool
			err error
		)
		switch action {
		case "a":
			ok, err = rev.AcceptHunkByPath(absPath, fileRev, hunkIdx)
		case "A":
			ok, err = rev.AcceptFileByPath(absPath, fileRev)
		case "u":
			ok, err = rev.UndoAcceptByPath(absPath, fileRev)
		case "r":
			err = rev.RejectHunkByPath(absPath, fileRev, hunkIdx)
			ok = err == nil
		case "R":
			err = rev.RejectFileByPath(absPath, fileRev)
			ok = err == nil
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			v.mutating = false
			v.rowsValid = false
			if err != nil {
				switch action {
				case "a", "A":
					a.Toast("Accept failed: " + err.Error())
				case "u":
					a.Toast("Undo accept failed: " + err.Error())
				default:
					a.Toast("Reject failed: " + err.Error())
				}
				return
			}
			if ok && (action == "a" || action == "r") && v.fileIdx == startFile && v.filterQuery == startFilter && v.hunkIdx == hunkIdx {
				// A resolved hunk disappears. Its successor takes the same index.
				files := filterReviewFiles(rev.Files(), startFilter)
				if startFile < len(files) && startFile >= 0 && files[startFile].AbsPath == absPath && hunkIdx >= len(files[startFile].Hunks) {
					if startFile+1 < len(files) {
						v.fileIdx++
					}
					v.hunkIdx = 0
				} else if startFile >= len(files) || startFile < 0 || files[startFile].AbsPath != absPath {
					v.hunkIdx = 0
				}
				v.followHunk = true
				v.horizScroll = 0
			}
			switch action {
			case "a":
				if ok {
					a.Toast("Accepted hunk (u to undo)")
				}
			case "A":
				if ok {
					a.Toast("Accepted file")
					v.hunkIdx = 0
					v.scroll = 0
					v.horizScroll = 0
				}
			case "u":
				if ok {
					a.Toast("Undid last accept")
				} else {
					a.Toast("Nothing to undo for this file")
				}
			case "r":
				a.Toast("Rejected hunk (restored on disk)")
			case "R":
				a.Toast("Rejected file (restored on disk)")
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		})
	})
}

func (c *diffController) hasRefreshingDiff() bool {
	for _, dv := range c.views {
		if dv != nil && (dv.refreshing || dv.mutating) {
			return true
		}
	}
	return false
}

func (c *diffController) setWorkbenchTab(ws *core.Workspace, v *diffPaneView, tab gitWorkbenchTab) {
	a := c.a
	if v == nil {
		return
	}
	v.tab = tab
	switch tab {
	case gitTabHistory:
		a.gitCtrl.ensureGitHistory(ws, v)
	case gitTabPRs:
		a.gitCtrl.ensurePR(ws, v)
	case gitTabIssues:
		a.gitCtrl.ensureIssues(ws, v)
	}
}

func (c *diffController) handleDiffKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	ws := vs.WS
	rev := workspaceReviewPort(ws)
	if ws == nil || rev == nil {
		return
	}
	if vs.ActivePane == nil || vs.ActivePaneID <= 0 {
		return
	}
	v := a.diffView(vs.ActivePaneID)

	// Route non-Changes tabs first.
	switch v.tab {
	case gitTabHistory:
		a.gitCtrl.handleGitHistoryKey(ws, v, e, name)
		return
	case gitTabPRs:
		a.gitCtrl.handlePRKey(ws, v, e, name)
		return
	case gitTabIssues:
		a.gitCtrl.handleIssuesKey(ws, v, e, name)
		return
	}

	// Active filter input inside Changes tab.
	if v.filterActive {
		switch name {
		case "escape":
			v.filterActive = false
			v.filterQuery = ""
			v.filterInput.Clear()
			v.fileIdx = 0
			v.fileScroll = 0
		case "enter":
			v.filterActive = false
			v.filterQuery = strings.TrimSpace(v.filterInput.Value())
			v.fileIdx = 0
			v.fileScroll = 0
		default:
			if handled, changed := v.filterInput.HandleKey(e, name); handled && changed {
				v.filterQuery = strings.TrimSpace(v.filterInput.Value())
				v.fileIdx = 0
				v.fileScroll = 0
			}
		}
		return
	}

	// Global tab switchers & bare-rune actions inside Changes tab (never match Ctrl/Alt chords).
	if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "1":
			c.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			c.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3", "p":
			c.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4", "i":
			c.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			c.setWorkbenchTab(ws, v, gitWorkbenchTab((int(v.tab)+3)%4))
			return
		case "]":
			c.setWorkbenchTab(ws, v, gitWorkbenchTab((int(v.tab)+1)%4))
			return
		case "/":
			v.filterActive = true
			v.filterInput.SetValue(v.filterQuery)
			return
		case "c":
			a.gitCtrl.openCommitModal(ws)
			return
		case "f":
			a.gitCtrl.runGitSyncOp(ws, "fetch")
			return
		case "P":
			a.gitCtrl.runGitSyncOp(ws, "push")
			return
		case "F":
			a.gitCtrl.runGitSyncOp(ws, "pull")
			return
		case "z":
			a.gitCtrl.openStashPushModal(ws)
			return
		}
	}

	if name == "g" && e.Str() == "g" {
		c.refreshDiffAsync(ws, v)
		return
	}
	files := filterReviewFiles(rev.Files(), v.filterQuery)
	if name == "escape" {
		if v.filterQuery != "" {
			v.filterQuery = ""
			v.filterInput.Clear()
			v.fileIdx = 0
			return
		}
		if !v.focusFiles && len(files) > 0 {
			v.focusFiles = true
			return
		}
		a.focusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return
	}
	if len(files) == 0 {
		return
	}
	// Always clamp indices before acting so background refreshes cannot trigger out-of-bounds panics.
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx >= len(files[v.fileIdx].Hunks) {
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
	}

	switch name {
	case "tab":
		v.focusFiles = !v.focusFiles
	case "backspace":
		if !v.focusFiles {
			v.focusFiles = true
		}
	case "h", "left":
		if !v.focusFiles {
			if !v.wrap && v.horizScroll > 0 {
				v.horizScroll = max(0, v.horizScroll-4)
			} else {
				v.focusFiles = true
			}
		}
	case "l", "right":
		if v.focusFiles {
			v.focusFiles = false
		} else if !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+4)
		}
	case "shift+left":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = max(0, v.horizScroll-12)
		}
	case "shift+right":
		if !v.focusFiles && !v.wrap {
			v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
		}
	case "0":
		if !v.focusFiles {
			v.horizScroll = 0
		}
	case "w":
		v.wrap = !v.wrap
		v.horizScroll = 0
		v.rowsValid = false
		if v.wrap {
			a.Toast("Diff: Soft wrap on")
		} else {
			a.Toast("Diff: Soft wrap off")
		}
	case "v":
		v.sideBySide = !v.splitAt(v.diffRect.W)
		v.manualSplit = true
		v.rowsValid = false
	case "j", "down":
		if v.focusFiles {
			if v.fileIdx+1 < len(files) {
				v.fileIdx++
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else {
			v.scroll++
		}
	case "k", "up":
		if v.focusFiles {
			if v.fileIdx > 0 {
				v.fileIdx--
				v.followFiles = true
				v.hunkIdx = 0
				v.scroll = 0
				v.horizScroll = 0
			}
		} else if v.scroll > 0 {
			v.scroll--
		}
	case "pagedown", "ctrl+d":
		if v.focusFiles {
			v.fileIdx = min(len(files)-1, v.fileIdx+10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll += 12
		}
	case "pageup", "ctrl+u":
		if v.focusFiles {
			v.fileIdx = max(0, v.fileIdx-10)
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
		} else {
			v.scroll = max(0, v.scroll-12)
		}
	case "enter":
		if v.focusFiles {
			v.focusFiles = false
		}
	case "n":
		if e.Str() == "N" { // normalizeKey lowercases runes; N steps back
			c.prevDiffHunk(v, files)
			return
		}
		if v.fileIdx < len(files) && v.hunkIdx+1 < len(files[v.fileIdx].Hunks) {
			v.hunkIdx++
			v.followHunk = true
		} else if v.fileIdx+1 < len(files) {
			v.fileIdx++
			v.followFiles = true
			v.hunkIdx = 0
			v.scroll = 0
			v.horizScroll = 0
			v.followHunk = true
		}
	case "shift+n":
		c.prevDiffHunk(v, files)
	case "o":
		if v.fileIdx >= 0 && v.fileIdx < len(files) {
			targetFile := files[v.fileIdx]
			rel := targetFile.RelPath
			targetLine := 0
			if v.hunkIdx >= 0 && v.hunkIdx < len(targetFile.Hunks) {
				targetLine = max(0, targetFile.Hunks[v.hunkIdx].CurrStartLine)
			}
			fp := a.focusKind(core.PaneFiles)
			if fp != nil {
				fc := paneFilesCtrl(ws, fp)
				fpID := a.paneDesc(fp).ID
				fv := a.filesView(fpID)
				a.focus = FocusFiles
				a.recordMRUFile(workspaceRootOf(a, ws), rel)
				a.filesCtrl.openFileAsync(fc, fpID, rel, func() {
					fv.focusTree = false
					fv.codeLine = targetLine
					fv.codeScroll = max(0, targetLine-3)
					fv.followCode = true
					fv.horizScroll = 0
					fv.selAnchor = -1
				})
			}
		}
	default:
		if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			return
		}
		switch e.Str() {
		case "H":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = max(0, v.horizScroll-12)
			}
			return
		case "L":
			if !v.focusFiles && !v.wrap {
				v.horizScroll = min(v.maxHorizScroll, v.horizScroll+12)
			}
			return
		case "s":
			c.toggleStageFileAsync(ws, v, files[v.fileIdx])
			return
		case "S":
			c.stageHunkAsync(ws, v, files[v.fileIdx], v.hunkIdx)
			return
		case "x":
			c.confirmDiscardFile(ws, v, files[v.fileIdx])
			return
		case "a", "A", "r", "R", "u":
			c.runReviewMutationAsync(ws, v, files[v.fileIdx], v.hunkIdx, e.Str())
			return
		}
	}
}

func (c *diffController) prevDiffHunk(v *diffPaneView, files []*review.File) {
	if len(files) == 0 {
		return
	}
	if v.fileIdx >= len(files) {
		v.fileIdx = len(files) - 1
	}
	if v.fileIdx < 0 {
		v.fileIdx = 0
	}
	if v.hunkIdx > 0 {
		v.hunkIdx--
		v.followHunk = true
	} else if v.fileIdx > 0 {
		v.fileIdx--
		v.followFiles = true
		v.hunkIdx = max(0, len(files[v.fileIdx].Hunks)-1)
		v.scroll = 0
		v.horizScroll = 0
		v.followHunk = true
	}
}

func (v *diffPaneView) splitAt(width int) bool {
	return v.sideBySide && (width >= 76 || v.manualSplit && width >= 40)
}
