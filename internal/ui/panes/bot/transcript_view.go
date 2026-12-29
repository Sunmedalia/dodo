package bot

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/term/md"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type renderedRow struct {
	text  string
	style tcell.Style
	mdLn  *md.RenderedLine
	bg    tcell.Color
	hasBG bool
}

func (m *Model) renderTranscript(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	m.txRect = rect
	m.sbRect = layout.Rect{}
	m.maxScroll = 0
	c.Fill(rect, ' ', th.BaseStyle())
	if rect.W <= 0 || rect.H <= 0 {
		return
	}

	contentW := max(1, rect.W-3)
	if rect.W >= 14 {
		contentW = rect.W - 4 // leave 2 left cols + 1 right margin + 1 scrollbar col
	}

	rows := m.buildTranscriptRows(contentW, th, ctx)
	total := len(rows)
	m.maxScroll = max(0, total-rect.H)
	if m.scroll > m.maxScroll {
		m.scroll = m.maxScroll
	}
	if m.scroll < 0 {
		m.scroll = 0
	}

	start := max(0, total-rect.H-m.scroll)
	for r := 0; r < rect.H && start+r < total; r++ {
		item := rows[start+r]
		rowRect := layout.Rect{X: rect.X + 1, Y: rect.Y + r, W: contentW, H: 1}
		if item.hasBG {
			c.Fill(layout.Rect{X: rect.X, Y: rect.Y + r, W: max(1, rect.W-1), H: 1}, ' ', tcell.StyleDefault.Background(item.bg))
		}
		if item.mdLn != nil {
			if item.hasBG {
				kit.DrawRenderedLineOnBG(c, rowRect, *item.mdLn, th.Surface0, item.bg)
			} else {
				kit.DrawRenderedLine(c, rowRect, *item.mdLn)
			}
		} else {
			c.DrawText(rowRect.X, rowRect.Y, rowRect.W, item.text, item.style)
		}
	}

	if total > rect.H && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: rect.H}
		m.sbRect = sbRect
		c.DrawScrollbar(sbRect, total, rect.H, start,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0),
			tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0))
		m.hits.Add(render.HitTarget{Rect: sbRect, Kind: render.HitScrollTrack, ID: m.btnID("scroll"), ZIndex: 20})
	}

	if m.scroll > 0 && rect.H >= 4 && rect.W >= 24 {
		jLbl := " " + uiGlyph(ctx, "↓", "v") + " Jump to latest "
		jw := render.MeasureWidth(jLbl)
		jx := rect.X + rect.W - jw - 2
		jy := rect.Y + rect.H - 1
		if jx > rect.X+2 {
			jRect := layout.Rect{X: jx, Y: jy, W: jw, H: 1}
			jSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
			if ctx.HasHover && jRect.Contains(ctx.HoverX, ctx.HoverY) {
				jSt = th.BadgeStyle(th.Accent)
			}
			c.DrawText(jx, jy, jw, jLbl, jSt)
			m.hits.Add(render.HitTarget{Rect: jRect, Kind: render.HitButton, ID: m.btnID("jump_latest"), ZIndex: 25})
		}
	}

	// Render clickable setup button when an unconfigured LLM bot is showing its onboarding card.
	if len(m.snap.Messages) == 0 && m.loaded && !m.snap.Configured && !strings.EqualFold(m.snap.Driver, "harness") && rect.H >= 6 {
		bx := rect.X + 2
		by := rect.Y + min(rect.H-2, 5)
		btnW := kit.MeasureButton("Open Bot Settings")
		if btnW > 0 && bx+btnW < rect.X+rect.W {
			bRect := layout.Rect{X: bx, Y: by, W: btnW, H: 1}
			kit.DrawButton(c, m.hits, bx, by, btnW, kit.ButtonSpec{
				ID:      m.btnID("settings"),
				Label:   "Open Bot Settings",
				Tone:    kit.ToneAccent,
				Hovered: ctx.HasHover && bRect.Contains(ctx.HoverX, ctx.HoverY),
				Active:  true,
				ZIndex:  20,
			}, th)
		}
	}
}

