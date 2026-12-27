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

func planHasIncompleteSteps(plan []appport.PlanEntryInfo) bool {
	for _, p := range plan {
		st := strings.ToLower(strings.TrimSpace(p.Status))
		if st != "completed" && st != "done" {
			return true
		}
	}
	return false
}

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
	allDone := done == len(m.depth.plan)
	chev := "▸"
	if m.depth.planExpanded {
		chev = "▾"
	}
	hdr := fmt.Sprintf("%s Plan %d/%d", chev, done, len(m.depth.plan))
	hdrCol := th.Accent
	if allDone && !m.depth.planExpanded {
		hdr = fmt.Sprintf("✓ Plan %d/%d completed", done, len(m.depth.plan))
		hdrCol = th.Success
	} else if current != "" && !m.depth.planExpanded {
		hdr += " · " + current
	}
	hdrRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
	c.DrawTextEllipsis(rect.X+1, rect.Y, max(1, rect.W-2), hdr, tcell.StyleDefault.Foreground(hdrCol).Background(bg).Bold(true))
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
	visibleSteps := rect.H - 1
	startIdx := 0
	if len(m.depth.plan) > visibleSteps {
		focusIdx := 0
		for i, p := range m.depth.plan {
			st := strings.ToLower(strings.TrimSpace(p.Status))
			if st == "in_progress" || st == "running" {
				focusIdx = i
				break
			}
		}
		if focusIdx == 0 {
			for i, p := range m.depth.plan {
				st := strings.ToLower(strings.TrimSpace(p.Status))
				if st != "completed" && st != "done" {
					focusIdx = i
					break
				}
			}
		}
		startIdx = max(0, min(len(m.depth.plan)-visibleSteps, focusIdx-visibleSteps/2))
	}
	for row := 0; row < visibleSteps && startIdx+row < len(m.depth.plan); row++ {
		p := m.depth.plan[startIdx+row]
		glyph := "○"
		col := th.TextMuted
		switch strings.ToLower(strings.TrimSpace(p.Status)) {
		case "completed", "done":
			glyph = "✓"
			col = th.Success
		case "in_progress", "running":
			if m.turnActive {
				glyph = m.spinnerGlyph()
			} else {
				glyph = "▸"
			}
			col = th.Info
		}
		y := rect.Y + 1 + row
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
		verified := 0
		for _, cr := range g.Criteria {
			if strings.EqualFold(cr.Status, "verified") {
				verified++
			}
		}
		critTag := ""
		if len(g.Criteria) > 0 {
			critTag = fmt.Sprintf(" · %d/%d", verified, len(g.Criteria))
		}
		lbl := fmt.Sprintf("◎ GOAL [%s %d/%d%s] %s", g.Status, g.Iteration, g.MaxIterations, critTag, g.Objective)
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
		countdown := ""
		if !l.Paused && strings.EqualFold(l.Status, "waiting") && strings.TrimSpace(l.NextRunAt) != "" {
			if ts, err := time.Parse(time.RFC3339, l.NextRunAt); err == nil {
				rem := max(time.Duration(0), ts.Sub(m.nowTime())).Round(time.Second)
				countdown = fmt.Sprintf(" · %02d:%02d", int(rem.Minutes()), int(rem.Seconds())%60)
			}
		}
		lbl := fmt.Sprintf("↻ LOOP [%s #%d%s] %s", l.Status, l.Iteration, countdown, l.Prompt)
		if l.Interval != "" {
			lbl = fmt.Sprintf("↻ LOOP %s [%s #%d%s] %s", l.Interval, l.Status, l.Iteration, countdown, l.Prompt)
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
		m.depth.infoModal.Render(c, hits, th, func(body *render.Canvas, bHits *render.HitMap, rect layout.Rect) {
			bg := th.PopupBG()
			body.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
			switch m.depth.infoKind {
			case infoMCP:
				m.renderMCPModalBody(body, rect, th)
			case infoPaste:
				m.renderPasteModalBody(body, rect, th)
			case infoHelp:
				m.renderHelpModalBody(body, rect, th)
			case infoGoal:
				m.renderGoalModalBody(body, bHits, rect, th)
			case infoLoop:
				m.renderLoopModalBody(body, bHits, rect, th)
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
	pastes := m.composer.Pastes()
	if len(pastes) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "(no folded pastes)", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.depth.pasteSel >= len(pastes) {
		m.depth.pasteSel = len(pastes) - 1
	}
	type pasteLine struct {
		text  string
		style tcell.Style
	}
	baseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	selSt := th.SelectionStyle().Bold(true)
	hdrSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	var lines []pasteLine
	for i, p := range pastes {
		prefix := "  "
		st := hdrSt
		if i == m.depth.pasteSel {
			prefix = "▸ "
			st = selSt
		}
		lines = append(lines, pasteLine{
			text:  fmt.Sprintf("%sPaste #%d (%d lines, %d chars)", prefix, p.ID, p.Lines, len([]rune(p.Text))),
			style: st,
		})
		for _, ln := range strings.Split(p.Text, "\n") {
			lines = append(lines, pasteLine{text: "  " + ln, style: baseSt})
		}
		lines = append(lines, pasteLine{text: "", style: baseSt})
	}
	start := min(m.depth.infoScroll, max(0, len(lines)-1))
	for row := 0; row < rect.H && start+row < len(lines); row++ {
		pl := lines[start+row]
		if pl.style == selSt {
			c.Fill(layout.Rect{X: rect.X, Y: rect.Y + row, W: rect.W, H: 1}, ' ', selSt)
		}
		c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), pl.text, pl.style)
	}
}

func (m *Model) renderHelpModalBody(c *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	lines := []string{
		"Shortcuts:",
		"  Enter / Shift+Enter   Send prompt / Insert newline",
		"  Tab                   Cycle mode (auto/plan/ask/bypass)",
		"  Ctrl+G                Queue follow-up prompt while running",
		"  Esc / Ctrl+C          Cancel active turn (Esc also toggles browse)",
		"  Ctrl+R                Reverse fuzzy search prompt history",
		"  Ctrl+Z / Ctrl+Y       Undo / Redo in composer",
		"  Ctrl+V / Alt+E        Attach clipboard image / Edit folded paste",
		"  Ctrl+O / t            Toggle latest thinking/tool / Toggle all thinking",
		"  Ctrl+T                Toggle Plan progress bar",
		"  Esc Esc               Quick Rewind checkpoint picker",
		"  j/k, [/], {/}, y/Y    Browse scroll, blocks, replies/code, copy",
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

// --- Exploratory Grouping & Duration Helpers ---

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
	if !item.CreatedAt.IsZero() && (isToolRunning(item) || (item.Kind == "thinking" && !item.Finished && m.turnActive)) {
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
		m.depth.planManualToggle = true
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
