package group

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) bindPaneCmd(ctx pane.Context, groupID, title string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" || (ctx.PaneID <= 0 && ctx.PaneUID == "") {
		return nil
	}
	if m.boundGroupID == groupID {
		return nil
	}
	m.boundGroupID = groupID
	paneID := ctx.PaneID
	paneUID := ctx.PaneUID
	return func(bg context.Context) runtime.Msg {
		if bg == nil {
			bg = context.Background()
		}
		_, _ = adv.BindGroupPane(bg, paneID, paneUID, groupID, title)
		return nil
	}
}

func (m *Model) loadEarlierCmd(groupID string, beforeSeq int64, anchorCode string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" || beforeSeq <= 1 || m.loadingEarlier {
		return nil
	}
	m.loadingEarlier = true
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := adv.GetGroupHistory(ctx, appport.GroupHistoryRequest{
			Group:     groupID,
			BeforeSeq: beforeSeq,
			Limit:     defaultMessagesLimit,
		})
		return groupEarlierLoadedMsg{paneUID: paneUID, groupID: groupID, res: res, anchorCode: anchorCode, err: err}
	}
}

func (m *Model) loadHistoryDispatchesCmd(groupID string, firstSeq, lastSeq int64) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" || firstSeq <= 0 || lastSeq < firstSeq {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		disps, err := adv.ListGroupDispatches(ctx, appport.GroupDispatchesRequest{
			Group:    groupID,
			FirstSeq: firstSeq,
			LastSeq:  lastSeq,
		})
		return groupDispatchesLoadedMsg{paneUID: paneUID, groupID: groupID, dispatches: disps, err: err}
	}
}

func (m *Model) loadLiveStateCmd(groupID string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		states, err := adv.GetGroupLiveState(ctx, appport.GroupLiveStateRequest{Group: groupID})
		return groupLiveStateLoadedMsg{paneUID: paneUID, groupID: groupID, states: states, err: err}
	}
}

func (m *Model) loadRoundCmd(groupID, roundRef string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" || roundRef == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		r, err := adv.GetGroupRound(ctx, groupID, roundRef)
		return groupRoundLoadedMsg{paneUID: paneUID, groupID: groupID, roundRef: roundRef, round: r, err: err}
	}
}

func (m *Model) loadLatestRoundCmd(groupID string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		r, err := adv.GetGroupRound(ctx, groupID, "")
		return groupLatestRoundLoadedMsg{paneUID: paneUID, groupID: groupID, round: r, err: err}
	}
}

func (m *Model) loadRetryRoundCmd(groupID, roundRef, alias string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		r, err := adv.GetGroupRound(ctx, groupID, roundRef)
		return groupRetryRoundLoadedMsg{paneUID: paneUID, groupID: groupID, roundRef: roundRef, alias: alias, round: r, err: err}
	}
}

func (m *Model) loadTaskRoundCmd(groupID, roundRef, agentID, spec string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		r, err := adv.GetGroupRound(ctx, groupID, roundRef)
		var decs []appport.GroupMessageSummary
		if err == nil {
			decRef := roundRef
			if decRef == "" && r.Root > 0 {
				decRef = fmt.Sprintf("#%d", r.Root)
			}
			if list, derr := adv.ListGroupDecisions(ctx, groupID, decRef, 20, false); derr == nil {
				decs = list
			}
		}
		return groupTaskRoundLoadedMsg{paneUID: paneUID, groupID: groupID, agentID: agentID, spec: spec, round: r, decisions: decs, err: err}
	}
}

func (m *Model) loadWorkspaceRootCmd() runtime.Cmd {
	if m.filesPort == nil || m.workspaceRoot != "" {
		return nil
	}
	paneUID := m.paneUID
	wsID := m.workspaceID
	port := m.filesPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListFilesTree(ctx, appport.FilesTreeRequest{
			WorkspaceID: wsID,
			Limit:       1,
		})
		if err != nil {
			return nil
		}
		return groupWorkspaceRootLoadedMsg{paneUID: paneUID, root: strings.TrimSpace(res.Root)}
	}
}

func (m *Model) loadRecentRoundsCmd(groupID string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		rounds, err := adv.ListRecentRounds(ctx, groupID, 30)
		return groupRecentRoundsLoadedMsg{paneUID: paneUID, groupID: groupID, rounds: rounds, err: err}
	}
}

