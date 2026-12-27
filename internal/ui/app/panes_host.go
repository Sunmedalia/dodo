package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

type paneCmdMsg struct {
	paneUID string
	inner   runtime.Msg
}

type pendingOpenFile struct {
	path string
	line int
}

func wrapPaneCmd(uid string, cmd runtime.Cmd) runtime.Cmd {
	if uid == "" || cmd == nil {
		return cmd
	}
	return func(ctx context.Context) runtime.Msg {
		msg := cmd(ctx)
		if msg == nil {
			return nil
		}
		switch m := msg.(type) {
		case runtime.BatchMsg:
			out := make(runtime.BatchMsg, 0, len(m))
			for _, sub := range m {
				if sub != nil {
					out = append(out, wrapPaneCmd(uid, sub))
				}
			}
			return out
		case runtime.SequenceMsg:
			out := make(runtime.SequenceMsg, 0, len(m))
			for _, sub := range m {
				if sub != nil {
					out = append(out, wrapPaneCmd(uid, sub))
				}
			}
			return out
		case paneCmdMsg,
			runtime.QuitMsg, runtime.ErrMsg, pane.FocusActionMsg, pane.InsertTextMsg,
			store.WorkspaceSnapshotMsg, store.EventEnvelopeMsg, store.TerminalFrameMsg,
			store.AgentStreamMsg, store.ReconnectStateMsg, store.ActionResultMsg,
			toastExpireMsg, shutdownResultMsg, files.OpenFileMsg, group.SelectGroupMsg:
			return msg
		default:
			return paneCmdMsg{paneUID: uid, inner: msg}
		}
	}
}

// --- Pane Caching, Context & Routing ---

func (m *WorkbenchModel) ensurePane(info appport.PaneInfo) pane.Model {
	if info.UID == "" {
		return nil
	}
	if existing, ok := m.panes[info.UID]; ok && existing != nil {
		return existing
	}
	var pm pane.Model
	if m.paneFactory != nil {
		pm = m.paneFactory(info.Kind, info.UID, info.WorkspaceID, m.opts.Client)
	}
	if pm == nil {
		pm = NewFallbackPane(info.Kind, info.UID, info.WorkspaceID)
	}
	if m.prefs.reviewDefaultMode != "" {
		applyReviewDefaultViewMode(pm, m.prefs.reviewDefaultMode, false)
	}
	m.bindHistoryScope(pm, info)
	bindGroupPaneInitial(pm, info.GroupID)
	m.panes[info.UID] = pm
	return pm
}

func (m *WorkbenchModel) pruneClosedPanes() {
	alive := make(map[string]struct{}, len(m.store.Snapshot.Panes)+len(m.store.Snapshot.Workspaces))
	for _, p := range m.store.Snapshot.Panes {
		if p.UID != "" {
			alive[p.UID] = struct{}{}
		}
	}
	for _, ws := range m.store.Snapshot.Workspaces {
		if ws.Floating != nil && ws.Floating.PaneUID != "" {
			alive[ws.Floating.PaneUID] = struct{}{}
		}
	}
	for uid := range m.panes {
		if _, ok := alive[uid]; !ok {
			if m.panes[uid] != nil && m.panes[uid].Kind() == "config" {
				m.restoreThemePreview()
			}
			delete(m.panes, uid)
			delete(m.paneSizes, uid)
			delete(m.paneRects, uid)
			delete(m.agentRevisions, uid)
		}
	}
	if m.mouseCapturePaneUID != "" {
		if _, ok := alive[m.mouseCapturePaneUID]; !ok {
			m.mouseCapturePaneUID = ""
		}
	}
}

func (m *WorkbenchModel) isMultiPaneTab() bool {
	if m.store.EffectiveZoomPaneUID() != "" {
		return false
	}
	if m.splitView.Root != nil {
		return len(m.splitView.Root.LeafIDs()) > 1
	}
	if tab := m.store.ActiveTab(); tab != nil && tab.PaneCount > 1 {
		return true
	}
	return len(m.activeTabFallbackPaneIDs()) > 1
}

