package files

import (
	"context"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	name := kit.NormalizeKey(ev)
	if m.inputMode != inputNone {
		return m.handleInlineInputKey(ev, name, ctx)
	}

	narrow := m.isNarrow(ctx.Width)

	// Preview focus routes '/' to in-file search, 'v' to line select, 'w' to wrap, etc.
	if (narrow && m.narrowPreview) || (!narrow && m.focus == focusPreview) {
		return m.handlePreviewKey(ev, name, ctx, narrow)
	}

	// Global pane shortcuts available in tree/search modes.
	switch name {
	case "f", "/":
		m.enterFilterInput()
		return nil
	case "F", "shift+f":
		m.enterSearchInput()
		return nil
	case "y":
		m.copySelectedPath(ctx)
		return nil
	case "Y", "shift+y":
		m.copyFullFileContent(ctx)
		return nil
	case "tab":
		if !narrow {
			m.focus = focusPreview
		}
		return nil
	case "ctrl+r":
		return m.loadTreeCmd(m.effectiveWorkspaceID(ctx))
	}

	if m.showingSearch {
		return m.handleSearchListKey(name, ctx)
	}
	return m.handleTreeKey(name, ctx)
}

func (m *Model) handleTreeKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	narrow := m.isNarrow(ctx.Width)

	switch name {
	case "escape":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.input.Clear()
			return m.loadTreeCmd(wsID)
		}
		m.noticeText = ""
		return nil
	case "j", "down":
		if m.treeList.SelectNext() {
			return m.autoPreviewSelected(ctx)
		}
		return nil
	case "k", "up":
		if m.treeList.SelectPrev() {
			return m.autoPreviewSelected(ctx)
		}
		return nil
	case "pageup":
		if m.treeList.PageUp() {
			return m.autoPreviewSelected(ctx)
		}
		return nil
	case "pagedown":
		if m.treeList.PageDown() {
			return m.autoPreviewSelected(ctx)
		}
		return nil
	case "home", "g":
		m.treeList.Top()
		return m.autoPreviewSelected(ctx)
	case "end", "G", "shift+g":
		m.treeList.Bottom()
		return m.autoPreviewSelected(ctx)
	case "enter", "space":
		return m.activateSelectedTreeEntry(ctx, true)
	case "right", "l":
		ent, ok := m.selectedTreeEntry()
		if !ok {
			return nil
		}
		if ent.Dir {
			if !m.isDirExpanded(ent) {
				m.setDirExpanded(ent, true)
				return m.loadTreeCmd(wsID)
			}
			// Already expanded: descend to first child if present.
			idx := m.treeList.Selection
			if idx+1 < len(m.tree.Entries) && m.tree.Entries[idx+1].Depth > ent.Depth {
				m.treeList.Select(idx + 1)
				return m.autoPreviewSelected(ctx)
			}
			return nil
		}
		if narrow {
			m.narrowPreview = true
		} else {
			m.focus = focusPreview
		}
		return m.loadPreviewCmd(wsID, entryKey(ent), 0)
	case "left", "h", "backspace":
		ent, ok := m.selectedTreeEntry()
		if !ok {
			return nil
		}
		if ent.Dir && m.isDirExpanded(ent) {
			m.setDirExpanded(ent, false)
			return m.loadTreeCmd(wsID)
		}
		// Jump up to enclosing parent directory when nested.
		if ent.Depth > 0 {
			for i := m.treeList.Selection - 1; i >= 0; i-- {
				if m.tree.Entries[i].Depth < ent.Depth {
					m.treeList.Select(i)
					break
				}
			}
		}
		return nil
	}
	return nil
}

func (m *Model) handleSearchListKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	narrow := m.isNarrow(ctx.Width)

	switch name {
	case "escape":
		m.showingSearch = false
		m.codeView.SetSearch("")
		return nil
	case "j", "down":
		if m.searchList.SelectNext() && !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "k", "up":
		if m.searchList.SelectPrev() && !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "pageup":
		if m.searchList.PageUp() && !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "pagedown":
		if m.searchList.PageDown() && !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "home", "g":
		m.searchList.Top()
		if !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "end", "G", "shift+g":
		m.searchList.Bottom()
		if !narrow {
			if h, ok := m.selectedSearchHit(); ok {
				return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
			}
		}
		return nil
	case "enter", "space", "right", "l":
		if h, ok := m.selectedSearchHit(); ok {
			if narrow {
				m.narrowPreview = true
			} else {
				m.focus = focusPreview
			}
			return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
		}
		return nil
	}
	return nil
}

