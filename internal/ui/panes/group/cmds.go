package group

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type groupsLoadedMsg struct {
	paneUID    string
	seq        uint64
	skipDetail bool
	res        appport.GroupListResult
	err        error
}

type groupLatestRoundLoadedMsg struct {
	paneUID string
	groupID string
	round   appport.GroupRound
	err     error
}

type groupRetryRoundLoadedMsg struct {
	paneUID  string
	groupID  string
	roundRef string
	alias    string
	round    appport.GroupRound
	err      error
}

type groupTaskRoundLoadedMsg struct {
	paneUID   string
	groupID   string
	agentID   string
	spec      string
	round     appport.GroupRound
	decisions []appport.GroupMessageSummary
	err       error
}

type groupWorkspaceRootLoadedMsg struct {
	paneUID string
	root    string
}

type groupWakeDoneMsg struct {
	paneUID string
	groupID string
	res     appport.GroupWakeResult
	err     error
}

type groupDetailLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GroupDetailResult
	err     error
}

type groupEarlierLoadedMsg struct {
	paneUID    string
	groupID    string
	res        appport.GroupHistoryResult
	anchorCode string
	err        error
}

type groupDispatchesLoadedMsg struct {
	paneUID    string
	groupID    string
	dispatches []appport.GroupDispatch
	err        error
}

type groupLiveStateLoadedMsg struct {
	paneUID string
	groupID string
	states  []appport.GroupDispatchLive
	err     error
}

type groupRoundLoadedMsg struct {
	paneUID  string
	groupID  string
	roundRef string
	round    appport.GroupRound
	err      error
}

type groupRecentRoundsLoadedMsg struct {
	paneUID string
	groupID string
	rounds  []appport.GroupRoundSummary
	err     error
}

type groupSearchLoadedMsg struct {
	paneUID string
	seq     uint64
	query   string
	msgs    []appport.GroupMessageSummary
	err     error
}

type groupDecisionsLoadedMsg struct {
	paneUID string
	groupID string
	msgs    []appport.GroupMessageSummary
	openUI  bool
	err     error
}

type groupPresetsLoadedMsg struct {
	paneUID string
	presets []appport.GroupPresetInfo
	err     error
}

type groupCandidatesLoadedMsg struct {
	paneUID string
	cands   []appport.GroupCandidate
	err     error
}

type groupMemberModelsLoadedMsg struct {
	paneUID string
	agentID string
	res     appport.GroupMemberModelsResult
	err     error
}

type groupNativeModelsLoadedMsg struct {
	paneUID string
	models  []string
	err     error
}

type groupFilesLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.FilesTreeResult
	err     error
}

type groupExportLoadedMsg struct {
	generation uint64
	paneUID    string
	groupID    string
	path       string
	markdown   string
	err        error
}

type groupActionDoneMsg struct {
	paneUID       string
	op            string
	notice        string
	noticeTone    kit.BadgeTone
	selectGroupID string
	focusRoundRef string
	restoreDraft  string
	reloadList    bool
	openTasks     bool
	err           error
}

func (m *Model) loadGroupsCmd() runtime.Cmd {
	return m.loadGroupsCmdWith(false)
}

func (m *Model) loadGroupsCmdWith(skipDetail bool) runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	m.listSeq++
	seq := m.listSeq
	m.loading = true
	includeArchived := m.includeArchived
	paneUID := m.paneUID
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListGroups(ctx, includeArchived)
		return groupsLoadedMsg{paneUID: paneUID, seq: seq, skipDetail: skipDetail, res: res, err: err}
	}
}

