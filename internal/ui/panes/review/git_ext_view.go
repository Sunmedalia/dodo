package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func extListWindowStart(sel, total, viewH int) int {
	if viewH <= 0 || total <= viewH || sel < viewH {
		return 0
	}
	start := sel - viewH + 1
	if maxStart := total - viewH; start > maxStart {
		start = maxStart
	}
	return max(0, start)
}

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
	listH := max(0, leftRect.H-2)
	start := extListWindowStart(m.gitExt.commitFileSel, len(m.gitExt.commitFiles), listH)
	for row := 0; row < listH && start+row < len(m.gitExt.commitFiles); row++ {
		i := start + row
		f := m.gitExt.commitFiles[i]
		st := th.PanelStyle()
		if i == m.gitExt.commitFileSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + row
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
	listH := max(0, leftRect.H-2)
	start := extListWindowStart(m.gitExt.prSel, len(m.gitExt.prs), listH)
	for row := 0; row < listH && start+row < len(m.gitExt.prs); row++ {
		i := start + row
		pr := m.gitExt.prs[i]
		st := th.PanelStyle()
		if i == m.gitExt.prSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + row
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
		maxOff := max(0, len(lines)-rightRect.H)
		off := min(max(0, m.gitExt.detailScroll), maxOff)
		m.gitExt.detailScroll = off
		for row := 0; row < rightRect.H && off+row < len(lines); row++ {
			lnIdx := off + row
			st := th.BaseStyle()
			if lnIdx == 0 {
				st = st.Bold(true)
			} else if lnIdx <= 3 {
				st = th.MutedStyle()
			}
			c.DrawTextEllipsis(rightRect.X+1, rightRect.Y+row, max(1, rightRect.W-2), lines[lnIdx], st)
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
	listH := max(0, leftRect.H-2)
	start := extListWindowStart(m.gitExt.issueSel, len(m.gitExt.issues), listH)
	for row := 0; row < listH && start+row < len(m.gitExt.issues); row++ {
		i := start + row
		is := m.gitExt.issues[i]
		st := th.PanelStyle()
		if i == m.gitExt.issueSel {
			st = th.SelectionStyle()
		}
		y := leftRect.Y + 2 + row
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
		maxOff := max(0, len(lines)-rightRect.H)
		off := min(max(0, m.gitExt.detailScroll), maxOff)
		m.gitExt.detailScroll = off
		for row := 0; row < rightRect.H && off+row < len(lines); row++ {
			lnIdx := off + row
			st := th.BaseStyle()
			if lnIdx == 0 {
				st = st.Bold(true)
			} else if lnIdx <= 3 {
				st = th.MutedStyle()
			}
			c.DrawTextEllipsis(rightRect.X+1, rightRect.Y+row, max(1, rightRect.W-2), lines[lnIdx], st)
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
			start := extListWindowStart(m.gitExt.stashSel, len(m.gitExt.stashes), rect.H)
			for row := 0; row < rect.H && start+row < len(m.gitExt.stashes); row++ {
				i := start + row
				e := m.gitExt.stashes[i]
				st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
				if i == m.gitExt.stashSel {
					st = th.SelectionStyle()
				}
				body.Fill(layout.Rect{X: rect.X, Y: rect.Y + row, W: rect.W, H: 1}, ' ', st)
				body.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), fmt.Sprintf("%s  %s", e.Ref, e.Message), st)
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

func (m *Model) handleGitExtModalMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.modal == extModalStash && m.gitExt.stashModal != nil {
		if m.gitExt.stashModal.HandleMouse(ev, m.hits) {
			m.gitExt.modal = extModalNone
		}
		return nil
	}
	if m.gitExt.form != nil {
		return m.finishGitExtForm(m.gitExt.form.HandleMouse(ev, m.hits), wsID)
	}
	if m.gitExt.confirm != nil {
		return m.finishGitExtConfirm(m.gitExt.confirm.HandleMouse(ev, m.hits), wsID)
	}
	return nil
}

func (m *Model) handleGitExtModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.modal == extModalStash {
		name := kit.NormalizeKey(ev)
		switch name {
		case "escape", "q":
			m.gitExt.modal = extModalNone
		case "j", "down":
			if m.gitExt.stashSel < len(m.gitExt.stashes)-1 {
				m.gitExt.stashSel++
			}
		case "k", "up":
			if m.gitExt.stashSel > 0 {
				m.gitExt.stashSel--
			}
		case "a":
			fm := kit.NewFormModal(m.paneUID+":stash_push", "Push Stash")
			fm.Open("Save Changes to Stash", "Stash", []kit.FormField{
				{ID: "message", Label: "Message (optional)", Kind: kit.FieldText, Placeholder: "WIP description"},
			}, nil)
			m.gitExt.form = fm
			m.gitExt.modal = extModalStashPush
		case "p", "y", "d":
			if m.gitExt.stashSel >= 0 && m.gitExt.stashSel < len(m.gitExt.stashes) {
				op := "pop"
				if name == "y" {
					op = "apply"
				} else if name == "d" {
					op = "drop"
				}
				ref := m.gitExt.stashes[m.gitExt.stashSel].Ref
				m.gitExt.modal = extModalNone
				return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: op, Ref: ref})
			}
		}
		return nil
	}
	if m.gitExt.form != nil {
		return m.finishGitExtForm(m.gitExt.form.HandleKey(ev), wsID)
	}
	if m.gitExt.confirm != nil {
		return m.finishGitExtConfirm(m.gitExt.confirm.HandleKey(ev), wsID)
	}
	m.gitExt.modal = extModalNone
	return nil
}

