package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

// groupsViewController holds client-isolated state for group member management.
type groupsViewController struct {
	includeArchived   bool
	focusMembers      bool
	selectedMemberIdx int
	candidates        []appport.GroupCandidate
	showingCandidates bool
}

func (a *App) groupMembersPort() appport.GroupMemberPort {
	if a.client.GroupMembers != nil {
		return a.client.GroupMembers
	}
	if mp, ok := a.client.Groups.(appport.GroupMemberPort); ok {
		return mp
	}
	return nil
}

// RefreshInbox loads shared inbox messages via appport.InboxPort.
func (a *App) RefreshInbox(ctx context.Context) error {
	if a.client.Inbox == nil {
		return nil
	}
	res, err := a.client.Inbox.ListInbox(ctx, appport.InboxListRequest{
		AllWorkspaces: true,
		Limit:         100,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.inbox = res
	if a.view.SelectedInboxIdx >= len(res.Messages) {
		a.view.SelectedInboxIdx = max(0, len(res.Messages)-1)
	}
	a.mu.Unlock()
	return nil
}

// AckSelectedInbox marks the currently selected inbox message as read.
func (a *App) AckSelectedInbox(ctx context.Context) error {
	if a.client.Inbox == nil {
		return appport.NewError(appport.CodeUnavailable, "inbox port unavailable")
	}
	a.mu.RLock()
	idx := a.view.SelectedInboxIdx
	msgs := a.inbox.Messages
	a.mu.RUnlock()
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
	if _, err := a.client.Inbox.AckInbox(ctx, req); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked("Marked inbox message read")
	a.mu.Unlock()
	return a.RefreshInbox(ctx)
}

// RefreshGroups loads project groups and the selected group's recent messages via appport.GroupPort.
func (a *App) RefreshGroups(ctx context.Context) error {
	if a.client.Groups == nil {
		return nil
	}
	a.mu.RLock()
	includeArchived := a.groupCtrl.includeArchived
	a.mu.RUnlock()

	listed, err := a.client.Groups.ListGroups(ctx, includeArchived)
	if err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.groups = listed.Groups
	if len(listed.Groups) == 0 {
		a.view.SelectedGroupIdx = 0
		a.groupDetail = appport.GroupDetailResult{}
		a.groupCtrl.selectedMemberIdx = 0
		a.mu.Unlock()
		return nil
	}
	if a.view.SelectedGroupIdx >= len(listed.Groups) {
		a.view.SelectedGroupIdx = len(listed.Groups) - 1
	}
	a.mu.Unlock()

	a.loadSelectedGroupDetail(ctx)
	return nil
}

func (a *App) selectedGroupID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	idx := a.view.SelectedGroupIdx
	if idx >= 0 && idx < len(a.groups) {
		return a.groups[idx].ID
	}
	return ""
}

func (a *App) loadSelectedGroupDetail(ctx context.Context) {
	if a.client.Groups == nil {
		return
	}
	groupID := a.selectedGroupID()
	if groupID == "" {
		a.mu.Lock()
		a.groupDetail = appport.GroupDetailResult{}
		a.groupCtrl.selectedMemberIdx = 0
		a.mu.Unlock()
		return
	}
	detail, err := a.client.Groups.GetGroup(ctx, groupID, 40)
	if err != nil {
		a.setError(err)
		return
	}
	a.mu.Lock()
	if a.view.SelectedGroupIdx >= 0 && a.view.SelectedGroupIdx < len(a.groups) && a.groups[a.view.SelectedGroupIdx].ID == groupID {
		a.groupDetail = detail
		if a.groupCtrl.selectedMemberIdx >= len(detail.Members) {
			a.groupCtrl.selectedMemberIdx = max(0, len(detail.Members)-1)
		}
	}
	a.mu.Unlock()
}

// GroupDetail returns a thread-safe copy of the currently loaded group detail.
func (a *App) GroupDetail() appport.GroupDetailResult {
	a.mu.RLock()
	defer a.mu.RUnlock()
	cp := a.groupDetail
	cp.Members = append([]appport.GroupMemberSummary(nil), cp.Members...)
	cp.Messages = append([]appport.GroupMessageSummary(nil), cp.Messages...)
	return cp
}

// PostSelectedGroupMessage posts body to the currently selected group channel.
func (a *App) PostSelectedGroupMessage(ctx context.Context, body string) error {
	if a.client.Groups == nil {
		return appport.NewError(appport.CodeUnavailable, "group port unavailable")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	groupID := a.selectedGroupID()
	if groupID == "" {
		err := appport.NewError(appport.CodeNotFound, "no group selected")
		a.setError(err)
		return err
	}
	if _, err := a.client.Groups.PostGroupMessage(ctx, appport.GroupPostRequest{
		Group: groupID,
		Body:  body,
	}); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked("Posted message to group")
	a.mu.Unlock()
	return a.RefreshGroups(ctx)
}

// RefreshGroupCandidates loads discoverable agent candidates eligible to join the selected group.
func (a *App) RefreshGroupCandidates(ctx context.Context) ([]appport.GroupCandidate, error) {
	mp := a.groupMembersPort()
	if mp == nil {
		return nil, appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	groupID := a.selectedGroupID()
	if groupID == "" {
		return nil, appport.NewError(appport.CodeNotFound, "no group selected")
	}
	cands, err := mp.ListGroupCandidates(ctx, groupID)
	if err != nil {
		a.setError(err)
		return nil, err
	}
	a.mu.Lock()
	a.groupCtrl.candidates = cands
	a.groupCtrl.showingCandidates = true
	a.groupCtrl.focusMembers = true
	a.groupCtrl.selectedMemberIdx = 0
	a.lastErr = ""
	a.mu.Unlock()
	return cands, nil
}

// AddMemberToSelectedGroup adds or attaches a member to the currently selected group.
func (a *App) AddMemberToSelectedGroup(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	mp := a.groupMembersPort()
	if mp == nil {
		return appport.GroupMemberSummary{}, appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	if req.Group == "" {
		req.Group = a.selectedGroupID()
	}
	if req.Group == "" {
		return appport.GroupMemberSummary{}, appport.NewError(appport.CodeNotFound, "no group selected")
	}
	mem, err := mp.AddGroupMember(ctx, req)
	if err != nil {
		a.setError(err)
		return appport.GroupMemberSummary{}, err
	}
	a.mu.Lock()
	a.groupCtrl.showingCandidates = false
	a.lastErr = ""
	a.setToastLocked("Added @" + mem.Alias + " to group")
	a.mu.Unlock()
	_ = a.RefreshGroups(ctx)
	return mem, nil
}

// RemoveSelectedGroupMember removes the currently highlighted member from the selected group.
func (a *App) RemoveSelectedGroupMember(ctx context.Context, closePane bool) error {
	mp := a.groupMembersPort()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	a.mu.RLock()
	groupID := a.groupDetail.Group.ID
	idx := a.groupCtrl.selectedMemberIdx
	members := a.groupDetail.Members
	a.mu.RUnlock()
	if groupID == "" || idx < 0 || idx >= len(members) {
		return appport.NewError(appport.CodeNotFound, "no group member selected")
	}
	alias := members[idx].Alias
	if _, err := mp.RemoveGroupMember(ctx, appport.GroupRemoveMemberRequest{
		Group:     groupID,
		Alias:     alias,
		ClosePane: closePane,
	}); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Removed @" + alias + " from group")
	return a.RefreshGroups(ctx)
}

// UpdateSelectedGroupTopic edits the selected group's topic.
func (a *App) UpdateSelectedGroupTopic(ctx context.Context, topic string) error {
	mp := a.groupMembersPort()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	groupID := a.selectedGroupID()
	if groupID == "" {
		return appport.NewError(appport.CodeNotFound, "no group selected")
	}
	if _, err := mp.UpdateGroupTopic(ctx, groupID, topic); err != nil {
		a.setError(err)
		return err
	}
	a.setNotice("Updated group topic")
	return a.RefreshGroups(ctx)
}

// ToggleArchiveSelectedGroup archives or unarchives the currently selected group.
func (a *App) ToggleArchiveSelectedGroup(ctx context.Context) error {
	mp := a.groupMembersPort()
	if mp == nil {
		return appport.NewError(appport.CodeUnavailable, "group member port unavailable")
	}
	a.mu.RLock()
	idx := a.view.SelectedGroupIdx
	if idx < 0 || idx >= len(a.groups) {
		a.mu.RUnlock()
		return appport.NewError(appport.CodeNotFound, "no group selected")
	}
	g := a.groups[idx]
	a.mu.RUnlock()
	nextArchive := !g.Archived
	if _, err := mp.ArchiveGroup(ctx, g.ID, nextArchive); err != nil {
		a.setError(err)
		return err
	}
	if nextArchive {
		a.setNotice("Archived #" + g.Name)
	} else {
		a.setNotice("Unarchived #" + g.Name)
	}
	return a.RefreshGroups(ctx)
}

func (a *App) handleGroupsEnter(ctx context.Context) {
	a.mu.RLock()
	showingCands := a.groupCtrl.showingCandidates
	idx := a.groupCtrl.selectedMemberIdx
	cands := a.groupCtrl.candidates
	groupID := a.groupDetail.Group.ID
	a.mu.RUnlock()
	if !showingCands || groupID == "" || idx < 0 || idx >= len(cands) {
		return
	}
	cand := cands[idx]
	_, _ = a.AddMemberToSelectedGroup(ctx, appport.GroupAddMemberRequest{
		Group:           groupID,
		AgentID:         cand.AgentID,
		Pane:            cand.PaneUID,
		Alias:           cand.SuggestedAlias,
		AutoSuffixAlias: true,
	})
}

func (a *App) toggleGroupsFocus() {
	a.mu.Lock()
	if a.groupCtrl.showingCandidates {
		a.groupCtrl.showingCandidates = false
	} else {
		a.groupCtrl.focusMembers = !a.groupCtrl.focusMembers
	}
	a.mu.Unlock()
}

func (a *App) handleGroupsKey(ctx context.Context, str string) bool {
	switch str {
	case "c":
		a.openPrompt("create_group", "New Group Name", promptBinding{})
		return true
	case "p":
		a.openPrompt("post_group", "Message to Group", promptBinding{})
		return true
	case "t":
		a.openPrompt("group_topic", "Update Group Topic", promptBinding{})
		return true
	case "a":
		if _, err := a.RefreshGroupCandidates(ctx); err != nil {
			a.openPrompt("group_add_member", "Add Member (agentId or alias=agentId)", promptBinding{})
		}
		return true
	case "x":
		_ = a.RemoveSelectedGroupMember(ctx, false)
		return true
	case "A":
		_ = a.ToggleArchiveSelectedGroup(ctx)
		return true
	case "H":
		a.mu.Lock()
		a.groupCtrl.includeArchived = !a.groupCtrl.includeArchived
		a.mu.Unlock()
		_ = a.RefreshGroups(ctx)
		return true
	case "S":
		if gid := a.selectedGroupID(); gid != "" && a.client.Groups != nil {
			if n, err := a.client.Groups.StopGroup(ctx, gid); err != nil {
				a.setError(err)
			} else {
				a.setNotice(fmt.Sprintf("Stopped %d active group dispatch(es)", n))
			}
		}
		return true
	case "w":
		if gid := a.selectedGroupID(); gid != "" {
			if mp := a.groupMembersPort(); mp != nil {
				if res, err := mp.WakeGroupMembers(ctx, gid, nil); err != nil {
					a.setError(err)
				} else {
					a.setNotice(fmt.Sprintf("Woke %d member(s)", len(res.Woken)))
					_ = a.RefreshGroups(ctx)
				}
			}
		}
		return true
	case "r":
		_ = a.RefreshGroups(ctx)
		return true
	}
	return false
}

func (a *App) moveGroupsSelection(ctx context.Context, delta int) {
	groupChanged := false
	a.mu.Lock()
	if a.groupCtrl.focusMembers {
		n := len(a.groupDetail.Members)
		if a.groupCtrl.showingCandidates {
			n = len(a.groupCtrl.candidates)
		}
		if n > 0 {
			a.groupCtrl.selectedMemberIdx = max(0, min(n-1, a.groupCtrl.selectedMemberIdx+delta))
		}
	} else if n := len(a.groups); n > 0 {
		next := max(0, min(n-1, a.view.SelectedGroupIdx+delta))
		if next != a.view.SelectedGroupIdx {
			a.view.SelectedGroupIdx = next
			a.groupCtrl.selectedMemberIdx = 0
			a.groupCtrl.showingCandidates = false
			groupChanged = true
		}
	}
	a.mu.Unlock()
	if groupChanged {
		a.loadSelectedGroupDetail(ctx)
	}
}

func (a *App) drawInboxInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	box := a.inbox
	sel := a.view.SelectedInboxIdx
	th := a.theme
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Inbox (%d total · %d unread) — ↑/↓:select  a:ack  r:refresh", box.Total, box.Unread)
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	if len(box.Messages) == 0 {
		drawClippedText(a.screen, r.X, r.Y+1, r.W, "(no inbox messages)", th.Muted)
		return
	}
	bodyH := r.H - 1
	start := max(0, sel-(bodyH/2))
	if start+bodyH > len(box.Messages) {
		start = max(0, len(box.Messages)-bodyH)
	}
	y := r.Y + 1
	for i := start; i < len(box.Messages) && y < r.Y+r.H; i++ {
		m := box.Messages[i]
		mark := "  "
		st := th.Base
		if i == sel {
			mark = "> "
			st = th.Selected
		}
		id := m.Code
		if id == "" {
			id = fmt.Sprintf("M%03d", m.ID)
		}
		summary := m.Title
		if summary == "" {
			summary = oneLinePreview(m.Body, r.W-30)
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s [%s -> %s] (%s) %s", mark, id, m.From, m.To, m.Kind, summary), st)
		y++
	}
}

func (a *App) drawGroupsInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.RLock()
	groups := a.groups
	sel := a.view.SelectedGroupIdx
	detail := a.groupDetail
	focusMembers := a.groupCtrl.focusMembers
	memSel := a.groupCtrl.selectedMemberIdx
	showingCands := a.groupCtrl.showingCandidates
	cands := append([]appport.GroupCandidate(nil), a.groupCtrl.candidates...)
	th := a.theme
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	hdr := fmt.Sprintf("Groups (%d) — ↑/↓:select  Tab:members  p:post  c:create  a:add  x:remove  t:topic  A:archive  r:refresh", len(groups))
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	if len(groups) == 0 {
		drawClippedText(a.screen, r.X, r.Y+1, r.W, "(no groups; press 'c' to create one)", th.Muted)
		return
	}
	listW := max(22, r.W*26/100)
	if r.W < 52 {
		listW = r.W
	}
	bodyH := r.H - 1
	listStart := max(0, sel-(bodyH/2))
	if listStart+bodyH > len(groups) {
		listStart = max(0, len(groups)-bodyH)
	}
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
		drawClippedText(a.screen, r.X, y, listW, fmt.Sprintf("%s#%s (%d)%s", mark, g.Name, g.MemberCount, arch), st)
		y++
	}
	if r.W < 52 {
		return
	}
	for sepY := r.Y + 1; sepY < r.Y+r.H; sepY++ {
		a.screen.Put(r.X+listW, sepY, "│", th.Divider)
	}
	msgX := r.X + listW + 1
	msgW := r.W - listW - 1
	my := r.Y + 1
	if detail.Group.ID != "" {
		drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("#%s · %s (%d members)", detail.Group.Name, detail.Group.Topic, len(detail.Members)), th.TitleActive)
		my++
	}
	if showingCands {
		drawClippedText(a.screen, msgX, my, msgW, "Add Member Candidates (Enter:add · Tab:close):", th.Info)
		my++
		for i, c := range cands {
			if my >= r.Y+r.H {
				break
			}
			mark, st := "  ", th.Base
			if i == memSel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("%s@%s (%s · %s)", mark, c.SuggestedAlias, c.AgentID, c.Kind), st)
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
		drawClippedText(a.screen, msgX, my, msgW, memHdr, th.Info)
		my++
		for i := 0; i < memCap && my < r.Y+r.H; i++ {
			mem := detail.Members[i]
			mark, st := "  ", th.Muted
			if focusMembers && i == memSel {
				mark, st = "> ", th.Selected
			}
			drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("%s@%s (%s · %s %s)", mark, mem.Alias, mem.AgentID, mem.Status, mem.PaneRef), st)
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
		drawClippedText(a.screen, msgX, my, msgW, fmt.Sprintf("@%s: %s", m.SenderAlias, oneLinePreview(m.Body, msgW-len(m.SenderAlias)-3)), th.Base)
		my++
	}
}