func (m *Model) handleInlineInputKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	mode := m.inputMode

	onChanged := func() runtime.Cmd {
		switch mode {
		case inputFilter:
			m.filterQuery = m.input.Value()
			m.showingSearch = false
			return m.loadTreeCmd(wsID)
		case inputPreviewSearch:
			m.previewSearchQuery = m.input.Value()
			m.codeView.SetSearch(m.previewSearchQuery)
			m.mdView.SetSearch(m.previewSearchQuery, thForPreview(ctx.Theme))
		}
		return nil
	}

	switch name {
	case "escape":
		m.inputMode = inputNone
		m.input.Clear()
		if mode == inputFilter && m.filterQuery != "" {
			m.filterQuery = ""
			return m.loadTreeCmd(wsID)
		}
		if mode == inputPreviewSearch {
			m.clearPreviewSearch(ctx)
		}
		return nil
	case "enter":
		q := strings.TrimSpace(m.input.Value())
		m.inputMode = inputNone
		if mode == inputPreviewSearch {
			if q == "" {
				m.clearPreviewSearch(ctx)
				return nil
			}
			m.previewSearchQuery = q
			m.codeView.SetSearch(q)
			m.mdView.SetSearch(q, thForPreview(ctx.Theme))
			return nil
		}
		if mode == inputFilter {
			m.filterQuery = q
			m.showingSearch = false
			if ent, ok := m.selectedTreeEntry(); ok && !ent.Dir && !m.isNarrow(ctx.Width) {
				return runtime.Batch(m.loadTreeCmd(wsID), m.loadPreviewCmd(wsID, entryKey(ent), 0))
			}
			return m.loadTreeCmd(wsID)
		}
		// Workspace ripgrep content search.
		if q == "" {
			m.showingSearch = false
			m.searchQuery = ""
			m.searchResult = appport.FileSearchResult{}
			m.searchList.SetCount(0)
			m.codeView.SetSearch("")
			return nil
		}
		m.searchQuery = q
		return m.searchFilesCmd(wsID, q)
	case "up":
		if mode == inputFilter {
			m.treeList.SelectPrev()
		}
		return nil
	case "down":
		if mode == inputFilter {
			m.treeList.SelectNext()
		}
		return nil
	case "backspace":
		if m.input.Backspace() {
			return onChanged()
		}
		return nil
	case "delete":
		if m.input.Delete() {
			return onChanged()
		}
		return nil
	case "left":
		m.input.MoveLeft()
		return nil
	case "right":
		m.input.MoveRight()
		return nil
	case "home", "ctrl+a":
		m.input.Home()
		return nil
	case "end", "ctrl+e":
		m.input.End()
		return nil
	case "ctrl+u":
		m.input.Clear()
		return onChanged()
	case "ctrl+w":
		if m.input.DeleteWordBack() {
			return onChanged()
		}
		return nil
	case "space":
		if m.input.Insert(" ") {
			return onChanged()
		}
		return nil
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			if s := ev.Str(); s != "" && m.input.Insert(s) {
				return onChanged()
			}
		}
		return nil
	}
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	narrow := m.isNarrow(ctx.Width)
	btns := ev.Buttons()
	prevBtns := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0
	isWheel := btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0

	if !(narrow && m.narrowPreview) && (isWheel || primaryPressed) {
		if m.showingSearch {
			if handled, idx := m.searchList.HandleMouse(ev, m.hits); handled {
				m.focus = focusTree
				if idx >= 0 && idx < len(m.searchResult.Hits) {
					h := m.searchResult.Hits[idx]
					if narrow {
						m.narrowPreview = true
					}
					return m.loadPreviewCmd(wsID, hitPath(h), h.Line)
				}
				return nil
			}
		} else {
			if handled, idx := m.treeList.HandleMouse(ev, m.hits); handled {
				m.focus = focusTree
				if idx >= 0 && idx < len(m.tree.Entries) {
					return m.activateSelectedTreeEntry(ctx, true)
				}
				return nil
			}
		}
	}

	if !narrow || m.narrowPreview {
		if m.showingRenderedMarkdown() {
			if m.mdView.HandleMouse(ev, m.hits) {
				if !narrow {
					m.focus = focusPreview
				}
				return nil
			}
		} else {
			if btns&tcell.WheelUp != 0 && m.previewLoaded && m.preview.StartLine > 1 && m.codeView.ScrollY == 0 {
				x, y := ev.Position()
				if m.rightRect.Contains(x, y) {
					return m.reloadPreviewFromStartCmd(wsID, max(1, m.preview.StartLine-1))
				}
			}
			if m.codeView.HandleMouse(ev, m.hits) {
				if !narrow {
					m.focus = focusPreview
				}
				return nil
			}
		}
	}

	if !primaryPressed {
		return nil
	}
	x, y := ev.Position()
	if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton {
		switch target.ID {
		case m.btnID("back"):
			m.narrowPreview = false
			m.focus = focusTree
		case m.btnID("copy"):
			m.copySelectedPath(ctx)
		case m.btnID("md_toggle"):
			if m.previewLoaded && !m.preview.Binary && isMarkdownFile(previewDisplayPath(m.preview)) {
				m.markdownRaw = !m.markdownRaw
				m.markdownAutoRawSearch = false
			}
		case m.btnID("send_agent"):
			m.sendPreviewRefToAgent(ctx, false)
		case m.btnID("clear_preview_search"):
			m.clearPreviewSearch(ctx)
		case m.btnID("filter"):
			m.enterFilterInput()
		case m.btnID("search"):
			m.enterSearchInput()
		case m.btnID("clear_search"):
			m.showingSearch = false
			m.codeView.SetSearch("")
			m.mdView.SetSearch("", thForPreview(ctx.Theme))
		}
		return nil
	}

	if !narrow {
		if m.rightRect.Contains(x, y) {
			m.focus = focusPreview
		} else if m.leftRect.Contains(x, y) {
			m.focus = focusTree
		}
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "files"
	}
	return prefix + ":btn:" + name
}

