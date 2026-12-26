package agent

import (
	"bytes"
	"encoding/json"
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

type permFormatCache struct {
	valid      bool
	id         string
	toolName   string
	risk       string
	title      string
	detail     string
	fullDetail string
	summary    string
	modalTitle string
	lines      []string
	copyText   string
}

func (m *Model) ensurePermFormatCache(perm appport.PermissionItem) *permFormatCache {
	c := &m.permCache
	if c.valid &&
		c.id == perm.ID &&
		c.toolName == perm.ToolName &&
		c.risk == perm.Risk &&
		c.title == perm.Title &&
		c.detail == perm.Detail &&
		c.fullDetail == perm.FullDetail {
		return c
	}
	c.valid = true
	c.id = perm.ID
	c.toolName = perm.ToolName
	c.risk = perm.Risk
	c.title = perm.Title
	c.detail = perm.Detail
	c.fullDetail = perm.FullDetail
	c.summary = formatPermissionCardSummary(perm)
	c.modalTitle, c.lines, c.copyText = formatPermissionDetails(perm)
	return c
}

func (m *Model) permissionCardSummary(perm appport.PermissionItem) string {
	return m.ensurePermFormatCache(perm).summary
}

func (m *Model) permissionDetails(perm appport.PermissionItem) (string, []string, string) {
	c := m.ensurePermFormatCache(perm)
	return c.modalTitle, c.lines, c.copyText
}

func (m *Model) openPermissionDetails(perm appport.PermissionItem, ctx pane.Context) {
	if m.lastBounds.W > 0 && (m.lastBounds.W < 20 || m.lastBounds.H < 8) {
		m.setNotice("Pane too small for details modal (press 'y' to copy)", kit.ToneInfo, ctx)
		return
	}
	m.closeComposerPopups()
	m.search.active = false
	m.search.editing = false
	m.permDetailOpen = true
	m.permDetailID = perm.ID
	m.permDetailScroll = 0
}

func (m *Model) closePermissionDetails() {
	m.permDetailOpen = false
	m.permDetailID = ""
	m.permDetailScroll = 0
}

func formatPermissionCardSummary(perm appport.PermissionItem) string {
	raw := strings.TrimSpace(perm.FullDetail)
	if raw == "" {
		raw = strings.TrimSpace(perm.Detail)
	}
	if raw == "" {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) == nil && obj != nil {
		if cmd, ok := obj["command"].(string); ok && strings.TrimSpace(cmd) != "" {
			oneLine := strings.Join(strings.Fields(cmd), " ")
			var extra []string
			if reason, ok := obj["reason"].(string); ok && strings.TrimSpace(reason) != "" {
				extra = append(extra, strings.TrimSpace(reason))
			}
			if cwd, ok := obj["cwd"].(string); ok && strings.TrimSpace(cwd) != "" {
				extra = append(extra, "cwd: "+strings.TrimSpace(cwd))
			}
			if len(extra) > 0 {
				return "$ " + oneLine + "  (" + strings.Join(extra, " · ") + ")"
			}
			return "$ " + oneLine
		}
	}
	if d := strings.TrimSpace(perm.Detail); d != "" {
		return d
	}
	return raw
}

func formatPermissionDetails(perm appport.PermissionItem) (modalTitle string, lines []string, copyText string) {
	modalTitle = "Permission Details"
	if tool := strings.TrimSpace(perm.ToolName); tool != "" {
		modalTitle += " · " + tool
	}
	raw := strings.TrimSpace(perm.FullDetail)
	if raw == "" {
		raw = strings.TrimSpace(perm.Detail)
	}
	if raw != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) == nil && obj != nil {
			if cmd, ok := obj["command"].(string); ok && strings.TrimSpace(cmd) != "" {
				copyText = cmd
				riskStr := strings.TrimSpace(perm.Risk)
				if s, ok := obj["risk"].(string); ok && strings.TrimSpace(s) != "" {
					riskStr = strings.TrimSpace(s)
				}
				reasonStr := ""
				if s, ok := obj["reason"].(string); ok {
					reasonStr = strings.TrimSpace(s)
				}
				if riskStr != "" || reasonStr != "" {
					rl := "Risk: "
					if riskStr != "" {
						rl += strings.ToUpper(riskStr)
					}
					if reasonStr != "" {
						if riskStr != "" {
							rl += " — "
						}
						rl += reasonStr
					}
					lines = append(lines, rl)
				}
				if cwd, ok := obj["cwd"].(string); ok && strings.TrimSpace(cwd) != "" {
					lines = append(lines, "CWD: "+strings.TrimSpace(cwd))
				}
				if len(lines) > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, "Command:")
				lines = append(lines, strings.Split(strings.ReplaceAll(cmd, "\r\n", "\n"), "\n")...)
				return modalTitle, lines, copyText
			}
			var pretty bytes.Buffer
			if json.Indent(&pretty, []byte(raw), "", "  ") == nil {
				if perm.ToolName != "" {
					lines = append(lines, "Tool: "+perm.ToolName)
				}
				if len(lines) > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, "Payload:")
				lines = append(lines, strings.Split(pretty.String(), "\n")...)
				return modalTitle, lines, pretty.String()
			}
		}
		copyText = raw
		lines = strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		return modalTitle, lines, copyText
	}
	if t := strings.TrimSpace(perm.Title); t != "" {
		copyText = t
	} else {
		copyText = strings.TrimSpace(perm.ToolName)
	}
	return modalTitle, []string{"(no additional payload details)"}, copyText
}