func (m *WorkbenchModel) paneContextFor(info appport.PaneInfo, w, h int, focused, zoomed bool, appendCmd func(runtime.Cmd)) pane.Context {
	if w <= 0 || h <= 0 {
		if sz, ok := m.paneSizes[info.UID]; ok {
			if w <= 0 {
				w = sz[0]
			}
			if h <= 0 {
				h = sz[1]
			}
		}
		if w <= 0 {
			w = info.Width
		}
		if h <= 0 {
			h = info.Height
		}
	}
	ctx := pane.Context{
		PaneID:      info.PaneID,
		PaneUID:     info.UID,
		WorkspaceID: info.WorkspaceID,
		Title:       displayPaneTitle(info, m.panes[info.UID]),
		Focused:     focused,
		Zoomed:      zoomed,
		MultiPane:   m.isMultiPaneTab(),
		Width:       w,
		Height:      h,
		HoverX:      m.hoverX,
		HoverY:      m.hoverY,
		HasHover:    m.hasHover,
		ASCII:       m.opts.ASCII,
		UserName:    m.ops.userName,
		Theme:       m.theme,
	}
	if canonicalKind(info.Kind) == "agent" {
		ctx.RecentWorkspaces = m.recentWorkspaceChoices(info.WorkspaceID)
	}
	if appendCmd != nil {
		ctx.HostAction = func(act pane.HostAction) {
			if cmd := m.handlePaneHostAction(act); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.CopyText = func(text string) {
			if cmd := m.copyText(text); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.Notify = func(kind, text string) {
			if cmd := m.pushToast(toastLevelFromKind(kind), "", text); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.OpenFile = func(path string, line int) {
			if cmd := m.openFileInFilesPane(path, line); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.OpenURL = func(rawURL string) {
			if cmd := m.openExternalURL(rawURL); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.SendToAgent = func(text string) {
			if cmd := m.sendTextToAgentPane(text); cmd != nil {
				appendCmd(cmd)
			}
		}
		paneUID := info.UID
		paneKind := canonicalKind(info.Kind)
		ctx.ClosePane = func() {
			if paneKind == "inbox" {
				if cmd := m.closeInboxTabOrPane(paneUID); cmd != nil {
					appendCmd(cmd)
				}
				return
			}
			if cmd := m.closePaneDirect(paneUID); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.FocusPane = func(target string) {
			if cmd := m.jumpFromNotification(target); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.HasPane = func(target string) bool {
			return m.findPaneByTarget(target) != nil
		}
		ctx.OpenInbox = func(to, body string) {
			if cmd := m.handleAgentOpenInbox(to, body); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.ApplyTheme = func(name string) {
			// Single persistence path: panes/config skips patchStringSetting("themeName")
			// when ctx.ApplyTheme is set, so setAndPersistTheme writes config once.
			if cmd := m.setAndPersistTheme(name); cmd != nil {
				appendCmd(cmd)
			}
		}
		ctx.PreviewTheme = func(name string) {
			m.previewThemeByName(name)
		}
		ctx.RestoreThemePreview = func() {
			m.restoreThemePreview()
		}
		ctx.OpenThemePicker = func() {
			m.openThemePicker()
		}
	}
	return ctx
}

func (m *WorkbenchModel) forwardToPaneUID(uid string, msg runtime.Msg) runtime.Cmd {
	return m.forwardToPaneUIDOpts(uid, msg, false)
}

func (m *WorkbenchModel) forwardToPaneUIDNoNotify(uid string, msg runtime.Msg) runtime.Cmd {
	return m.forwardToPaneUIDOpts(uid, msg, true)
}

func (m *WorkbenchModel) forwardToPaneUIDOpts(uid string, msg runtime.Msg, suppressNotify bool) runtime.Cmd {
	if uid == "" {
		return nil
	}
	info := m.lookupPaneInfo(uid)
	if info == nil {
		return nil
	}
	pm := m.ensurePane(*info)
	if pm == nil {
		return nil
	}
	focused := m.store.FocusedPaneUID == info.UID
	zoomed := m.store.EffectiveZoomPaneUID() == info.UID
	var pending []runtime.Cmd
	ctx := m.paneContextFor(*info, 0, 0, focused, zoomed, func(c runtime.Cmd) {
		pending = append(pending, c)
	})
	if suppressNotify {
		ctx.Notify = nil
	}
	cmd := wrapPaneCmd(uid, pm.Update(msg, ctx))
	if len(pending) == 0 {
		return cmd
	}
	all := make([]runtime.Cmd, 0, 1+len(pending))
	if cmd != nil {
		all = append(all, cmd)
	}
	all = append(all, pending...)
	return runtime.Batch(all...)
}

func (m *WorkbenchModel) forwardToFocusedPane(msg runtime.Msg) runtime.Cmd {
	fp := m.store.FocusedPane()
	if fp == nil {
		return nil
	}
	return m.forwardToPaneUID(fp.UID, msg)
}

func (m *WorkbenchModel) broadcastToVisiblePanes(msg runtime.Msg) runtime.Cmd {
	visible := m.store.VisiblePanes()
	if len(visible) == 0 {
		return nil
	}
	var cmds []runtime.Cmd
	for _, info := range visible {
		if cmd := m.forwardToPaneUID(info.UID, msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) dispatchFocusAction(act pane.FocusActionMsg) runtime.Cmd {
	uid := act.PaneUID
	if uid == "" {
		if fp := m.store.FocusedPane(); fp != nil {
			uid = fp.UID
			act.PaneUID = uid
		}
	}
	if uid == "" {
		return nil
	}
	return m.forwardToPaneUID(uid, act)
}

func (m *WorkbenchModel) lookupPaneInfo(uid string) *appport.PaneInfo {
	if p := m.store.PaneByUID(uid); p != nil {
		return p
	}
	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.PaneUID == uid {
		cp := appport.PaneInfo{
			WorkspaceID:    ws.ID,
			WorkspaceTitle: ws.Title,
			PaneID:         ws.Floating.PaneID,
			UID:            ws.Floating.PaneUID,
			Kind:           ws.Floating.Kind,
			Title:          ws.Floating.Title,
			Width:          ws.Floating.Width,
			Height:         ws.Floating.Height,
		}
		return &cp
	}
	return nil
}

func (m *WorkbenchModel) activeTabAllPanes() []appport.PaneInfo {
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	tab := m.store.ActiveTab()
	var out []appport.PaneInfo
	seen := make(map[string]struct{})
	add := func(p appport.PaneInfo) {
		if p.UID == "" || p.Collapsed {
			return
		}
		if _, dup := seen[p.UID]; dup {
			return
		}
		seen[p.UID] = struct{}{}
		out = append(out, p)
	}
	if tab != nil && tab.Layout != nil {
		var walk func(*appport.LayoutNodeSpec)
		walk = func(n *appport.LayoutNodeSpec) {
			if n == nil {
				return
			}
			if n.Left == nil && n.Right == nil {
				if n.PaneUID != "" {
					if p := m.store.PaneByUID(n.PaneUID); p != nil {
						add(*p)
					}
				} else if n.PaneID > 0 {
					if p := m.store.PaneByID(n.PaneID); p != nil {
						add(*p)
					}
				}
				return
			}
			walk(n.Left)
			walk(n.Right)
		}
		walk(tab.Layout)
	}
	for _, p := range m.store.VisiblePanes() {
		add(p)
	}
	return out
}

func (m *WorkbenchModel) openFileInFilesPane(path string, line int) runtime.Cmd {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	m.recordMRUFile(path)
	label := path
	if line > 0 {
		label = fmt.Sprintf("%s:%d", path, line)
	}
	var cmds []runtime.Cmd
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "files" {
			if cmd := m.focusPaneByUID(p.UID); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.forwardToPaneUID(p.UID, files.OpenFileMsg{PaneUID: p.UID, Path: path, Line: line}); cmd != nil {
				cmds = append(cmds, cmd)
			}
			cmds = append(cmds, m.pushToast(kit.ToastInfo, "Open File", label))
			return runtime.Batch(cmds...)
		}
	}
	m.pendingOpenFile = &pendingOpenFile{path: path, line: line}
	if cmd := m.splitFocused("right", "files"); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.pushToast(kit.ToastInfo, "Open File", label))
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) flushPendingOpenFile() runtime.Cmd {
	if m.pendingOpenFile == nil {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "files" {
			req := m.pendingOpenFile
			m.pendingOpenFile = nil
			return m.forwardToPaneUID(p.UID, files.OpenFileMsg{
				PaneUID: p.UID,
				Path:    req.path,
				Line:    req.line,
			})
		}
	}
	return nil
}

func (m *WorkbenchModel) flushPendingConfigSection() runtime.Cmd {
	sec := strings.TrimSpace(m.ops.pendingConfigSection)
	if sec == "" {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "config" {
			m.ops.pendingConfigSection = ""
			return m.forwardToPaneUID(p.UID, pane.FocusActionMsg{
				PaneUID: p.UID,
				Action:  sec,
			})
		}
	}
	return nil
}

func (m *WorkbenchModel) flushPendingAgentAction() runtime.Cmd {
	act := strings.TrimSpace(m.ops.pendingAgentAction)
	if act == "" {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "agent" {
			m.ops.pendingAgentAction = ""
			return m.forwardToPaneUID(p.UID, pane.FocusActionMsg{
				PaneUID: p.UID,
				Action:  act,
			})
		}
	}
	return nil
}

func (m *WorkbenchModel) openSettingsSection(section string) runtime.Cmd {
	sec := strings.TrimSpace(section)
	if sec != "" && !strings.HasPrefix(sec, "section:") {
		sec = "section:" + sec
	}
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "config" {
			var cmds []runtime.Cmd
			if cmd := m.focusPaneByUID(p.UID); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if sec != "" {
				if cmd := m.forwardToPaneUID(p.UID, pane.FocusActionMsg{PaneUID: p.UID, Action: sec}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			return runtime.Batch(cmds...)
		}
	}
	if sec != "" {
		m.ops.pendingConfigSection = sec
	}
	return m.focusOrSplitKind("config")
}

func (m *WorkbenchModel) openAgentConfigTab(tab string) runtime.Cmd {
	t := strings.ToLower(strings.TrimSpace(tab))
	act := "open_agent_config"
	if t != "" {
		act = "open_agent_config:" + t
	}
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "agent" {
			var cmds []runtime.Cmd
			if cmd := m.focusPaneByUID(p.UID); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if cmd := m.forwardToPaneUID(p.UID, pane.FocusActionMsg{PaneUID: p.UID, Action: act}); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return runtime.Batch(cmds...)
		}
	}
	m.ops.pendingAgentAction = act
	return m.focusOrSplitKind("agent")
}

func (m *WorkbenchModel) sendTextToAgentPane(text string) runtime.Cmd {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	// Prefer an agent pane visible in the active tab; fallback to any agent pane in active workspace.
	var target *appport.PaneInfo
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "agent" {
			cp := p
			target = &cp
			break
		}
	}
	if target == nil {
		ws := m.store.ActiveWorkspace()
		for _, p := range m.store.Snapshot.Panes {
			if ws != nil && p.WorkspaceID != ws.ID {
				continue
			}
			if canonicalKind(p.Kind) == "agent" {
				cp := p
				target = &cp
				break
			}
		}
	}
	if target == nil {
		return runtime.Batch(
			m.copyText(text),
			m.pushToast(kit.ToastInfo, "Agent", "No agent pane — copied: "+text),
		)
	}
	var cmds []runtime.Cmd
	if cmd := m.focusPaneByUID(target.UID); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.forwardToPaneUID(target.UID, pane.InsertTextMsg{PaneUID: target.UID, Text: text}); cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.pushToast(kit.ToastSuccess, "Sent to Agent", text))
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) closePaneDirect(uid string) runtime.Cmd {
	if uid == "" {
		return nil
	}
	return store.ClosePaneCmd(m.opts.Client, uid)
}

func (m *WorkbenchModel) computeChromeBodyRect(bounds layout.Rect) (body layout.Rect, topRuleY, botRuleY int) {
	topRuleY, botRuleY = -1, -1
	if bounds.H >= 3 {
		return layout.Rect{X: bounds.X, Y: bounds.Y + 1, W: bounds.W, H: bounds.H - 2}, -1, -1
	}
	return layout.Rect{}, -1, -1
}

// syncPaneGeometries recomputes inner pane rects/sizes from the current viewport
// dimensions and BSP layout tree so visible panes (especially terminals) receive
// exact inner dimensions immediately on resize, split, zoom, or sidebar toggle.
func (m *WorkbenchModel) syncPaneGeometries(forceNotify bool) runtime.Cmd {
	if m.width <= 0 || m.height < 3 {
		return nil
	}
	var mainRect layout.Rect
	if m.ops.zenMode {
		mainRect = layout.Rect{X: 0, Y: 0, W: m.width, H: m.height}
	} else {
		bodyRect, _, _ := m.computeChromeBodyRect(layout.Rect{X: 0, Y: 0, W: m.width, H: m.height})
		if bodyRect.W <= 0 || bodyRect.H <= 0 {
			return nil
		}
		mainRect = bodyRect
		if m.store.SidebarOpen && bodyRect.W >= 40 {
			sw := m.store.SidebarWidth
			if sw < store.MinSidebarWidth {
				sw = store.MinSidebarWidth
			}
			maxSW := min(store.MaxSidebarWidth, bodyRect.W/2)
			if sw > maxSW {
				sw = maxSW
			}
			mainRect = layout.Rect{X: bodyRect.X + sw + 1, Y: bodyRect.Y, W: bodyRect.W - sw - 1, H: bodyRect.H}
		}
	}

	m.ensureSplitTreeFresh()
	m.splitView.ZoomedPaneID = 0
	if zoomUID := m.store.EffectiveZoomPaneUID(); zoomUID != "" {
		if zp := m.store.PaneByUID(zoomUID); zp != nil {
			m.splitView.ZoomedPaneID = zp.PaneID
		}
	}
	if m.splitView.ZoomedPaneID == 0 && (mainRect.W < 56 || m.ops.zenMode) && m.splitView.Root != nil && len(m.splitView.Root.LeafIDs()) > 1 {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.ZoomedPaneID = fp.PaneID
		}
	}
	m.splitView.FocusedPaneID = 0
	if !m.isFloatingPopupFocused() {
		if fp := m.store.FocusedPane(); fp != nil {
			m.splitView.FocusedPaneID = fp.PaneID
		}
	}

	var cmds []runtime.Cmd
	recordInner := func(uid string, inner layout.Rect) {
		if uid == "" || inner.W <= 0 || inner.H <= 0 {
			return
		}
		prev, had := m.paneSizes[uid]
		sz := [2]int{inner.W, inner.H}
		m.paneRects[uid] = inner
		m.paneSizes[uid] = sz
		if forceNotify || !had || prev != sz {
			if cmd := m.forwardToPaneUID(uid, runtime.ResizeMsg{Width: inner.W, Height: inner.H}); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}

	if m.splitView.Root != nil && mainRect.W > 0 && mainRect.H > 0 {
		res := m.splitView.Compute(mainRect)
		multiPane := len(res.Leaves) > 1 && m.splitView.ZoomedPaneID == 0
		ids := make([]int, 0, len(res.Leaves))
		for id := range res.Leaves {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			info := m.store.PaneByID(id)
			if info == nil {
				continue
			}
			rect := res.Leaves[id]
			inner := rect
			if multiPane && rect.H >= 2 {
				inner = layout.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: rect.H - 1}
			}
			recordInner(info.UID, inner)
		}
	}

	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.Visible && mainRect.W >= 10 && mainRect.H >= 5 {
		f := ws.Floating
		w := f.Width
		if w <= 0 {
			w = mainRect.W * 80 / 100
		}
		h := f.Height
		if h <= 0 {
			h = mainRect.H * 75 / 100
		}
		w = min(max(24, w), mainRect.W-2)
		h = min(max(6, h), mainRect.H-2)
		boxRect := clampRect(layout.Rect{
			X: mainRect.X + (mainRect.W-w)/2,
			Y: mainRect.Y + (mainRect.H-h)/2,
			W: w,
			H: h,
		}, mainRect)
		inner := boxRect
		if boxRect.W >= 4 && boxRect.H >= 3 {
			inner = layout.Rect{X: boxRect.X + 1, Y: boxRect.Y + 1, W: boxRect.W - 2, H: boxRect.H - 2}
		}
		recordInner(f.PaneUID, inner)
	}

	return runtime.Batch(cmds...)
}

// --- Clipboard & Toast Helpers ---

func (m *WorkbenchModel) copyText(text string) runtime.Cmd {
	if text == "" {
		return nil
	}
	var lastErr error
	wroteAny := false
	if m.opts.OSC52Writer != nil {
		if err := WriteOSC52(m.opts.OSC52Writer, text); err != nil {
			lastErr = err
		} else {
			wroteAny = true
		}
	}
	if m.opts.ClipboardCopy != nil {
		if err := m.opts.ClipboardCopy(text); err != nil {
			lastErr = err
		} else {
			wroteAny = true
		}
	}
	if !wroteAny && lastErr != nil {
		return m.pushToast(kit.ToastError, "Clipboard", "Copy failed: "+lastErr.Error())
	}
	n := utf8.RuneCountInString(text)
	return m.pushToast(kit.ToastSuccess, "Clipboard", fmt.Sprintf("Copied %d chars", n))
}

func toastLevelFromKind(kind string) kit.ToastLevel {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "success", "ok":
		return kit.ToastSuccess
	case "warn", "warning":
		return kit.ToastWarning
	case "error", "err":
		return kit.ToastError
	default:
		return kit.ToastInfo
	}
}

// --- Layout Synchronization ---

func (m *WorkbenchModel) syncSplitTreeFromStore() {
	if m.splitView.DraggingDivider != "" {
		return
	}
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	tab := m.store.ActiveTab()
	tabID := 0
	if tab != nil {
		tabID = tab.ID
	}
	root := m.store.ActiveLayoutNode()
	if root == nil {
		ids := m.activeTabFallbackPaneIDs()
		if len(ids) > 0 {
			if built, err := layout.BuildPresetLayout(ids, layout.PresetMainLeft); err == nil {
				root = built
			}
		}
	}
	m.splitView.Root = root
	m.syncedLayoutWorkspaceID = wsID
	m.syncedLayoutTabID = tabID
	m.syncedSnapshotVer = m.store.Snapshot.Version
	if root != nil {
		m.syncedLayoutLeafIDs = root.LeafIDs()
	} else {
		m.syncedLayoutLeafIDs = nil
	}
}

func (m *WorkbenchModel) ensureSplitTreeFresh() {
	if m.splitView.DraggingDivider != "" {
		return
	}
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	tab := m.store.ActiveTab()
	tabID := 0
	if tab != nil {
		tabID = tab.ID
	}
	// Preserve the existing live SplitView tree pointer when the snapshot
	// version, active workspace, and active tab are unchanged so HitDivider.Node
	// pointers and optimistic local drag ratios are never orphaned mid-frame.
	if m.splitView.Root != nil &&
		wsID == m.syncedLayoutWorkspaceID &&
		tabID == m.syncedLayoutTabID &&
		m.syncedSnapshotVer == m.store.Snapshot.Version {
		return
	}
	root := m.store.ActiveLayoutNode()
	if root == nil {
		ids := m.activeTabFallbackPaneIDs()
		if len(ids) > 0 {
			if built, err := layout.BuildPresetLayout(ids, layout.PresetMainLeft); err == nil {
				root = built
			}
		}
	}
	if root == nil {
		m.splitView.Root = nil
		m.syncedLayoutWorkspaceID = wsID
		m.syncedLayoutTabID = tabID
		m.syncedSnapshotVer = m.store.Snapshot.Version
		m.syncedLayoutLeafIDs = nil
		return
	}
	m.splitView.Root = root
	m.syncedLayoutWorkspaceID = wsID
	m.syncedLayoutTabID = tabID
	m.syncedSnapshotVer = m.store.Snapshot.Version
	m.syncedLayoutLeafIDs = root.LeafIDs()
}

func (m *WorkbenchModel) activeTabFallbackPaneIDs() []int {
	ws := m.store.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	tab := m.store.ActiveTab()
	floatingUID := ""
	if ws.Floating != nil {
		floatingUID = ws.Floating.PaneUID
	}
	var ids []int
	for _, p := range m.store.Snapshot.Panes {
		if p.Collapsed || p.WorkspaceID != ws.ID || p.PaneID <= 0 {
			continue
		}
		if tab != nil && tab.ID > 0 && p.TabID > 0 && p.TabID != tab.ID {
			continue
		}
		if floatingUID != "" && p.UID == floatingUID {
			continue
		}
		ids = append(ids, p.PaneID)
	}
	return ids
}
