package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) renderGitWorkbenchTabs(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	if rx <= lx {
		return
	}

	if m.activeTab == tabGitChanges {
		staged := m.stagedChangesCount()
		commitLbl := "c:Commit"
		if staged > 0 {
			commitLbl = fmt.Sprintf("c:Commit(%d)", staged)
		}
		rx = m.drawHeaderButton(c, rx, lx, rect.Y, commitLbl, kit.ToneSuccess, false, m.btnID("git_commit"), th, ctx)
		rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "+Stage", kit.ToneInfo, false, m.btnID("git_stage_all"), th, ctx)
		rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "-Unstage", kit.ToneNeutral, false, m.btnID("git_unstage_all"), th, ctx)
		scopeStaged := m.gitDiffStaged
		if f, ok := m.selectedGitFile(); ok {
			scopeStaged = m.effectiveChangesStaged(f)
		}
		scopeLbl := "Unstaged"
		if scopeStaged {
			scopeLbl = "Staged"
		}
		rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "d:"+scopeLbl, kit.ToneNeutral, scopeStaged, m.btnID("git_diff_scope"), th, ctx)
		if m.gitAdv() != nil {
			pushLbl := "Push"
			if m.gitStatus.Ahead > 0 {
				pushLbl = fmt.Sprintf("Push↑%d", m.gitStatus.Ahead)
			}
			pullLbl := "Pull"
			if m.gitStatus.Behind > 0 {
				pullLbl = fmt.Sprintf("Pull↓%d", m.gitStatus.Behind)
			}
			rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, pushLbl, kit.ToneAccent, false, m.btnID("git_push"), th, ctx)
			rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, pullLbl, kit.ToneNeutral, false, m.btnID("git_pull"), th, ctx)
			rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "Fetch", kit.ToneNeutral, false, m.btnID("git_fetch"), th, ctx)
			rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "Stash", kit.ToneNeutral, false, m.btnID("git_stash"), th, ctx)
		}
	} else if m.activeTab == tabGitHistory {
		if m.historySub == histSubBranches {
			rx = m.drawHeaderButton(c, rx, lx, rect.Y, "n:NewBranch", kit.ToneAccent, false, m.btnID("git_new_branch"), th, ctx)
		} else if m.historySub == histSubStashes {
			rx = m.drawHeaderButton(c, rx, lx, rect.Y, "s:Stash", kit.ToneAccent, false, m.btnID("stash_push"), th, ctx)
		} else {
			rx = m.drawHeaderButton(c, rx, lx, rect.Y, "m:+50", kit.ToneNeutral, false, m.btnID("hist_more"), th, ctx)
		}
	}

	tabs := []struct {
		tab   workbenchTab
		label string
	}{
		{tabReview, fmt.Sprintf("1:Review(%d)", m.pendingCount())},
		{tabGitChanges, fmt.Sprintf("2:Changes(%d)", len(m.gitStatus.Files))},
		{tabGitHistory, "3:History"},
	}
	if m.gitAdv() != nil {
		tabs = append(tabs,
			struct {
				tab   workbenchTab
				label string
			}{tabGitPRs, "4:PRs"},
			struct {
				tab   workbenchTab
				label string
			}{tabGitIssues, "5:Issues"},
		)
	}
	x := lx
	for _, t := range tabs {
		w := kit.MeasureButton(t.label)
		if x+w > rx {
			break
		}
		btnRect := layout.Rect{X: x, Y: rect.Y, W: w, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		drawn := kit.DrawButton(c, m.hits, x, rect.Y, w, kit.ButtonSpec{
			ID:      fmt.Sprintf("%s:tab:%d", m.paneUID, t.tab),
			Label:   t.label,
			Tone:    kit.ToneAccent,
			Active:  m.activeTab == t.tab,
			Hovered: hovered,
			Data:    t.tab,
		}, th)
		x += drawn + 1
	}

	if m.gitStatus.Branch != "" && rx-x > 6 {
		br := "⎇ " + m.gitStatus.Branch
		if m.gitStatus.Ahead > 0 {
			br += fmt.Sprintf(" ↑%d", m.gitStatus.Ahead)
		}
		if m.gitStatus.Behind > 0 {
			br += fmt.Sprintf(" ↓%d", m.gitStatus.Behind)
		}
		c.DrawTextEllipsis(x+1, rect.Y, rx-x-2, br, th.PanelStyle().Foreground(th.TextMuted))
	}
}

