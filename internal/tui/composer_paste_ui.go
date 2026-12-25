package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"dodo/internal/core"
)

func (c *composerController) openPasteChunkEditor(v *composerBuffer, chunkID int, focusTarget FocusTarget, initialCursor int, onChanged func()) {
	a := c.a
	if v == nil {
		return
	}
	ch := v.pastedChunkByID(chunkID)
	if ch == nil {
		return
	}
	origContent := ch.Content
	origTitle := fmt.Sprintf("Edit Pasted text #%d", ch.ID)
	field := newMultilineField("content", "Content", "Edit pasted text…", origContent, false)
	if initialCursor >= 0 {
		field.mlCursor = snapGraphemeBoundary(field.mlRunes, min(initialCursor, len(field.mlRunes)))
	}
	restoreFocus := func() {
		a.focus = focusTarget
		a.termUI.syncTerminalFocus()
	}
	fm := &FormModal{
		Title:       origTitle,
		SubmitLabel: "Save",
		Wide:        true,
		FillHeight:  true,
		Hint:        "Ctrl+S save · Ctrl+Z/Y undo/redo · Esc cancel",
		Fields:      []FormField{field},
		SubtitleFn: func(m *FormModal) string {
			if len(m.Fields) == 0 {
				return ""
			}
			cur := m.Fields[0].TextValue()
			lines := 1
			if cur != "" {
				lines = strings.Count(cur, "\n") + 1
			}
			chars := utf8.RuneCountInString(cur)
			sub := fmt.Sprintf("%d lines · %d chars", lines, chars)
			if cur != origContent {
				sub += " · modified"
			}
			return sub
		},
		ExtraButtons: []formModalButton{
			{
				Label: " Unwrap ",
				Style: a.styles.Raised.Foreground(a.palette.Info).Bold(true),
				Action: func(m *FormModal) {
					cur := origContent
					if m != nil && len(m.Fields) > 0 {
						cur = m.Fields[0].TextValue()
					}
					unwrapped, removed := v.unwrapPastedChunkWithContent(chunkID, cur)
					if unwrapped {
						if onChanged != nil {
							onChanged()
						}
						if removed {
							a.Toast(fmt.Sprintf("Removed empty Pasted text #%d", chunkID))
						} else {
							a.Toast(fmt.Sprintf("Expanded Pasted text #%d into input", chunkID))
						}
					}
					a.formModal = nil
					restoreFocus()
				},
			},
			{
				Label: " Copy ",
				Style: a.styles.Raised.Foreground(a.palette.FG),
				Action: func(m *FormModal) {
					if len(m.Fields) > 0 {
						a.copyToClipboard(m.Fields[0].TextValue(), "pasted text")
					}
				},
			},
		},
		OnSubmit: func(values map[string]string, _ map[string]bool) error {
			updated, removed := v.updatePastedChunk(chunkID, values["content"])
			if onChanged != nil {
				onChanged()
			}
			restoreFocus()
			if removed {
				a.Toast(fmt.Sprintf("Removed empty Pasted text #%d", chunkID))
			} else if updated {
				if next := v.pastedChunkByID(chunkID); next != nil {
					a.Toast(fmt.Sprintf("Updated Pasted text #%d (%d lines)", chunkID, next.LineCount))
				}
			}
			return nil
		},
		OnCancel: restoreFocus,
	}
	a.gitCtrl.openFormModal(fm)
}

func (c *composerController) activePasteEditorChunk(v *composerBuffer) *pastedTextChunk {
	if v == nil {
		return nil
	}
	if v.pastePreviewID != 0 {
		if ch := v.pastedChunkByID(v.pastePreviewID); ch != nil {
			return ch
		}
	}
	if v.pastePreviewHoverID != 0 && v.pastePreviewHoverID != v.pastePreviewDismissedID {
		if ch := v.pastedChunkByID(v.pastePreviewHoverID); ch != nil {
			return ch
		}
	}
	return v.pastedChunkAtCursor()
}

// handleAgentPasteHover updates mouse hover state over collapsed paste tokens
// and the upward preview popover. Returns true when visibility changed.
func (c *composerController) handleAgentPasteHover(x, y int) bool {
	a := c.a
	vs := a.currentView()
	if vs.WS == nil {
		return false
	}
	changed := false
	updateBuf := func(v *composerBuffer) {
		if v == nil || len(v.pastedChunks) == 0 {
			return
		}
		prevHover := v.pastePreviewHoverID
		nextHover := 0
		for _, hb := range v.pasteTokenHitboxes {
			if hb.rect.Contains(x, y) {
				nextHover = hb.chunkID
				break
			}
		}
		if nextHover == 0 && prevHover > 0 && v.pastePreviewRect.Contains(x, y) {
			// Keep preview open while pointer moves upward into the popover to scroll/close.
			nextHover = prevHover
		}
		if nextHover == 0 && v.pastePreviewDismissedID != 0 {
			curCh := v.pastedChunkAtCursor()
			if curCh == nil || curCh.ID != v.pastePreviewDismissedID {
				v.pastePreviewDismissedID = 0
			}
		}
		if nextHover != prevHover {
			v.pastePreviewHoverID = nextHover
			if nextHover > 0 {
				v.pastePreviewScroll = 0
			}
			changed = true
		}
	}
	for _, id := range vs.LeafIDs {
		p := a.workspaceQueryPort().WorkspacePane(vs.WS, id)
		if p == nil {
			continue
		}
		if ctrl := a.paneController(p.Kind); ctrl != nil {
			if buf := ctrl.ComposerBuffer(a, p.ID); buf != nil {
				updateBuf(buf)
			}
		}
	}
	return changed
}

