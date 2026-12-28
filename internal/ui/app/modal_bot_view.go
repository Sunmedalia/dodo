package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type botRenderedLine struct {
	text  string
	style tcell.Style
}

func (m *WorkbenchModel) renderBotModal(c *render.Canvas, hm *render.HitMap) {
	if m.bot.modal == nil {
		m.initBotModal()
	}
	snap := m.bot.snap
	title := "Dodo Bot"
	if snap.Configured && snap.Model != "" {
		if snap.Kind != "" {
			title = fmt.Sprintf("Dodo Bot · %s/%s", snap.Kind, snap.Model)
		} else {
			title = fmt.Sprintf("Dodo Bot · %s", snap.Model)
		}
	} else if m.bot.loaded && !snap.Configured {
		title = "Dodo Bot · Setup Required"
	}
	m.bot.modal.Title = title

	switch {
	case snap.PendingConfirm != nil:
		m.bot.modal.Subtitle = "Confirmation required (y Allow · n Deny)"
	case snap.Busy || m.bot.sending:
		m.bot.modal.Subtitle = "Operating Dodo…"
	case !snap.Configured && m.bot.loaded:
		m.bot.modal.Subtitle = "Press S to open Settings -> Bot"
	default:
		m.bot.modal.Subtitle = "Framework Operator · workspaces, panes, groups, inbox & orchestration"
	}

	bodyZ := m.bot.modal.BodyZIndex()
	m.bot.modal.Render(c, hm, m.theme, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		baseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', baseSt)
		if rect.W < 8 || rect.H < 4 {
			return
		}

		// Reserve bottom rows for composer and confirm banner first so small
		// terminals never clip interactive confirmation controls or the input bar.
		composerH := min(2, rect.H)
		confirmH := 0
		if snap.PendingConfirm != nil && rect.H > composerH {
			wantConfirmH := 3
			det := strings.TrimSpace(snap.PendingConfirm.Detail)
			sum := strings.TrimSpace(snap.PendingConfirm.Summary)
			if det != "" && det != sum {
				detailW := max(1, rect.W-2)
				detLines := len(render.WrapText("args: "+det, detailW))
				if detLines >= 2 && rect.H >= composerH+5+2 {
					wantConfirmH = 5
				} else {
					wantConfirmH = 4
				}
			}
			confirmH = min(wantConfirmH, rect.H-composerH)
		}
		errH := 0
		errBanner := strings.TrimSpace(m.bot.errText)
		if errBanner == "" {
			errBanner = strings.TrimSpace(snap.LastError)
		}
		if errBanner != "" && rect.H > composerH+confirmH {
			errH = 1
		}

		transcriptH := max(0, rect.H-composerH-confirmH-errH)
		txRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: transcriptH}

		if transcriptH > 0 {
			switch {
			case !m.bot.loaded && m.bot.loading:
				body.DrawTextEllipsis(txRect.X+2, txRect.Y+1, max(1, txRect.W-4), "Loading Dodo Bot session…", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			case m.bot.loaded && !snap.Configured:
				m.renderBotSetupGuide(body, hm, txRect, th, bodyZ)
			default:
				m.renderBotTranscript(body, txRect, th)
			}
		}

		curY := rect.Y + transcriptH
		if errH > 0 && curY < rect.Y+rect.H {
			errSt := tcell.StyleDefault.Foreground(th.Error).Background(bg)
			body.DrawTextEllipsis(rect.X+1, curY, max(1, rect.W-2), "✗ "+errBanner, errSt)
			curY++
		}
		if snap.PendingConfirm != nil && curY+confirmH <= rect.Y+rect.H {
			m.renderBotConfirmBanner(body, hm, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: confirmH}, *snap.PendingConfirm, th, bodyZ)
			curY += confirmH
		}

		// Composer bar.
		if curY < rect.Y+rect.H {
			body.DrawHLine(rect.X, curY, rect.W, '─', th.RuleStyle().Background(bg))
			curY++
		}
		if curY < rect.Y+rect.H {
			m.renderBotComposer(body, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}, th)
		}
	})
}

