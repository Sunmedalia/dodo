package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *gitController) handleFormModalMouse(e *tcell.EventMouse, pressed bool) bool {
	a := c.a
	fm := a.formModal
	if fm == nil {
		return false
	}
	mx, my := e.Position()
	if !pressed {
		btns := e.Buttons()
		if btns&(tcell.WheelUp|tcell.WheelDown) != 0 {
			step := 3
			if btns&tcell.WheelUp != 0 {
				step = -3
			}
			for i := range fm.Fields {
				f := &fm.Fields[i]
				if f.Kind == FormFieldMultiline && f.rect.Contains(mx, my) {
					w := f.mlWrapW
					if w < 4 {
						w = max(4, f.rect.W-2)
					}
					vlines, _, _ := wrapComposerVisualLines(f.mlRunes, f.mlCursor, w)
					maxScroll := max(0, len(vlines)-max(1, f.mlViewH))
					next := max(0, min(maxScroll, f.mlScroll+step))
					if next != f.mlScroll {
						f.mlScroll = next
						f.mlScrollManual = true
						return true
					}
					return false
				}
			}
			if len(fm.Fields) > 0 && (fm.firstField > 0 || fm.Fields[len(fm.Fields)-1].rect.H == 0) {
				if step > 0 {
					fm.FocusIdx = min(len(fm.Fields)-1, fm.FocusIdx+1)
				} else {
					fm.FocusIdx = max(0, fm.FocusIdx-1)
				}
				return true
			}
		}
		return false
	}
	if !fm.rect.Contains(mx, my) {
		c.closeFormModal()
		return true
	}
	if fm.submitRect.Contains(mx, my) {
		c.submitFormModal()
		return true
	}
	if fm.cancelRect.Contains(mx, my) {
		c.closeFormModal()
		return true
	}
	for i := range fm.ExtraButtons {
		if fm.ExtraButtons[i].rect.Contains(mx, my) {
			if fm.ExtraButtons[i].Action != nil {
				fm.ExtraButtons[i].Action(fm)
			}
			return true
		}
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.rect.Contains(mx, my) {
			fm.FocusIdx = i
			if f.picker {
				a.pickFormOption(fm, f)
				return true
			}
			switch f.Kind {
			case FormFieldToggle:
				f.BoolVal = !f.BoolVal
			case FormFieldSelect:
				if len(f.Options) > 0 {
					f.SelectIdx = (f.SelectIdx + 1) % len(f.Options)
				}
			case FormFieldMultiline:
				w := f.mlWrapW
				if w < 4 {
					w = max(4, f.rect.W-2)
				}
				vlines, _, _ := wrapComposerVisualLines(f.mlRunes, f.mlCursor, w)
				// Click on scrollbar column scrolls proportionally.
				if f.mlHasSB && mx >= f.rect.X+f.rect.W-1 && f.rect.H > 0 {
					maxScroll := max(0, len(vlines)-max(1, f.mlViewH))
					if f.rect.H == 1 {
						f.mlScroll = 0
					} else {
						rel := max(0, min(f.rect.H-1, my-f.rect.Y))
						f.mlScroll = (rel * maxScroll) / (f.rect.H - 1)
					}
					f.mlScrollManual = true
					return true
				}
				targetRow := max(0, min(len(vlines)-1, f.mlScroll+(my-f.rect.Y)))
				targetCol := max(0, mx-(f.rect.X+1))
				tl := vlines[targetRow]
				bestRune := tl.endRune
				if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune && len(tl.clusters) > 0 {
					bestRune = tl.clusters[len(tl.clusters)-1].startRune
				}
				for _, cl := range tl.clusters {
					if targetCol <= cl.colStart || targetCol < cl.colStart+cl.width {
						bestRune = cl.startRune
						break
					}
				}
				f.mlCursor = snapGraphemeBoundary(f.mlRunes, bestRune)
				f.mlDesiredCol = -1
			}
			return true
		}
	}
	return true
}