func (m *Model) permissionCopyPayload(perm appport.PermissionItem) string {
	_, _, copyText := m.permissionDetails(perm)
	return copyText
}

func (m *Model) handlePermissionDetailKey(name string, perm appport.PermissionItem, ctx pane.Context) runtime.Cmd {
	guard := func(decision string) runtime.Cmd {
		if m.permGraceActive(perm.ID) {
			m.setNotice("Hold on — review permission first (or Alt+Y/R)", kit.ToneWarning, ctx)
			return nil
		}
		if decision == "allow_always" && !canAllowAlways(perm) {
			m.setNotice("Always Allow is not permitted for this action", kit.ToneWarning, ctx)
			return nil
		}
		m.closePermissionDetails()
		return m.dispatchPermission(perm, decision, ctx)
	}

	switch name {
	case "escape", "d", "q":
		m.closePermissionDetails()
	case "j", "down":
		m.permDetailScroll++
	case "k", "up":
		if m.permDetailScroll > 0 {
			m.permDetailScroll--
		}
	case "pagedown", "ctrl+d":
		m.permDetailScroll += 8
	case "pageup", "ctrl+u":
		m.permDetailScroll = max(0, m.permDetailScroll-8)
	case "g", "home":
		m.permDetailScroll = 0
	case "G", "shift+g", "end":
		m.permDetailScroll = 1 << 20
	case "c", "y":
		if payload := m.permissionCopyPayload(perm); payload != "" && ctx.CopyText != nil {
			ctx.CopyText(payload)
			m.setNotice("Copied permission payload", kit.ToneSuccess, ctx)
		}
	case "alt+y":
		m.closePermissionDetails()
		return m.dispatchPermission(perm, "allow_once", ctx)
	case "alt+shift+y":
		if !canAllowAlways(perm) {
			m.setNotice("Always Allow is not permitted for this action", kit.ToneWarning, ctx)
			return nil
		}
		m.closePermissionDetails()
		return m.dispatchPermission(perm, "allow_always", ctx)
	case "alt+r":
		m.closePermissionDetails()
		return m.dispatchPermission(perm, "reject", ctx)
	case "alt+c":
		m.closePermissionDetails()
		return m.dispatchPermission(perm, "cancel", ctx)
	case "1", "a", "alt+1":
		return guard("allow_once")
	case "2", "A", "shift+a", "alt+2":
		return guard("allow_always")
	case "3", "r", "alt+3":
		return guard("reject")
	case "4", "alt+4":
		return guard("cancel")
	}
	return nil
}

