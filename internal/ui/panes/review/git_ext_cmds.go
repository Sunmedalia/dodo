package review

import (
	"context"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleGitExtMouse(ev *tcell.EventMouse, primaryPressed, isWheel bool, ctx pane.Context) (runtime.Cmd, bool) {
	wsID := m.effectiveWorkspaceID(ctx)
	x, y := ev.Position()
	switch m.activeTab {
	case tabGitPRs:
		if isWheel || primaryPressed {
			if m.gitExt.prList != nil {
				if handled, idx := m.gitExt.prList.HandleMouse(ev, m.hits); handled {
					if primaryPressed && idx >= 0 && idx < len(m.gitExt.prs) {
						m.gitExt.prSel = idx
						m.gitExt.prUserPicked = true
						m.gitExt.prShowDiff = false
						return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[idx].Number}), true
					}
					return nil, true
				}
			}
			if m.gitExt.prShowDiff {
				if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prFilesList != nil {
					if handled, idx := m.gitExt.prFilesList.HandleMouse(ev, m.hits); handled {
						if primaryPressed {
							m.selectPRDiffFile(idx)
						}
						return nil, true
					}
				}
				if m.diffView.HandleMouse(ev, m.hits) {
					return nil, true
				}
			} else if isWheel && m.gitExt.prMD != nil && m.gitExt.prDetailRect.Contains(x, y) {
				btns := ev.Buttons()
				if btns&tcell.WheelUp != 0 {
					m.gitExt.prMD.ScrollBy(-3)
				} else if btns&tcell.WheelDown != 0 {
					m.gitExt.prMD.ScrollBy(3)
				}
				return nil, true
			}
		}
		if primaryPressed {
			if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton {
				switch target.ID {
				case m.btnID("pr_more"):
					m.gitExt.prLimit += defaultGitExtLimit
					return m.gitListPRsCmd(wsID), true
				case m.btnID("pr_state"):
					return m.handleGitPRsKey("F", ctx), true
				case m.btnID("pr_new"):
					m.openCreatePRModal()
					return nil, true
				case m.btnID("pr_diff"):
					return m.handleGitPRsKey("d", ctx), true
				case m.btnID("pr_review"):
					return m.handleGitPRsKey("r", ctx), true
				case m.btnID("pr_checkout"):
					m.openCheckoutPRConfirm(m.selectedPRNumber())
					return nil, true
				case m.btnID("pr_merge"):
					if num := m.selectedPRNumber(); num > 0 {
						m.openMergePRModal(num)
					}
					return nil, true
				case m.btnID("pr_agent"):
					return m.handleGitPRsKey("A", ctx), true
				case m.btnID("pr_search_clear"):
					return m.handlePRSearchKey(nil, "escape", ctx), true
				}
			}
		}
	case tabGitIssues:
		if isWheel || primaryPressed {
			if m.gitExt.issueList != nil {
				if handled, idx := m.gitExt.issueList.HandleMouse(ev, m.hits); handled {
					if primaryPressed && idx >= 0 && idx < len(m.gitExt.issues) {
						m.gitExt.issueSel = idx
						return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[idx].Number}), true
					}
					return nil, true
				}
			}
			if isWheel && m.gitExt.issueMD != nil && m.gitExt.issueDetailRect.Contains(x, y) {
				btns := ev.Buttons()
				if btns&tcell.WheelUp != 0 {
					m.gitExt.issueMD.ScrollBy(-3)
				} else if btns&tcell.WheelDown != 0 {
					m.gitExt.issueMD.ScrollBy(3)
				}
				return nil, true
			}
		}
		if primaryPressed {
			if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitButton {
				switch target.ID {
				case m.btnID("issue_more"):
					m.gitExt.issueLimit += defaultGitExtLimit
					return m.gitListIssuesCmd(wsID), true
				case m.btnID("issue_state"):
					return m.handleGitIssuesKey("F", ctx), true
				case m.btnID("issue_new"):
					m.openCreateIssueModal()
					return nil, true
				case m.btnID("issue_comment"):
					return m.handleGitIssuesKey("r", ctx), true
				case m.btnID("issue_toggle"):
					return m.handleGitIssuesKey("x", ctx), true
				case m.btnID("issue_copy"):
					return m.handleGitIssuesKey("y", ctx), true
				case m.btnID("issue_agent"):
					return m.handleGitIssuesKey("A", ctx), true
				case m.btnID("issue_search_clear"):
					return m.handleIssueSearchKey(nil, "escape", ctx), true
				}
			}
		}
	}
	return nil, false
}

