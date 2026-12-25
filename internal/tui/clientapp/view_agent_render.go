package clientapp

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/tui/md"
	"github.com/gdamore/tcell/v3"
)

// CollectSearchMatches scans rendered lines of paneUID for lowerQ.
func (v *agentView) CollectSearchMatches(paneUID, lowerQ string, th Theme) []SearchMatch {
	v.mu.RLock()
	ag := v.snapshot
	if paneUID != "" {
		if cached, ok := v.snapshots[paneUID]; ok {
			ag = cached
		}
	}
	var expanded map[string]bool
	key := paneUID
	if key == "" {
		key = "_default"
	}
	if st := v.paneStates[key]; st != nil && len(st.expandedItems) > 0 {
		expanded = make(map[string]bool, len(st.expandedItems))
		for k, val := range st.expandedItems {
			expanded[k] = val
		}
	}
	w := v.renderW
	mdr := v.mdRenderer
	v.mu.RUnlock()
	if w <= 0 {
		w = 80
	}
	if th.Name == "" {
		th = DarkTheme()
	}
	lines := buildAgentLines(ag, expanded, w, th, mdr)
	var out []SearchMatch
	for li, ln := range lines {
		for _, span := range findLineMatches(ln.plain, lowerQ) {
			out = append(out, SearchMatch{
				View:    ViewAgent,
				PaneUID: paneUID,
				LineIdx: li,
				ColByte: span[0],
				LenByte: span[1],
				Text:    ln.plain,
				Snippet: ln.plain[span[0] : span[0]+span[1]],
				ItemIdx: ln.itemIdx,
			})
		}
	}
	return out
}

// ScrollToMatch centers the agent viewport on lineIdx for paneUID.
func (v *agentView) ScrollToMatch(paneUID string, lineIdx int) int {
	v.mu.Lock()
	bodyH := v.bodyH
	if bodyH <= 0 {
		bodyH = 16
	}
	target := max(0, lineIdx-bodyH/2)
	if v.lineCount > 0 {
		maxScroll := max(0, v.lineCount-bodyH)
		if target > maxScroll {
			target = maxScroll
		}
	}
	v.ensurePaneStateLocked(paneUID).scrollOffset = target
	v.mu.Unlock()
	return target
}

// ExtractCopyText returns the visible or latest assistant turn text for clipboard copy.
func (v *agentView) ExtractCopyText(paneUID string, th Theme) (string, string) {
	v.mu.RLock()
	ag := v.snapshot
	if paneUID != "" {
		if cached, ok := v.snapshots[paneUID]; ok {
			ag = cached
		}
	}
	key := paneUID
	if key == "" {
		key = "_default"
	}
	var scroll int
	var expanded map[string]bool
	if st := v.paneStates[key]; st != nil {
		scroll = st.scrollOffset
		if len(st.expandedItems) > 0 {
			expanded = make(map[string]bool, len(st.expandedItems))
			for k, val := range st.expandedItems {
				expanded[k] = val
			}
		}
	}
	w := v.renderW
	bodyH := v.bodyH
	mdr := v.mdRenderer
	v.mu.RUnlock()

	if len(ag.Items) == 0 {
		return "", ""
	}
	if scroll > 0 {
		if w <= 0 {
			w = 80
		}
		if th.Name == "" {
			th = DarkTheme()
		}
		lines := buildAgentLines(ag, expanded, w, th, mdr)
		bh := max(1, bodyH)
		maxScroll := max(0, len(lines)-bh)
		if scroll < maxScroll && scroll < len(lines) {
			idx := lines[scroll].itemIdx
			if idx >= 0 && idx < len(ag.Items) {
				if txt := transcriptItemCopyText(ag.Items[idx]); txt != "" {
					return txt, "agent turn"
				}
			}
		}
	}
	for i := len(ag.Items) - 1; i >= 0; i-- {
		if ag.Items[i].Kind == "assistant" {
			if txt := transcriptItemCopyText(ag.Items[i]); txt != "" {
				return txt, "agent turn"
			}
		}
	}
	for i := len(ag.Items) - 1; i >= 0; i-- {
		if txt := transcriptItemCopyText(ag.Items[i]); txt != "" {
			return txt, "agent turn"
		}
	}
	return "", ""
}

