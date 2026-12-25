package group

import (
	"context"
	"fmt"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

func (m *Model) loadGroupsCmd() runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	m.listSeq++
	seq := m.listSeq
	m.loading = true
	paneUID := m.paneUID
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListGroups(ctx, false)
		return groupsLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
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
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GetGroup(ctx, groupRef, defaultMessagesLimit)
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
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		g, err := port.CreateGroup(ctx, req)
		return groupActionDoneMsg{paneUID: paneUID, op: "create", notice: "Created #" + g.Name, selectGroupID: g.ID, reloadList: true, err: err}
	}
}

func (m *Model) postMessageCmd(req appport.GroupPostRequest) runtime.Cmd {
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
		notice := ""
		if res.Warning != "" {
			notice = res.Warning
		}
		return groupActionDoneMsg{paneUID: paneUID, op: "post", notice: notice, err: err}
	}
}

func (m *Model) stopGroupCmd(groupRef string) runtime.Cmd {
	if m.groupsPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.groupsPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		n, err := port.StopGroup(ctx, groupRef)
		return groupActionDoneMsg{paneUID: paneUID, op: "stop", notice: fmt.Sprintf("Stopped %d dispatch(es)", n), err: err}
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
		_, err := port.ClearGroup(ctx, groupRef)
		return groupActionDoneMsg{paneUID: paneUID, op: "clear", notice: "Cleared group history", err: err}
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
		return groupActionDoneMsg{paneUID: paneUID, op: "add_member", notice: "Added @" + mem.Alias, reloadList: true, err: err}
	}
}

func (m *Model) removeMemberCmd(groupRef, alias string) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.RemoveGroupMember(ctx, appport.GroupRemoveMemberRequest{Group: groupRef, Alias: alias})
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
		return groupActionDoneMsg{paneUID: paneUID, op: "archive", notice: "Updated archive status", reloadList: true, err: err}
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

func (m *Model) wakeMembersCmd(groupRef string, aliases []string) runtime.Cmd {
	if m.membersPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.membersPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.WakeGroupMembers(ctx, groupRef, aliases)
		return groupActionDoneMsg{paneUID: paneUID, op: "wake", notice: fmt.Sprintf("Woke %d member(s)", len(res.Woken)), err: err}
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
		return groupActionDoneMsg{paneUID: paneUID, op: "hide", notice: fmt.Sprintf("Hid %d member(s)", len(res.Hidden)), err: err}
	}
}
