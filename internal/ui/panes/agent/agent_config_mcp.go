package agent

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	uirt "dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) openSelectedMCPSecretsModal(ctx pane.Context) uirt.Cmd {
	if m.cfgOverlay.selected < 0 || m.cfgOverlay.selected >= len(m.cfgOverlay.rows) {
		return nil
	}
	row := m.cfgOverlay.rows[m.cfgOverlay.selected]
	if !strings.HasPrefix(row.id, "mcp:") || row.id == "mcp:empty" {
		m.setNotice("Select an MCP server first", kit.ToneInfo, ctx)
		return nil
	}
	id := strings.TrimPrefix(row.id, "mcp:")
	for _, srv := range m.cfgOverlay.eco.MCPServers {
		if srv.ID == id {
			m.openMCPSecretsModalFor(srv)
			return nil
		}
	}
	return nil
}

func (m *Model) openMCPSecretsModalFor(srv appport.EcosystemMCPInfo) {
	m.cfgOverlay.remoteFetchSeq++
	md := kit.NewModal("agent:mcp-secrets:"+m.paneUID, "Bound MCP Secrets · "+srv.ID)
	md.WidthPct = 70
	md.HeightPct = 66
	md.MinWidth = 48
	md.MaxWidth = 92
	md.MinHeight = 10
	md.MaxHeight = 26
	md.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Enter", Label: "Select"},
		{Key: "d", Label: "Delete Key"},
		{Key: "Esc", Label: "Back"},
	}
	st := &mcpSecretsModalState{
		bindingKey: srv.BindingKey,
		serverID:   srv.ID,
		source:     nonEmpty(srv.Source, "global"),
		target:     srv.TargetIdentity,
		rebind:     srv.SecretRebindRequired,
		hoverRow:   -1,
		modal:      md,
	}
	m.cfgOverlay.mcpSecrets = st
	m.populateMCPSecretsRows(st, srv)
}

func (m *Model) refreshMCPSecretsModal() {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return
	}
	for _, srv := range m.cfgOverlay.eco.MCPServers {
		if srv.ID == st.serverID && nonEmpty(srv.Source, "global") == st.source && srv.TargetIdentity == st.target && srv.BindingKey == st.bindingKey {
			st.rebind = srv.SecretRebindRequired
			m.populateMCPSecretsRows(st, srv)
			return
		}
	}
	m.cfgOverlay.mcpSecrets = nil
	if m.cfgOverlay.formKind == agentCfgFormMCPSecret {
		m.cfgOverlay.form = nil
		m.cfgOverlay.formKind = agentCfgFormNone
	}
	m.setNotice("MCP target changed. Reopen the secrets dialog.", kit.ToneWarning, pane.Context{})
}

func (m *Model) populateMCPSecretsRows(st *mcpSecretsModalState, srv appport.EcosystemMCPInfo) {
	var rows []mcpSecretRow
	if srv.SecretRebindRequired {
		rows = append(rows, mcpSecretRow{
			id:     "rebind",
			label:  "↻ Rebind Existing Secrets to Current Target",
			detail: "Target or source changed; re-bind stored credentials to " + nonEmpty(srv.TargetIdentity, "current target"),
			badge:  "Rebind",
			tone:   kit.ToneWarning,
		})
	}
	for _, k := range srv.BoundSecretKeys {
		rows = append(rows, mcpSecretRow{
			id:     "key:" + k,
			label:  k,
			detail: "Referenced as ${secret:" + k + "} (0600 store · Enter edit · d delete)",
			badge:  "••••",
			tone:   kit.ToneSuccess,
			key:    k,
		})
	}
	rows = append(rows, mcpSecretRow{
		id:     "add",
		label:  "+ Add Bound Secret…",
		detail: "Store KEY/VALUE bound to " + nonEmpty(srv.Source, "global") + " target (${secret:KEY})",
		badge:  "Add",
		tone:   kit.ToneAccent,
	})
	if len(srv.BoundSecretKeys) > 0 || srv.SecretRebindRequired {
		rows = append(rows, mcpSecretRow{
			id:     "clear",
			label:  "× Clear All Bound Secrets",
			detail: "Delete all stored credentials bound to " + srv.ID,
			badge:  "Clear",
			tone:   kit.ToneError,
		})
	}
	st.rows = rows
	if st.selected >= len(rows) {
		st.selected = max(0, len(rows)-1)
	}
	if st.selected < 0 {
		st.selected = 0
	}
}

