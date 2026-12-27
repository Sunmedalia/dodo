package app

import (
	"context"
	"fmt"
	"sort"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
)

func (m *WorkbenchModel) openQuickOpen() runtime.Cmd {
	m.ensureMRULoaded()
	ws := m.store.ActiveWorkspace()
	wsID := 0
	if ws != nil {
		wsID = ws.ID
	}
	m.quickOpenPicker.Reset()
	m.quickOpenPicker.SetItems([]kit.PickerItem{
		{ID: "loading", Title: "Loading workspace files…", Category: "FILES", CategoryTone: kit.ToneInfo},
	})
	m.prefixArmed = false
	m.overlay = overlayQuickOpen
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
	if m.opts.Client.Files == nil {
		m.quickOpenPicker.SetItems([]kit.PickerItem{
			{ID: "err", Title: "File explorer unavailable", Category: "ERR", CategoryTone: kit.ToneWarning},
		})
		return nil
	}
	port := m.opts.Client.Files
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ListFilesTree(ctx, appport.FilesTreeRequest{
			WorkspaceID: wsID,
			Flat:        true,
			Limit:       1000,
		})
		return quickOpenFilesMsg{wsID: wsID, entries: res.Entries, err: err}
	}
}

func (m *WorkbenchModel) handleQuickOpenFiles(msg quickOpenFilesMsg) {
	if msg.err != nil {
		m.quickOpenPicker.SetItems([]kit.PickerItem{
			{ID: "err", Title: "Unable to list files", Detail: msg.err.Error(), Category: "ERR", CategoryTone: kit.ToneError},
		})
		return
	}
	m.ensureMRULoaded()
	// Put MRU files first, then remaining files in tree order.
	wsRoot := m.activeMRUWorkspaceRoot()
	mruRank := make(map[string]int, len(m.mruFiles))
	for i, p := range m.mruFiles {
		mruRank[p] = i + 1
		if norm := normalizeMRUPath(wsRoot, p); norm != "" && mruRank[norm] == 0 {
			mruRank[norm] = i + 1
		}
	}
	files := make([]appport.FilesTreeEntry, 0, len(msg.entries))
	for _, e := range msg.entries {
		if !e.Dir {
			files = append(files, e)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		ri := mruRank[normalizeMRUPath(wsRoot, files[i].RelPath)]
		if ri == 0 {
			ri = mruRank[files[i].RelPath]
		}
		rj := mruRank[normalizeMRUPath(wsRoot, files[j].RelPath)]
		if rj == 0 {
			rj = mruRank[files[j].RelPath]
		}
		if ri > 0 && rj > 0 {
			return ri < rj
		}
		return ri > 0 && rj == 0
	})
	items := make([]kit.PickerItem, 0, len(files))
	mruCount := len(m.mruFiles)
	for _, e := range files {
		rel := e.RelPath
		if rel == "" {
			rel = e.Path
		}
		cat := "FILE"
		tone := kit.ToneNeutral
		boost := 0
		rank := mruRank[normalizeMRUPath(wsRoot, rel)]
		if rank == 0 {
			rank = mruRank[rel]
		}
		if rank > 0 {
			cat = "RECENT"
			tone = kit.ToneInfo
			boost = max(5, (mruCount-rank+1)*5)
		}
		title := rel
		if title == "" {
			title = e.Name
		}
		detail := ""
		if e.Name != "" && e.Name != rel {
			detail = e.Name
		}
		items = append(items, kit.PickerItem{
			ID:           "file:" + rel,
			Title:        title,
			Detail:       detail,
			Category:     cat,
			CategoryTone: tone,
			Keywords:     rel + " " + e.Name,
			MRUBoost:     boost,
			Data:         rel,
		})
	}
	m.quickOpenPicker.SetItems(items)
}

func (m *WorkbenchModel) recordMRUFile(path string) {
	m.ensureMRULoaded()
	wsRoot := m.activeMRUWorkspaceRoot()
	norm := normalizeMRUPath(wsRoot, path)
	if norm == "" {
		return
	}
	out := make([]string, 0, min(maxMRUFilesPerWorkspace, len(m.mruFiles)+1))
	out = append(out, norm)
	for _, existing := range m.mruFiles {
		existingNorm := normalizeMRUPath(wsRoot, existing)
		if existingNorm == "" {
			existingNorm = existing
		}
		if existingNorm != norm {
			out = append(out, existingNorm)
			if len(out) >= maxMRUFilesPerWorkspace {
				break
			}
		}
	}
	m.mruFiles = out
	m.saveMRUFiles()
}

// --- Jump to Pane, Restore Hidden & Agent Switcher Pickers ---

func (m *WorkbenchModel) openJumpPanePicker() {
	wsTitles := workspaceTitleMap(m.store.Snapshot.Workspaces)
	items := make([]kit.PickerItem, 0, len(m.store.Snapshot.Panes))
	for _, p := range m.store.Snapshot.Panes {
		title := displayPaneTitle(p, m.panes[p.UID])
		cat := paneKindShortLabel(p.Kind)
		tone := paneKindTone(p.Kind)
		detail := wsTitles[p.WorkspaceID]
		if p.Collapsed {
			detail += " · hidden"
			tone = kit.ToneNeutral
		}
		items = append(items, kit.PickerItem{
			ID:           "jump:" + p.UID,
			Title:        title,
			Detail:       detail,
			Category:     cat,
			CategoryTone: tone,
			Keywords:     p.Ref + " " + p.Kind + " " + detail,
			Data:         p,
		})
	}
	m.jumpPanePicker.SetItems(items)
	m.jumpPanePicker.Reset()
	m.prefixArmed = false
	m.overlay = overlayJumpPane
}

