package review

import (
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/term/fuzzy"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func fuzzyMatched(query, target string, isPath bool) bool {
	return fuzzy.Score(query, target, isPath).Matched
}

func filterReviewFiles(all []appport.ReviewFileSummary, query string) []appport.ReviewFileSummary {
	q := strings.TrimSpace(query)
	if q == "" {
		return append([]appport.ReviewFileSummary(nil), all...)
	}
	out := make([]appport.ReviewFileSummary, 0, len(all))
	for _, f := range all {
		p := displayPath(f)
		if fuzzyMatched(q, p, true) || strings.Contains(strings.ToLower(p), strings.ToLower(q)) {
			out = append(out, f)
		}
	}
	return out
}

func filterGitFiles(all []appport.GitFileStatus, query string) []appport.GitFileStatus {
	q := strings.TrimSpace(query)
	if q == "" {
		return append([]appport.GitFileStatus(nil), all...)
	}
	out := make([]appport.GitFileStatus, 0, len(all))
	for _, f := range all {
		target := f.Path
		if f.OldPath != "" {
			target = f.OldPath + " -> " + f.Path
		}
		if fuzzyMatched(q, target, true) || strings.Contains(strings.ToLower(target), strings.ToLower(q)) {
			out = append(out, f)
		}
	}
	return out
}

func (m *Model) rebuildFilteredChanges() {
	prevPath := ""
	if cur, ok := m.selectedGitFile(); ok {
		prevPath = cur.Path
	}
	m.gitFilesFiltered = filterGitFiles(m.gitStatus.Files, m.changesFilterQuery)
	m.gitFileList.SetCount(len(m.gitFilesFiltered))
	if len(m.gitFilesFiltered) == 0 {
		m.gitFileList.Select(-1)
		if m.activeTab == tabGitChanges {
			m.diffView.SetUnifiedDiff("", "")
		}
		return
	}
	sel := 0
	if prevPath != "" {
		found := false
		for i, f := range m.gitFilesFiltered {
			if f.Path == prevPath {
				sel = i
				found = true
				break
			}
		}
		if !found && m.gitFileList.Selection >= 0 && m.gitFileList.Selection < len(m.gitFilesFiltered) {
			sel = m.gitFileList.Selection
		}
	}
	m.gitFileList.Select(sel)
}

func (m *Model) openQueueFilter() {
	m.queueFilterEditing = true
	m.queueFilterInput.SetValue(m.queueFilterQuery)
}

func (m *Model) applyReviewQueueFilter(query string) {
	prevPath := ""
	if cur, ok := m.SelectedFile(); ok {
		prevPath = cur.Path
	}
	m.queueFilterQuery = query
	m.files = filterReviewFiles(m.allFiles, query)
	m.fileList.SetCount(len(m.files))
	if len(m.files) == 0 {
		m.selected = -1
		m.fileList.Select(-1)
		if m.activeTab == tabReview {
			m.diffView.SetUnifiedDiff("", "")
		}
		return
	}
	nextIdx := 0
	for i, f := range m.files {
		if f.Path == prevPath {
			nextIdx = i
			break
		}
	}
	m.selected = -1
	m.selectFile(nextIdx)
}

func (m *Model) handleQueueFilterKey(ev *tcell.EventKey, name string) runtime.Cmd {
	switch name {
	case "escape":
		m.queueFilterEditing = false
		m.queueFilterInput.Clear()
		m.applyReviewQueueFilter("")
		return nil
	case "enter":
		m.queueFilterEditing = false
		m.applyReviewQueueFilter(m.queueFilterInput.Value())
		return nil
	default:
		if handleSingleLineEditKey(&m.queueFilterInput, ev, name) {
			m.applyReviewQueueFilter(m.queueFilterInput.Value())
		}
		return nil
	}
}

func (m *Model) openChangesFilter() {
	m.changesFilterEditing = true
	m.changesFilterInput.SetValue(m.changesFilterQuery)
}

func (m *Model) applyChangesFilter(query string) {
	m.changesFilterQuery = query
	m.rebuildFilteredChanges()
}

func (m *Model) handleChangesFilterKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "escape":
		m.changesFilterEditing = false
		m.changesFilterInput.Clear()
		m.applyChangesFilter("")
		if f, ok := m.selectedGitFile(); ok {
			return m.gitDiffCmd(m.effectiveWorkspaceID(ctx), f.Path, m.gitDiffStaged && f.Staged)
		}
		return nil
	case "enter":
		m.changesFilterEditing = false
		m.applyChangesFilter(m.changesFilterInput.Value())
		if f, ok := m.selectedGitFile(); ok {
			return m.gitDiffCmd(m.effectiveWorkspaceID(ctx), f.Path, m.gitDiffStaged && f.Staged)
		}
		return nil
	default:
		if handleSingleLineEditKey(&m.changesFilterInput, ev, name) {
			m.applyChangesFilter(m.changesFilterInput.Value())
		}
		return nil
	}
}

