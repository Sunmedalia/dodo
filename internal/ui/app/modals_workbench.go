package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/pathcanon"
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
	m.agentSwitcher.Placeholder = "Filter external CLI agents…"
	m.initOpsModal()
	m.initBotModal()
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
	case overlayBot:
		return m.handleBotKey(ev)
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
	case overlayBot:
		return m.handleBotMouse(ev)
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
	case overlayBot:
		m.handleBotPaste(clean)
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
	case overlayBot:
		m.renderBotModal(c, hm)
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
		clean := pathcanon.Canonical(rawPath)
		st, err := os.Stat(clean)
		if err != nil || !st.IsDir() {
			return m.pushToast(kit.ToastError, "Open Project", "Directory not found: "+clean)
		}
		return runtime.Quit("switch:" + clean)
	}
	return nil
}

// --- Quick Open File Picker (Ctrl+P + MRU boost) ---