func (m *Model) loadDetailCmd(groupRef string) runtime.Cmd {
	if m.groupsPort == nil || groupRef == "" {
		return nil
	}
	m.detailSeq++
	seq := m.detailSeq
	paneUID := m.paneUID
	port := m.groupsPort
	limit := defaultMessagesLimit
	if m.historyFromSeq > 0 && len(m.messages) > limit {
		limit = len(m.messages) + 20
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GetGroup(ctx, groupRef, limit)
		return groupDetailLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) listCandidatesCmd(groupRef string) runtime.Cmd {
	if m.membersPort == nil || groupRef == "" {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		cands, err := port.ListGroupCandidates(ctx, groupRef)
		return groupCandidatesLoadedMsg{paneUID: paneUID, cands: cands, err: err}
	}
}

func (m *Model) createGroupCmd(req appport.GroupCreateRequest) runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	paneUID := m.paneUID
	adv := m.advPort()
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		if req.Preset != "" && adv != nil {
			res, err := adv.CreateGroupFromPreset(ctx, req)
			notice := "Created #" + res.Group.Name
			if len(res.Skipped) > 0 {
				notice = fmt.Sprintf("Created #%s (%d added, %d skipped)", res.Group.Name, len(res.Added), len(res.Skipped))
			} else if len(res.Added) > 0 {
				notice = fmt.Sprintf("Created #%s (%d member(s))", res.Group.Name, len(res.Added))
			}
			return groupActionDoneMsg{paneUID: paneUID, op: "create", notice: notice, selectGroupID: res.Group.ID, reloadList: true, err: err}
		}
		g, err := port.CreateGroup(ctx, req)
		return groupActionDoneMsg{paneUID: paneUID, op: "create", notice: "Created #" + g.Name, selectGroupID: g.ID, reloadList: true, err: err}
	}
}

func (m *Model) postMessageCmd(req appport.GroupPostRequest, focusRound bool, restoreDraft string) runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.PostGroupMessage(ctx, req)
		notice := res.Warning
		if err == nil && len(res.UnknownMentions) > 0 {
			unk := "Unknown @" + strings.Join(res.UnknownMentions, ", @")
			if notice != "" {
				notice += " · " + unk
			} else {
				notice = unk
			}
		}
		roundRef := ""
		if err == nil && focusRound && res.Message != nil {
			roundRef = res.Message.Code
		}
		return groupActionDoneMsg{
			paneUID:       paneUID,
			op:            "post",
			notice:        notice,
			focusRoundRef: roundRef,
			restoreDraft:  restoreDraft,
			err:           err,
		}
	}
}

func (m *Model) stopGroupCmd(groupRef, roundRef, alias string, silentWhenIdle bool) runtime.Cmd {
	if m.groupsPort == nil || groupRef == "" {
		return nil
	}
	paneUID := m.paneUID
	collab := m.collabPort()
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		var n int
		var err error
		if collab != nil && (roundRef != "" || alias != "") {
			var cancelled []appport.GroupDispatch
			cancelled, err = collab.StopGroupDispatches(ctx, groupRef, roundRef, alias)
			n = len(cancelled)
		} else if collab != nil {
			var cancelled []appport.GroupDispatch
			cancelled, err = collab.StopGroupDispatches(ctx, groupRef, "", "")
			n = len(cancelled)
		} else {
			n, err = port.StopGroup(ctx, groupRef)
		}
		notice := ""
		tone := kit.ToneSuccess
		if n > 0 {
			notice = fmt.Sprintf("Stopped %d dispatch(es)", n)
		} else if !silentWhenIdle {
			notice = "No active dispatches to stop"
			tone = kit.ToneInfo
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "stop", notice: notice, noticeTone: tone, err: err}
	}
}

func (m *Model) clearGroupCmd(groupRef string) runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		resetCount, err := port.ClearGroup(ctx, groupRef)
		notice := "Cleared group history"
		if resetCount > 0 {
			notice = fmt.Sprintf("Cleared group history · reset %d member(s)", resetCount)
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "clear", notice: notice, err: err}
	}
}

func (m *Model) addMemberCmd(req appport.GroupAddMemberRequest) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		mem, err := port.AddGroupMember(ctx, req)
		notice := "Added @" + mem.Alias
		if mem.LaunchWarning != "" {
			notice += " · " + mem.LaunchWarning
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "add_member", notice: notice, reloadList: true, err: err}
	}
}

