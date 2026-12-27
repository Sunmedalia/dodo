package review

import (
	"strings"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.hasGitExtModal() {
		return m.handleGitExtModalKey(ev, ctx)
	}
	if m.gitModal != gitModalNone {
		return m.handleGitModalKey(ev, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.queueFilterEditing {
		return m.handleQueueFilterKey(ev, name)
	}
	if m.changesFilterEditing {
		return m.handleChangesFilterKey(ev, name, ctx)
	}
	if m.historyFilterEditing {
		return m.handleHistoryFilterKey(ev, name, ctx)
	}
	if m.gitExt.prSearchEditing {
		return m.handlePRSearchKey(ev, name, ctx)
	}
	if m.gitExt.issueSearchEditing {
		return m.handleIssueSearchKey(ev, name, ctx)
	}
	if m.searchEditing {
		return m.handleSearchInputKey(ev, name)
	}

	if m.gitPort != nil {
		switch name {
		case "1":
			return m.switchWorkbenchTab(tabReview, ctx)
		case "2":
			return m.switchWorkbenchTab(tabGitChanges, ctx)
		case "3":
			return m.switchWorkbenchTab(tabGitHistory, ctx)
		case "4":
			if m.gitAdv() != nil {
				return m.switchWorkbenchTab(tabGitPRs, ctx)
			}
		case "5":
			if m.gitAdv() != nil {
				return m.switchWorkbenchTab(tabGitIssues, ctx)
			}
		}
		if m.activeTab == tabGitChanges {
			if cmd, ok := m.handleGitChangesExtKey(name, ctx); ok {
				return cmd
			}
			return m.handleGitChangesKey(name, ctx)
		}
		if m.activeTab == tabGitHistory {
			return m.handleGitHistoryKey(name, ctx)
		}
		if m.activeTab == tabGitPRs {
			return m.handleGitPRsKey(name, ctx)
		}
		if m.activeTab == tabGitIssues {
			return m.handleGitIssuesKey(name, ctx)
		}
	}

	switch name {
	case "/":
		m.openSearch()
		return nil
	case "ctrl+f":
		if len(m.allFiles) > 0 {
			m.openQueueFilter()
		}
		return nil
	case "escape":
		if m.queueFilterQuery != "" {
			m.applyReviewQueueFilter("")
			return nil
		}
		if m.searchQuery != "" {
			m.clearSearch()
			return nil
		}
		if m.bannerText != "" {
			m.clearBanner()
			return nil
		}
		if m.lastWidth < 36 && m.focus == focusDiff && len(m.files) > 0 {
			m.focus = focusQueue
			return nil
		}
		return nil
	case "v":
		m.toggleDiffMode(ctx)
		return nil
	case "w":
		wrapped := m.diffView.ToggleWrap()
		if ctx.Notify != nil {
			if wrapped {
				ctx.Notify("info", "Soft wrap: on")
			} else {
				ctx.Notify("info", "Soft wrap: off")
			}
		}
		return nil
	case "o":
		if f, ok := m.SelectedFile(); ok && ctx.OpenFile != nil {
			ctx.OpenFile(displayPath(f), m.diffView.CurrentHunkLine())
		}
		return nil
	case "tab":
		if m.isQueueVisible(ctx.Width) {
			if m.focus == focusQueue {
				m.focus = focusDiff
			} else {
				m.focus = focusQueue
			}
		}
		return nil
	case "b":
		m.toggleQueue(ctx.Width)
		if !m.isQueueVisible(ctx.Width) {
			m.focus = focusDiff
		}
		return nil
	case "enter":
		if m.isQueueVisible(ctx.Width) && m.focus == focusQueue {
			m.focus = focusDiff
		}
		return nil
	case "j", "down":
		if m.isQueueVisible(ctx.Width) && m.focus == focusQueue {
			m.selectFileDelta(1)
		} else {
			m.diffView.ScrollBy(1)
		}
		return nil
	case "k", "up":
		if m.isQueueVisible(ctx.Width) && m.focus == focusQueue {
			m.selectFileDelta(-1)
		} else {
			m.diffView.ScrollBy(-1)
		}
		return nil
	case "]":
		m.stepReviewHunk(1, false)
		return nil
	case "[":
		m.stepReviewHunk(-1, false)
		return nil
	case "n":
		m.stepReviewHunk(1, true)
		return nil
	case "N", "shift+n":
		m.stepReviewHunk(-1, true)
		return nil
	case "p":
		m.stepReviewHunk(-1, false)
		return nil
	case "pageup":
		m.diffView.PageUp()
		return nil
	case "pagedown":
		m.diffView.PageDown()
		return nil
	case "ctrl+u":
		step := max(1, m.lastHeight/2)
		m.diffView.ScrollBy(-step)
		return nil
	case "ctrl+d":
		step := max(1, m.lastHeight/2)
		m.diffView.ScrollBy(step)
		return nil
	case "left", "h":
		if m.focus == focusDiff && m.diffView.ScrollX == 0 && m.isQueueVisible(ctx.Width) {
			m.focus = focusQueue
			return nil
		}
		m.diffView.ScrollHorizontal(-4)
		return nil
	case "right", "l":
		if m.isQueueVisible(ctx.Width) && m.focus == focusQueue {
			m.focus = focusDiff
			return nil
		}
		m.diffView.ScrollHorizontal(4)
		return nil
	case "H", "shift+h", "shift+left":
		m.diffView.ScrollHorizontal(-12)
		return nil
	case "L", "shift+l", "shift+right":
		m.diffView.ScrollHorizontal(12)
		return nil
	case "0":
		if !m.diffView.WrapLines {
			m.diffView.ScrollX = 0
		}
		return nil
	case "backspace":
		if m.focus == focusDiff && m.isQueueVisible(ctx.Width) {
			m.focus = focusQueue
		}
		return nil
	case "home", "g":
		if len(m.snapshot.Issues) > 0 && (m.focus == focusQueue || len(m.files) == 0) {
			return m.refreshCmd(m.effectiveWorkspaceID(ctx))
		}
		m.diffView.Top()
		return nil
	case "end", "G", "shift+g":
		m.diffView.Bottom()
		return nil
	case "a":
		return m.decideHunkCmd("accept_hunk", ctx)
	case "r":
		return m.decideHunkCmd("reject_hunk", ctx)
	case "A", "shift+a":
		return m.decideFileCmd("accept", ctx)
	case "R", "shift+r":
		return m.decideFileCmd("reject", ctx)
	case "u":
		return m.decideHunkCmd("undo_accept", ctx)
	case "s":
		if m.gitPort != nil {
			if f, ok := m.SelectedFile(); ok {
				rel := displayPath(f)
				op := "stage"
				if gs, ok := m.gitFileStatusFor(rel); ok && gs.Staged && !gs.Changed {
					op = "unstage"
				}
				return m.gitStageCmd(m.effectiveWorkspaceID(ctx), op, rel)
			}
		}
		return nil
	case "c":
		if m.gitPort != nil {
			m.openCommitModal()
		}
		return nil
	case "e":
		return m.expandContextCmd(ctx)
	case "ctrl+r":
		return m.refreshCmd(m.effectiveWorkspaceID(ctx))
	}
	return nil
}

func (m *Model) handleSearchInputKey(ev *tcell.EventKey, name string) runtime.Cmd {
	switch name {
	case "escape":
		m.clearSearch()
		return nil
	case "enter":
		m.searchEditing = false
		m.applySearch(m.searchInput.Value())
		return nil
	case "backspace":
		if m.searchInput.Backspace() {
			m.applySearch(m.searchInput.Value())
		}
		return nil
	case "delete":
		if m.searchInput.Delete() {
			m.applySearch(m.searchInput.Value())
		}
		return nil
	case "left":
		m.searchInput.MoveLeft()
		return nil
	case "right":
		m.searchInput.MoveRight()
		return nil
	case "home", "ctrl+a":
		m.searchInput.Home()
		return nil
	case "end", "ctrl+e":
		m.searchInput.End()
		return nil
	case "ctrl+u":
		m.searchInput.Clear()
		m.applySearch("")
		return nil
	case "ctrl+w":
		if m.searchInput.DeleteWordBack() {
			m.applySearch(m.searchInput.Value())
		}
		return nil
	case "space":
		if m.searchInput.Insert(" ") {
			m.applySearch(m.searchInput.Value())
		}
		return nil
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			if s := ev.Str(); s != "" && m.searchInput.Insert(s) {
				m.applySearch(m.searchInput.Value())
			}
		}
		return nil
	}
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if m.hasGitExtModal() {
		return m.handleGitExtModalMouse(ev, ctx)
	}
	if m.gitModal != gitModalNone {
		return m.handleGitModalMouse(ev, ctx)
	}
	w := ctx.Width
	if w <= 0 {
		w = m.lastWidth
	}
	btns := ev.Buttons()
	prevBtns := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0
	isWheel := btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0

	if m.gitPort != nil {
		if cmd, handled := m.handleGitTabMouse(ev, primaryPressed, isWheel, ctx); handled {
			return cmd
		}
	}

	if m.isQueueVisible(w) {
		if isWheel || primaryPressed {
			if handled, clickedIdx := m.fileList.HandleMouse(ev, m.hits); handled {
				m.focus = focusQueue
				if clickedIdx >= 0 && clickedIdx < len(m.files) {
					m.selectFile(clickedIdx)
				}
				return nil
			}
		}
	}
	if m.diffView.HandleMouse(ev, m.hits) {
		m.focus = focusDiff
		return nil
	}
	if !primaryPressed {
		return nil
	}
	x, y := ev.Position()
	target, ok := m.hits.Hit(x, y)
	if !ok || target.Kind != render.HitButton {
		if m.lastDiffRect.Contains(x, y) {
			m.focus = focusDiff
		}
		return nil
	}
	if ha, ok := target.Data.(kit.DiffHunkAction); ok && ha.DiffViewID == m.diffView.ID {
		m.focus = focusDiff
		m.diffView.SelectHunk(ha.HunkIndex)
		if m.activeTab == tabReview {
			switch ha.Action {
			case "accept_hunk":
				return m.decideHunkCmd("accept_hunk", ctx)
			case "reject_hunk":
				return m.decideHunkCmd("reject_hunk", ctx)
			}
		}
		return nil
	}
	switch target.ID {
	case m.btnID("mode"):
		m.toggleDiffMode(ctx)
	case m.btnID("queue"):
		m.toggleQueue(ctx.Width)
	case m.btnID("focus_queue"):
		m.focus = focusQueue
	case m.btnID("queue_filter_clear"):
		m.queueFilterEditing = false
		m.queueFilterInput.Clear()
		m.applyReviewQueueFilter("")
	case m.btnID("retry_issues"):
		return m.refreshCmd(m.effectiveWorkspaceID(ctx))
	case m.btnID("accept_file"):
		return m.decideFileCmd("accept", ctx)
	case m.btnID("reject_file"):
		return m.decideFileCmd("reject", ctx)
	case m.btnID("expand"):
		return m.expandContextCmd(ctx)
	case m.btnID("dismiss_banner"):
		m.clearBanner()
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "review"
	}
	return prefix + ":btn:" + name
}

func (m *Model) openSearch() {
	m.searchEditing = true
	m.searchInput.SetValue(m.searchQuery)
}

func (m *Model) clearSearch() {
	m.searchEditing = false
	m.searchInput.Clear()
	m.searchQuery = ""
	m.diffView.SetSearch("")
}

func (m *Model) applySearch(query string) {
	m.searchQuery = query
	m.diffView.SetSearch(query)
}

func (m *Model) toggleDiffMode(ctx pane.Context) {
	m.manualDiffMode = true
	mode := m.diffView.ToggleMode()
	label := "Unified diff"
	if mode == kit.DiffModeSplit {
		label = "Side-by-side diff"
	}
	if ctx.Notify != nil {
		ctx.Notify("info", label)
	}
}

func (m *Model) toggleQueue(width int) {
	if width <= 0 {
		width = m.lastWidth
	}
	if m.isQueueVisible(width) {
		m.queueVis = queueHidden
	} else {
		m.queueVis = queueShown
	}
}

func (m *Model) isQueueVisible(width int) bool {
	if len(m.files) == 0 {
		return false
	}
	switch m.queueVis {
	case queueShown:
		return true
	case queueHidden:
		return false
	default:
		return width >= responsiveQueueMin
	}
}

func (m *Model) selectFileDelta(delta int) {
	if len(m.files) == 0 {
		return
	}
	next := m.selected + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.files) {
		next = len(m.files) - 1
	}
	m.selectFile(next)
}

