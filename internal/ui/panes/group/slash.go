package group

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) submitComposerText(text string, ctx pane.Context) runtime.Cmd {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	m.lastSubmitted = trimmed
	m.persistPromptHistory(trimmed)
	if strings.HasPrefix(trimmed, "/") {
		return m.executeSlashCommand(trimmed, ctx)
	}
	if m.activeGroupID == "" {
		m.setNotice(kit.ToneWarning, "No group selected — use /new to create one", ctx)
		return nil
	}
	targets := extractMentions(trimmed)
	replyTo := m.replyToCode
	m.replyToCode = ""
	if replyTo == "" {
		replyTo = m.focusedRoundRef
	}
	m.followBottom = true
	return m.postMessageCmd(appport.GroupPostRequest{
		Group:   m.activeGroupID,
		Body:    trimmed,
		ReplyTo: replyTo,
		Targets: targets,
	}, false, trimmed)
}

func (m *Model) executeSlashCommand(line string, ctx pane.Context) runtime.Cmd {
	cmdName := line
	arg := ""
	if idx := strings.IndexFunc(line, unicode.IsSpace); idx >= 0 {
		cmdName = line[:idx]
		arg = strings.TrimSpace(line[idx:])
	}
	cmdName = strings.ToLower(strings.TrimSpace(cmdName))

	switch cmdName {
	// --- Chat & Dispatch ---
	case "/goal":
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		if arg == "" {
			m.openGoalModal(ctx)
			return nil
		}
		coord, maxWaves, obj, err := parseGoalSlashArgs(arg)
		if err != nil {
			m.setNotice(kit.ToneWarning, err.Error(), ctx)
			return nil
		}
		return m.startGoalCmd(appport.GroupGoalRequest{
			Group:       m.activeGroupID,
			Coordinator: coord,
			Objective:   obj,
			MaxWaves:    maxWaves,
		})

	case "/discuss":
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		if arg == "" {
			m.setNotice(kit.ToneWarning, "Usage: /discuss @a @b <question>", ctx)
			return nil
		}
		m.followBottom = true
		return m.postMessageCmd(appport.GroupPostRequest{
			Group:   m.activeGroupID,
			Body:    arg,
			Targets: extractMentions(arg),
			Discuss: true,
		}, true, line)

	case "/any":
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		if arg == "" {
			m.setNotice(kit.ToneWarning, "Usage: /any @a @b <question>", ctx)
			return nil
		}
		replyTo := m.replyToCode
		m.replyToCode = ""
		if replyTo == "" {
			replyTo = m.focusedRoundRef
		}
		m.followBottom = true
		return m.postMessageCmd(appport.GroupPostRequest{
			Group:   m.activeGroupID,
			Body:    arg,
			ReplyTo: replyTo,
			Targets: extractMentions(arg),
			Any:     true,
		}, false, line)

	case "/task":
		if arg == "" {
			if ctx.HostAction != nil {
				ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
			}
			return nil
		}
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		rawAlias, spec, ok := strings.Cut(strings.TrimSpace(arg), " ")
		spec = strings.TrimSpace(spec)
		if !ok || spec == "" {
			m.setNotice(kit.ToneWarning, "Usage: /task @alias <instructions>", ctx)
			return nil
		}
		mem, found := m.memberByAlias(rawAlias)
		if !found {
			m.setNotice(kit.ToneWarning, "Unknown group member: @"+strings.TrimPrefix(rawAlias, "@"), ctx)
			return nil
		}
		agentID := mem.AgentID
		if !supportsWorkerAgent(agentID) {
			m.setNotice(kit.ToneWarning, "Unsupported worker agent "+agentID+" · choose dodo, codex, claude or gemini", ctx)
			return nil
		}
		if m.advPort() != nil {
			return m.loadTaskRoundCmd(m.activeGroupID, m.focusedRoundRef, agentID, spec)
		}
		m.openTaskConfirmModal(agentID, 0, "", spec, nil)
		return nil

	case "/tasks":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
		}
		return nil

	case "/stop", "/cancel":
		if m.activeGroupID == "" {
			return nil
		}
		alias := strings.TrimPrefix(strings.TrimSpace(arg), "@")
		return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, alias, false)

	case "/retry":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			if m.advPort() != nil {
				return m.loadRetryRoundCmd(m.activeGroupID, m.focusedRoundRef, "")
			}
			m.openRetryPickerModal(ctx)
			return nil
		}
		fields := strings.Fields(arg)
		if len(fields) > 2 {
			m.setNotice(kit.ToneWarning, "Usage: /retry @alias [seq|code]", ctx)
			return nil
		}
		alias := strings.TrimPrefix(fields[0], "@")
		roundRef := m.focusedRoundRef
		if len(fields) == 2 {
			roundRef = fields[1]
		}
		if m.advPort() != nil {
			return m.loadRetryRoundCmd(m.activeGroupID, roundRef, alias)
		}
		if disp, ok := m.findLatestFailedDispatch(alias, roundRef); ok {
			m.confirmRetryDispatch(disp, m.messageByCode(disp.TriggerMsgCode))
			return nil
		}
		m.setNotice(kit.ToneWarning, "No retryable failed/timeout dispatch found for @"+alias, ctx)
		return nil

	case "/continue", "/resume":
		if m.activeGroupID == "" {
			return nil
		}
		hops := 3
		if arg != "" {
			if n, err := strconv.Atoi(strings.Fields(arg)[0]); err == nil && n > 0 {
				hops = n
			}
		}
		roundRef := m.focusedRoundRef
		if roundRef == "" && len(m.activeGroup.LoopGuard.Pending) == 1 {
			roundRef = fmt.Sprintf("#%d", m.activeGroup.LoopGuard.Pending[0].RoundSeq)
		} else if roundRef == "" && len(m.activeGroup.LoopGuard.Pending) > 1 {
			m.openPausedRoundsPicker()
			return nil
		}
		return m.continueRoundCmd(m.activeGroupID, roundRef, hops)

	// --- Review & Decisions ---
	case "/council":
		if m.activeGroupID == "" {
			m.setNotice(kit.ToneWarning, "No active group", ctx)
			return nil
		}
		if arg == "" {
			m.openCouncilModal(ctx)
			return nil
		}
		reviewers, chair, anon, prompt, err := parseCouncilSlashArgs(arg)
		if err != nil {
			m.setNotice(kit.ToneWarning, err.Error(), ctx)
			return nil
		}
		a := anon
		return m.startCouncilCmd(appport.GroupCouncilRequest{
			Group:     m.activeGroupID,
			Reviewers: reviewers,
			Chair:     chair,
			Body:      prompt,
			Anonymous: &a,
		})

	case "/critique":
		if m.activeGroupID == "" {
			return nil
		}
		targets, roundRef, anon, err := parseCritiqueSlashArgs(arg, m.focusedRoundRef)
		if err != nil {
			m.setNotice(kit.ToneWarning, err.Error(), ctx)
			return nil
		}
		a := anon
		return m.critiqueRoundCmd(appport.GroupCritiqueRequest{
			Group:     m.activeGroupID,
			RoundRef:  roundRef,
			Targets:   targets,
			Anonymous: &a,
		})

	case "/summarize":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			m.openSummarizePickerModal(ctx)
			return nil
		}
		fields := strings.Fields(arg)
		if len(fields) > 2 {
			m.setNotice(kit.ToneWarning, "Usage: /summarize @alias [seq|code]", ctx)
			return nil
		}
		alias := strings.TrimPrefix(fields[0], "@")
		roundRef := m.focusedRoundRef
		if len(fields) > 1 {
			roundRef = fields[1]
		}
		return m.summarizeRoundCmd(m.activeGroupID, roundRef, alias)

	case "/decision":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			return m.openDecisionsModalCmd()
		}
		supersede, body, err := parseDecisionSlashArgs(arg)
		if err != nil {
			m.setNotice(kit.ToneWarning, err.Error(), ctx)
			return nil
		}
		if body == "" {
			m.openRecordDecisionModal(strings.Join(supersede, ","))
			return nil
		}
		return m.postDecisionCmd(appport.GroupDecisionRequest{
			Group:         m.activeGroupID,
			RoundRef:      m.focusedRoundRef,
			Body:          body,
			SupersedeRefs: supersede,
		})

	case "/decisions":
		return m.openDecisionsModalCmd()

	// --- Members & Control ---
	case "/add":
		return m.openAddMemberPickerCmd(ctx)

	case "/members":
		return m.openManageMembersTab(ctx)

	case "/wake", "/reopen":
		if m.activeGroupID == "" {
			return nil
		}
		var aliases []string
		for _, f := range strings.Fields(arg) {
			if a := strings.TrimPrefix(f, "@"); a != "" {
				aliases = append(aliases, a)
			}
		}
		hidden := true
		return m.wakeMembersCmd(m.activeGroupID, aliases, &hidden)

	case "/hide":
		if m.activeGroupID == "" {
			return nil
		}
		var aliases []string
		for _, f := range strings.Fields(arg) {
			if a := strings.TrimPrefix(f, "@"); a != "" {
				aliases = append(aliases, a)
			}
		}
		return m.hideMembersCmd(m.activeGroupID, aliases)

	case "/admin":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			m.openAdminPickerModal(ctx)
			return nil
		}
		fields := strings.Fields(arg)
		if len(fields) > 2 {
			m.setNotice(kit.ToneWarning, "Usage: /admin @alias [on|off]", ctx)
			return nil
		}
		alias := strings.TrimPrefix(fields[0], "@")
		grant := true
		if len(fields) == 2 {
			switch strings.ToLower(strings.TrimSpace(fields[1])) {
			case "on", "true", "1", "yes", "enable", "enabled":
				grant = true
			case "off", "false", "0", "no", "disable", "disabled":
				grant = false
			default:
				m.setNotice(kit.ToneWarning, "Usage: /admin @alias [on|off]", ctx)
				return nil
			}
		}
		return m.updateMemberCmd(appport.GroupUpdateMemberRequest{
			Group:  m.activeGroupID,
			Member: alias,
			Admin:  &grant,
		})

	case "/remove", "/kick":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			m.openRemovePickerModal()
			return nil
		}
		alias := strings.TrimPrefix(strings.Fields(arg)[0], "@")
		if mem, ok := m.memberByAlias(alias); ok {
			m.confirmRemoveMember(mem)
			return nil
		}
		return m.removeMemberCmd(m.activeGroupID, alias, false)

	case "/compact":
		if m.activeGroupID == "" {
			return nil
		}
		alias := strings.TrimPrefix(strings.TrimSpace(arg), "@")
		return m.compactMembersCmd(m.activeGroupID, alias)

	// --- Group & History ---
	case "/round":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			return m.openRoundsPickerModalCmd()
		}
		if strings.EqualFold(arg, "all") || strings.EqualFold(arg, "clear") {
			m.focusedRoundRef = ""
			m.focusedRound = nil
			m.rebuildFiltered()
			m.setNotice(kit.ToneInfo, "Showing all rounds", ctx)
			return nil
		}
		m.focusedRoundRef = arg
		return m.loadRoundCmd(m.activeGroupID, arg)

	case "/filter":
		return m.applyFilterArg(arg, ctx)

	case "/search":
		return m.openSearchModalCmd(arg)

	case "/switch":
		m.openSwitchGroupPicker()
		return nil

	case "/new":
		if arg == "" {
			m.openCreateGroupModal("")
			return nil
		}
		name, preset, topic := parseNewGroupSlashArgs(arg)
		if name == "" {
			m.openCreateGroupModal(preset)
			return nil
		}
		return m.createGroupCmd(appport.GroupCreateRequest{
			Name:        name,
			Preset:      preset,
			Topic:       topic,
			WorkspaceID: m.workspaceID,
		})

	case "/topic":
		if m.activeGroupID == "" {
			return nil
		}
		if arg == "" {
			m.openEditTopicModal()
			return nil
		}
		return m.updateTopicCmd(m.activeGroupID, arg)

	case "/policy":
		m.openPolicyModal(ctx)
		return nil

	case "/export":
		if m.activeGroupID == "" {
			return nil
		}
		return m.exportMarkdownCmd(m.activeGroupID, arg)

	case "/presets":
		return m.openPresetsModalCmd()

	case "/help":
		m.openHelpModal()
		return nil

	case "/archive":
		if m.activeGroupID == "" {
			return nil
		}
		low := strings.ToLower(strings.TrimSpace(arg))
		if low == "show" || low == "list" {
			m.includeArchived = true
			m.reopenSwitcherPending = true
			m.openSwitchGroupPicker()
			return m.loadGroupsCmd()
		}
		if low == "unarchive" || m.activeGroup.Archived {
			return m.archiveGroupCmd(m.activeGroupID, false)
		}
		m.activeModal = modalConfirmArchive
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":archive",
			"Archive Group",
			fmt.Sprintf("Archive #%s? (Use /archived or /unarchive to restore later)", m.activeGroup.Name),
			kit.ConfirmOption{ID: "archive", Key: "y", Label: "Archive", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return nil

	case "/unarchive":
		target := strings.TrimPrefix(strings.TrimSpace(arg), "#")
		if target == "" {
			target = m.activeGroupID
		}
		if target == "" {
			m.setNotice(kit.ToneWarning, "Usage: /unarchive <name-or-id>", ctx)
			return nil
		}
		return m.archiveGroupCmd(target, false)

	case "/archived":
		m.includeArchived = !m.includeArchived
		if m.includeArchived {
			m.setNotice(kit.ToneInfo, "Showing archived groups", ctx)
		} else {
			m.setNotice(kit.ToneInfo, "Hiding archived groups", ctx)
		}
		return m.loadGroupsCmd()

	case "/clear":
		if m.activeGroupID == "" {
			return nil
		}
		m.activeModal = modalConfirmClear
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":clear",
			"Clear Group History",
			fmt.Sprintf("Clear all messages in #%s?", m.activeGroup.Name),
			kit.ConfirmOption{ID: "clear", Key: "y", Label: "Clear", Tone: kit.ToneError, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return nil

	case "/delete":
		if m.activeGroupID == "" {
			return nil
		}
		m.activeModal = modalConfirmDelete
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":delete",
			"Delete Group",
			fmt.Sprintf("Permanently delete group #%s?", m.activeGroup.Name),
			kit.ConfirmOption{ID: "delete", Key: "y", Label: "Delete", Tone: kit.ToneError, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return nil

	default:
		m.setNotice(kit.ToneWarning, "Unknown group command: "+cmdName+" (try /help)", ctx)
		return nil
	}
}

func (m *Model) applyFilterArg(arg string, ctx pane.Context) runtime.Cmd {
	low := strings.ToLower(strings.TrimSpace(arg))
	switch low {
	case "":
		m.filterSender = ""
		m.scope = (m.scope + 1) % 3
		m.rebuildFiltered()
		m.setNotice(kit.ToneInfo, "Timeline filter: "+m.scope.label(), ctx)
	case "all", "clear", "reset":
		m.filterSender = ""
		m.scope = scopeAll
		m.rebuildFiltered()
		m.setNotice(kit.ToneInfo, "Timeline filter: All", ctx)
	case "key", "decision", "decisions", "summary":
		m.filterSender = ""
		m.scope = scopeKey
		m.rebuildFiltered()
		m.setNotice(kit.ToneInfo, "Timeline filter: Key", ctx)
	case "task", "tasks", "council", "goal":
		m.filterSender = ""
		m.scope = scopeTasks
		m.rebuildFiltered()
		m.setNotice(kit.ToneInfo, "Timeline filter: Tasks", ctx)
	default:
		m.scope = scopeAll
		m.filterSender = strings.TrimPrefix(arg, "@")
		m.rebuildFiltered()
		m.setNotice(kit.ToneInfo, "Filtered by @"+m.filterSender, ctx)
	}
	return nil
}

func (m *Model) parseTaskArgs(arg string) (agentID, spec string) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return "codex", ""
	}
	if strings.HasPrefix(fields[0], "@") {
		alias := strings.TrimPrefix(fields[0], "@")
		if mem, ok := m.memberByAlias(alias); ok && mem.AgentID != "" {
			agentID = mem.AgentID
		} else {
			agentID = alias
		}
		spec = strings.TrimSpace(strings.Join(fields[1:], " "))
		return agentID, spec
	}
	return "codex", strings.TrimSpace(arg)
}

