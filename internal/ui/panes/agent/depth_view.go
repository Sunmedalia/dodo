package agent

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) planBarHeight(availH int) int {
	if len(m.depth.plan) == 0 || availH < 4 {
		return 0
	}
	if !m.depth.planExpanded {
		return 1
	}
	return min(len(m.depth.plan)+1, min(6, availH-2))
}

func (m *Model) renderPlanBar(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 || len(m.depth.plan) == 0 {
		return
	}
	bg := th.Surface1
	baseSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	c.Fill(rect, ' ', baseSt)

	done := 0
	current := ""
	for _, p := range m.depth.plan {
		st := strings.ToLower(strings.TrimSpace(p.Status))
		if st == "completed" || st == "done" {
			done++
		} else if current == "" && (st == "in_progress" || st == "running") {
			current = p.Content
		}
	}
	chev := "▸"
	if m.depth.planExpanded {
		chev = "▾"
	}
	hdr := fmt.Sprintf("%s Plan %d/%d", chev, done, len(m.depth.plan))
	if current != "" && !m.depth.planExpanded {
		hdr += " · " + current
	}
	hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), hdr, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	if hits != nil {
		hits.Add(render.HitTarget{
			Rect:   hdrRect,
			Kind:   render.HitButton,
			ID:     "agent:plan_toggle",
			Data:   planToggleHit{},
			ZIndex: 15,
		})
	}
	if !m.depth.planExpanded || rect.H <= 1 {
		return
	}
	for i := 0; i < len(m.depth.plan) && i+1 < rect.H; i++ {
		p := m.depth.plan[i]
		glyph := "○"
		col := th.TextMuted
		switch strings.ToLower(strings.TrimSpace(p.Status)) {
		case "completed", "done":
			glyph = "✓"
			col = th.Success
		case "in_progress", "running":
			glyph = "●"
			col = th.Info
		}
		y := rect.Y + 1 + i
		c.DrawText(rect.X+2, y, 2, glyph+" ", tcell.StyleDefault.Foreground(col).Background(bg).Bold(true))
		c.DrawTextEllipsis(rect.X+4, y, max(1, rect.W-5), p.Content, baseSt)
	}
}

func (m *Model) runModeBannerHeight(availH int) int {
	if availH < 4 {
		return 0
	}
	if m.depth.goal != nil && (m.depth.goal.Active || m.depth.goal.Resumable) {
		return 1
	}
	if m.depth.loop != nil && m.depth.loop.Active {
		return 1
	}
	return 0
}

func (m *Model) renderRunModeBanner(c *render.Canvas, hits *render.HitMap, rect layout.Rect, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	bg := th.Surface1
	baseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', baseSt)

	rightX := rect.X + rect.W - 1
	drawBtn := func(id, label string, tone kit.BadgeTone, kind, action string) {
		w := kit.MeasureButton(label)
		if rightX-w <= rect.X+12 {
			return
		}
		rightX -= w
		kit.DrawButton(c, hits, rightX, rect.Y, w, kit.ButtonSpec{
			ID:     id,
			Label:  label,
			Tone:   tone,
			ZIndex: 16,
			Data:   runModeBtnHit{kind: kind, action: action},
		}, th)
		rightX--
	}

	if g := m.depth.goal; g != nil && (g.Active || g.Resumable) {
		drawBtn("agent:goal:stop", "Stop", kit.ToneError, "goal", "stop")
		if g.Active {
			drawBtn("agent:goal:pause", "Pause", kit.ToneWarning, "goal", "pause")
		} else if g.Resumable {
			drawBtn("agent:goal:resume", "Resume", kit.ToneSuccess, "goal", "resume")
		}
		lbl := fmt.Sprintf("◎ GOAL [%s %d/%d] %s", g.Status, g.Iteration, g.MaxIterations, g.Objective)
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rightX-rect.X-1), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		return
	}
	if l := m.depth.loop; l != nil && l.Active {
		drawBtn("agent:loop:stop", "Stop", kit.ToneError, "loop", "stop")
		drawBtn("agent:loop:trigger", "Now", kit.ToneInfo, "loop", "trigger")
		if l.Paused {
			drawBtn("agent:loop:resume", "Resume", kit.ToneSuccess, "loop", "resume")
		} else {
			drawBtn("agent:loop:pause", "Pause", kit.ToneWarning, "loop", "pause")
		}
		lbl := fmt.Sprintf("↻ LOOP [%s #%d] %s", l.Status, l.Iteration, l.Prompt)
		if l.Interval != "" {
			lbl = fmt.Sprintf("↻ LOOP %s [%s #%d] %s", l.Interval, l.Status, l.Iteration, l.Prompt)
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rightX-rect.X-1), lbl, tcell.StyleDefault.Foreground(th.Info).Background(bg).Bold(true))
	}
}

func (m *Model) renderDepthOverlays(c *render.Canvas, hits *render.HitMap, th theme.Theme) {
	if m.depth.formKind != formNone && m.depth.formModal != nil {
		m.depth.formModal.Render(c, hits, th)
	}
	if m.depth.confirmModal != nil {
		m.depth.confirmModal.Render(c, hits, th)
	}
	if m.depth.infoKind != infoNone && m.depth.infoModal != nil {
		m.depth.infoModal.Render(c, hits, th, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
			bg := th.PopupBG()
			body.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
			switch m.depth.infoKind {
			case infoMCP:
				m.renderMCPModalBody(body, rect, th)
			case infoPaste:
				m.renderPasteModalBody(body, rect, th)
			case infoHelp:
				m.renderHelpModalBody(body, rect, th)
			}
		})
	}
}