func (c *gitController) drawFormModal(screenW, screenH int) {
	a := c.a
	fm := a.formModal
	if fm == nil || screenW < 20 || screenH < 10 {
		return
	}
	for i := range fm.Fields {
		fm.Fields[i].rect = core.Rect{}
	}
	for i := range fm.ExtraButtons {
		fm.ExtraButtons[i].rect = core.Rect{}
	}
	fm.submitRect = core.Rect{}
	fm.cancelRect = core.Rect{}
	w := min(78, max(40, screenW-10))
	if fm.Wide {
		w = min(108, max(44, screenW-4))
	}
	if w > screenW-2 {
		w = max(18, screenW-2)
	}
	if w > screenW {
		w = screenW
	}
	subtitle := fm.Subtitle
	if fm.SubtitleFn != nil {
		subtitle = fm.SubtitleFn(fm)
	}
	// Calculate height from fixed fields first, then allocate rows to multiline fields
	// so trailing controls (e.g. Draft / Amend toggles) are never clipped on small screens.
	fixedH := 0
	if subtitle != "" {
		fixedH++
	}
	multiCount := 0
	for _, f := range fm.Fields {
		if f.Kind == FormFieldMultiline {
			multiCount++
			fixedH += 2 // label + spacing row
		} else {
			fixedH += 2
		}
	}
	if fm.errMsg != "" {
		fixedH++
	}
	multiRows := 5
	if multiCount > 0 {
		availForMulti := screenH - 2 - (fixedH + 5)
		if fm.FillHeight {
			if screenH >= 12 {
				availForMulti = screenH - 6 - (fixedH + 5)
			}
			multiRows = max(5, availForMulti/multiCount)
		} else if per := availForMulti / multiCount; per < multiRows {
			multiRows = max(2, per)
		}
	}
	bodyH := fixedH + multiCount*multiRows
	h := min(screenH-2, max(10, bodyH+5))
	x := max(0, (screenW-w)/2)
	y := max(0, (screenH-h)/3)
	if fm.FillHeight {
		y = max(1, (screenH-h)/2)
	}
	r := core.Rect{X: x, Y: y, W: w, H: h}
	fm.rect = r

	a.fill(r, a.styles.Raised)
	inner := a.drawPaneFrame(r, fm.Title, "Ctrl+S · Esc", a.styles.Muted, true, 0)

	iy := inner.Y
	ix := inner.X + 1
	iw := max(4, inner.W-2)
	maxY := inner.Y + inner.H - 2

	if subtitle != "" && iy < maxY {
		a.put(ix, iy, iw, a.fit(subtitle, iw), a.styles.Surface.Foreground(a.palette.Muted))
		iy++
	}

	curX, curY := -1, -1
	if multiCount == 0 {
		count := max(1, (maxY-iy)/2)
		fm.firstField = max(0, min(fm.firstField, len(fm.Fields)-count))
		fm.firstField = max(0, min(fm.FocusIdx, max(fm.firstField, fm.FocusIdx-count+1)))
	}
	for i := fm.firstField; i < len(fm.Fields); i++ {
		if iy >= maxY {
			break
		}
		f := &fm.Fields[i]
		focused := i == fm.FocusIdx
		lblSt := a.styles.Surface.Foreground(a.palette.Muted)
		if focused {
			lblSt = a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
		}
		lbl := f.Label
		if f.Required {
			lbl += " *"
		}

		if f.picker {
			if f.loading {
				lbl += " (loading…)"
			} else if f.Kind == FormFieldText && len(f.Options) <= 1 {
				lbl += " (enter ID or use default)"
			}
			a.put(ix, iy, iw, a.fit(a.cleanASCII(lbl), iw), lblSt)
			if iy+1 >= maxY {
				break
			}
			f.rect = core.Rect{X: ix, Y: iy, W: iw, H: 2}
			iy++
			st := a.styles.Base
			if focused {
				st = a.styles.Selection
			}
			a.fill(core.Rect{X: ix, Y: iy, W: iw, H: 1}, st)
			if f.Kind == FormFieldText {
				cx := f.input.Render(a, ix+1, iy, max(1, iw-5), st, st.Foreground(a.palette.Muted), f.Placeholder, false)
				if focused {
					curX, curY = cx, iy
				}
			} else {
				a.put(ix+1, iy, iw-4, a.fit(f.TextValue(), iw-4), st)
			}
			a.put(ix+iw-2, iy, 1, a.caretDown(), st.Foreground(a.palette.Accent))
			iy++
			continue
		}
		switch f.Kind {
		case FormFieldText:
			a.put(ix, iy, iw, a.fit(lbl, iw), lblSt)
			iy++
			if iy >= maxY {
				break
			}
			fieldR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = fieldR
			boxSt := a.styles.Base
			if focused {
				boxSt = a.styles.Raised
			}
			a.fill(fieldR, boxSt)
			cx := f.input.Render(a, ix+1, iy, max(1, iw-2), boxSt, boxSt.Foreground(a.palette.Disabled), f.Placeholder, false)
			if focused {
				curX, curY = cx, iy
			}
			iy++
		case FormFieldMultiline:
			hdr := lbl + " (Enter newline · Ctrl+S submit)"
			if fm.FillHeight && len(fm.Fields) == 1 {
				hdr = lbl + " (Enter newline · Tab indent · Ctrl+S save)"
			}
			a.put(ix, iy, iw, a.fit(hdr, iw), lblSt)
			iy++
			avail := min(multiRows, maxY-iy)
			if avail < 1 {
				break
			}
			fieldR := core.Rect{X: ix, Y: iy, W: iw, H: avail}
			f.rect = fieldR
			f.mlViewH = avail
			boxSt := a.styles.Base
			if focused {
				boxSt = a.styles.Raised
			}
			a.fill(fieldR, boxSt)
			bodyW := max(4, iw-2)
			vlines, curRow, curCol := wrapComposerVisualLines(f.mlRunes, f.mlCursor, bodyW)
			hasSB := len(vlines) > avail && iw > 10
			if hasSB {
				bodyW = max(4, iw-3)
				vlines, curRow, curCol = wrapComposerVisualLines(f.mlRunes, f.mlCursor, bodyW)
			}
			f.mlWrapW = bodyW
			f.mlHasSB = hasSB
			maxScroll := max(0, len(vlines)-avail)
			if !f.mlScrollManual {
				f.mlScroll = max(curRow-avail+1, min(f.mlScroll, curRow))
			}
			f.mlScroll = max(0, min(maxScroll, f.mlScroll))
			if len(f.mlRunes) == 0 && f.Placeholder != "" {
				a.put(ix+1, iy, bodyW, a.fit(f.Placeholder, bodyW), boxSt.Foreground(a.palette.Disabled))
				if focused {
					curX, curY = ix+1, iy
				}
			} else {
				for row := 0; row < avail && f.mlScroll+row < len(vlines); row++ {
					li := f.mlScroll + row
					a.put(ix+1, iy+row, bodyW, vlines[li].text, boxSt)
				}
				if focused && curRow >= f.mlScroll && curRow < f.mlScroll+avail {
					curX = min(ix+iw-1, ix+1+min(bodyW, curCol))
					curY = iy + curRow - f.mlScroll
				}
			}
			if hasSB {
				a.drawScrollbar(ix+iw-1, iy, avail, len(vlines), f.mlScroll, avail)
			}
			iy += avail + 1
		case FormFieldToggle:
			box := "[ ]"
			if f.BoolVal {
				box = "[x]"
			}
			rowR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = rowR
			st := a.styles.Surface
			if focused {
				st = a.styles.Selection.Bold(true)
				a.fill(rowR, st)
			}
			a.put(ix+1, iy, max(1, iw-2), a.fit(box+" "+f.Label, max(1, iw-2)), st)
			iy += 2
		case FormFieldSelect:
			a.put(ix, iy, iw, a.fit(lbl, iw), lblSt)
			iy++
			if iy >= maxY {
				break
			}
			rowR := core.Rect{X: ix, Y: iy, W: iw, H: 1}
			f.rect = rowR
			a.fill(rowR, a.styles.Base)
			px := ix + 1
			// Long model IDs and effort lists must keep the selection visible.
			total := 0
			for _, opt := range f.Options {
				total += displayWidth(opt) + 3
			}
			if total > iw && f.SelectIdx >= 0 && f.SelectIdx < len(f.Options) {
				selected := fmt.Sprintf("< %s  %d/%d >", a.fit(f.Options[f.SelectIdx], max(1, iw-13)), f.SelectIdx+1, len(f.Options))
				a.put(px, iy, iw-1, a.fit(selected, iw-1), a.styles.Selection.Bold(focused))
				iy++
				continue
			}
			for oi, opt := range f.Options {
				st := a.styles.Base.Foreground(a.palette.Muted)
				if oi == f.SelectIdx {
					if focused {
						st = a.styles.AccentPill
					} else {
						st = a.styles.Selection.Bold(true)
					}
				}
				olbl := " " + opt + " "
				if px+displayWidth(olbl) > ix+iw {
					break
				}
				px += a.drawPill(px, iy, olbl, st) + 1
			}
			iy++
		}
	}

	if fm.errMsg != "" && r.Y+r.H-3 > r.Y {
		a.put(ix, r.Y+r.H-3, iw, a.fit(a.warnGlyph()+" "+fm.errMsg, iw), a.styles.Danger)
	}

	// Footer row with clickable Submit / Cancel buttons and shortcut hint
	btnY := r.Y + r.H - 2
	maxBtnX := r.X + r.W - 2
	subLbl := " " + fm.SubmitLabel + " (Ctrl+S) "
	if ix+displayWidth(subLbl) > maxBtnX {
		subLbl = " " + fm.SubmitLabel + " "
	}
	subLbl = a.fit(subLbl, max(1, maxBtnX-ix))
	sw := a.drawPill(ix, btnY, subLbl, a.styles.AccentPill)
	fm.submitRect = core.Rect{X: ix, Y: btnY, W: sw, H: 1}
	btnX := ix + sw + 2
	for i := range fm.ExtraButtons {
		eb := &fm.ExtraButtons[i]
		ebLbl := a.fit(eb.Label, max(1, maxBtnX-btnX))
		if btnX >= maxBtnX || displayWidth(ebLbl) <= 0 {
			continue
		}
		ew := a.drawPill(btnX, btnY, ebLbl, eb.Style)
		eb.rect = core.Rect{X: btnX, Y: btnY, W: ew, H: 1}
		btnX += ew + 1
	}
	cxBtn := btnX
	if len(fm.ExtraButtons) > 0 {
		cxBtn = btnX + 1
	}
	canLbl := " Cancel (Esc) "
	if cxBtn+displayWidth(canLbl) > maxBtnX {
		canLbl = " Cancel "
	}
	cw := 0
	if cxBtn < maxBtnX {
		canLbl = a.fit(canLbl, maxBtnX-cxBtn)
		cw = a.drawPill(cxBtn, btnY, canLbl, a.styles.Raised.Foreground(a.palette.Muted))
		fm.cancelRect = core.Rect{X: cxBtn, Y: btnY, W: cw, H: 1}
	}
	if hintX := cxBtn + cw + 2; hintX < maxBtnX {
		hintText := fm.Hint
		if hintText == "" {
			hintText = "Tab next · Shift+Tab prev · Ctrl+S submit"
		}
		hint := a.cleanASCII(hintText)
		if displayWidth(hint) > maxBtnX-hintX {
			if fm.Hint == "" {
				hint = a.cleanASCII("Tab next · Shift+Tab prev")
			} else {
				hint = a.fit(hint, maxBtnX-hintX)
			}
		}
		if displayWidth(hint) <= maxBtnX-hintX {
			a.put(hintX, btnY, maxBtnX-hintX, hint, a.styles.Surface.Foreground(a.palette.Disabled))
		}
	}

	if curX >= 0 && curY >= 0 && a.screen != nil {
		a.screen.ShowCursor(curX, curY)
	}
}

