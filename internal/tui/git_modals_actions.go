package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
)

func (a *App) openCreateBranchModal(ws *core.Workspace, fromRef string) {
	if ws == nil {
		return
	}
	sub := "From HEAD"
	if fromRef != "" {
		sub = "From " + fromRef
	}
	a.openFormModal(&FormModal{
		Title:       "Create Branch",
		Subtitle:    sub,
		SubmitLabel: "Create",
		Fields: []FormField{
			newTextField("name", "Branch Name", "feat/my-branch…", "", true),
			newToggleField("switch", "Switch to new branch immediately", true),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			name := strings.TrimSpace(vals["name"])
			switchTo := bools["switch"]
			root := ws.Root
			backend := a.mgr.Backend()
			track := switchTo && strings.HasPrefix(fromRef, "refs/remotes/")
			if switchTo {
				a.runCheckoutOpAsync(ws, name, "Creating & switching to "+name, func(ctx context.Context) error {
					return backend.GitCreateBranch(ctx, root, name, fromRef, true, track)
				}, func(err error) {
					if err != nil {
						a.ToastError("Create branch failed: " + err.Error())
					} else {
						a.ToastSuccess("Switched to new branch " + name)
					}
				})
				return nil
			}
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
				defer cancel()
				err := backend.GitCreateBranch(ctx, root, name, fromRef, false, false)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					a.invalidateHistoryState(root)
					if err != nil {
						a.ToastError("Create branch failed: " + err.Error())
					} else {
						a.ToastSuccess("Created branch " + name)
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openRenameBranchModal(ws *core.Workspace, oldName string) {
	if ws == nil || oldName == "" {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Rename Branch",
		Subtitle:    "Current name: " + oldName,
		SubmitLabel: "Rename",
		Fields: []FormField{
			newTextField("name", "New Branch Name", oldName, oldName, true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			newName := strings.TrimSpace(vals["name"])
			if newName == oldName {
				return nil
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.runCheckoutOpAsync(ws, "", "Renaming branch", func(ctx context.Context) error {
				return backend.GitRenameBranch(ctx, root, oldName, newName)
			}, func(err error) {
				if err != nil {
					a.ToastError("Rename failed: " + err.Error())
				} else {
					a.ToastSuccess("Renamed " + oldName + " -> " + newName)
				}
			})
			return nil
		},
	})
}

func (a *App) openStashPushModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Git Stash Push",
		Subtitle:    "Save tracked local changes onto the stash stack",
		SubmitLabel: "Stash",
		Fields: []FormField{
			newTextField("message", "Message (optional)", "WIP description…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			msg := strings.TrimSpace(vals["message"])
			root := ws.Root
			backend := a.mgr.Backend()
			a.runCheckoutOpAsync(ws, "", "Stashing changes", func(ctx context.Context) error {
				return backend.GitStashPush(ctx, root, msg)
			}, func(err error) {
				if err != nil {
					a.ToastError("Stash failed: " + err.Error())
				} else {
					a.ToastSuccess("Saved changes to stash")
				}
			})
			return nil
		},
	})
}

func (a *App) openCreatePRModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	branch := fallback(a.mgr.WorkspaceBranch(ws), "current branch")
	a.openFormModal(&FormModal{
		Title:       "Create Pull Request",
		Subtitle:    "Head branch: " + branch,
		SubmitLabel: "Create PR",
		Fields: []FormField{
			newTextField("title", "Title", "feat: summarize changes…", "", true),
			newTextField("base", "Base Branch (optional)", "default repository branch (e.g. main)", "", false),
			newMultilineField("body", "Description", "Explain what changed and why…", "", false),
			newToggleField("draft", "Create as Draft PR", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			opts := gitservice.CreatePROptions{
				Title: strings.TrimSpace(vals["title"]),
				Base:  strings.TrimSpace(vals["base"]),
				Body:  vals["body"],
				Draft: bools["draft"],
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast("Creating pull request…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				out, err := backend.GitCreatePullRequest(ctx, root, opts)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Create PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					if out != "" {
						a.ToastSuccess("Created PR: " + out)
					} else {
						a.ToastSuccess("Created pull request")
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openMergePRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	if !strings.EqualFold(pr.State, "OPEN") {
		a.Toast("Only open pull requests can be merged")
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Merge Pull Request #%d", pr.Number),
		Subtitle:    fmt.Sprintf("%s (%s -> %s)", pr.Title, pr.HeadRef, pr.BaseRef),
		SubmitLabel: "Merge PR",
		Fields: []FormField{
			newSelectField("method", "Merge Strategy", []string{"squash", "merge", "rebase"}, 0),
			newToggleField("delete", "Delete branch after merge (remote & local if checked out)", false),
		},
		OnSubmit: func(vals map[string]string, bools map[string]bool) error {
			method := gitservice.PRMergeMethod(vals["method"])
			delBranch := bools["delete"]
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			if delBranch {
				a.runCheckoutOpAsync(ws, "", fmt.Sprintf("Merging PR #%d (%s)", num, method), func(ctx context.Context) error {
					return backend.GitMergePullRequest(ctx, root, num, method, true)
				}, func(err error) {
					if err != nil {
						a.ToastError("Merge PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					a.ToastSuccess(fmt.Sprintf("Merged PR #%d", num))
				})
				return nil
			}
			a.Toast(fmt.Sprintf("Merging PR #%d (%s)…", num, method))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitMergePullRequest(ctx, root, num, method, false)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Merge PR failed: " + err.Error())
						return
					}
					a.invalidateAllPRState(root)
					a.invalidateHistoryState(root)
					a.ToastSuccess(fmt.Sprintf("Merged PR #%d", num))
				})
			})
			return nil
		},
	})
}

func (a *App) openReviewPRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Review PR #%d", pr.Number),
		Subtitle:    pr.Title,
		SubmitLabel: "Submit Review",
		Fields: []FormField{
			newSelectField("action", "Decision", []string{"approve", "comment", "request-changes"}, 0),
			newMultilineField("body", "Review Comment (required for comment / request-changes)", "Write your review feedback…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			action := gitservice.PRReviewAction(vals["action"])
			body := vals["body"]
			if (action == gitservice.PRReviewComment || action == gitservice.PRReviewRequestChanges) && strings.TrimSpace(body) == "" {
				return fmt.Errorf("%s requires a review comment", action)
			}
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Submitting review on PR #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitReviewPullRequest(ctx, root, num, action, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Review failed: " + err.Error())
						return
					}
					a.invalidatePRDetails(root)
					a.ToastSuccess(fmt.Sprintf("Submitted %s review on PR #%d", action, num))
				})
			})
			return nil
		},
	})
}

