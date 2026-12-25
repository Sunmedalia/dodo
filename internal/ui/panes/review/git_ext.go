package review

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type gitExtModalKind uint8

const (
	extModalNone gitExtModalKind = iota
	extModalStash
	extModalStashPush
	extModalMerge
	extModalCreatePR
	extModalCommentPR
	extModalMergePR
	extModalCreateIssue
	extModalCommentIssue
)

type gitExtState struct {
	stashes       []appport.GitStashEntry
	stashSel      int
	stashModal    *kit.Modal
	commitHash    string
	commitFiles   []appport.GitCommitFileInfo
	commitFileSel int
	commitInspect bool

	prs        []appport.GitPRSummary
	prSel      int
	prState    string // "open" | "closed" | "merged" | "all"
	prDetail   *appport.GitPRDetail
	prDiff     string
	prShowDiff bool

	issues      []appport.GitIssueSummary
	issueSel    int
	issueState  string // "open" | "closed" | "all"
	issueDetail *appport.GitIssueDetail

	detailScroll int
	modal        gitExtModalKind
	form         *kit.FormModal
	confirm      *kit.ConfirmModal
}

// Async messages for Wave D1 GitAdvancedPort operations.
type gitStashesLoadedMsg struct {
	paneUID string
	res     appport.GitStashListResult
	err     error
}

type gitCommitFilesLoadedMsg struct {
	paneUID string
	res     appport.GitCommitFilesResult
	err     error
}

type gitPRsLoadedMsg struct {
	paneUID string
	res     appport.GitPRListResult
	err     error
}

type gitPRActionDoneMsg struct {
	paneUID string
	res     appport.GitPRActionResult
	err     error
}

type gitIssuesLoadedMsg struct {
	paneUID string
	res     appport.GitIssueListResult
	err     error
}

type gitIssueActionDoneMsg struct {
	paneUID string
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
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Stash list failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.stashes = ev.res.Entries
		if m.gitExt.stashSel >= len(m.gitExt.stashes) {
			m.gitExt.stashSel = max(0, len(m.gitExt.stashes)-1)
		}
		return nil, true

	case gitCommitFilesLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Commit files failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.commitHash = ev.res.Hash
		m.gitExt.commitFiles = ev.res.Files
		m.gitExt.commitFileSel = 0
		m.gitExt.commitInspect = true
		if len(ev.res.Files) > 0 {
			f := ev.res.Files[0]
			return m.gitCommitFileDiffCmd(wsID, ev.res.Hash, f), true
		}
		return nil, true

	case gitPRsLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "PRs load failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.prs = ev.res.PRs
		if m.gitExt.prSel >= len(m.gitExt.prs) {
			m.gitExt.prSel = max(0, len(m.gitExt.prs)-1)
		}
		if len(m.gitExt.prs) > 0 {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.gitExt.prs[m.gitExt.prSel].Number}), true
		}
		m.gitExt.prDetail = nil
		return nil, true

	case gitPRActionDoneMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "PR action failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if ev.res.PR != nil {
			m.gitExt.prDetail = ev.res.PR
			m.gitExt.detailScroll = 0
		}
		if ev.res.Diff != "" {
			m.gitExt.prDiff = ev.res.Diff
			m.gitExt.prShowDiff = true
			m.diffView.SetUnifiedDiff(fmt.Sprintf("PR #%d", m.selectedPRNumber()), ev.res.Diff)
		}
		if ev.res.Message != "" {
			m.setBanner(kit.ToneSuccess, ev.res.Message, false, ctx)
		}
		if ev.res.Op != "view" && ev.res.Op != "diff" {
			return m.gitListPRsCmd(wsID), true
		}
		return nil, true

	case gitIssuesLoadedMsg:
		if ev.paneUID != m.paneUID {
			return nil, true
		}
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Issues load failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		m.gitExt.issues = ev.res.Issues
		if m.gitExt.issueSel >= len(m.gitExt.issues) {
			m.gitExt.issueSel = max(0, len(m.gitExt.issues)-1)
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
		if ev.err != nil {
			m.setBanner(kit.ToneError, "Issue action failed: "+ev.err.Error(), false, ctx)
			return nil, true
		}
		if ev.res.Issue != nil {
			m.gitExt.issueDetail = ev.res.Issue
			m.gitExt.detailScroll = 0
		}
		if ev.res.Message != "" {
			m.setBanner(kit.ToneSuccess, ev.res.Message, false, ctx)
		}
		if ev.res.Op != "view" {
			return m.gitListIssuesCmd(wsID), true
		}
		return nil, true
	}
	return nil, false
}

