package group

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.activeModal != modalNone {
		return m.handleModalKey(ev, ctx)
	}
	name := kit.NormalizeKey(ev)

	if m.focus == focusComposer {
		return m.handleComposerKey(ev, name, ctx)
	}
	if m.focus == focusMembers {
		return m.handleMembersKey(name, ctx)
	}
	return m.handleTimelineKey(name, ctx)
}

func (m *Model) handleComposerKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	if m.popupOpen {
		switch name {
		case "escape":
			m.popupOpen = false
			return nil
		case "up", "ctrl+p":
			if len(m.popupItems) > 0 {
				m.popupSelected = (m.popupSelected - 1 + len(m.popupItems)) % len(m.popupItems)
			}
			return nil
		case "down", "ctrl+n":
			if len(m.popupItems) > 0 {
				m.popupSelected = (m.popupSelected + 1) % len(m.popupItems)
			}
			return nil
		case "tab":
			if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
				m.composer.ApplyTrigger(m.popupItems[m.popupSelected].insert)
				m.popupOpen = false
				return nil
			}
		case "enter":
			if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
				if m.popupKind == '@' {
					m.composer.ApplyTrigger(m.popupItems[m.popupSelected].insert)
					m.popupOpen = false
					return nil
				}
				if m.popupKind == '/' {
					cur := strings.TrimSpace(m.composer.FullText())
					ins := strings.TrimSpace(m.popupItems[m.popupSelected].insert)
					if !strings.EqualFold(cur, ins) && !strings.ContainsRune(cur, ' ') {
						m.composer.ApplyTrigger(m.popupItems[m.popupSelected].insert)
						m.popupOpen = false
						return nil
					}
				}
			}
		}
	}

	switch name {
	case "escape":
		if m.popupOpen {
			m.popupOpen = false
			return nil
		}
		if m.replyToCode != "" {
			m.replyToCode = ""
			return nil
		}
		m.focus = focusTimeline
		m.composer.Focused = false
		return nil
	case "ctrl+c":
		if !m.composer.Empty() {
			m.composer.Clear()
			m.popupOpen = false
			return nil
		}
		if m.activeGroupID != "" {
			return m.stopGroupCmd(m.activeGroupID)
		}
		return nil
	case "ctrl+e":
		m.toggleMembersRail()
		return nil
	case "pageup":
		m.followBottom = false
		m.timelineScroll = max(0, m.timelineScroll-max(1, m.lastHeight/2))
		return nil
	case "pagedown":
		m.timelineScroll += max(1, m.lastHeight/2)
		return nil
	}

	act := m.composer.HandleKey(ev)
	if act.Submitted {
		m.popupOpen = false
		return m.submitComposerText(act.Text, ctx)
	}
	if act.Changed || act.Handled {
		m.syncTriggers()
	}
	return nil
}

func (m *Model) handleTimelineKey(name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "i", "escape":
		if m.filterSender != "" || m.searchQuery != "" {
			m.filterSender = ""
			m.searchQuery = ""
			m.rebuildFiltered()
			if name == "escape" {
				return nil
			}
		}
		m.focus = focusComposer
		m.composer.Focused = true
	case "tab":
		if m.showMembersRail(ctx.Width) {
			m.focus = focusMembers
		} else {
			m.focus = focusComposer
			m.composer.Focused = true
		}
	case "j", "down":
		m.followBottom = false
		m.timelineScroll++
		if m.selectedMsg < len(m.filtered)-1 {
			m.selectedMsg++
		}
	case "k", "up":
		m.followBottom = false
		m.timelineScroll = max(0, m.timelineScroll-1)
		if m.selectedMsg > 0 {
			m.selectedMsg--
		}
	case "pageup", "ctrl+u":
		m.followBottom = false
		m.timelineScroll = max(0, m.timelineScroll-max(1, m.lastHeight/2))
	case "pagedown", "ctrl+d":
		m.timelineScroll += max(1, m.lastHeight/2)
	case "home":
		m.followBottom = false
		m.timelineScroll = 0
		if len(m.filtered) > 0 {
			m.selectedMsg = 0
		}
	case "g":
		m.openSwitchGroupPicker()
	case "end", "G", "shift+g":
		m.followBottom = true
		if len(m.filtered) > 0 {
			m.selectedMsg = len(m.filtered) - 1
		}
	case "r":
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) {
			m.replyToCode = m.filtered[m.selectedMsg].Code
			m.focus = focusComposer
			m.composer.Focused = true
		}
	case "a":
		return m.openAddMemberPickerCmd(ctx)
	case "n":
		m.openCreateGroupModal()
	case "w":
		if m.activeGroupID != "" {
			return m.wakeMembersCmd(m.activeGroupID, nil)
		}
	case "m":
		m.toggleMembersRail()
	case "y":
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) && ctx.CopyText != nil {
			ctx.CopyText(m.filtered[m.selectedMsg].Body)
			m.setNotice(kit.ToneSuccess, "Copied message", ctx)
		}
	case "/":
		m.focus = focusComposer
		m.composer.Focused = true
		m.composer.SetValue("/search ")
		m.syncTriggers()
	case "ctrl+r":
		if m.activeGroupID != "" {
			return runtime.Batch(m.loadGroupsCmd(), m.loadDetailCmd(m.activeGroupID))
		}
		return m.loadGroupsCmd()
	}
	return nil
}

