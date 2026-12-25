package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/core"
	"dodo/internal/group"
)

func (c *groupController) submitGroupInput(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
	a := c.a
	rawInput := string(v.input)
	savedChunks := clonePastedChunks(v.pastedChunks)
	savedUndo := v.undoStack
	savedRedo := v.redoStack
	savedNextPaste := v.nextPasteID
	raw := strings.TrimSpace(v.expandPastedTokens(rawInput))
	if raw == "" {
		return
	}
	recordHistory := func() {
		if len(v.history) == 0 || v.history[len(v.history)-1] != raw {
			v.history = append(v.history, raw)
		}
		if a.composerCtrl.history != nil {
			wsRoot := workspaceRootOf(a, ws)
			a.composerCtrl.history.append(wsRoot, raw, a.loopRunning.Load())
		}
	}
	v.resetAfterSubmit()
	v.acMode = ""
	v.acItems = nil
	v.acRect = core.Rect{}
	v.scrollLines = 0

	body, replyTo := raw, v.roundRef
	discuss, anyMode := false, false
	if strings.HasPrefix(raw, "/") {
		first := strings.Fields(raw)[0]
		cmd := strings.ToLower(first)
		arg := strings.TrimSpace(raw[len(first):])
		if cmd != "/discuss" && cmd != "/any" {
			recordHistory()
			c.handleGroupSlashCmd(p, v, cmd, arg)
			return
		}
		if cmd == "/discuss" {
			body, replyTo, discuss = arg, "", true
		} else {
			body, anyMode = arg, true
		}
	}

	restoreDraft := func() {
		v.input = []rune(rawInput)
		v.cursor = len(v.input)
		v.pastedChunks = savedChunks
		v.undoStack = savedUndo
		v.redoStack = savedRedo
		v.nextPasteID = savedNextPaste
	}
	gp, err := requireGroupMessagingPort(a.groupMessagingPort())
	if err != nil {
		restoreDraft()
		a.Toast("Group error: " + err.Error())
		return
	}
	res, err := gp.PostMessage(group.PostInput{
		GroupRef:    v.groupID,
		SenderType:  group.SenderHuman,
		SenderAlias: a.cfg.EffectiveUserName(),
		Body:        body,
		Discuss:     discuss,
		Any:         anyMode,
		ReplyToRef:  replyTo,
	})
	if err != nil {
		restoreDraft()
		a.Toast("Send failed: " + err.Error())
		return
	}
	recordHistory()
	if discuss {
		v.roundRef = res.Message.Code
	} else if replyTo != "" {
		// The message menu selects a parent for one reply only.
		if v.round != nil && v.round.Root == res.Message.RoundSeq && len(v.round.Messages) > 0 {
			v.roundRef = v.round.Messages[0].Code
		} else if query := a.groupQueryPort(); query != nil {
			if r, rerr := query.Round(v.groupID, res.Message.Code); rerr == nil && len(r.Messages) > 0 {
				v.roundRef = r.Messages[0].Code
			}
		}
	}
	v.forceAnchor = false
	if len(res.UnknownMentions) > 0 {
		a.Toast("Unknown @mention: @" + strings.Join(res.UnknownMentions, ", @"))
	} else if len(res.Dispatches) > 0 {
		a.Toast(fmt.Sprintf("Dispatched to %d member(s)", len(res.Dispatches)))
	}
}

