package agent

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	uirt "dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

// --- /goal, /loop, /mcp, /paste, /think, /plan, /verify, /switch, /help ---

func (m *Model) executeDepthSlash(cmdName, arg string, ctx pane.Context) (uirt.Cmd, bool, bool) {
	// Guard destructive session commands during an active turn.
	if m.turnActive {
		switch cmdName {
		case "/clear", "/rewind", "/resume", "/sessions", "/switch", "/compact":
			m.setNotice("Cancel active turn (Esc/Ctrl+C) before running "+cmdName, kit.ToneWarning, ctx)
			return nil, false, true
		}
	}

	switch cmdName {
	case "/goal":
		cmd, ok := m.handleGoalSlash(arg, ctx)
		return cmd, ok, true
	case "/loop":
		cmd, ok := m.handleLoopSlash(arg, ctx)
		return cmd, ok, true
	case "/thinking", "/think":
		if strings.TrimSpace(arg) == "" {
			m.openThinkingPicker()
			return nil, true, true
		}
		cmd, ok := m.setThinkingDisplayCmd(arg, ctx)
		return cmd, ok, true
	case "/verify":
		if arg == "" {
			m.openVerifyPicker()
			return nil, true, true
		}
		cmd, ok := m.applyVerifyPolicy(arg, ctx)
		return cmd, ok, true
	case "/settings", "/config":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_settings"})
		} else if m.cfgAdvPort() != nil {
			return m.openAgentConfigOverlay(agentCfgSafety), true, true
		}
		return nil, true, true
	case "/hooks", "/hook":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_settings", Target: "hooks"})
		} else {
			m.setNotice("Settings unavailable", kit.ToneWarning, ctx)
			return nil, false, true
		}
		return nil, true, true
	case "/group":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_group"})
		} else {
			m.setNotice("Group pane unavailable", kit.ToneWarning, ctx)
			return nil, false, true
		}
		return nil, true, true
	case "/worktree":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_worktrees"})
		} else {
			m.setNotice("Worktree modal unavailable", kit.ToneWarning, ctx)
			return nil, false, true
		}
		return nil, true, true
	case "/switch":
		if arg == "" {
			m.setNotice("Usage: /switch <agent-id>", kit.ToneWarning, ctx)
			return nil, false, true
		}
		return m.switchAgentCmd(arg), true, true
	case "/search":
		if strings.TrimSpace(arg) == "" {
			m.openSessionSearchForm()
			return nil, true, true
		}
		return m.openSearchSessionsPicker(arg), true, true
	case "/provider", "/providers":
		return m.openAgentConfigOverlay(agentCfgProviders), true, true
	case "/models":
		return m.openAgentConfigOverlay(agentCfgModels), true, true
	case "/apikey", "/apikeys":
		return m.openAgentConfigOverlay(agentCfgAPIKeys), true, true
	case "/skills":
		return m.openAgentConfigOverlay(agentCfgSkills), true, true
	case "/safety", "/agent-settings":
		return m.openAgentConfigOverlay(agentCfgSafety), true, true
	case "/mcp":
		if strings.HasPrefix(strings.ToLower(arg), "reconnect ") {
			srv := strings.TrimSpace(arg[len("reconnect "):])
			return m.reconnectMCPCmd(srv), true, true
		}
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "manage", "config", "edit", "add":
			if m.cfgAdvPort() != nil {
				return m.openAgentConfigOverlay(agentCfgMCP), true, true
			}
		case "status", "list":
			m.openMCPModal()
			return m.mcpStatusCmd(), true, true
		}
		if m.advPort() != nil {
			m.openMCPModal()
			return m.mcpStatusCmd(), true, true
		}
		if m.cfgAdvPort() != nil {
			return m.openAgentConfigOverlay(agentCfgMCP), true, true
		}
		m.openMCPModal()
		return m.mcpStatusCmd(), true, true
	case "/plan":
		if len(m.depth.plan) == 0 {
			m.setNotice("No active plan steps", kit.ToneNeutral, ctx)
			return nil, true, true
		}
		m.depth.planManualToggle = true
		m.depth.planExpanded = !m.depth.planExpanded
		return nil, true, true
	case "/paste":
		if len(m.composer.Pastes()) == 0 {
			m.setNotice("No folded pastes in composer", kit.ToneNeutral, ctx)
			return nil, true, true
		}
		m.openPastePreviewModal()
		return nil, true, true
	case "/copy":
		m.copyLatestAssistantReply(ctx)
		return nil, true, true
	case "/help":
		m.openHelpModal()
		return nil, true, true
	}
	return nil, false, false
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
		{Key: "↑/↓", Label: "Select"},
		{Key: "Enter", Label: "Edit"},
		{Key: "e", Label: "Inline"},
		{Key: "d", Label: "Remove"},
		{Key: "E", Label: "All Inline"},
		{Key: "Esc", Label: "Close"},
	}
	m.depth.infoModal = mod
	m.depth.infoKind = infoPaste
	m.depth.pasteSel = 0
	m.depth.infoScroll = 0
}