// drawComposerLineWithPasteTokens draws one visual composer line, highlighting
// any `[Pasted text #N ...]` tokens and registering hover/click hitboxes.
func (c *composerController) drawComposerLineWithPasteTokens(x, y, maxW int, line string, v *composerBuffer, focusTarget FocusTarget) {
	a := c.a
	if len(v.pastedChunks) == 0 {
		a.put(x, y, maxW, line, a.styles.Raised)
		return
	}
	type segMatch struct {
		startByte int
		endByte   int
		chunkID   int
	}
	var matches []segMatch
	for _, ch := range v.pastedChunks {
		if ch.Token == "" {
			continue
		}
		off := 0
		for off < len(line) {
			idx := strings.Index(line[off:], ch.Token)
			if idx < 0 {
				break
			}
			s := off + idx
			e := s + len(ch.Token)
			matches = append(matches, segMatch{startByte: s, endByte: e, chunkID: ch.ID})
			off = e
		}
	}
	if len(matches) == 0 {
		a.put(x, y, maxW, line, a.styles.Raised)
		return
	}
	// Simple sort by startByte (at most a handful of tokens per line).
	for i := 1; i < len(matches); i++ {
		for j := i; j > 0 && matches[j].startByte < matches[j-1].startByte; j-- {
			matches[j], matches[j-1] = matches[j-1], matches[j]
		}
	}
	tokenSt := a.styles.Surface.Foreground(a.palette.Accent).Bold(true)
	posByte := 0
	col := 0
	for _, m := range matches {
		if m.startByte < posByte || col >= maxW {
			continue
		}
		if m.startByte > posByte {
			plain := line[posByte:m.startByte]
			col += a.put(x+col, y, maxW-col, plain, a.styles.Raised)
		}
		if col >= maxW {
			break
		}
		tokText := line[m.startByte:m.endByte]
		w := a.put(x+col, y, maxW-col, tokText, tokenSt)
		if w > 0 {
			hitR := core.Rect{X: x + col, Y: y, W: w, H: 1}
			cid := m.chunkID
			v.pasteTokenHitboxes = append(v.pasteTokenHitboxes, pasteTokenHit{
				chunkID: cid,
				rect:    hitR,
			})
			a.registerClick(hitR, func() {
				a.focus = focusTarget
				v.pastePreviewDismissedID = 0
				v.pastePreviewHoverID = cid
				v.pastePreviewID = cid
				v.pastePreviewScroll = 0
				if ch := v.pastedChunkByID(cid); ch != nil {
					if start, _, ok := v.findPastedTokenSpan(ch.Token); ok {
						v.cursor = start
					}
				}
			})
		}
		col += w
		posByte = m.endByte
	}
	if posByte < len(line) && col < maxW {
		a.put(x+col, y, maxW-col, line[posByte:], a.styles.Raised)
	}
}

func wrapPastePreviewVisualLines(content string, bodyW, maxBodyH int) (vlines []composerVisualLine, textW int) {
	if bodyW < 4 {
		bodyW = 4
	}
	runes := []rune(content)
	vlines, _, _ = wrapComposerVisualLines(runes, 0, bodyW)
	textW = bodyW
	if maxBodyH > 0 && len(vlines) > maxBodyH {
		textW = max(4, bodyW-1)
		if textW != bodyW {
			vlines, _, _ = wrapComposerVisualLines(runes, 0, textW)
		}
	}
	return vlines, textW
}

// drawAgentPastePreview renders the upward preview popover directly above
// compRect showing the full pasted content with scroll, Edit, Inline, Remove, and Close buttons.
// minY clamps the popover top inside the owning Agent pane interior so it never
// overflows across a vertical split seam.
func (c *composerController) drawAgentPastePreview(minY int, compRect core.Rect, v *agentPaneView, ch *pastedTextChunk, onChanged func()) {
	c.drawPastePreview(minY, compRect, &v.composerBuffer, ch, FocusAgentInput, onChanged)
}