func (c *groupController) handleGroupSlashCmd(p *core.Pane, v *groupPaneView, cmd, arg string) {
	a := c.a
	switch cmd {
	case "/round":
		query := a.groupQueryPort()
		if query == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			a.modalCtrl.openGroupRoundPickerModal(v)
			return
		}
		if trimmed == "all" {
			v.roundRef = ""
			v.scrollLines = 0
			return
		}
		r, err := query.Round(v.groupID, trimmed)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		v.roundRef = r.Messages[0].Code
		v.scrollLines = 0
		a.Toast(r.Status() + " · /round all to return")
	case "/filter":
		switch strings.ToLower(strings.TrimSpace(arg)) {
		case "":
			v.timelineFilter = v.timelineFilter.next()
		case "all":
			v.timelineFilter = groupFilterAll
		case "key", "decisions", "decision", "summary":
			v.timelineFilter = groupFilterKey
		case "tasks", "task", "council":
			v.timelineFilter = groupFilterTasks
		default:
			a.Toast("Usage: /filter [all|key|tasks]")
			return
		}
		v.scrollLines = 0
		a.Toast("Filter: " + v.timelineFilter.label())
	case "/search":
		c.openGroupSearchModal(v, arg)
	case "/retry", "/summarize":
		dispatch := a.groupDispatchPort()
		if dispatch == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			if cmd == "/retry" {
				a.modalCtrl.openGroupRetryPickerModal(v)
			} else {
				a.modalCtrl.openGroupSummarizePickerModal(v)
			}
			return
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 1 || len(fields) > 2 {
			a.Toast("Usage: " + cmd + " @alias [seq|code]")
			return
		}
		ref := v.roundRef
		if len(fields) == 2 {
			ref = fields[1]
		}
		if cmd == "/retry" {
			a.modalCtrl.confirmGroupRetry(a.groupQueryPort(), v.groupID, ref, fields[0])
			return
		}
		if _, err := dispatch.Summarize(v.groupID, ref, fields[0]); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Requested summary from @" + group.NormalizeAlias(fields[0]))
	case "/critique":
		dispatch := a.groupDispatchPort()
		if dispatch == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		targets, ref, anonymous, err := parseCritiqueSlashArgs(arg, v.roundRef)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := dispatch.Critique(v.groupID, ref, targets, anonymous)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		mode := "anonymous"
		if !anonymous {
			mode = "attributed"
		}
		a.Toast(fmt.Sprintf("Requested %s critique (%d member(s))", mode, len(res.Dispatches)))
	case "/goal":
		messages := a.groupMessagingPort()
		if messages == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openGroupGoalModal(v)
			return
		}
		coord, maxWaves, objective, err := parseGroupGoalSlashArgs(arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := messages.StartGroupGoal(group.GroupGoalInput{
			GroupRef:    v.groupID,
			SenderAlias: a.cfg.EffectiveUserName(),
			Coordinator: coord,
			Objective:   objective,
			MaxWaves:    maxWaves,
		})
		if err != nil {
			a.Toast(err.Error())
			return
		}
		v.roundRef = res.Message.Code
		a.Toast(fmt.Sprintf("Started goal #%d · @%s (max %d waves)", res.Goal.RoundSeq, res.Goal.CoordinatorAlias, res.Goal.MaxWaves))
	case "/council":
		messages := a.groupMessagingPort()
		if messages == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openGroupCouncilModal(v)
			return
		}
		req, err := parseCouncilSlashArgs(v.groupID, arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := messages.StartCouncil(context.Background(), req)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast(fmt.Sprintf("Started council #%d (%d reviewer(s), chair @%s)", res.Message.RoundSeq, len(req.Reviewers), req.Chair))
	case "/decision":
		messages := a.groupMessagingPort()
		query := a.groupQueryPort()
		if messages == nil || query == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openGroupDecisionsModal(v)
			return
		}
		supersedeRefs, body, err := parseDecisionSlashArgs(arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		if len(supersedeRefs) > 0 {
			if _, err := messages.ValidateDecisionRefs(v.groupID, supersedeRefs); err != nil {
				a.Toast(err.Error())
				return
			}
		}
		replyTo := ""
		if r, err := query.Round(v.groupID, v.roundRef); err == nil {
			replyTo = r.Messages[0].Code
		} else if strings.TrimSpace(v.roundRef) != "" || !errors.Is(err, group.ErrMessageNotFound) {
			a.Toast(err.Error())
			return
		}
		res, err := messages.PostMessage(group.PostInput{
			GroupRef:    v.groupID,
			ReplyToRef:  replyTo,
			Body:        body,
			SenderType:  group.SenderHuman,
			SenderAlias: a.cfg.EffectiveUserName(),
			Intent:      "decision",
		})
		if err != nil {
			a.Toast(err.Error())
			return
		}
		if len(supersedeRefs) > 0 {
			supCodes, serr := messages.RecordDecisionSupersedes(v.groupID, res.Message.Code, supersedeRefs)
			if serr != nil {
				a.Toast(serr.Error())
				return
			}
			if len(supCodes) > 0 {
				a.Toast(fmt.Sprintf("Recorded decision #%d (supersedes %s)", res.Message.GroupSeq, strings.Join(supCodes, ", ")))
			}
		}
	case "/decisions":
		a.modalCtrl.openGroupDecisionsModal(v)
	case "/task":
		query := a.groupQueryPort()
		if query == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openTasks()
			return
		}
		a.modalCtrl.confirmGroupTask(query, v.groupID, v.roundRef, arg)
	case "/tasks":
		a.modalCtrl.openTasks()
	case "/add":
		a.modalCtrl.openGroupAddMemberModal(v.groupID)
	case "/wake", "/reopen":
		c.wakeGroupMembers(v.groupID, strings.Fields(arg))
	case "/hide":
		c.hideGroupMembers(v.groupID, strings.Fields(arg))
	case "/admin":
		members := a.groupMemberPort()
		if members == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.modalCtrl.openGroupAdminPickerModal(v)
			return
		}
		if len(fields) > 2 {
			a.Toast("Usage: /admin @alias [on|off]")
			return
		}
		grant := true
		if len(fields) == 2 {
			switch strings.ToLower(strings.TrimSpace(fields[1])) {
			case "on", "true", "1", "yes", "enable", "enabled":
				grant = true
			case "off", "false", "0", "no", "disable", "disabled":
				grant = false
			default:
				a.Toast("Usage: /admin @alias [on|off]")
				return
			}
		}
		updated, uerr := members.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
			Group:  v.groupID,
			Member: fields[0],
			Admin:  &grant,
		})
		if uerr != nil {
			a.Toast(uerr.Error())
			return
		}
		a.groupList = sidebarGroupList{}
		if grant {
			a.Toast(fmt.Sprintf("Granted admin to @%s (can dispatch tasks & @all)", updated.Alias))
		} else {
			a.Toast(fmt.Sprintf("Revoked admin from @%s", updated.Alias))
		}
	case "/remove", "/kick":
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openGroupRemovePickerModal(v)
			return
		}
		a.modalCtrl.confirmRemoveGroupMember(v.groupID, arg)
	case "/members":
		c.openGroupManage(v)
	case "/new":
		messages := a.groupMessagingPort()
		if messages == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.modalCtrl.openGroupCreateModal(a.paneDesc(p).ID)
			return
		}
		name := fields[0]
		presetID := ""
		var topicParts []string
		for i := 1; i < len(fields); i++ {
			f := fields[i]
			if f == "--preset" && i+1 < len(fields) {
				i++
				presetID = fields[i]
				continue
			}
			if strings.HasPrefix(f, "--preset=") {
				presetID = strings.TrimPrefix(f, "--preset=")
				continue
			}
			topicParts = append(topicParts, f)
		}
		topic := strings.Join(topicParts, " ")
		if presetID != "" {
			post := a.modalCtrl.groupModalPost()
			a.Toast("Creating group from preset " + presetID + "…")
			a.spawnBG(func(ctx context.Context) {
				res, err := messages.CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, nil)
				post(func() {
					if err != nil {
						a.Toast("Create failed: " + err.Error())
						return
					}
					a.groupList = sidebarGroupList{}
					c.openGroupPaneWithID(res.Group.ID)
					if len(res.Skipped) > 0 {
						a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
					} else {
						a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
					}
				})
			})
			return
		}
		g, err := messages.CreateGroup(name, topic, 0, group.DefaultPolicy())
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.groupList = sidebarGroupList{}
		c.openGroupPaneWithID(g.ID)
		a.Toast("Created #" + g.Name)
	case "/presets":
		a.modalCtrl.openGroupPresetsModal(a.paneDesc(p).ID)
	case "/archive":
		query := a.groupQueryPort()
		if query == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		sub := strings.ToLower(strings.TrimSpace(arg))
		g, gerr := query.GetGroup(v.groupID)
		if gerr != nil {
			a.Toast(gerr.Error())
			return
		}
		if sub == "list" || sub == "show" {
			if !c.showArchived {
				a.modalCtrl.toggleShowArchivedGroups()
			}
			a.modalCtrl.openGroupSwitcherModal(a.paneDesc(p).ID)
			return
		}
		if sub == "unarchive" || g.Archived {
			a.modalCtrl.unarchiveGroup(g.ID)
			return
		}
		a.modalCtrl.confirmArchiveGroup(g.ID, g.Name)
	case "/unarchive":
		a.modalCtrl.unarchiveGroup(v.groupID)
	case "/switch":
		a.modalCtrl.openGroupSwitcherModal(a.paneDesc(p).ID)
	case "/topic":
		messages := a.groupMessagingPort()
		if messages == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		if strings.TrimSpace(arg) == "" {
			a.modalCtrl.openGroupTopicModal(v.groupID, "")
			return
		}
		if _, err := messages.UpdateGroupTopic(v.groupID, arg); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Topic updated")
	case "/continue", "/resume":
		hops := group.DefaultMaxHops
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n > 0 {
			hops = n
		}
		c.groupContinue(v.groupID, v.roundRef, hops)
	case "/stop", "/cancel":
		c.groupStop(v.groupID, v.roundRef, arg)
	case "/compact":
		members := a.groupMemberPort()
		if members == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		id := v.groupID
		alias := strings.TrimSpace(arg)
		post := a.modalCtrl.groupModalPost()
		a.Toast("Compacting group member session(s)…")
		a.spawnBG(func(ctx context.Context) {
			n, err := members.CompactGroupMembers(ctx, id, alias)
			post(func() {
				if err != nil {
					a.Toast("Compact failed: " + err.Error())
					return
				}
				if n == 0 {
					a.Toast("No eligible spawned member sessions ready to compact")
					return
				}
				a.Toast(fmt.Sprintf("Compacted %d member session(s)", n))
			})
		})
	case "/policy":
		a.modalCtrl.openGroupPolicyModal(v.groupID)
	case "/export":
		query := a.groupQueryPort()
		if query == nil {
			a.Toast(errGroupUnavailable.Error())
			return
		}
		md, err := query.ExportMarkdown(v.groupID)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		out := strings.TrimSpace(arg)
		if out == "" {
			out = "group-export.md"
		}
		if !filepath.IsAbs(out) {
			if wsRoot := a.activeWorkspaceRoot(); wsRoot != "" {
				out = filepath.Join(wsRoot, out)
			}
		}
		save := func() {
			if err := os.WriteFile(out, []byte(md), 0600); err != nil {
				a.Toast(err.Error())
				return
			}
			a.Toast("Exported to " + out)
		}
		if _, err := os.Lstat(out); err == nil {
			a.modalCtrl.openConfirmModal("Replace existing export?", out, "Replace", save)
		} else {
			save()
		}
	case "/clear":
		c.confirmClearGroup(v.groupID)
	case "/help":
		a.modalCtrl.openGroupHelpModal(p, v)
	default:
		a.Toast("Unknown group command: " + cmd)
	}
}

func (c *groupController) groupContinue(groupID, roundRef string, hops int) {
	a := c.a
	gp := a.groupDispatchPort()
	if gp == nil {
		return
	}
	res, err := gp.ContinueRound(groupID, roundRef, hops)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Resumed (%d dispatch(es))", len(res.Dispatches)))
}

func (c *groupController) groupStop(groupID, roundRef, alias string) {
	a := c.a
	if a.groupDispatchPort() == nil {
		a.Toast(errGroupUnavailable.Error())
		return
	}
	cancelled, err := a.groupDispatchPort().StopRoundDispatches(groupID, roundRef, alias)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Stopped %d dispatch(es)", len(cancelled)))
}

func (c *groupController) openGroupManage(v *groupPaneView) {
	a := c.a
	if v == nil {
		return
	}
	paneW := v.innerRect.W
	if paneW <= 0 {
		paneW = a.canvasRect.W
	}
	if groupRailCanOpen(paneW) {
		v.railOpen = true
		v.railManual = true
		v.railTab = groupRailTabManage
		v.railSelected = 0
		v.railScroll = 0
		v.railFilterFocus = true
		a.focus = FocusGroupInput
		a.termUI.syncTerminalFocus()
		return
	}
	c.openGroupMembers(v.groupID)
}
