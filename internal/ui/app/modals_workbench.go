package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	m.quickOpenPicker.IsPath = true
	m.jumpPanePicker = kit.NewFuzzyPicker("workbench:jumppane", "Jump to Pane")
	m.jumpPanePicker.Placeholder = "Filter panes across all workspaces…"
	m.joinPanePicker = kit.NewFuzzyPicker("workbench:joinpane", "Join Pane into Tab")
	m.joinPanePicker.Placeholder = "Choose destination tab in active workspace…"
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
		if kind, ok := m.formModal.Data.(formActionKind); ok && kind == formOpenProjectDir && kit.NormalizeKey(ev) == "tab" {
			cur := m.formModal.FieldValue("path")
			if next := completeProjectDirInput(cur); next != cur {
				m.formModal.SetFieldValue("path", next)
				return nil
			}
		}
		return m.executeFormResult(m.formModal.HandleKey(ev))
	case overlayQuickOpen:
		return m.handleQuickOpenAction(m.quickOpenPicker.HandleKey(ev))
	case overlayJumpPane:
		return m.handleJumpPaneAction(m.jumpPanePicker.HandleKey(ev))
	case overlayJoinPane:
		return m.handleJoinPaneAction(m.joinPanePicker.HandleKey(ev))
	case overlayHiddenPanes:
		return m.handleHiddenPaneAction(m.hiddenPanePicker.HandleKey(ev))
	case overlayAgentSwitcher:
		return m.handleAgentSwitcherAction(m.agentSwitcher.HandleKey(ev))
	case overlayOps:
		return m.handleOpsKey(ev)
	case overlayThemePicker:
		return m.handleThemePickerAction(m.themeState.picker.HandleKey(ev))
	case overlayBranchPicker:
		if m.branchPicker.picker != nil {
			return m.handleBranchPickerAction(m.branchPicker.picker.HandleKey(ev))
		}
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
	case overlayJoinPane:
		return m.handleJoinPaneAction(m.joinPanePicker.HandleMouse(ev, m.hits))
	case overlayHiddenPanes:
		return m.handleHiddenPaneAction(m.hiddenPanePicker.HandleMouse(ev, m.hits))
	case overlayAgentSwitcher:
		return m.handleAgentSwitcherAction(m.agentSwitcher.HandleMouse(ev, m.hits))
	case overlayOps:
		return m.handleOpsMouse(ev)
	case overlayThemePicker:
		return m.handleThemePickerAction(m.themeState.picker.HandleMouse(ev, m.hits))
	case overlayBranchPicker:
		if m.branchPicker.picker != nil {
			return m.handleBranchPickerAction(m.branchPicker.picker.HandleMouse(ev, m.hits))
		}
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
	case overlayJoinPane:
		m.joinPanePicker.Input.Insert(clean)
		m.joinPanePicker.Refilter()
	case overlayOps:
		m.handleOpsPaste(clean)
	case overlayHiddenPanes:
		m.hiddenPanePicker.Input.Insert(clean)
		m.hiddenPanePicker.Refilter()
	case overlayAgentSwitcher:
		m.agentSwitcher.Input.Insert(clean)
		m.agentSwitcher.Refilter()
	case overlayBranchPicker:
		if m.branchPicker.picker != nil {
			m.branchPicker.picker.Input.Insert(clean)
			m.branchPicker.picker.Refilter()
		}
	case overlayThemePicker:
		m.themeState.picker.Input.Insert(clean)
		m.themeState.picker.Refilter()
		if sel, ok := m.themeState.picker.Selected(); ok {
			m.previewThemeByName(sel.ID)
		} else {
			m.restoreThemePreview()
		}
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
	case overlayJoinPane:
		m.joinPanePicker.RenderModal(c, hm, m.theme)
	case overlayHiddenPanes:
		m.hiddenPanePicker.RenderModal(c, hm, m.theme)
	case overlayAgentSwitcher:
		m.agentSwitcher.RenderModal(c, hm, m.theme)
	case overlayOps:
		m.renderOpsModal(c, hm)
	case overlayThemePicker:
		m.themeState.picker.RenderModal(c, hm, m.theme)
	case overlayBranchPicker:
		if m.branchPicker.picker != nil {
			m.branchPicker.picker.RenderModal(c, hm, m.theme)
		}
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
				m.pendingFocusUID = p.UID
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
			m.pendingFocusUID = uid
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
				m.pendingFocusUID = p.UID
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
	confirmRemoveWorktreeDirect
	confirmForceRemoveWorktree
	confirmSwitchBranch
	confirmStopWorker
	confirmRetryTask
	confirmVerifyTaskTests
	confirmUntrustedScript
	confirmClearGroup
	confirmArchiveGroup
	confirmDeleteGroup
	confirmArchiveOrDeleteGroup
	confirmStopProject
)

type confirmPayload struct {
	kind       confirmActionKind
	paneUID    string
	wsRef      string
	tabRef     string
	wsID       int
	isWorktree bool
	wsRoot     string
	snap       *appport.WorktreeSnapshotResult
	runID      string
	taskID     string
	workerID   string
	agent      string
	testCmd    string
	treeHash   string
}

type formActionKind uint8

