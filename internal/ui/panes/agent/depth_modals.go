package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

// --- /goal, /loop, /mcp, /paste, /think, /plan, /verify, /switch, /help ---

func (m *Model) executeDepthSlash(cmdName, arg string, ctx pane.Context) (uirt.Cmd, bool) {
	// Guard destructive session commands during an active turn.
	if m.turnActive {
		switch cmdName {
		case "/clear", "/rewind", "/resume", "/switch":
			m.setNotice("Cancel active turn (Ctrl+C) before running "+cmdName, kit.ToneWarning, ctx)
			return nil, true
		}
	}

	switch cmdName {
	case "/goal":
		return m.handleGoalSlash(arg, ctx), true
	case "/loop":
		return m.handleLoopSlash(arg, ctx), true
	case "/verify":
		if arg == "" {
			m.setNotice("Usage: /verify off|on_failure|always (current: "+nonEmpty(m.depth.verification, "default")+")", kit.ToneInfo, ctx)
			return nil, true
		}
		return m.setVerifyCmd(arg), true
	case "/switch":
		if arg == "" {
			m.setNotice("Usage: /switch <agent-id>", kit.ToneWarning, ctx)
			return nil, true
		}
		return m.switchAgentCmd(arg), true
	case "/search":
		if strings.TrimSpace(arg) == "" {
			m.setNotice("Usage: /search <query>", kit.ToneWarning, ctx)
			return nil, true
		}
		return m.openSearchSessionsPicker(arg), true
	case "/provider", "/providers":
		return m.openAgentConfigOverlay(agentCfgProviders), true
	case "/models":
		return m.openAgentConfigOverlay(agentCfgModels), true
	case "/apikey", "/apikeys":
		return m.openAgentConfigOverlay(agentCfgAPIKeys), true
	case "/skills":
		return m.openAgentConfigOverlay(agentCfgSkills), true
	case "/safety", "/agent-settings":
		return m.openAgentConfigOverlay(agentCfgSafety), true
	case "/mcp":
		if strings.HasPrefix(strings.ToLower(arg), "reconnect ") {
			srv := strings.TrimSpace(arg[len("reconnect "):])
			return m.reconnectMCPCmd(srv), true
		}
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "manage", "config", "edit", "add":
			if m.cfgAdvPort() != nil {
				return m.openAgentConfigOverlay(agentCfgMCP), true
			}
		case "status", "list":
			m.openMCPModal()
			return m.mcpStatusCmd(), true
		}
		if m.advPort() != nil {
			m.openMCPModal()
			return m.mcpStatusCmd(), true
		}
		if m.cfgAdvPort() != nil {
			return m.openAgentConfigOverlay(agentCfgMCP), true
		}
		m.openMCPModal()
		return m.mcpStatusCmd(), true
	case "/think":
		m.cycleThinkingDisplay(ctx)
		return nil, true
	case "/plan":
		if len(m.depth.plan) == 0 {
			m.setNotice("No active plan steps", kit.ToneNeutral, ctx)
			return nil, true
		}
		m.depth.planExpanded = !m.depth.planExpanded
		return nil, true
	case "/paste":
		if len(m.composer.Pastes()) == 0 {
			m.setNotice("No folded pastes in composer", kit.ToneNeutral, ctx)
			return nil, true
		}
		m.openPastePreviewModal()
		return nil, true
	case "/copy":
		m.copyLatestAssistantReply(ctx)
		return nil, true
	case "/help":
		m.openHelpModal()
		return nil, true
	}
	return nil, false
}

func (m *Model) handleGoalSlash(arg string, ctx pane.Context) uirt.Cmd {
	low := strings.ToLower(strings.TrimSpace(arg))
	switch {
	case low == "" || low == "new":
		m.openGoalForm()
		return nil
	case low == "pause":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "goal", Action: "pause"})
	case low == "resume":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "goal", Action: "resume"})
	case low == "stop" || low == "cancel":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "goal", Action: "stop"})
	case low == "status":
		if m.depth.goal == nil {
			m.setNotice("No active /goal run", kit.ToneNeutral, ctx)
		} else {
			g := m.depth.goal
			m.setNotice(fmt.Sprintf("Goal [%s] %d/%d: %s", g.Status, g.Iteration, g.MaxIterations, g.Objective), kit.ToneInfo, ctx)
		}
		return nil
	default:
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target: m.paneUID,
			Kind:   "goal",
			Action: "start",
			Prompt: arg,
		})
	}
}

