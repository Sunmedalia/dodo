package review

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleGitModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	switch m.gitModal {
	case gitModalCommit, gitModalNewBranch, gitModalRenameBranch:
		if m.gitForm == nil {
			m.gitModal = gitModalNone
			return nil
		}
		return m.finishGitForm(m.gitForm.HandleKey(ev), ctx)
	default:
		if m.gitConfirm == nil {
			m.gitModal = gitModalNone
			return nil
		}
		return m.finishGitConfirm(m.gitConfirm.HandleKey(ev), ctx)
	}
}

func (m *Model) handleGitModalMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	switch m.gitModal {
	case gitModalCommit, gitModalNewBranch, gitModalRenameBranch:
		if m.gitForm != nil {
			return m.finishGitForm(m.gitForm.HandleMouse(ev, m.hits), ctx)
		}
	default:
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
		summary := strings.TrimSpace(res.Values["summary"])
		if summary == "" {
			return nil
		}
		desc := strings.TrimSpace(res.Values["description"])
		msg := summary
		if desc != "" {
			msg = summary + "\n\n" + desc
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
			Track:       res.Bools["track"],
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
	if res.Canceled || res.OptionID == "cancel" {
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
	switch kind {
	case gitModalDiscard:
		if res.OptionID == "discard" {
			return m.gitStageCmd(wsID, "discard", target)
		}
	case gitModalDeleteBranch:
		if res.OptionID == "delete" {
			return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{WorkspaceID: wsID, Op: "delete", Name: target}, "Deleted branch "+target)
		}
	case gitModalPush:
		if res.OptionID == "push" {
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "push", SetUpstream: m.gitStatus.Upstream == ""}, ctx)
		}
	case gitModalAbortMerge:
		if res.OptionID == "abort" {
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "abort_merge"}, ctx)
		}
	case gitModalSwitchBranch:
		if res.OptionID == "switch" {
			return m.gitBranchActionCmd(wsID, appport.GitBranchActionRequest{WorkspaceID: wsID, Op: "switch", Name: target}, "Switched to branch "+target)
		}
	case gitModalMergeBranch:
		if res.OptionID == "merge" {
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "merge", Ref: target}, ctx)
		}
	case gitModalStashPop:
		if res.OptionID == "pop" {
			return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "pop", Ref: target})
		}
	case gitModalStashDrop:
		if res.OptionID == "drop" {
			return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "drop", Ref: target})
		}
	case gitModalPRCheckout:
		if res.OptionID == "checkout" {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "checkout", Number: parsePositiveNumber(target)})
		}
	case gitModalPRToggleState:
		if op, numS, ok := strings.Cut(target, ":"); ok && (res.OptionID == "close" || res.OptionID == "reopen") {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: op, Number: parsePositiveNumber(numS)})
		}
	case gitModalIssueToggleState:
		if op, numS, ok := strings.Cut(target, ":"); ok && (res.OptionID == "close" || res.OptionID == "reopen") {
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: op, Number: parsePositiveNumber(numS)})
		}
	}
	return nil
}

