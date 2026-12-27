package agent

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

const doubleEscRewindWindow = 450 * time.Millisecond

func (m *Model) handlePaste(text string, ctx pane.Context) runtime.Cmd {
	if m.hasAgentCfgOverlay() {
		if m.cfgOverlay.remote != nil && m.cfgOverlay.remote.filter != nil {
			if m.cfgOverlay.remote.filter.Insert(text) {
				m.cfgOverlay.remote.selected = 0
				m.cfgOverlay.remote.scroll = 0
			}
		} else if m.cfgOverlay.form != nil {
			m.cfgOverlay.form.HandlePaste(text)
		} else if m.cfgOverlay.presetPicker != nil {
			if m.cfgOverlay.presetPicker.Input.Insert(text) {
				m.cfgOverlay.presetPicker.Refilter()
			}
		} else if m.cfgOverlay.tab == agentCfgModels && m.cfgOverlay.modelFilterActive && m.cfgOverlay.modelFilter != nil {
			if m.cfgOverlay.modelFilter.Insert(text) {
				m.cfgOverlay.selected = 0
				m.cfgOverlay.scroll = 0
				m.rebuildAgentCfgRows()
			}
		}
		return nil
	}
	if m.hasDepthModal() {
		if m.depth.formKind != formNone && m.depth.formModal != nil {
			m.depth.formModal.HandlePaste(text)
		}
		return nil
	}
	if m.permDetailOpen && len(m.permissions) > 0 {
		return nil
	}
	if m.activePicker != pickerNone && m.picker != nil {
		if m.picker.Input.Insert(text) {
			m.picker.Refilter()
		}
		return nil
	}
	if m.search.active {
		m.insertSearchText(text)
		return nil
	}
	m.composerFocused = true
	m.composer.Focused = true
	if m.tryAttachDroppedPaths(text, ctx) {
		return nil
	}
	act := m.composer.HandlePaste(text)
	if act.Changed {
		return m.syncComposerTriggers()
	}
	return nil
}

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if ev == nil {
		return nil
	}
	if kit.NormalizeKey(ev) != "escape" {
		m.depth.lastEscAt = time.Time{}
	}

	// 0a. Active Agent Configuration overlay (Providers / Models / API Keys / MCP / Skills / Safety) owns keys.
	if m.hasAgentCfgOverlay() {
		return m.handleAgentCfgKey(ev, ctx)
	}

	// 0. Active Wave C2 modals (/goal, /loop, rewind confirm, MCP/paste/help) own keys.
	if m.hasDepthModal() {
		return m.handleDepthModalKey(ev, ctx)
	}

	// 1. Active anchored header dropdown (Model / Mode) owns keys.
	if m.dropdownKind != dropdownNone {
		return m.handleDropdownKey(ev, ctx)
	}

	// 2. Active inline modal pickers (/rewind, /resume) own all keys.
	if m.activePicker != pickerNone {
		return m.handlePickerKey(ev, ctx)
	}

	name := kit.NormalizeKey(ev)

	// 2b. Open Permission Details modal owns keys above inline search bar.
	if m.permDetailOpen {
		if len(m.permissions) == 0 {
			m.closePermissionDetails()
		} else if cmd, handled := m.handlePermissionKey(name, ctx); handled {
			return cmd
		}
	}

	// 2c. Active inline search bar owns keys while visible.
	if m.search.active {
		if m.handleSearchKey(ev) {
			return nil
		}
	}

	// 3. Global pane-level shortcuts for pending permission approvals.
	if len(m.permissions) > 0 {
		if cmd, handled := m.handlePermissionKey(name, ctx); handled {
			return cmd
		}
	}

	// 4. Transcript paging works smoothly even when composer is focused.
	if !m.atPopup.open && !m.slashPopup.open {
		switch name {
		case "pageup":
			m.pageScroll(-1)
			return nil
		case "pagedown":
			m.pageScroll(1)
			return nil
		}
	}

	// 5. Composer-focused mode.
	if m.composerFocused {
		return m.handleComposerKey(ev, name, ctx)
	}

	// 6. Transcript browse mode.
	return m.handleTranscriptKey(name, ctx)
}