func (m *Model) enterFilterInput() {
	m.inputMode = inputFilter
	m.input.SetValue(m.filterQuery)
	m.focus = focusTree
}

func (m *Model) enterSearchInput() {
	m.inputMode = inputSearch
	m.input.SetValue(m.searchQuery)
	m.focus = focusTree
}

func (m *Model) selectedTreeEntry() (appport.FilesTreeEntry, bool) {
	if m.treeList == nil {
		return appport.FilesTreeEntry{}, false
	}
	idx := m.treeList.Selection
	if idx < 0 || idx >= len(m.tree.Entries) {
		return appport.FilesTreeEntry{}, false
	}
	return m.tree.Entries[idx], true
}

func (m *Model) selectedSearchHit() (appport.FileSearchHit, bool) {
	if m.searchList == nil {
		return appport.FileSearchHit{}, false
	}
	idx := m.searchList.Selection
	if idx < 0 || idx >= len(m.searchResult.Hits) {
		return appport.FileSearchHit{}, false
	}
	return m.searchResult.Hits[idx], true
}

func (m *Model) isDirExpanded(ent appport.FilesTreeEntry) bool {
	if !ent.Dir {
		return false
	}
	if m.expanded[entryKey(ent)] || (ent.Path != "" && m.expanded[ent.Path]) {
		return true
	}
	return ent.Expanded
}

func (m *Model) setDirExpanded(ent appport.FilesTreeEntry, open bool) {
	key := entryKey(ent)
	if open {
		if key != "" {
			m.expanded[key] = true
		}
		return
	}
	delete(m.expanded, key)
	if ent.RelPath != "" {
		delete(m.expanded, ent.RelPath)
	}
	if ent.Path != "" {
		delete(m.expanded, ent.Path)
	}
}

