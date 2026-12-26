package review

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type workbenchTab uint8

const (
	tabReview workbenchTab = iota
	tabGitChanges
	tabGitHistory
	tabGitPRs
	tabGitIssues
)

type gitStatusLoadedMsg struct {
	paneUID string
	wsID    int
	res     appport.GitStatusResult
	err     error
}

type gitDiffLoadedMsg struct {
	paneUID string
	wsID    int
	path    string
	staged  bool
	res     appport.GitDiffResult
	err     error
}

type gitLogLoadedMsg struct {
	paneUID string
	wsID    int
	res     appport.GitLogResult
	err     error
}

type gitBranchesLoadedMsg struct {
	paneUID string
	wsID    int
	res     appport.GitBranchesResult
	err     error
}

type gitActionDoneMsg struct {
	paneUID string
	wsID    int
	op      string
	summary string
	err     error
}

type gitModalKind uint8

const (
	gitModalNone gitModalKind = iota
	gitModalCommit
	gitModalDiscard
	gitModalNewBranch
	gitModalRenameBranch
	gitModalDeleteBranch
)

// SetGitPort wires appport.GitPort into the Review pane, enabling Git status
// badges, staging/unstaging, commits, discard confirmation, log, and branches.
func (m *Model) SetGitPort(git appport.GitPort) {
	if m == nil {
		return
	}
	m.gitPort = git
}

func (m *Model) gitFileStatusFor(relPath string) (appport.GitFileStatus, bool) {
	for _, gf := range m.gitStatus.Files {
		if gf.Path == relPath {
			return gf, true
		}
	}
	return appport.GitFileStatus{}, false
}

func (m *Model) switchWorkbenchTab(tab workbenchTab, ctx pane.Context) runtime.Cmd {
	if m.gitPort == nil && tab != tabReview {
		return nil
	}
	m.activeTab = tab
	m.gitExt.prShowDiff = false
	wsID := m.effectiveWorkspaceID(ctx)
	switch tab {
	case tabGitChanges:
		return m.gitStatusCmd(wsID)
	case tabGitHistory:
		m.gitExt.commitInspect = false
		return runtime.Batch(m.gitLogCmd(wsID), m.gitBranchesCmd(wsID))
	case tabGitPRs:
		return m.gitListPRsCmd(wsID)
	case tabGitIssues:
		return m.gitListIssuesCmd(wsID)
	default:
		if _, ok := m.SelectedFile(); ok {
			m.syncDiffView(true, m.diffView.CurrentHunk(), m.diffView.ScrollY)
		} else {
			m.diffView.SetUnifiedDiff("", "")
		}
		return m.refreshCmd(wsID)
	}
}