func (m *Model) handleComposerKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	if m.atPopup.open {
		if cmd, handled := m.handleAtPopupKey(name, ctx); handled {
			return cmd
		}
	}
	if m.slashPopup.open {
		if cmd, handled := m.handleSlashPopupKey(name); handled {
			return cmd
		}
	}
	if cmd, handled := m.handleWelcomeKey(name, ctx); handled {
		return cmd
	}

	switch name {
	case "tab", "shift+tab":
		return m.cycleModeCmd()

	case "ctrl+r":
		m.openHistoryPicker(ctx)
		return nil

	case "ctrl+v":
		return m.readClipboardImageCmd()

	case "ctrl+o":
		return m.toggleLatestThinkingCmd(ctx)

	case "ctrl+t":
		if len(m.depth.plan) > 0 {
			m.depth.planManualToggle = true
			m.depth.planExpanded = !m.depth.planExpanded
		}
		return nil

	case "ctrl+g":
		if !m.turnActive || !m.isNative {
			return nil
		}
		if text, ok := m.composer.PeekSubmit(); ok {
			m.closeComposerPopups()
			return m.submitComposerTextWithMode(text, true, ctx)
		}
		return nil

	case "enter":
		if text, ok := m.composer.PeekSubmit(); ok {
			m.closeComposerPopups()
			return m.submitComposerTextWithMode(text, false, ctx)
		}
		return nil

	case "ctrl+c":
		if m.turnActive {
			m.setNotice("Cancelling…", kit.ToneWarning, ctx)
			return m.cancelAgentCmd()
		}
		if !m.composer.Empty() || len(m.composer.Attachments) > 0 {
			m.composer.Clear()
			m.composer.ClearAttachments()
			m.depth.pendingImages = nil
			m.closeComposerPopups()
			m.setNotice("Draft cleared", kit.ToneNeutral, ctx)
		}
		return nil

	case "alt+e":
		if p, ok := m.composer.ActivePaste(); ok {
			m.openPasteEditorForm(p)
			return nil
		}
		m.setNotice("No folded paste to edit", kit.ToneNeutral, ctx)
		return nil

	case "escape":
		if m.atPopup.open || m.slashPopup.open {
			m.closeComposerPopups()
			return nil
		}
		if m.turnActive {
			m.depth.lastEscAt = time.Time{}
			m.setNotice("Cancelled agent turn", kit.ToneWarning, ctx)
			return m.cancelAgentCmd()
		}
		now := m.nowTime()
		if !m.depth.lastEscAt.IsZero() && now.Sub(m.depth.lastEscAt) <= doubleEscRewindWindow {
			m.depth.lastEscAt = time.Time{}
			m.openRewindPicker()
			return m.listRewindPointsCmd()
		}
		m.depth.lastEscAt = now
		// Switch focus to transcript browsing mode so user can navigate & toggle cards.
		m.composerFocused = false
		m.composer.Focused = false
		if m.selectedItem < 0 && len(m.items) > 0 {
			m.selectNearestCollapsible()
		}
		return nil
	}

	if name == "up" {
		m.ensureHistoryLoaded()
	}
	act := m.composer.HandleKey(ev)
	if act.Submitted {
		m.closeComposerPopups()
		return m.submitComposerText(act.Text, ctx)
	}
	if act.Changed || act.Handled {
		return m.syncComposerTriggers()
	}
	return nil
}

