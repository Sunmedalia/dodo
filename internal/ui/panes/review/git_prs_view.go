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

func prStateGlyph(pr appport.GitPRSummary, th theme.Theme) (string, tcell.Color) {
	if pr.IsDraft {
		return "◌", th.TextMuted
	}
	switch strings.ToUpper(strings.TrimSpace(pr.State)) {
	case "MERGED":
		return "⊗", th.Info
	case "CLOSED":
		return "✕", th.Error
	default:
		return "●", th.Success
	}
}

func issueStateGlyph(is appport.GitIssueSummary, th theme.Theme) (string, tcell.Color) {
	if strings.EqualFold(strings.TrimSpace(is.State), "CLOSED") {
		return "✕", th.Error
	}
	return "●", th.Success
}

func (m *Model) renderGitPRsBody(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	if rect.W < 8 || rect.H < 3 {
		return
	}
	narrow := rect.W < 72
	showList := !narrow || !m.gitExt.prFocusDetail
	showDetail := !narrow || m.gitExt.prFocusDetail

	var leftRect, rightRect layout.Rect
	divX := -1
	if narrow {
		if showList {
			leftRect = rect
		} else {
			rightRect = rect
		}
	} else {
		leftW := clampInt(rect.W*36/100, 24, 46)
		leftRect = layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
		divX = rect.X + leftW
		rightRect = layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}
	}

	if showList && leftRect.W > 0 {
		c.Fill(leftRect, ' ', th.PanelStyle())
		m.gitExt.prListRect = leftRect
		stLbl := fallbackStr(m.gitExt.prState, "open")
		hdrX := leftRect.X + 1
		hdrEnd := leftRect.X + leftRect.W - 1
		if m.gitExt.prLimit > 0 && len(m.gitExt.prs) >= m.gitExt.prLimit {
			hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "m:+30", kit.ToneNeutral, false, m.btnID("pr_more"), th, ctx)
			hdrEnd--
		}
		hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "F:"+stLbl, kit.ToneInfo, false, m.btnID("pr_state"), th, ctx)
		hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "+New", kit.ToneAccent, false, m.btnID("pr_new"), th, ctx)
		title := fmt.Sprintf("PRs (%d)", len(m.gitExt.prs))
		if m.gitExt.prsLoading && !m.gitExt.prsLoaded {
			title = "PRs…"
		}
		titleSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
		if !m.gitExt.prFocusDetail {
			titleSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
		}
		c.DrawTextEllipsis(hdrX, leftRect.Y, max(1, hdrEnd-hdrX-1), title, titleSt)
		c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())

		listRect := layout.Rect{X: leftRect.X, Y: leftRect.Y + 2, W: leftRect.W, H: max(0, leftRect.H-2)}
		if len(m.gitExt.prs) == 0 {
			if m.gitExt.prsLoading && !m.gitExt.prsLoaded {
				m.renderCenteredMessage(c, listRect, th, "Loading pull requests…", "")
			} else {
				m.renderCenteredMessage(c, listRect, th, "No pull requests", "n:New · F:State · /:Search · #:Jump")
			}
		} else {
			m.gitExt.prList.SetCount(len(m.gitExt.prs))
			m.gitExt.prList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
				if idx < 0 || idx >= len(m.gitExt.prs) {
					return
				}
				pr := m.gitExt.prs[idx]
				st := th.PanelStyle()
				bg := th.Surface0
				if selected {
					if !m.gitExt.prFocusDetail {
						st = th.SelectionStyle()
						bg = th.SurfaceAccent
					} else {
						bg = th.Surface2
						st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
					}
				}
				rc.Fill(itemRect, ' ', st)
				x := itemRect.X + 1
				endX := itemRect.X + itemRect.W - 1
				glyph, gCol := prStateGlyph(pr, th)
				x += rc.DrawText(x, itemRect.Y, max(0, endX-x), glyph+" ", tcell.StyleDefault.Foreground(gCol).Background(bg).Bold(true))
				if m.gitStatus.Branch != "" && pr.HeadRef == m.gitStatus.Branch && endX-x > 12 {
					const brTag = "·br"
					bw := len(brTag)
					if endX-bw > x+6 {
						rc.DrawText(endX-bw, itemRect.Y, bw, brTag, tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true))
						endX -= bw + 1
					}
				}
				var metaParts []string
				if pr.Author != "" {
					metaParts = append(metaParts, "@"+pr.Author)
				}
				if pr.Additions > 0 || pr.Deletions > 0 {
					metaParts = append(metaParts, fmt.Sprintf("+%d/-%d", pr.Additions, pr.Deletions))
				}
				if len(metaParts) > 0 && endX-x > 20 {
					meta := strings.Join(metaParts, " ")
					mw := render.MeasureWidth(meta)
					if endX-mw-1 > x+12 {
						rc.DrawText(endX-mw, itemRect.Y, mw, meta, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
						endX -= mw + 1
					}
				}
				rc.DrawTextEllipsis(x, itemRect.Y, max(1, endX-x), fmt.Sprintf("#%d %s", pr.Number, pr.Title), st)
			})
		}
	} else {
		m.gitExt.prListRect = layout.Rect{}
	}

	if !showDetail || rightRect.W <= 0 {
		m.gitExt.prDetailRect = layout.Rect{}
		return
	}
	if divX >= 0 {
		c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	}
	m.gitExt.prDetailRect = rightRect
	c.Fill(rightRect, ' ', th.BaseStyle())

	// Top action strip in PR Detail pane.
	if d := m.gitExt.prDetail; d != nil && rightRect.H >= 3 {
		barX := rightRect.X + 1
		barEnd := rightRect.X + rightRect.W - 1
		if narrow {
			bw := kit.MeasureButton("← PRs")
			if barX+bw < barEnd {
				barX += kit.DrawButton(c, m.hits, barX, rightRect.Y, bw, kit.ButtonSpec{
					ID:    m.btnID("pr_back"),
					Label: "← PRs",
					Tone:  kit.ToneInfo,
				}, th) + 1
			}
		}
		isOpen := strings.EqualFold(strings.TrimSpace(d.State), "OPEN")
		isMerged := strings.EqualFold(strings.TrimSpace(d.State), "MERGED")
		barEnd = m.drawHeaderButton(c, barEnd, barX, rightRect.Y, "A:Agent", kit.ToneInfo, false, m.btnID("pr_agent"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "o:Web", kit.ToneNeutral, false, m.btnID("pr_open"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "y:URL", kit.ToneNeutral, false, m.btnID("pr_copy"), th, ctx)
		if !isMerged {
			lbl := "x:Close"
			if strings.EqualFold(strings.TrimSpace(d.State), "CLOSED") {
				lbl = "x:Reopen"
			}
			barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, lbl, kit.ToneWarning, false, m.btnID("pr_toggle"), th, ctx)
		}
		if isOpen {
			barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "M:Merge", kit.ToneSuccess, false, m.btnID("pr_merge"), th, ctx)
		}
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "C:Checkout", kit.ToneNeutral, false, m.btnID("pr_checkout"), th, ctx)
		if isOpen {
			barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "r:Rev", kit.ToneNeutral, false, m.btnID("pr_review"), th, ctx)
		}
		lbl := fmt.Sprintf("d:Files(%d)", d.ChangedFiles)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, lbl, kit.ToneAccent, m.gitExt.prShowDiff, m.btnID("pr_diff"), th, ctx)
		titleSt := th.PanelStyle().Bold(true)
		if m.gitExt.prFocusDetail {
			titleSt = titleSt.Foreground(th.Accent)
		}
		c.DrawTextEllipsis(barX, rightRect.Y, max(1, barEnd-barX-1), fmt.Sprintf("PR #%d [%s]", d.Number, d.State), titleSt)
		c.DrawHLine(rightRect.X, rightRect.Y+1, rightRect.W, '─', th.RuleStyle())
		bodyRect := layout.Rect{X: rightRect.X, Y: rightRect.Y + 2, W: rightRect.W, H: rightRect.H - 2}
		if m.gitExt.prShowDiff {
			m.renderPRDiffView(c, bodyRect, th)
			return
		}
		if m.gitExt.prMD != nil {
			m.gitExt.prMD.Render(c, m.hits, bodyRect, th)
		}
	} else if rightRect.H >= 3 {
		if m.gitExt.prsLoading && !m.gitExt.prsLoaded {
			m.renderCenteredMessage(c, rightRect, th, "Loading pull requests…", "")
		} else {
			m.renderCenteredMessage(c, rightRect, th, "Select a pull request", "n:New PR · #:Jump PR# · c:Current branch PR")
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
	narrow := rect.W < 72
	showList := !narrow || !m.gitExt.issueFocusDetail
	showDetail := !narrow || m.gitExt.issueFocusDetail

	var leftRect, rightRect layout.Rect
	divX := -1
	if narrow {
		if showList {
			leftRect = rect
		} else {
			rightRect = rect
		}
	} else {
		leftW := clampInt(rect.W*36/100, 24, 46)
		leftRect = layout.Rect{X: rect.X, Y: rect.Y, W: leftW, H: rect.H}
		divX = rect.X + leftW
		rightRect = layout.Rect{X: divX + 1, Y: rect.Y, W: max(0, rect.W-leftW-1), H: rect.H}
	}

	if showList && leftRect.W > 0 {
		c.Fill(leftRect, ' ', th.PanelStyle())
		m.gitExt.issueListRect = leftRect
		stLbl := fallbackStr(m.gitExt.issueState, "open")
		hdrX := leftRect.X + 1
		hdrEnd := leftRect.X + leftRect.W - 1
		if m.gitExt.issueLimit > 0 && len(m.gitExt.issues) >= m.gitExt.issueLimit {
			hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "m:+30", kit.ToneNeutral, false, m.btnID("issue_more"), th, ctx)
			hdrEnd--
		}
		hdrEnd = m.drawHeaderButton(c, hdrEnd, hdrX, leftRect.Y, "F:"+stLbl, kit.ToneInfo, false, m.btnID("issue_state"), th, ctx)
		hdrEnd = m.drawHeaderButton(c, hdrEnd-1, hdrX, leftRect.Y, "+New", kit.ToneAccent, false, m.btnID("issue_new"), th, ctx)
		title := fmt.Sprintf("Issues (%d)", len(m.gitExt.issues))
		if m.gitExt.issuesLoading && !m.gitExt.issuesLoaded {
			title = "Issues…"
		}
		titleSt := th.PanelStyle().Foreground(th.TextMuted).Bold(true)
		if !m.gitExt.issueFocusDetail {
			titleSt = th.PanelStyle().Foreground(th.Accent).Bold(true)
		}
		c.DrawTextEllipsis(hdrX, leftRect.Y, max(1, hdrEnd-hdrX-1), title, titleSt)
		c.DrawHLine(leftRect.X, leftRect.Y+1, leftRect.W, '─', th.RuleStyle())

		listRect := layout.Rect{X: leftRect.X, Y: leftRect.Y + 2, W: leftRect.W, H: max(0, leftRect.H-2)}
		if len(m.gitExt.issues) == 0 {
			if m.gitExt.issuesLoading && !m.gitExt.issuesLoaded {
				m.renderCenteredMessage(c, listRect, th, "Loading issues…", "")
			} else {
				m.renderCenteredMessage(c, listRect, th, "No issues found", "n:New · F:State · /:Search · #:Jump")
			}
		} else {
			m.gitExt.issueList.SetCount(len(m.gitExt.issues))
			m.gitExt.issueList.Render(c, m.hits, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
				if idx < 0 || idx >= len(m.gitExt.issues) {
					return
				}
				is := m.gitExt.issues[idx]
				st := th.PanelStyle()
				bg := th.Surface0
				if selected {
					if !m.gitExt.issueFocusDetail {
						st = th.SelectionStyle()
						bg = th.SurfaceAccent
					} else {
						bg = th.Surface2
						st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
					}
				}
				rc.Fill(itemRect, ' ', st)
				x := itemRect.X + 1
				endX := itemRect.X + itemRect.W - 1
				glyph, gCol := issueStateGlyph(is, th)
				x += rc.DrawText(x, itemRect.Y, max(0, endX-x), glyph+" ", tcell.StyleDefault.Foreground(gCol).Background(bg).Bold(true))
				var metaParts []string
				if is.Author != "" {
					metaParts = append(metaParts, "@"+is.Author)
				}
				if is.Comments > 0 {
					metaParts = append(metaParts, fmt.Sprintf("💬%d", is.Comments))
				}
				if len(metaParts) > 0 && endX-x > 20 {
					meta := strings.Join(metaParts, " ")
					mw := render.MeasureWidth(meta)
					if endX-mw-1 > x+12 {
						rc.DrawText(endX-mw, itemRect.Y, mw, meta, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
						endX -= mw + 1
					}
				}
				rc.DrawTextEllipsis(x, itemRect.Y, max(1, endX-x), fmt.Sprintf("#%d %s", is.Number, is.Title), st)
			})
		}
	} else {
		m.gitExt.issueListRect = layout.Rect{}
	}

	if !showDetail || rightRect.W <= 0 {
		m.gitExt.issueDetailRect = layout.Rect{}
		return
	}
	if divX >= 0 {
		c.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
	}
	m.gitExt.issueDetailRect = rightRect
	c.Fill(rightRect, ' ', th.BaseStyle())
	if d := m.gitExt.issueDetail; d != nil && rightRect.H >= 3 {
		barX := rightRect.X + 1
		barEnd := rightRect.X + rightRect.W - 1
		if narrow {
			bw := kit.MeasureButton("← Issues")
			if barX+bw < barEnd {
				barX += kit.DrawButton(c, m.hits, barX, rightRect.Y, bw, kit.ButtonSpec{
					ID:    m.btnID("issue_back"),
					Label: "← Issues",
					Tone:  kit.ToneInfo,
				}, th) + 1
			}
		}
		barEnd = m.drawHeaderButton(c, barEnd, barX, rightRect.Y, "A:Agent", kit.ToneInfo, false, m.btnID("issue_agent"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "o:Web", kit.ToneNeutral, false, m.btnID("issue_open"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "y:URL", kit.ToneNeutral, false, m.btnID("issue_copy"), th, ctx)
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, "r:Comment", kit.ToneNeutral, false, m.btnID("issue_comment"), th, ctx)
		lbl := "x:Close"
		if strings.EqualFold(d.State, "CLOSED") {
			lbl = "x:Reopen"
		}
		barEnd = m.drawHeaderButton(c, barEnd-1, barX, rightRect.Y, lbl, kit.ToneWarning, false, m.btnID("issue_toggle"), th, ctx)
		titleSt := th.PanelStyle().Bold(true)
		if m.gitExt.issueFocusDetail {
			titleSt = titleSt.Foreground(th.Accent)
		}
		c.DrawTextEllipsis(barX, rightRect.Y, max(1, barEnd-barX-1), fmt.Sprintf("Issue #%d [%s]", d.Number, d.State), titleSt)
		c.DrawHLine(rightRect.X, rightRect.Y+1, rightRect.W, '─', th.RuleStyle())
		bodyRect := layout.Rect{X: rightRect.X, Y: rightRect.Y + 2, W: rightRect.W, H: rightRect.H - 2}
		if m.gitExt.issueMD != nil {
			m.gitExt.issueMD.Render(c, m.hits, bodyRect, th)
		}
	} else if rightRect.H >= 3 {
		if m.gitExt.issuesLoading && !m.gitExt.issuesLoaded {
			m.renderCenteredMessage(c, rightRect, th, "Loading issues…", "")
		} else {
			m.renderCenteredMessage(c, rightRect, th, "Select an issue", "n:New Issue · #:Jump #")
		}
	}
}
