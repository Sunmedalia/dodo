package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleGitChangesExtKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if m.gitAdv() == nil {
		return nil, false
	}
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "f":
		return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "fetch"}, ctx), true
	case "F", "shift+f":
		return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "pull"}, ctx), true
	case "P", "shift+p":
		m.openPushConfirmCtx(ctx)
		return nil, true
	case "z":
		m.openStashPushModal()
		return nil, true
	case "M", "shift+m":
		fm := kit.NewFormModal(m.paneUID+":merge", "Merge Branch")
		fm.Open("Merge Branch into "+m.gitStatus.Branch, "Merge", []kit.FormField{
			{ID: "ref", Label: "Branch or Ref", Kind: kit.FieldText, Required: true, Placeholder: "e.g. main, origin/main"},
		}, nil)
		m.gitExt.form = fm
		m.gitExt.modal = extModalMerge
		return nil, true
	case "A", "shift+a":
		if m.gitStatus.MergeInProgress {
			m.openAbortMergeConfirm()
			return nil, true
		}
	case "S", "shift+s":
		if m.focus == focusDiff {
			if f, ok := m.selectedGitFile(); ok {
				hunkIdx := m.diffView.CurrentHunk()
				if hunkIdx < 0 {
					if f.Untracked {
						hunkIdx = 0
					} else {
						return nil, true
					}
				}
				return m.gitStageHunkCmd(wsID, appport.GitStageHunkRequest{
					WorkspaceID: wsID,
					Path:        f.Path,
					Staged:      m.effectiveChangesStaged(f),
					HunkIndex:   hunkIdx,
				}), true
			}
		}
	case "t":
		m.historySub = histSubStashes
		return m.switchWorkbenchTab(tabGitHistory, ctx), true
	}
	return nil, false
}

func (m *Model) openPRSearch() {
	m.gitExt.prSearchEditing = true
	m.gitExt.prSearchInput.SetValue(m.gitExt.prSearchQuery)
}

func (m *Model) handlePRSearchKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "escape":
		m.gitExt.prSearchEditing = false
		m.gitExt.prSearchInput.Clear()
		m.gitExt.prSearchQuery = ""
		m.gitExt.prSel = 0
		m.gitExt.prPinnedNum = 0
		return m.gitListPRsCmd(wsID)
	case "enter":
		m.gitExt.prSearchEditing = false
		m.gitExt.prSearchQuery = strings.TrimSpace(m.gitExt.prSearchInput.Value())
		m.gitExt.prSel = 0
		m.gitExt.prPinnedNum = 0
		return m.gitListPRsCmd(wsID)
	default:
		handleSingleLineEditKey(&m.gitExt.prSearchInput, ev, name)
		return nil
	}
}

func (m *Model) openIssueSearch() {
	m.gitExt.issueSearchEditing = true
	m.gitExt.issueSearchInput.SetValue(m.gitExt.issueSearchQuery)
}

func (m *Model) handleIssueSearchKey(ev *tcell.EventKey, name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "escape":
		m.gitExt.issueSearchEditing = false
		m.gitExt.issueSearchInput.Clear()
		m.gitExt.issueSearchQuery = ""
		m.gitExt.issueSel = 0
		m.gitExt.issuePinnedNum = 0
		return m.gitListIssuesCmd(wsID)
	case "enter":
		m.gitExt.issueSearchEditing = false
		m.gitExt.issueSearchQuery = strings.TrimSpace(m.gitExt.issueSearchInput.Value())
		m.gitExt.issueSel = 0
		m.gitExt.issuePinnedNum = 0
		return m.gitListIssuesCmd(wsID)
	default:
		handleSingleLineEditKey(&m.gitExt.issueSearchInput, ev, name)
		return nil
	}
}

func (m *Model) stepPRDiffFile(delta int) {
	if len(m.gitExt.prDiffFiles) == 0 {
		return
	}
	next := m.gitExt.prDiffFileSel + delta
	if next < 0 {
		next = len(m.gitExt.prDiffFiles) - 1
	} else if next >= len(m.gitExt.prDiffFiles) {
		next = 0
	}
	m.selectPRDiffFile(next)
}