func (m *Model) handleMembersKey(name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "escape", "left", "h":
		m.focus = focusTimeline
	case "tab":
		m.focus = focusComposer
		m.composer.Focused = true
	case "i":
		m.focus = focusComposer
		m.composer.Focused = true
	case "j", "down":
		m.memberList.SelectNext()
	case "k", "up":
		m.memberList.SelectPrev()
	case "enter", "o":
		if mem, ok := m.selectedMember(); ok {
			target := mem.PaneUID
			if target == "" {
				target = mem.PaneRef
			}
			if target != "" && ctx.FocusPane != nil {
				ctx.FocusPane(target)
			} else {
				m.focus = focusComposer
				m.composer.Focused = true
				m.composer.Insert("@" + mem.Alias + " ")
			}
		}
	case "@":
		if mem, ok := m.selectedMember(); ok {
			m.focus = focusComposer
			m.composer.Focused = true
			m.composer.Insert("@" + mem.Alias + " ")
		}
	case "a":
		return m.openAddMemberPickerCmd(ctx)
	case "w":
		if mem, ok := m.selectedMember(); ok && m.activeGroupID != "" {
			return m.wakeMembersCmd(m.activeGroupID, []string{mem.Alias})
		}
	case "H", "shift+h":
		if mem, ok := m.selectedMember(); ok && m.activeGroupID != "" {
			return m.hideMembersCmd(m.activeGroupID, []string{mem.Alias})
		}
	case "d", "delete":
		if mem, ok := m.selectedMember(); ok && m.activeGroupID != "" {
			return m.removeMemberCmd(m.activeGroupID, mem.Alias)
		}
	}
	return nil
}

func (m *Model) selectedMember() (appport.GroupMemberSummary, bool) {
	idx := m.memberList.Selection
	if idx < 0 || idx >= len(m.members) {
		return appport.GroupMemberSummary{}, false
	}
	return m.members[idx], true
}

func (m *Model) toggleMembersRail() {
	if m.showMembersRail(m.lastWidth) {
		m.membersPref = -1
		if m.focus == focusMembers {
			m.focus = focusTimeline
		}
	} else {
		m.membersPref = 1
	}
}

func (m *Model) openSwitchGroupPicker() {
	p := kit.NewFuzzyPicker(m.paneUID+":switch", "Switch Group")
	items := make([]kit.PickerItem, 0, len(m.groups)+1)
	for _, g := range m.groups {
		sub := fmt.Sprintf("%d members · %d msgs", g.MemberCount, g.MsgCount)
		if g.Topic != "" {
			sub = g.Topic + " · " + sub
		}
		items = append(items, kit.PickerItem{
			ID:       g.ID,
			Title:    "#" + g.Name,
			Detail:   sub,
			Category: "Group",
			Data:     g.ID,
		})
	}
	items = append(items, kit.PickerItem{
		ID:       "__new__",
		Title:    "+ Create New Group…",
		Category: "Action",
	})
	p.SetItems(items)
	m.picker = p
	m.activeModal = modalSwitchGroup
}

