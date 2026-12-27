package group

import (
	"fmt"
	"strings"
	"time"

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
		railW := ctx.Width
		if railW <= 0 {
			railW = m.lastWidth
		}
		if !m.showMembersRail(railW) {
			m.focus = focusTimeline
			m.railFilterFocus = false
		} else {
			return m.handleMembersKey(ev, name, ctx)
		}
	}
	return m.handleTimelineKey(name, ctx)
}

func (m *Model) movePopupSelection(step int) {
	n := len(m.popupItems)
	if n == 0 {
		return
	}
	for i := 0; i < n; i++ {
		m.popupSelected = (m.popupSelected + step + n) % n
		if !m.popupItems[m.popupSelected].section {
			return
		}
	}
}

func (m *Model) handleComposerKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	if m.popupOpen {
		switch name {
		case "escape":
			m.popupOpen = false
			return nil
		case "up", "ctrl+p":
			m.movePopupSelection(-1)
			return nil
		case "down", "ctrl+n":
			m.movePopupSelection(1)
			return nil
		case "tab":
			if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
				if m.popupItems[m.popupSelected].section {
					m.movePopupSelection(1)
					return nil
				}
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
				if m.popupItems[m.popupSelected].section {
					m.movePopupSelection(1)
					return nil
				}
				it := m.popupItems[m.popupSelected]
				if m.popupKind == '@' {
					return m.acceptPopupItem(it, ctx)
				}
				if m.popupKind == '/' {
					cur := strings.TrimSpace(m.composer.FullText())
					ins := strings.TrimSpace(it.insert)
					if (!strings.HasSuffix(it.insert, " ") || strings.EqualFold(cur, ins)) && it.directRun {
						m.popupOpen = false
						m.composer.Clear()
						m.persistPromptHistory(cur)
						return m.executeSlashCommand(ins, ctx)
					}
					return m.acceptPopupItem(it, ctx)
				}
			}
		}
	}

	switch name {
	case "tab":
		m.popupOpen = false
		m.focus = focusTimeline
		m.composer.Focused = false
		return nil
	case "shift+tab":
		m.popupOpen = false
		if m.showMembersRail(ctx.Width) {
			m.focus = focusMembers
		} else {
			m.focus = focusTimeline
		}
		m.composer.Focused = false
		return nil
	case "ctrl+r":
		m.openHistoryPicker(ctx)
		return nil
	case "ctrl+v":
		return m.readClipboardTextCmd()
	case "alt+e":
		if p, ok := m.composer.ActivePaste(); ok {
			m.openPasteEditorForm(p)
			return nil
		}
		m.setNotice(kit.ToneNeutral, "No folded paste to edit", ctx)
		return nil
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
			return m.stopGroupCmd(m.activeGroupID, m.focusedRoundRef, "", true)
		}
		return nil
	case "pageup":
		m.followBottom = false
		m.timelineScroll = max(0, m.timelineScroll-max(1, m.lastHeight/2))
		return nil
	case "pagedown":
		m.timelineScroll += max(1, m.lastHeight/2)
		return nil
	case "up":
		m.ensureHistoryLoaded()
	}

	act := m.composer.HandleKey(ev)
	if act.Submitted {
		m.popupOpen = false
		return m.submitComposerText(act.Text, ctx)
	}
	if act.Changed {
		m.noticeText = ""
		m.noticeExpiresAt = time.Time{}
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
	case "shift+tab":
		m.focus = focusComposer
		m.composer.Focused = true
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
	case "home", "g":
		m.followBottom = false
		m.timelineScroll = 0
		if len(m.filtered) > 0 {
			m.selectedMsg = 0
		}
	case "enter":
		if m.timelineScroll == 0 && m.hasMoreHistory && m.focusedRoundRef == "" && len(m.messages) > 0 && m.selectedMsg <= 0 {
			return m.loadEarlierCmd(m.activeGroupID, m.messages[0].GroupSeq, m.messages[0].Code)
		}
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) {
			ax := max(2, m.timelineRect.X+4)
			ay := max(3, m.timelineRect.Y+min(max(1, m.timelineRect.H/3), 6))
			m.openMessageContextMenu(m.filtered[m.selectedMsg], ax, ay)
			return nil
		}
		m.focus = focusComposer
		m.composer.Focused = true
	case "f":
		return m.applyFilterArg("", ctx)
	case "s":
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
			m.startReplyToMessage(m.filtered[m.selectedMsg])
		}
	case "R", "shift+r":
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) {
			msg := m.filtered[m.selectedMsg]
			if msg.RoundSeq > 0 {
				ref := fmt.Sprintf("#%d", msg.RoundSeq)
				if m.focusedRoundRef == ref {
					m.focusedRoundRef = ""
					m.focusedRound = nil
					m.rebuildFiltered()
					return nil
				}
				m.focusedRoundRef = ref
				return m.loadRoundCmd(m.activeGroupID, ref)
			}
		}
	case "o":
		if m.selectedMsg >= 0 && m.selectedMsg < len(m.filtered) {
			return m.openSelectedMessageTarget(m.filtered[m.selectedMsg], ctx)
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
	if m.railFilterFocus {
		switch name {
		case "escape":
			if m.railFilter != "" {
				m.railFilter = ""
				m.memberList.SetCount(len(m.filteredRailMembers()))
				m.ensureMemberVisible = true
				return nil
			}
			m.railFilterFocus = false
			m.railFilterOpen = false
			return nil
		case "tab":
			m.railFilterFocus = false
			return nil
		case "shift+tab":
			m.railFilterFocus = false
			m.focus = focusTimeline
			return nil
		case "backspace":
			rs := []rune(m.railFilter)
			if len(rs) > 0 {
				m.railFilter = string(rs[:len(rs)-1])
				m.memberList.SetCount(len(m.filteredRailMembers()))
				m.ensureMemberVisible = true
			}
			return nil
		case "up", "down":
			if len(list) > 0 {
				m.memberList.SetCount(len(list))
				if name == "up" {
					m.memberList.SelectPrev()
				} else {
					m.memberList.SelectNext()
				}
				m.ensureMemberVisible = true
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
				m.ensureMemberVisible = true
				return nil
			}
		}
		return nil
	}

	switch name {
	case "escape", "left", "h", "shift+tab":
		m.focus = focusTimeline
	case "tab", "i":
		m.focus = focusComposer
		m.composer.Focused = true
	case "j", "down":
		if len(list) > 0 {
			m.memberList.SetCount(len(list))
			m.memberList.SelectNext()
			m.ensureMemberVisible = true
		}
	case "k", "up":
		if len(list) > 0 {
			m.memberList.SetCount(len(list))
			m.memberList.SelectPrev()
			m.ensureMemberVisible = true
		}
	case "/", "m":
		m.railFilterOpen = true
		m.railFilterFocus = true
	case "space":
		if mem, ok := m.selectedMember(); ok {
			m.openMemberContextMenu(mem, max(2, m.membersRect.X+1), max(3, m.membersRect.Y+3))
		}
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
	case "]":
		m.toggleMembersRail()
	}
	return nil
}