func (m *Model) renderMCPModalBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	if len(m.depth.mcpServers) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No MCP servers configured in this workspace.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	start := 0
	if rect.H > 0 && m.depth.mcpSel >= rect.H {
		start = m.depth.mcpSel - rect.H + 1
	}
	for row := 0; row < rect.H && start+row < len(m.depth.mcpServers); row++ {
		idx := start + row
		srv := m.depth.mcpServers[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.depth.mcpSel {
			st = th.SelectionStyle()
		}
		c.Fill(layout.Rect{X: rect.X, Y: rect.Y + row, W: rect.W, H: 1}, ' ', st)
		line := fmt.Sprintf("• %s [%s] (%d tools)", srv.Name, nonEmpty(srv.Status, "unknown"), srv.ToolCount)
		if srv.Error != "" {
			line += " — " + srv.Error
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), line, st)
	}
}

func (m *Model) renderPasteModalBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	var lines []string
	for _, p := range m.composer.Pastes() {
		lines = append(lines, fmt.Sprintf("=== Paste #%d (%d lines, %d chars) ===", p.ID, p.Lines, len([]rune(p.Text))))
		lines = append(lines, strings.Split(p.Text, "\n")...)
		lines = append(lines, "")
	}
	if len(lines) == 0 {
		lines = []string{"(no folded pastes)"}
	}
	start := min(m.depth.infoScroll, max(0, len(lines)-1))
	for row := 0; row < rect.H && start+row < len(lines); row++ {
		c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), lines[start+row], tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
	}
}

func (m *Model) renderHelpModalBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	lines := []string{
		"Shortcuts:",
		"  Enter / Shift+Enter   Send prompt / Insert newline",
		"  Ctrl+G                Queue follow-up prompt while running",
		"  Ctrl+C                Cancel active turn or clear draft",
		"  Ctrl+R                Reverse fuzzy search prompt history",
		"  Ctrl+Z / Ctrl+Y       Undo / Redo in composer",
		"  Ctrl+V                Attach image from system clipboard",
		"  Ctrl+O                Cycle Thinking display (collapsed/expanded/hidden)",
		"  Ctrl+T                Toggle Plan progress bar",
		"  Esc Esc               Quick Rewind checkpoint picker",
		"",
		"Slash Commands:",
	}
	for _, sc := range m.allSlashCommands() {
		lines = append(lines, fmt.Sprintf("  %-18s %s", strings.TrimSpace(sc.cmd+" "+sc.args), sc.desc))
	}
	start := min(m.depth.infoScroll, max(0, len(lines)-1))
	for row := 0; row < rect.H && start+row < len(lines); row++ {
		c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), lines[start+row], tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
	}
}

// --- Exploratory Tool Grouping & Duration Helpers ---

func isExploratoryTool(item appport.TranscriptItem) bool {
	if item.Kind != "tool" || isToolRunning(item) || isToolFailed(item) {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(item.ToolName))
	switch name {
	case "read", "read_file", "view_file", "grep", "grep_search", "glob", "find_by_name", "list_dir", "outline", "search", "mcp_tool_search":
		return true
	}
	return strings.HasPrefix(name, "read_") || strings.HasPrefix(name, "list_") || strings.HasPrefix(name, "grep")
}

func (m *Model) exploratoryGroupRunAt(idx int) (start, end int, grouped bool) {
	if idx < 0 || idx >= len(m.items) || !isExploratoryTool(m.items[idx]) {
		return idx, idx, false
	}
	s := idx
	for s > 0 && isExploratoryTool(m.items[s-1]) {
		s--
	}
	e := idx
	for e+1 < len(m.items) && isExploratoryTool(m.items[e+1]) {
		e++
	}
	if e-s+1 < 2 {
		return idx, idx, false
	}
	return s, e, true
}

func formatDurationMs(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func (m *Model) itemElapsedLabel(item appport.TranscriptItem) string {
	if item.DurationMs > 0 {
		return formatDurationMs(item.DurationMs)
	}
	if isToolRunning(item) && !item.CreatedAt.IsZero() {
		d := m.nowTime().Sub(item.CreatedAt)
		if d > 0 {
			return formatDurationMs(d.Milliseconds())
		}
	}
	return ""
}

func (m *Model) turnElapsedLabel() string {
	if !m.turnActive || m.depth.turnStartedAt.IsZero() {
		return ""
	}
	d := m.nowTime().Sub(m.depth.turnStartedAt)
	if d < time.Second {
		return ""
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func (m *Model) handleDepthHit(data any, ctx pane.Context) (bool, any) {
	switch h := data.(type) {
	case planToggleHit:
		m.depth.planExpanded = !m.depth.planExpanded
		return true, nil
	case runModeBtnHit:
		return true, m.runModeCmd(appport.AgentRunModeRequest{
			Target: m.paneUID,
			Kind:   h.kind,
			Action: h.action,
		})
	}
	_ = ctx
	return false, nil
}