func (m *Model) handleLoopSlash(arg string, ctx pane.Context) uirt.Cmd {
	low := strings.ToLower(strings.TrimSpace(arg))
	switch {
	case low == "" || low == "new":
		m.openLoopForm()
		return nil
	case low == "pause":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "loop", Action: "pause"})
	case low == "resume":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "loop", Action: "resume"})
	case low == "trigger" || low == "now":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "loop", Action: "trigger"})
	case low == "stop" || low == "cancel":
		return m.runModeCmd(appport.AgentRunModeRequest{Target: m.paneUID, Kind: "loop", Action: "stop"})
	case low == "status":
		if m.depth.loop == nil {
			m.setNotice("No active /loop run", kit.ToneNeutral, ctx)
		} else {
			l := m.depth.loop
			m.setNotice(fmt.Sprintf("Loop [%s] #%d: %s", l.Status, l.Iteration, l.Prompt), kit.ToneInfo, ctx)
		}
		return nil
	default:
		fields := strings.Fields(arg)
		interval := ""
		loopKind := "continuous"
		prompt := arg
		if len(fields) >= 2 {
			if d, err := time.ParseDuration(fields[0]); err == nil && d > 0 {
				interval = fields[0]
				loopKind = "periodic"
				prompt = strings.TrimSpace(strings.TrimPrefix(arg, fields[0]))
			}
		}
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target:   m.paneUID,
			Kind:     "loop",
			Action:   "start",
			LoopKind: loopKind,
			Interval: interval,
			Prompt:   prompt,
		})
	}
}

func (m *Model) openGoalForm() {
	fm := kit.NewFormModal("agent:goal:"+m.paneUID, "Start Autonomous Goal (/goal)")
	fm.Open("Start Autonomous Goal", "Start Goal", []kit.FormField{
		{ID: "objective", Label: "Objective", Kind: kit.FieldMultiline, Required: true, Placeholder: "Describe the end-state goal to achieve and verify…"},
		{ID: "max_iters", Label: "Max Iterations", Kind: kit.FieldText, Value: "8", Placeholder: "e.g. 8"},
	}, formGoal)
	m.depth.formKind = formGoal
	m.depth.formModal = fm
}

func (m *Model) openLoopForm() {
	fm := kit.NewFormModal("agent:loop:"+m.paneUID, "Start Agent Loop (/loop)")
	fm.Open("Start Agent Loop", "Start Loop", []kit.FormField{
		{ID: "prompt", Label: "Prompt", Kind: kit.FieldMultiline, Required: true, Placeholder: "Task to execute on each iteration…"},
		{ID: "kind", Label: "Mode", Kind: kit.FieldSelect, Options: []string{"continuous", "periodic"}, Value: "continuous"},
		{ID: "interval", Label: "Interval (for periodic)", Kind: kit.FieldText, Value: "5m", Placeholder: "e.g. 5m, 30s"},
		{ID: "max_iters", Label: "Max Iterations (0=unlimited)", Kind: kit.FieldText, Value: "10", Placeholder: "e.g. 10"},
	}, formLoop)
	m.depth.formKind = formLoop
	m.depth.formModal = fm
}