func (m *Model) startReplyToMessage(msg appport.GroupMessageSummary) {
	m.replyToCode = msg.Code
	m.focus = focusComposer
	m.composer.Focused = true
	if m.composer.Empty() && !isHumanSenderType(msg.SenderType) && !strings.EqualFold(msg.SenderType, "system") {
		if alias := strings.TrimSpace(msg.SenderAlias); alias != "" {
			m.composer.Insert("@" + alias + " ")
		}
	}
}

func (m *Model) openSelectedMessageTarget(msg appport.GroupMessageSummary, ctx pane.Context) runtime.Cmd {
	if !isHumanSenderType(msg.SenderType) {
		if msg.SenderPaneUID != "" && ctx.FocusPane != nil {
			ctx.FocusPane(msg.SenderPaneUID)
			return nil
		}
		if mem, ok := m.memberByAlias(msg.SenderAlias); ok {
			return m.openOrReopenMember(mem, ctx)
		}
	}
	if len(msg.Attachments) > 0 && ctx.OpenFile != nil && msg.Attachments[0].Path != "" {
		ctx.OpenFile(msg.Attachments[0].Path, msg.Attachments[0].StartLine)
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
		m.railFilterOpen = true
		m.railFilterFocus = true
		m.focus = focusMembers
		m.composer.Focused = false
		m.memberList.SetCount(len(m.filteredRailMembers()))
		return nil
	}
	m.openManageMembersModal(ctx)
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
		m.railFilterFocus = false
		if m.focus == focusMembers {
			m.focus = focusTimeline
		}
	} else {
		m.membersPref = 1
	}
}

func (m *Model) handleModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	name := kit.NormalizeKey(ev)
	switch m.activeModal {
	case modalContextMenu:
		if m.contextMenu == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishContextMenuAction(m.contextMenu.HandleKey(ev), ctx)
	case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions,
		modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker,
		modalPausedRounds, modalHelp, modalManageMembers, modalHistory:
		if m.picker == nil {
			m.activeModal = modalNone
			return nil
		}
		if m.activeModal == modalDecisions && name == "ctrl+n" {
			m.activeModal = modalNone
			m.picker = nil
			m.openRecordDecisionModal("")
			return nil
		}
		if m.activeModal == modalManageMembers {
			switch name {
			case "ctrl+n":
				return m.openAddMemberPickerCmd(ctx)
			case "ctrl+w":
				m.activeModal = modalNone
				m.picker = nil
				return m.wakeMembersCmd(m.activeGroupID, nil, nil)
			case "ctrl+h":
				m.activeModal = modalNone
				m.picker = nil
				return m.hideMembersCmd(m.activeGroupID, nil)
			}
		}
		if m.activeModal == modalSwitchGroup && name == "ctrl+a" {
			if sel, ok := m.picker.Selected(); ok {
				if grp, isGrp := sel.Data.(appport.GroupSummary); isGrp && grp.ID != "" {
					m.reopenSwitcherPending = true
					if grp.Archived {
						return m.archiveGroupCmd(grp.ID, false)
					}
					return m.archiveGroupCmd(grp.ID, true)
				}
			}
			return nil
		}
		prevQ := m.picker.Input.Value()
		act := m.picker.HandleKey(ev)
		if m.activeModal == modalSearch && !act.Confirmed && !act.Canceled && m.picker.Input.Value() != prevQ {
			return m.searchMessagesCmd(m.activeGroupID, m.picker.Input.Value())
		}
		return m.finishPickerAction(act, ctx)
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember,
		modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision, modalPasteEdit:
		if m.formModal == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishFormResult(m.formModal.HandleKey(ev), ctx)
	case modalConfirmClear, modalConfirmArchive, modalConfirmDelete,
		modalConfirmRemoveMember, modalConfirmRetryDispatch, modalConfirmExportOverwrite, modalConfirmTask:
		if m.confirmModal == nil {
			m.activeModal = modalNone
			return nil
		}
		return m.finishConfirmResult(m.confirmModal.HandleKey(ev), ctx)
	}
	return nil
}