func (m *Model) selectPRDiffFile(idx int) {
	if idx < 0 || idx >= len(m.gitExt.prDiffFiles) {
		return
	}
	m.gitExt.prDiffFileSel = idx
	if m.gitExt.prFilesList != nil {
		m.gitExt.prFilesList.Select(idx)
	}
	pf := m.gitExt.prDiffFiles[idx]
	m.diffView.SetUnifiedDiff(pf.Path, pf.Patch)
}

// --- PRs & Issues Keys ---

func (m *Model) handleGitPRsKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "escape":
		if m.gitExt.prSearchQuery != "" {
			m.gitExt.prSearchQuery = ""
			m.gitExt.prSearchInput.Clear()
			m.gitExt.prSel = 0
			m.gitExt.prPinnedNum = 0
			return m.gitListPRsCmd(wsID)
		}
		if m.gitExt.prShowDiff {
			m.gitExt.prShowDiff = false
			return nil
		}
		if m.gitExt.prFocusDetail {
			m.gitExt.prFocusDetail = false
			return nil
		}
		if m.bannerText != "" {
			m.clearBanner()
		}
		return nil
	case "tab":
		if m.gitExt.prShowDiff && len(m.gitExt.prDiffFiles) > 1 {
			m.gitExt.prDiffFocusFiles = !m.gitExt.prDiffFocusFiles
			return nil
		}
		m.gitExt.prFocusDetail = !m.gitExt.prFocusDetail
		return nil
	case "l", "right":
		if m.gitExt.prShowDiff {
			if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prDiffFocusFiles {
				m.gitExt.prDiffFocusFiles = false
			} else {
				m.diffView.ScrollHorizontal(4)
			}
			return nil
		}
		m.gitExt.prFocusDetail = true
		return nil
	case "h", "left":
		if m.gitExt.prShowDiff {
			if !m.gitExt.prDiffFocusFiles && m.diffView.ScrollX > 0 {
				m.diffView.ScrollHorizontal(-4)
			} else if len(m.gitExt.prDiffFiles) > 1 && !m.gitExt.prDiffFocusFiles {
				m.gitExt.prDiffFocusFiles = true
			} else {
				m.gitExt.prFocusDetail = false
			}
			return nil
		}
		m.gitExt.prFocusDetail = false
		return nil
	case "H", "shift+h", "shift+left":
		if m.gitExt.prShowDiff {
			m.diffView.ScrollHorizontal(-12)
		}
		return nil
	case "L", "shift+l", "shift+right":
		if m.gitExt.prShowDiff {
			m.diffView.ScrollHorizontal(12)
		}
		return nil
	case "0":
		if m.gitExt.prShowDiff && !m.diffView.WrapLines {
			m.diffView.ScrollX = 0
		}
		return nil
	case "backspace":
		if m.gitExt.prShowDiff {
			m.gitExt.prShowDiff = false
		} else {
			m.gitExt.prFocusDetail = false
		}
		return nil
	case "enter":
		if m.gitExt.prShowDiff {
			if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prDiffFocusFiles {
				m.gitExt.prDiffFocusFiles = false
			}
			return nil
		}
		if !m.gitExt.prFocusDetail {
			m.gitExt.prFocusDetail = true
		}
		return nil
	case "j", "down":
		if m.gitExt.prShowDiff {
			if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prDiffFocusFiles {
				m.selectPRDiffFile(min(len(m.gitExt.prDiffFiles)-1, m.gitExt.prDiffFileSel+1))
			} else {
				m.diffView.ScrollBy(1)
			}
			return nil
		}
		if m.gitExt.prFocusDetail {
			if m.gitExt.prMD != nil {
				m.gitExt.prMD.ScrollBy(1)
			}
			return nil
		}
		if m.gitExt.prSel < len(m.gitExt.prs)-1 {
			m.gitExt.prSel++
			m.gitExt.prUserPicked = true
			m.gitExt.prPinnedNum = 0
			if m.gitExt.prList != nil {
				m.gitExt.prList.Select(m.gitExt.prSel)
			}
			m.gitExt.prShowDiff = false
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[m.gitExt.prSel].Number})
		}
	case "k", "up":
		if m.gitExt.prShowDiff {
			if len(m.gitExt.prDiffFiles) > 1 && m.gitExt.prDiffFocusFiles {
				m.selectPRDiffFile(max(0, m.gitExt.prDiffFileSel-1))
			} else {
				m.diffView.ScrollBy(-1)
			}
			return nil
		}
		if m.gitExt.prFocusDetail {
			if m.gitExt.prMD != nil {
				m.gitExt.prMD.ScrollBy(-1)
			}
			return nil
		}
		if m.gitExt.prSel > 0 {
			m.gitExt.prSel--
			m.gitExt.prUserPicked = true
			m.gitExt.prPinnedNum = 0
			if m.gitExt.prList != nil {
				m.gitExt.prList.Select(m.gitExt.prSel)
			}
			m.gitExt.prShowDiff = false
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[m.gitExt.prSel].Number})
		}
	case "home", "g":
		if m.gitExt.prShowDiff {
			m.diffView.Top()
		} else if m.gitExt.prFocusDetail {
			if m.gitExt.prMD != nil {
				m.gitExt.prMD.Top()
			}
		} else if len(m.gitExt.prs) > 0 && m.gitExt.prSel != 0 {
			m.gitExt.prSel = 0
			m.gitExt.prUserPicked = true
			m.gitExt.prPinnedNum = 0
			if m.gitExt.prList != nil {
				m.gitExt.prList.Select(0)
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[0].Number})
		}
	case "end", "G", "shift+g":
		if m.gitExt.prShowDiff {
			m.diffView.Bottom()
		} else if m.gitExt.prFocusDetail {
			if m.gitExt.prMD != nil {
				m.gitExt.prMD.Bottom()
			}
		} else if len(m.gitExt.prs) > 0 && m.gitExt.prSel != len(m.gitExt.prs)-1 {
			m.gitExt.prSel = len(m.gitExt.prs) - 1
			m.gitExt.prUserPicked = true
			m.gitExt.prPinnedNum = 0
			if m.gitExt.prList != nil {
				m.gitExt.prList.Select(m.gitExt.prSel)
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[m.gitExt.prSel].Number})
		}
	case "/":
		m.openPRSearch()
	case "#":
		fm := kit.NewFormModal(m.paneUID+":jump_pr", "Load Pull Request #")
		fm.Open("Load Pull Request by Number", "Load PR", []kit.FormField{
			{ID: "number", Label: "PR Number", Kind: kit.FieldText, Required: true, Placeholder: "e.g. 42"},
		}, nil)
		m.gitExt.form = fm
		m.gitExt.modal = extModalJumpPR
	case "m":
		m.gitExt.prLimit += defaultGitExtLimit
		return m.gitListPRsCmd(wsID)
	case "F", "shift+f":
		switch m.gitExt.prState {
		case "", "open":
			m.gitExt.prState = "closed"
		case "closed":
			m.gitExt.prState = "merged"
		case "merged":
			m.gitExt.prState = "all"
		default:
			m.gitExt.prState = "open"
		}
		m.gitExt.prShowDiff = false
		m.gitExt.prSel = 0
		m.gitExt.prLimit = defaultGitExtLimit
		m.gitExt.prPinnedNum = 0
		m.gitExt.prUserPicked = false
		m.gitExt.prFocusDetail = false
		return m.gitListPRsCmd(wsID)
	case "d":
		if num := m.selectedPRNumber(); num > 0 {
			if m.gitExt.prShowDiff {
				m.gitExt.prShowDiff = false
				return nil
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "diff", Number: num})
		}
	case "v":
		if m.gitExt.prShowDiff {
			m.toggleDiffMode(ctx)
		}
	case "w":
		if m.gitExt.prShowDiff {
			m.diffView.ToggleWrap()
		}
	case "]":
		if m.gitExt.prShowDiff {
			m.stepPRDiffFile(1)
		}
	case "[":
		if m.gitExt.prShowDiff {
			m.stepPRDiffFile(-1)
		}
	case "n":
		if m.gitExt.prShowDiff && len(m.gitExt.prDiffFiles) > 1 {
			m.stepPRDiffFile(1)
		} else {
			m.openCreatePRModal()
		}
	case "N", "shift+n":
		if m.gitExt.prShowDiff && len(m.gitExt.prDiffFiles) > 1 {
			m.stepPRDiffFile(-1)
		}
	case "r":
		if num := m.selectedPRNumber(); num > 0 {
			m.openReviewPRModalCtx(num, ctx)
		}
	case "M", "shift+m":
		if num := m.selectedPRNumber(); num > 0 {
			m.openMergePRModalCtx(num, ctx)
		}
	case "C", "shift+c":
		m.openCheckoutPRConfirm(m.selectedPRNumber())
	case "c":
		m.gitExt.prUserPicked = false
		m.gitExt.prPinnedNum = 0
		m.gitExt.prShowDiff = false
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: 0})
	case "x":
		if pr, ok := m.selectedPRSummary(); ok {
			m.openTogglePRStateConfirm(pr, ctx)
		}
	case "o":
		if num := m.selectedPRNumber(); num > 0 {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "open", Number: num})
		}
	case "A", "shift+a":
		if d := m.gitExt.prDetail; d != nil && ctx.SendToAgent != nil {
			txt := fmt.Sprintf("PR #%d: %s (%s -> %s)\n%s", d.Number, d.Title, d.HeadRef, d.BaseRef, d.URL)
			if b := strings.TrimSpace(d.Body); b != "" {
				txt += "\n\n" + b
			}
			ctx.SendToAgent(txt)
			m.setBanner(kit.ToneInfo, fmt.Sprintf("Sent PR #%d to Agent", d.Number), false, ctx)
		}
	case "y":
		if m.gitExt.prDetail != nil && ctx.CopyText != nil {
			u := m.gitExt.prDetail.URL
			if u == "" {
				u = fmt.Sprintf("PR #%d: %s", m.gitExt.prDetail.Number, m.gitExt.prDetail.Title)
			}
			ctx.CopyText(u)
			m.setBanner(kit.ToneSuccess, "Copied PR URL", false, ctx)
		}
	case "ctrl+r":
		return m.gitListPRsCmd(wsID)
	case "pagedown", "ctrl+d":
		if m.gitExt.prShowDiff {
			m.diffView.ScrollBy(max(1, m.lastHeight/2))
		} else if m.gitExt.prMD != nil {
			m.gitExt.prMD.ScrollBy(max(1, m.lastHeight/2))
		}
	case "pageup", "ctrl+u":
		if m.gitExt.prShowDiff {
			m.diffView.ScrollBy(-max(1, m.lastHeight/2))
		} else if m.gitExt.prMD != nil {
			m.gitExt.prMD.ScrollBy(-max(1, m.lastHeight/2))
		}
	}
	return nil
}