func (m *Model) renderGitChangesBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if len(m.gitStatus.Files) == 0 {
		m.renderCenteredMessage(c, rect, th, "Working tree clean ✓", "No unstaged, staged, or untracked Git changes")
		return
	}
	if len(m.gitFilesFiltered) == 0 && m.changesFilterQuery != "" {
		m.renderCenteredMessage(c, rect, th, fmt.Sprintf("No changes matching %q", m.changesFilterQuery), "Press Esc to clear filter")
		return
	}
	if rect.W >= responsiveQueueMin {
		leftW := clampInt(rect.W*32/100, 24, 42)
		leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
		divX := rect.X + leftW
		diffRect := layout.Rect{X: divX + 1, Y: rect.Y, W: rect.W - leftW - 1, H: rect.H}
		m.renderGitFileList(c, leftRect, th, ctx)
		c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
		m.renderDiffBody(c, diffRect, th)
		return
	}
	if m.focus == focusDiff {
		if rect.H >= 3 {
			hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
			c.Fill(hdrRect, ' ', th.PanelStyle())
			rx := m.drawHeaderButton(c, rect.X+rect.W-1, rect.X+1, rect.Y, "← Files", kit.ToneInfo, false, m.btnID("git_focus_queue"), th, ctx)
			lbl := "Diff"
			if f, ok := m.selectedGitFile(); ok {
				lbl = formatGitDisplayPath(f)
			}
			c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rx-rect.X-2), lbl, th.PanelStyle().Foreground(th.Accent).Bold(true))
			c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
			m.renderDiffBody(c, layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}, th)
			return
		}
		m.renderDiffBody(c, rect, th)
		return
	}
	m.renderGitFileList(c, rect, th, ctx)
}

func (m *Model) renderGitFileList(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	listRect := rect
	if rect.H >= 3 {
		subSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
		if m.focus == focusQueue {
			subSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
		}
		staged := m.stagedChangesCount()
		sub := fmt.Sprintf("Changes (%d) · %d staged · /:filter s:stage x:discard", len(m.gitFilesFiltered), staged)
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), sub, subSt)
		c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
		listRect = layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	}
	m.gitFileList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitFilesFiltered) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderGitFileRow(rc, itemRect, m.gitFilesFiltered[idx], selected, hovered, th)
	})
}

func (m *Model) renderGitFileRow(c *render.Canvas, rect layout.Rect, f appport.GitFileStatus, selected, hovered bool, th theme.Theme) {
	bg := th.Surface0
	st := th.PanelStyle()
	if selected {
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	} else if hovered {
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', st)

	x := rect.X
	endX := rect.X + rect.W
	if selected {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	}
	x++

	code, col := gitStatusBadge(f, th)
	x += c.DrawText(x, rect.Y, max(0, endX-x), code+" ", tcell.StyleDefault.Foreground(col).Background(bg).Bold(true))

	added, removed := f.Added, f.Removed
	if added == 0 && removed == 0 {
		added, removed = m.reviewCountsFor(f.Path)
	}
	if (added > 0 || removed > 0) && endX-x > 10 {
		addS := fmt.Sprintf("+%d", added)
		delS := fmt.Sprintf("-%d", removed)
		sw := len(addS) + 1 + len(delS)
		if endX-sw-1 > x+4 {
			sx := endX - sw
			c.DrawText(sx, rect.Y, len(addS), addS, tcell.StyleDefault.Foreground(th.Success).Background(bg))
			c.DrawText(sx+len(addS)+1, rect.Y, len(delS), delS, tcell.StyleDefault.Foreground(th.Error).Background(bg))
			endX = sx - 1
		}
	}

	if x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, formatGitDisplayPath(f), st)
	}
}