func (m *Model) openSessionSearchForm() {
	m.closeComposerPopups()
	m.search.active = false
	fm := kit.NewFormModal("agent:sess_search_form:"+m.paneUID, "Search Agent Sessions (Full-Text)")
	fm.Open("Search Agent Sessions (Full-Text)", "Search", []kit.FormField{
		{ID: "query", Label: "Query", Kind: kit.FieldText, Required: true, Placeholder: "Search message bodies, tool calls, and outputs…"},
	}, formSessionSearch)
	m.depth.formKind = formSessionSearch
	m.depth.formModal = fm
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
		return m.finishDepthForm(m.depth.formModal.HandleKey(ev), ctx)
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
			pastes := m.composer.Pastes()
			if m.depth.pasteSel >= len(pastes) {
				m.depth.pasteSel = max(0, len(pastes)-1)
			}
			switch name {
			case "j", "down":
				if m.depth.pasteSel+1 < len(pastes) {
					m.depth.pasteSel++
				} else {
					m.depth.infoScroll++
				}
			case "k", "up":
				if m.depth.infoScroll > 0 {
					m.depth.infoScroll--
				} else if m.depth.pasteSel > 0 {
					m.depth.pasteSel--
				}
			case "pagedown", "ctrl+d":
				m.depth.infoScroll += 6
			case "pageup", "ctrl+u":
				m.depth.infoScroll = max(0, m.depth.infoScroll-6)
			case "enter", "a":
				if m.depth.pasteSel >= 0 && m.depth.pasteSel < len(pastes) {
					p := pastes[m.depth.pasteSel]
					m.depth.infoKind = infoNone
					m.depth.infoModal = nil
					m.openPasteEditorForm(p)
				}
			case "e":
				if m.depth.pasteSel >= 0 && m.depth.pasteSel < len(pastes) {
					m.composer.ExpandPasteInline(pastes[m.depth.pasteSel].ID)
					if len(m.composer.Pastes()) == 0 {
						m.depth.infoKind = infoNone
						m.depth.infoModal = nil
					}
					return m.syncComposerTriggers()
				}
			case "E", "shift+e":
				for _, p := range pastes {
					m.composer.ExpandPasteInline(p.ID)
				}
				m.depth.infoKind = infoNone
				m.depth.infoModal = nil
				return m.syncComposerTriggers()
			case "d", "x":
				if m.depth.pasteSel >= 0 && m.depth.pasteSel < len(pastes) {
					m.composer.RemovePaste(pastes[m.depth.pasteSel].ID)
					if len(m.composer.Pastes()) == 0 {
						m.depth.infoKind = infoNone
						m.depth.infoModal = nil
					} else if m.depth.pasteSel >= len(m.composer.Pastes()) {
						m.depth.pasteSel = len(m.composer.Pastes()) - 1
					}
					return m.syncComposerTriggers()
				}
			}
		case infoHelp:
			switch name {
			case "j", "down":
				m.depth.infoScroll++
			case "k", "up":
				m.depth.infoScroll = max(0, m.depth.infoScroll-1)
			case "pagedown", "ctrl+d":
				m.depth.infoScroll += 8
			case "pageup", "ctrl+u":
				m.depth.infoScroll = max(0, m.depth.infoScroll-8)
			}
		case infoGoal:
			acts := m.goalControlActions()
			switch name {
			case "j", "down":
				if m.depth.controlSel < len(acts)-1 {
					m.depth.controlSel++
				}
			case "k", "up":
				if m.depth.controlSel > 0 {
					m.depth.controlSel--
				}
			case "pagedown", "ctrl+d":
				m.depth.infoScroll += 5
			case "pageup", "ctrl+u":
				m.depth.infoScroll = max(0, m.depth.infoScroll-5)
			case "enter":
				if m.depth.controlSel >= 0 && m.depth.controlSel < len(acts) {
					return m.executeGoalControlAction(acts[m.depth.controlSel].id)
				}
			}
		case infoLoop:
			acts := m.loopControlActions()
			switch name {
			case "j", "down":
				if m.depth.controlSel < len(acts)-1 {
					m.depth.controlSel++
				}
			case "k", "up":
				if m.depth.controlSel > 0 {
					m.depth.controlSel--
				}
			case "pagedown", "ctrl+d":
				m.depth.infoScroll += 5
			case "pageup", "ctrl+u":
				m.depth.infoScroll = max(0, m.depth.infoScroll-5)
			case "enter":
				if m.depth.controlSel >= 0 && m.depth.controlSel < len(acts) {
					return m.executeLoopControlAction(acts[m.depth.controlSel].id)
				}
			}
		}
		return nil
	}
	return nil
}

