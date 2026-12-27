package agent

import (
	"fmt"
	"slices"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *Model) handleStreamMsg(msg store.AgentStreamMsg, ctx pane.Context) runtime.Cmd {
	targetUID := msg.PaneUID
	if targetUID == "" {
		targetUID = msg.Event.PaneUID
	}
	if targetUID != "" && m.paneUID != "" && targetUID != m.paneUID {
		return nil
	}

	ev := msg.Event
	if ev.ResyncRequired || ev.Kind == "resync_required" {
		m.resyncPending = true
		if m.agent != nil {
			if !m.snapshotLoading {
				m.snapshotLoading = true
				m.resyncQueued = false
				return m.fetchSnapshotCmd()
			}
			m.resyncQueued = true
		}
		return nil
	}

	switch ev.Kind {
	case "snapshot":
		if ev.Snapshot != nil {
			if !m.resyncPending && ev.Revision > 0 && ev.Revision < m.revision {
				return nil
			}
			m.resyncPending = false
			return m.applySnapshot(*ev.Snapshot, ev.Revision, ctx)
		}
	case "delta":
		if m.isStaleIncrementalEvent(ev.Revision) {
			return nil
		}
		m.applyDelta(ev)
		if !m.hasSnapshot {
			return m.maybeInitialFetch()
		}
	case "item":
		if m.isStaleIncrementalEvent(ev.Revision) {
			return nil
		}
		m.applyItem(ev)
		if !m.hasSnapshot {
			return m.maybeInitialFetch()
		}
	case "permissions":
		if m.isStaleIncrementalEvent(ev.Revision) {
			return nil
		}
		m.applyPermissions(ev.Permissions)
		if ev.Revision > m.revision {
			m.revision = ev.Revision
		}
	case "meta":
		if m.isStaleIncrementalEvent(ev.Revision) {
			return nil
		}
		if ev.Meta != nil {
			return m.applyMeta(*ev.Meta, ev.Revision, ctx)
		}
	}
	return nil
}

func (m *Model) isStaleIncrementalEvent(evRev uint64) bool {
	if evRev == 0 {
		return false
	}
	// A full snapshot at snapshotRevision already contains every delta/item/meta
	// up through snapshotRevision; drop duplicate/stale events <= snapshotRevision
	// or strictly older than the latest applied stream revision.
	if m.snapshotRevision > 0 && evRev <= m.snapshotRevision {
		return true
	}
	return m.revision > 0 && evRev < m.revision
}

func (m *Model) handleSnapshotMsg(msg agentSnapshotMsg, ctx pane.Context) runtime.Cmd {
	m.snapshotLoading = false
	followUp := m.resyncQueued
	m.resyncQueued = false
	if msg.err != nil {
		m.setNotice(fmt.Sprintf("Snapshot error: %v", msg.err), kit.ToneError, ctx)
		if followUp && m.agent != nil {
			m.snapshotLoading = true
			return m.fetchSnapshotCmd()
		}
		return nil
	}
	// Do not clobber a newer live stream revision with an older fallback snapshot,
	// unless an explicit resync_required requested full authoritative recovery.
	if !m.resyncPending && m.revision > 0 && msg.snap.Revision < m.revision {
		return nil
	}
	if !m.resyncPending && len(m.items) > 0 && len(msg.snap.Items) == 0 && msg.snap.Revision == 0 {
		m.hasSnapshot = true
		return nil
	}
	m.resyncPending = false
	draftCmd := m.applySnapshot(msg.snap, msg.snap.Revision, ctx)
	if followUp && m.agent != nil {
		m.resyncPending = true
		m.snapshotLoading = true
		return runtime.Batch(draftCmd, m.fetchSnapshotCmd())
	}
	return draftCmd
}

