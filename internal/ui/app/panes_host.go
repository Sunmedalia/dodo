package app

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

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
			delete(m.panes, uid)
			delete(m.paneSizes, uid)
			delete(m.paneRects, uid)
			delete(m.agentRevisions, uid)
		}
	}
}

func (m *WorkbenchModel) paneContextFor(info appport.PaneInfo, w, h int, focused, zoomed bool, interactive bool) pane.Context {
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
		Title:       info.Title,
		Focused:     focused,
		Zoomed:      zoomed,
		Width:       w,
		Height:      h,
		Theme:       m.theme,
	}
	if interactive {
		ctx.CopyText = func(text string) {
			if cmd := m.copyText(text); cmd != nil {
				m.pendingPaneCmds = append(m.pendingPaneCmds, cmd)
			}
		}
		ctx.Notify = func(kind, text string) {
			if cmd := m.pushToast(toastLevelFromKind(kind), "", text); cmd != nil {
				m.pendingPaneCmds = append(m.pendingPaneCmds, cmd)
			}
		}
		ctx.OpenFile = func(path string, line int) {
			if cmd := m.openFileInFilesPane(path, line); cmd != nil {
				m.pendingPaneCmds = append(m.pendingPaneCmds, cmd)
			}
		}
	}
	return ctx
}

func (m *WorkbenchModel) forwardToPaneUID(uid string, msg runtime.Msg) runtime.Cmd {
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
	ctx := m.paneContextFor(*info, 0, 0, focused, zoomed, true)
	m.pendingPaneCmds = m.pendingPaneCmds[:0]
	cmd := pm.Update(msg, ctx)
	if len(m.pendingPaneCmds) == 0 {
		return cmd
	}
	all := make([]runtime.Cmd, 0, 1+len(m.pendingPaneCmds))
	if cmd != nil {
		all = append(all, cmd)
	}
	all = append(all, m.pendingPaneCmds...)
	m.pendingPaneCmds = m.pendingPaneCmds[:0]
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

func (m *WorkbenchModel) openFileInFilesPane(path string, line int) runtime.Cmd {
	label := path
	if line > 0 {
		label = fmt.Sprintf("%s:%d", path, line)
	}
	var cmds []runtime.Cmd
	if cmd := m.focusOrSplitKind("files"); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if label != "" {
		cmds = append(cmds, m.pushToast(kit.ToastInfo, "Open File", label))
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

func (m *WorkbenchModel) pushToast(level kit.ToastLevel, title, message string) runtime.Cmd {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(message) == "" {
		return nil
	}
	now := m.now()
	dur := m.toasts.DefaultDuration
	if dur <= 0 {
		dur = 4 * time.Second
	}
	m.toasts.Push(level, title, message, now, dur)
	return runtime.After(dur+50*time.Millisecond, func(t time.Time) runtime.Msg {
		return toastExpireMsg{Now: t}
	})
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
	m.syncedLayoutTabID = tabID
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
	if root == nil {
		m.splitView.Root = nil
		m.syncedLayoutTabID = tabID
		m.syncedLayoutLeafIDs = nil
		return
	}
	newIDs := root.LeafIDs()
	if m.splitView.Root == nil || tabID != m.syncedLayoutTabID || !slices.Equal(m.syncedLayoutLeafIDs, newIDs) {
		m.splitView.Root = root
		m.syncedLayoutTabID = tabID
		m.syncedLayoutLeafIDs = newIDs
		return
	}
	m.splitView.Root = root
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
