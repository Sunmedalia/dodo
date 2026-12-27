package group

import (
	"strings"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

// Update handles MVU messages and returns async commands.
func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if m == nil {
		return nil
	}
	if ctx.Width > 0 {
		m.lastWidth = ctx.Width
	}
	if ctx.Height > 0 {
		m.lastHeight = ctx.Height
	}
	m.lastNow = time.Now()

	var initCmd runtime.Cmd
	if !m.initialized {
		m.initialized = true
		initCmd = runtime.Batch(m.loadGroupsCmd(), m.loadPresetsCmd(), m.loadWorkspaceRootCmd())
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case groupsLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleGroupsLoaded(ev, ctx)
		}
	case groupDetailLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleDetailLoaded(ev, ctx)
		}
	case groupEarlierLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleEarlierLoaded(ev, ctx)
		}
	case groupDispatchesLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleDispatchesLoaded(ev)
		}
	case groupLiveStateLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleLiveStateLoaded(ev)
		}
	case runtime.FrameTickMsg:
		cmd = m.handleFrameTick(ev.Now)
	case groupRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRoundLoaded(ev, ctx)
		}
	case groupLatestRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleLatestRoundLoaded(ev)
		}
	case groupRetryRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRetryRoundLoaded(ev, ctx)
		}
	case groupTaskRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleTaskRoundLoaded(ev, ctx)
		}
	case groupWorkspaceRootLoadedMsg:
		if ev.paneUID == m.paneUID && ev.root != "" {
			m.workspaceRoot = ev.root
		}
	case groupClipboardTextMsg:
		if ev.paneUID == m.paneUID {
			if ev.err != nil {
				m.setNotice(kit.ToneWarning, "Clipboard paste failed: "+ev.err.Error(), ctx)
			} else if ev.text != "" {
				m.composer.HandlePaste(ev.text)
				cmd = m.syncTriggersCmd()
			}
		}
	case groupWakeDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleWakeDone(ev, ctx)
		}
	case groupRecentRoundsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRecentRoundsLoaded(ev, ctx)
		}
	case groupSearchLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleSearchLoaded(ev, ctx)
		}
	case groupDecisionsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleDecisionsLoaded(ev, ctx)
		}
	case groupPresetsLoadedMsg:
		if ev.paneUID == m.paneUID && ev.err == nil {
			m.presets = ev.presets
			m.refreshPresetsModalIfOpen()
		}
	case groupCandidatesLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleCandidatesLoaded(ev, ctx)
		}
	case groupMemberModelsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleMemberModelsLoaded(ev)
		}
	case groupNativeModelsLoadedMsg:
		if ev.paneUID == m.paneUID && ev.err == nil {
			m.nativeModels = ev.models
			m.applyNativeModelsToOpenForm()
		}
	case groupFilesLoadedMsg:
		if ev.paneUID == m.paneUID && ev.seq == m.filesSeq && ev.err == nil {
			m.fileEntries = ev.res.Entries
			m.fileEntriesRoot = ev.res.Root
			if m.workspaceRoot == "" && ev.res.Root != "" {
				m.workspaceRoot = ev.res.Root
			}
			if m.focus == focusComposer {
				m.syncTriggers()
			}
		}
	case groupExportLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleExportLoaded(ev, ctx)
		}
	case groupActionDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleActionDone(ev, ctx)
		}
	case SelectGroupMsg:
		if (ev.PaneUID == "" || ev.PaneUID == m.paneUID) && ev.GroupID != "" {
			cmd = m.switchActiveGroup(ev.GroupID, ctx)
		}
	case pane.InsertTextMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			m.focus = focusComposer
			m.composer.Focused = true
			if ins := strings.TrimSpace(ev.Text); ins != "" {
				m.composer.Insert(ins + " ")
				cmd = m.syncTriggersCmd()
			}
		}
	case store.EventEnvelopeMsg:
		cmd = m.handleEventEnvelope(ev, ctx)
	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			cmd = m.handleFocusAction(ev.Action, ctx)
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		cmd = m.handlePaste(ev.Text)
	case runtime.MouseMsg:
		if ev.EventMouse != nil {
			cmd = m.handleMouse(ev.EventMouse, ctx)
		}
	case runtime.ResizeMsg:
		if ev.Width > 0 {
			m.lastWidth = ev.Width
		}
		if ev.Height > 0 {
			m.lastHeight = ev.Height
		}
	}
	return runtime.Batch(initCmd, cmd)
}

func (m *Model) handleEventEnvelope(ev store.EventEnvelopeMsg, ctx pane.Context) runtime.Cmd {
	if !ev.Event.NeedsResync() && !strings.HasPrefix(ev.Event.Type, "group.") {
		return nil
	}
	t := ev.Event.Type
	gid := strings.TrimSpace(ev.Event.GroupID)
	needList := ev.Event.NeedsResync() || t == "group.created" || t == "group.deleted" || t == "group.updated" || t == "group.member" || gid == ""
	needDetail := m.activeGroupID != "" && (ev.Event.NeedsResync() || gid == "" || gid == m.activeGroupID)
	var cmds []runtime.Cmd
	if needList {
		cmds = append(cmds, m.loadGroupsCmdWith(needDetail))
	}
	if needDetail {
		cmds = append(cmds, m.loadDetailCmd(m.activeGroupID))
		if m.focusedRoundRef != "" {
			cmds = append(cmds, m.loadRoundCmd(m.activeGroupID, m.focusedRoundRef))
		}
		if t == "group.dispatch" || t == "group.message" {
			cmds = append(cmds, m.loadLiveStateCmd(m.activeGroupID))
		}
	}
	_ = ctx
	return runtime.Batch(cmds...)
}

func (m *Model) handleFocusAction(action string, ctx pane.Context) runtime.Cmd {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "focus_composer":
		m.focus = focusComposer
		m.composer.Focused = true
	case "search":
		return m.openSearchModalCmd("")
	case "members":
		return m.openManageMembersTab(ctx)
	case "policy":
		m.openPolicyModal(ctx)
	case "topic":
		m.openEditTopicModal()
	case "switch":
		m.openSwitchGroupPicker()
	case "add_member":
		return m.openAddMemberPickerCmd(ctx)
	case "decisions":
		return m.openDecisionsModalCmd()
	case "help":
		m.openHelpModal()
	}
	return nil
}

func (m *Model) handlePaste(text string) runtime.Cmd {
	switch m.activeModal {
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember, modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision, modalPasteEdit:
		if m.formModal != nil {
			m.formModal.HandlePaste(text)
		}
	case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions, modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker, modalPausedRounds, modalHelp, modalManageMembers, modalHistory:
		if m.picker != nil && m.picker.Input.Insert(text) {
			if m.activeModal == modalSearch {
				return m.searchMessagesCmd(m.activeGroupID, m.picker.Input.Value())
			}
			m.picker.Refilter()
		}
	case modalNone:
		if m.focus == focusComposer {
			m.composer.HandlePaste(text)
			return m.syncTriggersCmd()
		}
	}
	return nil
}