func transcriptItemCopyText(it appport.TranscriptItem) string {
	if strings.TrimSpace(it.Text) != "" {
		return it.Text
	}
	if strings.TrimSpace(it.Detail) != "" {
		return it.Detail
	}
	return strings.TrimSpace(it.Summary)
}

type agentRenderedLine struct {
	itemIdx int
	indent  int
	mdLine  *md.RenderedLine
	plain   string
	style   tcell.Style
}

func renderedMDLineText(ml md.RenderedLine) string {
	if len(ml.Runs) == 0 {
		return ml.Text
	}
	var b strings.Builder
	for _, run := range ml.Runs {
		b.WriteString(run.Text)
	}
	return b.String()
}

func buildAgentLines(ag appport.AgentTranscriptSnapshot, expanded map[string]bool, width int, th Theme, mdr *md.Renderer) []agentRenderedLine {
	if width <= 0 {
		width = 80
	}
	if mdr == nil {
		mdr = newClientMDRendererWithTheme(th)
	}
	var allLines []agentRenderedLine
	addPlain := func(itemIdx, indent int, text string, st tcell.Style) {
		allLines = append(allLines, agentRenderedLine{itemIdx: itemIdx, indent: indent, plain: text, style: st})
	}
	for i, it := range ag.Items {
		key := it.ID
		if key == "" {
			key = fmt.Sprintf("idx:%d", i)
		}
		isExp := expanded[key]
		switch it.Kind {
		case "thinking":
			badge := "▸"
			if isExp {
				badge = "▾"
			}
			addPlain(i, 0, fmt.Sprintf("%s thinking: %s", badge, oneLinePreview(it.Text, width-14)), th.Muted)
			if isExp {
				for _, ln := range strings.Split(it.Text, "\n") {
					addPlain(i, 2, ln, th.Muted)
				}
			}
		case "tool":
			badge := "▸"
			if isExp {
				badge = "▾"
			}
			title := it.Title
			if title == "" {
				title = it.ToolName
			}
			stStyle := th.ToolNeutral
			if it.ToolStatus == "failed" {
				stStyle = th.Danger
			} else if it.ToolStatus == "running" {
				stStyle = th.Warning
			}
			line := fmt.Sprintf("%s [%s] %s", badge, it.ToolStatus, title)
			if it.Summary != "" {
				line += " · " + it.Summary
			}
			addPlain(i, 0, line, stStyle)
			if isExp && it.Detail != "" {
				for _, ln := range strings.Split(it.Detail, "\n") {
					dStyle := th.Muted
					if strings.HasPrefix(ln, "+") {
						dStyle = th.DiffAdd
					} else if strings.HasPrefix(ln, "-") {
						dStyle = th.DiffDel
					}
					addPlain(i, 2, ln, dStyle)
				}
			}
		case "error":
			addPlain(i, 0, "error: "+oneLinePreview(it.Text, width-8), th.Danger)
		case "user":
			for li, ln := range strings.Split(it.Text, "\n") {
				if li == 0 {
					addPlain(i, 0, "user: "+ln, th.UserRole)
				} else {
					addPlain(i, 2, ln, th.UserRole)
				}
			}
		case "assistant":
			mdLines := mdr.Render(it.Text, max(8, width-2), md.RenderOpts{AgentOutput: true}, nil)
			if len(mdLines) == 0 {
				addPlain(i, 0, "assistant: ", th.Base)
			} else {
				for li := range mdLines {
					ml := mdLines[li]
					indent := 2
					if li == 0 {
						indent = 0
					}
					allLines = append(allLines, agentRenderedLine{
						itemIdx: i,
						indent:  indent,
						mdLine:  &ml,
						plain:   renderedMDLineText(ml),
					})
				}
			}
		default:
			prefix := it.Kind + ": "
			for li, ln := range strings.Split(it.Text, "\n") {
				if li == 0 {
					addPlain(i, 0, prefix+ln, th.Base)
				} else {
					addPlain(i, 2, ln, th.Base)
				}
			}
		}
	}
	return allLines
}

