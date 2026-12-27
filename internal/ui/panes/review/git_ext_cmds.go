package review

import (
	"context"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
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
						m.gitExt.prPinnedNum = 0
						m.gitExt.prShowDiff = false
						if m.lastWidth < 72 {
							m.gitExt.prFocusDetail = true
						}
						return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[idx].Number}), true
					}
					return nil, true
				}
			}
			if m.gitExt.prShowDiff {
				if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prFilesList != nil {
					if handled, idx := m.gitExt.prFilesList.HandleMouse(ev, m.hits); handled {
						if primaryPressed {
							m.gitExt.prDiffFocusFiles = true
							m.selectPRDiffFile(idx)
						}
						return nil, true
					}
				}
				if m.diffView.HandleMouse(ev, m.hits) {
					m.gitExt.prDiffFocusFiles = false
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
				case m.btnID("pr_back"):
					m.gitExt.prShowDiff = false
					m.gitExt.prFocusDetail = false
					return nil, true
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
					return m.handleGitPRsKey("C", ctx), true
				case m.btnID("pr_merge"):
					return m.handleGitPRsKey("M", ctx), true
				case m.btnID("pr_toggle"):
					return m.handleGitPRsKey("x", ctx), true
				case m.btnID("pr_copy"):
					return m.handleGitPRsKey("y", ctx), true
				case m.btnID("pr_open"):
					return m.handleGitPRsKey("o", ctx), true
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
						m.gitExt.issuePinnedNum = 0
						if m.lastWidth < 72 {
							m.gitExt.issueFocusDetail = true
						}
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
				case m.btnID("issue_back"):
					m.gitExt.issueFocusDetail = false
					return nil, true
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
				case m.btnID("issue_open"):
					return m.handleGitIssuesKey("o", ctx), true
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
	return m.gitSyncCmdCtx(wsID, req, pane.Context{})
}

func (m *Model) gitSyncCmdCtx(wsID int, req appport.GitSyncRequest, ctx pane.Context) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	if req.Op == "push" {
		if m.snapshot.Reloading {
			m.setBanner(kit.ToneWarning, "Cannot push while review baselines are reloading", false, ctx)
			return nil
		}
		if m.gitPushing {
			m.setBanner(kit.ToneWarning, "Git push already in progress", false, ctx)
			return nil
		}
		m.gitPushing = true
	} else {
		if m.gitMutating {
			m.setBanner(kit.ToneWarning, "Another git operation is already in progress", false, ctx)
			return nil
		}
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
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListStashes(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitStashesLoadedMsg{generation: generation, paneUID: paneUID, seq: seq, res: res, err: err}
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
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitCommitFiles(ctx, appport.GitCommitFilesRequest{WorkspaceID: wsID, Hash: hash})
		return gitCommitFilesLoadedMsg{generation: generation, paneUID: paneUID, seq: seq, res: res, err: err}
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
	m.gitExt.prViewSeq++
	m.gitExt.prDiffSeq++
	m.gitExt.prsLoading = true
	seq := m.gitExt.prsSeq
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	st := fallbackStr(m.gitExt.prState, "open")
	limit := m.gitExt.prLimit
	if limit <= 0 {
		limit = defaultGitExtLimit
	}
	q := m.gitExt.prSearchQuery
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListPRs(ctx, appport.GitPRListRequest{WorkspaceID: wsID, State: st, Limit: limit, Search: q})
		return gitPRsLoadedMsg{generation: generation, paneUID: paneUID, seq: seq, res: res, err: err}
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
	var seq uint64
	if req.Op == "view" {
		m.gitExt.prViewSeq++
		seq = m.gitExt.prViewSeq
		if d := m.gitExt.prDetail; d != nil && d.Number != req.Number {
			m.gitExt.prDetail = nil
			m.gitExt.prShowDiff = false
		}
		m.gitExt.prDiffSeq++
	} else if req.Op == "diff" {
		m.gitExt.prDiffSeq++
		seq = m.gitExt.prDiffSeq
	}
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitPRAction(ctx, req)
		return gitPRActionDoneMsg{generation: generation, seq: seq, paneUID: paneUID, op: req.Op, reqNum: req.Number, res: res, err: err}
	}
}

func (m *Model) gitListIssuesCmd(wsID int) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	m.gitExt.issuesSeq++
	m.gitExt.issueViewSeq++
	m.gitExt.issuesLoading = true
	seq := m.gitExt.issuesSeq
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	st := fallbackStr(m.gitExt.issueState, "open")
	limit := m.gitExt.issueLimit
	if limit <= 0 {
		limit = defaultGitExtLimit
	}
	q := m.gitExt.issueSearchQuery
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListIssues(ctx, appport.GitIssueListRequest{WorkspaceID: wsID, State: st, Limit: limit, Search: q})
		return gitIssuesLoadedMsg{generation: generation, paneUID: paneUID, seq: seq, res: res, err: err}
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
	var seq uint64
	if req.Op == "view" {
		m.gitExt.issueViewSeq++
		seq = m.gitExt.issueViewSeq
		if d := m.gitExt.issueDetail; d != nil && d.Number != req.Number {
			m.gitExt.issueDetail = nil
		}
	}
	generation := m.gitWorkspaceGen
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitIssueAction(ctx, req)
		return gitIssueActionDoneMsg{generation: generation, seq: seq, paneUID: paneUID, op: req.Op, reqNum: req.Number, res: res, err: err}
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
