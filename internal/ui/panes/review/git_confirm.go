package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) stagedChangesCount() int {
	n := 0
	for _, f := range m.gitStatus.Files {
		if f.Staged {
			n++
		}
	}
	return n
}

func (m *Model) openCommitModal() {
	br := strings.TrimSpace(m.gitStatus.Branch)
	if br == "" {
		br = "(detached)"
	}
	staged := m.stagedChangesCount()
	fm := kit.NewFormModal(m.paneUID+":commit", "Git Commit")
	fm.MultilineNewlineOnEnter = true
	fm.Open("Git Commit", "Commit", []kit.FormField{
		{ID: "summary", Label: "Commit Summary", Kind: kit.FieldText, Required: true, Placeholder: "feat: short summary"},
		{ID: "description", Label: "Extended Description (optional)", Kind: kit.FieldMultiline, Placeholder: "Optional details (Enter for newline · Ctrl+S to commit)"},
		{ID: "amend", Label: "Amend previous commit", Kind: kit.FieldToggle, BoolValue: false},
	}, nil)
	if fm.Modal != nil {
		fm.Modal.Subtitle = fmt.Sprintf("Branch: %s · %d staged file(s)", br, staged)
	}
	m.gitForm = fm
	m.gitModal = gitModalCommit
}

func (m *Model) openDiscardConfirm(path string) {
	if f, ok := m.gitFileStatusFor(path); ok {
		m.openDiscardFileConfirm(f, pane.Context{})
		return
	}
	m.openDiscardFileConfirm(appport.GitFileStatus{Path: path, Changed: true}, pane.Context{})
}