func (m *Model) renderPermissionDetailsModal(c *render.Canvas, hits *render.HitMap, bounds layout.Rect, th theme.Theme, ctx pane.Context) {
	if !m.permDetailOpen || len(m.permissions) == 0 || bounds.W < 20 || bounds.H < 8 {
		return
	}
	perm := m.permissions[0]
	riskLabel, riskTone := permissionRiskTone(perm.Risk)
	borderColor := kit.ToneColor(riskTone, th)
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)

	w := min(bounds.W-2, max(44, bounds.W*85/100))
	h := min(bounds.H-2, max(10, bounds.H*80/100))
	boxRect := layout.Rect{
		X: bounds.X + (bounds.W-w)/2,
		Y: bounds.Y + (bounds.H-h)/2,
		W: w,
		H: h,
	}
	if hits != nil {
		hits.Add(render.HitTarget{Rect: bounds, Kind: render.HitBackdrop, ID: "agent:perm_detail:backdrop", ZIndex: 69})
		hits.Add(render.HitTarget{Rect: boxRect, Kind: render.HitModal, ID: "agent:perm_detail:modal", ZIndex: 70})
	}

	modalTitle, rawLines, _ := m.permissionDetails(perm)
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(borderColor).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(borderColor).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         modalTitle,
		TitleStyle:    tcell.StyleDefault.Foreground(borderColor).Background(bg).Bold(true),
		Subtitle:      riskLabel,
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	if inner.W <= 0 || inner.H < 3 {
		return
	}

	oneLineTitle := strings.Join(strings.Fields(perm.Title), " ")
	c.DrawTextEllipsis(inner.X, inner.Y, inner.W, oneLineTitle, fillSt.Bold(true))
	bodyTop := inner.Y + 1
	bodyH := inner.H - 2
	bodyW := max(1, inner.W-1)

	var lines []string
	for _, rl := range rawLines {
		if rl == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, render.WrapText(rl, bodyW)...)
	}
	if len(lines) == 0 {
		lines = []string{"(no additional payload details)"}
	}
	maxOff := max(0, len(lines)-bodyH)
	if m.permDetailScroll > maxOff {
		m.permDetailScroll = maxOff
	}
	if m.permDetailScroll < 0 {
		m.permDetailScroll = 0
	}
	detailSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
	for row := 0; row < bodyH; row++ {
		idx := m.permDetailScroll + row
		if idx >= len(lines) {
			break
		}
		c.DrawTextEllipsis(inner.X, bodyTop+row, bodyW, lines[idx], detailSt)
	}
	if len(lines) > bodyH && inner.W > 2 {
		sbRect := layout.Rect{X: inner.X + inner.W - 1, Y: bodyTop, W: 1, H: bodyH}
		c.DrawScrollbar(sbRect, len(lines), bodyH, m.permDetailScroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg), tcell.StyleDefault.Foreground(th.Accent).Background(bg))
	}

	type detailBtn struct {
		id      string
		label   string
		compact string
		mini    string
		tone    kit.BadgeTone
		primary bool
		data    any
	}
	btns := []detailBtn{
		{"agent:perm_detail:allow", "[a] Allow Once", "[a] Allow", "[a]", kit.ToneSuccess, true, approvalButtonHit{permissionID: perm.ID, decision: "allow_once"}},
	}
	if canAllowAlways(perm) {
		btns = append(btns, detailBtn{"agent:perm_detail:always", "[A] Always", "[A] Alw", "[A]", kit.ToneInfo, false, approvalButtonHit{permissionID: perm.ID, decision: "allow_always"}})
	}
	btns = append(btns,
		detailBtn{"agent:perm_detail:reject", "[r] Reject", "[r] Rej", "[r]", kit.ToneError, false, approvalButtonHit{permissionID: perm.ID, decision: "reject"}},
		detailBtn{"agent:perm_detail:copy", "[c] Copy", "[c] Cpy", "[c]", kit.ToneInfo, false, permDetailActionHit{action: "copy"}},
		detailBtn{"agent:perm_detail:close", "[Esc] Close", "[Esc]", "[×]", kit.ToneNeutral, false, permDetailActionHit{action: "close"}},
	)
	totalFull, totalCompact := 0, 0
	for i, b := range btns {
		if i > 0 {
			totalFull++
			totalCompact++
		}
		totalFull += kit.MeasureButton(b.label)
		totalCompact += kit.MeasureButton(b.compact)
	}
	btnMode := uint8(0)
	if totalFull > inner.W {
		btnMode = 1
	}
	if totalCompact > inner.W {
		btnMode = 2
	}

	btnY := inner.Y + inner.H - 1
	bx := inner.X
	endX := inner.X + inner.W
	for _, b := range btns {
		if bx >= endX {
			break
		}
		lbl := b.label
		if btnMode == 1 {
			lbl = b.compact
		} else if btnMode == 2 {
			lbl = b.mini
		}
		bw := min(kit.MeasureButton(lbl), endX-bx)
		btnRect := layout.Rect{X: bx, Y: btnY, W: bw, H: 1}
		hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
		w := drawPermButton(c, hits, bx, btnY, endX-bx, b.id, lbl, b.tone, b.primary, hovered, 72, b.data, th)
		bx += w + 1
	}
}