func (m *Model) memberByAlias(alias string) (appport.GroupMemberSummary, bool) {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(alias), "@"))
	for _, mem := range m.members {
		if strings.EqualFold(mem.Alias, norm) || mem.ID == alias {
			return mem, true
		}
	}
	return appport.GroupMemberSummary{}, false
}

func (m *Model) findLatestFailedDispatch(alias, roundRef string) (appport.GroupDispatch, bool) {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(alias), "@"))
	var latest appport.GroupDispatch
	found := false
	check := func(d appport.GroupDispatch) {
		st := strings.ToLower(d.Status)
		if st != "failed" && st != "timeout" {
			return
		}
		if norm != "" && !strings.EqualFold(d.MemberAlias, norm) {
			return
		}
		if roundRef != "" && !strings.EqualFold(d.TriggerMsgCode, roundRef) && fmt.Sprintf("#%d", d.TriggerMsgSeq) != roundRef && fmt.Sprintf("%d", d.TriggerMsgSeq) != roundRef {
			return
		}
		if !found || d.CreatedAt.After(latest.CreatedAt) {
			latest = d
			found = true
		}
	}
	for _, list := range m.historyDisp {
		for _, d := range list {
			check(d)
		}
	}
	for _, d := range m.dispatches {
		check(d)
	}
	return latest, found
}