func (m *Model) selectFile(index int) {
	if index < 0 || index >= len(m.files) {
		return
	}
	if index == m.selected {
		m.fileList.Select(index)
		return
	}
	m.selected = index
	m.fileList.Select(index)
	m.clearBanner()
	m.syncDiffView(false, 0, 0)
}

func (m *Model) syncDiffView(preservePos bool, targetHunk int, prevScrollY int) {
	f, ok := m.SelectedFile()
	if !ok {
		m.diffView.SetUnifiedDiff("", "")
		return
	}
	diffText := buildUnifiedDiff(f, m.expanded)
	langPath := displayPath(f)
	m.diffView.SetUnifiedDiff(langPath, diffText)
	if m.searchQuery != "" {
		m.diffView.SetSearch(m.searchQuery)
	}
	if preservePos {
		if prevScrollY > 0 && m.diffView.ScrollY != prevScrollY {
			m.diffView.ScrollY = 0
			m.diffView.ScrollBy(prevScrollY)
		}
		hunkCount := m.diffView.HunkCount()
		if targetHunk >= 0 && targetHunk < hunkCount && m.diffView.CurrentHunk() != targetHunk {
			for steps := 0; steps < hunkCount && m.diffView.CurrentHunk() != targetHunk; steps++ {
				if !m.diffView.NextHunk() {
					break
				}
			}
		}
	}
}

func (m *Model) pendingCount() int {
	n := 0
	for _, f := range m.allFiles {
		if !strings.EqualFold(f.Status, "accepted") && !strings.EqualFold(f.Status, "rejected") {
			n++
		}
	}
	return n
}

func (m *Model) setBanner(tone kit.BadgeTone, text string, stale bool, ctx pane.Context) {
	m.bannerTone = tone
	m.bannerText = text
	m.bannerStale = stale
	if ctx.Notify != nil && text != "" {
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

func (m *Model) clearBanner() {
	m.bannerText = ""
	m.bannerStale = false
}
