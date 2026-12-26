package agent

import (
	"fmt"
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
		if cmd, handled := m.handleAtPopupKey(name); handled {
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
		m.cycleThinkingDisplay(ctx)
		return nil

	case "ctrl+t":
		if len(m.depth.plan) > 0 {
			m.depth.planExpanded = !m.depth.planExpanded
		}
		return nil

	case "ctrl+g":
		if text, ok := m.composer.Submit(); ok {
			m.closeComposerPopups()
			return m.submitComposerTextWithMode(text, true, ctx)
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
		now := m.nowTime()
		if m.composer.Empty() && !m.turnActive && !m.depth.lastEscAt.IsZero() && now.Sub(m.depth.lastEscAt) <= doubleEscRewindWindow {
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
	case "i", "escape":
		if name == "escape" && m.composer.Empty() && !m.turnActive {
			now := m.nowTime()
			if !m.depth.lastEscAt.IsZero() && now.Sub(m.depth.lastEscAt) <= doubleEscRewindWindow {
				m.depth.lastEscAt = time.Time{}
				m.composerFocused = true
				m.composer.Focused = true
				m.openRewindPicker()
				return m.listRewindPointsCmd()
			}
		}
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "ctrl+o":
		m.cycleThinkingDisplay(ctx)
		return nil
	case "t":
		m.toggleAllThinkingBlocks(ctx)
		return nil
	case "[":
		if len(m.items) > 0 {
			if m.selectedItem < 0 {
				m.selectNearestCollapsible()
			} else {
				m.selectedItem = m.stepVisibleItem(m.selectedItem, -1)
			}
			m.ensureItemVisible(m.selectedItem)
		}
		return nil
	case "]":
		if len(m.items) > 0 {
			if m.selectedItem < 0 {
				m.selectedItem = m.stepVisibleItem(-1, 1)
			} else {
				m.selectedItem = m.stepVisibleItem(m.selectedItem, 1)
			}
			m.ensureItemVisible(m.selectedItem)
		}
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
		if len(m.items) == 0 {
			return nil
		}
		next := m.stepVisibleItem(m.selectedItem, -1)
		if next < 0 || next == m.selectedItem {
			m.scrollBy(-1)
		} else {
			m.selectedItem = next
			m.ensureItemVisible(m.selectedItem)
		}
		return nil
	case "down", "j":
		if len(m.items) == 0 {
			return nil
		}
		if m.selectedItem < 0 {
			m.selectNearestCollapsible()
			if m.selectedItem >= 0 {
				m.ensureItemVisible(m.selectedItem)
			}
			return nil
		}
		next := m.stepVisibleItem(m.selectedItem, 1)
		if next < 0 || next == m.selectedItem {
			m.scrollBy(1)
		} else {
			m.selectedItem = next
			m.ensureItemVisible(m.selectedItem)
		}
		return nil
	case "home", "g":
		m.scrollToTop()
		if len(m.items) > 0 {
			m.selectedItem = 0
		}
		return nil
	case "end", "G", "shift+g":
		m.jumpToLatest()
		if len(m.items) > 0 {
			m.selectedItem = len(m.items) - 1
		}
		return nil
	case "enter", "space":
		if m.selectedItem >= 0 && m.selectedItem < len(m.items) {
			it := m.items[m.selectedItem]
			if gs, _, grouped := m.exploratoryGroupRunAt(m.selectedItem); grouped && m.selectedItem == gs {
				gKey := explorationGroupKey(gs, it)
				if !m.expandedItems[gKey] {
					m.toggleItemExpanded(gKey)
					return nil
				}
			}
			if it.Kind == "thinking" || it.Kind == "tool" {
				m.toggleItemExpanded(itemKey(m.selectedItem, it))
				return nil
			}
		}
		m.composerFocused = true
		m.composer.Focused = true
		return nil
	case "y":
		m.copySelectedTranscriptItem(ctx)
		return nil
	case "Y", "shift+y":
		m.copyLatestCodeBlock(ctx)
		return nil
	case "{":
		m.jumpReplyOrCodeBlock(-1)
		return nil
	case "}":
		m.jumpReplyOrCodeBlock(1)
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

func (m *Model) selectNearestCollapsible() {
	for i := len(m.items) - 1; i >= 0; i-- {
		if (m.items[i].Kind == "thinking" || m.items[i].Kind == "tool") && m.isItemVisible(i) {
			m.selectedItem = i
			return
		}
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.isItemVisible(i) {
			m.selectedItem = i
			return
		}
	}
}

func (m *Model) copySelectedTranscriptItem(ctx pane.Context) {
	if len(m.items) == 0 {
		return
	}
	idx := m.selectedItem
	if idx < 0 || idx >= len(m.items) {
		idx = len(m.items) - 1
	}
	it := m.items[idx]
	text := it.Text
	if text == "" {
		text = it.Detail
	}
	if text == "" {
		text = it.Summary
	}
	if text == "" {
		return
	}
	if ctx.CopyText != nil {
		ctx.CopyText(text)
	}
	m.setNotice("Copied transcript item", kit.ToneSuccess, ctx)
}

func (m *Model) copyLatestCodeBlock(ctx pane.Context) {
	if len(m.items) == 0 {
		return
	}
	start := m.selectedItem
	if start < 0 || start >= len(m.items) {
		start = len(m.items) - 1
	}
	for i := start; i >= 0; i-- {
		blocks := extractMarkdownCodeBlocks(m.items[i].Text)
		if len(blocks) > 0 {
			code := blocks[len(blocks)-1]
			if ctx.CopyText != nil {
				ctx.CopyText(code)
			}
			m.setNotice("Copied code block", kit.ToneSuccess, ctx)
			return
		}
	}
	for i := len(m.items) - 1; i > start; i-- {
		blocks := extractMarkdownCodeBlocks(m.items[i].Text)
		if len(blocks) > 0 {
			code := blocks[len(blocks)-1]
			if ctx.CopyText != nil {
				ctx.CopyText(code)
			}
			m.setNotice("Copied code block", kit.ToneSuccess, ctx)
			return
		}
	}
	m.setNotice("No code block in transcript", kit.ToneNeutral, ctx)
}

func (m *Model) jumpReplyOrCodeBlock(dir int) {
	if len(m.items) == 0 || dir == 0 {
		return
	}
	cur := m.selectedItem
	if cur < 0 {
		if dir < 0 {
			cur = len(m.items)
		} else {
			cur = -1
		}
	}
	for i := cur + dir; i >= 0 && i < len(m.items); i += dir {
		it := m.items[i]
		if it.Kind == "assistant" || len(extractMarkdownCodeBlocks(it.Text)) > 0 {
			m.selectedItem = i
			m.ensureItemVisible(i)
			return
		}
	}
}