func (m *WorkbenchModel) renderBotSetupGuide(body *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme, z int) {
	bg := th.PopupBG()
	priSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	secSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	accSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	x := rect.X + 2
	w := max(1, rect.W-4)
	y := rect.Y + 1

	lines := []struct {
		text string
		st   tcell.Style
	}{
		{"Dodo Bot is not configured yet.", accSt},
		{"", priSt},
		{"Dodo Bot is a lightweight LLM operator dedicated strictly to the Dodo", secSt},
		{"framework (workspaces, tabs, panes, groups, inbox & orchestration).", secSt},
		{"It never reads/edits project source files or runs arbitrary code.", secSt},
		{"", priSt},
		{"Quick setup:", priSt.Bold(true)},
		{"  1. Press [S] to open Settings -> Bot (set Protocol, Model & API Key)", secSt},
		{"  2. Or run: dodo config bot-key set", secSt},
		{"  3. Or set OPENAI_API_KEY / ANTHROPIC_API_KEY / GEMINI_API_KEY + bot.model", secSt},
	}
	for _, ln := range lines {
		if y >= rect.Y+rect.H-2 {
			break
		}
		if ln.text != "" {
			body.DrawTextEllipsis(x, y, w, ln.text, ln.st)
		}
		y++
	}
	if y+1 < rect.Y+rect.H {
		y++
		btn := " [S] Open Settings -> Bot "
		bw := render.MeasureWidth(btn)
		btnRect := layout.Rect{X: x, Y: y, W: min(bw, w), H: 1}
		body.DrawText(btnRect.X, btnRect.Y, btnRect.W, btn, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true))
		if hm != nil {
			hm.Add(render.HitTarget{Rect: btnRect, Kind: render.HitButton, ID: "bot:open_settings", ZIndex: z})
		}
	}
}

func (m *WorkbenchModel) renderBotTranscript(body *render.Canvas, rect layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	contentW := max(8, rect.W-3)
	lines := m.buildBotTranscriptLines(contentW, th)
	if len(lines) == 0 {
		muted := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		sec := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		x := rect.X + 2
		w := max(1, rect.W-4)
		examples := []struct {
			text string
			st   tcell.Style
		}{
			{"Ask Dodo Bot to operate your workbench:", sec.Bold(true)},
			{"", muted},
			{"  • \"List all panes and running external agents\"", muted},
			{"  • \"Split a terminal right and focus Files\"", muted},
			{"  • \"Create a group with claude and codex to review this diff\"", muted},
			{"  • \"Show unread inbox messages and orchestration status\"", muted},
			{"", muted},
			{"Slash commands: /clear · /cancel · /settings", sec},
		}
		for i, ex := range examples {
			if rect.Y+1+i >= rect.Y+rect.H {
				break
			}
			body.DrawTextEllipsis(x, rect.Y+1+i, w, ex.text, ex.st)
		}
		m.bot.maxScroll = 0
		return
	}

	maxScroll := max(0, len(lines)-rect.H)
	m.bot.maxScroll = maxScroll
	if m.bot.scroll > maxScroll {
		m.bot.scroll = maxScroll
	}
	start := max(0, len(lines)-rect.H-m.bot.scroll)
	end := min(len(lines), start+rect.H)

	for row := 0; row < end-start; row++ {
		ln := lines[start+row]
		body.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), ln.text, ln.style)
	}
}