func (m *Model) applySnapshot(snap appport.AgentTranscriptSnapshot, evRev uint64, ctx pane.Context) runtime.Cmd {
	m.hasSnapshot = true
	m.snapshotFetched = true
	if evRev > snap.Revision {
		m.revision = evRev
	} else {
		m.revision = snap.Revision
	}
	m.snapshotRevision = m.revision
	m.sessionID = snap.SessionID
	if snap.AgentID != "" {
		m.agentID = snap.AgentID
	}
	m.isNative = snap.IsNative
	m.providerID = snap.ProviderID
	m.model = snap.Model
	m.mode = snap.Mode
	m.reasoningEffort = snap.ReasoningEffort
	m.state = snap.State
	m.turnActive = snap.TurnActive
	m.lastError = snap.LastError
	m.inputTokens = snap.InputTokens
	m.outputTokens = snap.OutputTokens
	m.lastPromptTokens = snap.LastPromptTokens
	m.contextWindow = snap.ContextWindow
	m.fallbackWindow = snap.FallbackWindow
	m.promptEstimated = snap.PromptEstimated
	m.lastCacheRead = snap.LastCacheRead
	m.hasPricing = snap.HasPricing
	m.costUSD = snap.CostUSD
	m.outputTokensPerSecond = snap.OutputTokensPerSecond
	m.speedEstimated = snap.SpeedEstimated
	m.depth.turnStartedAt = snap.TurnStartedAt
	if snap.ThinkingDisplay != "" && snap.ThinkingDisplay != m.depth.thinkingDisplay {
		m.depth.thinkingDisplay = snap.ThinkingDisplay
		if snap.ThinkingDisplay == "expanded" || snap.ThinkingDisplay == "hidden" {
			for i, it := range m.items {
				if it.Kind == "thinking" {
					delete(m.expandedItems, itemKey(i, it))
					delete(m.expandedItems, "item:"+itemKey(i, it))
				}
			}
		}
	}
	m.depth.verification = snap.Verification
	m.depth.plan = slices.Clone(snap.Plan)
	if !m.depth.planManualToggle {
		m.depth.planExpanded = planHasIncompleteSteps(m.depth.plan)
	}
	m.depth.goal = snap.Goal
	m.depth.loop = snap.Loop
	m.queuedCount = len(snap.Queued)
	if len(snap.Queued) > 0 {
		m.queuedTexts = slices.Clone(snap.Queued)
	} else {
		m.queuedTexts = nil
	}
	m.depth.draft = snap.Draft
	draftCmd := m.restoreDraft(ctx)

	// Copy items defensively and rebuild O(1) ID lookup index.
	m.items = slices.Clone(snap.Items)
	clear(m.itemIndexByID)
	liveKeys := make(map[string]struct{}, len(m.items)*2)
	for i, it := range m.items {
		if it.ID != "" {
			m.itemIndexByID[it.ID] = i
		}
		k := itemKey(i, it)
		liveKeys[k] = struct{}{}
		liveKeys["group:"+k] = struct{}{}
	}
	for k := range m.toolDiffs {
		if _, alive := liveKeys[k]; !alive {
			delete(m.toolDiffs, k)
		}
	}
	for k := range m.expandedItems {
		if _, alive := liveKeys[k]; !alive {
			delete(m.expandedItems, k)
		}
	}
	m.applyPermissions(snap.Permissions)
	m.syncCardSliceLen()
	m.invalidateAllCards()
	m.clampSelection()
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	return draftCmd
}

func (m *Model) applyDelta(ev appport.AgentStreamEvent) {
	if ev.Revision > m.revision {
		m.revision = ev.Revision
	}
	idx := -1
	if ev.ItemID != "" {
		if found, ok := m.itemIndexByID[ev.ItemID]; ok && found >= 0 && found < len(m.items) {
			idx = found
		}
	}
	if idx < 0 && len(m.items) > 0 && ev.ItemID == "" {
		last := len(m.items) - 1
		if ev.ItemKind == "" || m.items[last].Kind == ev.ItemKind {
			idx = last
		}
	}

	if idx >= 0 {
		// Append directly onto target item without reallocating historical items slice.
		m.items[idx].Text += ev.AppendText
		m.invalidateCard(idx)
	} else {
		kind := ev.ItemKind
		if kind == "" {
			kind = "assistant"
		}
		it := appport.TranscriptItem{
			ID:        ev.ItemID,
			Kind:      kind,
			Text:      ev.AppendText,
			CreatedAt: time.Now(),
		}
		m.items = append(m.items, it)
		idx = len(m.items) - 1
		if it.ID != "" {
			m.itemIndexByID[it.ID] = idx
		}
		m.syncCardSliceLen()
		m.invalidateCard(idx)
	}
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
}