func handleSingleLineEditKey(in *singleLineInput, ev *tcell.EventKey, name string) bool {
	if in == nil || ev == nil {
		return false
	}
	switch name {
	case "backspace":
		return in.Backspace()
	case "delete":
		return in.Delete()
	case "left":
		in.MoveLeft()
	case "right":
		in.MoveRight()
	case "home", "ctrl+a":
		in.Home()
	case "end", "ctrl+e":
		in.End()
	case "ctrl+u":
		before := in.Value()
		in.Clear()
		return before != ""
	case "ctrl+w":
		return in.DeleteWordBack()
	case "space":
		return in.Insert(" ")
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			if s := ev.Str(); s != "" {
				return in.Insert(s)
			}
		}
	}
	return false
}

// stepReviewHunk advances forward (delta > 0) or backward (delta < 0) across hunks,
// stepping seamlessly into adjacent files when reaching a file's hunk boundary.
func (m *Model) stepReviewHunk(delta int, allowSearch bool) {
	if allowSearch && m.searchQuery != "" && m.diffView.MatchCount() > 0 {
		if delta > 0 {
			m.diffView.NextMatch()
		} else {
			m.diffView.PrevMatch()
		}
		return
	}
	if delta > 0 {
		wrapped, ok := m.diffView.NextHunkStep()
		if ok && !wrapped {
			return
		}
		if len(m.files) > 1 && m.selected+1 < len(m.files) {
			m.selectFile(m.selected + 1)
			m.diffView.SelectHunk(0)
			return
		}
		if len(m.files) > 1 {
			m.selectFile(0)
			m.diffView.SelectHunk(0)
		}
		return
	}
	wrapped, ok := m.diffView.PrevHunkStep()
	if ok && !wrapped {
		return
	}
	if len(m.files) > 1 && m.selected > 0 {
		m.selectFile(m.selected - 1)
		if hc := m.diffView.HunkCount(); hc > 0 {
			m.diffView.SelectHunk(hc - 1)
		}
		return
	}
	if len(m.files) > 1 {
		m.selectFile(len(m.files) - 1)
		if hc := m.diffView.HunkCount(); hc > 0 {
			m.diffView.SelectHunk(hc - 1)
		}
	}
}

func (m *Model) stepChangesHunk(delta int, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	files := m.gitFilesFiltered
	if len(files) == 0 {
		return nil
	}
	cur := m.gitFileList.Selection
	if delta > 0 {
		wrapped, ok := m.diffView.NextHunkStep()
		if ok && !wrapped {
			return nil
		}
		if len(files) > 1 && cur+1 < len(files) {
			m.gitFileList.Select(cur + 1)
			m.pendingGitHunk = 0
			f := files[cur+1]
			return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged && f.Staged)
		}
		return nil
	}
	wrapped, ok := m.diffView.PrevHunkStep()
	if ok && !wrapped {
		return nil
	}
	if len(files) > 1 && cur > 0 {
		m.gitFileList.Select(cur - 1)
		m.pendingGitHunk = -1
		f := files[cur-1]
		return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged && f.Staged)
	}
	return nil
}

func (m *Model) reviewCountsFor(relPath string) (int, int) {
	want := filepath.ToSlash(strings.TrimSpace(relPath))
	for _, f := range m.allFiles {
		if filepath.ToSlash(strings.TrimSpace(displayPath(f))) == want || filepath.ToSlash(strings.TrimSpace(f.Path)) == want {
			return f.Added, f.Removed
		}
	}
	return 0, 0
}

func gitStatusBadge(f appport.GitFileStatus, th theme.Theme) (string, tcell.Color) {
	switch {
	case f.Conflicted:
		return "U!", th.Error
	case f.Untracked:
		return "? ", th.TextMuted
	}
	idx := strings.TrimSpace(f.Index)
	wt := strings.TrimSpace(f.Worktree)
	iCh := ' '
	if idx != "" {
		iCh = rune(idx[0])
	}
	wCh := ' '
	if wt != "" {
		wCh = rune(wt[0])
	}
	code := string([]rune{iCh, wCh})
	switch {
	case iCh == 'R' || iCh == 'C':
		return code, th.Info
	case iCh == 'D' || wCh == 'D':
		return code, th.Error
	case iCh == 'A':
		return code, th.Success
	default:
		return code, th.Warning
	}
}

func formatGitDisplayPath(f appport.GitFileStatus) string {
	if f.OldPath != "" && f.OldPath != f.Path {
		return f.OldPath + " -> " + f.Path
	}
	return f.Path
}

func renderInlineFilterBar(c *render.Canvas, hm *render.HitMap, rect layout.Rect, prompt, placeholder string, in singleLineInput, editing bool, query string, focused bool, closeID string, th theme.Theme) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)

	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	x += c.DrawText(x, rect.Y, endX-x, prompt, st.Foreground(th.Accent).Bold(true))

	if query != "" && closeID != "" && endX-x > 4 {
		c.SetCell(endX-1, rect.Y, '×', st.Foreground(th.TextMuted))
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect: layout.Rect{X: endX - 1, Y: rect.Y, W: 1, H: 1},
				Kind: render.HitButton,
				ID:   closeID,
			})
		}
		endX -= 2
	}

	avail := endX - x
	if avail <= 0 {
		return
	}
	val := query
	if editing {
		val = in.Value()
	}
	if val == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, placeholder, st.Foreground(th.TextMuted))
		if editing && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, val, st)
	if editing && focused {
		col := render.MeasureWidth(string(in.Runes()[:in.Cursor()]))
		c.SetIMEAnchor(x+min(col, avail-1), rect.Y)
	}
}