func (a *App) openCommentPRModal(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Comment on PR #%d", pr.Number),
		Subtitle:    pr.Title,
		SubmitLabel: "Post Comment",
		Fields: []FormField{
			newMultilineField("body", "Comment", "Write a comment (Markdown supported)…", "", true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			body := vals["body"]
			num := pr.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Posting comment on PR #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitCommentPullRequest(ctx, root, num, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Comment failed: " + err.Error())
						return
					}
					a.invalidatePRDetails(root)
					a.ToastSuccess(fmt.Sprintf("Commented on PR #%d", num))
				})
			})
			return nil
		},
	})
}

func (a *App) openCreateIssueModal(ws *core.Workspace) {
	if ws == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       "Create Issue",
		Subtitle:    ws.Root,
		SubmitLabel: "Create Issue",
		Fields: []FormField{
			newTextField("title", "Title", "Short summary of the bug or feature…", "", true),
			newTextField("labels", "Labels (comma-separated, optional)", "bug, enhancement", "", false),
			newMultilineField("body", "Description", "Steps to reproduce or expected behavior…", "", false),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			var labels []string
			for _, raw := range strings.Split(vals["labels"], ",") {
				if l := strings.TrimSpace(raw); l != "" {
					labels = append(labels, l)
				}
			}
			opts := gitservice.CreateIssueOptions{
				Title:  strings.TrimSpace(vals["title"]),
				Body:   vals["body"],
				Labels: labels,
			}
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast("Creating issue…")
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				out, err := backend.GitCreateIssue(ctx, root, opts)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Create issue failed: " + err.Error())
						return
					}
					a.invalidateAllIssueState(root)
					if out != "" {
						a.ToastSuccess("Created issue: " + out)
					} else {
						a.ToastSuccess("Created issue")
					}
				})
			})
			return nil
		},
	})
}

func (a *App) openCommentIssueModal(ws *core.Workspace, issue *gitservice.Issue) {
	if ws == nil || issue == nil {
		return
	}
	a.openFormModal(&FormModal{
		Title:       fmt.Sprintf("Comment on Issue #%d", issue.Number),
		Subtitle:    issue.Title,
		SubmitLabel: "Post Comment",
		Fields: []FormField{
			newMultilineField("body", "Comment", "Write a comment (Markdown supported)…", "", true),
		},
		OnSubmit: func(vals map[string]string, _ map[string]bool) error {
			body := vals["body"]
			num := issue.Number
			root := ws.Root
			backend := a.mgr.Backend()
			a.Toast(fmt.Sprintf("Posting comment on issue #%d…", num))
			a.spawnBG(func(bgCtx context.Context) {
				ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
				defer cancel()
				err := backend.GitCommentIssue(ctx, root, num, body)
				if bgCtx.Err() != nil {
					return
				}
				a.Post(func() {
					if err != nil {
						a.ToastError("Comment failed: " + err.Error())
						return
					}
					a.invalidateIssueDetails(root)
					a.ToastSuccess(fmt.Sprintf("Commented on issue #%d", num))
				})
			})
			return nil
		},
	})
}

// prefillAgentComposer focuses the workspace's Agent pane and populates its
// composer input so the user can review/edit and press Enter to dispatch.
func (a *App) prefillAgentComposer(text, toastMsg string) {
	p := a.focusKind(core.PaneAgent)
	if p == nil {
		a.Toast("No Agent pane available in this workspace")
		return
	}
	av := a.agentView(p.ID)
	av.recordUndo(editKindOther)
	av.input = []rune(text)
	av.cursor = len(av.input)
	av.desiredCol = -1
	av.inputScrollManual = false
	a.focus = FocusAgentInput
	if toastMsg != "" {
		a.ToastSuccess(toastMsg)
	}
}