func (m *Model) openRewindConfirm(pt appport.RewindPointInfo) {
	m.depth.pendingRewindPt = pt
	msg := fmt.Sprintf("Rewind to checkpoint %s", nonEmpty(pt.CheckpointID, pt.ID))
	if pt.FilesCount > 0 {
		msg += fmt.Sprintf(" (%d file(s) changed)", pt.FilesCount)
	}
	m.depth.confirmModal = kit.NewConfirmModal(
		"agent:rewind_confirm:"+m.paneUID,
		"Rewind Checkpoint",
		msg,
		kit.ConfirmOption{ID: "both", Key: "y", Label: "Code + Conversation", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "conv", Key: "c", Label: "Conversation Only", Tone: kit.ToneInfo},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
}

func (m *Model) openMCPModal() {
	mod := kit.NewModal("agent:mcp:"+m.paneUID, "MCP Servers")
	mod.WidthPct = 76
	mod.HeightPct = 66
	mod.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "r/Enter", Label: "Reconnect"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoMCP
	m.depth.mcpSel = 0
	m.depth.infoScroll = 0
}

func (m *Model) openPastePreviewModal() {
	mod := kit.NewModal("agent:paste:"+m.paneUID, "Folded Pastes")
	mod.WidthPct = 80
	mod.HeightPct = 72
	mod.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "e", Label: "Expand Inline"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoPaste
	m.depth.infoScroll = 0
}

func (m *Model) openHelpModal() {
	mod := kit.NewModal("agent:help:"+m.paneUID, "Agent Commands & Shortcuts")
	mod.WidthPct = 78
	mod.HeightPct = 74
	mod.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoHelp
	m.depth.infoScroll = 0
}

func (m *Model) cycleThinkingDisplay(ctx pane.Context) {
	switch m.depth.thinkingDisplay {
	case "expanded":
		m.depth.thinkingDisplay = "hidden"
	case "hidden":
		m.depth.thinkingDisplay = "collapsed"
	default:
		m.depth.thinkingDisplay = "expanded"
	}
	for i, it := range m.items {
		if it.Kind == "thinking" {
			delete(m.expandedItems, itemKey(i, it))
		}
	}
	m.invalidateAllCards()
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	m.setNotice("Thinking display: "+m.depth.thinkingDisplay, kit.ToneInfo, ctx)
}

func (m *Model) copyLatestAssistantReply(ctx pane.Context) {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].Kind == "assistant" && strings.TrimSpace(m.items[i].Text) != "" {
			if ctx.CopyText != nil {
				ctx.CopyText(m.items[i].Text)
			}
			m.setNotice("Copied latest assistant reply", kit.ToneSuccess, ctx)
			return
		}
	}
	m.setNotice("No assistant reply to copy", kit.ToneNeutral, ctx)
}

func (m *Model) handleDepthModalKey(ev *tcell.EventKey, ctx pane.Context) uirt.Cmd {
	if m.depth.formKind != formNone && m.depth.formModal != nil {
		return m.finishDepthForm(m.depth.formModal.HandleKey(ev))
	}
	if m.depth.confirmModal != nil {
		return m.finishDepthConfirm(m.depth.confirmModal.HandleKey(ev), ctx)
	}
	if m.depth.infoKind != infoNone {
		name := kit.NormalizeKey(ev)
		if name == "escape" || name == "q" {
			m.depth.infoKind = infoNone
			m.depth.infoModal = nil
			return nil
		}
		switch m.depth.infoKind {
		case infoMCP:
			switch name {
			case "j", "down":
				if m.depth.mcpSel < len(m.depth.mcpServers)-1 {
					m.depth.mcpSel++
				}
			case "k", "up":
				if m.depth.mcpSel > 0 {
					m.depth.mcpSel--
				}
			case "r", "enter":
				if m.depth.mcpSel >= 0 && m.depth.mcpSel < len(m.depth.mcpServers) {
					return m.reconnectMCPCmd(m.depth.mcpServers[m.depth.mcpSel].Name)
				}
			}
		case infoPaste:
			switch name {
			case "j", "down":
				m.depth.infoScroll++
			case "k", "up":
				m.depth.infoScroll = max(0, m.depth.infoScroll-1)
			case "e":
				for _, p := range m.composer.Pastes() {
					m.composer.ExpandPasteInline(p.ID)
				}
				m.depth.infoKind = infoNone
				m.depth.infoModal = nil
			}
		case infoHelp:
			switch name {
			case "j", "down":
				m.depth.infoScroll++
			case "k", "up":
				m.depth.infoScroll = max(0, m.depth.infoScroll-1)
			}
		}
		return nil
	}
	return nil
}