func (m *Model) selectedPRNumber() int {
	if m.gitExt.prSel >= 0 && m.gitExt.prSel < len(m.gitExt.prs) {
		return m.gitExt.prs[m.gitExt.prSel].Number
	}
	return 0
}

func (m *Model) selectedIssueNumber() int {
	if m.gitExt.issueSel >= 0 && m.gitExt.issueSel < len(m.gitExt.issues) {
		return m.gitExt.issues[m.gitExt.issueSel].Number
	}
	return 0
}

// --- Extra Keys in Changes & History Tabs ---

func (m *Model) handleGitChangesExtKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if m.gitAdv() == nil {
		return nil, false
	}
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "f":
		return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "fetch"}), true
	case "P", "shift+p":
		return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "pull"}), true
	case "p":
		return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "push", SetUpstream: m.gitStatus.Upstream == ""}), true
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
			return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "abort_merge"}), true
		}
	case "h":
		if f, ok := m.selectedGitFile(); ok {
			return m.gitStageHunkCmd(wsID, appport.GitStageHunkRequest{
				WorkspaceID: wsID,
				Path:        f.Path,
				Staged:      m.gitDiffStaged && f.Staged,
				HunkIndex:   max(0, m.diffView.CurrentHunk()),
			}), true
		}
	case "t":
		mod := kit.NewModal(m.paneUID+":stash", "Git Stashes")
		mod.WidthPct = 76
		mod.HeightPct = 66
		mod.FooterHints = []kit.KeyHint{
			{Key: "a", Label: "Push"},
			{Key: "p", Label: "Pop"},
			{Key: "y", Label: "Apply"},
			{Key: "d", Label: "Drop"},
			{Key: "Esc", Label: "Close"},
		}
		m.gitExt.stashModal = mod
		m.gitExt.modal = extModalStash
		return m.gitListStashesCmd(wsID), true
	}
	return nil, false
}

func (m *Model) handleGitHistoryExtKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if m.gitAdv() == nil || m.historyFocusBranches {
		return nil, false
	}
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.commitInspect {
		switch name {
		case "escape", "q":
			m.gitExt.commitInspect = false
			return nil, true
		case "j", "down":
			if m.gitExt.commitFileSel < len(m.gitExt.commitFiles)-1 {
				m.gitExt.commitFileSel++
				return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[m.gitExt.commitFileSel]), true
			}
			return nil, true
		case "k", "up":
			if m.gitExt.commitFileSel > 0 {
				m.gitExt.commitFileSel--
				return m.gitCommitFileDiffCmd(wsID, m.gitExt.commitHash, m.gitExt.commitFiles[m.gitExt.commitFileSel]), true
			}
			return nil, true
		}
		return nil, false
	}
	if name == "enter" {
		idx := m.gitLogList.Selection
		if idx >= 0 && idx < len(m.gitLog.Commits) {
			return m.gitCommitFilesCmd(wsID, m.gitLog.Commits[idx].Hash), true
		}
	}
	return nil, false
}

// --- PRs & Issues Tab Input ---