func (m *Model) invalidateItemAndExploratoryNeighbors(idx int) {
	m.invalidateCard(idx)
	prev := idx - 1
	for prev > 0 && m.items[prev].Kind == "thinking" {
		m.invalidateCard(prev)
		prev--
	}
	next := idx + 1
	for next+1 < len(m.items) && m.items[next].Kind == "thinking" {
		m.invalidateCard(next)
		next++
	}
	for _, neighbor := range []int{prev, idx - 1, idx, idx + 1, next} {
		if neighbor < 0 || neighbor >= len(m.items) {
			continue
		}
		if gs, ge, grouped := m.exploratoryGroupRunAt(neighbor); grouped {
			for j := gs; j <= ge; j++ {
				m.invalidateCard(j)
			}
		} else {
			m.invalidateCard(neighbor)
		}
	}
}

func (m *Model) applyItem(ev appport.AgentStreamEvent) {
	if ev.Revision > m.revision {
		m.revision = ev.Revision
	}
	if ev.Item == nil {
		return
	}
	it := *ev.Item
	if it.ID == "" && ev.ItemID != "" {
		it.ID = ev.ItemID
	}
	if it.Kind == "" && ev.ItemKind != "" {
		it.Kind = ev.ItemKind
	}

	if it.ID != "" {
		if idx, ok := m.itemIndexByID[it.ID]; ok && idx >= 0 && idx < len(m.items) {
			m.invalidateItemAndExploratoryNeighbors(idx)
			m.items[idx] = it
			m.invalidateItemAndExploratoryNeighbors(idx)
			delete(m.toolDiffs, itemKey(idx, it))
			if m.search.active && m.search.query != "" {
				m.search.dirty = true
			}
			return
		}
	}

	m.items = append(m.items, it)
	idx := len(m.items) - 1
	if it.ID != "" {
		m.itemIndexByID[it.ID] = idx
	}
	m.syncCardSliceLen()
	m.invalidateItemAndExploratoryNeighbors(idx)
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
}

func (m *Model) applyPermissions(perms []appport.PermissionItem) {
	if len(perms) == 0 {
		m.permissions = nil
		m.resolvingPermID = ""
		m.permDetailOpen = false
		m.permDetailID = ""
		m.permDetailScroll = 0
		clear(m.permSeenAt)
		return
	}
	if m.permSeenAt == nil {
		m.permSeenAt = make(map[string]time.Time)
	}
	now := m.nowTime()
	cp := make([]appport.PermissionItem, len(perms))
	stillResolving := false
	for i, p := range perms {
		item := p
		if len(p.Options) > 0 {
			item.Options = slices.Clone(p.Options)
		}
		if m.resolvingPermID != "" && item.ID == m.resolvingPermID {
			stillResolving = true
		}
		cp[i] = item
	}
	// Track grace window strictly for the front-most visible permission starting when
	// it first appears on screen (never backdating CreatedAt or pre-arming queued items).
	frontID := cp[0].ID
	for id := range m.permSeenAt {
		if id != frontID {
			delete(m.permSeenAt, id)
		}
	}
	if frontID != "" {
		if _, seen := m.permSeenAt[frontID]; !seen {
			m.permSeenAt[frontID] = now
		}
	}
	m.permissions = cp
	if !stillResolving {
		m.resolvingPermID = ""
	}
	if m.permDetailOpen && cp[0].ID != m.permDetailID {
		m.permDetailOpen = false
		m.permDetailID = ""
		m.permDetailScroll = 0
	}
}

