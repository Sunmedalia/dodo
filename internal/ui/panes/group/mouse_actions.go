package group

import (
	"strconv"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	if m.activeModal != modalNone {
		switch m.activeModal {
		case modalContextMenu:
			if m.contextMenu != nil {
				return m.finishContextMenuAction(m.contextMenu.HandleMouse(ev, m.hits), ctx)
			}
		case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions,
			modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker,
			modalPausedRounds, modalHelp, modalManageMembers, modalHistory:
			if m.picker != nil {
				if m.activeModal == modalSearch && ev.Buttons()&tcell.ButtonSecondary != 0 {
					if sel, ok := m.picker.Selected(); ok {
						if msg, isMsg := sel.Data.(appport.GroupMessageSummary); isMsg && msg.Code != "" {
							x, y := ev.Position()
							m.picker = nil
							m.openMessageContextMenu(msg, x, y)
							return nil
						}
					}
				}
				return m.finishPickerAction(m.picker.HandleMouse(ev, m.hits), ctx)
			}
		case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
			modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision, modalPasteEdit:
			if m.formModal != nil {
				return m.finishFormResult(m.formModal.HandleMouse(ev, m.hits), ctx)
			}
		case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
			modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite, modalConfirmTask:
			if m.confirmModal != nil {
				return m.finishConfirmResult(m.confirmModal.HandleMouse(ev, m.hits), ctx)
			}
		}
		return nil
	}

	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	secondaryPressed := btns&tcell.ButtonSecondary != 0 && prev&tcell.ButtonSecondary == 0
	x, y := ev.Position()

	// Timeline & right rail interactive scrollbar dragging.
	if m.draggingTimelineSB {
		if btns&tcell.ButtonPrimary == 0 {
			m.draggingTimelineSB = false
			return nil
		}
		m.scrubTimelineScrollbar(y)
		return nil
	}
	if m.draggingRailSB {
		if btns&tcell.ButtonPrimary == 0 {
			m.draggingRailSB = false
			return nil
		}
		m.scrubRailScrollbar(y)
		return nil
	}
	if primaryPressed && m.timelineScrollbarRect.W > 0 && m.timelineScrollbarRect.Contains(x, y) {
		m.draggingTimelineSB = true
		m.scrubTimelineScrollbar(y)
		return nil
	}
	if primaryPressed && m.railScrollbarRect.W > 0 && m.railScrollbarRect.Contains(x, y) {
		m.draggingRailSB = true
		m.scrubRailScrollbar(y)
		return nil
	}

	// Rail left divider drag resize / auto-collapse.
	if m.draggingRail {
		if btns&tcell.ButtonPrimary == 0 {
			m.draggingRail = false
			return nil
		}
		newW := m.membersRect.X + m.membersRect.W - x - 1
		if newW <= 10 {
			m.membersPref = -1
			m.railFilterFocus = false
			if m.focus == focusMembers {
				m.focus = focusTimeline
			}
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

	// Secondary (right-click) menus on messages, member cards, or scope round pill.
	if secondaryPressed {
		if target, ok := m.hits.Hit(x, y); ok {
			if target.ID == m.btnID("scope_round") || target.ID == m.btnID("clear_round") {
				return m.openRoundsPickerModalCmd()
			}
			if ma, isMem := target.Data.(memberHitAction); isMem {
				m.openMemberContextMenu(ma.member, x, y)
				return nil
			}
			if ta, isTL := target.Data.(timelineHitAction); isTL {
				msg := ta.msg
				if msg.Code == "" && ta.msgIdx >= 0 && ta.msgIdx < len(m.filtered) {
					msg = m.filtered[ta.msgIdx]
				}
				if msg.Code != "" {
					m.openMessageContextMenu(msg, x, y)
					return nil
				}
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
		if target.ID == m.btnID("popup_box") {
			return nil
		}
		if idx, ok := target.Data.(int); ok && m.popupOpen && idx >= 0 && idx < len(m.popupItems) {
			return m.acceptPopupItem(m.popupItems[idx], ctx)
		}
		m.popupOpen = false
		if ta, isTL := target.Data.(timelineHitAction); isTL {
			return m.handleTimelineHit(ta, x, y, ctx)
		}
		if ma, isMem := target.Data.(memberHitAction); isMem {
			m.focus = focusMembers
			m.composer.Focused = false
			m.railFilterFocus = false
			if target.Index >= 0 {
				m.memberList.SetCount(len(m.filteredRailMembers()))
				m.memberList.Selection = min(target.Index, max(0, len(m.filteredRailMembers())-1))
			}
			return m.handleMemberHit(ma, x, y, ctx)
		}
		switch target.ID {
		case m.btnID("switch"):
			m.openSwitchGroupPicker()
		case m.btnID("more"):
			m.openGroupActionsMenu(x, y+1)
		case m.btnID("mode_menu"):
			m.openDispatchModeMenu(x, y)
		case m.btnID("topic"):
			m.openEditTopicModal()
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
				return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, "", false)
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
		case m.btnID("clear_scope"):
			m.scope = scopeAll
			m.rebuildFiltered()
		case m.btnID("clear_filter"):
			m.filterSender = ""
			m.rebuildFiltered()
		case m.btnID("clear_search"):
			m.searchQuery = ""
			m.rebuildFiltered()
		case m.btnID("reply_cancel"):
			m.replyToCode = ""
		case m.btnID("jump_latest"):
			m.followBottom = true
			m.timelineScroll = m.lastTimelineMaxOff
			if len(m.filtered) > 0 {
				m.selectedMsg = len(m.filtered) - 1
			}
		case m.btnID("scope_round"):
			return m.openRoundsPickerModalCmd()
		case m.btnID("welcome_add"):
			return m.openAddMemberPickerCmd(ctx)
		case m.btnID("welcome_wake"):
			if m.activeGroupID != "" {
				return m.wakeMembersCmd(m.activeGroupID, nil, nil)
			}
		case m.btnID("empty_reset"):
			m.scope = scopeAll
			m.filterSender = ""
			m.searchQuery = ""
			m.rebuildFiltered()
		case m.btnID("rail_more"):
			m.openManageMembersModal(ctx)
		case m.btnID("continue"):
			roundRef := m.focusedRoundRef
			if roundRef == "" && len(m.activeGroup.LoopGuard.Pending) == 1 {
				roundRef = "#" + strconv.FormatInt(m.activeGroup.LoopGuard.Pending[0].RoundSeq, 10)
			}
			return m.continueRoundCmd(m.activeGroupID, roundRef, 3)
		case m.btnID("paused_rounds"):
			m.openPausedRoundsPicker()
		case m.btnID("rail_filter_toggle"):
			if m.railFilterOpen || m.railFilter != "" {
				m.railFilter = ""
				m.railFilterOpen = false
				m.railFilterFocus = false
				m.memberList.SetCount(len(m.filteredRailMembers()))
			} else {
				m.railFilterOpen = true
				m.railFilterFocus = true
				m.focus = focusMembers
				m.composer.Focused = false
			}
		case m.btnID("rail_filter"):
			m.focus = focusMembers
			m.composer.Focused = false
			m.railFilterOpen = true
			m.railFilterFocus = true
		case m.btnID("rail_filter_clear"):
			m.railFilter = ""
			m.railFilterOpen = false
			m.railFilterFocus = false
			m.memberList.SetCount(len(m.filteredRailMembers()))
		}
		return nil
	}

	m.popupOpen = false
	if m.timelineRect.Contains(x, y) {
		m.focus = focusTimeline
		m.composer.Focused = false
		m.railFilterFocus = false
	} else if m.membersRect.Contains(x, y) {
		m.focus = focusMembers
		m.composer.Focused = false
		m.railFilterFocus = false
	}
	return nil
}

func (m *Model) handleTimelineHit(ta timelineHitAction, x, y int, ctx pane.Context) runtime.Cmd {
	switch ta.kind {
	case "select_msg":
		m.focus = focusTimeline
		m.composer.Focused = false
		m.railFilterFocus = false
		if ta.msgIdx >= 0 && ta.msgIdx < len(m.filtered) {
			m.selectedMsg = ta.msgIdx
		}
		return nil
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
		m.confirmRetryDispatch(ta.dispatch, m.messageByCode(ta.dispatch.TriggerMsgCode))
	case "stop_live":
		return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, ta.live.MemberAlias, false)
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

func (m *Model) scrubTimelineScrollbar(y int) {
	sb := m.timelineScrollbarRect
	maxOff := max(0, m.lastTimelineTotal-m.lastTimelineViewH)
	if sb.H <= 1 || maxOff == 0 {
		m.timelineScroll = 0
		return
	}
	relY := max(0, min(sb.H-1, y-sb.Y))
	off := (relY*maxOff + (sb.H-1)/2) / (sb.H - 1)
	m.timelineScroll = max(0, min(maxOff, off))
	m.followBottom = m.timelineScroll >= maxOff
}

func (m *Model) scrubRailScrollbar(y int) {
	sb := m.railScrollbarRect
	maxOff := max(0, m.railTotalH-m.railViewH)
	if sb.H <= 1 || maxOff == 0 {
		m.railListScroll = 0
		return
	}
	relY := max(0, min(sb.H-1, y-sb.Y))
	off := (relY*maxOff + (sb.H-1)/2) / (sb.H - 1)
	m.railListScroll = max(0, min(maxOff, off))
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
