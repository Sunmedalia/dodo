package group

import (
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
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
		return m.handleMembersKey(ev, name, ctx)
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
				it := m.popupItems[m.popupSelected]
				if it.filePath != "" {
					m.recordMRUFile(it.filePath, ctx)
				}
				m.composer.ApplyTrigger(it.insert)
				m.popupOpen = false
				return nil
			}
		case "enter":
			if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
				it := m.popupItems[m.popupSelected]
				if m.popupKind == '@' {
					return m.acceptPopupItem(it, ctx)
				}
				if m.popupKind == '/' {
					cur := strings.TrimSpace(m.composer.FullText())
					ins := strings.TrimSpace(it.insert)
					if strings.EqualFold(cur, ins) && it.directRun {
						m.popupOpen = false
						m.composer.Clear()
						return m.executeSlashCommand(cur, ctx)
					}
					if !strings.EqualFold(cur, ins) && !strings.ContainsRune(cur, ' ') {
						return m.acceptPopupItem(it, ctx)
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
			return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, "")
		}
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
		return m.syncTriggersCmd()
	}
	return nil
}

func (m *Model) handleTimelineKey(name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "i":
		m.focus = focusComposer
		m.composer.Focused = true
	case "escape":
		if m.focusedRoundRef != "" || m.scope != scopeAll || m.filterSender != "" || m.searchQuery != "" {
			m.focusedRoundRef = ""
			m.focusedRound = nil
			m.scope = scopeAll
			m.filterSender = ""
			m.searchQuery = ""
			m.rebuildFiltered()
			return nil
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
		if m.selectedMsg < len(m.filtered)-1 {
			m.selectedMsg++
			m.ensureSelVisible = true
		} else {
			m.timelineScroll++
		}
	case "k", "up":
		m.followBottom = false
		if m.selectedMsg > 0 {
			m.selectedMsg--
			m.ensureSelVisible = true
		} else {
			if m.timelineScroll == 0 && m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 {
				return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
			}
			m.timelineScroll = max(0, m.timelineScroll-1)
		}
	case "pageup", "ctrl+u":
		m.followBottom = false
		if m.timelineScroll == 0 && m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 {
			return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
		}
		m.timelineScroll = max(0, m.timelineScroll-max(1, m.lastHeight/2))
	case "pagedown", "ctrl+d":
		m.timelineScroll += max(1, m.lastHeight/2)
	case "home":
		m.followBottom = false
		m.timelineScroll = 0
		if len(m.filtered) > 0 {
			m.selectedMsg = 0
		}
	case "enter":
		if m.timelineScroll == 0 && m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 && m.selectedMsg <= 0 {
			return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
		}
		m.focus = focusComposer
		m.composer.Focused = true
	case "f":
		return m.applyFilterArg("", ctx)
	case "g", "s":
		m.openSwitchGroupPicker()
	case "p":
		m.openPolicyModal(ctx)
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
		m.openCreateGroupModal("")
	case "w":
		if m.activeGroupID != "" {
			return m.wakeMembersCmd(m.activeGroupID, nil, nil)
		}
	case "m":
		return m.openManageMembersTab(ctx)
	case "]":
		m.toggleMembersRail()
	case "y":
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) && ctx.CopyText != nil {
			ctx.CopyText(m.filtered[m.selectedMsg].Body)
			m.setNotice(kit.ToneSuccess, "Copied message", ctx)
		}
	case "/":
		return m.openSearchModalCmd("")
	case "ctrl+r":
		if m.activeGroupID != "" {
			return runtime.Batch(m.loadGroupsCmd(), m.loadDetailCmd(m.activeGroupID), m.loadLiveStateCmd(m.activeGroupID))
		}
		return m.loadGroupsCmd()
	}
	return nil
}