func (m *Model) applyMeta(meta appport.AgentMetaDelta, rev uint64, ctx pane.Context) runtime.Cmd {
	if rev > m.revision {
		m.revision = rev
	}
	if meta.State != "" {
		m.state = meta.State
	}
	wasActive := m.turnActive
	m.turnActive = meta.TurnActive
	if !m.turnActive {
		m.queuedCount = 0
		m.queuedTexts = nil
	}
	if wasActive != m.turnActive {
		m.invalidateAllCards()
	}
	m.lastError = meta.LastError
	if meta.IsNative {
		m.isNative = true
	}
	if meta.ProviderID != "" {
		m.providerID = meta.ProviderID
	}
	if meta.Model != "" {
		m.model = meta.Model
	}
	if meta.Mode != "" {
		m.mode = meta.Mode
	}
	if meta.ReasoningEffort != nil {
		m.reasoningEffort = *meta.ReasoningEffort
	}
	if meta.InputTokens > 0 {
		m.inputTokens = meta.InputTokens
	}
	if meta.OutputTokens > 0 {
		m.outputTokens = meta.OutputTokens
	}
	if meta.LastPromptTokens > 0 {
		m.lastPromptTokens = meta.LastPromptTokens
		m.promptEstimated = meta.PromptEstimated
		m.lastCacheRead = meta.LastCacheRead
	}
	if meta.ContextWindow > 0 {
		m.contextWindow = meta.ContextWindow
	}
	if meta.FallbackWindow > 0 {
		m.fallbackWindow = meta.FallbackWindow
	}
	if meta.HasPricing {
		m.hasPricing = true
	}
	if meta.CostUSD > 0 {
		m.costUSD = meta.CostUSD
	}
	if meta.OutputTokensPerSecond > 0 {
		m.outputTokensPerSecond = meta.OutputTokensPerSecond
		m.speedEstimated = meta.SpeedEstimated
	}
	if meta.TurnStartedAt != nil {
		m.depth.turnStartedAt = *meta.TurnStartedAt
	}
	if meta.ThinkingDisplay != "" && meta.ThinkingDisplay != m.depth.thinkingDisplay {
		m.depth.thinkingDisplay = meta.ThinkingDisplay
		for i, it := range m.items {
			if it.Kind == "thinking" {
				delete(m.expandedItems, itemKey(i, it))
			}
		}
		m.invalidateAllCards()
		if m.search.active && m.search.query != "" {
			m.search.dirty = true
		}
	}
	if meta.Verification != nil {
		m.depth.verification = *meta.Verification
	}
	if meta.HasPlan {
		m.depth.plan = slices.Clone(meta.Plan)
		if !m.depth.planManualToggle {
			m.depth.planExpanded = planHasIncompleteSteps(m.depth.plan)
		}
	}
	if meta.HasGoal {
		m.depth.goal = meta.Goal
	}
	if meta.HasLoop {
		m.depth.loop = meta.Loop
	}
	if meta.HasQueued {
		m.queuedCount = len(meta.Queued)
		m.queuedTexts = slices.Clone(meta.Queued)
	}
	if meta.Draft != nil {
		m.depth.draft = *meta.Draft
	}
	return m.restoreDraft(ctx)
}

// Snapshots signal that a draft exists. Only TakeDraft returns the exact text
// removed by the backend, including messages queued after the snapshot.
func (m *Model) restoreDraft(ctx pane.Context) runtime.Cmd {
	d := &m.depth
	if d.draft == "" {
		d.restoredDraft = ""
	}
	if m.turnActive || m.composer == nil || d.draft == "" || d.draftPending || d.draft == d.restoredDraft {
		return nil
	}
	draftCmd := m.takeDraftCmd()
	if draftCmd == nil {
		// Clients without atomic draft retrieval can only restore the snapshot.
		d.restoredDraft = d.draft
		m.prependDraft(d.draft, ctx)
	} else {
		d.draftPending = true
	}
	return draftCmd
}

func (m *Model) prependDraft(text string, ctx pane.Context) {
	if m.composer.PrependText(text) {
		m.setNotice("Unsent messages restored", kit.ToneInfo, ctx)
	}
}

func (m *Model) finishDraft(msg takeDraftMsg, ctx pane.Context) runtime.Cmd {
	d := &m.depth
	if !d.draftPending {
		return nil
	}
	d.draftPending = false
	if msg.err != nil {
		m.setNotice("Could not restore unsent messages: "+msg.err.Error(), kit.ToneWarning, ctx)
		return nil
	}
	m.prependDraft(msg.draft, ctx)
	if d.draft == msg.requested || d.draft == msg.draft {
		d.draft = ""
	}
	return m.restoreDraft(ctx)
}