func (m *Model) handleGitPRsKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "j", "down":
		if m.gitExt.prSel < len(m.gitExt.prs)-1 {
			m.gitExt.prSel++
			m.gitExt.prShowDiff = false
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.selectedPRNumber()})
		}
	case "k", "up":
		if m.gitExt.prSel > 0 {
			m.gitExt.prSel--
			m.gitExt.prShowDiff = false
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: m.selectedPRNumber()})
		}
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
		return m.gitListPRsCmd(wsID)
	case "d":
		if num := m.selectedPRNumber(); num > 0 {
			if m.gitExt.prShowDiff {
				m.gitExt.prShowDiff = false
				return nil
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "diff", Number: num})
		}
	case "n":
		fm := kit.NewFormModal(m.paneUID+":create_pr", "Create Pull Request")
		fm.Open("Create Pull Request", "Create PR", []kit.FormField{
			{ID: "title", Label: "Title", Kind: kit.FieldText, Required: true},
			{ID: "base", Label: "Base Branch (optional)", Kind: kit.FieldText, Placeholder: "main"},
			{ID: "body", Label: "Description", Kind: kit.FieldMultiline},
			{ID: "draft", Label: "Create as Draft", Kind: kit.FieldToggle},
		}, nil)
		m.gitExt.form = fm
		m.gitExt.modal = extModalCreatePR
	case "r":
		if num := m.selectedPRNumber(); num > 0 {
			fm := kit.NewFormModal(m.paneUID+":comment_pr", fmt.Sprintf("Review / Comment PR #%d", num))
			fm.Open(fmt.Sprintf("Review PR #%d", num), "Submit", []kit.FormField{
				{ID: "action", Label: "Action", Kind: kit.FieldSelect, Options: []string{"comment", "approve", "request-changes"}, Value: "comment"},
				{ID: "body", Label: "Body", Kind: kit.FieldMultiline, Required: true},
			}, num)
			m.gitExt.form = fm
			m.gitExt.modal = extModalCommentPR
		}
	case "m":
		if num := m.selectedPRNumber(); num > 0 {
			m.gitExt.confirm = kit.NewConfirmModal(
				m.paneUID+":merge_pr",
				fmt.Sprintf("Merge PR #%d", num),
				fmt.Sprintf("Merge Pull Request #%d?", num),
				kit.ConfirmOption{ID: "squash", Key: "s", Label: "Squash & Merge", Tone: kit.ToneSuccess, Primary: true},
				kit.ConfirmOption{ID: "merge", Key: "m", Label: "Merge Commit", Tone: kit.ToneInfo},
				kit.ConfirmOption{ID: "rebase", Key: "r", Label: "Rebase", Tone: kit.ToneNeutral},
				kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
			)
			m.gitExt.modal = extModalMergePR
		}
	case "c":
		if num := m.selectedPRNumber(); num > 0 {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "checkout", Number: num})
		}
	case "x":
		if num := m.selectedPRNumber(); num > 0 {
			op := "close"
			if strings.EqualFold(m.gitExt.prs[m.gitExt.prSel].State, "closed") {
				op = "reopen"
			}
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: op, Number: num})
		}
	case "o":
		if num := m.selectedPRNumber(); num > 0 {
			return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "open", Number: num})
		}
	case "y":
		if m.gitExt.prDetail != nil && ctx.CopyText != nil {
			ctx.CopyText(fmt.Sprintf("PR #%d: %s\n%s\n\n%s", m.gitExt.prDetail.Number, m.gitExt.prDetail.Title, m.gitExt.prDetail.URL, m.gitExt.prDetail.Body))
			m.setBanner(kit.ToneSuccess, "Copied PR details", false, ctx)
		}
	case "ctrl+r":
		return m.gitListPRsCmd(wsID)
	}
	return nil
}

