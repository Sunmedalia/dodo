package agent

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
)

func (m *Model) maybeInitialFetch() runtime.Cmd {
	if m == nil {
		return nil
	}
	var cmds []runtime.Cmd
	if m.agent != nil && !m.hasSnapshot && !m.snapshotFetched && !m.snapshotLoading {
		m.snapshotLoading = true
		m.snapshotFetched = true
		cmds = append(cmds, m.fetchSnapshotCmd())
	}
	if wcmd := m.maybeFetchWelcomeTools(); wcmd != nil {
		cmds = append(cmds, wcmd)
	}
	return runtime.Batch(cmds...)
}

func (m *Model) handleFrameTick(now time.Time) {
	if m.notice != nil && !m.notice.expiresAt.IsZero() && !now.Before(m.notice.expiresAt) {
		m.notice = nil
	}
	if !m.turnActive && !m.hasRunningTool() {
		return
	}
	if m.lastTickAt.IsZero() || now.Sub(m.lastTickAt) >= spinnerTickInterval {
		m.lastTickAt = now
		m.spinIdx = (m.spinIdx + 1) % len(spinnerFrames)
		// Invalidate currently running tool cards and unfinished streaming cards
		// so spinner glyphs animate smoothly while historical cards stay cached.
		for i, it := range m.items {
			if (it.Kind == "tool" && isToolRunning(it)) ||
				(m.turnActive && !it.Finished && (it.Kind == "assistant" || it.Kind == "thinking")) {
				m.invalidateCard(i)
			}
		}
	}
}

func (m *Model) hasRunningTool() bool {
	for _, it := range m.items {
		if it.Kind == "tool" && isToolRunning(it) {
			return true
		}
	}
	return false
}

func (m *Model) spinnerGlyph() string {
	return spinnerFrames[m.spinIdx%len(spinnerFrames)]
}

func (m *Model) handleFocusAction(msg pane.FocusActionMsg, ctx pane.Context) runtime.Cmd {
	if msg.PaneUID != "" && m.paneUID != "" && msg.PaneUID != m.paneUID {
		return nil
	}
	act := strings.TrimSpace(msg.Action)
	switch act {
	case "search":
		m.openSearch()
		return nil
	case "focus_composer":
		m.search.active = false
		m.search.editing = false
		m.activePicker = pickerNone
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "literal_ctrl_b":
		m.composerFocused = true
		m.composer.Focused = true
		m.composer.MoveLeft()
		return m.syncComposerTriggers()
	case "toggle_thinking", "agent.toggle_thinking":
		return m.toggleLatestThinkingCmd(ctx)
	case "open_agent_config", "agent_config":
		return m.OpenConfigTab("")
	}
	for _, prefix := range []string{"open_agent_config:", "agent_config:", "section:"} {
		if rest, ok := strings.CutPrefix(strings.ToLower(act), prefix); ok {
			return m.OpenConfigTab(rest)
		}
	}
	return nil
}

// OpenConfigTab opens the Agent Configuration overlay on the named tab
// ("providers", "models", "apikeys", "mcp", "skills", "safety").
func (m *Model) OpenConfigTab(tab string) runtime.Cmd {
	if m == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(tab)) {
	case "", "providers", "provider":
		return m.openAgentConfigOverlay(agentCfgProviders)
	case "models", "model":
		return m.openAgentConfigOverlay(agentCfgModels)
	case "apikey", "apikeys", "keys":
		return m.openAgentConfigOverlay(agentCfgAPIKeys)
	case "mcp":
		return m.openAgentConfigOverlay(agentCfgMCP)
	case "skills", "skill":
		return m.openAgentConfigOverlay(agentCfgSkills)
	case "safety", "agent-settings", "settings":
		return m.openAgentConfigOverlay(agentCfgSafety)
	default:
		return m.openAgentConfigOverlay(agentCfgProviders)
	}
}

