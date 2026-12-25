package core

import "dodo/internal/core/gitworkbench"

// GitWorkbenchService aliases gitworkbench.GitWorkbenchService for API compatibility.
type GitWorkbenchService = gitworkbench.GitWorkbenchService

// Git returns the GitWorkbenchService bound to this WorkspaceManager.
func (m *WorkspaceManager) Git() *GitWorkbenchService {
	if m == nil {
		return nil
	}
	opts := gitworkbench.GitOptions{
		Worktrees: m,
	}
	if m.backend != nil {
		opts.Branches = m.backend
		opts.Staging = m.backend
		opts.History = m.backend
		opts.PRs = m.backend
		opts.Issues = m.backend
	}
	return gitworkbench.NewGitWorkbenchService(opts)
}