func (m *Model) finishGitExtForm(res kit.FormResult, wsID int) runtime.Cmd {
	if res.Canceled {
		m.gitExt.modal = extModalNone
		m.gitExt.form = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.gitExt.modal
	formData := any(nil)
	if m.gitExt.form != nil {
		formData = m.gitExt.form.Data
	}
	m.gitExt.modal = extModalNone
	m.gitExt.form = nil
	switch kind {
	case extModalStashPush:
		return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "push", Message: strings.TrimSpace(res.Values["message"])})
	case extModalMerge:
		return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "merge", Ref: strings.TrimSpace(res.Values["ref"])})
	case extModalCreatePR:
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title: strings.TrimSpace(res.Values["title"]),
			Base:  strings.TrimSpace(res.Values["base"]),
			Body:  strings.TrimSpace(res.Values["body"]),
			Draft: res.Bools["draft"],
		})
	case extModalCommentPR:
		num, _ := formData.(int)
		if num <= 0 {
			num = m.selectedPRNumber()
		}
		act := strings.TrimSpace(res.Values["action"])
		op := "review"
		if act == "comment" {
			op = "comment"
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: op, Number: num,
			ReviewAction: act, Body: strings.TrimSpace(res.Values["body"]),
		})
	case extModalCreateIssue:
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title: strings.TrimSpace(res.Values["title"]),
			Body:  strings.TrimSpace(res.Values["body"]),
		})
	case extModalCommentIssue:
		num, _ := formData.(int)
		if num <= 0 {
			num = m.selectedIssueNumber()
		}
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "comment", Number: num,
			Body: strings.TrimSpace(res.Values["body"]),
		})
	}
	return nil
}

func (m *Model) finishGitExtConfirm(res kit.ConfirmResult, wsID int) runtime.Cmd {
	if res.Canceled || res.OptionID == "cancel" {
		m.gitExt.modal = extModalNone
		m.gitExt.confirm = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	kind := m.gitExt.modal
	m.gitExt.modal = extModalNone
	m.gitExt.confirm = nil
	if kind == extModalMergePR {
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: "merge", Number: m.selectedPRNumber(), MergeMethod: res.OptionID,
		})
	}
	return nil
}