func (m *Model) buildTranscriptRows(width int, th theme.Theme, ctx pane.Context) []renderedRow {
	var rows []renderedRow

	if len(m.snap.Messages) == 0 {
		if m.loaded && !m.snap.Configured && !strings.EqualFold(m.snap.Driver, "harness") {
			rows = append(rows,
				renderedRow{text: "Bot LLM Setup Required", style: th.WarningStyle().Bold(true)},
				renderedRow{text: "Press S or click below to configure a provider/model, or switch this Bot to reuse an external harness CLI in the Bots sidebar.", style: th.SecondaryStyle()},
			)
			return wrapPlainRows(rows, width)
		}
		welcomeMD := fmt.Sprintf(
			"### %s (`%s`)\n\n"+
				"Ready in **`%s`** mode. Operate workspaces, worktrees, terminals, external CLI agents, groups, and scripts.\n\n"+
				"- Click **`%s`** in the top bar (or `/mode`) to toggle `bypass` / `confirm` / `read-only`\n"+
				"- Use **`/terminal`** to show or hide a harness Bot's backing PTY\n"+
				"- Type **`/help`** for slash commands",
			m.Title(),
			func() string {
				if m.snap.Driver == "harness" && m.snap.Harness != "" {
					return m.snap.Harness
				}
				return nonEmpty(m.snap.Model, "llm")
			}(),
			m.effectivePermissionMode(),
			modeLabelShort(m.effectivePermissionMode()),
		)
		mdLines := m.mdCache.RenderLines("bot:welcome:"+m.BotID(), welcomeMD, width, th, md.RenderOpts{AgentOutput: false})
		for i := range mdLines {
			ln := mdLines[i]
			rows = append(rows, renderedRow{mdLn: &ln})
		}
		return rows
	}

	userBG := cardTintBG(th)
	userHeaderSt := tcell.StyleDefault.Foreground(th.Accent).Background(userBG).Bold(true)
	userTextSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(userBG)
	botHeaderSt := tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0).Bold(true)

	for i, msg := range m.snap.Messages {
		if i > 0 {
			rows = append(rows, renderedRow{text: "", style: th.BaseStyle()})
		}
		if msg.Role == "user" {
			ts := ""
			if !msg.CreatedAt.IsZero() {
				ts = " · " + msg.CreatedAt.Format("15:04")
			}
			rows = append(rows, renderedRow{text: "You" + ts, style: userHeaderSt, bg: userBG, hasBG: true})
			for _, rawLn := range strings.Split(msg.Text, "\n") {
				for _, wrapped := range render.WrapText(rawLn, width) {
					rows = append(rows, renderedRow{text: wrapped, style: userTextSt, bg: userBG, hasBG: true})
				}
			}
			continue
		}

		hdr := m.Title()
		if !msg.CreatedAt.IsZero() {
			hdr += " · " + msg.CreatedAt.Format("15:04")
		}
		if !msg.Finished {
			hdr += " · streaming"
		}
		rows = append(rows, renderedRow{text: hdr, style: botHeaderSt})

		for _, tc := range msg.Tools {
			rows = append(rows, m.toolCallRows(tc, width, th, ctx)...)
		}

		body := msg.Text
		if !msg.Finished && m.streamingText != "" && i == len(m.snap.Messages)-1 && !strings.HasSuffix(body, m.streamingText) {
			body += m.streamingText
		}
		if strings.TrimSpace(body) != "" {
			mdLines := m.mdCache.RenderLines(msg.ID, body, width, th, md.RenderOpts{
				AgentOutput: false,
				Streaming:   !msg.Finished,
			})
			for li := range mdLines {
				ln := mdLines[li]
				rows = append(rows, renderedRow{mdLn: &ln})
			}
		} else if !msg.Finished && len(msg.Tools) == 0 {
			rows = append(rows, renderedRow{text: uiGlyph(ctx, "… thinking", "... thinking"), style: th.MutedStyle()})
		}
	}
	return rows
}

func (m *Model) toolCallRows(tc appport.BotToolCall, width int, th theme.Theme, ctx pane.Context) []renderedRow {
	icon := uiGlyph(ctx, "✓", "+")
	st := th.SuccessStyle()
	switch tc.Status {
	case "running":
		icon = uiGlyph(ctx, "●", "*")
		st = th.InfoStyle()
	case "pending_confirm":
		icon = uiGlyph(ctx, "⚠", "!")
		st = th.WarningStyle().Bold(true)
	case "denied", "error":
		icon = uiGlyph(ctx, "✕", "x")
		st = th.ErrorStyle()
	}
	dur := ""
	if tc.DurationMs > 0 {
		dur = fmt.Sprintf(" (%dms)", tc.DurationMs)
	}
	argsPreview := strings.TrimSpace(tc.Args)
	if len(argsPreview) > 80 {
		argsPreview = argsPreview[:80] + "…"
	}
	line := fmt.Sprintf("  %s %s%s", icon, tc.Name, dur)
	if argsPreview != "" && argsPreview != "{}" {
		line += " " + argsPreview
	}
	var out []renderedRow
	for _, w := range render.WrapText(line, width) {
		out = append(out, renderedRow{text: w, style: st})
	}
	if tc.IsError && strings.TrimSpace(tc.Result) != "" {
		for _, w := range render.WrapText("    "+strings.TrimSpace(tc.Result), width) {
			out = append(out, renderedRow{text: w, style: th.ErrorStyle()})
		}
	}
	return out
}

func wrapPlainRows(in []renderedRow, width int) []renderedRow {
	var out []renderedRow
	for _, r := range in {
		if r.text == "" {
			out = append(out, r)
			continue
		}
		for _, w := range render.WrapText(r.text, width) {
			cp := r
			cp.text = w
			out = append(out, cp)
		}
	}
	return out
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}