func (m *Model) handleTranscriptKey(name string, ctx pane.Context) runtime.Cmd {
	switch name {
	case "escape":
		if m.turnActive {
			m.depth.lastEscAt = time.Time{}
			m.setNotice("Cancelled agent turn", kit.ToneWarning, ctx)
			return m.cancelAgentCmd()
		}
		now := m.nowTime()
		if !m.depth.lastEscAt.IsZero() && now.Sub(m.depth.lastEscAt) <= doubleEscRewindWindow {
			m.depth.lastEscAt = time.Time{}
			m.composerFocused = true
			m.composer.Focused = true
			m.openRewindPicker()
			return m.listRewindPointsCmd()
		}
		m.depth.lastEscAt = now
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "i":
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "ctrl+o":
		return m.toggleLatestThinkingCmd(ctx)
	case "t":
		m.toggleAllThinkingBlocks(ctx)
		return nil
	case "[", "]":
		m.selectCollapsibleBlock(name)
		return nil
	case "{", "}":
		m.selectCopyTarget(name)
		return nil
	case "ctrl+u":
		m.pageScroll(-1)
		return nil
	case "ctrl+d":
		m.pageScroll(1)
		return nil
	case "/":
		m.openSearch()
		return nil
	case "up", "k":
		m.scrollBy(-1)
		return nil
	case "down", "j":
		m.scrollBy(1)
		return nil
	case "home", "g":
		m.scrollToTop()
		return nil
	case "end", "G", "shift+g":
		m.jumpToLatest()
		m.selectedTarget = ""
		return nil
	case "enter", "space":
		if strings.HasPrefix(m.selectedTarget, "group:") {
			m.toggleItemExpanded(m.selectedTarget)
			return nil
		}
		if m.selectedTarget != "" && !strings.HasPrefix(m.selectedTarget, "msg:") && !strings.HasPrefix(m.selectedTarget, "code:") {
			m.toggleItemExpanded(m.selectedTarget)
			return nil
		}
		if m.selectedItem >= 0 && m.selectedItem < len(m.items) {
			it := m.items[m.selectedItem]
			if gs, _, grouped := m.exploratoryGroupRunAt(m.selectedItem); grouped && m.selectedItem == gs {
				gKey := explorationGroupKey(gs, it)
				m.toggleItemExpanded(gKey)
				return nil
			}
			if it.Kind == "thinking" || it.Kind == "tool" {
				m.toggleItemExpanded(itemKey(m.selectedItem, it))
				return nil
			}
		}
		if name == "space" {
			blocks := m.collapsibleBlockTargets()
			if len(blocks) > 0 {
				last := blocks[len(blocks)-1]
				m.selectedTarget = last.targetID
				m.selectedItem = last.itemIdx
				m.toggleItemExpanded(last.targetID)
			}
			return nil
		}
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "y":
		m.yankAgentSelection(false, ctx)
		return nil
	case "Y", "shift+y":
		m.yankAgentSelection(true, ctx)
		return nil
	case "ctrl+c":
		if m.turnActive {
			m.setNotice("Cancelling…", kit.ToneWarning, ctx)
			return m.cancelAgentCmd()
		}
	}
	return nil
}

func (m *Model) isItemVisible(idx int) bool {
	if idx < 0 || idx >= len(m.items) {
		return false
	}
	if m.items[idx].Kind == "thinking" && m.depth.thinkingDisplay == "hidden" && !m.expandedItems[itemKey(idx, m.items[idx])] {
		return false
	}
	if gs, _, grouped := m.exploratoryGroupRunAt(idx); grouped && idx > gs {
		gKey := explorationGroupKey(gs, m.items[gs])
		if !m.expandedItems[gKey] {
			return false
		}
	}
	return true
}

func (m *Model) toggleAllThinkingBlocks(ctx pane.Context) {
	var indices []int
	anyCollapsed := false
	for i, it := range m.items {
		if it.Kind != "thinking" {
			continue
		}
		indices = append(indices, i)
		key := itemKey(i, it)
		exp, hasManual := m.expandedItems[key]
		if !hasManual {
			exp = m.depth.thinkingDisplay == "expanded"
		}
		if !exp {
			anyCollapsed = true
		}
	}
	if len(indices) == 0 {
		m.setNotice("No thinking blocks in this conversation", kit.ToneNeutral, ctx)
		return
	}
	if m.depth.thinkingDisplay == "hidden" {
		m.depth.thinkingDisplay = "collapsed"
		anyCollapsed = true
	}
	for _, i := range indices {
		m.expandedItems[itemKey(i, m.items[i])] = anyCollapsed
		m.invalidateCard(i)
	}
	if anyCollapsed {
		m.setNotice(fmt.Sprintf("Expanded %d thinking block(s)", len(indices)), kit.ToneInfo, ctx)
	} else {
		m.setNotice(fmt.Sprintf("Collapsed %d thinking block(s)", len(indices)), kit.ToneInfo, ctx)
	}
}

func (m *Model) stepVisibleItem(from, dir int) int {
	for i := from + dir; i >= 0 && i < len(m.items); i += dir {
		if m.isItemVisible(i) {
			return i
		}
	}
	return from
}

type browseTarget struct {
	targetID string
	itemIdx  int
	vRow     int
}

func (m *Model) collapsibleBlockTargets() []browseTarget {
	m.ensureLayoutReady()
	var out []browseTarget
	for i := range m.cards {
		if i+1 >= len(m.cardOffsets) {
			break
		}
		base := m.cardOffsets[i]
		for rIdx, row := range m.cards[i].rows {
			if row.toggleCard && row.targetID != "" {
				out = append(out, browseTarget{
					targetID: row.targetID,
					itemIdx:  row.itemIdx,
					vRow:     base + rIdx,
				})
			}
		}
	}
	return out
}

