package agent

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/textutil"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"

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
	if !primaryPressed || m.lastHits == nil {
		return nil
	}
	x, y := ev.Position()
	if target, ok := m.lastHits.Hit(x, y); ok {
		if d, ok := target.Data.(mcpSecretRowHit); ok && d.index >= 0 && d.index < len(st.rows) {
			st.selected = d.index
			return m.activateMCPSecretRow(st, ctx)
		}
	}
	if st.modal != nil && st.modal.HandleMouse(ev, m.lastHits) {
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
	if primaryPressed && dt.modal != nil && dt.modal.HandleMouse(ev, m.lastHits) {
		m.cfgOverlay.mcpDetail = nil
	}
	return nil
}