func (m *Model) handleMembersKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	list := m.filteredRailMembers()
	if m.railTab == railTabManage && m.railFilterFocus {
		switch name {
		case "escape":
			if m.railFilter != "" {
				m.railFilter = ""
				m.memberList.SetCount(len(m.filteredRailMembers()))
				return nil
			}
			m.railFilterFocus = false
			return nil
		case "tab":
			m.railFilterFocus = false
			return nil
		case "backspace":
			rs := []rune(m.railFilter)
			if len(rs) > 0 {
				m.railFilter = string(rs[:len(rs)-1])
				m.memberList.SetCount(len(m.filteredRailMembers()))
			}
			return nil
		case "up", "down":
			if name == "up" {
				m.memberList.SelectPrev()
			} else {
				m.memberList.SelectNext()
			}
			return nil
		case "enter":
			if mem, ok := m.selectedMember(); ok {
				m.railFilterFocus = false
				m.openMemberContextMenu(mem, m.membersRect.X+2, m.membersRect.Y+4)
				return nil
			}
			return m.openAddMemberPickerCmd(ctx)
		case "ctrl+n":
			m.railFilterFocus = false
			return m.openAddMemberPickerCmd(ctx)
		default:
			if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&tcell.ModCtrl == 0 && ev.Modifiers()&tcell.ModAlt == 0 {
				m.railFilter += ev.Str()
				m.memberList.SetCount(len(m.filteredRailMembers()))
				return nil
			}
		}
		return nil
	}

	switch name {
	case "escape", "left", "h":
		m.focus = focusTimeline
	case "tab", "i":
		m.focus = focusComposer
		m.composer.Focused = true
	case "j", "down":
		if len(list) > 0 {
			m.memberList.SetCount(len(list))
			m.memberList.SelectNext()
		}
	case "k", "up":
		if len(list) > 0 {
			m.memberList.SetCount(len(list))
			m.memberList.SelectPrev()
		}
	case "/":
		if m.railTab == railTabManage {
			m.railFilterFocus = true
		}
	case "m":
		if m.railTab == railTabMembers {
			m.railTab = railTabManage
		} else {
			m.railTab = railTabMembers
			m.railFilterFocus = false
		}
		m.memberList.SetCount(len(m.filteredRailMembers()))
	case "enter", "o":
		if mem, ok := m.selectedMember(); ok {
			return m.openOrReopenMember(mem, ctx)
		}
	case "e":
		if mem, ok := m.selectedMember(); ok {
			return m.openEditMemberForm(mem)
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
			return m.wakeMembersCmd(m.activeGroupID, []string{mem.Alias}, nil)
		}
	case "H", "shift+h":
		if mem, ok := m.selectedMember(); ok && m.activeGroupID != "" {
			return m.hideMembersCmd(m.activeGroupID, []string{mem.Alias})
		}
	case "d", "delete":
		if mem, ok := m.selectedMember(); ok && m.activeGroupID != "" {
			m.confirmRemoveMember(mem)
		}
	}
	return nil
}

func (m *Model) openOrReopenMember(mem appport.GroupMemberSummary, ctx pane.Context) runtime.Cmd {
	target := mem.PaneUID
	if target == "" {
		target = mem.PaneRef
	}
	isOffline := strings.EqualFold(mem.Status, "offline") || target == ""
	if isOffline {
		f := false
		return m.reopenMemberCmd(m.activeGroupID, mem.Alias, &f)
	}
	if ctx.FocusPane != nil {
		ctx.FocusPane(target)
		return nil
	}
	m.focus = focusComposer
	m.composer.Focused = true
	m.composer.Insert("@" + mem.Alias + " ")
	return nil
}

func (m *Model) openManageMembersTab(ctx pane.Context) runtime.Cmd {
	if m.lastWidth-railMinChatWidth >= railMinWidth {
		m.membersPref = 1
		m.railTab = railTabManage
		m.focus = focusMembers
		m.composer.Focused = false
		m.memberList.SetCount(len(m.filteredRailMembers()))
		return nil
	}
	m.openRemovePickerModal()
	_ = ctx
	return nil
}

