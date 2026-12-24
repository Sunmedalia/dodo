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

func (a *App) submitGroupInput(ws *core.Workspace, p *core.Pane, v *groupPaneView) {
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
		if a.compHistory != nil {
			wsRoot := ""
			if ws != nil {
				wsRoot = ws.Root
			}
			a.compHistory.append(wsRoot, raw, a.loopRunning.Load())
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
			a.handleGroupSlashCmd(p, v, cmd, arg)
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
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		restoreDraft()
		a.Toast("Group error: " + err.Error())
		return
	}
	res, err := eng.PostMessage(group.PostInput{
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
		} else if r, rerr := eng.Store().Round(v.groupID, res.Message.Code); rerr == nil && len(r.Messages) > 0 {
			v.roundRef = r.Messages[0].Code
		}
	}
	v.forceAnchor = false
	if len(res.UnknownMentions) > 0 {
		a.Toast("Unknown @mention: @" + strings.Join(res.UnknownMentions, ", @"))
	} else if len(res.Dispatches) > 0 {
		a.Toast(fmt.Sprintf("Dispatched to %d member(s)", len(res.Dispatches)))
	}
}

func (a *App) handleGroupSlashCmd(p *core.Pane, v *groupPaneView, cmd, arg string) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		a.Toast("Group error: " + err.Error())
		return
	}
	switch cmd {
	case "/round":
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			a.openGroupRoundPickerModal(v)
			return
		}
		if trimmed == "all" {
			v.roundRef = ""
			v.scrollLines = 0
			return
		}
		r, err := eng.Store().Round(v.groupID, trimmed)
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
		a.openGroupSearchModal(v, arg)
	case "/retry", "/summarize":
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			if cmd == "/retry" {
				a.openGroupRetryPickerModal(v)
			} else {
				a.openGroupSummarizePickerModal(v)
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
			a.confirmGroupRetry(eng, v.groupID, ref, fields[0])
			return
		}
		if _, err := eng.Summarize(v.groupID, ref, fields[0]); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Requested summary from @" + group.NormalizeAlias(fields[0]))
	case "/critique":
		targets, ref, anonymous, err := parseCritiqueSlashArgs(arg, v.roundRef)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := eng.Critique(v.groupID, ref, targets, anonymous)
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
		if strings.TrimSpace(arg) == "" {
			a.openGroupGoalModal(v)
			return
		}
		coord, maxWaves, objective, err := parseGroupGoalSlashArgs(arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := eng.StartGroupGoal(group.GroupGoalInput{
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
		if strings.TrimSpace(arg) == "" {
			a.openGroupCouncilModal(v)
			return
		}
		req, err := parseCouncilSlashArgs(v.groupID, arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		res, err := a.mgr.StartCouncil(context.Background(), req)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast(fmt.Sprintf("Started council #%d (%d reviewer(s), chair @%s)", res.Message.RoundSeq, len(req.Reviewers), req.Chair))
	case "/decision":
		if strings.TrimSpace(arg) == "" {
			a.openGroupDecisionsModal(v)
			return
		}
		supersedeRefs, body, err := parseDecisionSlashArgs(arg)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		if len(supersedeRefs) > 0 {
			if _, err := eng.Store().ValidateDecisionRefs(v.groupID, supersedeRefs); err != nil {
				a.Toast(err.Error())
				return
			}
		}
		replyTo := ""
		if r, err := eng.Store().Round(v.groupID, v.roundRef); err == nil {
			replyTo = r.Messages[0].Code
		} else if strings.TrimSpace(v.roundRef) != "" || !errors.Is(err, group.ErrMessageNotFound) {
			a.Toast(err.Error())
			return
		}
		res, err := eng.PostMessage(group.PostInput{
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
			supCodes, serr := eng.Store().RecordDecisionSupersedes(v.groupID, res.Message.Code, supersedeRefs)
			if serr != nil {
				a.Toast(serr.Error())
				return
			}
			if len(supCodes) > 0 {
				a.Toast(fmt.Sprintf("Recorded decision #%d (supersedes %s)", res.Message.GroupSeq, strings.Join(supCodes, ", ")))
			}
		}
	case "/decisions":
		a.openGroupDecisionsModal(v)
	case "/task":
		if strings.TrimSpace(arg) == "" {
			a.openTasks()
			return
		}
		a.confirmGroupTask(eng, v.groupID, v.roundRef, arg)
	case "/tasks":
		a.openTasks()
	case "/add":
		a.openGroupAddMemberModal(v.groupID)
	case "/wake", "/reopen":
		a.wakeGroupMembers(v.groupID, strings.Fields(arg))
	case "/hide":
		a.hideGroupMembers(v.groupID, strings.Fields(arg))
	case "/admin":
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.openGroupAdminPickerModal(v)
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
		updated, uerr := a.mgr.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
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
			a.openGroupRemovePickerModal(v)
			return
		}
		a.confirmRemoveGroupMember(v.groupID, arg)
	case "/members":
		a.openGroupManage(v)
	case "/new":
		fields := strings.Fields(arg)
		if len(fields) == 0 {
			a.openGroupCreateModal(p.ID)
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
			post := a.groupModalPost()
			a.Toast("Creating group from preset " + presetID + "…")
			a.spawnBG(func(ctx context.Context) {
				res, err := a.mgr.CreateGroupFromPreset(ctx, name, topic, presetID, 0, nil, nil)
				post(func() {
					if err != nil {
						a.Toast("Create failed: " + err.Error())
						return
					}
					a.groupList = sidebarGroupList{}
					a.openGroupPaneWithID(res.Group.ID)
					if len(res.Skipped) > 0 {
						a.Toast(fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped)))
					} else {
						a.Toast(fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added)))
					}
				})
			})
			return
		}
		g, err := eng.Store().CreateGroup(name, topic, 0, group.DefaultPolicy())
		if err != nil {
			a.Toast(err.Error())
			return
		}
		a.groupList = sidebarGroupList{}
		a.openGroupPaneWithID(g.ID)
		a.Toast("Created #" + g.Name)
	case "/presets":
		a.openGroupPresetsModal(p.ID)
	case "/archive":
		sub := strings.ToLower(strings.TrimSpace(arg))
		g, gerr := eng.Store().GetGroup(v.groupID)
		if gerr != nil {
			a.Toast(gerr.Error())
			return
		}
		if sub == "list" || sub == "show" {
			if !a.showArchivedGroups {
				a.toggleShowArchivedGroups()
			}
			a.openGroupSwitcherModal(p.ID)
			return
		}
		if sub == "unarchive" || g.Archived {
			a.unarchiveGroup(g.ID)
			return
		}
		a.confirmArchiveGroup(g.ID, g.Name)
	case "/unarchive":
		a.unarchiveGroup(v.groupID)
	case "/switch":
		a.openGroupSwitcherModal(p.ID)
	case "/topic":
		if strings.TrimSpace(arg) == "" {
			a.openGroupTopicModal(v.groupID, "")
			return
		}
		if _, err := eng.Store().UpdateGroupTopic(v.groupID, arg); err != nil {
			a.Toast(err.Error())
			return
		}
		a.Toast("Topic updated")
	case "/continue", "/resume":
		hops := group.DefaultMaxHops
		if n, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && n > 0 {
			hops = n
		}
		a.groupContinue(v.groupID, v.roundRef, hops)
	case "/stop", "/cancel":
		a.groupStop(v.groupID, v.roundRef, arg)
	case "/compact":
		id := v.groupID
		alias := strings.TrimSpace(arg)
		post := a.groupModalPost()
		a.Toast("Compacting group member session(s)…")
		a.spawnBG(func(ctx context.Context) {
			n, err := a.mgr.CompactGroupMembers(ctx, id, alias)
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
		a.openGroupPolicyModal(v.groupID)
	case "/export":
		md, err := eng.Store().ExportMarkdown(v.groupID)
		if err != nil {
			a.Toast(err.Error())
			return
		}
		out := strings.TrimSpace(arg)
		if out == "" {
			out = "group-export.md"
		}
		if !filepath.IsAbs(out) {
			if ws := a.currentWorkspace(); ws != nil && ws.Root != "" {
				out = filepath.Join(ws.Root, out)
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
			a.openConfirmModal("Replace existing export?", out, "Replace", save)
		} else {
			save()
		}
	case "/clear":
		a.confirmClearGroup(v.groupID)
	case "/help":
		a.openGroupHelpModal(p, v)
	default:
		a.Toast("Unknown group command: " + cmd)
	}
}

func (a *App) groupContinue(groupID, roundRef string, hops int) {
	eng, err := a.mgr.GroupEngine()
	if err != nil {
		return
	}
	res, err := eng.ContinueRound(groupID, roundRef, hops)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Resumed (%d dispatch(es))", len(res.Dispatches)))
}

func (a *App) groupStop(groupID, roundRef, alias string) {
	cancelled, err := a.mgr.StopRoundDispatches(groupID, roundRef, alias)
	if err != nil {
		a.Toast(err.Error())
		return
	}
	a.Toast(fmt.Sprintf("Stopped %d dispatch(es)", len(cancelled)))
}

func (a *App) openGroupManage(v *groupPaneView) {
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
		a.syncTerminalFocus()
		return
	}
	a.openGroupMembers(v.groupID)
}