func (m *Model) renderGitHistoryBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W < 10 || rect.H < 3 {
		return
	}
	// Sub-tab bar: Commits | Branches | Stashes
	barRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
	c.Fill(barRect, ' ', th.PanelStyle())
	bx := rect.X + 1
	subTabs := []struct {
		sub   historySubTab
		label string
		id    string
	}{
		{histSubCommits, fmt.Sprintf("Commits(%d)", len(m.filteredCommits())), m.btnID("hist_sub_commits")},
		{histSubBranches, fmt.Sprintf("Branches(%d)", len(m.filteredBranches())), m.btnID("hist_sub_branches")},
		{histSubStashes, fmt.Sprintf("Stashes(%d)", len(m.filteredStashes())), m.btnID("hist_sub_stashes")},
	}
	for _, st := range subTabs {
		w := kit.MeasureButton(st.label)
		if bx+w >= rect.X+rect.W-1 {
			break
		}
		bx += kit.DrawButton(c, m.hits, bx, rect.Y, w, kit.ButtonSpec{
			ID:     st.id,
			Label:  st.label,
			Tone:   kit.ToneAccent,
			Active: m.historySub == st.sub,
		}, th) + 1
	}
	if m.historySub == histSubStashes {
		rx := rect.X + rect.W - 1
		rx = m.drawHeaderButton(c, rx, bx, rect.Y, "x:Drop", kit.ToneError, false, m.btnID("stash_drop"), th, ctx)
		rx = m.drawHeaderButton(c, rx-1, bx, rect.Y, "a:Apply", kit.ToneNeutral, false, m.btnID("stash_apply"), th, ctx)
		_ = m.drawHeaderButton(c, rx-1, bx, rect.Y, "p:Pop", kit.ToneWarning, false, m.btnID("stash_pop"), th, ctx)
	}
	c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
	contentRect := layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: max(0, rect.H-2)}
	if contentRect.H <= 0 {
		return
	}

	switch m.historySub {
	case histSubBranches:
		m.renderGitBranchesList(c, contentRect, th, ctx)
	case histSubStashes:
		m.renderGitStashesList(c, contentRect, th, ctx)
	default:
		if contentRect.W < 48 {
			if m.historyFocus > histFocusList {
				m.renderCommitDetailPane(c, contentRect, th, ctx)
				return
			}
			m.renderGitLogList(c, contentRect, th, ctx)
			return
		}
		logW := clampInt(contentRect.W*42/100, 26, contentRect.W-24)
		logRect := layout.Rect{X: contentRect.X, Y: contentRect.Y, W: logW, H: contentRect.H}
		divX := contentRect.X + logW
		detailRect := layout.Rect{X: divX + 1, Y: contentRect.Y, W: contentRect.W - logW - 1, H: contentRect.H}
		m.renderGitLogList(c, logRect, th, ctx)
		c.DrawVLine(divX, contentRect.Y, contentRect.H, '│', th.DividerStyle(false))
		m.renderCommitDetailPane(c, detailRect, th, ctx)
	}
}

func (m *Model) renderGitLogList(c *render.Canvas, rect layout.Rect, th theme.Theme, _ pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	commits := m.filteredCommits()
	if len(commits) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No matching commits", th.MutedStyle())
		return
	}
	m.gitLogList.SetCount(len(commits))
	m.gitLogList.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(commits) {
			return
		}
		cm := commits[idx]
		bg := th.Surface0
		st := th.BaseStyle()
		if selected && m.historyFocus == histFocusList {
			bg = th.SurfaceAccent
			st = th.SelectionStyle()
		} else if selected {
			bg = th.Surface2
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		}
		rc.Fill(itemRect, ' ', st)
		hash := cm.Hash
		if len(hash) > 7 {
			hash = hash[:7]
		}
		x := itemRect.X + 1
		endX := itemRect.X + itemRect.W - 1
		x += rc.DrawText(x, itemRect.Y, max(0, endX-x), hash+" ", tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		if cm.Refs != "" && endX-x > 10 {
			refs := "[" + cm.Refs + "] "
			rw := min(len(refs), max(0, (endX-x)/2))
			x += rc.DrawText(x, itemRect.Y, rw, refs, tcell.StyleDefault.Foreground(th.Info).Background(bg))
		}
		if cm.Age != "" && endX-x > len(cm.Age)+6 {
			ax := endX - len(cm.Age)
			rc.DrawText(ax, itemRect.Y, len(cm.Age), cm.Age, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			endX = ax - 1
		}
		if x < endX {
			rc.DrawTextEllipsis(x, itemRect.Y, endX-x, cm.Subject, st)
		}
	})
}

