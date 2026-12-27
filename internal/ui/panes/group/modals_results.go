package group

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) finishContextMenuAction(act kit.MenuAction, ctx pane.Context) runtime.Cmd {
	if act.Canceled {
		m.activeModal = modalNone
		return nil
	}
	if !act.Confirmed {
		return nil
	}
	m.activeModal = modalNone
	item := act.Item
	if mem, ok := item.Data.(appport.GroupMemberSummary); ok {
		switch item.ID {
		case "mem:open":
			return m.openOrReopenMember(mem, ctx)
		case "mem:reopen":
			f := false
			return m.reopenMemberCmd(m.activeGroupID, mem.Alias, &f)
		case "mem:reopen_bg":
			t := true
			return m.reopenMemberCmd(m.activeGroupID, mem.Alias, &t)
		case "mem:hide":
			return m.hideMembersCmd(m.activeGroupID, []string{mem.Alias})
		case "mem:restart":
			return m.updateMemberCmd(appport.GroupUpdateMemberRequest{Group: m.activeGroupID, Member: mem.Alias, Restart: true})
		case "mem:mention":
			m.focus = focusComposer
			m.composer.Focused = true
			m.composer.Insert("@" + mem.Alias + " ")
			return nil
		case "mem:admin":
			next := !mem.Admin
			return m.updateMemberCmd(appport.GroupUpdateMemberRequest{Group: m.activeGroupID, Member: mem.Alias, Admin: &next})
		case "mem:edit":
			return m.openEditMemberForm(mem)
		case "mem:remove":
			m.confirmRemoveMember(mem)
			return nil
		}
	}
	if msg, ok := item.Data.(appport.GroupMessageSummary); ok {
		switch item.ID {
		case "msg:focus_round":
			ref := fmt.Sprintf("#%d", msg.RoundSeq)
			m.focusedRoundRef = ref
			return m.loadRoundCmd(m.activeGroupID, ref)
		case "msg:reply":
			m.startReplyToMessage(msg)
			return nil
		case "msg:jump_sender":
			return m.openSelectedMessageTarget(msg, ctx)
		case "msg:copy":
			if ctx.CopyText != nil {
				ctx.CopyText(msg.Body)
				m.setNotice(kit.ToneSuccess, "Copied message", ctx)
			}
			return nil
		}
	}
	switch item.ID {
	case "mode:parallel", "mode:sequential", "mode:independent":
		if m.activeGroupID != "" {
			modeVal := strings.TrimPrefix(item.ID, "mode:")
			return m.updatePolicyCmd(m.activeGroupID, appport.GroupPolicyPatch{DispatchMode: &modeVal})
		}
	case "mode:policy":
		m.openPolicyModal(ctx)
		return nil
	case "grp_act:add":
		return m.openAddMemberPickerCmd(ctx)
	case "grp_act:search":
		return m.openSearchModalCmd("")
	case "grp_act:rounds":
		return m.openRoundsPickerModalCmd()
	case "grp_act:decisions":
		return m.openDecisionsModalCmd()
	case "grp_act:goal":
		m.openGoalModal(ctx)
		return nil
	case "grp_act:council":
		m.openCouncilModal(ctx)
		return nil
	case "grp_act:task":
		m.openTaskModal("dodo", "")
		return nil
	case "grp_act:topic":
		m.openEditTopicModal()
		return nil
	case "grp_act:policy":
		m.openPolicyModal(ctx)
		return nil
	case "grp_act:wake":
		if m.activeGroupID != "" {
			return m.wakeMembersCmd(m.activeGroupID, nil, nil)
		}
	case "grp_act:hide":
		if m.activeGroupID != "" {
			return m.hideMembersCmd(m.activeGroupID, nil)
		}
	case "grp_act:export":
		if m.activeGroupID != "" {
			return m.exportMarkdownCmd(m.activeGroupID, "")
		}
	case "grp_act:compact":
		if m.activeGroupID != "" {
			return m.compactMembersCmd(m.activeGroupID, "")
		}
	case "grp_act:help":
		m.openHelpModal()
		return nil
	case "grp_act:clear":
		return m.executeSlashCommand("/clear", ctx)
	case "grp_act:archive":
		return m.executeSlashCommand("/archive", ctx)
	case "grp_act:unarchive":
		return m.executeSlashCommand("/unarchive", ctx)
	case "grp_act:delete":
		return m.executeSlashCommand("/delete", ctx)
	}
	return nil
}