func (m *Model) copyBlockTargets() []browseTarget {
	m.ensureLayoutReady()
	var out []browseTarget
	seen := make(map[string]struct{})
	for i := range m.cards {
		if i+1 >= len(m.cardOffsets) {
			break
		}
		base := m.cardOffsets[i]
		for rIdx, row := range m.cards[i].rows {
			if strings.HasPrefix(row.targetID, "msg:") || strings.HasPrefix(row.targetID, "code:") {
				if _, dup := seen[row.targetID]; dup {
					continue
				}
				seen[row.targetID] = struct{}{}
				out = append(out, browseTarget{
					targetID: row.targetID,
					itemIdx:  row.itemIdx,
					vRow:     base + rIdx,
				})
			}
		}
	}
	return out
}

func (m *Model) selectCollapsibleBlock(key string) {
	blocks := m.collapsibleBlockTargets()
	if len(blocks) == 0 {
		return
	}
	cur := -1
	for i, b := range blocks {
		if b.targetID == m.selectedTarget {
			cur = i
			break
		}
	}
	if cur < 0 {
		// Start from the most recent collapsible block on either [ or ].
		cur = len(blocks) - 1
	} else if key == "[" {
		cur = max(0, cur-1)
	} else {
		cur = min(len(blocks)-1, cur+1)
	}
	chosen := blocks[cur]
	m.selectedTarget = chosen.targetID
	m.selectedItem = chosen.itemIdx
	m.ensureRowVisible(chosen.vRow)
}

func (m *Model) selectCopyTarget(key string) {
	targets := m.copyBlockTargets()
	if len(targets) == 0 {
		return
	}
	cur := -1
	for i, t := range targets {
		if t.targetID == m.selectedTarget {
			cur = i
			break
		}
	}
	if cur < 0 {
		cur = len(targets) - 1
	} else if key == "{" {
		cur = max(0, cur-1)
	} else {
		cur = min(len(targets)-1, cur+1)
	}
	chosen := targets[cur]
	m.selectedTarget = chosen.targetID
	m.selectedItem = chosen.itemIdx
	m.ensureRowVisible(chosen.vRow)
}

func (m *Model) selectNearestCollapsible() {
	blocks := m.collapsibleBlockTargets()
	if len(blocks) > 0 {
		last := blocks[len(blocks)-1]
		m.selectedTarget = last.targetID
		m.selectedItem = last.itemIdx
		return
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.isItemVisible(i) {
			m.selectedItem = i
			m.selectedTarget = itemKey(i, m.items[i])
			if m.items[i].Kind == "assistant" {
				m.selectedTarget = "msg:" + m.selectedTarget
			}
			return
		}
	}
}

func (m *Model) copyCodeByTarget(codeTarget string, ctx pane.Context) bool {
	if !strings.HasPrefix(codeTarget, "code:") {
		return false
	}
	rest := strings.TrimPrefix(codeTarget, "code:")
	colon := strings.LastIndex(rest, ":")
	if colon <= 0 {
		return false
	}
	key := rest[:colon]
	idx, err := strconv.Atoi(rest[colon+1:])
	if err != nil || idx < 0 {
		return false
	}
	for i, it := range m.items {
		if itemKey(i, it) != key || it.Kind != "assistant" {
			continue
		}
		blocks := extractMarkdownCodeBlocks(it.Text)
		if idx < len(blocks) && blocks[idx] != "" {
			if ctx.CopyText != nil {
				ctx.CopyText(blocks[idx])
			}
			m.setNotice("Copied code block", kit.ToneSuccess, ctx)
			return true
		}
		break
	}
	return false
}