func (m *Model) handleGitMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	if cmd, handled := m.handleGitExtMsg(msg, ctx); handled {
		return cmd, true
	}
	curWS := m.effectiveWorkspaceID(ctx)
	switch ev := msg.(type) {
	case gitStatusLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git status failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		prevPath := ""
		if cur, ok := m.selectedGitFile(); ok {
			prevPath = cur.Path
		}
		m.gitStatus = ev.res
		m.gitFileList.SetCount(len(ev.res.Files))
		if len(ev.res.Files) == 0 {
			if m.activeTab == tabGitChanges {
				m.diffView.SetUnifiedDiff("", "")
			}
			return nil, true
		}
		sel := m.gitFileList.Selection
		if prevPath != "" {
			for i, f := range ev.res.Files {
				if f.Path == prevPath {
					sel = i
					break
				}
			}
		}
		if sel < 0 || sel >= len(ev.res.Files) {
			sel = 0
		}
		m.gitFileList.Select(sel)
		if m.activeTab == tabGitChanges {
			f := ev.res.Files[sel]
			return m.gitDiffCmd(m.effectiveWorkspaceID(ctx), f.Path, m.gitDiffStaged && f.Staged), true
		}
		return nil, true

	case gitDiffLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git diff failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if m.activeTab == tabGitChanges {
			if cur, ok := m.selectedGitFile(); ok && cur.Path != ev.path {
				return nil, true
			}
			m.diffView.SetUnifiedDiff(ev.path, ev.res.Diff)
			if m.searchQuery != "" {
				m.diffView.SetSearch(m.searchQuery)
			}
		} else if m.activeTab == tabGitHistory && m.gitExt.commitInspect {
			if m.gitExt.commitFileSel >= 0 && m.gitExt.commitFileSel < len(m.gitExt.commitFiles) && m.gitExt.commitFiles[m.gitExt.commitFileSel].Path != ev.path {
				return nil, true
			}
			m.diffView.SetUnifiedDiff(ev.path, ev.res.Diff)
			if m.searchQuery != "" {
				m.diffView.SetSearch(m.searchQuery)
			}
		}
		return nil, true

	case gitLogLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git log failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitLog = ev.res
		m.gitLogList.SetCount(len(ev.res.Commits))
		return nil, true

	case gitBranchesLoadedMsg:
		if ev.paneUID != m.paneUID || (curWS > 0 && ev.wsID > 0 && ev.wsID != curWS) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Git branches failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitBranches = ev.res
		m.gitBranchList.SetCount(len(ev.res.Branches))
		return nil, true

	case gitActionDoneMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, fmt.Sprintf("Git %s failed: %v", ev.op, ev.err), false, ctx)
			return nil, true
		}
		if ev.summary != "" {
			m.setBanner(kit.ToneSuccess, ev.summary, false, ctx)
		}
		wsID := m.effectiveWorkspaceID(ctx)
		cmds := []runtime.Cmd{m.gitStatusCmd(wsID)}
		if m.activeTab == tabGitHistory {
			cmds = append(cmds, m.gitLogCmd(wsID), m.gitBranchesCmd(wsID))
		}
		return runtime.Batch(cmds...), true
	}
	return nil, false
}

func (m *Model) selectedGitFile() (appport.GitFileStatus, bool) {
	if m.gitFileList == nil {
		return appport.GitFileStatus{}, false
	}
	idx := m.gitFileList.Selection
	if idx < 0 || idx >= len(m.gitStatus.Files) {
		return appport.GitFileStatus{}, false
	}
	return m.gitStatus.Files[idx], true
}

func (m *Model) selectedGitBranch() (appport.GitBranchInfo, bool) {
	if m.gitBranchList == nil {
		return appport.GitBranchInfo{}, false
	}
	idx := m.gitBranchList.Selection
	if idx < 0 || idx >= len(m.gitBranches.Branches) {
		return appport.GitBranchInfo{}, false
	}
	return m.gitBranches.Branches[idx], true
}

func (m *Model) handleGitChangesKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "tab":
		if m.focus == focusQueue {
			m.focus = focusDiff
		} else {
			m.focus = focusQueue
		}
	case "j", "down":
		if m.focus == focusQueue {
			if m.gitFileList.SelectNext() {
				if f, ok := m.selectedGitFile(); ok {
					return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged && f.Staged)
				}
			}
		} else {
			m.diffView.ScrollBy(1)
		}
	case "k", "up":
		if m.focus == focusQueue {
			if m.gitFileList.SelectPrev() {
				if f, ok := m.selectedGitFile(); ok {
					return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged && f.Staged)
				}
			}
		} else {
			m.diffView.ScrollBy(-1)
		}
	case "l", "right", "enter":
		if m.focus == focusQueue {
			m.focus = focusDiff
		} else {
			m.diffView.ScrollHorizontal(4)
		}
	case "h", "left":
		if m.focus == focusDiff && m.diffView.ScrollX == 0 {
			m.focus = focusQueue
		} else {
			m.diffView.ScrollHorizontal(-4)
		}
	case "d":
		m.gitDiffStaged = !m.gitDiffStaged
		if f, ok := m.selectedGitFile(); ok {
			return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged)
		}
	case "s":
		if f, ok := m.selectedGitFile(); ok {
			op := "stage"
			if f.Staged && !f.Changed {
				op = "unstage"
			}
			return m.gitStageCmd(wsID, op, f.Path)
		}
	case "S", "shift+s":
		return m.gitStageCmd(wsID, "stage_all", "")
	case "U", "shift+u":
		return m.gitStageCmd(wsID, "unstage_all", "")
	case "x":
		if f, ok := m.selectedGitFile(); ok {
			m.openDiscardConfirm(f.Path)
		}
	case "c":
		m.openCommitModal()
	case "v":
		m.toggleDiffMode(ctx)
	case "w":
		m.diffView.ToggleWrap()
	case "o":
		if f, ok := m.selectedGitFile(); ok && ctx.OpenFile != nil {
			ctx.OpenFile(f.Path, m.diffView.CurrentHunkLine())
		}
	case "]":
		m.diffView.NextHunk()
	case "[":
		m.diffView.PrevHunk()
	case "pageup":
		m.diffView.PageUp()
	case "pagedown":
		m.diffView.PageDown()
	case "ctrl+r":
		return m.gitStatusCmd(wsID)
	}
	return nil
}

