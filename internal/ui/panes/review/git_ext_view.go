package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) renderGitExtModals(c *render.Canvas, th theme.Theme) {
	if m.gitExt.form != nil {
		m.gitExt.form.Render(c, m.hits, th)
	}
	if m.gitExt.confirm != nil {
		m.gitExt.confirm.Render(c, m.hits, th)
	}
}

func (m *Model) handleGitExtModalMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.form != nil {
		return m.finishGitExtForm(m.gitExt.form.HandleMouse(ev, m.hits), wsID, ctx)
	}
	if m.gitExt.confirm != nil {
		return m.finishGitExtConfirm(m.gitExt.confirm.HandleMouse(ev, m.hits), wsID)
	}
	return nil
}

func (m *Model) handleGitExtModalKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if m.gitExt.form != nil {
		return m.finishGitExtForm(m.gitExt.form.HandleKey(ev), wsID, ctx)
	}
	if m.gitExt.confirm != nil {
		return m.finishGitExtConfirm(m.gitExt.confirm.HandleKey(ev), wsID)
	}
	m.gitExt.modal = extModalNone
	return nil
}

func (m *Model) finishGitExtForm(res kit.FormResult, wsID int, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.gitExt.modal = extModalNone
		m.gitExt.form = nil
		return nil
	}
	if !res.Submitted {
		return nil
	}
	kind := m.gitExt.modal
	formData := any(nil)
	if m.gitExt.form != nil {
		formData = m.gitExt.form.Data
	}
	if kind == extModalCommentPR {
		act := strings.TrimSpace(res.Values["action"])
		body := strings.TrimSpace(res.Values["body"])
		if act != "approve" && body == "" {
			if m.gitExt.form != nil {
				m.gitExt.form.Error = "Body is required for " + act
			}
			return nil
		}
	}
	if kind == extModalJumpPR || kind == extModalJumpIssue {
		if parsePositiveNumber(res.Values["number"]) <= 0 {
			if m.gitExt.form != nil {
				m.gitExt.form.Error = "Enter a valid positive number"
			}
			return nil
		}
	}
	m.gitExt.modal = extModalNone
	m.gitExt.form = nil

	switch kind {
	case extModalStashPush:
		return m.gitStashActionCmd(wsID, appport.GitStashRequest{WorkspaceID: wsID, Op: "push", Message: strings.TrimSpace(res.Values["message"])})
	case extModalMerge:
		return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "merge", Ref: strings.TrimSpace(res.Values["ref"])}, ctx)
	case extModalCreatePR:
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title: strings.TrimSpace(res.Values["title"]),
			Base:  strings.TrimSpace(res.Values["base"]),
			Body:  strings.TrimSpace(res.Values["body"]),
			Draft: res.Bools["draft"],
		})
	case extModalCommentPR:
		num, _ := formData.(int)
		if num <= 0 {
			num = m.selectedPRNumber()
		}
		act := strings.TrimSpace(res.Values["action"])
		op := "review"
		if act == "comment" {
			op = "comment"
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID: wsID, Op: op, Number: num,
			ReviewAction: act, Body: strings.TrimSpace(res.Values["body"]),
		})
	case extModalMergePR:
		num, _ := formData.(int)
		if num <= 0 {
			num = m.selectedPRNumber()
		}
		method := strings.TrimSpace(res.Values["method"])
		if method == "" {
			method = "squash"
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{
			WorkspaceID:  wsID,
			Op:           "merge",
			Number:       num,
			MergeMethod:  method,
			DeleteBranch: res.Bools["delete"],
		})
	case extModalJumpPR:
		num := parsePositiveNumber(res.Values["number"])
		m.gitExt.prUserPicked = true
		m.gitExt.prPinnedNum = num
		m.gitExt.prShowDiff = false
		for i, pr := range m.gitExt.prs {
			if pr.Number == num {
				m.gitExt.prSel = i
				if m.gitExt.prList != nil {
					m.gitExt.prList.Select(i)
				}
				break
			}
		}
		return m.gitPRActionCmd(wsID, appport.GitPRActionRequest{WorkspaceID: wsID, Op: "view", Number: num})
	case extModalCreateIssue:
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "create",
			Title:  strings.TrimSpace(res.Values["title"]),
			Body:   strings.TrimSpace(res.Values["body"]),
			Labels: splitCommaLabels(res.Values["labels"]),
		})
	case extModalCommentIssue:
		num, _ := formData.(int)
		if num <= 0 {
			num = m.selectedIssueNumber()
		}
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{
			WorkspaceID: wsID, Op: "comment", Number: num,
			Body: strings.TrimSpace(res.Values["body"]),
		})
	case extModalJumpIssue:
		num := parsePositiveNumber(res.Values["number"])
		m.gitExt.issuePinnedNum = num
		for i, is := range m.gitExt.issues {
			if is.Number == num {
				m.gitExt.issueSel = i
				if m.gitExt.issueList != nil {
					m.gitExt.issueList.Select(i)
				}
				break
			}
		}
		return m.gitIssueActionCmd(wsID, appport.GitIssueActionRequest{WorkspaceID: wsID, Op: "view", Number: num})
	}
	_ = ctx
	return nil
}