func (c *composerController) drawPastePreview(minY int, compRect core.Rect, v *composerBuffer, ch *pastedTextChunk, focusTarget FocusTarget, onChanged func()) {
	a := c.a
	topBound := max(1, minY)
	availH := compRect.Y - topBound
	if ch == nil || compRect.W < 18 || availH < 4 {
		v.pastePreviewRect = core.Rect{}
		return
	}
	popW := min(compRect.W-2, max(36, compRect.W-4))
	bodyW := max(8, popW-4)
	maxBodyH := min(12, max(1, availH-3))
	vlines, textW := wrapPastePreviewVisualLines(ch.Content, bodyW, maxBodyH)
	bodyH := min(maxBodyH, max(1, len(vlines)))
	popH := bodyH + 3
	if popH > availH {
		popH = max(4, availH)
		bodyH = max(1, popH-3)
		if len(vlines) > bodyH && textW == bodyW {
			textW = max(4, bodyW-1)
			vlines, _, _ = wrapComposerVisualLines([]rune(ch.Content), 0, textW)
		}
	}
	popY := max(topBound, compRect.Y-popH)
	popR := core.Rect{X: compRect.X + 1, Y: popY, W: popW, H: popH}
	v.pastePreviewRect = popR

	// Register a catch-all click sink on popR before buttons so clicks on the
	// popover body never pass through to underlying transcript blocks.
	a.registerClick(popR, func() {})

	a.fill(popR, a.styles.Raised)
	title := fmt.Sprintf("Pasted text #%d (%d lines · %d chars)", ch.ID, ch.LineCount, utf8.RuneCountInString(ch.Content))
	a.drawPaneFrame(popR, title, "", a.styles.Muted, true, 0)

	// Header action bar inside row popR.Y+1 with Edit, Inline, Remove & Close buttons.
	hdrY := popR.Y + 1
	a.fill(core.Rect{X: popR.X + 1, Y: hdrY, W: popR.W - 2, H: 1}, a.styles.Surface)
	hint := "Edit / Alt+E · Scroll · Esc close"
	closeLbl := " × Close "
	removeLbl := " Remove "
	inlineLbl := " Inline "
	editLbl := " Edit "
	if a.ascii {
		closeLbl = " x Close "
	}
	closeW := displayWidth(closeLbl)
	removeW := displayWidth(removeLbl)
	inlineW := displayWidth(inlineLbl)
	editW := displayWidth(editLbl)
	rightX := popR.X + popR.W - 1
	closeX := rightX - closeW
	removeX := closeX - removeW - 1
	leftBtnX := removeX
	cid := ch.ID
	if closeX > popR.X+2 {
		a.drawPill(closeX, hdrY, closeLbl, a.styles.Raised.Foreground(a.palette.Muted))
		a.registerClick(core.Rect{X: closeX, Y: hdrY, W: closeW, H: 1}, func() {
			v.dismissPastePreview()
		})
	}
	if removeX > popR.X+2 {
		a.drawPill(removeX, hdrY, removeLbl, a.styles.Raised.Foreground(a.palette.Danger))
		a.registerClick(core.Rect{X: removeX, Y: hdrY, W: removeW, H: 1}, func() {
			v.removePastedChunk(cid)
			if onChanged != nil {
				onChanged()
			}
		})
	}
	inlineX := leftBtnX - inlineW - 1
	if inlineX > popR.X+2 && popR.W >= 48 {
		a.drawPill(inlineX, hdrY, inlineLbl, a.styles.Raised.Foreground(a.palette.Info))
		a.registerClick(core.Rect{X: inlineX, Y: hdrY, W: inlineW, H: 1}, func() {
			if v.unwrapPastedChunk(cid) {
				if onChanged != nil {
					onChanged()
				}
				a.focus = focusTarget
				a.Toast(fmt.Sprintf("Expanded Pasted text #%d into input", cid))
			}
		})
		leftBtnX = inlineX
	}
	editX := leftBtnX - editW - 1
	if editX > popR.X+2 {
		a.drawPill(editX, hdrY, editLbl, a.styles.AccentPill)
		a.registerClick(core.Rect{X: editX, Y: hdrY, W: editW, H: 1}, func() {
			c.openPasteChunkEditor(v, cid, focusTarget, -1, onChanged)
		})
		leftBtnX = editX
	}
	hintAvail := max(0, leftBtnX-popR.X-3)
	if hintAvail > 4 {
		a.put(popR.X+2, hdrY, hintAvail, a.fit(hint, hintAvail), a.styles.Surface.Foreground(a.palette.Muted))
	}

	maxScroll := max(0, len(vlines)-bodyH)
	v.pastePreviewScroll = max(0, min(maxScroll, v.pastePreviewScroll))
	for i := 0; i < min(bodyH, len(vlines)-v.pastePreviewScroll); i++ {
		rowY := popR.Y + 2 + i
		visRow := v.pastePreviewScroll + i
		targetRune := vlines[visRow].startRune
		a.put(popR.X+2, rowY, textW, vlines[visRow].text, a.styles.Raised.Foreground(a.palette.FG))
		a.registerClick(core.Rect{X: popR.X + 2, Y: rowY, W: textW, H: 1}, func() {
			c.openPasteChunkEditor(v, cid, focusTarget, targetRune, onChanged)
		})
	}
	if len(vlines) > bodyH {
		a.drawInteractiveScrollbar(popR.X+popR.W-2, popR.Y+2, bodyH, len(vlines), v.pastePreviewScroll, bodyH, func(topOffset int) {
			v.pastePreviewScroll = max(0, min(maxScroll, topOffset))
		})
	}
}