func (m *Model) handleGitHistoryKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "tab":
		m.historyFocusBranches = !m.historyFocusBranches
	case "h", "left":
		m.historyFocusBranches = false
	case "l", "right":
		m.historyFocusBranches = true
	case "j", "down":
		if m.historyFocusBranches {
			m.gitBranchList.SelectNext()
		} else {
			m.gitLogList.SelectNext()
		}
	case "k", "up":
		if m.historyFocusBranches {
			m.gitBranchList.SelectPrev()
		} else {
			m.gitLogList.SelectPrev()
		}
	case "enter":
		if m.historyFocusBranches {
			if b, ok := m.selectedGitBranch(); ok && !b.Current {
				return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{
					WorkspaceID: wsID,
					Op:          "switch",
					Name:        b.Name,
				}, "Switched to branch "+b.Name)
			}
		}
	case "n":
		m.openNewBranchModal()
	case "R", "shift+r":
		if b, ok := m.selectedGitBranch(); ok && !b.Remote {
			m.openRenameBranchModal(b.Name)
		}
	case "D", "shift+d":
		if b, ok := m.selectedGitBranch(); ok && !b.Current && !b.Remote {
			m.openDeleteBranchConfirm(b.Name)
		}
	case "c":
		m.openCommitModal()
	case "ctrl+r":
		return runtime.Batch(m.gitLogCmd(wsID), m.gitBranchesCmd(wsID))
	}
	return nil
}

func (m *Model) openCommitModal() {
	fm := kit.NewFormModal(m.paneUID+":commit", "Git Commit")
	fm.Open("Git Commit", "Commit", []kit.FormField{
		{ID: "message", Label: "Commit Message", Kind: kit.FieldMultiline, Required: true, Placeholder: "feat: describe your change"},
		{ID: "amend", Label: "Amend previous commit", Kind: kit.FieldToggle, BoolValue: false},
	}, nil)
	m.gitForm = fm
	m.gitModal = gitModalCommit
}