// Draw renders the Agent pane header, permission cards, and transcript into r.
func (v *agentView) Draw(scr tcell.Screen, r Rect, paneUID string, focused, connected bool, th Theme, search SearchViewOverlay) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	ag := v.snapshot
	if paneUID != "" {
		if cached, ok := v.snapshots[paneUID]; ok {
			ag = cached
		}
	}
	key := paneUID
	if key == "" {
		key = "_default"
	}
	var scroll int
	var expanded map[string]bool
	if st := v.paneStates[key]; st != nil {
		scroll = st.scrollOffset
		if len(st.expandedItems) > 0 {
			expanded = make(map[string]bool, len(st.expandedItems))
			for k, val := range st.expandedItems {
				expanded[k] = val
			}
		}
	}
	mdr := v.mdRenderer
	v.mu.RUnlock()

	if th.Name == "" {
		th = DarkTheme()
	}
	if mdr == nil {
		mdr = newClientMDRendererWithTheme(th)
	}

	y := r.Y
	hdrStyle := th.TitleInactive
	if focused {
		hdrStyle = th.TitleActive
	}
	meta := fmt.Sprintf("Agent %s (%s) state=%s items=%d perms=%d tok=%d/%d",
		ag.Model, ag.Mode, ag.State, len(ag.Items), len(ag.Permissions), ag.InputTokens, ag.OutputTokens)
	if ag.CostUSD > 0 {
		meta += fmt.Sprintf(" $%.4f", ag.CostUSD)
	}
	drawClippedText(scr, r.X, y, r.W, meta, hdrStyle)
	y++

	for _, p := range ag.Permissions {
		if y >= r.Y+r.H {
			break
		}
		opts := "y:once n:deny"
		if p.CanAlways {
			opts = "y:once a:always n:deny"
		}
		drawClippedText(scr, r.X, y, r.W, fmt.Sprintf("[PERMISSION %s] %s (%s) — %s", p.ID, p.Title, p.ToolName, opts), th.Permission)
		y++
		if p.Detail != "" && y < r.Y+r.H {
			drawClippedText(scr, r.X+2, y, r.W-2, strings.ReplaceAll(p.Detail, "\n", " "), th.Muted)
			y++
		}
	}

	bodyH := r.Y + r.H - y
	if bodyH <= 0 {
		return
	}

	allLines := buildAgentLines(ag, expanded, r.W, th, mdr)
	maxScroll := max(0, len(allLines)-bodyH)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	if focused {
		v.mu.Lock()
		widthChanged := v.renderW != r.W
		v.lineCount = len(allLines)
		v.bodyH = bodyH
		v.renderW = r.W
		st := v.ensurePaneStateLocked(paneUID)
		if st.scrollOffset > maxScroll && (len(allLines) > 0 || connected) {
			st.scrollOffset = maxScroll
		}
		v.mu.Unlock()
		if widthChanged && search.Active && search.OnWidthChange != nil {
			search = search.OnWidthChange()
		}
	}

	for idx := scroll; idx < len(allLines) && y < r.Y+r.H; idx++ {
		ln := allLines[idx]
		x := r.X + ln.indent
		availW := r.W - ln.indent
		if availW <= 0 {
			continue
		}
		if ln.mdLine != nil {
			drawRenderedMDLine(scr, x, y, availW, *ln.mdLine)
		} else {
			drawClippedText(scr, x, y, availW, ln.plain, ln.style)
		}
		if search.Active && len(search.Matches) > 0 {
			var lineMatches []SearchMatch
			curLocal := -1
			for mi, m := range search.Matches {
				if m.LineIdx == idx {
					if mi == search.Current {
						curLocal = len(lineMatches)
					}
					lineMatches = append(lineMatches, m)
				}
			}
			if len(lineMatches) > 0 {
				highlightLineMatches(scr, x, y, availW, ln.plain, lineMatches, curLocal, 0, th)
			}
		}
		y++
	}
}

func oneLinePreview(s string, maxChars int) string {
	return truncateDisplayWidth(s, maxChars)
}