func (m *Model) finishGitExtConfirm(res kit.ConfirmResult, wsID int) runtime.Cmd {
	if res.Canceled || res.OptionID == "cancel" || res.OptionID == "" {
		m.gitExt.modal = extModalNone
		m.gitExt.confirm = nil
		return nil
	}
	m.gitExt.modal = extModalNone
	m.gitExt.confirm = nil
	return nil
}

func (m *Model) openStashPushModal() {
	fm := kit.NewFormModal(m.paneUID+":stash_push", "Push Stash")
	fm.Open("Save Changes to Stash", "Stash", []kit.FormField{
		{ID: "message", Label: "Message (optional)", Kind: kit.FieldText, Placeholder: "WIP description"},
	}, nil)
	m.gitExt.form = fm
	m.gitExt.modal = extModalStashPush
}

func (m *Model) openCreatePRModal() {
	fm := kit.NewFormModal(m.paneUID+":create_pr", "Create Pull Request")
	fm.MultilineNewlineOnEnter = true
	fm.Open("Create Pull Request", "Create PR", []kit.FormField{
		{ID: "title", Label: "Title", Kind: kit.FieldText, Required: true},
		{ID: "base", Label: "Base Branch (optional)", Kind: kit.FieldText, Placeholder: "main"},
		{ID: "body", Label: "Description", Kind: kit.FieldMultiline},
		{ID: "draft", Label: "Create as Draft", Kind: kit.FieldToggle},
	}, nil)
	m.gitExt.form = fm
	m.gitExt.modal = extModalCreatePR
}

func (m *Model) openReviewPRModal(num int) {
	m.openReviewPRModalCtx(num, pane.Context{})
}

func (m *Model) openReviewPRModalCtx(num int, ctx pane.Context) {
	if pr, ok := m.selectedPRSummary(); ok && pr.Number == num && pr.State != "" && !strings.EqualFold(pr.State, "OPEN") {
		m.setBanner(kit.ToneWarning, fmt.Sprintf("PR #%d is %s — only open PRs can be reviewed", num, pr.State), false, ctx)
		return
	}
	fm := kit.NewFormModal(m.paneUID+":comment_pr", "Review / Comment PR")
	fm.MultilineNewlineOnEnter = true
	fm.Open("Review PR", "Submit", []kit.FormField{
		{ID: "action", Label: "Action", Kind: kit.FieldSelect, Options: []string{"comment", "approve", "request-changes"}, Value: "comment"},
		{ID: "body", Label: "Body (optional for Approve)", Kind: kit.FieldMultiline},
	}, num)
	m.gitExt.form = fm
	m.gitExt.modal = extModalCommentPR
}

func (m *Model) openMergePRModal(num int) {
	m.openMergePRModalCtx(num, pane.Context{})
}

func (m *Model) openMergePRModalCtx(num int, ctx pane.Context) {
	if pr, ok := m.selectedPRSummary(); ok && pr.Number == num && pr.State != "" && !strings.EqualFold(pr.State, "OPEN") {
		m.setBanner(kit.ToneWarning, fmt.Sprintf("PR #%d is %s — only open PRs can be merged", num, pr.State), false, ctx)
		return
	}
	fm := kit.NewFormModal(m.paneUID+":merge_pr", "Merge PR")
	fm.Open("Merge Pull Request", "Merge PR", []kit.FormField{
		{ID: "method", Label: "Merge Method", Kind: kit.FieldSelect, Options: []string{"squash", "merge", "rebase"}, Value: "squash"},
		{ID: "delete", Label: "Delete branch after merge", Kind: kit.FieldToggle, BoolValue: false},
	}, num)
	m.gitExt.form = fm
	m.gitExt.modal = extModalMergePR
}

func (m *Model) openCreateIssueModal() {
	fm := kit.NewFormModal(m.paneUID+":create_issue", "Create GitHub Issue")
	fm.MultilineNewlineOnEnter = true
	fm.Open("Create GitHub Issue", "Create", []kit.FormField{
		{ID: "title", Label: "Title", Kind: kit.FieldText, Required: true},
		{ID: "labels", Label: "Labels (comma-separated, optional)", Kind: kit.FieldText, Placeholder: "bug, enhancement"},
		{ID: "body", Label: "Description", Kind: kit.FieldMultiline},
	}, nil)
	m.gitExt.form = fm
	m.gitExt.modal = extModalCreateIssue
}
