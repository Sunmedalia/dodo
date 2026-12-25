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

func (m *Model) handleStreamMsg(msg store.AgentStreamMsg) runtime.Cmd {
	targetUID := msg.PaneUID
	if targetUID == "" {
		targetUID = msg.Event.PaneUID
	}
	if targetUID != "" && m.paneUID != "" && targetUID != m.paneUID {
		return nil
	}

	ev := msg.Event
	if ev.ResyncRequired || ev.Kind == "resync_required" {
		if m.agent != nil && !m.snapshotLoading {
			m.snapshotLoading = true
			return m.fetchSnapshotCmd()
		}
		return nil
	}

	switch ev.Kind {
	case "snapshot":
		if ev.Snapshot != nil {
			m.applySnapshot(*ev.Snapshot, ev.Revision)
		}
	case "delta":
		m.applyDelta(ev)
		if !m.hasSnapshot {
			return m.maybeInitialFetch()
		}
	case "item":
		m.applyItem(ev)
		if !m.hasSnapshot {
			return m.maybeInitialFetch()
		}
	case "permissions":
		m.applyPermissions(ev.Permissions)
		if ev.Revision > m.revision {
			m.revision = ev.Revision
		}
	case "meta":
		if ev.Meta != nil {
			m.applyMeta(*ev.Meta, ev.Revision)
		}
	}
	return nil
}

func (m *Model) handleSnapshotMsg(msg agentSnapshotMsg, ctx pane.Context) runtime.Cmd {
	m.snapshotLoading = false
	if msg.err != nil {
		m.setNotice(fmt.Sprintf("Snapshot error: %v", msg.err), kit.ToneError, ctx)
		return nil
	}
	// Do not clobber a newer live stream revision with an older fallback snapshot.
	if m.revision > 0 && msg.snap.Revision < m.revision {
		return nil
	}
	if len(m.items) > 0 && len(msg.snap.Items) == 0 && msg.snap.Revision == 0 {
		m.hasSnapshot = true
		return nil
	}
	m.applySnapshot(msg.snap, msg.snap.Revision)
	return nil
}

func (m *Model) applySnapshot(snap appport.AgentTranscriptSnapshot, evRev uint64) {
	m.hasSnapshot = true
	m.snapshotFetched = true
	if evRev > snap.Revision {
		m.revision = evRev
	} else {
		m.revision = snap.Revision
	}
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
	if !m.turnActive {
		m.queuedCount = 0
	}

	// Copy items defensively and rebuild O(1) ID lookup index.
	m.items = slices.Clone(snap.Items)
	clear(m.itemIndexByID)
	for i, it := range m.items {
		if it.ID != "" {
			m.itemIndexByID[it.ID] = i
		}
	}
	m.applyPermissions(snap.Permissions)
	m.syncCardSliceLen()
	m.invalidateAllCards()
	m.clampSelection()
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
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
			m.items[idx] = it
			m.invalidateCard(idx)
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
	m.invalidateCard(idx)
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
}

func (m *Model) applyPermissions(perms []appport.PermissionItem) {
	if len(perms) == 0 {
		m.permissions = nil
		m.resolvingPermID = ""
		return
	}
	cp := make([]appport.PermissionItem, len(perms))
	stillResolving := false
	for i, p := range perms {
		item := p
		if len(p.Options) > 0 {
			item.Options = slices.Clone(p.Options)
		}
		if item.ID == m.resolvingPermID {
			stillResolving = true
		}
		cp[i] = item
	}
	m.permissions = cp
	if !stillResolving {
		m.resolvingPermID = ""
	}
}

func (m *Model) applyMeta(meta appport.AgentMetaDelta, rev uint64) {
	if rev > m.revision {
		m.revision = rev
	}
	if meta.State != "" {
		m.state = meta.State
	}
	m.turnActive = meta.TurnActive
	if !m.turnActive {
		m.queuedCount = 0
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
}