func (m *WorkbenchModel) openJoinPanePicker() runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	curTab := m.store.ActiveTab()
	fp := m.store.FocusedPane()
	if ws == nil || fp == nil || fp.UID == "" {
		return nil
	}
	var items []kit.PickerItem
	for i, tab := range ws.Tabs {
		if curTab != nil && tab.ID == curTab.ID {
			continue
		}
		title := tab.Title
		if title == "" {
			title = fmt.Sprintf("Tab %d", i+1)
		}
		items = append(items, kit.PickerItem{
			ID:           fmt.Sprintf("join:tab:%d", tab.ID),
			Title:        fmt.Sprintf("%d:%s", i+1, title),
			Detail:       fmt.Sprintf("%d pane(s)", max(1, tab.PaneCount)),
			Category:     "TAB",
			CategoryTone: kit.ToneInfo,
			Keywords:     tab.Ref + " " + title,
			Data:         tab.ID,
		})
	}
	if len(items) == 0 {
		return m.pushToast(kit.ToastInfo, "Join Pane", "No other tabs in active workspace")
	}
	m.joinPanePicker.SetItems(items)
	m.joinPanePicker.Reset()
	m.prefixArmed = false
	m.overlay = overlayJoinPane
	return nil
}

func (m *WorkbenchModel) handleJoinPaneAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if !act.Confirmed {
		return nil
	}
	m.closeOverlay()
	dstTabID, ok := act.Item.Data.(int)
	if !ok || dstTabID <= 0 {
		return nil
	}
	srcUID := m.focusedPaneTarget()
	dstUID := m.firstPaneUIDInTab(dstTabID)
	dp := m.surfaceDragPort()
	if dp == nil || srcUID == "" || dstUID == "" {
		return m.pushToast(kit.ToastWarning, "Join Pane", "Unable to join pane into target tab")
	}
	return m.execSurfaceDragCmd("join_pane", func(ctx context.Context) error {
		return dp.JoinPane(ctx, appport.JoinPaneRequest{
			Source: srcUID,
			Target: dstUID,
			Axis:   "horizontal",
			Ratio:  0.5,
		})
	})
}

func (m *WorkbenchModel) openHiddenPanesPicker() runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	wsID := 0
	if ws != nil {
		wsID = ws.ID
	}
	var items []kit.PickerItem
	for _, p := range m.store.Snapshot.Panes {
		if !p.Collapsed || (wsID > 0 && p.WorkspaceID != wsID) {
			continue
		}
		items = append(items, kit.PickerItem{
			ID:           "show:" + p.UID,
			Title:        displayPaneTitle(p, m.panes[p.UID]),
			Detail:       p.Ref,
			Category:     paneKindShortLabel(p.Kind),
			CategoryTone: paneKindTone(p.Kind),
			Data:         p.UID,
		})
	}
	if len(items) == 0 {
		return m.pushToast(kit.ToastInfo, "Hidden Panes", "No hidden panes in this workspace")
	}
	m.hiddenPanePicker.SetItems(items)
	m.hiddenPanePicker.Reset()
	m.prefixArmed = false
	m.overlay = overlayHiddenPanes
	return nil
}

func (m *WorkbenchModel) openAgentSwitcher() {
	wsTitles := workspaceTitleMap(m.store.Snapshot.Workspaces)
	var agents []appport.PaneInfo
	for _, p := range m.store.Snapshot.Panes {
		if isAgentOrExternalAgentPane(p) {
			agents = append(agents, p)
		}
	}
	sort.SliceStable(agents, func(i, j int) bool {
		return m.agentAttentionRankLive(agents[i]) < m.agentAttentionRankLive(agents[j])
	})
	items := make([]kit.PickerItem, 0, len(agents))
	for _, p := range agents {
		cat := "IDLE"
		tone := kit.ToneSuccess
		switch {
		case isPaneWaitingApproval(p):
			n := p.PendingPermissions
			if n < 1 {
				n = 1
			}
			cat = fmt.Sprintf("⚠ %d", n)
			tone = kit.ToneWarning
		case isPaneError(p):
			cat = "ERR"
			tone = kit.ToneError
		case isPaneRunning(p):
			cat = "RUN"
			tone = kit.ToneInfo
		case m.unreadDone[p.UID] != "":
			cat = "DONE"
			tone = kit.ToneSuccess
		}
		detail := wsTitles[p.WorkspaceID]
		if p.Collapsed {
			detail += " · hidden"
		}
		items = append(items, kit.PickerItem{
			ID:           "agent:" + p.UID,
			Title:        displayPaneTitle(p, m.panes[p.UID]),
			Detail:       detail,
			Category:     cat,
			CategoryTone: tone,
			Keywords:     p.ExternalAgent + " " + p.Ref + " " + detail,
			Data:         p,
		})
	}
	m.agentSwitcher.SetItems(items)
	m.agentSwitcher.Reset()
	m.prefixArmed = false
	m.overlay = overlayAgentSwitcher
}

func workspaceTitleMap(workspaces []appport.WorkspaceInfo) map[int]string {
	out := make(map[int]string, len(workspaces))
	for _, ws := range workspaces {
		t := ws.Title
		if t == "" {
			t = ws.Ref
		}
		out[ws.ID] = t
	}
	return out
}