const (
	formNone formActionKind = iota
	formNewWorkspace
	formCreateBranch
	formRunPopupCmd
	formInboxSend
	formNewGroup
	formVerifyTaskTests
	formRetryTaskAgent
	formResolveGateText
	formResolveGateSelect
	formEditGroupTopic
	formOpenProjectDir
)

// --- Busy-Close & Workspace Confirmations ---

func isPaneBusy(p appport.PaneInfo) bool {
	if p.Exited {
		return false
	}
	if isPaneWaitingApproval(p) || isPaneTurnActive(p) {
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

func (m *WorkbenchModel) executeConfirmResult(res kit.ConfirmResult) runtime.Cmd {
	if !res.Handled {
		return nil
	}
	payload, _ := m.confirmModal.Data.(confirmPayload)
	m.closeOverlay()
	if res.Canceled || res.OptionID == "" || res.OptionID == "cancel" {
		return nil
	}
	if cmd, handled := m.executeWorktreeConfirmResult(payload, res); handled {
		return cmd
	}
	if cmd, handled := m.executeTasksConfirmResult(payload, res); handled {
		return cmd
	}
	if cmd, handled := m.executeGroupConfirmResult(payload, res); handled {
		return cmd
	}
	switch payload.kind {
	case confirmClosePane:
		if res.OptionID == "hide" {
			return store.HidePaneCmd(m.opts.Client, payload.paneUID)
		}
		return store.ClosePaneCmd(m.opts.Client, payload.paneUID)
	case confirmCloseTab:
		return store.CloseTabCmd(m.opts.Client, payload.wsRef, payload.tabRef, true)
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
	case confirmStopProject:
		if res.OptionID == "stop" {
			return m.stopProjectByRootCmd(payload.wsRoot, false)
		}
		if res.OptionID == "force" {
			return m.stopProjectByRootCmd(payload.wsRoot, true)
		}
	}
	return nil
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
	if cmd, handled := m.executeTasksFormResult(kind, res); handled {
		return cmd
	}
	if cmd, handled := m.executeGroupFormResult(kind, res); handled {
		return cmd
	}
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
		closeOnExit := true
		return store.TogglePopupCmd(m.opts.Client, appport.PopupRequest{
			Workspace:   m.activeWorkspaceRef(),
			Cmd:         cmdStr,
			Title:       title,
			WidthPct:    84,
			HeightPct:   78,
			CloseOnExit: &closeOnExit,
		})

	case formInboxSend:
		body := strings.TrimSpace(res.Values["body"])
		if body == "" {
			return nil
		}
		to := strings.TrimSpace(res.Values["to"])
		if to == "" && strings.HasPrefix(body, "@") {
			if idx := strings.IndexAny(body, " \t\n"); idx > 1 {
				cand := strings.TrimSpace(body[1:idx])
				rest := strings.TrimSpace(body[idx+1:])
				if cand != "" && rest != "" {
					to = cand
					body = rest
				}
			}
		}
		wsID := 0
		if ws := m.store.ActiveWorkspace(); ws != nil {
			wsID = ws.ID
		}
		return m.sendInboxQuickCmd(appport.InboxSendRequest{
			From:        "human",
			SenderPane:  "",
			WorkspaceID: wsID,
			To:          to,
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
		preset := strings.TrimSpace(res.Values["preset"])
		if preset == "(none)" {
			preset = ""
		}
		req := appport.GroupCreateRequest{
			Name:        name,
			Topic:       strings.TrimSpace(res.Values["topic"]),
			Preset:      preset,
			WorkspaceID: wsID,
		}
		var patch appport.GroupPolicyPatch
		hasPatch := false
		if hopsStr := strings.TrimSpace(res.Values["max_hops"]); hopsStr != "" {
			if hops, err := strconv.Atoi(hopsStr); err == nil && hops >= 0 && hops <= 10 {
				patch.MaxAgentHops = &hops
				hasPatch = true
			}
		}
		if mode := strings.TrimSpace(res.Values["dispatch_mode"]); mode != "" {
			patch.DispatchMode = &mode
			hasPatch = true
		}
		if hasPatch {
			req.PolicyPatch = &patch
		}
		return m.createGroupQuickCmd(req)

	case formOpenProjectDir:
		rawPath := strings.TrimSpace(res.Values["path"])
		if rawPath == "" {
			return nil
		}
		if strings.HasPrefix(rawPath, "~/") || rawPath == "~" {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if rawPath == "~" {
					rawPath = home
				} else {
					rawPath = filepath.Join(home, rawPath[2:])
				}
			}
		}
		if !filepath.IsAbs(rawPath) {
			if base := m.activeWorkspaceRoot(); base != "" {
				rawPath = filepath.Join(base, rawPath)
			} else if abs, err := filepath.Abs(rawPath); err == nil {
				rawPath = abs
			}
		}
		clean := filepath.Clean(rawPath)
		st, err := os.Stat(clean)
		if err != nil || !st.IsDir() {
			return m.pushToast(kit.ToastError, "Open Project", "Directory not found: "+clean)
		}
		return runtime.Quit("switch:" + clean)
	}
	return nil
}

// --- Quick Open File Picker (Ctrl+P + MRU boost) ---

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