func (m *WorkbenchModel) buildBotTranscriptLines(width int, th theme.Theme) []botRenderedLine {
	bg := th.PopupBG()
	userHdr := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
	botHdr := tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
	bodySt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	mutedSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	okToolSt := tcell.StyleDefault.Foreground(th.Info).Background(bg)
	errToolSt := tcell.StyleDefault.Foreground(th.Error).Background(bg)
	warnToolSt := tcell.StyleDefault.Foreground(th.Warning).Background(bg)

	var out []botRenderedLine
	wrapAppend := func(prefix, text string, st tcell.Style) {
		avail := max(8, width-render.MeasureWidth(prefix))
		for _, para := range strings.Split(text, "\n") {
			wrapped := render.WrapText(para, avail)
			if len(wrapped) == 0 {
				out = append(out, botRenderedLine{text: prefix, style: st})
				continue
			}
			for _, wline := range wrapped {
				out = append(out, botRenderedLine{text: prefix + wline, style: st})
			}
		}
	}

	isLive := m.bot.snap.Busy || m.bot.sending
	mergedLive := false
	for i, msg := range m.bot.snap.Messages {
		isTrailingLiveAssist := isLive && i == len(m.bot.snap.Messages)-1 && msg.Role == "assistant" && !msg.Finished
		switch msg.Role {
		case "user":
			out = append(out, botRenderedLine{text: "▸ You", style: userHdr})
			if strings.TrimSpace(msg.Text) != "" {
				wrapAppend("  ", msg.Text, bodySt)
			}
		case "assistant":
			hdr := "◆ Dodo Bot"
			if isTrailingLiveAssist {
				hdr = "◆ Dodo Bot (streaming…)"
				mergedLive = true
			}
			out = append(out, botRenderedLine{text: hdr, style: botHdr})
			for _, tc := range msg.Tools {
				glyph, st := "⟳", warnToolSt
				switch tc.Status {
				case "done":
					glyph, st = "✓", okToolSt
				case "error":
					glyph, st = "✗", errToolSt
				case "denied":
					glyph, st = "⊘", warnToolSt
				case "pending_confirm":
					glyph, st = "?", warnToolSt
				}
				dur := ""
				if tc.DurationMs > 0 {
					dur = fmt.Sprintf(" (%dms)", tc.DurationMs)
				}
				line := fmt.Sprintf("  [%s %s%s]", glyph, tc.Name, dur)
				if tc.IsError && strings.TrimSpace(tc.Result) != "" {
					errText := strings.TrimSpace(tc.Result)
					first, rest, hasNL := strings.Cut(errText, "\n")
					out = append(out, botRenderedLine{text: line + " " + first, style: st})
					if hasNL && strings.TrimSpace(rest) != "" {
						wrapAppend("    ", strings.TrimSpace(rest), st)
					}
				} else {
					out = append(out, botRenderedLine{text: line, style: st})
				}
				if tc.Status == "pending_confirm" && strings.TrimSpace(tc.Args) != "" {
					wrapAppend("    ", "args: "+strings.TrimSpace(tc.Args), warnToolSt)
				}
			}
			displayText := msg.Text
			if isTrailingLiveAssist && m.bot.streamingText != "" {
				displayText += m.bot.streamingText
			}
			if strings.TrimSpace(displayText) != "" {
				wrapAppend("  ", displayText, bodySt)
			} else if isTrailingLiveAssist {
				status := "⟳ Thinking…"
				if strings.TrimSpace(m.bot.liveToolNote) != "" {
					status = "⟳ " + strings.TrimSpace(m.bot.liveToolNote)
				}
				out = append(out, botRenderedLine{text: "  " + status, style: warnToolSt})
			}
		default:
			if strings.TrimSpace(msg.Text) != "" {
				wrapAppend("  ", msg.Text, mutedSt)
			}
		}
		out = append(out, botRenderedLine{text: "", style: bodySt})
	}

	if isLive && !mergedLive {
		if strings.TrimSpace(m.bot.streamingText) != "" {
			out = append(out, botRenderedLine{text: "◆ Dodo Bot (streaming…)", style: botHdr})
			wrapAppend("  ", m.bot.streamingText, bodySt)
		} else {
			status := "⟳ Thinking…"
			if strings.TrimSpace(m.bot.liveToolNote) != "" {
				status = "⟳ " + strings.TrimSpace(m.bot.liveToolNote)
			}
			out = append(out, botRenderedLine{text: "  " + status, style: warnToolSt})
		}
	}
	return out
}