func (m *Model) selectedMember() (appport.GroupMemberSummary, bool) {
	list := m.filteredRailMembers()
	idx := m.memberList.Selection
	if idx < 0 || idx >= len(list) {
		return appport.GroupMemberSummary{}, false
	}
	return list[idx], true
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

func (m *Model) handleModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	switch m.activeModal {
	case modalContextMenu:
		if m.contextMenu == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishContextMenuAction(m.contextMenu.HandleKey(ev), ctx)
	case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions,
		modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker,
		modalPausedRounds, modalHelp:
		if m.picker == nil {
			m.activeModal = modalNone
			return nil
		}
		prevQ := m.picker.Input.Value()
		act := m.picker.HandleKey(ev)
		if m.activeModal == modalSearch && !act.Confirmed && !act.Canceled && m.picker.Input.Value() != prevQ {
			return m.searchMessagesCmd(m.activeGroupID, m.picker.Input.Value())
		}
		return m.finishPickerAction(act, ctx)
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
		modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision:
		if m.formModal == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishFormResult(m.formModal.HandleKey(ev), ctx)
	case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
		modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite:
		if m.confirmModal == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishConfirmResult(m.confirmModal.HandleKey(ev), ctx)
	}
	return nil
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if m.activeModal != modalNone {
		switch m.activeModal {
		case modalContextMenu:
			if m.contextMenu != nil {
				return m.finishContextMenuAction(m.contextMenu.HandleMouse(ev, m.hits), ctx)
			}
		case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions,
			modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker,
			modalPausedRounds, modalHelp:
			if m.picker != nil {
				return m.finishPickerAction(m.picker.HandleMouse(ev, m.hits), ctx)
			}
		case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
			modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision:
			if m.formModal != nil {
				return m.finishFormResult(m.formModal.HandleMouse(ev, m.hits), ctx)
			}
		case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
			modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite:
			if m.confirmModal != nil {
				return m.finishConfirmResult(m.confirmModal.HandleMouse(ev, m.hits), ctx)
			}
		}
		return nil
	}

	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	secondaryPressed := btns&tcell.ButtonSecondary != 0 && prev&tcell.ButtonSecondary == 0
	x, y := ev.Position()

	// Rail left divider drag resize / auto-collapse.
	if m.draggingRail {
		if btns&tcell.ButtonPrimary == 0 {
			m.draggingRail = false
			return nil
		}
		newW := m.membersRect.X + m.membersRect.W - x - 1
		if newW <= 10 {
			m.membersPref = -1
			m.draggingRail = false
		} else {
			m.railWidth = max(railMinWidth, min(railMaxWidth, newW))
			m.membersPref = 1
		}
		return nil
	}
	if primaryPressed && m.railDivX >= 0 && x == m.railDivX && y >= m.membersRect.Y && y < m.membersRect.Y+m.membersRect.H {
		m.draggingRail = true
		return nil
	}

	if btns&tcell.WheelUp != 0 {
		if m.membersRect.Contains(x, y) {
			m.railListScroll = max(0, m.railListScroll-3)
			return nil
		}
		if m.timelineRect.Contains(x, y) {
			m.followBottom = false
			if m.timelineScroll == 0 && m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 {
				return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
			}
			m.timelineScroll = max(0, m.timelineScroll-3)
			return nil
		}
	}
	if btns&tcell.WheelDown != 0 {
		if m.membersRect.Contains(x, y) {
			m.railListScroll += 3
			return nil
		}
		if m.timelineRect.Contains(x, y) {
			m.timelineScroll += 3
			return nil
		}
	}

	// Secondary (right-click) menus on messages or member cards.
	if secondaryPressed {
		if target, ok := m.hits.Hit(x, y); ok {
			if ma, isMem := target.Data.(memberHitAction); isMem {
				m.openMemberContextMenu(ma.member, x, y)
				return nil
			}
			if ta, isTL := target.Data.(timelineHitAction); isTL && ta.msg.Code != "" {
				m.openMessageContextMenu(ta.msg, x, y)
				return nil
			}
		}
		return nil
	}

	if !primaryPressed {
		return nil
	}

	if m.composerRect.Contains(x, y) {
		m.focus = focusComposer
		m.composer.Focused = true
		m.railFilterFocus = false
		m.composer.HandleMouse(ev, m.hits)
		return nil
	}

	if target, ok := m.hits.Hit(x, y); ok {
		if ta, isTL := target.Data.(timelineHitAction); isTL {
			return m.handleTimelineHit(ta, x, y, ctx)
		}
		if ma, isMem := target.Data.(memberHitAction); isMem {
			m.focus = focusMembers
			m.composer.Focused = false
			return m.handleMemberHit(ma, x, y, ctx)
		}
		switch target.ID {
		case m.btnID("switch"):
			m.openSwitchGroupPicker()
		case m.btnID("new"):
			m.openCreateGroupModal("")
		case m.btnID("add_member"):
			return m.openAddMemberPickerCmd(ctx)
		case m.btnID("wake"):
			if m.activeGroupID != "" {
				return m.wakeMembersCmd(m.activeGroupID, nil, nil)
			}
		case m.btnID("hide"):
			if m.activeGroupID != "" {
				return m.hideMembersCmd(m.activeGroupID, nil)
			}
		case m.btnID("stop"):
			if m.activeGroupID != "" {
				return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, "")
			}
		case m.btnID("members"):
			m.toggleMembersRail()
		case m.btnID("policy"):
			m.openPolicyModal(ctx)
		case m.btnID("scope_all"):
			m.scope = scopeAll
			m.rebuildFiltered()
		case m.btnID("scope_key"):
			m.scope = scopeKey
			m.rebuildFiltered()
		case m.btnID("scope_tasks"):
			m.scope = scopeTasks
			m.rebuildFiltered()
		case m.btnID("decisions"):
			return m.openDecisionsModalCmd()
		case m.btnID("clear_round"):
			m.focusedRoundRef = ""
			m.focusedRound = nil
			m.rebuildFiltered()
		case m.btnID("continue"):
			roundRef := m.focusedRoundRef
			if roundRef == "" && len(m.activeGroup.LoopGuard.Pending) == 1 {
				roundRef = "#" + strconv.FormatInt(m.activeGroup.LoopGuard.Pending[0].RoundSeq, 10)
			}
			return m.continueRoundCmd(m.activeGroupID, roundRef, 3)
		case m.btnID("paused_rounds"):
			m.openPausedRoundsPicker()
		case m.btnID("rail_members"):
			m.railTab = railTabMembers
			m.railFilterFocus = false
			m.memberList.SetCount(len(m.filteredRailMembers()))
		case m.btnID("rail_manage"):
			m.railTab = railTabManage
			m.memberList.SetCount(len(m.filteredRailMembers()))
		case m.btnID("rail_filter"):
			m.focus = focusMembers
			m.composer.Focused = false
			m.railFilterFocus = true
		case m.btnID("rail_filter_clear"):
			m.railFilter = ""
			m.memberList.SetCount(len(m.filteredRailMembers()))
		}
		if idx, ok := target.Data.(int); ok && m.popupOpen && idx >= 0 && idx < len(m.popupItems) {
			return m.acceptPopupItem(m.popupItems[idx], ctx)
		}
	}
	return nil
}