// --- Async Commands ---

func (m *Model) gitSyncCmd(wsID int, req appport.GitSyncRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil || m.gitMutating {
		return nil
	}
	if req.Op == "push" {
		if m.gitPushing {
			return nil
		}
		m.gitPushing = true
	} else {
		m.gitMutating = true
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitSync(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: req.Op, summary: res.Message, err: err}
	}
}

func (m *Model) gitListStashesCmd(wsID int) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	m.gitExt.stashesSeq++
	seq := m.gitExt.stashesSeq
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListStashes(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitStashesLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitStashActionCmd(wsID int, req appport.GitStashRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil || m.gitMutating {
		return nil
	}
	m.gitMutating = true
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitStashAction(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "stash " + req.Op, summary: res.Message, err: err}
	}
}

func (m *Model) gitStageHunkCmd(wsID int, req appport.GitStageHunkRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil || m.gitMutating {
		return nil
	}
	m.gitMutating = true
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitStageHunk(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "stage_hunk", summary: res.Message, err: err}
	}
}

func (m *Model) gitCommitFilesCmd(wsID int, hash string) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil || hash == "" {
		return nil
	}
	m.gitExt.commitSeq++
	seq := m.gitExt.commitSeq
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitCommitFiles(ctx, appport.GitCommitFilesRequest{WorkspaceID: wsID, Hash: hash})
		return gitCommitFilesLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitCommitFileDiffCmd(wsID int, hash string, f appport.GitCommitFileInfo) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil || hash == "" {
		return nil
	}
	m.gitDiffSeq++
	seq := m.gitDiffSeq
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitCommitFileDiff(ctx, appport.GitCommitFileDiffRequest{
			WorkspaceID: wsID, Hash: hash, Path: f.Path, OldPath: f.OldPath, Status: f.Status,
		})
		return gitDiffLoadedMsg{paneUID: paneUID, wsID: wsID, seq: seq, path: f.Path, res: res, err: err}
	}
}

func (m *Model) gitListPRsCmd(wsID int) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	m.gitExt.prsSeq++
	seq := m.gitExt.prsSeq
	paneUID := m.paneUID
	st := fallbackStr(m.gitExt.prState, "open")
	limit := m.gitExt.prLimit
	if limit <= 0 {
		limit = defaultGitExtLimit
	}
	q := m.gitExt.prSearchQuery
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListPRs(ctx, appport.GitPRListRequest{WorkspaceID: wsID, State: st, Limit: limit, Search: q})
		return gitPRsLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitPRActionCmd(wsID int, req appport.GitPRActionRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	if req.Op != "view" && req.Op != "diff" && req.Op != "open" {
		if m.gitMutating {
			return nil
		}
		m.gitMutating = true
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitPRAction(ctx, req)
		return gitPRActionDoneMsg{paneUID: paneUID, res: res, err: err}
	}
}

func (m *Model) gitListIssuesCmd(wsID int) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	m.gitExt.issuesSeq++
	seq := m.gitExt.issuesSeq
	paneUID := m.paneUID
	st := fallbackStr(m.gitExt.issueState, "open")
	limit := m.gitExt.issueLimit
	if limit <= 0 {
		limit = defaultGitExtLimit
	}
	q := m.gitExt.issueSearchQuery
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListIssues(ctx, appport.GitIssueListRequest{WorkspaceID: wsID, State: st, Limit: limit, Search: q})
		return gitIssuesLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
}

func (m *Model) gitIssueActionCmd(wsID int, req appport.GitIssueActionRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	if req.Op != "view" && req.Op != "open" {
		if m.gitMutating {
			return nil
		}
		m.gitMutating = true
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitIssueAction(ctx, req)
		return gitIssueActionDoneMsg{paneUID: paneUID, res: res, err: err}
	}
}

func splitCommaLabels(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parsePositiveNumber(raw string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(raw), "#"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
