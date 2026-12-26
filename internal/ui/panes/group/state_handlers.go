package group

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

type msgCategory uint8

const (
	msgCatHuman msgCategory = iota
	msgCatAgent
	msgCatDecision
	msgCatSummary
	msgCatSummaryTrigger
	msgCatCritiqueReply
	msgCatTask
	msgCatCouncilStage
	msgCatCallback
	msgCatGoal
	msgCatSystemQuiet
)

func classifyGroupMessage(m appport.GroupMessageSummary) msgCategory {
	intent := strings.ToLower(strings.TrimSpace(m.Intent))
	sender := strings.ToLower(strings.TrimSpace(m.SenderType))
	switch {
	case intent == "decision":
		return msgCatDecision
	case intent == "summary":
		if sender == "agent" {
			return msgCatSummary
		}
		return msgCatSummaryTrigger
	case intent == "task":
		return msgCatTask
	case intent == "council":
		if sender == "system" {
			return msgCatCouncilStage
		}
		return msgCatHuman
	case intent == "callback":
		return msgCatCallback
	case intent == "goal":
		return msgCatGoal
	case intent == "critique" && sender == "agent":
		return msgCatCritiqueReply
	case sender == "system":
		return msgCatSystemQuiet
	case sender == "agent":
		return msgCatAgent
	default:
		return msgCatHuman
	}
}

func isTerminalDispatch(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "replied", "skipped", "timeout", "cancelled", "failed":
		return true
	default:
		return false
	}
}

func isWinnerCancelledError(errText string) bool {
	low := strings.ToLower(strings.TrimSpace(errText))
	return strings.Contains(low, "claimed by") || strings.Contains(low, "winner")
}

func isQuietDispatchOutcome(d appport.GroupDispatch) bool {
	st := strings.ToLower(strings.TrimSpace(d.Status))
	if st == "skipped" {
		return true
	}
	return st == "cancelled" && isWinnerCancelledError(d.ErrorText)
}

func (m *Model) saveCurrentDraft() {
	if m.activeGroupID == "" {
		return
	}
	m.drafts[m.activeGroupID] = groupDraft{
		text:           m.composer.FullText(),
		replyToCode:    m.replyToCode,
		roundRef:       m.focusedRoundRef,
		scope:          m.scope,
		filterSender:   m.filterSender,
		searchQuery:    m.searchQuery,
		timelineScroll: m.timelineScroll,
		followBottom:   m.followBottom,
		historyFromSeq: m.historyFromSeq,
	}
}

func (m *Model) restoreDraftFor(groupID string) {
	// Never render or act on the previous group's data while requests are in flight.
	m.searchSeq++
	m.searchResults = nil
	m.members = nil
	m.memberList.SetCount(0)
	m.messages = nil
	m.filtered = nil
	m.dispatches = nil
	m.historyDisp = nil
	m.liveStates = nil
	m.livePollActive = false
	m.decisions = nil
	m.decisionsCount = 0
	m.recentRounds = nil
	m.hasMoreHistory = false
	m.selectedMsg = -1
	m.anchorCode = ""

	if d, ok := m.drafts[groupID]; ok {
		m.composer.SetValue(d.text)
		m.replyToCode = d.replyToCode
		m.focusedRoundRef = d.roundRef
		m.scope = d.scope
		m.filterSender = d.filterSender
		m.searchQuery = d.searchQuery
		m.timelineScroll = d.timelineScroll
		m.followBottom = d.followBottom
		m.historyFromSeq = d.historyFromSeq
	} else {
		m.composer.Clear()
		m.resetGroupViewState()
	}
	m.popupOpen = false
	m.focusedRound = nil
	m.loadingEarlier = false
}

func (m *Model) resetGroupViewState() {
	m.replyToCode = ""
	m.focusedRoundRef = ""
	m.focusedRound = nil
	m.scope = scopeAll
	m.filterSender = ""
	m.searchQuery = ""
	m.selectedMsg = -1
	m.timelineScroll = 0
	m.followBottom = true
	m.historyFromSeq = 0
	m.anchorCode = ""
}

