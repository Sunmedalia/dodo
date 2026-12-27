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

func buildIntentMap(msgs []appport.GroupMessageSummary) map[string]string {
	if len(msgs) == 0 {
		return nil
	}
	out := make(map[string]string, len(msgs))
	for _, m := range msgs {
		if m.Code != "" && m.Intent != "" {
			out[m.Code] = strings.ToLower(strings.TrimSpace(m.Intent))
		}
	}
	return out
}

func classifyGroupMessage(m appport.GroupMessageSummary, intentByCode map[string]string) msgCategory {
	intent := strings.ToLower(strings.TrimSpace(m.Intent))
	sender := strings.ToLower(strings.TrimSpace(m.SenderType))
	parentIntent := ""
	if intentByCode != nil && m.ReplyToCode != "" {
		parentIntent = intentByCode[m.ReplyToCode]
	}
	switch sender {
	case "human", "user", "":
		switch intent {
		case "decision":
			return msgCatDecision
		case "summary":
			return msgCatSummaryTrigger
		case "goal":
			return msgCatGoal
		default:
			return msgCatHuman
		}
	case "system":
		switch intent {
		case "task":
			return msgCatTask
		case "council":
			return msgCatCouncilStage
		case "callback", "goal":
			return msgCatCallback
		default:
			return msgCatSystemQuiet
		}
	default:
		if parentIntent == "summary" || intent == "summary" {
			return msgCatSummary
		}
		if parentIntent == "critique" || intent == "critique" {
			return msgCatCritiqueReply
		}
		if intent == "decision" {
			return msgCatDecision
		}
		return msgCatAgent
	}
}

