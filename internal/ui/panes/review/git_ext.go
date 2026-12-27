package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type gitExtModalKind uint8

const (
	extModalNone gitExtModalKind = iota
	extModalStashPush
	extModalMerge
	extModalCreatePR
	extModalCommentPR
	extModalMergePR
	extModalJumpPR
	extModalCreateIssue
	extModalCommentIssue
	extModalJumpIssue
)

type gitExtState struct {
	stashes          []appport.GitStashEntry
	stashesSeq       uint64
	commitHash       string
	commitFiles      []appport.GitCommitFileInfo
	commitFileSel    int
	commitSeq        uint64
	commitDiffBinary bool

	prs              []appport.GitPRSummary
	prsSeq           uint64
	prsLoading       bool
	prsLoaded        bool
	prSel            int
	prPinnedNum      int
	prFocusDetail    bool
	prDiffFocusFiles bool
	prState          string // "open" | "closed" | "merged" | "all"
	prLimit          int
	prSearchQuery    string
	prSearchInput    singleLineInput
	prSearchEditing  bool
	prDetail         *appport.GitPRDetail
	prDiff           string
	prDiffFiles      []prFilePatch
	prDiffFileSel    int
	prShowDiff       bool
	prUserPicked     bool
	prList           *kit.VirtualList
	prFilesList      *kit.VirtualList
	prMD             *kit.MarkdownView
	prListRect       layout.Rect
	prDetailRect     layout.Rect

	issues             []appport.GitIssueSummary
	issuesSeq          uint64
	issuesLoading      bool
	issuesLoaded       bool
	issueSel           int
	issuePinnedNum     int
	issueFocusDetail   bool
	issueState         string // "open" | "closed" | "all"
	issueLimit         int
	issueSearchQuery   string
	issueSearchInput   singleLineInput
	issueSearchEditing bool
	issueDetail        *appport.GitIssueDetail
	issueList          *kit.VirtualList
	issueMD            *kit.MarkdownView
	issueListRect      layout.Rect
	issueDetailRect    layout.Rect

	modal   gitExtModalKind
	form    *kit.FormModal
	confirm *kit.ConfirmModal
}

type gitStashesLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GitStashListResult
	err     error
}

type gitCommitFilesLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GitCommitFilesResult
	err     error
}

type gitPRsLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GitPRListResult
	err     error
}

type gitPRActionDoneMsg struct {
	paneUID string
	op      string
	reqNum  int
	res     appport.GitPRActionResult
	err     error
}

type gitIssuesLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GitIssueListResult
	err     error
}

type gitIssueActionDoneMsg struct {
	paneUID string
	op      string
	reqNum  int
	res     appport.GitIssueActionResult
	err     error
}

func (m *Model) gitAdv() appport.GitAdvancedPort {
	if m == nil || m.gitPort == nil {
		return nil
	}
	adv, _ := m.gitPort.(appport.GitAdvancedPort)
	return adv
}

func (m *Model) hasGitExtModal() bool {
	return m.gitExt.modal != extModalNone
}

