package agent

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
)

func (m *Model) listSlashCommandsCmd() uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		cmds, err := adv.ListSlashCommands(ensureCtx(ctx), target)
		return slashCommandsMsg{cmds: cmds, err: err}
	}
}

func (m *Model) runModeCmd(req appport.AgentRunModeRequest) uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return func(context.Context) uirt.Msg {
			return agentActionMsg{op: req.Kind, err: fmt.Errorf("agent run mode requires advanced backend port")}
		}
	}
	return func(ctx context.Context) uirt.Msg {
		res, err := adv.AgentRunMode(ensureCtx(ctx), req)
		return agentActionMsg{op: req.Kind, res: res, err: err, fallback: req.Kind + " " + req.Action}
	}
}

func (m *Model) rewindWithOptionsCmd(checkpointID string, restoreFiles bool) uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return m.rewindAgentCmd(checkpointID)
	}
	req := appport.RewindOptionsRequest{
		Target:       m.paneUID,
		CheckpointID: checkpointID,
		RestoreFiles: restoreFiles,
	}
	return func(ctx context.Context) uirt.Msg {
		res, err := adv.RewindAgentWithOptions(ensureCtx(ctx), req)
		return agentActionMsg{op: "rewind", res: res, err: err, fallback: "Rewound to " + checkpointID}
	}
}

func (m *Model) searchSessionsCmd(query string, allWorkspaces bool) uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return func(context.Context) uirt.Msg {
			return sessionSearchMsg{query: query, err: fmt.Errorf("session search unavailable")}
		}
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		hits, err := adv.SearchAgentSessions(ensureCtx(ctx), target, query, allWorkspaces, 30)
		return sessionSearchMsg{query: query, hits: hits, err: err}
	}
}

func (m *Model) mcpStatusCmd() uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return func(context.Context) uirt.Msg {
			return mcpStatusMsg{err: fmt.Errorf("MCP status unavailable")}
		}
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		servers, err := adv.MCPStatus(ensureCtx(ctx), target)
		return mcpStatusMsg{servers: servers, err: err}
	}
}

func (m *Model) reconnectMCPCmd(serverID string) uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		res, err := adv.ReconnectMCPServer(ensureCtx(ctx), target, serverID)
		return agentActionMsg{op: "mcp_reconnect", res: res, err: err, fallback: "Reconnected " + serverID}
	}
}

func (m *Model) setVerifyCmd(policy string) uirt.Cmd {
	norm := strings.ToLower(strings.TrimSpace(policy))
	if norm == "off" || norm == "on_failure" || norm == "always" {
		m.depth.autoVerify = norm
	}
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(bgCtx context.Context) uirt.Msg {
		res, err := adv.SetAgentVerify(ensureCtx(bgCtx), target, norm)
		return agentActionMsg{op: "verify", res: res, err: err, fallback: "Verify policy: " + norm}
	}
}

func (m *Model) applyVerifyPolicy(policy string, ctx pane.Context) (uirt.Cmd, bool) {
	norm := strings.ToLower(strings.TrimSpace(policy))
	switch norm {
	case "off", "on_failure", "always":
	default:
		m.setNotice(fmt.Sprintf("Invalid verify policy %q (expected off|on_failure|always)", policy), kit.ToneWarning, ctx)
		return nil, false
	}
	m.depth.autoVerify = norm
	var cmds []uirt.Cmd
	if cmd := m.setVerifyCmd(norm); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cfgAdv := m.cfgAdvPort(); cfgAdv != nil {
		cmds = append(cmds, func(bgCtx context.Context) uirt.Msg {
			eco, err := cfgAdv.MutateEcosystem(ensureCtx(bgCtx), appport.EcosystemMutationRequest{
				Op:    "set_agent_pref",
				Key:   "auto_verify",
				Value: norm,
			})
			return agentCfgEcoLoadedMsg{op: "auto_verify", eco: eco, err: err}
		})
	}
	if len(cmds) == 0 {
		m.setNotice("Verify policy: "+norm, kit.ToneSuccess, ctx)
		return nil, true
	}
	return uirt.Batch(cmds...), true
}

func (m *Model) switchAgentCmd(agentID string) uirt.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		res, err := adv.SwitchAgentBackend(ensureCtx(ctx), target, agentID)
		return agentActionMsg{op: "switch", res: res, err: err, fallback: "Switched to " + agentID}
	}
}

func parsePositiveInt(raw string, def int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def
	}
	n := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return def
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