func (m *Model) openMCPSecretForm(serverID, existingKey string) {
	title := "Add Bound MCP Secret · " + serverID
	keyPlaceholder := "e.g. GITHUB_TOKEN or Authorization"
	valPlaceholder := "Secret value (0600 store)"
	valRequired := true
	if existingKey != "" {
		title = fmt.Sprintf("Edit MCP Secret · %s:%s", serverID, existingKey)
		valPlaceholder = "New secret value (leave blank to remove key)"
		valRequired = false
	}
	fm := kit.NewFormModal("agent:cfg:mcpsec:"+m.paneUID, title)
	fm.Open(title, "Save", []kit.FormField{
		{ID: "key", Label: "Secret Key (${secret:KEY})", Kind: kit.FieldText, Required: true, Value: existingKey, Placeholder: keyPlaceholder},
		{ID: "value", Label: "Secret Value (Ctrl+T reveal)", Kind: kit.FieldText, Secret: true, Required: valRequired, Placeholder: valPlaceholder},
	}, nil)
	if existingKey != "" {
		fm.FocusIdx = 1
	}
	m.cfgOverlay.form = fm
	m.cfgOverlay.formKind = agentCfgFormMCPSecret
}

func (m *Model) handleMCPSecretsKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape", "q", "backspace":
		m.cfgOverlay.mcpSecrets = nil
		return nil
	case "j", "down":
		if st.selected+1 < len(st.rows) {
			st.selected++
		}
		return nil
	case "k", "up":
		if st.selected > 0 {
			st.selected--
		}
		return nil
	case "a":
		m.openMCPSecretForm(st.serverID, "")
		return nil
	case "d", "delete":
		if st.selected >= 0 && st.selected < len(st.rows) && st.rows[st.selected].key != "" {
			return m.mutateAgentEcoCmd("MCP secret", appport.EcosystemMutationRequest{
				Op:                 "delete_mcp_secret",
				Key:                st.serverID,
				Secondary:          st.rows[st.selected].key,
				Tertiary:           st.source,
				ExpectedMCPBinding: st.bindingKey,
			})
		}
		return nil
	case "enter", "space":
		return m.activateMCPSecretRow(st, ctx)
	}
	return nil
}

func (m *Model) activateMCPSecretRow(st *mcpSecretsModalState, ctx pane.Context) uirt.Cmd {
	if st == nil || st.selected < 0 || st.selected >= len(st.rows) {
		return nil
	}
	row := st.rows[st.selected]
	_ = ctx
	switch {
	case row.id == "rebind":
		return m.mutateAgentEcoCmd("rebound MCP secrets", appport.EcosystemMutationRequest{
			Op:                 "rebind_mcp_secrets",
			Key:                st.serverID,
			Tertiary:           st.source,
			ExpectedMCPBinding: st.bindingKey,
		})
	case row.id == "add":
		m.openMCPSecretForm(st.serverID, "")
		return nil
	case row.id == "clear":
		return m.mutateAgentEcoCmd("cleared MCP secrets", appport.EcosystemMutationRequest{
			Op:                 "clear_mcp_secrets",
			Key:                st.serverID,
			Tertiary:           st.source,
			ExpectedMCPBinding: st.bindingKey,
		})
	case row.key != "":
		m.openMCPSecretForm(st.serverID, row.key)
		return nil
	}
	return nil
}