func (m *Model) setNotice(text string, tone kit.BadgeTone, ctx pane.Context) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	m.notice = &statusNotice{
		text:      text,
		tone:      tone,
		expiresAt: time.Now().Add(defaultNoticeDuration),
	}
	if ctx.Notify != nil {
		kind := "info"
		switch tone {
		case kit.ToneSuccess:
			kind = "success"
		case kit.ToneWarning:
			kind = "warning"
		case kit.ToneError:
			kind = "error"
		}
		ctx.Notify(kind, text)
	}
}

func (m *Model) clampSelection() {
	if len(m.items) == 0 {
		m.selectedItem = -1
		return
	}
	if m.selectedItem >= len(m.items) {
		m.selectedItem = len(m.items) - 1
	}
}

func (m *Model) hasOverlayFocus() bool {
	return m.activePicker != pickerNone || m.dropdownKind != dropdownNone || m.search.active || m.hasDepthModal() || m.hasAgentCfgOverlay() || (m.permDetailOpen && len(m.permissions) > 0)
}

// MarkdownCacheStats exposes cache hit/miss/incremental telemetry for diagnostics and tests.
func (m *Model) MarkdownCacheStats() kit.MarkdownCacheStats {
	if m == nil || m.mdCache == nil {
		return kit.MarkdownCacheStats{}
	}
	return m.mdCache.Stats()
}

func resolveTheme(th theme.Theme) theme.Theme {
	if th.Name == "" && !th.IsDark {
		return theme.DarkTheme()
	}
	return th
}

func itemKey(idx int, item appport.TranscriptItem) string {
	if item.ID != "" {
		return item.ID
	}
	return fmt.Sprintf("#%d:%s", idx, item.Kind)
}

func isToolRunning(item appport.TranscriptItem) bool {
	st := strings.ToLower(strings.TrimSpace(item.ToolStatus))
	if st == "running" || st == "pending" || st == "in_progress" {
		return true
	}
	return st == "" && !item.Finished
}

func (m *Model) toggleItemExpanded(key string) bool {
	if key == "" {
		return false
	}
	rawKey := strings.TrimPrefix(key, "group:")
	isGroup := strings.HasPrefix(key, "group:")

	targetIdx := -1
	for i, it := range m.items {
		if itemKey(i, it) == rawKey {
			targetIdx = i
			break
		}
	}

	// Capture screen Y anchor before toggling so expanding/collapsing keeps
	// the toggled header pinned in place instead of snapping to bottom.
	anchorValid := false
	anchorScreenY := 0
	if targetIdx >= 0 && m.lastCardWidth > 0 && targetIdx+1 < len(m.cardOffsets) {
		viewH := m.viewportHeight()
		curScroll := m.scrollOffset
		if m.followBottom {
			curScroll = m.maxScroll(viewH)
		}
		sy := m.cardOffsets[targetIdx] - curScroll
		if sy >= 0 && sy < viewH {
			anchorValid = true
			anchorScreenY = sy
		}
	}

	cur, hasManual := m.expandedItems[key]
	if !hasManual && !isGroup && targetIdx >= 0 {
		it := m.items[targetIdx]
		switch it.Kind {
		case "thinking":
			cur = m.isThinkingExpanded(targetIdx, it)
		case "tool":
			cur = !it.Collapsed
		}
	}
	if targetIdx >= 0 {
		m.invalidateItemAndExploratoryNeighbors(targetIdx)
	}
	m.expandedItems[key] = !cur
	if targetIdx >= 0 {
		m.invalidateItemAndExploratoryNeighbors(targetIdx)
	}
	if m.search.active && m.search.query != "" {
		m.search.dirty = true
	}
	if anchorValid && targetIdx >= 0 {
		m.ensureLayoutReady()
		if targetIdx+1 < len(m.cardOffsets) {
			viewH := m.viewportHeight()
			maxOff := m.maxScroll(viewH)
			nextScroll := m.cardOffsets[targetIdx] - anchorScreenY
			if nextScroll < 0 {
				nextScroll = 0
			}
			if nextScroll > maxOff {
				nextScroll = maxOff
			}
			m.scrollOffset = nextScroll
			m.followBottom = m.scrollOffset >= maxOff
		}
	}
	return m.expandedItems[key]
}