func (m *WorkbenchModel) renderBotConfirmBanner(body *render.Canvas, hm *render.HitMap, rect layout.Rect, pc appport.BotPendingConfirm, th theme.Theme, z int) {
	bg := th.Surface2
	body.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
	warnSt := tcell.StyleDefault.Foreground(th.Warning).Background(bg).Bold(true)
	detSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	argSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)

	x := rect.X + 1
	w := max(1, rect.W-2)
	body.DrawTextEllipsis(x, rect.Y, w, fmt.Sprintf("⚠ Confirm destructive action: %s", pc.ToolName), warnSt)

	summary := strings.TrimSpace(pc.Summary)
	detail := strings.TrimSpace(pc.Detail)
	if summary == "" {
		summary = detail
		detail = ""
	}
	if rect.H >= 2 {
		body.DrawTextEllipsis(x, rect.Y+1, w, summary, detSt)
	}
	btnRow := rect.Y + rect.H - 1
	if rect.H >= 4 && detail != "" && detail != summary {
		availDetailRows := rect.H - 3
		wrapped := render.WrapText("args: "+detail, w)
		for i := 0; i < availDetailRows && i < len(wrapped); i++ {
			line := wrapped[i]
			if i == availDetailRows-1 && len(wrapped) > availDetailRows {
				line = strings.TrimRight(line, " ") + "…"
			}
			body.DrawTextEllipsis(x, rect.Y+2+i, w, line, argSt)
		}
	}
	if rect.H >= 3 {
		allowLbl := " [y] Allow "
		denyLbl := " [n] Deny "
		aw := render.MeasureWidth(allowLbl)
		dw := render.MeasureWidth(denyLbl)
		allowRect := layout.Rect{X: x, Y: btnRow, W: min(aw, w), H: 1}
		body.DrawText(allowRect.X, allowRect.Y, allowRect.W, allowLbl, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Success).Bold(true))
		if hm != nil {
			hm.Add(render.HitTarget{Rect: allowRect, Kind: render.HitButton, ID: "bot:confirm:allow", ZIndex: z})
		}
		dx := allowRect.X + allowRect.W + 2
		if dx < rect.X+rect.W-1 {
			denyRect := layout.Rect{X: dx, Y: btnRow, W: min(dw, rect.X+rect.W-dx), H: 1}
			body.DrawText(denyRect.X, denyRect.Y, denyRect.W, denyLbl, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Error).Bold(true))
			if hm != nil {
				hm.Add(render.HitTarget{Rect: denyRect, Kind: render.HitButton, ID: "bot:confirm:deny", ZIndex: z})
			}
		}
	}
}

func (m *WorkbenchModel) renderBotComposer(body *render.Canvas, rect layout.Rect, th theme.Theme) {
	inBG := th.Surface2
	inSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(inBG)
	body.Fill(rect, ' ', inSt)
	promptSt := tcell.StyleDefault.Foreground(th.Accent).Background(inBG).Bold(true)
	body.DrawText(rect.X+1, rect.Y, 2, "▸ ", promptSt)
	x := rect.X + 3
	w := max(1, rect.W-4)

	runes := m.bot.input.Runes()
	if len(runes) == 0 {
		placeholder := "Ask Dodo Bot to manage workspaces, panes, groups, inbox or tasks…"
		if m.bot.snap.PendingConfirm != nil {
			placeholder = "Press y to Allow, n to Deny, or type a message…"
		} else if m.bot.loaded && !m.bot.snap.Configured {
			placeholder = "Press S to configure Bot in Settings…"
		}
		body.DrawTextEllipsis(x, rect.Y, w, placeholder, tcell.StyleDefault.Foreground(th.TextMuted).Background(inBG))
		body.SetIMEAnchor(x, rect.Y)
		return
	}
	cursor := m.bot.input.Cursor()
	cursorCol := render.MeasureWidth(string(runes[:cursor]))
	scrollX := m.bot.input.ScrollX()
	if cursorCol < scrollX {
		scrollX = cursorCol
	}
	if cursorCol >= scrollX+w {
		scrollX = cursorCol - w + 1
	}
	if scrollX < 0 {
		scrollX = 0
	}
	m.bot.input.SetScrollX(scrollX)
	drawClippedPromptText(body, x, rect.Y, w, scrollX, string(runes), inSt)
	body.SetIMEAnchor(x+min(max(0, cursorCol-scrollX), max(0, w-1)), rect.Y)
}