func (m *Model) finishPickerAction(act kit.PickerAction, ctx pane.Context) runtime.Cmd {
	if act.Canceled {
		m.activeModal = modalNone
		m.picker = nil
		return nil
	}
	if !act.Confirmed {
		return nil
	}
	mode := m.activeModal
	m.activeModal = modalNone
	m.picker = nil
	switch mode {
	case modalSwitchGroup:
		if act.Item.ID == "__new__" {
			m.openCreateGroupModal("")
			return nil
		}
		if act.Item.ID == "__presets__" {
			return m.openPresetsModalCmd()
		}
		if act.Item.ID == "__toggle_archived__" {
			m.includeArchived = !m.includeArchived
			m.reopenSwitcherPending = true
			m.openSwitchGroupPicker()
			return m.loadGroupsCmd()
		}
		if grp, ok := act.Item.Data.(appport.GroupSummary); ok && grp.ID != "" {
			return m.switchActiveGroup(grp.ID, ctx)
		}
		if id, ok := act.Item.Data.(string); ok && id != "" {
			return m.switchActiveGroup(id, ctx)
		}
	case modalAddMember:
		if cand, ok := act.Item.Data.(appport.GroupCandidate); ok && m.activeGroupID != "" {
			if cand.Unavailable != "" {
				m.setNotice(kit.ToneWarning, cand.Unavailable, ctx)
				return nil
			}
			return m.openAddMemberConfigForm(cand)
		}
	case modalManageMembers:
		if act.Item.ID == "__add__" {
			return m.openAddMemberPickerCmd(ctx)
		}
		if mem, ok := act.Item.Data.(appport.GroupMemberSummary); ok {
			m.openMemberContextMenu(mem, max(2, m.lastWidth/3), max(4, m.lastHeight/4))
			return nil
		}
	case modalHistory:
		if raw, ok := act.Item.Data.(string); ok && raw != "" {
			m.focus = focusComposer
			m.composer.Focused = true
			m.composer.SetValue(raw)
			return m.syncTriggersCmd()
		}
	case modalSearch:
		if msg, ok := act.Item.Data.(appport.GroupMessageSummary); ok {
			m.anchorCode = msg.Code
			if msg.RoundSeq > 0 {
				ref := fmt.Sprintf("#%d", msg.RoundSeq)
				m.focusedRoundRef = ref
				return m.loadRoundCmd(m.activeGroupID, ref)
			}
			m.rebuildFiltered()
		}
	case modalRounds:
		if act.Item.ID == "__all__" {
			m.focusedRoundRef = ""
			m.focusedRound = nil
			m.rebuildFiltered()
			return nil
		}
		if code, ok := act.Item.Data.(string); ok && code != "" {
			m.focusedRoundRef = code
			return m.loadRoundCmd(m.activeGroupID, code)
		}
	case modalDecisions:
		if act.Item.ID == "__record__" {
			m.openRecordDecisionModal("")
			return nil
		}
		if act.Item.ID == "__toggle_sup__" {
			m.includeSup = !m.includeSup
			return m.openDecisionsModalCmd()
		}
		if msg, ok := act.Item.Data.(appport.GroupMessageSummary); ok && msg.RoundSeq > 0 {
			m.anchorCode = msg.Code
			ref := fmt.Sprintf("#%d", msg.RoundSeq)
			m.focusedRoundRef = ref
			return m.loadRoundCmd(m.activeGroupID, ref)
		}
	case modalPresets:
		if pr, ok := act.Item.Data.(appport.GroupPresetInfo); ok {
			m.openCreateGroupModal(pr.ID)
		}
	case modalSummarize:
		if alias, ok := act.Item.Data.(string); ok && alias != "" {
			return m.summarizeRoundCmd(m.activeGroupID, m.focusedRoundRef, alias)
		}
	case modalRetryPicker:
		if cand, ok := act.Item.Data.(retryCandidate); ok {
			m.confirmRetryDispatch(cand.disp, cand.msg)
		} else if disp, ok := act.Item.Data.(appport.GroupDispatch); ok {
			m.confirmRetryDispatch(disp, m.messageByCode(disp.TriggerMsgCode))
		}
	case modalRemovePicker:
		if mem, ok := act.Item.Data.(appport.GroupMemberSummary); ok {
			m.confirmRemoveMember(mem)
		}
	case modalAdminPicker:
		if mem, ok := act.Item.Data.(appport.GroupMemberSummary); ok {
			next := !mem.Admin
			return m.updateMemberCmd(appport.GroupUpdateMemberRequest{Group: m.activeGroupID, Member: mem.Alias, Admin: &next})
		}
	case modalPausedRounds:
		if ref, ok := act.Item.Data.(string); ok && ref != "" {
			// Focus paused round for review before resuming (matching legacy drawGroupPause).
			m.focusedRoundRef = ref
			return m.loadRoundCmd(m.activeGroupID, ref)
		}
	case modalHelp:
		if sc, ok := act.Item.Data.(groupSlashSpec); ok {
			switch sc.cmd {
			case "/add", "/members", "/wake", "/hide", "/reopen", "/policy", "/switch", "/new", "/round", "/filter", "/search",
				"/council", "/topic", "/decision", "/decisions", "/task", "/tasks", "/goal",
				"/summarize", "/remove", "/admin", "/retry", "/presets", "/archive", "/archived", "/clear", "/delete":
				return m.executeSlashCommand(sc.cmd, ctx)
			}
			m.focus = focusComposer
			m.composer.Focused = true
			m.composer.SetValue(sc.cmd + " ")
		}
	}
	return nil
}