func (m *Model) handleMCPSecretsMouse(ev *tcell.EventMouse, primaryPressed bool, ctx pane.Context) uirt.Cmd {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		if st.selected > 0 {
			st.selected--
		}
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		if st.selected+1 < len(st.rows) {
			st.selected++
		}
		return nil
	}
	x, y := ev.Position()
	if btns == tcell.ButtonNone {
		st.hoverID = ""
		st.hoverRow = -1
		if m.lastHits != nil {
			if target, ok := m.lastHits.Hit(x, y); ok {
				st.hoverID = target.ID
				if d, ok := target.Data.(mcpSecretRowHit); ok {
					st.hoverRow = d.index
				}
			}
		}
		return nil
	}
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	if target, ok := m.lastHits.Hit(x, y); ok {
		if _, isBack := target.Data.(agentCfgBackHit); isBack {
			m.cfgOverlay.mcpSecrets = nil
			return nil
		}
		if d, ok := target.Data.(mcpSecretRowHit); ok && d.index >= 0 && d.index < len(st.rows) {
			if st.selected == d.index {
				return m.activateMCPSecretRow(st, ctx)
			}
			st.selected = d.index
			return nil
		}
	}
	if m.cfgOverlay.modal != nil && m.cfgOverlay.modal.HandleMouse(ev, m.lastHits) {
		m.cfgOverlay.mcpSecrets = nil
	}
	return nil
}

func (m *Model) openMCPDetailModal(srv appport.EcosystemMCPInfo) {
	md := kit.NewModal("agent:mcp-detail:"+m.paneUID, "MCP Server (Read-Only) · "+srv.ID)
	md.WidthPct = 72
	md.HeightPct = 66
	md.MinWidth = 48
	md.MaxWidth = 94
	md.MinHeight = 10
	md.MaxHeight = 26
	md.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "b", Label: "Bound Secrets"},
		{Key: "Esc", Label: "Back"},
	}
	tr := nonEmpty(srv.Transport, "stdio")
	trustStr := "trusted"
	if !srv.Trusted {
		trustStr = "UNTRUSTED (trust workspace in Settings to enable)"
	}
	lines := []string{
		fmt.Sprintf("Source:    %s · Transport: %s · Timeout: %ds", nonEmpty(srv.Source, "project"), tr, srv.TimeoutSec),
		fmt.Sprintf("Status:    %s · %s", boolOnOff(!srv.Disabled), trustStr),
	}
	if tr == "http" {
		lines = append(lines, "Endpoint:  "+nonEmpty(srv.URL, "(unset)"))
	} else {
		lines = append(lines, "Command:   "+nonEmpty(textutil.FormatShellCommand(srv.Command, srv.Args), "(unset)"))
	}
	if srv.TargetIdentity != "" {
		lines = append(lines, "Target ID: "+srv.TargetIdentity)
	}
	if srv.SecretRebindRequired {
		lines = append(lines, "Secrets:   ! rebind required (press 'b' to manage bound secrets)")
	} else if len(srv.BoundSecretKeys) > 0 {
		lines = append(lines, "Secrets:   "+strings.Join(srv.BoundSecretKeys, ", ")+" (0600 bound)")
	} else {
		lines = append(lines, "Secrets:   none (press 'b' to bind secrets)")
	}
	if len(srv.Env) > 0 {
		lines = append(lines, "", "Env:")
		for _, ln := range strings.Split(formatKeyValueLines(srv.Env), "\n") {
			lines = append(lines, "  "+ln)
		}
	}
	if len(srv.Headers) > 0 {
		lines = append(lines, "", "Headers:")
		for _, ln := range strings.Split(formatKeyValueLines(srv.Headers), "\n") {
			lines = append(lines, "  "+ln)
		}
	}
	if live, ok := m.cfgOverlay.mcpLive[srv.ID]; ok {
		liveLine := fmt.Sprintf("Runtime:   %s (%d tools)", nonEmpty(live.Status, "unknown"), live.ToolCount)
		if live.Error != "" {
			liveLine += " · " + live.Error
		}
		lines = append(lines, "", liveLine)
	}
	lines = append(lines, "", "Defined in "+nonEmpty(srv.Source, "project")+" config. Press 'a' in MCP tab to add a global override.")
	m.cfgOverlay.mcpDetail = &mcpDetailModalState{
		serverID: srv.ID,
		source:   nonEmpty(srv.Source, "project"),
		title:    "MCP Server (Read-Only) · " + srv.ID,
		lines:    lines,
		modal:    md,
	}
}

