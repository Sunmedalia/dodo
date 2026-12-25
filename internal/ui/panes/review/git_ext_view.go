package review

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) renderGitCommitInspectBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	if rect.W < 30 || rect.H < 3 {
		return
	}
	leftW := clampInt(rect.W*32/100, 22, 38)
	leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
	divX := rect.X + leftW
	diffRect := layout.Rect{X: divX + 1, Y: rect.Y, W: rect.W - leftW - 1, H: rect.H}

	c.Fill(leftRect, ' ', th.PanelStyle())
	shortHash := m.gitExt.commitHash
	if len(shortHash) > 8 {
		shortHash = shortHash[:8]
	}
	c.DrawTextEllipsis(leftRect.X+1, leftRect.Y, max(1, leftRect.W-2), fmt.Sprintf("Commit %s (%d) · Esc:back", shortHash, len(m.gitExt.commitFiles)), th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())
	for i := 0; i < len(m.gitExt.commitFiles) && i+2 < leftRect.H; i++ {
		f := m.gitExt.commitFiles[i]
		st := th.PanelStyle()
		if i == m.gitExt.commitFileSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + i
		c.Fill(layout.Rect{X: leftRect.X, Y: y, W: leftRect.W, H: 1}, ' ', st)
		c.DrawTextEllipsis(leftRect.X+1, y, max(1, leftRect.W-2), f.Status+" "+f.Path, st)
	}
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	m.renderDiffBody(c, diffRect, th)
}

