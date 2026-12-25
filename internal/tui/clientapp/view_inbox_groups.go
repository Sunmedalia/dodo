package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// groupsInboxView is a cohesive, independently testable sub-view for Multi-Agent
// Groups and Shared Inbox depending strictly on appport.GroupPort, optional
// appport.GroupMemberPort, and appport.InboxPort.
type groupsInboxView struct {
	mu                sync.RWMutex
	groupsPort        appport.GroupPort
	membersPort       appport.GroupMemberPort
	inboxPort         appport.InboxPort
	cb                viewCallbacks
	inbox             appport.InboxListResult
	selectedInboxIdx  int
	groups            []appport.GroupSummary
	selectedGroupIdx  int
	groupDetail       appport.GroupDetailResult
	includeArchived   bool
	focusMembers      bool
	selectedMemberIdx int
	candidates        []appport.GroupCandidate
	showingCandidates bool
}

func newGroupsInboxView(groups appport.GroupPort, members appport.GroupMemberPort, inbox appport.InboxPort, cb viewCallbacks) *groupsInboxView {
	return &groupsInboxView{
		groupsPort:  groups,
		membersPort: members,
		inboxPort:   inbox,
		cb:          cb,
	}
}

func (v *groupsInboxView) members() appport.GroupMemberPort {
	if v.membersPort != nil {
		return v.membersPort
	}
	if mp, ok := v.groupsPort.(appport.GroupMemberPort); ok {
		return mp
	}
	return nil
}

// Selection returns the current Inbox and Group cursor indices.
func (v *groupsInboxView) Selection() (inboxIdx, groupIdx int) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.selectedInboxIdx, v.selectedGroupIdx
}

// InboxSnapshot returns a thread-safe copy of the loaded inbox list.
func (v *groupsInboxView) InboxSnapshot() appport.InboxListResult {
	v.mu.RLock()
	defer v.mu.RUnlock()
	cp := v.inbox
	cp.Messages = append([]appport.InboxMessage(nil), cp.Messages...)
	return cp
}

// GroupDetail returns a thread-safe copy of the currently loaded group detail.
func (v *groupsInboxView) GroupDetail() appport.GroupDetailResult {
	v.mu.RLock()
	defer v.mu.RUnlock()
	cp := v.groupDetail
	cp.Members = append([]appport.GroupMemberSummary(nil), cp.Members...)
	cp.Messages = append([]appport.GroupMessageSummary(nil), cp.Messages...)
	return cp
}

