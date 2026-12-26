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

type prFilePatch struct {
	Path      string
	Additions int
	Deletions int
	Patch     string
}

func (m *Model) initGitExtWidgets(idPrefix string) {
	prList := kit.NewVirtualList(idPrefix + ":prs")
	prList.HitKind = render.HitSidebarItem
	prList.ShowScrollbar = true

	prFilesList := kit.NewVirtualList(idPrefix + ":pr_diff_files")
	prFilesList.HitKind = render.HitSidebarItem
	prFilesList.ShowScrollbar = true

	issueList := kit.NewVirtualList(idPrefix + ":issues")
	issueList.HitKind = render.HitSidebarItem
	issueList.ShowScrollbar = true

	prMD := kit.NewMarkdownView(idPrefix+":pr_md", nil)
	prMD.ShowScrollbar = true

	issueMD := kit.NewMarkdownView(idPrefix+":issue_md", nil)
	issueMD.ShowScrollbar = true

	m.gitExt.prList = prList
	m.gitExt.prFilesList = prFilesList
	m.gitExt.issueList = issueList
	m.gitExt.prMD = prMD
	m.gitExt.issueMD = issueMD
	m.gitExt.prLimit = defaultGitExtLimit
	m.gitExt.issueLimit = defaultGitExtLimit
}

func parsePRDiffFiles(rawDiff string, summaryFiles []appport.GitPRFile, fallbackTitle string) []prFilePatch {
	normalized := strings.ReplaceAll(rawDiff, "\r\n", "\n")
	if strings.TrimSpace(normalized) == "" {
		return nil
	}
	statsByPath := make(map[string]appport.GitPRFile, len(summaryFiles))
	for _, f := range summaryFiles {
		statsByPath[f.Path] = f
	}
	var patches []prFilePatch
	lines := strings.Split(normalized, "\n")
	var curPath string
	var curLines []string
	var addCnt, delCnt int
	flush := func() {
		if len(curLines) == 0 {
			return
		}
		p := strings.TrimSpace(curPath)
		if p == "" {
			p = fallbackTitle
		}
		if sf, ok := statsByPath[p]; ok {
			addCnt, delCnt = sf.Additions, sf.Deletions
		}
		patches = append(patches, prFilePatch{
			Path:      p,
			Additions: addCnt,
			Deletions: delCnt,
			Patch:     strings.Join(curLines, "\n"),
		})
	}
	for _, ln := range lines {
		if strings.HasPrefix(ln, "diff --git ") {
			flush()
			curLines = []string{ln}
			curPath = ""
			addCnt, delCnt = 0, 0
			parts := strings.SplitN(ln, " b/", 2)
			if len(parts) == 2 {
				curPath = strings.TrimSpace(parts[1])
			}
			continue
		}
		if curPath == "" && strings.HasPrefix(ln, "+++ b/") {
			curPath = strings.TrimSpace(strings.TrimPrefix(ln, "+++ b/"))
		}
		if strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++") {
			addCnt++
		} else if strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---") {
			delCnt++
		}
		curLines = append(curLines, ln)
	}
	flush()
	if len(patches) == 0 {
		return []prFilePatch{{Path: fallbackTitle, Patch: normalized}}
	}
	return patches
}