func (m *Model) finishFormResult(res kit.FormResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.activeModal = modalNone
		m.formModal = nil
		return nil
	}
	if m.activeModal == modalPasteEdit && res.ActionID != "" {
		id := m.pasteEditID
		m.activeModal = modalNone
		m.formModal = nil
		switch res.ActionID {
		case "expand":
			m.composer.ExpandPasteInline(id)
			m.setNotice(kit.ToneInfo, "Expanded paste inline", ctx)
		case "remove":
			m.composer.RemovePaste(id)
			m.setNotice(kit.ToneInfo, "Removed paste pill", ctx)
		}
		return m.syncTriggersCmd()
	}
	if !res.Submitted {
		return nil
	}
	mode := m.activeModal
	m.activeModal = modalNone
	m.formModal = nil
	switch mode {
	case modalPasteEdit:
		m.composer.UpdatePasteText(m.pasteEditID, res.Values["text"])
		return m.syncTriggersCmd()
	case modalCreateGroup:
		name := strings.TrimSpace(res.Values["name"])
		if name == "" {
			return nil
		}
		preset := strings.TrimSpace(res.Values["preset"])
		if preset == "(none)" {
			preset = ""
		}
		patch := &appport.GroupPolicyPatch{}
		if rawH := strings.TrimSpace(res.Values["hops"]); rawH != "" {
			if n, err := strconv.Atoi(rawH); err == nil && n >= 0 {
				patch.MaxAgentHops = &n
			}
		}
		if dm := strings.TrimSpace(res.Values["mode"]); dm != "" {
			patch.DispatchMode = &dm
		}
		return m.createGroupCmd(appport.GroupCreateRequest{
			Name:        name,
			Preset:      preset,
			Topic:       strings.TrimSpace(res.Values["topic"]),
			WorkspaceID: m.workspaceID,
			PolicyPatch: patch,
		})
	case modalEditTopic:
		if m.activeGroupID != "" {
			return m.updateTopicCmd(m.activeGroupID, strings.TrimSpace(res.Values["topic"]))
		}
	case modalAddMemberConfig:
		if m.pendingAddCand != nil && m.activeGroupID != "" {
			cand := *m.pendingAddCand
			m.pendingAddCand = nil
			req := appport.GroupAddMemberRequest{
				Group:           m.activeGroupID,
				AgentID:         cand.AgentID,
				Pane:            cand.PaneUID,
				Alias:           strings.TrimSpace(res.Values["alias"]),
				Role:            strings.TrimSpace(res.Values["role"]),
				Admin:           res.Bools["admin"],
				SkipHistory:     !res.Bools["history"],
				AutoSuffixAlias: true,
			}
			if cand.Kind != "running_pane" && cand.PaneUID == "" {
				req.WorktreeMode = res.Values["worktree"]
				if priv := strings.TrimSpace(res.Values["privilege"]); priv != "" {
					req.PrivilegeMode = priv
				}
				if eff := strings.TrimSpace(res.Values["effort"]); eff != "" && eff != "Default" {
					req.ReasoningEffort = eff
				}
				if mdl := strings.TrimSpace(res.Values["model"]); mdl != "" && mdl != "Default" {
					if cand.AgentID == "dodo" && strings.Contains(mdl, "/") {
						p, id, _ := strings.Cut(mdl, "/")
						req.ProviderOverride, req.ModelOverride = p, id
					} else {
						req.ModelOverride = mdl
					}
				}
				h := res.Bools["hidden"]
				req.ManagedHidden = &h
			}
			return m.addMemberCmd(req)
		}
	case modalEditMember:
		if m.pendingEditMember != nil && m.activeGroupID != "" {
			mem := *m.pendingEditMember
			m.pendingEditMember = nil
			adm := res.Bools["admin"]
			skip := !res.Bools["history"]
			req := appport.GroupUpdateMemberRequest{
				Group:       m.activeGroupID,
				Member:      mem.Alias,
				NewAlias:    strings.TrimSpace(res.Values["alias"]),
				Role:        strings.TrimSpace(res.Values["role"]),
				ClearRole:   strings.TrimSpace(res.Values["role"]) == "",
				Admin:       &adm,
				SkipHistory: &skip,
			}
			if mem.Source != "attached" {
				req.WorktreeMode = res.Values["worktree"]
				if priv, ok := res.Values["privilege"]; ok && priv != "" {
					req.PrivilegeMode = priv
				}
				if effVal, hasEff := res.Values["effort"]; hasEff {
					eff := strings.TrimSpace(effVal)
					if eff == "" || eff == "Default" {
						req.ClearEffort = true
					} else {
						req.ReasoningEffort = eff
					}
				}
				if mdlVal, hasMdl := res.Values["model"]; hasMdl {
					mdl := strings.TrimSpace(mdlVal)
					if mdl == "" || mdl == "Default" {
						req.ClearModel = true
					} else if mem.AgentID == "dodo" && strings.Contains(mdl, "/") {
						p, id, _ := strings.Cut(mdl, "/")
						req.ProviderOverride, req.ModelOverride = p, id
					} else {
						req.ModelOverride = mdl
					}
				}
				req.Restart = strings.Contains(res.Values["apply"], "Restart")
			}
			return m.updateMemberCmd(req)
		}
	case modalPolicy:
		if m.activeGroupID != "" {
			modeVal := res.Values["mode"]
			reqM := res.Bools["requireMention"]
			allowM := res.Bools["allowAgentMentions"]
			autoM := res.Bools["autoAgentMentions"]
			allowBC := res.Bools["allowAgentBroadcast"]
			allowPass := res.Bools["allowAgentPass"]
			reportBack := res.Bools["reportBackOnHandoff"]
			autoSum := res.Bools["autoSummary"]
			autoCmp := res.Bools["autoCompact"]
			patch := appport.GroupPolicyPatch{
				DispatchMode:        &modeVal,
				RequireMention:      &reqM,
				AllowAgentMentions:  &allowM,
				AutoAgentMentions:   &autoM,
				AllowAgentBroadcast: &allowBC,
				AllowAgentPass:      &allowPass,
				ReportBackOnHandoff: &reportBack,
				AutoRoundSummary:    &autoSum,
				AutoCompactMembers:  &autoCmp,
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["maxReportBackWaves"])); err == nil && n >= 0 {
				patch.MaxReportBackWaves = &n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["maxHops"])); err == nil && n >= 0 {
				patch.MaxAgentHops = &n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["maxParallel"])); err == nil && n > 0 {
				patch.MaxParallelAgents = &n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["maxDispatches"])); err == nil && n > 0 {
				patch.MaxDispatchesPerRound = &n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["roundTimeout"])); err == nil && n > 0 {
				patch.RoundTimeoutSec = &n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(res.Values["replyTimeout"])); err == nil && n > 0 {
				patch.ReplyTimeoutSec = &n
			}
			return m.updatePolicyCmd(m.activeGroupID, patch)
		}
	case modalGoal:
		maxW, _ := strconv.Atoi(strings.TrimSpace(res.Values["maxWaves"]))
		return m.startGoalCmd(appport.GroupGoalRequest{
			Group:       m.activeGroupID,
			Coordinator: strings.TrimSpace(res.Values["coordinator"]),
			Objective:   strings.TrimSpace(res.Values["objective"]),
			MaxWaves:    maxW,
		})
	case modalCouncil:
		rawRevs := strings.FieldsFunc(res.Values["reviewers"], func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
		var revs []string
		for _, r := range rawRevs {
			if a := strings.TrimPrefix(strings.TrimSpace(r), "@"); a != "" {
				revs = append(revs, a)
			}
		}
		anon := res.Bools["anonymous"]
		return m.startCouncilCmd(appport.GroupCouncilRequest{
			Group:     m.activeGroupID,
			Reviewers: revs,
			Chair:     strings.TrimSpace(res.Values["chair"]),
			Body:      strings.TrimSpace(res.Values["prompt"]),
			Anonymous: &anon,
		})
	case modalTask:
		return m.startTaskCmd(appport.GroupStartTaskRequest{
			Group:     m.activeGroupID,
			RoundRef:  m.focusedRoundRef,
			AgentID:   strings.TrimSpace(res.Values["agent"]),
			Title:     strings.TrimSpace(res.Values["title"]),
			Spec:      strings.TrimSpace(res.Values["spec"]),
			RequestID: newTaskRequestID(),
		})
	case modalRecordDecision:
		var refs []string
		for _, f := range strings.Fields(res.Values["supersede"]) {
			refs = append(refs, strings.TrimSpace(f))
		}
		return m.postDecisionCmd(appport.GroupDecisionRequest{
			Group:         m.activeGroupID,
			RoundRef:      m.focusedRoundRef,
			Body:          strings.TrimSpace(res.Values["body"]),
			SupersedeRefs: refs,
		})
	}
	_ = ctx
	return nil
}