func (m *Model) switchActiveGroup(groupRef string, ctx pane.Context) runtime.Cmd {
	target := strings.TrimSpace(groupRef)
	if target == "" {
		return nil
	}
	// Resolve name -> ID when already loaded.
	for _, g := range m.groups {
		if g.ID == target || strings.EqualFold(g.Name, strings.TrimPrefix(target, "#")) {
			target = g.ID
			m.activeGroup = g
			break
		}
	}
	if target == m.activeGroupID && len(m.messages) > 0 {
		return m.loadDetailCmd(target)
	}
	m.saveCurrentDraft()
	m.activeGroupID = target
	m.restoreDraftFor(target)
	var cmds []runtime.Cmd
	cmds = append(cmds, m.loadDetailCmd(target), m.loadLiveStateCmd(target), m.loadDecisionsCmd(target, "", false, false))
	if m.focusedRoundRef != "" {
		cmds = append(cmds, m.loadRoundCmd(target, m.focusedRoundRef))
	}
	title := ""
	if m.activeGroup.Name != "" {
		title = "#" + m.activeGroup.Name
	}
	if bcmd := m.bindPaneCmd(ctx, target, title); bcmd != nil {
		cmds = append(cmds, bcmd)
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleGroupsLoaded(msg groupsLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.listSeq {
		return nil
	}
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Groups load failed: "+msg.err.Error(), ctx)
		return nil
	}
	previous := m.activeGroupID
	m.groups = append([]appport.GroupSummary(nil), msg.res.Groups...)
	if len(m.groups) == 0 {
		m.detailSeq++
		if previous != "" {
			m.saveCurrentDraft()
			m.restoreDraftFor("")
		}
		m.activeGroupID = ""
		m.activeGroup = appport.GroupSummary{}
		m.members = nil
		m.messages = nil
		m.filtered = nil
		m.dispatches = nil
		m.liveStates = nil
		m.memberList.SetCount(0)
		return nil
	}
	preferred := m.activeGroupID
	if preferred == "" && m.boundGroupID != "" {
		preferred = m.boundGroupID
	}
	found := false
	for _, g := range m.groups {
		if g.ID == preferred || strings.EqualFold(g.Name, preferred) {
			m.activeGroupID = g.ID
			m.activeGroup = g
			found = true
			break
		}
	}
	if !found {
		if previous != "" && previous != m.groups[0].ID {
			m.saveCurrentDraft()
			m.restoreDraftFor(m.groups[0].ID)
		}
		m.activeGroupID = m.groups[0].ID
		m.activeGroup = m.groups[0]
	}
	var cmds []runtime.Cmd
	cmds = append(cmds, m.loadDetailCmd(m.activeGroupID), m.loadLiveStateCmd(m.activeGroupID), m.loadDecisionsCmd(m.activeGroupID, "", false, false))
	if m.activeGroup.Name != "" {
		if bcmd := m.bindPaneCmd(ctx, m.activeGroupID, "#"+m.activeGroup.Name); bcmd != nil {
			cmds = append(cmds, bcmd)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleDetailLoaded(msg groupDetailLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.detailSeq {
		return nil
	}
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Group detail failed: "+msg.err.Error(), ctx)
		return nil
	}
	m.activeGroup = msg.res.Group
	if msg.res.Group.ID != "" {
		m.activeGroupID = msg.res.Group.ID
	}
	m.members = append([]appport.GroupMemberSummary(nil), msg.res.Members...)
	m.memberList.SetCount(len(m.filteredRailMembers()))
	m.dispatches = append([]appport.GroupDispatch(nil), msg.res.Dispatches...)
	m.messages = append([]appport.GroupMessageSummary(nil), msg.res.Messages...)
	m.hasMoreHistory = msg.res.HasMore
	if len(m.messages) > 0 && m.historyFromSeq == 0 {
		m.historyFromSeq = m.messages[0].GroupSeq
	}
	m.rebuildFiltered()

	var cmds []runtime.Cmd
	if len(m.messages) > 0 {
		firstSeq := m.messages[0].GroupSeq
		lastSeq := m.messages[len(m.messages)-1].GroupSeq
		if firstSeq > 0 && lastSeq >= firstSeq {
			cmds = append(cmds, m.loadHistoryDispatchesCmd(m.activeGroupID, firstSeq, lastSeq))
		}
	}
	if len(m.dispatches) > 0 {
		m.livePollActive = true
		cmds = append(cmds, m.loadLiveStateCmd(m.activeGroupID))
	} else {
		m.liveStates = nil
		m.livePollActive = false
	}
	if m.activeGroup.Name != "" && m.boundGroupID != m.activeGroupID {
		if bcmd := m.bindPaneCmd(ctx, m.activeGroupID, "#"+m.activeGroup.Name); bcmd != nil {
			cmds = append(cmds, bcmd)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleEarlierLoaded(ev groupEarlierLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	m.loadingEarlier = false
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Load earlier failed: "+ev.err.Error(), ctx)
		return
	}
	m.hasMoreHistory = ev.res.HasMore
	if len(ev.res.Messages) == 0 {
		return
	}
	seen := make(map[string]bool, len(m.messages))
	for _, existing := range m.messages {
		seen[existing.Code] = true
	}
	merged := make([]appport.GroupMessageSummary, 0, len(ev.res.Messages)+len(m.messages))
	for _, older := range ev.res.Messages {
		if !seen[older.Code] {
			merged = append(merged, older)
		}
	}
	merged = append(merged, m.messages...)
	m.messages = merged
	if len(m.messages) > 0 {
		m.historyFromSeq = m.messages[0].GroupSeq
	}
	m.anchorCode = ev.anchorCode
	m.followBottom = false
	m.rebuildFiltered()
}

func (m *Model) handleDispatchesLoaded(ev groupDispatchesLoadedMsg) {
	if ev.err != nil || ev.groupID != m.activeGroupID {
		return
	}
	byTrigger := make(map[string][]appport.GroupDispatch)
	for _, d := range ev.dispatches {
		byTrigger[d.TriggerMsgCode] = append(byTrigger[d.TriggerMsgCode], d)
	}
	m.historyDisp = byTrigger
}

func (m *Model) handleLiveStateLoaded(ev groupLiveStateLoadedMsg) runtime.Cmd {
	if ev.err != nil || ev.groupID != m.activeGroupID {
		return nil
	}
	m.liveStates = append([]appport.GroupDispatchLive(nil), ev.states...)
	m.livePollActive = len(m.liveStates) > 0 || len(m.dispatches) > 0
	return nil
}

func (m *Model) handleFrameTick(now time.Time) runtime.Cmd {
	m.liveTickIdx++
	if !m.livePollActive || m.activeGroupID == "" || (len(m.dispatches) == 0 && len(m.liveStates) == 0) {
		m.livePollActive = false
		return nil
	}
	if !m.lastLivePollAt.IsZero() && now.Sub(m.lastLivePollAt) < time.Second {
		return nil
	}
	m.lastLivePollAt = now
	return m.loadLiveStateCmd(m.activeGroupID)
}

func (m *Model) handleRoundLoaded(ev groupRoundLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Round load failed: "+ev.err.Error(), ctx)
		m.focusedRoundRef = ""
		m.focusedRound = nil
		m.rebuildFiltered()
		return
	}
	r := ev.round
	m.focusedRound = &r
	m.focusedRoundRef = ev.roundRef
	if len(r.Dispatches) > 0 {
		byTrigger := make(map[string][]appport.GroupDispatch)
		for _, d := range r.Dispatches {
			byTrigger[d.TriggerMsgCode] = append(byTrigger[d.TriggerMsgCode], d)
		}
		m.historyDisp = byTrigger
	}
	m.rebuildFiltered()
}

func (m *Model) handleRecentRoundsLoaded(ev groupRecentRoundsLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Rounds load failed: "+ev.err.Error(), ctx)
		if m.activeModal == modalRounds {
			m.activeModal = modalNone
			m.picker = nil
		}
		return
	}
	m.recentRounds = ev.rounds
	if m.activeModal == modalRounds && m.picker != nil {
		m.populateRoundsPicker()
	}
}

func (m *Model) handleSearchLoaded(ev groupSearchLoadedMsg, ctx pane.Context) {
	if ev.seq < m.searchSeq {
		return
	}
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Search failed: "+ev.err.Error(), ctx)
		return
	}
	m.searchResults = ev.msgs
	if m.activeModal == modalSearch && m.picker != nil {
		m.populateSearchPicker()
	}
}

func (m *Model) handleDecisionsLoaded(ev groupDecisionsLoadedMsg, ctx pane.Context) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil {
		if ev.openUI {
			m.setNotice(kit.ToneError, "Decisions load failed: "+ev.err.Error(), ctx)
		}
		return
	}
	m.decisions = ev.msgs
	if !m.includeSup {
		m.decisionsCount = len(ev.msgs)
	}
	if (ev.openUI || m.activeModal == modalDecisions) && m.picker != nil {
		m.populateDecisionsPicker()
	}
}

func (m *Model) handleActionDone(msg groupActionDoneMsg, ctx pane.Context) runtime.Cmd {
	if msg.err != nil {
		if msg.restoreDraft != "" && m.composer.Empty() {
			m.composer.SetValue(msg.restoreDraft)
		}
		m.setNotice(kit.ToneError, fmt.Sprintf("Group %s failed: %v", msg.op, msg.err), ctx)
		return nil
	}
	if msg.notice != "" {
		m.setNotice(kit.ToneSuccess, msg.notice, ctx)
	}
	if msg.openTasks && ctx.HostAction != nil {
		ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
	}
	if msg.op == "delete" {
		delete(m.drafts, m.activeGroupID)
		m.activeGroupID = ""
		m.boundGroupID = ""
		m.resetGroupViewState()
	}
	if msg.selectGroupID != "" {
		return runtime.Batch(m.loadGroupsCmd(), m.switchActiveGroup(msg.selectGroupID, ctx))
	}
	var cmds []runtime.Cmd
	if msg.focusRoundRef != "" && m.activeGroupID != "" {
		m.focusedRoundRef = msg.focusRoundRef
		cmds = append(cmds, m.loadRoundCmd(m.activeGroupID, msg.focusRoundRef))
	}
	if msg.reloadList || m.activeGroupID == "" {
		cmds = append(cmds, m.loadGroupsCmd())
	}
	if m.activeGroupID != "" {
		cmds = append(cmds, m.loadDetailCmd(m.activeGroupID), m.loadLiveStateCmd(m.activeGroupID))
		if msg.op == "decision" || msg.op == "clear" {
			cmds = append(cmds, m.loadDecisionsCmd(m.activeGroupID, "", false, false))
		}
	}
	return runtime.Batch(cmds...)
}

func (m *Model) activeMessagesSource() []appport.GroupMessageSummary {
	if m.focusedRound != nil && m.focusedRoundRef != "" {
		return m.focusedRound.Messages
	}
	return m.messages
}

func (m *Model) countTimelineCategories() (keyCount, taskCount int) {
	for _, msg := range m.activeMessagesSource() {
		switch classifyGroupMessage(msg) {
		case msgCatDecision, msgCatSummary:
			keyCount++
		case msgCatTask, msgCatCouncilStage, msgCatGoal, msgCatCallback:
			taskCount++
		}
	}
	return keyCount, taskCount
}

func (m *Model) rebuildFiltered() {
	src := m.activeMessagesSource()
	sender := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.filterSender, "@")))
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	out := make([]appport.GroupMessageSummary, 0, len(src))
	for _, msg := range src {
		cat := classifyGroupMessage(msg)
		switch m.scope {
		case scopeKey:
			if cat != msgCatDecision && cat != msgCatSummary {
				continue
			}
		case scopeTasks:
			if cat != msgCatTask && cat != msgCatCouncilStage && cat != msgCatGoal && cat != msgCatCallback {
				continue
			}
		}
		if sender != "" && !strings.EqualFold(msg.SenderAlias, sender) {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(msg.Body), q) &&
			!strings.Contains(strings.ToLower(msg.SenderAlias), q) &&
			!strings.Contains(strings.ToLower(msg.Code), q) {
			continue
		}
		out = append(out, msg)
	}
	m.filtered = out
	if len(out) == 0 {
		m.selectedMsg = -1
		m.timelineScroll = 0
		return
	}
	if m.anchorCode != "" {
		for i, msg := range out {
			if msg.Code == m.anchorCode {
				m.selectedMsg = i
				m.ensureSelVisible = true
				break
			}
		}
		m.anchorCode = ""
	}
	if m.selectedMsg < 0 || m.selectedMsg >= len(out) {
		m.selectedMsg = len(out) - 1
	}
}

func (m *Model) filteredRailMembers() []appport.GroupMemberSummary {
	q := strings.ToLower(strings.TrimSpace(m.railFilter))
	if m.railTab != railTabManage || q == "" {
		return m.members
	}
	out := make([]appport.GroupMemberSummary, 0, len(m.members))
	for _, mem := range m.members {
		if strings.Contains(strings.ToLower(mem.Alias), q) ||
			strings.Contains(strings.ToLower(mem.DisplayName), q) ||
			strings.Contains(strings.ToLower(mem.AgentID), q) ||
			strings.Contains(strings.ToLower(mem.Role), q) {
			out = append(out, mem)
		}
	}
	return out
}
