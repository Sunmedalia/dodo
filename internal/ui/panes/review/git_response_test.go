package review

import (
	"context"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
)

func TestLatePRDetailCannotReplacePinnedTarget(t *testing.T) {
	m := New("p", 1, nil)
	m.activeTab = tabGitPRs
	m.gitExt.prPinnedNum = 22
	m.handleGitExtMsg(gitPRActionDoneMsg{paneUID: "p", op: "view", reqNum: 11, res: appport.GitPRActionResult{PR: &appport.GitPRDetail{GitPRSummary: appport.GitPRSummary{Number: 11}}}}, pane.Context{})
	if n := m.selectedPRNumber(); n != 22 {
		t.Fatalf("late view response changed target from 22 to %d", n)
	}
}

func TestLatePRDiffCannotReplaceSelection(t *testing.T) {
	m := New("p", 1, nil)
	m.activeTab = tabGitPRs
	m.gitExt.prs = []appport.GitPRSummary{{Number: 22}}
	m.handleGitExtMsg(gitPRActionDoneMsg{paneUID: "p", op: "diff", reqNum: 11, res: appport.GitPRActionResult{Diff: "a patch"}}, pane.Context{})
	if m.gitExt.prShowDiff {
		t.Fatalf("old diff visible for PR %d", m.selectedPRNumber())
	}
}

func TestReadResponsesRespectGenerationAndMutationLock(t *testing.T) {
	m := New("p", 1, nil)
	m.gitMutating = true
	m.gitExt.prViewSeq = 2
	m.gitExt.prPinnedNum = 22
	m.handleGitExtMsg(gitPRActionDoneMsg{paneUID: "p", seq: 1, op: "view", reqNum: 22, res: appport.GitPRActionResult{PR: &appport.GitPRDetail{GitPRSummary: appport.GitPRSummary{Number: 22}}}}, pane.Context{})
	if m.gitExt.prDetail != nil || !m.gitMutating {
		t.Fatal("stale response applied or mutation lock released")
	}
	m.gitExt.issuePinnedNum = 33
	m.handleGitExtMsg(gitIssueActionDoneMsg{paneUID: "p", op: "view", reqNum: 44, res: appport.GitIssueActionResult{Issue: &appport.GitIssueDetail{GitIssueSummary: appport.GitIssueSummary{Number: 44}}}}, pane.Context{})
	if m.gitExt.issueDetail != nil || m.selectedIssueNumber() != 33 || !m.gitMutating {
		t.Fatal("late issue response changed state")
	}
}

type workspacePRPort struct {
	appport.GitPort
	appport.GitAdvancedPort
}

func (p workspacePRPort) GitListPRs(ctx context.Context, r appport.GitPRListRequest) (appport.GitPRListResult, error) {
	return appport.GitPRListResult{WorkspaceID: r.WorkspaceID, PRs: []appport.GitPRSummary{{Number: r.WorkspaceID * 10}}}, nil
}

func TestLatePRListAfterWorkspaceSwitch(t *testing.T) {
	m := New("p", 1, nil)
	m.SetGitPort(workspacePRPort{})
	m.activeTab = tabGitPRs
	old := m.gitListPRsCmd(1)
	m.workspaceID = 2
	m.resetWorkspaceState()
	fresh := m.gitListPRsCmd(2)
	ctx := pane.Context{WorkspaceID: 2}
	m.handleGitExtMsg(fresh(context.Background()), ctx)
	m.handleGitExtMsg(old(context.Background()), ctx)
	if m.selectedPRNumber() != 20 {
		t.Fatalf("workspace 2 selected PR %d from workspace 1", m.selectedPRNumber())
	}
}