func isTerminalDispatch(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "replied", "skipped", "passed", "timeout", "cancelled", "failed":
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
	if st == "skipped" || st == "passed" {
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
	m.latestRound = nil
	m.loadingEarlier = false
	m.restoreAnchor = false
}

func (m *Model) resetGroupViewState() {
	m.replyToCode = ""
	m.focusedRoundRef = ""
	m.focusedRound = nil
	m.latestRound = nil
	m.scope = scopeAll
	m.filterSender = ""
	m.searchQuery = ""
	m.selectedMsg = -1
	m.timelineScroll = 0
	m.followBottom = true
	m.historyFromSeq = 0
	m.hasMoreHistory = false
	m.anchorCode = ""
	m.anchorMsgCode = ""
	m.anchorRowDelta = 0
	m.restoreAnchor = false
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
	m.setActiveGroupID(target)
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
		m.setActiveGroupID("")
		m.activeGroup = appport.GroupSummary{}
		m.members = nil
		m.messages = nil
		m.filtered = nil
		m.dispatches = nil
		m.liveStates = nil
		m.memberList.SetCount(0)
		// Auto-create default #general channel on first open when no groups exist.
		if previous == "" && !m.includeArchived && !m.autoCreatedDefault && m.groupsPort != nil {
			m.autoCreatedDefault = true
			return m.createGroupCmd(appport.GroupCreateRequest{
				Name:        "general",
				Topic:       "Default agent group channel",
				WorkspaceID: m.workspaceID,
			})
		}
		return nil
	}
	preferred := m.activeGroupID
	if preferred == "" && m.boundGroupID != "" {
		preferred = m.boundGroupID
	}
	found := false
	for _, g := range m.groups {
		if g.ID == preferred || strings.EqualFold(g.Name, preferred) {
			m.setActiveGroupID(g.ID)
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
		m.setActiveGroupID(m.groups[0].ID)
		m.activeGroup = m.groups[0]
	}
	if m.reopenSwitcherPending || m.activeModal == modalSwitchGroup {
		m.reopenSwitcherPending = false
		m.openSwitchGroupPicker()
	}
	if msg.skipDetail && found && previous == m.activeGroupID && len(m.messages) > 0 {
		return nil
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
		m.setActiveGroupID(msg.res.Group.ID)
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
		if m.focusedRoundRef == "" {
			cmds = append(cmds, m.loadLatestRoundCmd(m.activeGroupID))
		}
	} else {
		m.latestRound = nil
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
	if ev.anchorCode != "" {
		m.anchorMsgCode = ev.anchorCode
		m.restoreAnchor = true
	}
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
	if !now.IsZero() {
		m.lastNow = now
		if m.noticeText != "" && !m.noticeExpiresAt.IsZero() && now.After(m.noticeExpiresAt) {
			m.noticeText = ""
			m.noticeExpiresAt = time.Time{}
		}
	}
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

func (m *Model) handleLatestRoundLoaded(ev groupLatestRoundLoadedMsg) {
	if ev.groupID != m.activeGroupID {
		return
	}
	if ev.err != nil || ev.round.Root <= 0 {
		m.latestRound = nil
		return
	}
	r := ev.round
	m.latestRound = &r
}

func (m *Model) handleWakeDone(ev groupWakeDoneMsg, ctx pane.Context) runtime.Cmd {
	delete(m.wakingGroups, ev.groupID)
	if ev.err != nil {
		m.setNotice(kit.ToneError, "Wake failed: "+ev.err.Error(), ctx)
		return nil
	}
	res := ev.res
	switch {
	case len(res.Woken) > 0 && len(res.Failed) > 0:
		m.setNotice(kit.ToneWarning, fmt.Sprintf("Woke %d member(s), %d failed (@%s: %s)", len(res.Woken), len(res.Failed), res.Failed[0].Alias, res.Failed[0].Error), ctx)
	case len(res.Woken) > 0:
		msg := fmt.Sprintf("Woke %d member(s)", len(res.Woken))
		if res.ResumedCount > 0 {
			msg += fmt.Sprintf(" · %d resumed", res.ResumedCount)
		}
		m.setNotice(kit.ToneSuccess, msg, ctx)
	case len(res.Failed) > 0:
		m.setNotice(kit.ToneError, fmt.Sprintf("Wake failed for %d member(s) (@%s: %s)", len(res.Failed), res.Failed[0].Alias, res.Failed[0].Error), ctx)
	case res.AlreadyWaking > 0:
		m.setNotice(kit.ToneInfo, fmt.Sprintf("%d member(s) already waking", res.AlreadyWaking), ctx)
	default:
		m.setNotice(kit.ToneInfo, fmt.Sprintf("All %d member(s) are already online", res.AlreadyOnline), ctx)
	}
	if m.activeGroupID != "" {
		return m.loadDetailCmd(m.activeGroupID)
	}
	return nil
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
		tone := msg.noticeTone
		if tone == kit.ToneNeutral {
			tone = kit.ToneSuccess
		}
		m.setNotice(tone, msg.notice, ctx)
	}
	if msg.openTasks && ctx.HostAction != nil {
		ctx.HostAction(pane.HostAction{Kind: "open_tasks"})
	}
	if msg.op == "clear" {
		m.resetGroupViewState()
		m.historyDisp = make(map[string][]appport.GroupDispatch)
		m.mdCache = kit.NewMarkdownCache(256)
	}
	if msg.op == "delete" {
		delete(m.drafts, m.activeGroupID)
		m.setActiveGroupID("")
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
	src := m.activeMessagesSource()
	intentByCode := buildIntentMap(src)
	for _, msg := range src {
		switch classifyGroupMessage(msg, intentByCode) {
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
	intentByCode := buildIntentMap(src)
	keyRounds := make(map[int64]bool)
	cats := make([]msgCategory, len(src))
	for i, msg := range src {
		c := classifyGroupMessage(msg, intentByCode)
		cats[i] = c
		if (c == msgCatDecision || c == msgCatSummary) && msg.RoundSeq > 0 {
			keyRounds[msg.RoundSeq] = true
		}
	}
	sender := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.filterSender, "@")))
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	out := make([]appport.GroupMessageSummary, 0, len(src))
	for i, msg := range src {
		cat := cats[i]
		switch m.scope {
		case scopeKey:
			isKeyRoot := msg.RoundSeq > 0 && msg.GroupSeq == msg.RoundSeq && keyRounds[msg.RoundSeq]
			if cat != msgCatDecision && cat != msgCatSummary && !isKeyRoot {
				continue
			}
		case scopeTasks:
			if cat != msgCatTask && cat != msgCatCouncilStage && cat != msgCatGoal && cat != msgCatCallback && !strings.EqualFold(msg.Intent, "council") {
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
	rows := m.filteredRailRoster()
	out := make([]appport.GroupMemberSummary, len(rows))
	for i, r := range rows {
		out[i] = r.member
	}
	return out
}