func (m *Model) openCreateGroupModal() {
	fm := kit.NewFormModal(m.paneUID+":create", "New Group")
	fm.Open("Create Group", "Create", []kit.FormField{
		{ID: "name", Label: "Group Name", Kind: kit.FieldText, Required: true, Placeholder: "e.g. architecture, review-squad"},
		{ID: "topic", Label: "Topic (optional)", Kind: kit.FieldText, Placeholder: "Goal or context for this room"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalCreateGroup
}

func (m *Model) openEditTopicModal() {
	fm := kit.NewFormModal(m.paneUID+":topic", "Edit Group Topic")
	fm.Open("Edit Group Topic", "Save", []kit.FormField{
		{ID: "topic", Label: "Topic", Kind: kit.FieldText, Value: m.activeGroup.Topic, Placeholder: "Describe room focus"},
	}, nil)
	m.formModal = fm
	m.activeModal = modalEditTopic
}

func (m *Model) openAddMemberPickerCmd(ctx pane.Context) runtime.Cmd {
	if m.activeGroupID == "" {
		m.setNotice(kit.ToneWarning, "Create or select a group first", ctx)
		return nil
	}
	if m.membersPort == nil {
		m.setNotice(kit.ToneError, "Group member port unavailable", ctx)
		return nil
	}
	p := kit.NewFuzzyPicker(m.paneUID+":add_member", "Add Member to #"+m.activeGroup.Name)
	p.Placeholder = "Loading available agents…"
	m.picker = p
	m.activeModal = modalAddMember
	return m.listCandidatesCmd(m.activeGroupID)
}

func (m *Model) handleCandidatesLoaded(msg groupCandidatesLoadedMsg, ctx pane.Context) {
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Candidates load failed: "+msg.err.Error(), ctx)
		m.activeModal = modalNone
		m.picker = nil
		return
	}
	m.candidates = msg.cands
	if m.activeModal != modalAddMember || m.picker == nil {
		return
	}
	items := make([]kit.PickerItem, 0, len(msg.cands))
	for _, c := range msg.cands {
		if c.Unavailable != "" {
			continue
		}
		sub := c.AgentID
		if c.PaneRef != "" {
			sub += " · " + c.PaneRef
		}
		if c.AlreadyInGroup != "" {
			sub += " (already in group)"
		}
		items = append(items, kit.PickerItem{
			ID:       c.AgentID + ":" + c.PaneUID,
			Title:    c.DisplayName + " (@" + c.SuggestedAlias + ")",
			Detail:   sub,
			Category: c.Kind,
			Data:     c,
		})
	}
	m.picker.Placeholder = "Select agent to add…"
	m.picker.SetItems(items)
}

func (m *Model) handleModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	switch m.activeModal {
	case modalSwitchGroup, modalAddMember:
		if m.picker == nil {
			m.activeModal = modalNone
			return nil
		}
		act := m.picker.HandleKey(ev)
		return m.finishPickerAction(act, ctx)
	case modalCreateGroup, modalEditTopic:
		if m.formModal == nil {
			m.activeModal = modalNone
			return nil
		}
		res := m.formModal.HandleKey(ev)
		return m.finishFormResult(res)
	case modalConfirmClear, modalConfirmDelete:
		if m.confirmModal == nil {
			m.activeModal = modalNone
			return nil
		}
		res := m.confirmModal.HandleKey(ev)
		return m.finishConfirmResult(res)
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
	if mode == modalSwitchGroup {
		if act.Item.ID == "__new__" {
			m.openCreateGroupModal()
			return nil
		}
		if id, ok := act.Item.Data.(string); ok && id != "" {
			m.activeGroupID = id
			m.followBottom = true
			return m.loadDetailCmd(id)
		}
	}
	if mode == modalAddMember {
		if cand, ok := act.Item.Data.(appport.GroupCandidate); ok && m.activeGroupID != "" {
			return m.addMemberCmd(appport.GroupAddMemberRequest{
				Group:           m.activeGroupID,
				AgentID:         cand.AgentID,
				Pane:            cand.PaneUID,
				Alias:           cand.SuggestedAlias,
				AutoSuffixAlias: true,
			})
		}
	}
	return nil
}

func (m *Model) finishFormResult(res kit.FormResult) runtime.Cmd {
	if res.Canceled {
		m.activeModal = modalNone
		m.formModal = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	mode := m.activeModal
	m.activeModal = modalNone
	m.formModal = nil
	if mode == modalCreateGroup {
		name := strings.TrimSpace(res.Values["name"])
		if name == "" {
			return nil
		}
		return m.createGroupCmd(appport.GroupCreateRequest{
			Name:        name,
			Topic:       strings.TrimSpace(res.Values["topic"]),
			WorkspaceID: m.workspaceID,
		})
	}
	if mode == modalEditTopic && m.activeGroupID != "" {
		return m.updateTopicCmd(m.activeGroupID, strings.TrimSpace(res.Values["topic"]))
	}
	return nil
}

func (m *Model) finishConfirmResult(res kit.ConfirmResult) runtime.Cmd {
	if res.Canceled {
		m.activeModal = modalNone
		m.confirmModal = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	mode := m.activeModal
	m.activeModal = modalNone
	m.confirmModal = nil
	if mode == modalConfirmClear && res.OptionID == "clear" && m.activeGroupID != "" {
		return m.clearGroupCmd(m.activeGroupID)
	}
	if mode == modalConfirmDelete && res.OptionID == "delete" && m.activeGroupID != "" {
		return m.deleteGroupCmd(m.activeGroupID)
	}
	return nil
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if m.activeModal != modalNone {
		switch m.activeModal {
		case modalSwitchGroup, modalAddMember:
			if m.picker != nil {
				return m.finishPickerAction(m.picker.HandleMouse(ev, m.hits), ctx)
			}
		case modalCreateGroup, modalEditTopic:
			if m.formModal != nil {
				return m.finishFormResult(m.formModal.HandleMouse(ev, m.hits))
			}
		case modalConfirmClear, modalConfirmDelete:
			if m.confirmModal != nil {
				return m.finishConfirmResult(m.confirmModal.HandleMouse(ev, m.hits))
			}
		}
		return nil
	}
	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	x, y := ev.Position()

	if btns&tcell.WheelUp != 0 {
		if m.timelineRect.Contains(x, y) {
			m.followBottom = false
			m.timelineScroll = max(0, m.timelineScroll-3)
			return nil
		}
	}
	if btns&tcell.WheelDown != 0 {
		if m.timelineRect.Contains(x, y) {
			m.timelineScroll += 3
			return nil
		}
	}

	if m.showMembersRail(ctx.Width) && (primaryPressed || btns&(tcell.WheelUp|tcell.WheelDown) != 0) {
		if handled, idx := m.memberList.HandleMouse(ev, m.hits); handled {
			m.focus = focusMembers
			m.composer.Focused = false
			if primaryPressed && idx >= 0 && idx < len(m.members) {
				mem := m.members[idx]
				target := mem.PaneUID
				if target == "" {
					target = mem.PaneRef
				}
				if target != "" && ctx.FocusPane != nil {
					ctx.FocusPane(target)
				}
			}
			return nil
		}
	}

	if !primaryPressed {
		return nil
	}
	if m.composerRect.Contains(x, y) {
		m.focus = focusComposer
		m.composer.Focused = true
		m.composer.HandleMouse(ev, m.hits)
		return nil
	}
	if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton {
		switch target.ID {
		case m.btnID("switch"):
			m.openSwitchGroupPicker()
		case m.btnID("new"):
			m.openCreateGroupModal()
		case m.btnID("add_member"):
			return m.openAddMemberPickerCmd(ctx)
		case m.btnID("wake"):
			if m.activeGroupID != "" {
				return m.wakeMembersCmd(m.activeGroupID, nil)
			}
		case m.btnID("stop"):
			if m.activeGroupID != "" {
				return m.stopGroupCmd(m.activeGroupID)
			}
		case m.btnID("members"):
			m.toggleMembersRail()
		}
		if idx, ok := target.Data.(int); ok && m.popupOpen && idx >= 0 && idx < len(m.popupItems) {
			m.composer.ApplyTrigger(m.popupItems[idx].insert)
			m.popupOpen = false
		}
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "group"
	}
	return prefix + ":btn:" + name
}