func buildPRMarkdown(d *appport.GitPRDetail) string {
	if d == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# #%d %s\n\n", d.Number, d.Title))
	draft := ""
	if d.IsDraft {
		draft = " · Draft"
	}
	sb.WriteString(fmt.Sprintf("**State:** `%s`%s · **Author:** `@%s` · **Branch:** `%s` → `%s` · `+%d / -%d` (%d files)\n\n",
		d.State, draft, d.Author, d.HeadRef, d.BaseRef, d.Additions, d.Deletions, d.ChangedFiles))
	if d.ReviewDecision != "" || d.Mergeable != "" {
		sb.WriteString(fmt.Sprintf("**Review:** `%s` · **Mergeable:** `%s`\n\n", fallbackStr(d.ReviewDecision, "PENDING"), fallbackStr(d.Mergeable, "UNKNOWN")))
	}
	if len(d.Labels) > 0 {
		sb.WriteString("**Labels:** " + strings.Join(d.Labels, ", ") + "\n\n")
	}
	if len(d.Assignees) > 0 {
		sb.WriteString("**Assignees:** @" + strings.Join(d.Assignees, ", @") + "\n\n")
	}
	if d.URL != "" {
		sb.WriteString("**URL:** " + d.URL + "\n\n")
	}
	if body := strings.TrimSpace(d.Body); body != "" {
		sb.WriteString("---\n\n" + body + "\n\n")
	}
	if len(d.Checks) > 0 {
		sb.WriteString("## CI Checks\n\n")
		for _, ck := range d.Checks {
			icon := "⋯"
			switch ck.State {
			case "pass":
				icon = "✓"
			case "fail":
				icon = "✗"
			case "skip":
				icon = "-"
			}
			sb.WriteString(fmt.Sprintf("- %s **%s** (%s)\n", icon, ck.Name, fallbackStr(ck.Conclusion, ck.Status)))
		}
		sb.WriteString("\n")
	}
	if len(d.Reviews) > 0 {
		sb.WriteString("## Reviews\n\n")
		for _, rv := range d.Reviews {
			sb.WriteString(fmt.Sprintf("- **@%s** `%s`", rv.Author, rv.State))
			if rv.SubmittedAt != "" {
				sb.WriteString(" · " + rv.SubmittedAt)
			}
			if b := strings.TrimSpace(rv.Body); b != "" {
				sb.WriteString("\n\n  " + strings.ReplaceAll(b, "\n", "\n  "))
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	if len(d.CommentList) > 0 {
		sb.WriteString(fmt.Sprintf("## Comments (%d)\n\n", len(d.CommentList)))
		for _, cm := range d.CommentList {
			sb.WriteString(fmt.Sprintf("### @%s", cm.Author))
			if cm.CreatedAt != "" {
				sb.WriteString(" · " + cm.CreatedAt)
			}
			sb.WriteString("\n\n" + strings.TrimSpace(cm.Body) + "\n\n")
		}
	}
	return sb.String()
}

func buildIssueMarkdown(d *appport.GitIssueDetail) string {
	if d == nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# #%d %s\n\n", d.Number, d.Title))
	reason := ""
	if d.StateReason != "" {
		reason = " (" + d.StateReason + ")"
	}
	sb.WriteString(fmt.Sprintf("**State:** `%s`%s · **Author:** `@%s` · **Comments:** %d\n\n",
		d.State, reason, d.Author, d.Comments))
	if d.Milestone != "" {
		sb.WriteString("**Milestone:** " + d.Milestone + "\n\n")
	}
	if len(d.Labels) > 0 {
		sb.WriteString("**Labels:** " + strings.Join(d.Labels, ", ") + "\n\n")
	}
	if len(d.Assignees) > 0 {
		sb.WriteString("**Assignees:** @" + strings.Join(d.Assignees, ", @") + "\n\n")
	}
	if d.URL != "" {
		sb.WriteString("**URL:** " + d.URL + "\n\n")
	}
	if body := strings.TrimSpace(d.Body); body != "" {
		sb.WriteString("---\n\n" + body + "\n\n")
	}
	if len(d.CommentList) > 0 {
		sb.WriteString(fmt.Sprintf("## Comments (%d)\n\n", len(d.CommentList)))
		for _, cm := range d.CommentList {
			sb.WriteString(fmt.Sprintf("### @%s", cm.Author))
			if cm.CreatedAt != "" {
				sb.WriteString(" · " + cm.CreatedAt)
			}
			sb.WriteString("\n\n" + strings.TrimSpace(cm.Body) + "\n\n")
		}
	}
	return sb.String()
}

func (m *Model) renderGitPRsBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W < 8 || rect.H < 3 {
		return
	}
	if len(m.gitExt.prs) == 0 && !m.gitExt.prSearchEditing && m.gitExt.prSearchQuery == "" && m.gitExt.prDetail == nil {
		m.renderCenteredMessage(c, rect, th, "No pull requests", "n:New PR · F:Filter state · /:Search · #:Jump PR# · Ctrl+R:Refresh")
		return
	}
	leftW := clampInt(rect.W*36/100, 24, 46)
	leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
	divX := rect.X + leftW
	rightRect := layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}

	c.Fill(leftRect, ' ', th.PanelStyle())
	m.gitExt.prListRect = leftRect
	stLbl := fallbackStr(m.gitExt.prState, "open")
	hdrX := leftRect.X + 1
	hdrEnd := leftRect.X + leftRect.W - 1
	hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "m:+30", kit.ToneNeutral, false, m.btnID("pr_more"), th, ctx)
	hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "F:"+stLbl, kit.ToneInfo, false, m.btnID("pr_state"), th, ctx)
	hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "+New", kit.ToneAccent, false, m.btnID("pr_new"), th, ctx)
	c.DrawTextEllipsis(hdrX, leftRect.Y, max(1, hdrEnd-hdrX-1), "PRs", th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())

	listRect := layout.Rect{X: leftRect.X, Y: leftRect.Y + 2, W: leftRect.W, H: max(0, leftRect.H-2)}
	m.gitExt.prList.SetCount(len(m.gitExt.prs))
	m.gitExt.prList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitExt.prs) {
			return
		}
		pr := m.gitExt.prs[idx]
		st := th.PanelStyle()
		bg := th.Surface0
		if selected {
			st = th.SelectionStyle()
			bg = th.SurfaceAccent
		}
		rc.Fill(itemRect, ' ', st)
		x := itemRect.X + 1
		endX := itemRect.X + itemRect.W - 1
		if m.gitStatus.Branch != "" && pr.HeadRef == m.gitStatus.Branch && endX-x > 12 {
			bw := kit.MeasureButton("branch")
			if endX-bw > x+6 {
				rc.DrawText(endX-bw, itemRect.Y, bw, "·br", tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true))
				endX -= bw + 1
			}
		}
		rc.DrawTextEllipsis(x, itemRect.Y, max(1, endX-x), fmt.Sprintf("#%d %s", pr.Number, pr.Title), st)
	})

	if rightRect.W <= 0 {
		return
	}
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	m.gitExt.prDetailRect = rightRect
	c.Fill(rightRect, ' ', th.BaseStyle())

	// Top action strip in PR Detail pane.
	if d := m.gitExt.prDetail; d != nil && rightRect.H >= 3 {
		barX := rightRect.X + 1
		barEnd := rightRect.X + rightRect.W - 1
		barEnd = m.drawHeaderButton(c, barEnd, barX, rightRect.Y, "A:Agent", kit.ToneInfo, false, m.btnID("pr_agent"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "M:Merge", kit.ToneSuccess, false, m.btnID("pr_merge"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "C:Checkout", kit.ToneNeutral, false, m.btnID("pr_checkout"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "r:Rev", kit.ToneNeutral, false, m.btnID("pr_review"), th, ctx)
		lbl := fmt.Sprintf("d:Files(%d)", d.ChangedFiles)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, lbl, kit.ToneAccent, m.gitExt.prShowDiff, m.btnID("pr_diff"), th, ctx)
		c.DrawTextEllipsis(barX, rightRect.Y, max(1, barEnd-barX-1), fmt.Sprintf("PR #%d [%s]", d.Number, d.State), th.PanelStyle().Bold(true))
		c.DrawHLine(rightRect.X, rightRect.Y+1, rightRect.W, '─', th.RuleStyle())
		bodyRect := layout.Rect{X: rightRect.X, Y: rightRect.Y + 2, W: rightRect.W, H: rightRect.H - 2}
		if m.gitExt.prShowDiff {
			m.renderPRDiffView(c, bodyRect, th)
			return
		}
		if m.gitExt.prMD != nil {
			m.gitExt.prMD.Render(c, m.hits, bodyRect, th)
		}
	}
}

func (m *Model) renderPRDiffView(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	if len(m.gitExt.prDiffFiles) <= 1 || rect.W < 42 {
		m.renderDiffBody(c, rect, th)
		return
	}
	fw := clampInt(rect.W*28/100, 18, 32)
	fRect := layout.Rect{X: rect.X, Y: rect.Y, W: fw, H: rect.H}
	dX := rect.X + fw
	diffRect := layout.Rect{X: dX + 1, Y: rect.Y, W: max(0, rect.W-fw-1), H: rect.H}
	c.Fill(fRect, ' ', th.PanelStyle())
	c.DrawTextEllipsis(fRect.X+1, fRect.Y, max(1, fRect.W-2), fmt.Sprintf("Changed (%d)", len(m.gitExt.prDiffFiles)), th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(fRect.X, fRect.Y+1, fRect.W, '─', th.RuleStyle())
	listRect := layout.Rect{X: fRect.X, Y: fRect.Y + 2, W: fRect.W, H: max(0, fRect.H-2)}
	m.gitExt.prFilesList.SetCount(len(m.gitExt.prDiffFiles))
	m.gitExt.prFilesList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitExt.prDiffFiles) {
			return
		}
		pf := m.gitExt.prDiffFiles[idx]
		st := th.PanelStyle()
		bg := th.Surface0
		if selected {
			st = th.SelectionStyle()
			bg = th.SurfaceAccent
		}
		rc.Fill(itemRect, ' ', st)
		stat := fmt.Sprintf("+%d/-%d", pf.Additions, pf.Deletions)
		sw := len(stat)
		endX := itemRect.X + itemRect.W - 1
		if endX-(itemRect.X+1) > sw+5 {
			rc.DrawText(endX-sw, itemRect.Y, sw, stat, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			endX -= sw + 1
		}
		rc.DrawTextEllipsis(itemRect.X+1, itemRect.Y, max(1, endX-(itemRect.X+1)), pf.Path, st)
	})
	c.DrawVLine(dX, rect.Y, rect.H, '│', th.DividerStyle(false))
	m.renderDiffBody(c, diffRect, th)
}