func (m *Model) handleGitIssuesKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "escape":
		if m.gitExt.issueSearchQuery != "" {
			m.gitExt.issueSearchQuery = ""
			m.gitExt.issueSearchInput.Clear()
			m.gitExt.issueSel = 0
			m.gitExt.issuePinnedNum = 0
			return m.gitListIssuesCmd(wsID)
		}
		if m.gitExt.issueFocusDetail {
			m.gitExt.issueFocusDetail = false
			return nil
		}
		if m.bannerText != "" {
			m.clearBanner()
		}
		return nil
	case "tab":
		m.gitExt.issueFocusDetail = !m.gitExt.issueFocusDetail
		return nil
	case "l", "right", "enter":
		m.gitExt.issueFocusDetail = true
		return nil
	case "h", "left", "backspace":
		m.gitExt.issueFocusDetail = false
		return nil
	case "j", "down":
		if m.gitExt.issueFocusDetail {
			if m.gitExt.issueMD != nil {
				m.gitExt.issueMD.ScrollBy(1)
			}
			return nil
		}
		if m.gitExt.issueSel < len(m.gitExt.issues)-1 {
			m.gitExt.issueSel++
			m.gitExt.issuePinnedNum = 0
			if m.gitExt.issueList != nil {
				m.gitExt.issueList.Select(m.gitExt.issueSel)
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[m.gitExt.issueSel].Number})
		}
	case "k", "up":
		if m.gitExt.issueFocusDetail {
			if m.gitExt.issueMD != nil {
				m.gitExt.issueMD.ScrollBy(-1)
			}
			return nil
		}
		if m.gitExt.issueSel > 0 {
			m.gitExt.issueSel--
			m.gitExt.issuePinnedNum = 0
			if m.gitExt.issueList != nil {
				m.gitExt.issueList.Select(m.gitExt.issueSel)
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[m.gitExt.issueSel].Number})
		}
	case "home", "g":
		if m.gitExt.issueFocusDetail {
			if m.gitExt.issueMD != nil {
				m.gitExt.issueMD.Top()
			}
		} else if len(m.gitExt.issues) > 0 && m.gitExt.issueSel != 0 {
			m.gitExt.issueSel = 0
			m.gitExt.issuePinnedNum = 0
			if m.gitExt.issueList != nil {
				m.gitExt.issueList.Select(0)
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[0].Number})
		}
	case "end", "G", "shift+g":
		if m.gitExt.issueFocusDetail {
			if m.gitExt.issueMD != nil {
				m.gitExt.issueMD.Bottom()
			}
		} else if len(m.gitExt.issues) > 0 && m.gitExt.issueSel != len(m.gitExt.issues)-1 {
			m.gitExt.issueSel = len(m.gitExt.issues) - 1
			m.gitExt.issuePinnedNum = 0
			if m.gitExt.issueList != nil {
				m.gitExt.issueList.Select(m.gitExt.issueSel)
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[m.gitExt.issueSel].Number})
		}
	case "/":
		m.openIssueSearch()
	case "#":
		fm := kit.NewFormModal(m.paneUID+":jump_issue", "Load Issue #")
		fm.Open("Load Issue by Number", "Load Issue", []kit.FormField{
			{ID: "number", Label: "Issue Number", Kind: kit.FieldText, Required: true, Placeholder: "e.g. 99"},
		}, nil)
		m.gitExt.form = fm
		m.gitExt.modal = extModalJumpIssue
	case "m":
		m.gitExt.issueLimit += defaultGitExtLimit
		return m.gitListIssuesCmd(wsID)
	case "F", "shift+f":
		switch m.gitExt.issueState {
		case "", "open":
			m.gitExt.issueState = "closed"
		case "closed":
			m.gitExt.issueState = "all"
		default:
			m.gitExt.issueState = "open"
		}
		m.gitExt.issueSel = 0
		m.gitExt.issueLimit = defaultGitExtLimit
		m.gitExt.issuePinnedNum = 0
		m.gitExt.issueFocusDetail = false
		return m.gitListIssuesCmd(wsID)
	case "n":
		m.openCreateIssueModal()
	case "r":
		if num := m.selectedIssueNumber(); num > 0 {
			fm := kit.NewFormModal(m.paneUID+":comment_issue", fmt.Sprintf("Comment on Issue #%d", num))
			fm.MultilineNewlineOnEnter = true
			fm.Open(fmt.Sprintf("Comment on Issue #%d", num), "Post", []kit.FormField{
				{ID: "body", Label: "Comment", Kind: kit.FieldMultiline, Required: true},
			}, num)
			m.gitExt.form = fm
			m.gitExt.modal = extModalCommentIssue
		}
	case "x":
		if is, ok := m.selectedIssueSummary(); ok {
			m.openToggleIssueStateConfirm(is)
		}
	case "y":
		if m.gitExt.issueDetail != nil && ctx.CopyText != nil && m.gitExt.issueDetail.URL != "" {
			ctx.CopyText(m.gitExt.issueDetail.URL)
			m.setBanner(kit.ToneSuccess, "Copied Issue URL", false, ctx)
		}
	case "A", "shift+a":
		if d := m.gitExt.issueDetail; d != nil && ctx.SendToAgent != nil {
			txt := fmt.Sprintf("Issue #%d: %s [%s]\n%s", d.Number, d.Title, d.State, d.URL)
			if b := strings.TrimSpace(d.Body); b != "" {
				txt += "\n\n" + b
			}
			ctx.SendToAgent(txt)
			m.setBanner(kit.ToneInfo, fmt.Sprintf("Sent Issue #%d to Agent", d.Number), false, ctx)
		}
	case "o":
		if num := m.selectedIssueNumber(); num > 0 {
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "open", Number: num})
		}
	case "ctrl+r":
		return m.gitListIssuesCmd(wsID)
	case "pagedown", "ctrl+d":
		if m.gitExt.issueMD != nil {
			m.gitExt.issueMD.ScrollBy(max(1, m.lastHeight/2))
		}
	case "pageup", "ctrl+u":
		if m.gitExt.issueMD != nil {
			m.gitExt.issueMD.ScrollBy(-max(1, m.lastHeight/2))
		}
	}
	return nil
}