// RefreshInbox loads shared inbox messages via appport.InboxPort.
func (v *groupsInboxView) RefreshInbox(ctx context.Context) error {
	if v.inboxPort == nil {
		return nil
	}
	res, err := v.inboxPort.ListInbox(ctx, appport.InboxListRequest{
		AllWorkspaces: true,
		Limit:         100,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.mu.Lock()
	v.inbox = res
	if v.selectedInboxIdx >= len(res.Messages) {
		v.selectedInboxIdx = max(0, len(res.Messages)-1)
	}
	v.mu.Unlock()
	return nil
}

// AckSelectedInbox marks the currently selected inbox message as read.
func (v *groupsInboxView) AckSelectedInbox(ctx context.Context) error {
	if v.inboxPort == nil {
		return appport.NewError(appport.CodeUnavailable, "inbox port unavailable")
	}
	v.mu.RLock()
	idx := v.selectedInboxIdx
	msgs := v.inbox.Messages
	v.mu.RUnlock()
	if idx < 0 || idx >= len(msgs) {
		return appport.NewError(appport.CodeNotFound, "no inbox message selected")
	}
	m := msgs[idx]
	req := appport.InboxAckRequest{Reader: "human"}
	if m.Code != "" {
		req.MessageRefs = []string{m.Code}
	} else {
		req.IDs = []uint64{m.ID}
	}
	if _, err := v.inboxPort.AckInbox(ctx, req); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Marked inbox message read")
	return v.RefreshInbox(ctx)
}

// HandleInboxKey processes single-rune shortcuts for the Inbox view.
func (v *groupsInboxView) HandleInboxKey(ctx context.Context, str string) bool {
	switch str {
	case "a":
		_ = v.AckSelectedInbox(ctx)
		return true
	case "r":
		_ = v.RefreshInbox(ctx)
		return true
	}
	return false
}

// MoveInboxSelection adjusts the selected inbox message index.
func (v *groupsInboxView) MoveInboxSelection(delta int) {
	v.mu.Lock()
	if n := len(v.inbox.Messages); n > 0 {
		v.selectedInboxIdx = max(0, min(n-1, v.selectedInboxIdx+delta))
	}
	v.mu.Unlock()
}

// RefreshGroups loads project groups and the selected group's recent messages via appport.GroupPort.
func (v *groupsInboxView) RefreshGroups(ctx context.Context) error {
	if v.groupsPort == nil {
		return nil
	}
	v.mu.RLock()
	includeArchived := v.includeArchived
	v.mu.RUnlock()

	listed, err := v.groupsPort.ListGroups(ctx, includeArchived)
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.mu.Lock()
	v.groups = listed.Groups
	if len(listed.Groups) == 0 {
		v.selectedGroupIdx = 0
		v.groupDetail = appport.GroupDetailResult{}
		v.selectedMemberIdx = 0
		v.mu.Unlock()
		return nil
	}
	if v.selectedGroupIdx >= len(listed.Groups) {
		v.selectedGroupIdx = len(listed.Groups) - 1
	}
	v.mu.Unlock()

	v.loadSelectedGroupDetail(ctx)
	return nil
}

func (v *groupsInboxView) selectedGroupID() string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	idx := v.selectedGroupIdx
	if idx >= 0 && idx < len(v.groups) {
		return v.groups[idx].ID
	}
	return ""
}

func (v *groupsInboxView) loadSelectedGroupDetail(ctx context.Context) {
	if v.groupsPort == nil {
		return
	}
	groupID := v.selectedGroupID()
	if groupID == "" {
		v.mu.Lock()
		v.groupDetail = appport.GroupDetailResult{}
		v.selectedMemberIdx = 0
		v.mu.Unlock()
		return
	}
	detail, err := v.groupsPort.GetGroup(ctx, groupID, 40)
	if err != nil {
		v.cb.err(err)
		return
	}
	v.mu.Lock()
	if v.selectedGroupIdx >= 0 && v.selectedGroupIdx < len(v.groups) && v.groups[v.selectedGroupIdx].ID == groupID {
		v.groupDetail = detail
		if v.selectedMemberIdx >= len(detail.Members) {
			v.selectedMemberIdx = max(0, len(detail.Members)-1)
		}
	}
	v.mu.Unlock()
}

// CreateGroup creates a new group channel and refreshes the group list.
func (v *groupsInboxView) CreateGroup(ctx context.Context, name string) error {
	if v.groupsPort == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	if _, err := v.groupsPort.CreateGroup(ctx, appport.GroupCreateRequest{Name: name}); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice("Created group #" + name)
	return v.RefreshGroups(ctx)
}

// PostSelectedGroupMessage posts body to the currently selected group channel.
func (v *groupsInboxView) PostSelectedGroupMessage(ctx context.Context, body string) error {
	if v.groupsPort == nil {
		return appport.NewError(appport.CodeUnavailable, "group port unavailable")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	groupID := v.selectedGroupID()
	if groupID == "" {
		err := appport.NewError(appport.CodeNotFound, "no group selected")
		v.cb.err(err)
		return err
	}
	if _, err := v.groupsPort.PostGroupMessage(ctx, appport.GroupPostRequest{
		Group: groupID,
		Body:  body,
	}); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Posted message to group")
	return v.RefreshGroups(ctx)
}

// RefreshGroupCandidates loads discoverable agent candidates eligible to join the selected group.
func (v *groupsInboxView) RefreshGroupCandidates(ctx context.Context) ([]appport.GroupCandidate, error) {
	mp := v.members()
	if mp == nil {
		return nil, appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	groupID := v.selectedGroupID()
	if groupID == "" {
		return nil, appport.NewError(appport.CodeNotFound, "no group selected")
	}
	cands, err := mp.ListGroupCandidates(ctx, groupID)
	if err != nil {
		v.cb.err(err)
		return nil, err
	}
	v.mu.Lock()
	v.candidates = cands
	v.showingCandidates = true
	v.focusMembers = true
	v.selectedMemberIdx = 0
	v.mu.Unlock()
	v.cb.clearErr()
	return cands, nil
}

// AddMemberToSelectedGroup adds or attaches a member to the currently selected group.
func (v *groupsInboxView) AddMemberToSelectedGroup(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	mp := v.members()
	if mp == nil {
		return appport.GroupMemberSummary{}, appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	if req.Group == "" {
		req.Group = v.selectedGroupID()
	}
	if req.Group == "" {
		return appport.GroupMemberSummary{}, appport.NewError(appport.CodeNotFound, "no group selected")
	}
	mem, err := mp.AddGroupMember(ctx, req)
	if err != nil {
		v.cb.err(err)
		return appport.GroupMemberSummary{}, err
	}
	v.mu.Lock()
	v.showingCandidates = false
	v.mu.Unlock()
	v.cb.clearErr()
	v.cb.notice("Added @" + mem.Alias + " to group")
	_ = v.RefreshGroups(ctx)
	return mem, nil
}

// RemoveSelectedGroupMember removes the currently highlighted member from the selected group.
func (v *groupsInboxView) RemoveSelectedGroupMember(ctx context.Context, closePane bool) error {
	mp := v.members()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	v.mu.RLock()
	groupID := v.groupDetail.Group.ID
	idx := v.selectedMemberIdx
	members := v.groupDetail.Members
	v.mu.RUnlock()
	if groupID == "" || idx < 0 || idx >= len(members) {
		return appport.NewError(appport.CodeNotFound, "no group member selected")
	}
	alias := members[idx].Alias
	if _, err := mp.RemoveGroupMember(ctx, appport.GroupRemoveMemberRequest{
		Group:     groupID,
		Alias:     alias,
		ClosePane: closePane,
	}); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice("Removed @" + alias + " from group")
	return v.RefreshGroups(ctx)
}

// UpdateSelectedGroupTopic edits the selected group's topic.
func (v *groupsInboxView) UpdateSelectedGroupTopic(ctx context.Context, topic string) error {
	mp := v.members()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	groupID := v.selectedGroupID()
	if groupID == "" {
		return appport.NewError(appport.CodeNotFound, "no group selected")
	}
	if _, err := mp.UpdateGroupTopic(ctx, groupID, topic); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice("Updated group topic")
	return v.RefreshGroups(ctx)
}

// ToggleArchiveSelectedGroup archives or unarchives the currently selected group.
func (v *groupsInboxView) ToggleArchiveSelectedGroup(ctx context.Context) error {
	mp := v.members()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	v.mu.RLock()
	idx := v.selectedGroupIdx
	if idx < 0 || idx >= len(v.groups) {
		v.mu.RUnlock()
		return appport.NewError(appport.CodeNotFound, "no group selected")
	}
	g := v.groups[idx]
	v.mu.RUnlock()
	nextArchive := !g.Archived
	if _, err := mp.ArchiveGroup(ctx, g.ID, nextArchive); err != nil {
		v.cb.err(err)
		return err
	}
	if nextArchive {
		v.cb.notice("Archived #" + g.Name)
	} else {
		v.cb.notice("Unarchived #" + g.Name)
	}
	return v.RefreshGroups(ctx)
}

// HandleGroupsEnter adds the selected candidate when the candidate picker is open.
func (v *groupsInboxView) HandleGroupsEnter(ctx context.Context) {
	v.mu.RLock()
	showingCands := v.showingCandidates
	idx := v.selectedMemberIdx
	cands := v.candidates
	groupID := v.groupDetail.Group.ID
	v.mu.RUnlock()
	if !showingCands || groupID == "" || idx < 0 || idx >= len(cands) {
		return
	}
	cand := cands[idx]
	_, _ = v.AddMemberToSelectedGroup(ctx, appport.GroupAddMemberRequest{
		Group:           groupID,
		AgentID:         cand.AgentID,
		Pane:            cand.PaneUID,
		Alias:           cand.SuggestedAlias,
		AutoSuffixAlias: true,
	})
}

// ToggleGroupsFocus switches keyboard focus between the group list and members list.
func (v *groupsInboxView) ToggleGroupsFocus() {
	v.mu.Lock()
	if v.showingCandidates {
		v.showingCandidates = false
	} else {
		v.focusMembers = !v.focusMembers
	}
	v.mu.Unlock()
}

// HandleGroupsKey processes single-rune shortcuts for the Groups view.
func (v *groupsInboxView) HandleGroupsKey(ctx context.Context, str string) bool {
	switch str {
	case "c":
		v.cb.prompt("create_group", "New Group Name", promptBinding{})
		return true
	case "p":
		v.cb.prompt("post_group", "Message to Group", promptBinding{})
		return true
	case "t":
		v.cb.prompt("group_topic", "Update Group Topic", promptBinding{})
		return true
	case "a":
		if _, err := v.RefreshGroupCandidates(ctx); err != nil {
			v.cb.prompt("group_add_member", "Add Member (agentId or alias=agentId)", promptBinding{})
		}
		return true
	case "x":
		_ = v.RemoveSelectedGroupMember(ctx, false)
		return true
	case "A":
		_ = v.ToggleArchiveSelectedGroup(ctx)
		return true
	case "H":
		v.mu.Lock()
		v.includeArchived = !v.includeArchived
		v.mu.Unlock()
		_ = v.RefreshGroups(ctx)
		return true
	case "S":
		if gid := v.selectedGroupID(); gid != "" && v.groupsPort != nil {
			if n, err := v.groupsPort.StopGroup(ctx, gid); err != nil {
				v.cb.err(err)
			} else {
				v.cb.notice(fmt.Sprintf("Stopped %d active group dispatch(es)", n))
			}
		}
		return true
	case "w":
		if gid := v.selectedGroupID(); gid != "" {
			if mp := v.members(); mp != nil {
				if res, err := mp.WakeGroupMembers(ctx, gid, nil); err != nil {
					v.cb.err(err)
				} else {
					v.cb.notice(fmt.Sprintf("Woke %d member(s)", len(res.Woken)))
					_ = v.RefreshGroups(ctx)
				}
			}
		}
		return true
	case "r":
		_ = v.RefreshGroups(ctx)
		return true
	}
	return false
}

// MoveGroupsSelection moves the selected group or member/candidate entry.
func (v *groupsInboxView) MoveGroupsSelection(ctx context.Context, delta int) {
	groupChanged := false
	v.mu.Lock()
	if v.focusMembers {
		n := len(v.groupDetail.Members)
		if v.showingCandidates {
			n = len(v.candidates)
		}
		if n > 0 {
			v.selectedMemberIdx = max(0, min(n-1, v.selectedMemberIdx+delta))
		}
	} else if n := len(v.groups); n > 0 {
		next := max(0, min(n-1, v.selectedGroupIdx+delta))
		if next != v.selectedGroupIdx {
			v.selectedGroupIdx = next
			v.selectedMemberIdx = 0
			v.showingCandidates = false
			groupChanged = true
		}
	}
	v.mu.Unlock()
	if groupChanged {
		v.loadSelectedGroupDetail(ctx)
	}
}

// DrawInbox renders the shared Inbox list into r.
func (v *groupsInboxView) DrawInbox(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	box := v.inbox
	sel := v.selectedInboxIdx
	v.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Inbox (%d total · %d unread) — ↑/↓:select  a:ack  r:refresh", box.Total, box.Unread)
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	if len(box.Messages) == 0 {
		drawClippedText(scr, r.X, r.Y+1, r.W, "(no inbox messages)", th.Muted)
		return
	}
	bodyH := r.H - 1
	start := listWindow(len(box.Messages), sel, bodyH)
	y := r.Y + 1
	for i := start; i < len(box.Messages) && y < r.Y+r.H; i++ {
		m := box.Messages[i]
		mark, st := "  ", th.Base
		if i == sel {
			mark, st = "> ", th.Selected
		}
		id := m.Code
		if id == "" {
			id = fmt.Sprintf("M%03d", m.ID)
		}
		summary := m.Title
		if summary == "" {
			summary = oneLinePreview(m.Body, r.W-30)
		}
		drawClippedText(scr, r.X, y, r.W, fmt.Sprintf("%s%s [%s -> %s] (%s) %s", mark, id, m.From, m.To, m.Kind, summary), st)
		y++
	}
}

// DrawGroups renders the Multi-Agent Groups list, members/candidates, and messages into r.
func (v *groupsInboxView) DrawGroups(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	groups := append([]appport.GroupSummary(nil), v.groups...)
	sel := v.selectedGroupIdx
	detail := v.groupDetail
	focusMembers := v.focusMembers
	memSel := v.selectedMemberIdx
	showingCands := v.showingCandidates
	cands := append([]appport.GroupCandidate(nil), v.candidates...)
	v.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Groups (%d) — ↑/↓:select  Tab:members  p:post  c:create  a:add  x:remove  t:topic  A:archive  r:refresh", len(groups))
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	if len(groups) == 0 {
		drawClippedText(scr, r.X, r.Y+1, r.W, "(no groups; press 'c' to create one)", th.Muted)
		return
	}
	listW := max(22, r.W*26/100)
	if r.W < 52 {
		listW = r.W
	}
	bodyH := r.H - 1
	listStart := listWindow(len(groups), sel, bodyH)
	y := r.Y + 1
	for i := listStart; i < len(groups) && y < r.Y+r.H; i++ {
		g := groups[i]
		mark, st := "  ", th.Base
		if i == sel {
			mark = "> "
			if !focusMembers {
				st = th.Selected
			} else {
				st = th.Accent
			}
		}
		arch := ""
		if g.Archived {
			arch = " [arch]"
		}
		drawClippedText(scr, r.X, y, listW, fmt.Sprintf("%s#%s (%d)%s", mark, g.Name, g.MemberCount, arch), st)
		y++
	}
	if r.W < 52 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		scr.Put(r.X+listW, sepY, "│", th.Divider)
	}
	msgX := r.X + listW + 1
	msgW := r.W - listW - 1
	my := r.Y + 1
	if detail.Group.ID != "" {
		drawClippedText(scr, msgX, my, msgW, fmt.Sprintf("#%s · %s (%d members)", detail.Group.Name, detail.Group.Topic, len(detail.Members)), th.TitleActive)
		my++
	}
	if showingCands {
		drawClippedText(scr, msgX, my, msgW, "Add Member Candidates (Enter:add · Tab:close):", th.Info)
		my++
		for i, c := range cands {
			if my >= r.Y+r.H {
				break
			}
			mark, st := "  ", th.Base
			if i == memSel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(scr, msgX, my, msgW, fmt.Sprintf("%s@%s (%s · %s)", mark, c.SuggestedAlias, c.AgentID, c.Kind), st)
			my++
		}
		return
	}
	if len(detail.Members) > 0 && my < r.Y+r.H {
		memCap := min(len(detail.Members), max(2, bodyH/3))
		memHdr := "Members:"
		if focusMembers {
			memHdr = "Members [focused · x:remove]:"
		}
		drawClippedText(scr, msgX, my, msgW, memHdr, th.Info)
		my++
		for i := 0; i < memCap && my < r.Y+r.H; i++ {
			mem := detail.Members[i]
			mark, st := "  ", th.Muted
			if focusMembers && i == memSel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(scr, msgX, my, msgW, fmt.Sprintf("%s@%s (%s · %s %s)", mark, mem.Alias, mem.AgentID, mem.Status, mem.PaneRef), st)
			my++
		}
	}
	msgs := detail.Messages
	avail := r.Y + r.H - my
	start := 0
	if len(msgs) > avail && avail > 0 {
		start = len(msgs) - avail
	}
	for _, m := range msgs[start:] {
		if my >= r.Y+r.H {
			break
		}
		drawClippedText(scr, msgX, my, msgW, fmt.Sprintf("@%s: %s", m.SenderAlias, oneLinePreview(m.Body, msgW-len(m.SenderAlias)-3)), th.Base)
		my++
	}
}
