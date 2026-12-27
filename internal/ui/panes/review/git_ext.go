package review

import (
	"fmt"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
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
	prViewSeq        uint64
	prDiffSeq        uint64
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
	issueViewSeq       uint64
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
	generation uint64
	paneUID    string
	seq        uint64
	res        appport.GitStashListResult
	err        error
}

type gitCommitFilesLoadedMsg struct {
	generation uint64
	paneUID    string
	seq        uint64
	res        appport.GitCommitFilesResult
	err        error
}

type gitPRsLoadedMsg struct {
	generation uint64
	paneUID    string
	seq        uint64
	res        appport.GitPRListResult
	err        error
}

type gitPRActionDoneMsg struct {
	generation uint64
	seq        uint64
	paneUID    string
	op         string
	reqNum     int
	res        appport.GitPRActionResult
	err        error
}

type gitIssuesLoadedMsg struct {
	generation uint64
	paneUID    string
	seq        uint64
	res        appport.GitIssueListResult
	err        error
}

type gitIssueActionDoneMsg struct {
	generation uint64
	seq        uint64
	paneUID    string
	op         string
	reqNum     int
	res        appport.GitIssueActionResult
	err        error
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.stashesSeq) {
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.commitSeq) {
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.prsSeq) {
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
			m.gitExt.prShowDiff = false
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID {
			return nil, true
		}
		op := ev.op
		if op == "" {
			op = ev.res.Op
		}
		switch op {
		case "view":
			if ev.seq != m.gitExt.prViewSeq || (ev.reqNum > 0 && ev.reqNum != m.selectedPRNumber()) || (ev.reqNum == 0 && m.gitExt.prPinnedNum > 0) {
				return nil, true
			}
			if ev.res.PR != nil && ev.reqNum > 0 && ev.res.PR.Number != ev.reqNum {
				return nil, true
			}
		case "diff":
			if ev.seq != m.gitExt.prDiffSeq || ev.reqNum != m.selectedPRNumber() {
				return nil, true
			}
		case "open":
		default:
			m.gitMutating = false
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
		if op == "view" && ev.res.PR != nil {
			pinned := m.gitExt.prPinnedNum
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID || (ev.seq != 0 && ev.seq < m.gitExt.issuesSeq) {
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
		if ev.generation != m.gitWorkspaceGen || ev.paneUID != m.paneUID {
			return nil, true
		}
		op := ev.op
		if op == "" {
			op = ev.res.Op
		}
		switch op {
		case "view":
			if ev.seq != m.gitExt.issueViewSeq || (ev.reqNum > 0 && ev.reqNum != m.selectedIssueNumber()) || (ev.reqNum == 0 && m.gitExt.issuePinnedNum > 0) {
				return nil, true
			}
			if ev.res.Issue != nil && ev.reqNum > 0 && ev.res.Issue.Number != ev.reqNum {
				return nil, true
			}
		case "open":
		default:
			m.gitMutating = false
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Issue action failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if op == "view" && ev.res.Issue != nil {
			pinned := m.gitExt.issuePinnedNum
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
