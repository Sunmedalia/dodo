package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *gitController) drawIssueDetailPanel(ws *core.Workspace, r core.Rect, st *issueState, v *diffPaneView, focused bool, narrow bool) {
	a := c.a
	v.issueDetailRect = r
	a.fill(r, a.styles.Base)
	if r.W < 8 || r.H < 3 {
		return
	}
	var d *issueDetail
	if v.issueNumber > 0 {
		d = st.details[v.issueNumber]
	}

	hdrR := core.Rect{X: r.X, Y: r.Y, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	x := r.X + 1
	if narrow {
		back := " " + a.arrowLeft() + " Issues "
		bw := a.drawPill(x, r.Y, back, a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, func() { v.issueFocusList = true })
		x += bw + 1
	}

	if d != nil && d.issue != nil {
		iss := d.issue
		pill := func(lbl string, pst tcell.Style, click func()) {
			pw := displayWidth(lbl)
			if x+pw > r.X+r.W-1 {
				return
			}
			a.drawPill(x, r.Y, lbl, pst)
			a.registerClick(core.Rect{X: x, Y: r.Y, W: pw, H: 1}, click)
			x += pw + 1
		}
		pill(" Comment ", a.styles.Surface.Foreground(a.palette.Accent), func() {
			c.openCommentIssueModal(ws, iss)
		})
		toggleLbl := " Close "
		toggleSt := a.styles.Surface.Foreground(a.palette.Danger)
		if strings.EqualFold(iss.State, "CLOSED") {
			toggleLbl = " Reopen "
			toggleSt = a.styles.Surface.Foreground(a.palette.Success)
		}
		pill(toggleLbl, toggleSt, func() {
			c.confirmToggleIssueState(ws, iss)
		})
		pill(" Web ", a.styles.Surface.Foreground(a.palette.Muted), func() {
			c.openIssueInBrowserAsync(workspaceRootOf(a, ws), iss.Number)
		})
		pill(" "+a.arrowRight()+"Agent ", a.styles.Surface.Foreground(a.palette.Info).Bold(true), func() {
			c.sendIssueToAgent(iss)
		})
	} else {
		a.put(x, r.Y, max(0, r.X+r.W-x-1), a.fit("Issue Detail", max(0, r.X+r.W-x-1)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	bodyR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-1)}
	if bodyR.H <= 0 {
		return
	}
	w := max(4, bodyR.W-3)
	loading := d != nil && d.loading
	cacheKey := issueRowsCacheKey{
		number:  v.issueNumber,
		width:   w,
		focused: focused,
		palette: a.palette,
		ascii:   a.ascii,
	}
	if d != nil {
		cacheKey.detailSeq = d.seq
	}

	var rows []richDetailRow
	if !loading && v.issueRowsCacheValid && v.issueRowsCacheKey == cacheKey {
		rows = v.issueCachedRows
	} else {
		rows = c.buildIssueDetailRows(v.issueNumber, d, w, focused)
		if !loading {
			v.issueRowsCacheKey = cacheKey
			v.issueCachedRows = rows
			v.issueRowsCacheValid = true
		} else {
			v.issueRowsCacheValid = false
		}
	}

	total := len(rows)
	if v.issueScroll > max(0, total-bodyR.H) {
		v.issueScroll = max(0, total-bodyR.H)
	}
	if v.issueScroll < 0 {
		v.issueScroll = 0
	}
	for i := 0; i < min(bodyR.H, total-v.issueScroll); i++ {
		row := rows[v.issueScroll+i]
		y := bodyR.Y + i
		a.drawRenderedLine(bodyR.X+1, y, w, row.line)
	}
	a.drawScrollbar(bodyR.X+bodyR.W-1, bodyR.Y, bodyR.H, total, v.issueScroll, bodyR.H)
}

func (c *gitController) buildIssueDetailRows(number int, d *issueDetail, w int, focused bool) []richDetailRow {
	a := c.a
	var rows []richDetailRow
	addText := func(text string, style tcell.Style) {
		rows = append(rows, richDetailRow{line: renderedLine{text: text, style: style}})
	}
	addWrapped := func(text string, style tcell.Style) {
		for _, ln := range wrapText(text, w) {
			addText(ln, style)
		}
	}
	addMarkdown := func(md string) {
		for _, rl := range a.renderMarkdown(md, max(4, w-2), mdRenderOpts{ShowCodeLineNums: false}) {
			rows = append(rows, richDetailRow{line: rl})
		}
	}

	base := a.styles.Base
	muted := base.Foreground(a.palette.Muted)
	header := base.Foreground(a.palette.Muted).Bold(true)
	if focused {
		header = base.Foreground(a.palette.Accent).Bold(true)
	}

	switch {
	case number <= 0:
		addText("Select an issue from the list, or press C to create a new issue.", muted)
		return rows
	case d == nil || d.loading:
		addText(spinnerGlyph(a.animFrame, a.ascii)+fmt.Sprintf(" Loading issue #%d via gh", number)+a.ellipsis(), muted)
		return rows
	case d.err != nil:
		addWrapped(a.warnGlyph()+" "+d.err.Error(), a.styles.Warning)
		addText("Requires the GitHub CLI: install gh and run `gh auth login`.", muted)
		return rows
	case d.issue == nil:
		addText(fmt.Sprintf("Issue #%d not found.", number), muted)
		return rows
	}

	iss := d.issue
	addWrapped(fmt.Sprintf("#%d  %s", iss.Number, iss.Title), base.Foreground(a.palette.Accent).Bold(true))

	state := strings.ToUpper(iss.State)
	stateSt := a.styles.Success
	if state == "CLOSED" {
		stateSt = base.Foreground(a.palette.Info)
		if iss.StateReason != "" {
			state += " (" + humanEnum(iss.StateReason, "") + ")"
		}
	}
	meta := state + "  @" + fallback(iss.Author, "user")
	if t, err := time.Parse(time.RFC3339, iss.UpdatedAt); err == nil {
		meta += a.dotSep() + "updated " + t.Local().Format("2006-01-02 15:04")
	}
	addText(meta, stateSt.Bold(true))

	if len(iss.Labels) > 0 {
		var names []string
		for _, l := range iss.Labels {
			names = append(names, "["+l.Name+"]")
		}
		addWrapped("Labels: "+strings.Join(names, " "), base.Foreground(a.palette.Info))
	}
	if len(iss.Assignees) > 0 {
		addWrapped("Assignees: @"+strings.Join(iss.Assignees, ", @"), muted)
	}
	if iss.Milestone != "" {
		addText("Milestone: "+iss.Milestone, muted)
	}

	addText("", base)
	addText("DESCRIPTION", header)
	if strings.TrimSpace(iss.Body) == "" {
		addText("  (no description)", muted)
	} else {
		addMarkdown(strings.TrimSpace(iss.Body))
	}

	if len(iss.Comments) > 0 {
		addText("", base)
		addText(fmt.Sprintf("COMMENTS (%d)", len(iss.Comments)), header)
		for _, cm := range iss.Comments {
			ts := ""
			if t, err := time.Parse(time.RFC3339, cm.CreatedAt); err == nil {
				ts = a.dotSep() + t.Local().Format("2006-01-02 15:04")
			}
			addText("@"+fallback(cm.Author, "user")+ts, base.Foreground(a.palette.Info).Bold(true))
			if strings.TrimSpace(cm.Body) != "" {
				addMarkdown(strings.TrimSpace(cm.Body))
			}
			addText("", base)
		}
	}

	if iss.URL != "" {
		addText("", base)
		addText(iss.URL, base.Foreground(a.palette.Info).Underline(true))
	}
	return rows
}
