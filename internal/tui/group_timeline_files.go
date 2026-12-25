package tui

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

func (c *groupController) drawGroupEmptyFilter(r core.Rect, v *groupPaneView) {
	a := c.a
	w := max(0, r.W-4)
	x := r.X + 2
	y := r.Y + max(0, (r.H-3)/3)
	title := "No key conclusions yet"
	hint := "Pin decisions with /decision or summarize a round with /summarize."
	if v.timelineFilter == groupFilterTasks {
		title = "No task or council events yet"
		hint = "Start a worker with /task @alias or run a /council review."
	}
	a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
	if y+1 < r.Y+r.H {
		a.put(x, y+1, w, a.fit(hint, w), a.styles.Muted)
	}
	if y+3 < r.Y+r.H {
		btn := "[Show all messages]"
		bw := a.put(x, y+3, w, a.fit(btn, w), a.styles.Accent.Bold(true))
		a.registerClick(core.Rect{X: x, Y: y + 3, W: bw, H: 1}, func() {
			v.timelineFilter = groupFilterAll
			v.scrollLines = 0
		})
	}
}

func (c *groupController) drawGroupAttachments(r core.Rect, refs []group.FileRef) {
	a := c.a
	if r.W <= 0 || len(refs) == 0 {
		return
	}
	x := r.X
	end := r.X + r.W
	for i, ref := range refs {
		if x >= end {
			break
		}
		label := formatGroupFileRef(ref)
		avail := end - x
		lw := displayWidth(label)
		remaining := len(refs) - i - 1
		more := ""
		if remaining > 0 {
			more = fmt.Sprintf(" +%d", remaining)
		}
		if i > 0 && lw > avail {
			overflow := fmt.Sprintf("+%d", len(refs)-i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		fitW := avail
		if remaining > 0 && lw+2+displayWidth(overflowCountLabel(remaining)) > avail && i > 0 {
			overflow := overflowCountLabel(len(refs) - i)
			if displayWidth(overflow) <= avail {
				a.put(x, r.Y, avail, overflow, a.styles.Muted)
			}
			break
		}
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail && avail > displayWidth(more)+4 {
			fitW = avail - displayWidth(more)
		}
		drawn := a.fit(label, fitW)
		n := a.put(x, r.Y, fitW, drawn, a.styles.Info)
		captured := ref
		a.registerClick(core.Rect{X: x, Y: r.Y, W: n, H: 1}, func() {
			c.openGroupFileRef(captured)
		})
		x += n
		if i == 0 && remaining > 0 && lw+displayWidth(more) > avail {
			if end-x >= displayWidth(more) {
				a.put(x, r.Y, end-x, more, a.styles.Muted)
			}
			break
		}
		if remaining > 0 {
			x += 2
		}
	}
}

func overflowCountLabel(n int) string {
	return fmt.Sprintf("+%d", n)
}

func formatGroupFileRef(ref group.FileRef) string {
	if ref.StartLine > 0 && ref.EndLine > ref.StartLine {
		return fmt.Sprintf("@%s:L%d-L%d", ref.Path, ref.StartLine, ref.EndLine)
	}
	if ref.StartLine > 0 {
		return fmt.Sprintf("@%s:L%d", ref.Path, ref.StartLine)
	}
	return "@" + ref.Path
}

func resolveGroupFileRef(wsRoot, raw string) (relSlash string, exists bool, safe bool) {
	wsRoot = strings.TrimSpace(wsRoot)
	raw = strings.TrimSpace(raw)
	if wsRoot == "" || raw == "" || strings.ContainsRune(raw, 0) {
		return "", false, false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || filepath.IsAbs(raw) || stdpath.IsAbs(raw) {
		return "", false, false
	}
	slashRaw := strings.ReplaceAll(raw, `\`, "/")
	for _, seg := range strings.Split(slashRaw, "/") {
		if seg == ".." {
			return "", false, false
		}
	}
	if !filepath.IsLocal(filepath.FromSlash(slashRaw)) {
		return "", false, false
	}
	cleanSlash := stdpath.Clean(slashRaw)
	if cleanSlash == "." || cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") {
		return "", false, false
	}
	rootCanon, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		return "", false, false
	}
	// Check intermediate path components for broken/escaping symlinks too.
	cur := rootCanon
	for _, seg := range strings.Split(cleanSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		if linfo, lerr := os.Lstat(cur); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			resolvedLink, serr := filepath.EvalSymlinks(cur)
			if serr != nil {
				return "", false, false
			}
			relLink, rerr := filepath.Rel(rootCanon, resolvedLink)
			if rerr != nil || relLink == ".." || strings.HasPrefix(relLink, ".."+string(filepath.Separator)) {
				return "", false, false
			}
		}
	}
	joined := filepath.Join(rootCanon, filepath.FromSlash(cleanSlash))
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		if linfo, lerr := os.Lstat(joined); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return "", false, false
		}
		return cleanSlash, false, true
	}
	rel, err := filepath.Rel(rootCanon, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return filepath.ToSlash(rel), false, true
	}
	return filepath.ToSlash(rel), true, true
}

func (c *groupController) openGroupFileRef(ref group.FileRef) {
	a := c.a
	ws := a.currentWorkspace()
	if ws == nil {
		a.Toast("Workspace unavailable")
		return
	}
	wsRoot := workspaceRootOf(a, ws)
	rel, exists, safe := resolveGroupFileRef(wsRoot, ref.Path)
	if !safe {
		a.Toast("Invalid file reference: " + ref.Path)
		return
	}
	if !exists {
		a.Toast("File not found: " + ref.Path)
		return
	}
	fp := a.focusKind(core.PaneFiles)
	if fp == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fc := paneFilesCtrl(ws, fp)
	if fc == nil {
		a.Toast("Files preview unavailable")
		return
	}
	fpID := a.paneDesc(fp).ID
	fv := a.filesView(fpID)
	a.focus = FocusFiles
	a.recordMRUFile(wsRoot, rel)
	targetLine := 0
	if ref.StartLine > 0 {
		targetLine = ref.StartLine - 1
	}
	a.filesCtrl.openFileAsync(fc, fpID, rel, func() {
		if fc.Snapshot().LoadErr != "" {
			return
		}
		fv.syncOpenedFile(rel)
		fv.focusTree = false
		fv.codeLine = targetLine
		fv.codeScroll = max(0, targetLine-3)
		fv.followCode = true
		fv.horizScroll = 0
		fv.selAnchor = -1
		if ref.StartLine > 0 && isMarkdownFile(rel) {
			fv.mdRawMode = true
		}
	})
}

func (c *groupController) drawGroupFailure(r core.Rect, m group.Message, d group.Dispatch, retry bool) {
	a := c.a
	w := r.W
	if retry && w >= 20 {
		w -= 8
		btn := core.Rect{X: r.X + w + 1, Y: r.Y, W: 7, H: 1}
		a.put(btn.X, btn.Y, btn.W, "[Retry]", a.styles.Accent.Bold(true))
		a.registerClick(btn, func() {
			gp := a.groupDispatchPort()
			if gp == nil {
				a.Toast("Group service unavailable")
				return
			}
			a.modalCtrl.confirmGroupDispatchRetry(gp, m, d)
		})
	}
	if d.Status == group.DispatchSkipped {
		prefix := "· "
		if a.ascii {
			prefix = "- "
		}
		label := prefix + "@" + d.MemberAlias + " passed"
		if d.ErrorText != "" {
			label += a.dotSep() + d.ErrorText
		}
		a.put(r.X, r.Y, w, a.fit(label, w), a.styles.Muted)
		return
	}
	st := a.styles.Danger
	prefix := "! "
	if d.Status == group.DispatchCancelled {
		st = a.styles.Muted
		if isWinnerCancelledError(d.ErrorText) {
			prefix = "· "
			if a.ascii {
				prefix = "- "
			}
		}
	}
	label := prefix + "@" + d.MemberAlias + " " + d.Status
	if d.ErrorText != "" {
		label += a.dotSep() + d.ErrorText
	}
	a.put(r.X, r.Y, w, a.fit(label, w), st)
}

func (c *groupController) drawGroupWelcome(r core.Rect, g group.Group, members []group.Member) {
	a := c.a
	w := max(0, r.W-4)
	x := r.X + 2
	mode := g.Policy.DispatchMode
	if mode == "" {
		mode = group.DispatchModeParallel
	}
	title, hint := "Invite your first agent", "Use /add to launch Dodo, Claude, Codex, Gemini or attach a running pane."
	action := func() { a.modalCtrl.openGroupAddMemberModal(g.ID) }
	var examples []string
	if len(members) > 0 {
		title = "Start a discussion"
		hint = "Mention @" + members[0].Alias + " or @all to send a request."
		action = nil
		examples = []string{
			"@" + members[0].Alias + " review current changes",
			"/discuss @a @b compare approaches",
			"/council  ·  /decision  ·  /help for all commands",
		}
	}

	header := "#" + g.Name + a.dotSep() + mode
	lines := wrapText(hint, w)
	blockH := 2 + len(lines) + len(examples)
	if len(examples) > 0 {
		blockH++
	}
	y := r.Y + max(0, (r.H-blockH)/3)
	if y < r.Y+r.H && g.Name != "" {
		a.put(x, y, w, a.fit(header, w), a.styles.Muted)
		y++
	}
	if y < r.Y+r.H {
		n := a.put(x, y, w, a.fit(title, w), a.styles.Accent.Bold(true))
		if action != nil && n > 0 {
			a.registerClick(core.Rect{X: x, Y: y, W: n, H: 1}, action)
		}
		y++
	}
	for _, line := range lines {
		if y >= r.Y+r.H {
			break
		}
		a.put(x, y, w, line, a.styles.Muted)
		y++
	}
	if len(examples) > 0 {
		y++
		for _, ex := range examples {
			if y >= r.Y+r.H {
				break
			}
			a.put(x, y, w, a.fit("  · "+a.cleanASCII(ex), w), a.styles.Muted)
			y++
		}
		offline := 0
		for _, m := range members {
			if m.Status == "offline" || m.PaneRef == "" {
				offline++
			}
		}
		if (offline > 0 || c.waking[g.ID]) && y+1 < r.Y+r.H {
			y++
			mark := "⚡"
			if a.ascii {
				mark = "*"
			}
			btn := fmt.Sprintf("[%s Wake all %d offline member(s)]", mark, offline)
			if c.waking[g.ID] {
				btn = fmt.Sprintf("[%s Waking offline member(s)…]", spinnerGlyph(a.animFrame, a.ascii))
				if a.ascii {
					btn = fmt.Sprintf("[%s Waking offline member(s)...]", spinnerGlyph(a.animFrame, a.ascii))
				}
			}
			bw := a.put(x, y, w, a.fit(btn, w), a.styles.Accent.Bold(true))
			a.registerClick(core.Rect{X: x, Y: y, W: bw, H: 1}, func() { c.wakeGroupMembers(g.ID, nil) })
		}
	} else if y+1 < r.Y+r.H {
		y++
		btn := "[+ Add member]"
		bw := a.put(x, y, w, a.fit(btn, w), a.styles.Accent.Bold(true))
		a.registerClick(core.Rect{X: x, Y: y, W: bw, H: 1}, action)
	}
}