func (m *Model) handleGitIssuesKey(name string, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	switch name {
	case "j", "down":
		if m.gitExt.issueSel < len(m.gitExt.issues)-1 {
			m.gitExt.issueSel++
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.selectedIssueNumber()})
		}
	case "k", "up":
		if m.gitExt.issueSel > 0 {
			m.gitExt.issueSel--
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: m.selectedIssueNumber()})
		}
	case "F", "shift+f":
		switch m.gitExt.issueState {
		case "", "open":
			m.gitExt.issueState = "closed"
		case "closed":
			m.gitExt.issueState = "all"
		default:
			m.gitExt.issueState = "open"
		}
		return m.gitListIssuesCmd(wsID)
	case "n":
		fm := kit.NewFormModal(m.paneUID+":create_issue", "Create GitHub Issue")
		fm.Open("Create GitHub Issue", "Create", []kit.FormField{
			{ID: "title", Label: "Title", Kind: kit.FieldText, Required: true},
			{ID: "body", Label: "Description", Kind: kit.FieldMultiline},
		}, nil)
		m.gitExt.form = fm
		m.gitExt.modal = extModalCreateIssue
	case "r":
		if num := m.selectedIssueNumber(); num > 0 {
			fm := kit.NewFormModal(m.paneUID+":comment_issue", fmt.Sprintf("Comment on Issue #%d", num))
			fm.Open(fmt.Sprintf("Comment on Issue #%d", num), "Post", []kit.FormField{
				{ID: "body", Label: "Comment", Kind: kit.FieldMultiline, Required: true},
			}, num)
			m.gitExt.form = fm
			m.gitExt.modal = extModalCommentIssue
		}
	case "x":
		if num := m.selectedIssueNumber(); num > 0 {
			op := "close"
			if strings.EqualFold(m.gitExt.issues[m.gitExt.issueSel].State, "closed") {
				op = "reopen"
			}
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: op, Number: num})
		}
	case "o":
		if num := m.selectedIssueNumber(); num > 0 {
			return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "open", Number: num})
		}
	case "ctrl+r":
		return m.gitListIssuesCmd(wsID)
	}
	return nil
}

// --- Modal Handling ---

func (m *Model) handleGitExtModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.modal == extModalStash {
		name := kit.NormalizeKey(ev)
		switch name {
		case "escape", "q":
			m.gitExt.modal = extModalNone
		case "j", "down":
			if m.gitExt.stashSel < len(m.gitExt.stashes)-1 {
				m.gitExt.stashSel++
			}
		case "k", "up":
			if m.gitExt.stashSel > 0 {
				m.gitExt.stashSel--
			}
		case "a":
			fm := kit.NewFormModal(m.paneUID+":stash_push", "Push Stash")
			fm.Open("Save Changes to Stash", "Stash", []kit.FormField{
				{ID: "message", Label: "Message (optional)", Kind: kit.FieldText, Placeholder: "WIP description"},
			}, nil)
			m.gitExt.form = fm
			m.gitExt.modal = extModalStashPush
		case "p", "y", "d":
			if m.gitExt.stashSel >= 0 && m.gitExt.stashSel < len(m.gitExt.stashes) {
				op := "pop"
				if name == "y" {
					op = "apply"
				} else if name == "d" {
					op = "drop"
				}
				ref := m.gitExt.stashes[m.gitExt.stashSel].Ref
				m.gitExt.modal = extModalNone
				return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: op, Ref: ref})
			}
		}
		return nil
	}
	if m.gitExt.form != nil {
		return m.finishGitExtForm(m.gitExt.form.HandleKey(ev), wsID)
	}
	if m.gitExt.confirm != nil {
		return m.finishGitExtConfirm(m.gitExt.confirm.HandleKey(ev), wsID)
	}
	m.gitExt.modal = extModalNone
	return nil
}