func (m *Model) openDiscardFileConfirm(f appport.GitFileStatus, ctx pane.Context) {
	if f.Staged && !f.Changed && !f.Untracked {
		m.setBanner(kit.ToneWarning, fmt.Sprintf("%s has only staged changes — unstage first to discard", f.Path), false, ctx)
		return
	}
	m.gitModalTarget = f.Path
	title := "Discard Changes"
	body := fmt.Sprintf("Discard unstaged changes to %s? This cannot be undone.", f.Path)
	btnLbl := "Discard"
	if f.Untracked {
		title = "Delete Untracked File"
		body = fmt.Sprintf("Permanently delete untracked file %s? This cannot be undone.", f.Path)
		btnLbl = "Delete"
	}
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":discard",
		title,
		body,
		kit.ConfirmOption{ID: "discard", Key: "y", Label: btnLbl, Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalDiscard
}

func (m *Model) openNewBranchModal() {
	m.openNewBranchModalFrom("")
}

func (m *Model) openNewBranchModalFrom(fromRef string) {
	fm := kit.NewFormModal(m.paneUID+":new_branch", "New Git Branch")
	fm.Open("New Git Branch", "Create", []kit.FormField{
		{ID: "name", Label: "Branch Name", Kind: kit.FieldText, Required: true, Placeholder: "feat/my-branch"},
		{ID: "from", Label: "Base Ref (optional)", Kind: kit.FieldText, Value: strings.TrimSpace(fromRef), Placeholder: "HEAD"},
		{ID: "switch", Label: "Switch to new branch", Kind: kit.FieldToggle, BoolValue: true},
		{ID: "track", Label: "Track remote branch (-t)", Kind: kit.FieldToggle, BoolValue: false},
	}, nil)
	m.gitForm = fm
	m.gitModal = gitModalNewBranch
}

func shortRemoteBranchName(name string) string {
	if _, rest, ok := strings.Cut(strings.TrimSpace(name), "/"); ok && rest != "" {
		return rest
	}
	return strings.TrimSpace(name)
}

func (m *Model) openNewBranchFromRemoteModal(b appport.GitBranchInfo) {
	localName := shortRemoteBranchName(b.Name)
	fm := kit.NewFormModal(m.paneUID+":track_branch", "Track Remote Branch")
	fm.Open("Create Local Branch from "+b.Name, "Create & Switch", []kit.FormField{
		{ID: "name", Label: "Local Branch Name", Kind: kit.FieldText, Value: localName, Required: true},
		{ID: "from", Label: "Remote Ref", Kind: kit.FieldText, Value: b.Ref, Required: true},
		{ID: "switch", Label: "Switch to new branch", Kind: kit.FieldToggle, BoolValue: true},
		{ID: "track", Label: "Track upstream (-t)", Kind: kit.FieldToggle, BoolValue: true},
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

func (m *Model) openPushConfirm() {
	m.openPushConfirmCtx(pane.Context{})
}

func (m *Model) openPushConfirmCtx(ctx pane.Context) {
	if m.snapshot.Reloading {
		m.setBanner(kit.ToneWarning, "Cannot push while review baselines are reloading", false, ctx)
		return
	}
	if m.gitPushing {
		m.setBanner(kit.ToneWarning, "Git push already in progress", false, ctx)
		return
	}
	br := strings.TrimSpace(m.gitStatus.Branch)
	if br == "" {
		br = "HEAD"
	}
	msg := fmt.Sprintf("Push %s to remote origin?", br)
	if m.gitStatus.Upstream == "" {
		msg = fmt.Sprintf("Push %s and set upstream remote?", br)
	} else if m.gitStatus.Ahead > 0 {
		msg = fmt.Sprintf("Push %d commit(s) on %s to %s?", m.gitStatus.Ahead, br, m.gitStatus.Upstream)
	}
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":push",
		"Push to Remote?",
		msg,
		kit.ConfirmOption{ID: "push", Key: "y", Label: "Push", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalPush
}

func (m *Model) openAbortMergeConfirm() {
	if !m.gitStatus.MergeInProgress {
		return
	}
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":abort_merge",
		"Abort Merge?",
		"Abort in-progress merge and restore pre-merge index/worktree state?",
		kit.ConfirmOption{ID: "abort", Key: "y", Label: "Abort Merge", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalAbortMerge
}

func (m *Model) requestBranchActivate(b appport.GitBranchInfo, ctx pane.Context) runtime.Cmd {
	if b.Current {
		return nil
	}
	if strings.TrimSpace(b.Worktree) != "" {
		m.setBanner(kit.ToneWarning, fmt.Sprintf("%s is checked out in worktree %s", b.Name, b.Worktree), false, ctx)
		return nil
	}
	if b.Remote {
		m.openNewBranchFromRemoteModal(b)
		return nil
	}
	m.gitModalTarget = b.Name
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":switch_branch",
		"Switch Branch?",
		fmt.Sprintf("Switch working tree to branch %q? Review baselines will rebuild.", b.Name),
		kit.ConfirmOption{ID: "switch", Key: "y", Label: "Switch Branch", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalSwitchBranch
	return nil
}

func (m *Model) openMergeBranchConfirm(b appport.GitBranchInfo, ctx pane.Context) {
	if b.Current {
		m.setBanner(kit.ToneInfo, "Already on "+b.Name, false, ctx)
		return
	}
	ref := strings.TrimSpace(b.Ref)
	if ref == "" {
		ref = b.Name
	}
	m.gitModalTarget = ref
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":merge_branch",
		"Merge Branch?",
		fmt.Sprintf("Merge %s into %s?", b.Name, fallbackStr(m.gitStatus.Branch, "HEAD")),
		kit.ConfirmOption{ID: "merge", Key: "y", Label: "Merge", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalMergeBranch
}

func (m *Model) openStashPopConfirm(ref, msg string) {
	m.gitModalTarget = ref
	desc := ref
	if strings.TrimSpace(msg) != "" {
		desc += " (" + strings.TrimSpace(msg) + ")"
	}
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":stash_pop",
		"Pop Stash?",
		fmt.Sprintf("Apply and drop %s into the working tree?", desc),
		kit.ConfirmOption{ID: "pop", Key: "y", Label: "Pop Stash", Tone: kit.ToneWarning, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalStashPop
}

func (m *Model) openStashDropConfirm(ref, msg string) {
	m.gitModalTarget = ref
	desc := ref
	if strings.TrimSpace(msg) != "" {
		desc += " (" + strings.TrimSpace(msg) + ")"
	}
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":stash_drop",
		"Drop Stash?",
		fmt.Sprintf("Permanently delete %s? This cannot be undone.", desc),
		kit.ConfirmOption{ID: "drop", Key: "y", Label: "Drop Stash", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalStashDrop
}

func (m *Model) openCheckoutPRConfirm(num int) {
	if num <= 0 {
		return
	}
	m.gitModalTarget = fmt.Sprintf("%d", num)
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":pr_checkout",
		fmt.Sprintf("Checkout PR #%d?", num),
		fmt.Sprintf("Checkout Pull Request #%d in the working tree? Review baselines will rebuild.", num),
		kit.ConfirmOption{ID: "checkout", Key: "y", Label: "Checkout PR", Tone: kit.ToneAccent, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalPRCheckout
}

func (m *Model) openTogglePRStateConfirm(pr appport.GitPRSummary, ctx pane.Context) {
	if strings.EqualFold(pr.State, "MERGED") {
		m.setBanner(kit.ToneWarning, fmt.Sprintf("PR #%d is already merged and cannot be closed/reopened", pr.Number), false, ctx)
		return
	}
	op := "close"
	title := fmt.Sprintf("Close PR #%d?", pr.Number)
	msg := fmt.Sprintf("Close Pull Request #%d (%s)?", pr.Number, pr.Title)
	tone := kit.ToneError
	if strings.EqualFold(pr.State, "CLOSED") {
		op = "reopen"
		title = fmt.Sprintf("Reopen PR #%d?", pr.Number)
		msg = fmt.Sprintf("Reopen Pull Request #%d (%s)?", pr.Number, pr.Title)
		tone = kit.ToneSuccess
	}
	m.gitModalTarget = fmt.Sprintf("%s:%d", op, pr.Number)
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":pr_toggle",
		title,
		msg,
		kit.ConfirmOption{ID: op, Key: "y", Label: strings.Title(op), Tone: tone, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalPRToggleState
}

func (m *Model) openToggleIssueStateConfirm(is appport.GitIssueSummary) {
	op := "close"
	title := fmt.Sprintf("Close Issue #%d?", is.Number)
	msg := fmt.Sprintf("Close Issue #%d (%s)?", is.Number, is.Title)
	tone := kit.ToneError
	if strings.EqualFold(is.State, "CLOSED") {
		op = "reopen"
		title = fmt.Sprintf("Reopen Issue #%d?", is.Number)
		msg = fmt.Sprintf("Reopen Issue #%d (%s)?", is.Number, is.Title)
		tone = kit.ToneSuccess
	}
	m.gitModalTarget = fmt.Sprintf("%s:%d", op, is.Number)
	m.gitConfirm = kit.NewConfirmModal(
		m.paneUID+":issue_toggle",
		title,
		msg,
		kit.ConfirmOption{ID: op, Key: "y", Label: strings.Title(op), Tone: tone, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
	m.gitModal = gitModalIssueToggleState
}

func fallbackStr(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}