func (m *Model) handleDepthModalMouse(ev *tcell.EventMouse, ctx pane.Context) (uirt.Cmd, bool) {
	if m.depth.formKind != formNone && m.depth.formModal != nil {
		return m.finishDepthForm(m.depth.formModal.HandleMouse(ev, m.lastHits)), true
	}
	if m.depth.confirmModal != nil {
		return m.finishDepthConfirm(m.depth.confirmModal.HandleMouse(ev, m.lastHits), ctx), true
	}
	if m.depth.infoKind != infoNone && m.depth.infoModal != nil {
		if m.depth.infoModal.HandleMouse(ev, m.lastHits) {
			m.depth.infoKind = infoNone
			m.depth.infoModal = nil
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) finishDepthForm(res kit.FormResult) uirt.Cmd {
	if res.Canceled {
		m.depth.formKind = formNone
		m.depth.formModal = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.depth.formKind
	m.depth.formKind = formNone
	m.depth.formModal = nil
	if kind == formGoal {
		maxIt := parsePositiveInt(res.Values["max_iters"], 8)
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target:        m.paneUID,
			Kind:          "goal",
			Action:        "start",
			Prompt:        strings.TrimSpace(res.Values["objective"]),
			MaxIterations: maxIt,
		})
	}
	if kind == formLoop {
		maxIt := parsePositiveInt(res.Values["max_iters"], 0)
		loopKind := strings.TrimSpace(res.Values["kind"])
		interval := ""
		if strings.EqualFold(loopKind, "periodic") {
			interval = strings.TrimSpace(res.Values["interval"])
		}
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target:        m.paneUID,
			Kind:          "loop",
			Action:        "start",
			Prompt:        strings.TrimSpace(res.Values["prompt"]),
			LoopKind:      loopKind,
			Interval:      interval,
			MaxIterations: maxIt,
		})
	}
	return nil
}

func (m *Model) finishDepthConfirm(res kit.ConfirmResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled || res.OptionID == "cancel" {
		m.depth.confirmModal = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	pt := m.depth.pendingRewindPt
	m.depth.confirmModal = nil
	restoreFiles := res.OptionID == "both"
	if strings.TrimSpace(pt.Prompt) != "" && m.composer.Empty() {
		m.composer.SetValue(pt.Prompt)
	}
	id := nonEmpty(pt.CheckpointID, pt.ID)
	m.setNotice("Rewinding…", kit.ToneInfo, ctx)
	return m.rewindWithOptionsCmd(id, restoreFiles)
}

func (m *Model) handleDepthMsg(msg uirt.Msg, ctx pane.Context) (uirt.Cmd, bool) {
	switch ev := msg.(type) {
	case slashCommandsMsg:
		if ev.err != nil {
			m.depth.slashFetched = false
			return nil, true
		}
		m.depth.slashFetched = true
		out := make([]slashCommandSpec, 0, len(ev.cmds))
		for _, c := range ev.cmds {
			name := strings.TrimSpace(c.Name)
			if name == "" {
				continue
			}
			if !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			out = append(out, slashCommandSpec{cmd: name, args: c.Usage, desc: c.Description})
		}
		m.depth.dynamicSlash = out
		if tr, ok := m.composer.ActiveTrigger(); ok && tr.Kind == '/' {
			m.updateSlashPopup(tr.Query)
		}
		return nil, true

	case sessionSearchMsg:
		m.handleSessionSearchMsg(ev, ctx)
		return nil, true

	case mcpStatusMsg:
		if ev.err != nil {
			m.setNotice("MCP status error: "+ev.err.Error(), kit.ToneError, ctx)
			return nil, true
		}
		m.depth.mcpServers = ev.servers
		if m.depth.mcpSel >= len(m.depth.mcpServers) {
			m.depth.mcpSel = max(0, len(m.depth.mcpServers)-1)
		}
		return nil, true

	case clipboardImageMsg:
		if ev.err != nil {
			m.setNotice("Clipboard image: "+ev.err.Error(), kit.ToneWarning, ctx)
			return nil, true
		}
		m.addImageAttachment(ev.att, ctx)
		return nil, true
	}
	return nil, false
}

// --- Async Commands for AgentAdvancedPort ---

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
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	target := m.paneUID
	return func(ctx context.Context) uirt.Msg {
		res, err := adv.SetAgentVerify(ensureCtx(ctx), target, policy)
		return agentActionMsg{op: "verify", res: res, err: err, fallback: "Verify policy: " + policy}
	}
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