func (m *Model) openDiscardConfirm(path string) {
	m.gitModalTarget = path
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":discard",
		"Discard Changes",
		fmt.Sprintf("Discard unstaged changes to %s? This cannot be undone.", path),
		kit.ConfirmOption{ID: "discard", Key: "y", Label: "Discard", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalDiscard
}

func (m *Model) openNewBranchModal() {
	fm := kit.NewFormModal(m.paneUID+":new_branch", "New Git Branch")
	fm.Open("New Git Branch", "Create", []kit.FormField{
		{ID: "name", Label: "Branch Name", Kind: kit.FieldText, Required: true, Placeholder: "feat/my-branch"},
		{ID: "from", Label: "Base Ref (optional)", Kind: kit.FieldText, Placeholder: "HEAD"},
		{ID: "switch", Label: "Switch to new branch", Kind: kit.FieldToggle, BoolValue: true},
	}, nil)
	m.gitForm = fm
	m.gitModal = gitModalNewBranch
}

func (m *Model) openRenameBranchModal(oldName string) {
	m.gitModalTarget = oldName
	fm := kit.NewFormModal(m.paneUID+":rename_branch", "Rename Branch")
	fm.Open("Rename Branch "+oldName, "Rename", []kit.FormField{
		{ID: "name", Label: "New Branch Name", Kind: kit.FieldText, Value: oldName, Required: true},
	}, oldName)
	m.gitForm = fm
	m.gitModal = gitModalRenameBranch
}

func (m *Model) openDeleteBranchConfirm(name string) {
	m.gitModalTarget = name
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":delete_branch",
		"Delete Branch",
		fmt.Sprintf("Delete local branch %s?", name),
		kit.ConfirmOption{ID: "delete", Key: "y", Label: "Delete", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalDeleteBranch
}

func (m *Model) handleGitModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	switch m.gitModal {
	case gitModalCommit, gitModalNewBranch, gitModalRenameBranch:
		if m.gitForm == nil {
			m.gitModal = gitModalNone
			return nil
		}
		return m.finishGitForm(m.gitForm.HandleKey(ev), ctx)
	case gitModalDiscard, gitModalDeleteBranch:
		if m.gitConfirm == nil {
			m.gitModal = gitModalNone
			return nil
		}
		return m.finishGitConfirm(m.gitConfirm.HandleKey(ev), ctx)
	}
	return nil
}

func (m *Model) handleGitModalMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	switch m.gitModal {
	case gitModalCommit, gitModalNewBranch, gitModalRenameBranch:
		if m.gitForm != nil {
			return m.finishGitForm(m.gitForm.HandleMouse(ev, m.hits), ctx)
		}
	case gitModalDiscard, gitModalDeleteBranch:
		if m.gitConfirm != nil {
			return m.finishGitConfirm(m.gitConfirm.HandleMouse(ev, m.hits), ctx)
		}
	}
	return nil
}

func (m *Model) finishGitForm(res kit.FormResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.gitModal = gitModalNone
		m.gitForm = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.gitModal
	target := m.gitModalTarget
	m.gitModal = gitModalNone
	m.gitForm = nil
	wsID := m.effectiveWorkspaceID(ctx)
	switch kind {
	case gitModalCommit:
		msg := strings.TrimSpace(res.Values["message"])
		if msg == "" {
			return nil
		}
		return m.gitCommitCmd(wsID, msg, res.Bools["amend"])
	case gitModalNewBranch:
		name := strings.TrimSpace(res.Values["name"])
		if name == "" {
			return nil
		}
		return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{
			WorkspaceID: wsID,
			Op:          "create",
			Name:        name,
			From:        strings.TrimSpace(res.Values["from"]),
			SwitchTo:    res.Bools["switch"],
		}, "Created branch "+name)
	case gitModalRenameBranch:
		newName := strings.TrimSpace(res.Values["name"])
		if newName == "" || newName == target {
			return nil
		}
		return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{
			WorkspaceID: wsID,
			Op:          "rename",
			Name:        target,
			NewName:     newName,
		}, "Renamed branch to "+newName)
	}
	return nil
}

func (m *Model) finishGitConfirm(res kit.ConfirmResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.gitModal = gitModalNone
		m.gitConfirm = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	kind := m.gitModal
	target := m.gitModalTarget
	m.gitModal = gitModalNone
	m.gitConfirm = nil
	wsID := m.effectiveWorkspaceID(ctx)
	if kind == gitModalDiscard && res.OptionID == "discard" {
		return m.gitStageCmd(wsID, "discard", target)
	}
	if kind == gitModalDeleteBranch && res.OptionID == "delete" {
		return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{
			WorkspaceID: wsID,
			Op:          "delete",
			Name:        target,
		}, "Deleted branch "+target)
	}
	return nil
}