func (m *Model) handleTimelineHit(ta timelineHitAction, x, y int, ctx pane.Context) runtime.Cmd {
	switch ta.kind {
	case "load_earlier":
		if len(m.messages) > 0 {
			return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
		}
	case "focus_round":
		if ta.roundRef != "" {
			if m.focusedRoundRef == ta.roundRef {
				m.focusedRoundRef = ""
				m.focusedRound = nil
				m.rebuildFiltered()
				return nil
			}
			m.focusedRoundRef = ta.roundRef
			return m.loadRoundCmd(m.activeGroupID, ta.roundRef)
		}
	case "sender_jump":
		if ta.senderPane != "" && ctx.FocusPane != nil {
			ctx.FocusPane(ta.senderPane)
			return nil
		}
		if mem, ok := m.memberByAlias(ta.senderName); ok {
			return m.openOrReopenMember(mem, ctx)
		}
	case "open_file":
		if ctx.OpenFile != nil && ta.fileRef.Path != "" {
			ctx.OpenFile(ta.fileRef.Path, ta.fileRef.StartLine)
		}
	case "open_tasks":
		if ctx.HostAction != nil {
			ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
		}
	case "retry_dispatch":
		m.confirmRetryDispatch(ta.dispatch)
	case "stop_live":
		return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, ta.live.MemberAlias)
	case "live_jump":
		if ta.live.PaneUID != "" && ctx.FocusPane != nil {
			ctx.FocusPane(ta.live.PaneUID)
		}
	case "msg_menu":
		if ta.msg.Code != "" {
			m.openMessageContextMenu(ta.msg, x, y)
		}
	}
	return nil
}

func (m *Model) handleMemberHit(ma memberHitAction, x, y int, ctx pane.Context) runtime.Cmd {
	switch ma.kind {
	case "open":
		return m.openOrReopenMember(ma.member, ctx)
	case "reopen":
		f := false
		return m.reopenMemberCmd(m.activeGroupID, ma.member.Alias, &f)
	case "reopen_bg":
		t := true
		return m.reopenMemberCmd(m.activeGroupID, ma.member.Alias, &t)
	case "hide":
		return m.hideMembersCmd(m.activeGroupID, []string{ma.member.Alias})
	case "edit":
		return m.openEditMemberForm(ma.member)
	case "remove":
		m.confirmRemoveMember(ma.member)
	case "menu":
		m.openMemberContextMenu(ma.member, x, y)
	}
	return nil
}