func (m *Model) removeMemberCmd(groupRef, alias string, closePane bool) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.RemoveGroupMember(ctx, appport.GroupRemoveMemberRequest{Group: groupRef, Alias: alias, ClosePane: closePane})
		return groupActionDoneMsg{paneUID: paneUID, op: "remove_member", notice: "Removed @" + alias, reloadList: true, err: err}
	}
}

func (m *Model) updateTopicCmd(groupRef, topic string) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.UpdateGroupTopic(ctx, groupRef, topic)
		return groupActionDoneMsg{paneUID: paneUID, op: "topic", notice: "Updated group topic", reloadList: true, err: err}
	}
}

func (m *Model) archiveGroupCmd(groupRef string, archive bool) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.ArchiveGroup(ctx, groupRef, archive)
		verb := "Restored group"
		if archive {
			verb = "Archived group"
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "archive", notice: verb, reloadList: true, err: err}
	}
}

func (m *Model) deleteGroupCmd(groupRef string) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.DeleteGroup(ctx, groupRef)
		return groupActionDoneMsg{paneUID: paneUID, op: "delete", notice: "Deleted group", reloadList: true, err: err}
	}
}

func (m *Model) wakeMembersCmd(groupRef string, aliases []string, hidden *bool) runtime.Cmd {
	if m.membersPort == nil || groupRef == "" {
		return nil
	}
	if m.wakingGroups == nil {
		m.wakingGroups = make(map[string]bool)
	}
	if m.wakingGroups[groupRef] {
		m.noticeTone = kit.ToneInfo
		m.noticeText = "Already waking offline member(s)…"
		now := m.lastNow
		if now.IsZero() {
			now = time.Now()
		}
		m.noticeExpiresAt = now.Add(noticeTTL)
		return nil
	}
	m.wakingGroups[groupRef] = true
	if hidden == nil {
		t := true
		hidden = &t
	}
	paneUID := m.paneUID
	collab := m.collabPort()
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		var res appport.GroupWakeResult
		var err error
		if collab != nil {
			res, err = collab.WakeGroupMembersWithOpts(ctx, groupRef, aliases, hidden)
		} else {
			res, err = port.WakeGroupMembers(ctx, groupRef, aliases)
		}
		return groupWakeDoneMsg{paneUID: paneUID, groupID: groupRef, res: res, err: err}
	}
}

func (m *Model) hideMembersCmd(groupRef string, aliases []string) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.HideGroupMembers(ctx, groupRef, aliases)
		notice := "No visible online member panes to hide"
		tone := kit.ToneInfo
		switch {
		case len(res.Hidden) > 0 && len(res.Failed) > 0:
			notice = fmt.Sprintf("Hidden %d member pane(s), %d failed (@%s: %s)", len(res.Hidden), len(res.Failed), res.Failed[0].Alias, res.Failed[0].Error)
			tone = kit.ToneWarning
		case len(res.Hidden) > 0:
			notice = fmt.Sprintf("Hidden %d member pane(s) · still running", len(res.Hidden))
			tone = kit.ToneSuccess
		case len(res.Failed) > 0:
			notice = fmt.Sprintf("Hide failed for %d member(s) (@%s: %s)", len(res.Failed), res.Failed[0].Alias, res.Failed[0].Error)
			tone = kit.ToneError
		case res.AlreadyHidden > 0:
			notice = fmt.Sprintf("All %d online member(s) are already hidden", res.AlreadyHidden)
			tone = kit.ToneInfo
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "hide", notice: notice, noticeTone: tone, err: err}
	}
}

func (m *Model) setNotice(tone kit.BadgeTone, text string, ctx pane.Context) {
	m.noticeTone = tone
	m.noticeText = text
	if text != "" {
		now := m.lastNow
		if now.IsZero() {
			now = time.Now()
		}
		m.noticeExpiresAt = now.Add(noticeTTL)
	} else {
		m.noticeExpiresAt = time.Time{}
	}
	if ctx.Notify != nil && text != "" {
		switch tone {
		case kit.ToneWarning:
			ctx.Notify("warning", text)
		case kit.ToneError:
			ctx.Notify("error", text)
		}
	}
}