func (m *Model) renderGitPRsBody(c *render.Canvas, rect layout.Rect, th theme.Theme, _ pane.Context) {
	if len(m.gitExt.prs) == 0 {
		m.renderCenteredMessage(c, rect, th, "No pull requests", "Press n to create a PR, F to cycle state filter, or Ctrl+R to refresh")
		return
	}
	leftW := clampInt(rect.W*38/100, 24, 48)
	leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
	divX := rect.X + leftW
	rightRect := layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}

	c.Fill(leftRect, ' ', th.PanelStyle())
	stLbl := m.gitExt.prState
	if stLbl == "" {
		stLbl = "open"
	}
	c.DrawTextEllipsis(leftRect.X+1, leftRect.Y, max(1, leftRect.W-2), fmt.Sprintf("PRs [%s] · n:new d:diff m:merge c:checkout", stLbl), th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())
	for i := 0; i < len(m.gitExt.prs) && i+2 < leftRect.H; i++ {
		pr := m.gitExt.prs[i]
		st := th.PanelStyle()
		if i == m.gitExt.prSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + i
		c.Fill(layout.Rect{X: leftRect.X, Y: y, W: leftRect.W, H: 1}, ' ', st)
		c.DrawTextEllipsis(leftRect.X+1, y, max(1, leftRect.W-2), fmt.Sprintf("#%d %s", pr.Number, pr.Title), st)
	}

	if rightRect.W <= 0 {
		return
	}
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	if m.gitExt.prShowDiff {
		m.renderDiffBody(c, rightRect, th)
		return
	}
	c.Fill(rightRect, ' ', th.BaseStyle())
	if d := m.gitExt.prDetail; d != nil {
		var lines []string
		lines = append(lines, fmt.Sprintf("#%d %s [%s]", d.Number, d.Title, d.State))
		lines = append(lines, fmt.Sprintf("Author: @%s · %s → %s · +%d/-%d (%d files)", d.Author, d.HeadRef, d.BaseRef, d.Additions, d.Deletions, d.ChangedFiles))
		if d.ReviewDecision != "" || d.Mergeable != "" {
			lines = append(lines, fmt.Sprintf("Review: %s · Mergeable: %s", d.ReviewDecision, d.Mergeable))
		}
		lines = append(lines, "", "Keys: d:Diff · r:Review/Comment · m:Merge · c:Checkout · x:Close/Reopen · o:Browser")
		lines = append(lines, strings.Repeat("─", min(48, max(8, rightRect.W-2))))
		lines = append(lines, strings.Split(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\n")...)
		for row := 0; row < rightRect.H && row < len(lines); row++ {
			st := th.BaseStyle()
			if row == 0 {
				st = st.Bold(true)
			} else if row <= 3 {
				st = th.MutedStyle()
			}
			c.DrawTextEllipsis(rightRect.X+1, rightRect.Y+row, max(1, rightRect.W-2), lines[row], st)
		}
	}
}

func (m *Model) renderGitIssuesBody(c *render.Canvas, rect layout.Rect, th theme.Theme, _ pane.Context) {
	if len(m.gitExt.issues) == 0 {
		m.renderCenteredMessage(c, rect, th, "No issues found", "Press n to create an issue, F to cycle state filter, or Ctrl+R to refresh")
		return
	}
	leftW := clampInt(rect.W*38/100, 24, 48)
	leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
	divX := rect.X + leftW
	rightRect := layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}

	c.Fill(leftRect, ' ', th.PanelStyle())
	stLbl := m.gitExt.issueState
	if stLbl == "" {
		stLbl = "open"
	}
	c.DrawTextEllipsis(leftRect.X+1, leftRect.Y, max(1, leftRect.W-2), fmt.Sprintf("Issues [%s] · n:new r:comment x:close", stLbl), th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())
	for i := 0; i < len(m.gitExt.issues) && i+2 < leftRect.H; i++ {
		is := m.gitExt.issues[i]
		st := th.PanelStyle()
		if i == m.gitExt.issueSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + i
		c.Fill(layout.Rect{X: leftRect.X, Y: y, W: leftRect.W, H: 1}, ' ', st)
		c.DrawTextEllipsis(leftRect.X+1, y, max(1, leftRect.W-2), fmt.Sprintf("#%d %s", is.Number, is.Title), st)
	}

	if rightRect.W <= 0 {
		return
	}
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	c.Fill(rightRect, ' ', th.BaseStyle())
	if d := m.gitExt.issueDetail; d != nil {
		var lines []string
		lines = append(lines, fmt.Sprintf("#%d %s [%s]", d.Number, d.Title, d.State))
		lines = append(lines, fmt.Sprintf("Author: @%s · %d comment(s)", d.Author, d.Comments))
		if len(d.Labels) > 0 {
			lines = append(lines, "Labels: "+strings.Join(d.Labels, ", "))
		}
		lines = append(lines, "", "Keys: r:Comment · x:Close/Reopen · o:Browser")
		lines = append(lines, strings.Repeat("─", min(48, max(8, rightRect.W-2))))
		lines = append(lines, strings.Split(strings.ReplaceAll(d.Body, "\r\n", "\n"), "\n")...)
		for row := 0; row < rightRect.H && row < len(lines); row++ {
			st := th.BaseStyle()
			if row == 0 {
				st = st.Bold(true)
			} else if row <= 3 {
				st = th.MutedStyle()
			}
			c.DrawTextEllipsis(rightRect.X+1, rightRect.Y+row, max(1, rightRect.W-2), lines[row], st)
		}
	}
}

func (m *Model) renderGitExtModals(c *render.Canvas, th theme.Theme) {
	if m.gitExt.modal == extModalStash && m.gitExt.stashModal != nil {
		m.gitExt.stashModal.Render(c, m.hits, th, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
			bg := th.PopupBG()
			body.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
			if len(m.gitExt.stashes) == 0 {
				body.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No saved stashes. Press 'a' to push current changes.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
				return
			}
			for i := 0; i < len(m.gitExt.stashes) && i < rect.H; i++ {
				e := m.gitExt.stashes[i]
				st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
				if i == m.gitExt.stashSel {
					st = th.SelectionStyle()
				}
				body.Fill(layout.Rect{X: rect.X, Y: rect.Y + i, W: rect.W, H: 1}, ' ', st)
				body.DrawTextEllipsis(rect.X+1, rect.Y+i, max(1, rect.W-2), fmt.Sprintf("%s  %s", e.Ref, e.Message), st)
			}
		})
	}
	if m.gitExt.form != nil {
		m.gitExt.form.Render(c, m.hits, th)
	}
	if m.gitExt.confirm != nil {
		m.gitExt.confirm.Render(c, m.hits, th)
	}
}