func (m *Model) handleGitTabMouse(ev *tcell.EventMouse, primaryPressed, isWheel bool, ctx pane.Context) (runtime.Cmd, bool) {
	wsID := m.effectiveWorkspaceID(ctx)
	switch m.activeTab {
	case tabGitChanges:
		if isWheel || primaryPressed {
			if handled, idx := m.gitFileList.HandleMouse(ev, m.hits); handled {
				m.focus = focusQueue
				if idx >= 0 && idx < len(m.gitStatus.Files) {
					f := m.gitStatus.Files[idx]
					return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged && f.Staged), true
				}
				return nil, true
			}
		}
		if m.diffView.HandleMouse(ev, m.hits) {
			m.focus = focusDiff
			return nil, true
		}
	case tabGitHistory:
		if isWheel || primaryPressed {
			if handled, _ := m.gitLogList.HandleMouse(ev, m.hits); handled {
				m.historyFocusBranches = false
				return nil, true
			}
			if handled, idx := m.gitBranchList.HandleMouse(ev, m.hits); handled {
				m.historyFocusBranches = true
				if primaryPressed && idx >= 0 && idx < len(m.gitBranches.Branches) {
					b := m.gitBranches.Branches[idx]
					if !b.Current {
						return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{
							WorkspaceID: wsID,
							Op:          "switch",
							Name:        b.Name,
						}, "Switched to branch "+b.Name), true
					}
				}
				return nil, true
			}
		}
	}
	if !primaryPressed {
		return nil, false
	}
	x, y := ev.Position()
	if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton {
		if tab, ok := target.Data.(workbenchTab); ok {
			return m.switchWorkbenchTab(tab, ctx), true
		}
		switch target.ID {
		case m.btnID("git_stage"):
			if f, ok := m.selectedGitFile(); ok {
				op := "stage"
				if f.Staged && !f.Changed {
					op = "unstage"
				}
				return m.gitStageCmd(wsID, op, f.Path), true
			}
		case m.btnID("git_stage_all"):
			return m.gitStageCmd(wsID, "stage_all", ""), true
		case m.btnID("git_commit"):
			m.openCommitModal()
			return nil, true
		case m.btnID("git_diff_scope"):
			m.gitDiffStaged = !m.gitDiffStaged
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.gitDiffStaged), true
			}
			return nil, true
		case m.btnID("git_new_branch"):
			m.openNewBranchModal()
			return nil, true
		}
	}
	return nil, false
}

// --- Async GitPort Commands ---

func (m *Model) gitStatusCmd(wsID int) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitStatusLoadedMsg{paneUID: paneUID, wsID: wsID, res: res, err: err}
	}
}

func (m *Model) gitDiffCmd(wsID int, path string, staged bool) runtime.Cmd {
	if m.gitPort == nil || path == "" {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitDiff(ctx, appport.GitDiffRequest{WorkspaceID: wsID, Path: path, Staged: staged})
		return gitDiffLoadedMsg{paneUID: paneUID, wsID: wsID, path: path, staged: staged, res: res, err: err}
	}
}

func (m *Model) gitStageCmd(wsID int, op, path string) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	summary := "Git " + op
	if path != "" {
		summary += " " + path
	}
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.GitStage(ctx, appport.GitStageRequest{WorkspaceID: wsID, Op: op, Path: path})
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: op, summary: summary, err: err}
	}
}

func (m *Model) gitCommitCmd(wsID int, message string, amend bool) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.GitCommit(ctx, appport.GitCommitRequest{WorkspaceID: wsID, Message: message, Amend: amend})
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "commit", summary: "Committed changes", err: err}
	}
}

func (m *Model) gitLogCmd(wsID int) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitLog(ctx, appport.GitLogRequest{WorkspaceID: wsID, Limit: 80})
		return gitLogLoadedMsg{paneUID: paneUID, wsID: wsID, res: res, err: err}
	}
}

func (m *Model) gitBranchesCmd(wsID int) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitBranches(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitBranchesLoadedMsg{paneUID: paneUID, wsID: wsID, res: res, err: err}
	}
}

func (m *Model) gitBranchActionCmd(wsID int, req appport.GitBranchActionRequest, summary string) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.GitBranchAction(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: req.Op, summary: summary, err: err}
	}
}