func (m *Model) handleDepthModalMouse(ev *tcell.EventMouse, ctx pane.Context) (uirt.Cmd, bool) {
	if m.depth.formKind != formNone && m.depth.formModal != nil {
		return m.finishDepthForm(m.depth.formModal.HandleMouse(ev, m.lastHits), ctx), true
	}
	if m.depth.confirmModal != nil {
		return m.finishDepthConfirm(m.depth.confirmModal.HandleMouse(ev, m.lastHits), ctx), true
	}
	if m.depth.infoKind != infoNone && m.depth.infoModal != nil {
		btns := ev.Buttons()
		if btns&tcell.WheelUp != 0 {
			m.depth.infoScroll = max(0, m.depth.infoScroll-3)
			return nil, true
		}
		if btns&tcell.WheelDown != 0 {
			m.depth.infoScroll += 3
			return nil, true
		}
		if btns&tcell.ButtonPrimary != 0 && m.lastHits != nil {
			x, y := ev.Position()
			if target, ok := m.lastHits.Hit(x, y); ok {
				if hit, ok := target.Data.(controlModalActionHit); ok {
					if hit.kind == "goal" {
						return m.executeGoalControlAction(hit.action), true
					}
					if hit.kind == "loop" {
						return m.executeLoopControlAction(hit.action), true
					}
				}
			}
		}
		if m.depth.infoModal.HandleMouse(ev, m.lastHits) {
			m.depth.infoKind = infoNone
			m.depth.infoModal = nil
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) finishDepthForm(res kit.FormResult, ctx pane.Context) uirt.Cmd {
	if res.Canceled {
		m.depth.formKind = formNone
		m.depth.formModal = nil
		return nil
	}
	if res.ActionID != "" && m.depth.formKind == formPasteEdit {
		switch res.ActionID {
		case "unwrap":
			m.composer.UpdatePasteText(m.depth.pasteEditID, res.Values["text"])
			m.composer.ExpandPasteInline(m.depth.pasteEditID)
			m.depth.formKind = formNone
			m.depth.formModal = nil
			m.setNotice("Expanded paste inline", kit.ToneInfo, ctx)
			return m.syncComposerTriggers()
		case "copy":
			if txt := res.Values["text"]; txt != "" && ctx.CopyText != nil {
				ctx.CopyText(txt)
				if m.depth.formModal != nil {
					m.depth.formModal.Status = "Copied paste text"
					m.depth.formModal.StatusTone = kit.ToneSuccess
				}
			}
			return nil
		}
	}
	if !res.Submitted {
		return nil
	}
	kind := m.depth.formKind
	if kind == formPasteEdit {
		m.depth.formKind = formNone
		m.depth.formModal = nil
		m.composer.UpdatePasteText(m.depth.pasteEditID, res.Values["text"])
		return m.syncComposerTriggers()
	}
	if kind == formSessionSearch {
		q := strings.TrimSpace(res.Values["query"])
		if q == "" {
			if m.depth.formModal != nil {
				m.depth.formModal.Error = "search query is required"
			}
			return nil
		}
		m.depth.formKind = formNone
		m.depth.formModal = nil
		return m.openSearchSessionsPicker(q)
	}
	if kind == formGoal {
		obj := strings.TrimSpace(res.Values["objective"])
		if obj == "" {
			if m.depth.formModal != nil {
				m.depth.formModal.Error = "objective is required"
			}
			return nil
		}
		maxIt := m.defaultGoalMaxIterations()
		if rawMax := strings.TrimSpace(res.Values["max_iters"]); rawMax != "" {
			n, err := strconv.Atoi(rawMax)
			if err != nil || n < 1 || n > 100 {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = "max iterations must be between 1 and 100"
				}
				return nil
			}
			maxIt = n
		}
		timeout := strings.TrimSpace(res.Values["timeout"])
		if timeout != "" {
			d, err := time.ParseDuration(timeout)
			if err != nil || d <= 0 {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = fmt.Sprintf("invalid timeout %q (example: 30m)", timeout)
				}
				return nil
			}
		}
		var budget float64
		if rawB := strings.TrimSpace(res.Values["budget"]); rawB != "" {
			f, err := strconv.ParseFloat(rawB, 64)
			if err != nil || f <= 0 || f > 1000 {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = "budget must be between 0 and 1000 USD"
				}
				return nil
			}
			budget = f
		}
		m.depth.formKind = formNone
		m.depth.formModal = nil
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target:         m.paneUID,
			Kind:           "goal",
			Action:         "start",
			Prompt:         obj,
			VerifyCmd:      strings.TrimSpace(res.Values["verify"]),
			MaxIterations:  maxIt,
			Timeout:        timeout,
			MaxCostUSD:     budget,
			VerifySubagent: res.Bools["audit"],
		})
	}
	if kind == formLoop {
		prompt := strings.TrimSpace(res.Values["prompt"])
		if prompt == "" {
			if m.depth.formModal != nil {
				m.depth.formModal.Error = "prompt is required"
			}
			return nil
		}
		interval := strings.TrimSpace(res.Values["interval"])
		loopKind := "continuous"
		if interval != "" {
			d, err := time.ParseDuration(interval)
			if err != nil || d <= 0 {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = fmt.Sprintf("invalid interval %q (example: 5m)", interval)
				}
				return nil
			}
			loopKind = "periodic"
		}
		maxIt := m.defaultLoopMaxIterations()
		if rawMax := strings.TrimSpace(res.Values["max_iters"]); rawMax != "" {
			n, err := strconv.Atoi(rawMax)
			if err != nil || n < 0 {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = fmt.Sprintf("invalid max iterations %q", rawMax)
				}
				return nil
			}
			maxIt = n
		}
		untilMatch := strings.TrimSpace(res.Values["until_match"])
		if untilMatch != "" {
			if _, err := regexp.Compile(untilMatch); err != nil {
				if m.depth.formModal != nil {
					m.depth.formModal.Error = fmt.Sprintf("invalid regex: %v", err)
				}
				return nil
			}
		}
		m.depth.formKind = formNone
		m.depth.formModal = nil
		return m.runModeCmd(appport.AgentRunModeRequest{
			Target:        m.paneUID,
			Kind:          "loop",
			Action:        "start",
			Prompt:        prompt,
			LoopKind:      loopKind,
			Interval:      interval,
			MaxIterations: maxIt,
			UntilCmd:      strings.TrimSpace(res.Values["until"]),
			UntilMatch:    untilMatch,
			FreshContext:  res.Bools["fresh"],
		})
	}
	m.depth.formKind = formNone
	m.depth.formModal = nil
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
	// Restore prompt into composer only after Rewind succeeds (in handleActionMsg).
	m.depth.pendingRewindPrompt = strings.TrimSpace(pt.Prompt)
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

	case clipboardTextMsg:
		if strings.TrimSpace(ev.text) != "" {
			if !m.tryAttachDroppedPaths(ev.text, ctx) {
				act := m.composer.HandlePaste(ev.text)
				if act.Changed {
					return m.syncComposerTriggers(), true
				}
			}
		}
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