// runCheckoutOpAsync runs an operation that may change HEAD or the working tree
// inside BeginCheckoutOp, refreshes the review & invalidates PR/history caches.
func (c *gitController) runCheckoutOpAsync(ws *core.Workspace, fallbackBranch, label string, op func(ctx context.Context) error, onDone func(error)) {
	a := c.a
	if ws == nil {
		return
	}
	root := workspaceRootOf(a, ws)
	finish, err := a.branchSyncPort().BeginCheckoutOp(root)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(label + "…")
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
		defer cancel()
		opErr := finish(ctx, fallbackBranch, op)
		// If a checkout/merge/stash operation failed after mutating the worktree
		// (e.g. merge conflicts while HEAD did not move), refresh the diff view
		// so conflicted files appear immediately.
		if opErr != nil {
			if rev := workspaceReviewPort(ws); rev != nil {
				_ = rev.RefreshFromGit(ctx)
			}
		}
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			c.invalidatePRDetails(root)
			c.invalidateHistoryState(root)
			if onDone != nil {
				onDone(opErr)
			}
		})
	})
}

func (c *gitController) openCommitModal(ws *core.Workspace) {
	a := c.a
	if ws == nil {
		return
	}
	stagedCount := 0
	if rev := workspaceReviewPort(ws); rev != nil {
		st := rev.GitStatus()
		for _, f := range st.Files {
			if f.Staged() {
				stagedCount++
			}
		}
	}
	sub := fmt.Sprintf("Branch: %s · %d staged file(s)", fallback(a.workspaceQueryPort().WorkspaceBranch(ws), "detached"), stagedCount)
	c.openFormModal(&FormModal{
		Title:       "Git Commit",
		Subtitle:    sub,
		SubmitLabel: "Commit",
		Fields: []FormField{
			newTextField("subject", "Commit Summary", "feat: describe your change…", "", true),
			newMultilineField("body", "Extended Description (optional)", "Optional detailed commit body…", "", false),
			newToggleField("amend", "Amend previous commit", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			msg := strings.TrimSpace(vals["subject"])
			if body := strings.TrimSpace(vals["body"]); body != "" {
				msg += "\n\n" + body
			}
			amend := bools["amend"]
			root := workspaceRootOf(a, ws)
			backend := a.gitStagingPort()
			c.runCheckoutOpAsync(ws, "", "Committing", func(ctx context.Context) error {
				return backend.Commit(ctx, root, msg, amend)
			}, func(err error) {
				if err != nil {
					a.ToastError("Commit failed: " + err.Error())
					return
				}
				if amend {
					a.ToastSuccess("Amended commit")
				} else {
					a.ToastSuccess("Committed staged changes")
				}
			})
			return nil
		},
	})
}

func (c *gitController) runGitSyncOp(ws *core.Workspace, kind string) {
	a := c.a
	if ws == nil {
		return
	}
	root := workspaceRootOf(a, ws)
	backend := a.gitStagingPort()
	switch kind {
	case "fetch":
		a.Toast("Fetching from remote…")
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
			defer cancel()
			_, err := backend.Fetch(ctx, root)
			if err == nil {
				if rev := workspaceReviewPort(ws); rev != nil {
					_ = rev.RefreshFromGit(ctx)
				}
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				c.invalidateHistoryState(root)
				if err != nil {
					a.ToastError("Fetch failed: " + err.Error())
				} else {
					a.ToastSuccess("Fetched remote refs")
				}
			})
		})
	case "pull":
		c.runCheckoutOpAsync(ws, "", "Pulling (--ff-only)", func(ctx context.Context) error {
			_, err := backend.Pull(ctx, root)
			return err
		}, func(err error) {
			if err != nil {
				a.ToastError("Pull failed: " + err.Error())
			} else {
				a.ToastSuccess("Pulled latest changes")
			}
		})
	case "push":
		rev := workspaceReviewPort(ws)
		if rev != nil && rev.Reloading() {
			a.Toast("Branch switch in progress — wait before pushing")
			return
		}
		if c.gitPushing != nil && c.gitPushing[root] {
			a.Toast("A git push is already running for this checkout")
			return
		}
		upstream := ""
		if rev != nil {
			upstream = rev.GitStatus().Upstream
		}
		setUpstream := upstream == ""
		target := fallback(upstream, "remote (set upstream)")
		detail := fmt.Sprintf("Run `git push` to %s for branch %s", target, fallback(a.workspaceQueryPort().WorkspaceBranch(ws), "HEAD"))
		if setUpstream {
			detail = fmt.Sprintf("Run `git push -u <remote> HEAD` for branch %s", fallback(a.workspaceQueryPort().WorkspaceBranch(ws), "HEAD"))
		}
		a.modalCtrl.openConfirmModal("Push to Remote?", detail, "Push now", func() {
			if c.gitPushing != nil && c.gitPushing[root] {
				a.Toast("A git push is already running for this checkout")
				return
			}
			if c.gitPushing == nil {
				c.gitPushing = map[string]bool{}
			}
			c.gitPushing[root] = true
			a.Toast("Pushing to remote…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
				defer cancel()
				_, err := backend.Push(ctx, root, setUpstream)
				if err == nil && rev != nil {
					_ = rev.RefreshFromGit(ctx)
				}
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					delete(c.gitPushing, root)
					c.invalidateHistoryState(root)
					if err != nil {
						a.ToastError("Push failed: " + err.Error())
					} else if setUpstream {
						a.ToastSuccess("Pushed & set upstream tracking")
					} else {
						a.ToastSuccess("Pushed to " + fallback(upstream, "remote"))
					}
				})
			})
		})
	}
}
