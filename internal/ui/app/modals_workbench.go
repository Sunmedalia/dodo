package app

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) initWorkbenchModals() {
	m.confirmModal = kit.NewConfirmModal("workbench:confirm", "Confirm", "")
	m.formModal = kit.NewFormModal("workbench:form", "Form")
	m.quickOpenPicker = kit.NewFuzzyPicker("workbench:quickopen", "Quick Open File")
	m.quickOpenPicker.Placeholder = "Type filename or path…"
	m.jumpPanePicker = kit.NewFuzzyPicker("workbench:jumppane", "Jump to Pane")
	m.jumpPanePicker.Placeholder = "Filter panes across all workspaces…"
	m.hiddenPanePicker = kit.NewFuzzyPicker("workbench:hiddenpanes", "Restore Hidden Pane")
	m.hiddenPanePicker.Placeholder = "Choose hidden pane to restore…"
	m.agentSwitcher = kit.NewFuzzyPicker("workbench:agentswitcher", "Switch Agent")
	m.agentSwitcher.Placeholder = "Filter native & external CLI agents…"
	m.initOpsModal()
}

func (m *WorkbenchModel) openPromptRenamePane(paneUID, initialTitle string) {
	m.promptTargetPaneUID = paneUID
	m.openPromptFor(promptRenamePane, "", "", initialTitle)
}

func (m *WorkbenchModel) handleWorkbenchOverlayKey(ev *tcell.EventKey) runtime.Cmd {
	switch m.overlay {
	case overlayConfirm:
		return m.executeConfirmResult(m.confirmModal.HandleKey(ev))
	case overlayForm:
		return m.executeFormResult(m.formModal.HandleKey(ev))
	case overlayQuickOpen:
		return m.handleQuickOpenAction(m.quickOpenPicker.HandleKey(ev))
	case overlayJumpPane:
		return m.handleJumpPaneAction(m.jumpPanePicker.HandleKey(ev))
	case overlayHiddenPanes:
		return m.handleHiddenPaneAction(m.hiddenPanePicker.HandleKey(ev))
	case overlayAgentSwitcher:
		return m.handleAgentSwitcherAction(m.agentSwitcher.HandleKey(ev))
	case overlayOps:
		return m.handleOpsKey(ev)
	}
	return nil
}

func (m *WorkbenchModel) handleWorkbenchOverlayMouse(ev *tcell.EventMouse) runtime.Cmd {
	switch m.overlay {
	case overlayConfirm:
		return m.executeConfirmResult(m.confirmModal.HandleMouse(ev, m.hits))
	case overlayForm:
		return m.executeFormResult(m.formModal.HandleMouse(ev, m.hits))
	case overlayQuickOpen:
		return m.handleQuickOpenAction(m.quickOpenPicker.HandleMouse(ev, m.hits))
	case overlayJumpPane:
		return m.handleJumpPaneAction(m.jumpPanePicker.HandleMouse(ev, m.hits))
	case overlayHiddenPanes:
		return m.handleHiddenPaneAction(m.hiddenPanePicker.HandleMouse(ev, m.hits))
	case overlayAgentSwitcher:
		return m.handleAgentSwitcherAction(m.agentSwitcher.HandleMouse(ev, m.hits))
	case overlayOps:
		return m.handleOpsMouse(ev)
	}
	return nil
}

func (m *WorkbenchModel) handleWorkbenchOverlayPaste(raw, clean string) {
	switch m.overlay {
	case overlayForm:
		m.formModal.HandlePaste(raw)
	case overlayQuickOpen:
		m.quickOpenPicker.Input.Insert(clean)
		m.quickOpenPicker.Refilter()
	case overlayJumpPane:
		m.jumpPanePicker.Input.Insert(clean)
		m.jumpPanePicker.Refilter()
	case overlayHiddenPanes:
		m.hiddenPanePicker.Input.Insert(clean)
		m.hiddenPanePicker.Refilter()
	case overlayAgentSwitcher:
		m.agentSwitcher.Input.Insert(clean)
		m.agentSwitcher.Refilter()
	}
}