func (m *Model) sortedExpandedPaths() []string {
	if len(m.expanded) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.expanded))
	for p, ok := range m.expanded {
		if ok && p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (m *Model) activateSelectedTreeEntry(ctx pane.Context, switchNarrow bool) runtime.Cmd {
	ent, ok := m.selectedTreeEntry()
	if !ok {
		return nil
	}
	wsID := m.effectiveWorkspaceID(ctx)
	if ent.Dir {
		m.setDirExpanded(ent, !m.isDirExpanded(ent))
		return m.loadTreeCmd(wsID)
	}
	if switchNarrow && m.isNarrow(ctx.Width) {
		m.narrowPreview = true
	} else if !m.isNarrow(ctx.Width) {
		m.focus = focusPreview
	}
	if ctx.HostAction != nil {
		if k := entryKey(ent); k != "" {
			ctx.HostAction(pane.HostAction{Kind: "mru_file", Target: k})
		}
	}
	return m.loadPreviewCmd(wsID, entryKey(ent), 0)
}

func (m *Model) autoPreviewSelected(ctx pane.Context) runtime.Cmd {
	if m.isNarrow(ctx.Width) {
		return nil
	}
	ent, ok := m.selectedTreeEntry()
	if !ok || ent.Dir {
		return nil
	}
	key := entryKey(ent)
	if key == "" || (m.previewLoaded && m.previewErr == "" && previewDisplayPath(m.preview) == key) {
		return nil
	}
	return m.loadPreviewCmd(m.effectiveWorkspaceID(ctx), key, 0)
}

func (m *Model) copySelectedPath(ctx pane.Context) {
	var target string
	switch {
	case m.isNarrow(ctx.Width) && m.narrowPreview:
		target = previewDisplayPath(m.preview)
	case m.showingSearch:
		if h, ok := m.selectedSearchHit(); ok {
			target = hitPath(h)
		}
	case m.focus == focusPreview && m.previewLoaded:
		target = previewDisplayPath(m.preview)
	default:
		if ent, ok := m.selectedTreeEntry(); ok {
			target = entryKey(ent)
		} else {
			target = previewDisplayPath(m.preview)
		}
	}
	if target == "" {
		return
	}
	if ctx.CopyText != nil {
		ctx.CopyText(target)
	}
	m.setNotice(kit.ToneSuccess, "Copied path: "+target, ctx)
}

func (m *Model) setNotice(tone kit.BadgeTone, text string, ctx pane.Context) {
	m.noticeTone = tone
	m.noticeText = text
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

// --- Async Commands ---

func (m *Model) loadTreeCmd(wsID int) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.treeSeq++
	seq := m.treeSeq
	m.loadingTree = true
	req := appport.FilesTreeRequest{
		WorkspaceID: wsID,
		Filter:      strings.TrimSpace(m.filterQuery),
		Expanded:    m.sortedExpandedPaths(),
		Limit:       defaultTreeLimit,
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListFilesTree(ctx, req)
		return treeLoadedMsg{
			paneUID: paneUID,
			wsID:    wsID,
			seq:     seq,
			result:  res,
			err:     err,
		}
	}
}

func (m *Model) loadPreviewCmd(wsID int, filePath string, jumpLine int) runtime.Cmd {
	return m.loadPreviewOptsCmd(wsID, filePath, jumpLine, false)
}

func (m *Model) loadPreviewOptsCmd(wsID int, filePath string, jumpLine int, preserveScroll bool) runtime.Cmd {
	if m.port == nil || strings.TrimSpace(filePath) == "" {
		return nil
	}
	m.previewSeq++
	seq := m.previewSeq
	m.previewLoading = true
	startLine := 0
	if jumpLine > 200 {
		startLine = max(1, jumpLine-100)
	}
	req := appport.FilePreviewRequest{
		WorkspaceID: wsID,
		Path:        filePath,
		MaxBytes:    defaultPreviewMaxBytes,
		StartLine:   startLine,
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ReadFilePreview(ctx, req)
		return previewLoadedMsg{
			paneUID:        paneUID,
			wsID:           wsID,
			seq:            seq,
			path:           filePath,
			jumpLine:       jumpLine,
			preserveScroll: preserveScroll,
			result:         res,
			err:            err,
		}
	}
}

func (m *Model) searchFilesCmd(wsID int, query string) runtime.Cmd {
	if m.port == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	m.searchSeq++
	seq := m.searchSeq
	req := appport.FileSearchRequest{
		WorkspaceID: wsID,
		Query:       query,
		Limit:       defaultSearchLimit,
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.SearchFiles(ctx, req)
		return searchLoadedMsg{
			paneUID: paneUID,
			wsID:    wsID,
			seq:     seq,
			query:   query,
			result:  res,
			err:     err,
		}
	}
}