func (m *Model) renderCommitDetailPane(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	cm, ok := m.selectedCommit()
	if !ok {
		m.renderCenteredMessage(c, rect, th, "Select a commit", "Author, date, files, and diffs appear here")
		return
	}
	y := rect.Y
	endY := rect.Y + rect.H
	shortHash := cm.Hash
	if len(shortHash) > 8 {
		shortHash = shortHash[:8]
	}
	hdr := shortHash
	if cm.Refs != "" {
		hdr += " (" + cm.Refs + ")"
	}
	hdr += " — " + cm.Subject
	hx := rect.X + 1
	hEnd := rect.X + rect.W - 1
	if rect.W < 48 {
		bw := kit.MeasureButton("← Commits")
		if hx+bw < hEnd {
			hx += kit.DrawButton(c, m.hits, hx, y, bw, kit.ButtonSpec{
				ID:    m.btnID("hist_back_commits"),
				Label: "← Commits",
				Tone:  kit.ToneInfo,
			}, th) + 1
		}
	}
	c.DrawTextEllipsis(hx, y, max(1, hEnd-hx), hdr, th.BaseStyle().Foreground(th.Accent).Bold(true))
	y++
	if y < endY {
		meta := fmt.Sprintf("Author: %s", cm.Author)
		if cm.Date != "" {
			meta += " · " + cm.Date
		}
		if cm.Age != "" {
			meta += " (" + cm.Age + ")"
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), meta, th.MutedStyle())
		y++
	}
	if y < endY {
		c.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
		y++
	}
	remH := endY - y
	if remH <= 0 {
		return
	}
	filesH := clampInt(remH*35/100, 3, max(3, min(8, remH/2)))
	if m.gitExt.commitHash != cm.Hash {
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), "Loading changed files…", th.MutedStyle())
		return
	}
	if len(m.gitExt.commitFiles) == 0 {
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), "(no file changes)", th.MutedStyle())
		return
	}
	filesRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: filesH}
	if m.gitCommitFilesList != nil {
		m.gitCommitFilesList.SetCount(len(m.gitExt.commitFiles))
		m.gitCommitFilesList.Render(c, m.hits, filesRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
			if idx < 0 || idx >= len(m.gitExt.commitFiles) {
				return
			}
			cf := m.gitExt.commitFiles[idx]
			st := th.PanelStyle()
			if selected && m.historyFocus == histFocusFiles {
				st = th.SelectionStyle()
			} else if selected {
				st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
			}
			rc.Fill(itemRect, ' ', st)
			lbl := cf.Path
			if cf.OldPath != "" && cf.OldPath != cf.Path {
				lbl = cf.OldPath + " -> " + cf.Path
			}
			rc.DrawTextEllipsis(itemRect.X+1, itemRect.Y, max(1, itemRect.W-2), cf.Status+" "+lbl, st)
		})
	}
	divY := y + filesH
	if divY < endY {
		c.DrawHLine(rect.X, divY, rect.W, '─', th.RuleStyle())
		divY++
	}
	if divY < endY {
		_ = ctx
		m.renderDiffBody(c, layout.Rect{X: rect.X, Y: divY, W: rect.W, H: endY - divY}, th)
	}
}

func (m *Model) renderGitBranchesList(c *render.Canvas, rect layout.Rect, th theme.Theme, _ pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	branches := m.filteredBranches()
	if len(branches) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No branches", th.MutedStyle())
		return
	}
	m.gitBranchList.SetCount(len(branches))
	m.gitBranchList.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(branches) {
			return
		}
		b := branches[idx]
		bg := th.Surface0
		st := th.PanelStyle()
		if selected {
			bg = th.SurfaceAccent
			st = th.SelectionStyle()
		}
		rc.Fill(itemRect, ' ', st)
		glyph := "  "
		gSt := st
		if b.Current {
			glyph = "* "
			gSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
		} else if b.Remote {
			glyph = "R "
			gSt = tcell.StyleDefault.Foreground(th.Info).Background(bg).Bold(true)
		}
		x := itemRect.X + 1
		endX := itemRect.X + itemRect.W - 1
		x += rc.DrawText(x, itemRect.Y, max(0, endX-x), glyph, gSt)
		if x >= endX {
			return
		}
		line := b.Name
		if b.Hash != "" {
			h := b.Hash
			if len(h) > 7 {
				h = h[:7]
			}
			line += " " + h
		}
		var tags []string
		if b.Current {
			tags = append(tags, "current")
		}
		if b.Worktree != "" {
			tags = append(tags, "worktree")
		}
		if b.Remote {
			tags = append(tags, "remote")
		}
		if b.Upstream != "" {
			tags = append(tags, b.Upstream)
		}
		if len(tags) > 0 {
			line += " [" + strings.Join(tags, " · ") + "]"
		}
		if b.Subject != "" {
			line += "  " + b.Subject
		}
		rc.DrawTextEllipsis(x, itemRect.Y, endX-x, line, st.Bold(b.Current))
	})
}

func (m *Model) renderGitStashesList(c *render.Canvas, rect layout.Rect, th theme.Theme, _ pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	stashes := m.filteredStashes()
	if len(stashes) == 0 {
		m.renderCenteredMessage(c, rect, th, "No saved stashes", "Press s to stash working changes")
		return
	}
	if m.gitStashList == nil {
		return
	}
	m.gitStashList.SetCount(len(stashes))
	m.gitStashList.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(stashes) {
			return
		}
		e := stashes[idx]
		st := th.PanelStyle()
		if selected {
			st = th.SelectionStyle()
		}
		rc.Fill(itemRect, ' ', st)
		rc.DrawTextEllipsis(itemRect.X+1, itemRect.Y, max(1, itemRect.W-2), fmt.Sprintf("%s  %s", e.Ref, e.Message), st)
	})
}