func (m *Model) handleGitExtMsg(msg runtime.Msg, ctx pane.Context) (runtime.Cmd, bool) {
	wsID := m.effectiveWorkspaceID(ctx)
	switch ev := msg.(type) {
	case gitStashesLoadedMsg:
		if ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.stashesSeq) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Stash list failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.stashes = ev.res.Entries
		m.clampHistorySelections()
		return nil, true

	case gitCommitFilesLoadedMsg:
		if ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.commitSeq) {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Commit files failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.commitHash = ev.res.Hash
		m.gitExt.commitFiles = ev.res.Files
		m.gitExt.commitFileSel = 0
		m.gitExt.commitDiffBinary = false
		if m.gitCommitFilesList != nil {
			m.gitCommitFilesList.SetCount(len(ev.res.Files))
			m.gitCommitFilesList.Select(0)
		}
		if len(ev.res.Files) > 0 && m.activeTab == tabGitHistory && m.historySub == histSubCommits {
			return m.gitCommitFileDiffCmd(wsID, ev.res.Hash, ev.res.Files[0]), true
		}
		if m.activeTab == tabGitHistory && m.historySub == histSubCommits {
			m.diffView.SetUnifiedDiff("", "")
		}
		return nil, true

	case gitPRsLoadedMsg:
		if ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.prsSeq) {
			return nil, true
		}
		m.gitExt.prsLoading = false
		m.gitExt.prsLoaded = true
		if ev.err != nil {
			m.setBanner(kit.ToneError, "PRs load failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.prs = ev.res.PRs
		if m.gitExt.prList != nil {
			m.gitExt.prList.SetCount(len(ev.res.PRs))
		}
		if pinned := m.gitExt.prPinnedNum; pinned > 0 {
			for i, pr := range ev.res.PRs {
				if pr.Number == pinned {
					m.gitExt.prSel = i
					if m.gitExt.prList != nil {
						m.gitExt.prList.Select(i)
					}
					return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: pinned}), true
				}
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: pinned}), true
		}
		if len(ev.res.PRs) == 0 {
			m.gitExt.prSel = 0
			m.gitExt.prDetail = nil
			if m.gitStatus.Branch != "" && !m.gitExt.prUserPicked {
				return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: 0}), true
			}
			return nil, true
		}
		if !m.gitExt.prUserPicked && m.gitStatus.Branch != "" {
			for i, pr := range ev.res.PRs {
				if pr.HeadRef == m.gitStatus.Branch {
					m.gitExt.prSel = i
					break
				}
			}
		}
		if m.gitExt.prSel >= len(m.gitExt.prs) {
			m.gitExt.prSel = max(0, len(m.gitExt.prs)-1)
		}
		if m.gitExt.prList != nil {
			m.gitExt.prList.Select(m.gitExt.prSel)
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[m.gitExt.prSel].Number}), true

	case gitPRActionDoneMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		m.gitMutating = false
		op := ev.op
		if op == "" {
			op = ev.res.Op
		}
		if ev.err != nil {
			if op != "view" || ev.reqNum > 0 {
				m.setBanner(kit.ToneError, "PR action failed: "+ev.err.Error(), false, ctx)
			}
			if op == "checkout" || op == "merge" {
				return runtime.Batch(m.gitStatusCmd(wsID), m.gitBranchesCmd(wsID), m.refreshCmd(wsID)), true
			}
			return nil, true
		}
		if ev.res.PR != nil {
			pinned := m.gitExt.prPinnedNum
			acceptDetail := pinned > 0 || ev.reqNum == 0 || len(m.gitExt.prs) == 0
			if !acceptDetail && m.gitExt.prSel >= 0 && m.gitExt.prSel < len(m.gitExt.prs) && m.gitExt.prs[m.gitExt.prSel].Number == ev.reqNum {
				acceptDetail = true
			}
			if acceptDetail {
				m.gitExt.prDetail = ev.res.PR
				if pinned > 0 || ev.reqNum == 0 {
					foundIdx := -1
					for i, pr := range m.gitExt.prs {
						if pr.Number == ev.res.PR.Number {
							foundIdx = i
							break
						}
					}
					if foundIdx >= 0 {
						m.gitExt.prSel = foundIdx
						if m.gitExt.prList != nil {
							m.gitExt.prList.Select(foundIdx)
						}
					} else {
						m.gitExt.prPinnedNum = ev.res.PR.Number
					}
				}
				if m.gitExt.prMD != nil {
					m.gitExt.prMD.SetContent(fmt.Sprintf("pr:%d:%d", ev.res.PR.Number, len(ev.res.PR.CommentList)+len(ev.res.PR.Reviews)+len(ev.res.PR.Checks)), buildPRMarkdown(ev.res.PR))
					m.gitExt.prMD.ScrollOffset = 0
				}
			}
		}
		if op == "diff" && m.activeTab == tabGitPRs {
			m.gitExt.prDiff = ev.res.Diff
			m.gitExt.prShowDiff = true
			num := m.selectedPRNumber()
			var files []appport.GitPRFile
			if m.gitExt.prDetail != nil {
				files = m.gitExt.prDetail.Files
			}
			m.gitExt.prDiffFiles = parsePRDiffFiles(ev.res.Diff, files, fmt.Sprintf("PR #%d", num))
			m.gitExt.prDiffFileSel = 0
			m.gitExt.prDiffFocusFiles = len(m.gitExt.prDiffFiles) > 1
			if m.gitExt.prFilesList != nil {
				m.gitExt.prFilesList.SetCount(len(m.gitExt.prDiffFiles))
				m.gitExt.prFilesList.Select(0)
			}
			if len(m.gitExt.prDiffFiles) > 0 {
				pf := m.gitExt.prDiffFiles[0]
				m.diffView.SetUnifiedDiff(pf.Path, pf.Patch)
			} else {
				m.diffView.SetUnifiedDiff("", "")
			}
		}
		if ev.res.Message != "" {
			m.setBanner(kit.ToneSuccess, ev.res.Message, false, ctx)
		}
		if op != "view" && op != "diff" && op != "open" {
			return runtime.Batch(m.gitListPRsCmd(wsID), m.gitStatusCmd(wsID), m.gitBranchesCmd(wsID)), true
		}
		return nil, true

	case gitIssuesLoadedMsg:
		if ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.issuesSeq) {
			return nil, true
		}
		m.gitExt.issuesLoading = false
		m.gitExt.issuesLoaded = true
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Issues load failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.issues = ev.res.Issues
		if m.gitExt.issueList != nil {
			m.gitExt.issueList.SetCount(len(ev.res.Issues))
		}
		if pinned := m.gitExt.issuePinnedNum; pinned > 0 {
			for i, is := range ev.res.Issues {
				if is.Number == pinned {
					m.gitExt.issueSel = i
					if m.gitExt.issueList != nil {
						m.gitExt.issueList.Select(i)
					}
					return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: pinned}), true
				}
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: pinned}), true
		}
		if m.gitExt.issueSel >= len(m.gitExt.issues) {
			m.gitExt.issueSel = max(0, len(m.gitExt.issues)-1)
		}
		if m.gitExt.issueList != nil && len(ev.res.Issues) > 0 {
			m.gitExt.issueList.Select(m.gitExt.issueSel)
		}
		if len(m.gitExt.issues) > 0 {
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.issues[m.gitExt.issueSel].Number}), true
		}
		m.gitExt.issueDetail = nil
		return nil, true

	case gitIssueActionDoneMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		m.gitMutating = false
		op := ev.op
		if op == "" {
			op = ev.res.Op
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Issue action failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if ev.res.Issue != nil {
			pinned := m.gitExt.issuePinnedNum
			acceptDetail := pinned > 0 || ev.reqNum == 0 || len(m.gitExt.issues) == 0
			if !acceptDetail && m.gitExt.issueSel >= 0 && m.gitExt.issueSel < len(m.gitExt.issues) && m.gitExt.issues[m.gitExt.issueSel].Number == ev.reqNum {
				acceptDetail = true
			}
			if acceptDetail {
				m.gitExt.issueDetail = ev.res.Issue
				if pinned > 0 || ev.reqNum == 0 {
					foundIdx := -1
					for i, is := range m.gitExt.issues {
						if is.Number == ev.res.Issue.Number {
							foundIdx = i
							break
						}
					}
					if foundIdx >= 0 {
						m.gitExt.issueSel = foundIdx
						if m.gitExt.issueList != nil {
							m.gitExt.issueList.Select(foundIdx)
						}
					} else {
						m.gitExt.issuePinnedNum = ev.res.Issue.Number
					}
				}
				if m.gitExt.issueMD != nil {
					m.gitExt.issueMD.SetContent(fmt.Sprintf("issue:%d:%d", ev.res.Issue.Number, len(ev.res.Issue.CommentList)), buildIssueMarkdown(ev.res.Issue))
					m.gitExt.issueMD.ScrollOffset = 0
				}
			}
		}
		if ev.res.Message != "" {
			m.setBanner(kit.ToneSuccess, ev.res.Message, false, ctx)
		}
		if op != "view" && op != "open" {
			return m.gitListIssuesCmd(wsID), true
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) selectedPRSummary() (appport.GitPRSummary, bool) {
	if m.gitExt.prPinnedNum > 0 {
		if m.gitExt.prDetail != nil && m.gitExt.prDetail.Number == m.gitExt.prPinnedNum {
			return m.gitExt.prDetail.GitPRSummary, true
		}
		for _, pr := range m.gitExt.prs {
			if pr.Number == m.gitExt.prPinnedNum {
				return pr, true
			}
		}
		return appport.GitPRSummary{Number: m.gitExt.prPinnedNum}, true
	}
	if m.gitExt.prSel >= 0 && m.gitExt.prSel < len(m.gitExt.prs) {
		cur := m.gitExt.prs[m.gitExt.prSel]
		if m.gitExt.prDetail != nil && m.gitExt.prDetail.Number == cur.Number {
			return m.gitExt.prDetail.GitPRSummary, true
		}
		return cur, true
	}
	if m.gitExt.prDetail != nil && m.gitExt.prDetail.Number > 0 {
		return m.gitExt.prDetail.GitPRSummary, true
	}
	return appport.GitPRSummary{}, false
}

func (m *Model) selectedPRNumber() int {
	if pr, ok := m.selectedPRSummary(); ok {
		return pr.Number
	}
	return 0
}

func (m *Model) selectedIssueSummary() (appport.GitIssueSummary, bool) {
	if m.gitExt.issuePinnedNum > 0 {
		if m.gitExt.issueDetail != nil && m.gitExt.issueDetail.Number == m.gitExt.issuePinnedNum {
			return m.gitExt.issueDetail.GitIssueSummary, true
		}
		for _, is := range m.gitExt.issues {
			if is.Number == m.gitExt.issuePinnedNum {
				return is, true
			}
		}
		return appport.GitIssueSummary{Number: m.gitExt.issuePinnedNum}, true
	}
	if m.gitExt.issueSel >= 0 && m.gitExt.issueSel < len(m.gitExt.issues) {
		cur := m.gitExt.issues[m.gitExt.issueSel]
		if m.gitExt.issueDetail != nil && m.gitExt.issueDetail.Number == cur.Number {
			return m.gitExt.issueDetail.GitIssueSummary, true
		}
		return cur, true
	}
	if m.gitExt.issueDetail != nil && m.gitExt.issueDetail.Number > 0 {
		return m.gitExt.issueDetail.GitIssueSummary, true
	}
	return appport.GitIssueSummary{}, false
}

func (m *Model) selectedIssueNumber() int {
	if is, ok := m.selectedIssueSummary(); ok {
		return is.Number
	}
	return 0
}

// --- Extra Keys in Changes Tab ---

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