func (m *WorkbenchModel) renderWorkbenchOverlay(c *render.Canvas, hm *render.HitMap) {
	switch m.overlay {
	case overlayConfirm:
		m.confirmModal.Render(c, hm, m.theme)
	case overlayForm:
		m.formModal.Render(c, hm, m.theme)
	case overlayQuickOpen:
		m.quickOpenPicker.RenderModal(c, hm, m.theme)
	case overlayJumpPane:
		m.jumpPanePicker.RenderModal(c, hm, m.theme)
	case overlayHiddenPanes:
		m.hiddenPanePicker.RenderModal(c, hm, m.theme)
	case overlayAgentSwitcher:
		m.agentSwitcher.RenderModal(c, hm, m.theme)
	case overlayOps:
		m.renderOpsModal(c, hm)
	}
}

func (m *WorkbenchModel) handleQuickOpenAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if act.Confirmed {
		m.closeOverlay()
		if path, ok := act.Item.Data.(string); ok && path != "" {
			return m.openFileInFilesPane(path, 0)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleJumpPaneAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if act.Confirmed {
		m.closeOverlay()
		if p, ok := act.Item.Data.(appport.PaneInfo); ok && p.UID != "" {
			if p.Collapsed {
				return store.ShowPaneCmd(m.opts.Client, p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleHiddenPaneAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if act.Confirmed {
		m.closeOverlay()
		if uid, ok := act.Item.Data.(string); ok && uid != "" {
			return store.ShowPaneCmd(m.opts.Client, uid)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleAgentSwitcherAction(act kit.PickerAction) runtime.Cmd {
	if act.Canceled {
		m.closeOverlay()
		return nil
	}
	if act.Confirmed {
		m.closeOverlay()
		if p, ok := act.Item.Data.(appport.PaneInfo); ok && p.UID != "" {
			m.clearUnreadDone(p.UID)
			if p.Collapsed {
				return store.ShowPaneCmd(m.opts.Client, p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
	}
	return nil
}

type quickOpenFilesMsg struct {
	wsID    int
	entries []appport.FilesTreeEntry
	err     error
}

type worktreeActionMsg struct {
	op    string
	title string
	err   error
}

type confirmActionKind uint8

const (
	confirmNone confirmActionKind = iota
	confirmClosePane
	confirmCloseTab
	confirmCloseWorkspace
	confirmUntrustedScript
)

type confirmPayload struct {
	kind       confirmActionKind
	paneUID    string
	wsRef      string
	tabRef     string
	wsID       int
	isWorktree bool
	wsRoot     string
}

type formActionKind uint8

const (
	formNone formActionKind = iota
	formNewWorkspace
	formRunPopupCmd
	formInboxSend
	formNewGroup
)

// --- Busy-Close & Workspace Confirmations ---

func isPaneBusy(p appport.PaneInfo) bool {
	if p.Exited {
		return false
	}
	if p.AgentTurnActive || p.PendingPermissions > 0 {
		return true
	}
	if strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running") {
		return true
	}
	return strings.EqualFold(p.State, "busy")
}

func (m *WorkbenchModel) requestClosePane(uid string) runtime.Cmd {
	if uid == "" {
		return nil
	}
	p := m.lookupPaneInfo(uid)
	if p == nil || !isPaneBusy(*p) {
		return store.ClosePaneCmd(m.opts.Client, uid)
	}
	title := displayPaneTitle(*p, m.panes[uid])
	m.confirmModal.Open(
		"Close Busy Pane?",
		fmt.Sprintf("%q is currently active.", title),
		[]string{"Choose Hide to keep it running in the background, or Close to terminate it."},
		confirmPayload{kind: confirmClosePane, paneUID: uid},
		kit.ConfirmOption{ID: "hide", Key: "h", Label: "Hide & Keep Running", Tone: kit.ToneInfo, Primary: true},
		kit.ConfirmOption{ID: "close", Key: "c", Label: "Close", Tone: kit.ToneError},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.overlay = overlayConfirm
	return nil
}

func (m *WorkbenchModel) requestCloseTab(wsRef, tabRef string, wsID, tabID int) runtime.Cmd {
	if tabRef == "" {
		return nil
	}
	busyCount := 0
	paneCount := 0
	for _, p := range m.store.Snapshot.Panes {
		if p.WorkspaceID == wsID && p.TabID == tabID && !p.Collapsed {
			paneCount++
			if isPaneBusy(p) {
				busyCount++
			}
		}
	}
	if busyCount == 0 && paneCount <= 1 {
		return store.CloseTabCmd(m.opts.Client, wsRef, tabRef, false)
	}
	msg := fmt.Sprintf("Close tab with %d panes?", paneCount)
	if busyCount > 0 {
		msg = fmt.Sprintf("Close tab with %d active pane(s)?", busyCount)
	}
	m.confirmModal.Open(
		"Close Tab?",
		msg,
		nil,
		confirmPayload{kind: confirmCloseTab, wsRef: wsRef, tabRef: tabRef},
		kit.ConfirmOption{ID: "close", Key: "c", Label: "Close Tab", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.overlay = overlayConfirm
	return nil
}

func (m *WorkbenchModel) requestCloseWorkspace(ws appport.WorkspaceInfo) runtime.Cmd {
	wsRef := ws.Ref
	if wsRef == "" && ws.ID > 0 {
		wsRef = fmt.Sprintf("w%d", ws.ID)
	}
	title := ws.Title
	if title == "" {
		title = wsRef
	}
	opts := []kit.ConfirmOption{
		{ID: "close", Key: "c", Label: "Close Space", Tone: kit.ToneWarning, Primary: true},
	}
	details := []string{}
	if ws.Root != "" {
		details = append(details, "Path: "+ws.Root)
	}
	if ws.IsWorktree {
		opts = append(opts, kit.ConfirmOption{ID: "close_remove_wt", Key: "r", Label: "Close & Remove Worktree", Tone: kit.ToneError})
		details = append(details, "Git worktree branch: "+ws.Branch)
	}
	opts = append(opts, kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral})
	m.confirmModal.Open(
		"Close Workspace?",
		fmt.Sprintf("Close workspace %q?", title),
		details,
		confirmPayload{kind: confirmCloseWorkspace, wsRef: wsRef, wsID: ws.ID, isWorktree: ws.IsWorktree, wsRoot: ws.Root},
		opts...,
	)
	m.overlay = overlayConfirm
	return nil
}

func (m *WorkbenchModel) executeConfirmResult(res kit.ConfirmResult) runtime.Cmd {
	if !res.Handled {
		return nil
	}
	payload, _ := m.confirmModal.Data.(confirmPayload)
	m.closeOverlay()
	if res.Canceled || res.OptionID == "" || res.OptionID == "cancel" {
		return nil
	}
	switch payload.kind {
	case confirmClosePane:
		if res.OptionID == "hide" {
			return store.HidePaneCmd(m.opts.Client, payload.paneUID)
		}
		return store.ClosePaneCmd(m.opts.Client, payload.paneUID)
	case confirmCloseTab:
		return store.CloseTabCmd(m.opts.Client, payload.wsRef, payload.tabRef, true)
	case confirmCloseWorkspace:
		removeWT := res.OptionID == "close_remove_wt"
		return store.KillWorkspaceCmd(m.opts.Client, payload.wsRef, removeWT)
	case confirmUntrustedScript:
		if res.OptionID == "run" {
			return m.runScriptCmd(appport.RunScriptRequest{
				Workspace:         payload.wsRef,
				Name:              payload.tabRef,
				Popup:             payload.isWorktree,
				InPane:            !payload.isWorktree,
				Restart:           payload.wsRoot == "true",
				AllowUntrustedRun: true,
			})
		}
	}
	return nil
}

// --- New Workspace / Worktree & Run Popup Command Forms ---

func (m *WorkbenchModel) openNewWorkspaceForm(defaultWorktree bool) {
	modeIdx := 0
	if defaultWorktree {
		modeIdx = 1
	}
	m.formModal.Open("New Workspace", "Create", []kit.FormField{
		{ID: "title", Label: "Name", Kind: kit.FieldText, Placeholder: "feature-auth", Required: true},
		{ID: "mode", Label: "Type", Kind: kit.FieldSelect, Options: []string{"Shared Workspace", "Git Worktree"}, OptionIdx: modeIdx},
		{ID: "branch", Label: "Branch (worktree)", Kind: kit.FieldText, Placeholder: "leave blank to use name"},
	}, formNewWorkspace)
	m.prefixArmed = false
	m.overlay = overlayForm
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) openRunPopupForm() {
	m.formModal.Open("Run Command in Floating Popup", "Run", []kit.FormField{
		{ID: "cmd", Label: "Command", Kind: kit.FieldText, Placeholder: "lazygit", Required: true},
		{ID: "title", Label: "Title (optional)", Kind: kit.FieldText, Placeholder: "leave blank to use command"},
	}, formRunPopupCmd)
	m.prefixArmed = false
	m.overlay = overlayForm
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) executeFormResult(res kit.FormResult) runtime.Cmd {
	if !res.Handled {
		return nil
	}
	kind, _ := m.formModal.Data.(formActionKind)
	if res.Canceled {
		m.closeOverlay()
		return nil
	}
	if !res.Submitted {
		return nil
	}
	m.closeOverlay()
	switch kind {
	case formNewWorkspace:
		title := strings.TrimSpace(res.Values["title"])
		if title == "" {
			return nil
		}
		if res.Values["mode"] == "Git Worktree" {
			if m.opts.Client.Git == nil {
				return m.pushToast(kit.ToastError, "Worktree", "Git worktree port unavailable")
			}
			baseRef := strings.TrimSpace(res.Values["branch"])
			port := m.opts.Client.Git
			return func(ctx context.Context) runtime.Msg {
				_, err := port.CreateWorktree(ctx, appport.WorktreeCreateRequest{
					Name:    title,
					BaseRef: baseRef,
				})
				return worktreeActionMsg{op: "create", title: title, err: err}
			}
		}
		return store.NewWorkspaceCmd(m.opts.Client, title)

	case formRunPopupCmd:
		cmdStr := strings.TrimSpace(res.Values["cmd"])
		if cmdStr == "" {
			return nil
		}
		title := strings.TrimSpace(res.Values["title"])
		if title == "" {
			title = cmdStr
		}
		return store.TogglePopupCmd(m.opts.Client, appport.PopupRequest{
			Workspace: m.activeWorkspaceRef(),
			Cmd:       cmdStr,
			Title:     title,
			WidthPct:  84,
			HeightPct: 78,
		})

	case formInboxSend:
		body := strings.TrimSpace(res.Values["body"])
		if body == "" {
			return nil
		}
		wsID := 0
		if ws := m.store.ActiveWorkspace(); ws != nil {
			wsID = ws.ID
		}
		return m.sendInboxQuickCmd(appport.InboxSendRequest{
			SenderPane:  m.store.FocusedPaneUID,
			WorkspaceID: wsID,
			To:          strings.TrimSpace(res.Values["to"]),
			Kind:        strings.TrimSpace(res.Values["kind"]),
			Title:       strings.TrimSpace(res.Values["title"]),
			Body:        body,
		})

	case formNewGroup:
		name := strings.TrimSpace(res.Values["name"])
		if name == "" {
			return nil
		}
		wsID := 0
		if ws := m.store.ActiveWorkspace(); ws != nil {
			wsID = ws.ID
		}
		return m.createGroupQuickCmd(appport.GroupCreateRequest{
			Name:        name,
			Topic:       strings.TrimSpace(res.Values["topic"]),
			WorkspaceID: wsID,
		})
	}
	return nil
}

// --- Quick Open File Picker (Ctrl+P + MRU boost) ---

func (m *WorkbenchModel) openQuickOpen() runtime.Cmd {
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
	// Put MRU files first, then remaining files in tree order.
	mruRank := make(map[string]int, len(m.mruFiles))
	for i, p := range m.mruFiles {
		mruRank[p] = i + 1
	}
	files := make([]appport.FilesTreeEntry, 0, len(msg.entries))
	for _, e := range msg.entries {
		if !e.Dir {
			files = append(files, e)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		ri := mruRank[files[i].RelPath]
		rj := mruRank[files[j].RelPath]
		if ri > 0 && rj > 0 {
			return ri < rj
		}
		return ri > 0 && rj == 0
	})
	items := make([]kit.PickerItem, 0, len(files))
	for _, e := range files {
		rel := e.RelPath
		if rel == "" {
			rel = e.Path
		}
		cat := "FILE"
		tone := kit.ToneNeutral
		if mruRank[rel] > 0 {
			cat = "RECENT"
			tone = kit.ToneInfo
		}
		items = append(items, kit.PickerItem{
			ID:           "file:" + rel,
			Title:        e.Name,
			Detail:       rel,
			Category:     cat,
			CategoryTone: tone,
			Keywords:     rel,
			Data:         rel,
		})
	}
	m.quickOpenPicker.SetItems(items)
}

func (m *WorkbenchModel) recordMRUFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	out := make([]string, 0, min(64, len(m.mruFiles)+1))
	out = append(out, path)
	for _, existing := range m.mruFiles {
		if existing != path {
			out = append(out, existing)
			if len(out) >= 64 {
				break
			}
		}
	}
	m.mruFiles = out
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
		case p.PendingPermissions > 0:
			cat = fmt.Sprintf("⚠ %d", p.PendingPermissions)
			tone = kit.ToneWarning
		case strings.EqualFold(p.AgentState, "error") || strings.EqualFold(p.ExternalState, "error"):
			cat = "ERR"
			tone = kit.ToneError
		case p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running"):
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

func (m *WorkbenchModel) agentAttentionRankLive(p appport.PaneInfo) int {
	switch {
	case p.PendingPermissions > 0:
		return 0
	case strings.EqualFold(p.AgentState, "error") || strings.EqualFold(p.ExternalState, "error"):
		return 1
	case p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.ExternalState, "running"):
		return 2
	case m.unreadDone[p.UID] != "":
		return 3
	default:
		return 4
	}
}

func (m *WorkbenchModel) openTabOverflowMenu(anchorX, anchorY int) {
	ws := m.store.ActiveWorkspace()
	if ws == nil || len(ws.Tabs) == 0 {
		return
	}
	activeTab := m.store.ActiveTab()
	items := make([]kit.MenuItem, 0, len(ws.Tabs))
	for i, tab := range ws.Tabs {
		title := tab.Title
		if title == "" {
			title = fmt.Sprintf("Tab %d", i+1)
		}
		badge, _ := m.tabAttentionBadge(ws.ID, tab.ID)
		items = append(items, kit.MenuItem{
			ID:      fmt.Sprintf("tab:switch:%d", tab.ID),
			Label:   fmt.Sprintf("%d:%s", i+1, title),
			Detail:  badge,
			Checked: activeTab != nil && tab.ID == activeTab.ID,
			Data:    menuTargetData{wsID: ws.ID, tabID: tab.ID},
		})
	}
	m.contextMenu.Open("Tabs", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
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
