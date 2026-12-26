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
		rx = m.drawHeaderButton(c, rx, lx, rect.Y, "c:Commit", kit.ToneSuccess, false, m.btnID("git_commit"), th, ctx)
		rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "S:StageAll", kit.ToneInfo, false, m.btnID("git_stage_all"), th, ctx)
		scopeLbl := "Unstaged"
		if m.gitDiffStaged {
			scopeLbl = "Staged"
		}
		rx = m.drawHeaderButton(c, rx-1, lx, rect.Y, "d:"+scopeLbl, kit.ToneNeutral, m.gitDiffStaged, m.btnID("git_diff_scope"), th, ctx)
	} else if m.activeTab == tabGitHistory {
		rx = m.drawHeaderButton(c, rx, lx, rect.Y, "n:NewBranch", kit.ToneAccent, false, m.btnID("git_new_branch"), th, ctx)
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
	if rect.W >= responsiveQueueMin {
		leftW := clampInt(rect.W*32/100, 24, 40)
		leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
		divX := rect.X + leftW
		diffRect := layout.Rect{X: divX + 1, Y: rect.Y, W: rect.W - leftW - 1, H: rect.H}
		m.renderGitFileList(c, leftRect, th, ctx)
		c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
		m.renderDiffBody(c, diffRect, th)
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
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), fmt.Sprintf("Git Changes (%d) · s:stage x:discard", len(m.gitStatus.Files)), subSt)
		c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
		listRect = layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	}
	m.gitFileList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitStatus.Files) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderGitFileRow(rc, itemRect, m.gitStatus.Files[idx], selected, hovered, th)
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

	code, col := gitStatusGlyph(f, th)
	x += c.DrawText(x, rect.Y, max(0, endX-x), code+" ", tcell.StyleDefault.Foreground(col).Background(bg).Bold(true))
	if f.Staged && endX-x > 4 {
		c.DrawText(endX-2, rect.Y, 2, "S ", tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true))
		endX -= 3
	}
	if x < endX {
		c.DrawTextEllipsis(x, rect.Y, endX-x, f.Path, st)
	}
}

func gitStatusGlyph(f appport.GitFileStatus, th theme.Theme) (string, tcell.Color) {
	switch {
	case f.Conflicted:
		return "U", th.Error
	case f.Untracked:
		return "?", th.TextMuted
	case strings.Contains(f.Index+f.Worktree, "D"):
		return "D", th.Error
	case strings.Contains(f.Index+f.Worktree, "A"):
		return "A", th.Success
	default:
		return "M", th.Warning
	}
}

func (m *Model) renderGitHistoryBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W < 40 {
		m.renderGitLogList(c, rect, th, ctx)
		return
	}
	logW := clampInt(rect.W*62/100, 24, rect.W-20)
	logRect := layout.Rect{X: rect.X, Y: rect.Y, W: logW, H: rect.H}
	divX := rect.X + logW
	brRect := layout.Rect{X: divX + 1, Y: rect.Y, W: rect.W - logW - 1, H: rect.H}
	m.renderGitLogList(c, logRect, th, ctx)
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	m.renderGitBranchesList(c, brRect, th, ctx)
}

func (m *Model) renderGitLogList(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	hdrSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
	if !m.historyFocusBranches {
		hdrSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), fmt.Sprintf("Commits (%d)", len(m.gitLog.Commits)), hdrSt)
	if rect.H < 3 {
		return
	}
	c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
	listRect := layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	if len(m.gitLog.Commits) == 0 {
		c.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), "No commits", th.MutedStyle())
		return
	}
	m.gitLogList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitLog.Commits) {
			return
		}
		cm := m.gitLog.Commits[idx]
		bg := th.Surface0
		st := th.BaseStyle()
		if selected && !m.historyFocusBranches {
			bg = th.SurfaceAccent
			st = th.SelectionStyle()
		}
		rc.Fill(itemRect, ' ', st)
		hash := cm.Hash
		if len(hash) > 7 {
			hash = hash[:7]
		}
		x := itemRect.X + 1
		endX := itemRect.X + itemRect.W - 1
		x += rc.DrawText(x, itemRect.Y, max(0, endX-x), hash+" ", tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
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

func (m *Model) renderGitBranchesList(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	hdrSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
	if m.historyFocusBranches {
		hdrSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
	}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), fmt.Sprintf("Branches (%d) · n:New R:Ren D:Del", len(m.gitBranches.Branches)), hdrSt)
	if rect.H < 3 {
		return
	}
	c.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
	listRect := layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
	if len(m.gitBranches.Branches) == 0 {
		c.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), "No branches", th.MutedStyle())
		return
	}
	m.gitBranchList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitBranches.Branches) {
			return
		}
		b := m.gitBranches.Branches[idx]
		bg := th.Surface0
		st := th.PanelStyle()
		if selected && m.historyFocusBranches {
			bg = th.SurfaceAccent
			st = th.SelectionStyle()
		}
		rc.Fill(itemRect, ' ', st)
		glyph := "  "
		gSt := st
		if b.Current {
			glyph = "✓ "
			gSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
		}
		x := itemRect.X + 1
		endX := itemRect.X + itemRect.W - 1
		x += rc.DrawText(x, itemRect.Y, max(0, endX-x), glyph, gSt)
		if x < endX {
			rc.DrawTextEllipsis(x, itemRect.Y, endX-x, b.Name, st.Bold(b.Current))
		}
	})
}