func (m *Model) searchMessagesCmd(groupID, query string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	m.searchSeq++
	seq := m.searchSeq
	paneUID := m.paneUID
	q := strings.TrimSpace(query)
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		var msgs []appport.GroupMessageSummary
		var err error
		if q == "" {
			hist, herr := adv.GetGroupHistory(ctx, appport.GroupHistoryRequest{Group: groupID, Limit: 30})
			msgs, err = hist.Messages, herr
			for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
				msgs[i], msgs[j] = msgs[j], msgs[i]
			}
		} else {
			msgs, err = adv.SearchGroupMessages(ctx, groupID, q, 50)
		}
		return groupSearchLoadedMsg{paneUID: paneUID, seq: seq, query: q, msgs: msgs, err: err}
	}
}

func (m *Model) loadDecisionsCmd(groupID, roundRef string, includeSuperseded, openUI bool) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		msgs, err := adv.ListGroupDecisions(ctx, groupID, roundRef, 50, includeSuperseded)
		return groupDecisionsLoadedMsg{paneUID: paneUID, groupID: groupID, msgs: msgs, openUI: openUI, err: err}
	}
}

func (m *Model) loadPresetsCmd() runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		presets, err := adv.ListGroupPresets(ctx)
		return groupPresetsLoadedMsg{paneUID: paneUID, presets: presets, err: err}
	}
}

func (m *Model) loadMemberModelsCmd(groupID, agentID, binaryPath string) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || agentID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := collab.GetGroupMemberModels(ctx, groupID, agentID, binaryPath)
		return groupMemberModelsLoadedMsg{paneUID: paneUID, agentID: agentID, res: res, err: err}
	}
}

func (m *Model) loadNativeModelsCmd() runtime.Cmd {
	if m.configPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.configPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		snap, err := port.GetConfig(ctx)
		if err != nil {
			return groupNativeModelsLoadedMsg{paneUID: paneUID, err: err}
		}
		var ids []string
		for _, mdl := range snap.Models {
			if mdl.Disabled || mdl.ProviderID == "" || mdl.ModelID == "" {
				continue
			}
			ids = append(ids, mdl.ProviderID+"/"+mdl.ModelID)
		}
		sort.Strings(ids)
		return groupNativeModelsLoadedMsg{paneUID: paneUID, models: ids}
	}
}

func (m *Model) loadFilesTreeCmd(query string) runtime.Cmd {
	if m.filesPort == nil {
		return nil
	}
	m.filesSeq++
	seq := m.filesSeq
	m.lastFileQuery = query
	paneUID := m.paneUID
	wsID := m.workspaceID
	port := m.filesPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListFilesTree(ctx, appport.FilesTreeRequest{
			WorkspaceID: wsID,
			Filter:      query,
			Flat:        true,
			Limit:       60,
		})
		return groupFilesLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) updatePolicyCmd(groupID string, patch appport.GroupPolicyPatch) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := adv.UpdateGroupPolicy(ctx, groupID, patch)
		return groupActionDoneMsg{paneUID: paneUID, op: "policy", notice: "Updated group policy", reloadList: true, err: err}
	}
}

func (m *Model) postDecisionCmd(req appport.GroupDecisionRequest) runtime.Cmd {
	adv := m.advPort()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := adv.PostGroupDecision(ctx, req)
		notice := "Recorded decision"
		if res.Message != nil && res.Message.GroupSeq > 0 {
			notice = fmt.Sprintf("Recorded decision #%d", res.Message.GroupSeq)
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "decision", notice: notice, err: err}
	}
}

func (m *Model) summarizeRoundCmd(groupID, roundRef, alias string) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := collab.SummarizeGroupRound(ctx, groupID, roundRef, alias)
		notice := "Requested summary"
		if alias != "" {
			notice = "Requested summary from @" + alias
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "summarize", notice: notice, err: err}
	}
}

func (m *Model) critiqueRoundCmd(req appport.GroupCritiqueRequest) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := collab.CritiqueGroupRound(ctx, req)
		return groupActionDoneMsg{paneUID: paneUID, op: "critique", notice: fmt.Sprintf("Started critique (%d dispatch)", len(res.Dispatches)), err: err}
	}
}

func (m *Model) startCouncilCmd(req appport.GroupCouncilRequest) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := collab.StartGroupCouncil(ctx, req)
		roundRef := ""
		if res.Message != nil {
			roundRef = res.Message.Code
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "council", notice: "Started 3-stage council", focusRoundRef: roundRef, err: err}
	}
}

func (m *Model) startGoalCmd(req appport.GroupGoalRequest) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := collab.StartGroupGoal(ctx, req)
		roundRef := ""
		if res.Message != nil {
			roundRef = res.Message.Code
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "goal", notice: "Started goal with @" + req.Coordinator, focusRoundRef: roundRef, err: err}
	}
}