func (m *Model) handleGitTabMouse(ev *tcell.EventMouse, primaryPressed, isWheel bool, ctx pane.Context) (runtime.Cmd, bool) {
	if cmd, handled := m.handleGitExtMouse(ev, primaryPressed, isWheel, ctx); handled {
		return cmd, true
	}
	wsID := m.effectiveWorkspaceID(ctx)
	switch m.activeTab {
	case tabGitChanges:
		if isWheel || primaryPressed {
			if handled, idx := m.gitFileList.HandleMouse(ev, m.hits); handled {
				m.focus = focusQueue
				if idx >= 0 && idx < len(m.gitFilesFiltered) {
					f := m.gitFilesFiltered[idx]
					return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f)), true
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
			switch m.historySub {
			case histSubCommits:
				if handled, idx := m.gitLogList.HandleMouse(ev, m.hits); handled {
					m.historyFocus = histFocusList
					if primaryPressed && idx >= 0 {
						if m.lastWidth < 48 {
							m.historyFocus = histFocusFiles
						}
						if cm, ok := m.selectedCommit(); ok {
							return m.gitCommitFilesCmd(wsID, cm.Hash), true
						}
					}
					return nil, true
				}
				if m.gitCommitFilesList != nil {
					if handled, idx := m.gitCommitFilesList.HandleMouse(ev, m.hits); handled {
						m.historyFocus = histFocusFiles
						if idx >= 0 && idx < len(m.gitExt.commitFiles) {
							m.gitExt.commitFileSel = idx
							return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[idx]), true
						}
						return nil, true
					}
				}
				if m.diffView.HandleMouse(ev, m.hits) {
					m.historyFocus = histFocusDiff
					return nil, true
				}
			case histSubBranches:
				prevSel := m.gitBranchList.Selection
				if handled, idx := m.gitBranchList.HandleMouse(ev, m.hits); handled {
					m.historyFocusBranches = true
					branches := m.filteredBranches()
					if primaryPressed && idx >= 0 && idx < len(branches) && idx == prevSel {
						return m.requestBranchActivate(branches[idx], ctx), true
					}
					return nil, true
				}
			case histSubStashes:
				if m.gitStashList != nil {
					if handled, _ := m.gitStashList.HandleMouse(ev, m.hits); handled {
						return nil, true
					}
				}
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
		if ha, ok := target.Data.(kit.DiffHunkAction); ok && ha.DiffViewID == m.diffView.ID {
			if m.activeTab == tabGitHistory {
				m.historyFocus = histFocusDiff
			} else {
				m.focus = focusDiff
			}
			m.diffView.SelectHunk(ha.HunkIndex)
			if m.activeTab == tabGitChanges && (ha.Action == "stage_hunk" || ha.Action == "unstage_hunk") {
				if f, ok := m.selectedGitFile(); ok {
					return m.gitStageHunkCmd(wsID, appport.GitStageHunkRequest{
						WorkspaceID: wsID,
						Path:        f.Path,
						Staged:      ha.Action == "unstage_hunk",
						HunkIndex:   ha.HunkIndex,
					}), true
				}
			}
			return nil, true
		}
		switch target.ID {
		case m.btnID("git_focus_queue"):
			m.focus = focusQueue
			return nil, true
		case m.btnID("hist_back_commits"):
			m.historyFocus = histFocusList
			return nil, true
		case m.btnID("changes_filter_clear"):
			m.changesFilterEditing = false
			m.changesFilterInput.Clear()
			m.applyChangesFilter("")
			if f, ok := m.selectedGitFile(); ok {
				return m.gitDiffCmd(wsID, f.Path, m.effectiveChangesStaged(f)), true
			}
			return nil, true
		case m.btnID("history_filter_clear"):
			m.historyFilterEditing = false
			m.historyFilterInput.Clear()
			m.historyFilterQuery = ""
			m.clampHistorySelections()
			return m.syncHistoryCommitFilesCmd(wsID), true
		case m.btnID("git_stage"), m.btnID("git_stage_all"):
			return m.gitStageCmd(wsID, "stage_all", ""), true
		case m.btnID("git_unstage_all"):
			return m.gitStageCmd(wsID, "unstage_all", ""), true
		case m.btnID("git_commit"):
			m.openCommitModal()
			return nil, true
		case m.btnID("git_diff_scope"):
			return m.toggleChangesStagedDiff(wsID, ctx), true
		case m.btnID("git_push"):
			m.openPushConfirmCtx(ctx)
			return nil, true
		case m.btnID("git_pull"):
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "pull"}, ctx), true
		case m.btnID("git_fetch"):
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "fetch"}, ctx), true
		case m.btnID("git_stash"):
			m.openStashPushModal()
			return nil, true
		case m.btnID("git_abort_merge"):
			m.openAbortMergeConfirm()
			return nil, true
		case m.btnID("git_new_branch"):
			fromRef := ""
			if m.historySub == histSubBranches {
				if b, ok := m.selectedGitBranch(); ok {
					fromRef = strings.TrimSpace(b.Ref)
					if fromRef == "" {
						fromRef = b.Name
					}
				}
			}
			m.openNewBranchModalFrom(fromRef)
			return nil, true
		case m.btnID("hist_sub_commits"):
			m.historySub = histSubCommits
			m.historyFocusBranches = false
			return nil, true
		case m.btnID("hist_sub_branches"):
			m.historySub = histSubBranches
			m.historyFocusBranches = true
			return nil, true
		case m.btnID("hist_sub_stashes"):
			m.historySub = histSubStashes
			m.historyFocusBranches = false
			return m.gitListStashesCmd(wsID), true
		case m.btnID("hist_more"):
			m.historyLimit += defaultHistLimit
			return m.gitLogCmd(wsID), true
		case m.btnID("stash_push"):
			m.openStashPushModal()
			return nil, true
		case m.btnID("stash_pop"):
			if s, ok := m.selectedStash(); ok {
				m.openStashPopConfirm(s.Ref, s.Message)
			}
			return nil, true
		case m.btnID("stash_apply"):
			if s, ok := m.selectedStash(); ok {
				return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "apply", Ref: s.Ref}), true
			}
			return nil, true
		case m.btnID("stash_drop"):
			if s, ok := m.selectedStash(); ok {
				m.openStashDropConfirm(s.Ref, s.Message)
			}
			return nil, true
		}
	}
	if m.lastDiffRect.Contains(x, y) {
		if m.activeTab == tabGitChanges {
			m.focus = focusDiff
			return nil, true
		}
		if m.activeTab == tabGitHistory && m.historySub == histSubCommits {
			m.historyFocus = histFocusDiff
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
	m.gitStatusSeq++
	seq := m.gitStatusSeq
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitStatusLoadedMsg{paneUID: paneUID, wsID: wsID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitDiffCmd(wsID int, path string, staged bool) runtime.Cmd {
	if m.gitPort == nil || path == "" {
		return nil
	}
	m.gitDiffSeq++
	seq := m.gitDiffSeq
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitDiff(ctx, appport.GitDiffRequest{WorkspaceID: wsID, Path: path, Staged: staged})
		return gitDiffLoadedMsg{paneUID: paneUID, wsID: wsID, seq: seq, path: path, staged: staged, res: res, err: err}
	}
}

func (m *Model) gitStageCmd(wsID int, op, path string) runtime.Cmd {
	if m.gitPort == nil || m.gitMutating {
		return nil
	}
	m.gitMutating = true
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
	if m.gitPort == nil || m.gitMutating {
		return nil
	}
	m.gitMutating = true
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitCommit(ctx, appport.GitCommitRequest{WorkspaceID: wsID, Message: message, Amend: amend})
		summary := strings.TrimSpace(res.Message)
		if summary == "" {
			if amend {
				summary = "Amended commit"
			} else {
				summary = "Committed changes"
			}
		}
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "commit", summary: summary, err: err}
	}
}

func (m *Model) gitLogCmd(wsID int) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	m.gitLogSeq++
	seq := m.gitLogSeq
	limit := m.historyLimit
	if limit <= 0 {
		limit = defaultHistLimit
	}
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitLog(ctx, appport.GitLogRequest{WorkspaceID: wsID, Limit: limit})
		return gitLogLoadedMsg{paneUID: paneUID, wsID: wsID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitBranchesCmd(wsID int) runtime.Cmd {
	if m.gitPort == nil {
		return nil
	}
	m.gitBranchesSeq++
	seq := m.gitBranchesSeq
	paneUID := m.paneUID
	port := m.gitPort
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.GitBranches(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitBranchesLoadedMsg{paneUID: paneUID, wsID: wsID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitBranchActionCmd(wsID int, req appport.GitBranchActionRequest, summary string) runtime.Cmd {
	if m.gitPort == nil || m.gitMutating {
		return nil
	}
	m.gitMutating = true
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