func (m *Model) handleMCPDetailKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil {
		return nil
	}
	name := kit.NormalizeKey(ev)
	switch name {
	case "escape", "q", "enter", "backspace":
		m.cfgOverlay.mcpDetail = nil
		return nil
	case "j", "down":
		dt.scroll++
		return nil
	case "k", "up":
		if dt.scroll > 0 {
			dt.scroll--
		}
		return nil
	case "b":
		sid := dt.serverID
		m.cfgOverlay.mcpDetail = nil
		for _, srv := range m.cfgOverlay.eco.MCPServers {
			if srv.ID == sid {
				m.openMCPSecretsModalFor(srv)
				return nil
			}
		}
		return m.openSelectedMCPSecretsModal(ctx)
	}
	return nil
}

func (m *Model) handleMCPDetailMouse(ev *tcell.EventMouse, primaryPressed bool) uirt.Cmd {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil {
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 && dt.scroll > 0 {
		dt.scroll--
		return nil
	}
	if btns&tcell.WheelDown != 0 {
		dt.scroll++
		return nil
	}
	if btns == tcell.ButtonNone {
		m.cfgOverlay.hoverID = ""
		if m.lastHits != nil {
			x, y := ev.Position()
			if target, ok := m.lastHits.Hit(x, y); ok {
				m.cfgOverlay.hoverID = target.ID
			}
		}
		return nil
	}
	if primaryPressed && m.lastHits != nil {
		x, y := ev.Position()
		if target, ok := m.lastHits.Hit(x, y); ok {
			if _, isBack := target.Data.(agentCfgBackHit); isBack {
				m.cfgOverlay.mcpDetail = nil
				return nil
			}
			if d, ok := target.Data.(agentCfgActionHit); ok && d.action == "secrets" {
				sid := dt.serverID
				m.cfgOverlay.mcpDetail = nil
				for _, srv := range m.cfgOverlay.eco.MCPServers {
					if srv.ID == sid {
						m.openMCPSecretsModalFor(srv)
						return nil
					}
				}
				return nil
			}
		}
		if m.cfgOverlay.modal != nil && m.cfgOverlay.modal.HandleMouse(ev, m.lastHits) {
			m.cfgOverlay.mcpDetail = nil
		}
	}
	return nil
}

func (m *Model) renderMCPSecretsInRect(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	st := m.cfgOverlay.mcpSecrets
	if st == nil {
		return
	}
	contentRect := m.renderAgentCfgBreadcrumb(body, hm, rect, bodyZ, th, st.hoverID, []string{"MCP", "Bound MCP Secrets · " + st.serverID}, nil)
	if contentRect.W <= 0 || contentRect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	y := contentRect.Y
	if st.target != "" && contentRect.H >= 3 {
		hdr := fmt.Sprintf("Source: %s · Target: %s", nonEmpty(st.source, "global"), st.target)
		body.DrawTextEllipsis(contentRect.X+2, y, max(1, contentRect.W-3), hdr, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		y++
		body.DrawHLine(contentRect.X, y, contentRect.W, '─', th.RuleStyle())
		y++
	}
	listH := max(1, contentRect.Y+contentRect.H-y)
	if st.selected < st.scroll {
		st.scroll = st.selected
	}
	if st.selected >= st.scroll+listH {
		st.scroll = st.selected - listH + 1
	}
	st.scroll = max(0, min(st.scroll, max(0, len(st.rows)-listH)))
	hasScroll := len(st.rows) > listH && contentRect.W > 4
	contentW := contentRect.W
	if hasScroll {
		contentW--
	}
	for vi := 0; vi < listH && st.scroll+vi < len(st.rows); vi++ {
		idx := st.scroll + vi
		row := st.rows[idx]
		ry := y + vi
		rowRect := layout.Rect{X: contentRect.X, Y: ry, W: contentW, H: 1}
		sel := idx == st.selected
		hov := !sel && idx == st.hoverRow
		rowBG := bg
		rSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		if sel {
			rowBG = th.SurfaceAccent
			rSt = th.SelectionStyle()
		} else if hov {
			rowBG = th.Surface2
			rSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		}
		body.Fill(rowRect, ' ', rSt)
		if sel {
			body.SetCell(contentRect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		}
		lx := contentRect.X + 2
		rx := contentRect.X + contentW - 1
		if row.badge != "" && rx-lx > render.MeasureWidth(row.badge)+6 {
			bw := render.MeasureWidth(row.badge)
			bx := rx - bw
			fg := th.TextSecondary
			if row.tone != kit.ToneNeutral {
				fg = kit.ToneColor(row.tone, th)
			}
			body.DrawText(bx, ry, bw, row.badge, tcell.StyleDefault.Foreground(fg).Background(rowBG).Bold(sel))
			rx = bx - 2
		}
		if lx < rx {
			used := body.DrawTextEllipsis(lx, ry, rx-lx, row.label, rSt.Bold(sel))
			lx += used
		}
		if row.detail != "" && rx-lx > 4 {
			lx += 2
			body.DrawTextEllipsis(lx, ry, rx-lx, row.detail, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
		}
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("agent:mcpsec:row:%d", idx),
				Index:  idx,
				Data:   mcpSecretRowHit{index: idx},
				ZIndex: bodyZ + 1,
			})
		}
	}
	if hasScroll {
		sbRect := layout.Rect{X: contentRect.X + contentRect.W - 1, Y: y, W: 1, H: listH}
		body.DrawScrollbar(sbRect, len(st.rows), listH, st.scroll,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg),
			tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		)
	}
}