func (m *Model) finishGitExtForm(res kit.FormResult, wsID int) runtime.Cmd {
	if res.Canceled {
		m.gitExt.modal = extModalNone
		m.gitExt.form = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.gitExt.modal
	m.gitExt.modal = extModalNone
	m.gitExt.form = nil
	switch kind {
	case extModalStashPush:
		return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "push", Message: strings.TrimSpace(res.Values["message"])})
	case extModalMerge:
		return m.gitSyncCmd(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "merge", Ref: strings.TrimSpace(res.Values["ref"])})
	case extModalCreatePR:
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title: strings.TrimSpace(res.Values["title"]),
			Base:  strings.TrimSpace(res.Values["base"]),
			Body:  strings.TrimSpace(res.Values["body"]),
			Draft: res.Bools["draft"],
		})
	case extModalCommentPR:
		act := strings.TrimSpace(res.Values["action"])
		op := "review"
		if act == "comment" {
			op = "comment"
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: op, Number: m.selectedPRNumber(),
			ReviewAction: act, Body: strings.TrimSpace(res.Values["body"]),
		})
	case extModalCreateIssue:
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title: strings.TrimSpace(res.Values["title"]),
			Body:  strings.TrimSpace(res.Values["body"]),
		})
	case extModalCommentIssue:
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "comment", Number: m.selectedIssueNumber(),
			Body: strings.TrimSpace(res.Values["body"]),
		})
	}
	return nil
}

func (m *Model) finishGitExtConfirm(res kit.ConfirmResult, wsID int) runtime.Cmd {
	if res.Canceled || res.OptionID == "cancel" {
		m.gitExt.modal = extModalNone
		m.gitExt.confirm = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	kind := m.gitExt.modal
	m.gitExt.modal = extModalNone
	m.gitExt.confirm = nil
	if kind == extModalMergePR {
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: "merge", Number: m.selectedPRNumber(), MergeMethod: res.OptionID,
		})
	}
	return nil
}

// --- Async Commands ---

func (m *Model) gitSyncCmd(wsID int, req appport.GitSyncRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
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
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListStashes(ctx, appport.GitTargetRequest{WorkspaceID: wsID})
		return gitStashesLoadedMsg{paneUID: paneUID, res: res, err: err}
	}
}

func (m *Model) gitStashActionCmd(wsID int, req appport.GitStashRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitStashAction(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "stash " + req.Op, summary: res.Message, err: err}
	}
}

func (m *Model) gitStageHunkCmd(wsID int, req appport.GitStageHunkRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitStageHunk(ctx, req)
		return gitActionDoneMsg{paneUID: paneUID, wsID: wsID, op: "stage_hunk", summary: res.Message, err: err}
	}
}

func (m *Model) gitCommitFilesCmd(wsID int, hash string) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitCommitFiles(ctx, appport.GitCommitFilesRequest{WorkspaceID: wsID, Hash: hash})
		return gitCommitFilesLoadedMsg{paneUID: paneUID, res: res, err: err}
	}
}

func (m *Model) gitCommitFileDiffCmd(wsID int, hash string, f appport.GitCommitFileInfo) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitCommitFileDiff(ctx, appport.GitCommitFileDiffRequest{
			WorkspaceID: wsID, Hash: hash, Path: f.Path, OldPath: f.OldPath, Status: f.Status,
		})
		return gitDiffLoadedMsg{paneUID: paneUID, wsID: wsID, path: f.Path, res: res, err: err}
	}
}

func (m *Model) gitListPRsCmd(wsID int) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	st := m.gitExt.prState
	if st == "" {
		st = "open"
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListPRs(ctx, appport.GitPRListRequest{WorkspaceID: wsID, State: st, Limit: 30})
		return gitPRsLoadedMsg{paneUID: paneUID, res: res, err: err}
	}
}

func (m *Model) gitPRActionCmd(wsID int, req appport.GitPRActionRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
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
	paneUID := m.paneUID
	st := m.gitExt.issueState
	if st == "" {
		st = "open"
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitListIssues(ctx, appport.GitIssueListRequest{WorkspaceID: wsID, State: st, Limit: 30})
		return gitIssuesLoadedMsg{paneUID: paneUID, res: res, err: err}
	}
}

func (m *Model) gitIssueActionCmd(wsID int, req appport.GitIssueActionRequest) runtime.Cmd {
	adv := m.gitAdv()
	if adv == nil {
		return nil
	}
	paneUID := m.paneUID
	return func(ctx context.Context) runtime.Msg {
		res, err := adv.GitIssueAction(ctx, req)
		return gitIssueActionDoneMsg{paneUID: paneUID, res: res, err: err}
	}
}