func (m *Model) yankAgentSelection(codeOnly bool, ctx pane.Context) {
	if len(m.items) == 0 {
		m.setNotice("Nothing to copy yet", kit.ToneNeutral, ctx)
		return
	}
	// 1. Direct code-block selection ("code:<key>:<idx>"): both y and Y copy that exact block.
	if m.copyCodeByTarget(m.selectedTarget, ctx) {
		return
	}

	isSelectedMsg := strings.HasPrefix(m.selectedTarget, "msg:")
	selectedMsgKey := strings.TrimPrefix(m.selectedTarget, "msg:")

	if codeOnly {
		if isSelectedMsg {
			for i, it := range m.items {
				if itemKey(i, it) == selectedMsgKey && it.Kind == "assistant" {
					blocks := extractMarkdownCodeBlocks(it.Text)
					if len(blocks) > 0 && blocks[len(blocks)-1] != "" {
						if ctx.CopyText != nil {
							ctx.CopyText(blocks[len(blocks)-1])
						}
						m.setNotice("Copied code block", kit.ToneSuccess, ctx)
						return
					}
					m.setNotice("No code block in selected reply", kit.ToneNeutral, ctx)
					return
				}
			}
		}
		if m.selectedTarget == "" && !m.followBottom && m.copyCodeByTarget(m.visibleCodeTarget, ctx) {
			return
		}
		for i := len(m.items) - 1; i >= 0; i-- {
			if m.items[i].Kind != "assistant" {
				continue
			}
			blocks := extractMarkdownCodeBlocks(m.items[i].Text)
			if len(blocks) > 0 && blocks[len(blocks)-1] != "" {
				if ctx.CopyText != nil {
					ctx.CopyText(blocks[len(blocks)-1])
				}
				m.setNotice("Copied code block", kit.ToneSuccess, ctx)
				return
			}
		}
		m.setNotice("No code block found to copy", kit.ToneNeutral, ctx)
		return
	}

	// Plain 'y': inspect selected target first.
	if m.selectedTarget != "" {
		if isSelectedMsg {
			for i, it := range m.items {
				if itemKey(i, it) == selectedMsgKey && it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
					if ctx.CopyText != nil {
						ctx.CopyText(strings.TrimSpace(it.Text))
					}
					m.setNotice("Copied assistant reply", kit.ToneSuccess, ctx)
					return
				}
			}
		} else if strings.HasPrefix(m.selectedTarget, "group:") {
			firstKey := strings.TrimPrefix(m.selectedTarget, "group:")
			for i, it := range m.items {
				if itemKey(i, it) != firstKey {
					continue
				}
				gs, ge, grouped := m.exploratoryGroupRunAt(i)
				if grouped {
					var titles []string
					for j := gs; j <= ge; j++ {
						if !isExploratoryTool(m.items[j]) {
							continue
						}
						t := strings.TrimSpace(m.items[j].Title)
						if t == "" {
							t = strings.TrimSpace(m.items[j].ToolName)
						}
						if t != "" {
							titles = append(titles, t)
						}
					}
					if len(titles) > 0 {
						if ctx.CopyText != nil {
							ctx.CopyText(strings.Join(titles, "\n"))
						}
						m.setNotice("Copied explored summary", kit.ToneSuccess, ctx)
						return
					}
				}
				break
			}
		} else {
			for i, it := range m.items {
				if itemKey(i, it) != m.selectedTarget {
					continue
				}
				switch it.Kind {
				case "assistant":
					if s := strings.TrimSpace(it.Text); s != "" {
						if ctx.CopyText != nil {
							ctx.CopyText(s)
						}
						m.setNotice("Copied assistant reply", kit.ToneSuccess, ctx)
						return
					}
				case "thinking":
					if s := strings.TrimSpace(it.Text); s != "" {
						if ctx.CopyText != nil {
							ctx.CopyText(s)
						}
						m.setNotice("Copied thinking block", kit.ToneSuccess, ctx)
						return
					}
				case "tool":
					var parts []string
					if s := strings.TrimSpace(it.Title); s != "" {
						parts = append(parts, s)
					}
					if s := strings.TrimSpace(it.Args); s != "" {
						parts = append(parts, s)
					}
					detail := strings.TrimSpace(it.Detail)
					if detail == "" {
						detail = strings.TrimSpace(it.Text)
					}
					if detail != "" {
						parts = append(parts, detail)
					} else if s := strings.TrimSpace(it.Summary); s != "" {
						parts = append(parts, s)
					}
					if len(parts) > 0 {
						if ctx.CopyText != nil {
							ctx.CopyText(strings.Join(parts, "\n"))
						}
						m.setNotice("Copied tool output", kit.ToneSuccess, ctx)
						return
					}
				}
			}
		}
	}

	// Unselected fallback: when scrolled up prefer visible assistant reply, else latest assistant reply.
	if !m.followBottom && m.visibleAssistantID != "" {
		for i, it := range m.items {
			if itemKey(i, it) == m.visibleAssistantID && it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
				if ctx.CopyText != nil {
					ctx.CopyText(strings.TrimSpace(it.Text))
				}
				m.setNotice("Copied assistant reply", kit.ToneSuccess, ctx)
				return
			}
		}
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		it := m.items[i]
		if it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
			if ctx.CopyText != nil {
				ctx.CopyText(strings.TrimSpace(it.Text))
			}
			m.setNotice("Copied assistant reply", kit.ToneSuccess, ctx)
			return
		}
	}
	m.setNotice("Nothing to copy yet", kit.ToneNeutral, ctx)
}