func (m *Model) startTaskCmd(req appport.GroupStartTaskRequest) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := collab.StartGroupTask(ctx, req)
		notice := fmt.Sprintf("Started task %s (run %s)", res.TaskID, res.RunID)
		return groupActionDoneMsg{paneUID: paneUID, op: "task", notice: notice, err: err}
	}
}

func (m *Model) continueRoundCmd(groupID, roundRef string, extraHops int) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || groupID == "" {
		return nil
	}
	if extraHops <= 0 {
		extraHops = 3
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := collab.ContinueGroupRound(ctx, groupID, roundRef, extraHops)
		return groupActionDoneMsg{paneUID: paneUID, op: "continue", notice: fmt.Sprintf("Continued round (+%d hops)", extraHops), reloadList: true, err: err}
	}
}

func (m *Model) retryDispatchCmd(dispatchID string) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || dispatchID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := collab.RetryGroupDispatch(ctx, dispatchID)
		return groupActionDoneMsg{paneUID: paneUID, op: "retry", notice: "Retried dispatch", err: err}
	}
}

func (m *Model) updateMemberCmd(req appport.GroupUpdateMemberRequest) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		mem, err := collab.UpdateGroupMember(ctx, req)
		notice := "Updated @" + mem.Alias
		if req.Restart {
			notice = "Updated & restarted @" + mem.Alias
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "update_member", notice: notice, reloadList: true, err: err}
	}
}

func (m *Model) reopenMemberCmd(groupID, alias string, hidden *bool) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || groupID == "" {
		return m.wakeMembersCmd(groupID, []string{alias}, hidden)
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		mem, err := collab.ReopenGroupMember(ctx, groupID, alias, hidden)
		return groupActionDoneMsg{paneUID: paneUID, op: "reopen_member", notice: "Reopened @" + mem.Alias, err: err}
	}
}

func (m *Model) compactMembersCmd(groupID, alias string) runtime.Cmd {
	collab := m.collabPort()
	if collab == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		n, err := collab.CompactGroupMembers(ctx, groupID, alias)
		notice := fmt.Sprintf("Compacted %d member session(s)", n)
		tone := kit.ToneSuccess
		if n == 0 {
			notice = "No eligible spawned member sessions ready to compact"
			tone = kit.ToneInfo
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "compact", notice: notice, noticeTone: tone, err: err}
	}
}

func (m *Model) exportMarkdownCmd(groupID, rawPath string) runtime.Cmd {
	adv := m.advPort()
	if adv == nil || groupID == "" {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		md, err := adv.ExportGroupMarkdown(ctx, groupID)
		return groupExportLoadedMsg{paneUID: paneUID, groupID: groupID, path: strings.TrimSpace(rawPath), markdown: md, err: err}
	}
}

func (m *Model) handleExportLoaded(ev groupExportLoadedMsg, ctx pane.Context) {
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Export failed: "+ev.err.Error(), ctx)
		return
	}
	relPath := strings.TrimSpace(ev.path)
	if relPath == "" {
		relPath = "group-export.md"
	}
	dest := relPath
	wsRoot := strings.TrimSpace(m.workspaceRoot)
	if wsRoot == "" {
		wsRoot = strings.TrimSpace(m.fileEntriesRoot)
	}
	if !filepath.IsAbs(dest) && wsRoot != "" {
		dest = filepath.Join(wsRoot, relPath)
	}
	if st, err := os.Stat(dest); err == nil && !st.IsDir() {
		m.pendingExportPath = dest
		m.pendingExportMarkdown = ev.markdown
		m.activeModal = modalConfirmExportOverwrite
		m.confirmModal = kit.NewConfirmModal(
			m.paneUID+":export_overwrite",
			"Overwrite Export File?",
			fmt.Sprintf("%s already exists. Overwrite it with #%s transcript?", dest, m.activeGroup.Name),
			kit.ConfirmOption{ID: "overwrite", Key: "y", Label: "Overwrite", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		return
	}
	m.writeExportFile(dest, ev.markdown, ctx)
}

func (m *Model) writeExportFile(dest, markdown string, ctx pane.Context) {
	if dir := filepath.Dir(dest); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	if err := os.WriteFile(dest, []byte(markdown), 0o600); err != nil {
		if ctx.CopyText != nil {
			ctx.CopyText(markdown)
			m.setNotice(kit.ToneWarning, "Write failed ("+err.Error()+"); copied Markdown to clipboard", ctx)
			return
		}
		m.setNotice(kit.ToneError, "Export write failed: "+err.Error(), ctx)
		return
	}
	m.setNotice(kit.ToneSuccess, "Exported transcript to "+dest, ctx)
}