func (m *Model) finishConfirmResult(res kit.ConfirmResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.activeModal = modalNone
		m.confirmModal = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	if m.activeModal == modalConfirmExportOverwrite {
		m.finishExportConfirm(res.OptionID, ctx)
		return nil
	}
	mode := m.activeModal
	m.activeModal = modalNone
	m.confirmModal = nil
	switch mode {
	case modalConfirmClear:
		if res.OptionID == "clear" && m.activeGroupID != "" {
			return m.clearGroupCmd(m.activeGroupID)
		}
	case modalConfirmArchive:
		if res.OptionID == "archive" && m.activeGroupID != "" {
			return m.archiveGroupCmd(m.activeGroupID, true)
		}
	case modalConfirmDelete:
		if res.OptionID == "delete" && m.activeGroupID != "" {
			return m.deleteGroupCmd(m.activeGroupID)
		}
	case modalConfirmRemoveMember:
		if m.pendingRemoveMember != nil && m.activeGroupID != "" {
			mem := *m.pendingRemoveMember
			m.pendingRemoveMember = nil
			if res.OptionID == "remove_keep" {
				return m.removeMemberCmd(m.activeGroupID, mem.Alias, false)
			}
			if res.OptionID == "remove_close" {
				return m.removeMemberCmd(m.activeGroupID, mem.Alias, true)
			}
		}
	case modalConfirmRetryDispatch:
		if m.pendingRetryDispatch != nil && m.activeGroupID != "" {
			disp := *m.pendingRetryDispatch
			m.pendingRetryDispatch = nil
			if res.OptionID == "retry" {
				return m.retryDispatchCmd(disp.ID)
			}
		}
	case modalConfirmTask:
		if m.pendingTask != nil && m.activeGroupID != "" {
			pt := m.pendingTask
			m.pendingTask = nil
			if res.OptionID == "start" || res.OptionID == "start_decisions" {
				spec := pt.spec
				if res.OptionID == "start_decisions" {
					spec = formatGroupTaskSpec(spec, pt.decisions)
				}
				titleSpec := pt.spec
				if rs := []rune(titleSpec); len(rs) > 60 {
					titleSpec = string(rs[:59]) + "…"
				}
				title := titleSpec
				if pt.roundRoot > 0 {
					title = fmt.Sprintf("Round #%d · %s", pt.roundRoot, titleSpec)
				}
				return m.startTaskCmd(appport.GroupStartTaskRequest{
					Group:     m.activeGroupID,
					ReplyTo:   pt.rootCode,
					RoundRef:  m.focusedRoundRef,
					AgentID:   pt.agentID,
					Title:     title,
					Spec:      spec,
					RequestID: newTaskRequestID(),
				})
			}
		}
	}
	return nil
}