func (m *Model) renderGitIssuesBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W < 8 || rect.H < 3 {
		return
	}
	if len(m.gitExt.issues) == 0 && !m.gitExt.issueSearchEditing && m.gitExt.issueSearchQuery == "" && m.gitExt.issueDetail == nil {
		m.renderCenteredMessage(c, rect, th, "No issues found", "n:New Issue · F:Filter state · /:Search · #:Jump # · Ctrl+R:Refresh")
		return
	}
	leftW := clampInt(rect.W*36/100, 24, 46)
	leftRect := layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
	divX := rect.X + leftW
	rightRect := layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}

	c.Fill(leftRect, ' ', th.PanelStyle())
	m.gitExt.issueListRect = leftRect
	stLbl := fallbackStr(m.gitExt.issueState, "open")
	hdrX := leftRect.X + 1
	hdrEnd := leftRect.X + leftRect.W - 1
	hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "m:+30", kit.ToneNeutral, false, m.btnID("issue_more"), th, ctx)
	hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "F:"+stLbl, kit.ToneInfo, false, m.btnID("issue_state"), th, ctx)
	hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "+New", kit.ToneAccent, false, m.btnID("issue_new"), th, ctx)
	c.DrawTextEllipsis(hdrX, leftRect.Y, max(1, hdrEnd-hdrX-1), "Issues", th.PanelStyle().Foreground(th.Accent).Bold(true))
	c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())

	listRect := layout.Rect{X: leftRect.X, Y: leftRect.Y + 2, W: leftRect.W, H: max(0, leftRect.H-2)}
	m.gitExt.issueList.SetCount(len(m.gitExt.issues))
	m.gitExt.issueList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.gitExt.issues) {
			return
		}
		is := m.gitExt.issues[idx]
		st := th.PanelStyle()
		if selected {
			st = th.SelectionStyle()
		}
		rc.Fill(itemRect, ' ', st)
		rc.DrawTextEllipsis(itemRect.X+1, itemRect.Y, max(1, itemRect.W-2), fmt.Sprintf("#%d %s", is.Number, is.Title), st)
	})

	if rightRect.W <= 0 {
		return
	}
	c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	m.gitExt.issueDetailRect = rightRect
	c.Fill(rightRect, ' ', th.BaseStyle())
	if d := m.gitExt.issueDetail; d != nil && rightRect.H >= 3 {
		barX := rightRect.X + 1
		barEnd := rightRect.X + rightRect.W - 1
		barEnd = m.drawHeaderButton(c, barEnd, barX, rightRect.Y, "A:Agent", kit.ToneInfo, false, m.btnID("issue_agent"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "y:URL", kit.ToneNeutral, false, m.btnID("issue_copy"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "r:Comment", kit.ToneNeutral, false, m.btnID("issue_comment"), th, ctx)
		lbl := "x:Close"
		if strings.EqualFold(d.State, "CLOSED") {
			lbl = "x:Reopen"
		}
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, lbl, kit.ToneWarning, false, m.btnID("issue_toggle"), th, ctx)
		c.DrawTextEllipsis(barX, rightRect.Y, max(1, barEnd-barX-1), fmt.Sprintf("Issue #%d [%s]", d.Number, d.State), th.PanelStyle().Bold(true))
		c.DrawHLine(rightRect.X, rightRect.Y+1, rightRect.W, '─', th.RuleStyle())
		bodyRect := layout.Rect{X: rightRect.X, Y: rightRect.Y + 2, W: rightRect.W, H: rightRect.H - 2}
		if m.gitExt.issueMD != nil {
			m.gitExt.issueMD.Render(c, m.hits, bodyRect, th)
		}
	}
}