func (m *Model) renderMCPDetailInRect(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil {
		return
	}
	rightBtns := []cfgBtnItem{
		{id: "agent:cfg:act:secrets", label: "b: Bound Secrets", tone: kit.ToneInfo, data: agentCfgActionHit{action: "secrets"}},
	}
	contentRect := m.renderAgentCfgBreadcrumb(body, hm, rect, bodyZ, th, m.cfgOverlay.hoverID, []string{"MCP", nonEmpty(dt.title, "MCP Server (Read-Only) · "+dt.serverID)}, rightBtns)
	if contentRect.W <= 0 || contentRect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	bodyW := max(1, contentRect.W-4)
	var wrapped []string
	for _, ln := range dt.lines {
		if ln == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, render.WrapText(ln, bodyW)...)
	}
	maxOff := max(0, len(wrapped)-contentRect.H)
	if dt.scroll > maxOff {
		dt.scroll = maxOff
	}
	if dt.scroll < 0 {
		dt.scroll = 0
	}
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	for row := 0; row < contentRect.H && dt.scroll+row < len(wrapped); row++ {
		body.DrawTextEllipsis(contentRect.X+2, contentRect.Y+row, bodyW, wrapped[dt.scroll+row], st)
	}
	if len(wrapped) > contentRect.H && contentRect.W > 2 {
		sbRect := layout.Rect{X: contentRect.X + contentRect.W - 1, Y: contentRect.Y, W: 1, H: contentRect.H}
		body.DrawScrollbar(sbRect, len(wrapped), contentRect.H, dt.scroll,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg),
			tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		)
	}
}
