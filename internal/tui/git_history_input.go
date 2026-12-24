package tui

import (
	"context"
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) confirmAbortMerge(ws *core.Workspace) {
	if ws == nil {
		return
	}
	root := ws.Root
	backend := a.gitBranchPort()
	a.openConfirmModal("Abort Merge?", "Run `git merge --abort` in "+root, "Abort merge", func() {
		a.runCheckoutOpAsync(ws, "", "Aborting merge", func(ctx context.Context) error {
			return backend.AbortMerge(ctx, root)
		}, func(err error) {
			if err != nil {
				a.ToastError("Abort merge failed: " + err.Error())
			} else {
				a.ToastSuccess("Aborted merge")
			}
		})
	})
}

func (a *App) handleGitHistoryKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.historyStateFor(ws.Root)
	if v.histFilterOn {
		switch name {
		case "escape":
			v.histFilterOn = false
			v.histFilterQuery = ""
			v.histFilterInput.Clear()
		case "enter":
			v.histFilterOn = false
			v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
		default:
			if handled, changed := v.histFilterInput.HandleKey(e, name); handled && changed {
				v.histFilterQuery = strings.TrimSpace(v.histFilterInput.Value())
			}
		}
		return
	}

	if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "1":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4", "i":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "/":
			v.histFilterOn = true
			v.histFilterInput.SetValue(v.histFilterQuery)
			return
		case "h":
			if v.histSub == historySubCommits && v.histFocus > 0 {
				v.histFocus--
				return
			}
			v.histSub = historySubCommits
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		case "b":
			v.histSub = historySubBranches
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		case "z":
			v.histSub = historySubStashes
			v.histFocus = 0
			a.ensureGitHistory(ws, v)
			return
		}
	}

	if name == "escape" {
		if v.histFilterQuery != "" {
			v.histFilterQuery = ""
			v.histFilterInput.Clear()
			return
		}
		if v.histSub == historySubCommits && v.histFocus > 0 {
			v.histFocus--
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
		return
	}
	if name == "g" && e.Str() == "g" {
		switch v.histSub {
		case historySubCommits:
			a.fetchGitCommits(ws.Root, st.commitsLimit)
		case historySubBranches:
			a.fetchGitBranchesForTab(ws.Root)
		case historySubStashes:
			a.fetchGitStashes(ws.Root)
		}
		a.Toast("Refreshing git history…")
		return
	}

	switch v.histSub {
	case historySubCommits:
		commits := filterCommits(st.commits, v.histFilterQuery)
		switch name {
		case "tab":
			v.histFocus = (v.histFocus + 1) % 3
		case "v":
			v.sideBySide = !v.sideBySide
		case "m":
			if !st.commitsLoading {
				a.fetchGitCommits(ws.Root, st.commitsLimit+historyPageSize)
			}
		case "j", "down":
			switch v.histFocus {
			case 0:
				v.histCommitManualScr = false
				if v.histCommitIdx+1 < len(commits) {
					v.histCommitIdx++
					v.histFileIdx = 0
					v.histFileScr = 0
					v.histFileManualScr = false
					v.histDiffScr = 0
				}
			case 1:
				v.histFileManualScr = false
				if v.histCommitIdx < len(commits) && v.histFileIdx+1 < len(commits[v.histCommitIdx].Files) {
					v.histFileIdx++
					v.histDiffScr = 0
				}
			default:
				v.histDiffScr++
			}
		case "k", "up":
			switch v.histFocus {
			case 0:
				v.histCommitManualScr = false
				if v.histCommitIdx > 0 {
					v.histCommitIdx--
					v.histFileIdx = 0
					v.histFileScr = 0
					v.histFileManualScr = false
					v.histDiffScr = 0
				}
			case 1:
				v.histFileManualScr = false
				if v.histFileIdx > 0 {
					v.histFileIdx--
					v.histDiffScr = 0
				}
			default:
				v.histDiffScr = max(0, v.histDiffScr-1)
			}
		case "pagedown", "ctrl+d":
			if v.histFocus == 2 {
				v.histDiffScr += 12
			} else if v.histFocus == 0 && len(commits) > 0 {
				v.histCommitManualScr = false
				v.histCommitIdx = min(len(commits)-1, v.histCommitIdx+10)
				v.histFileIdx = 0
				v.histDiffScr = 0
			}
		case "pageup", "ctrl+u":
			if v.histFocus == 2 {
				v.histDiffScr = max(0, v.histDiffScr-12)
			} else if v.histFocus == 0 {
				v.histCommitManualScr = false
				v.histCommitIdx = max(0, v.histCommitIdx-10)
				v.histFileIdx = 0
				v.histDiffScr = 0
			}
		case "enter", "l", "right":
			if v.histFocus < 2 {
				v.histFocus++
			}
		case "left":
			if v.histFocus > 0 {
				v.histFocus--
			}
		}

	case historySubBranches:
		branches := filterBranches(st.branches, v.histFilterQuery)
		switch name {
		case "j", "down":
			v.histBranchManualScr = false
			if v.histBranchIdx+1 < len(branches) {
				v.histBranchIdx++
			}
		case "k", "up":
			v.histBranchManualScr = false
			if v.histBranchIdx > 0 {
				v.histBranchIdx--
			}
		case "n":
			fromRef := ""
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				fromRef = branches[v.histBranchIdx].Ref
			}
			a.openCreateBranchModal(ws, fromRef)
		case "enter":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Remote {
					a.openCreateBranchModal(ws, b.Ref)
				} else {
					a.confirmSwitchBranch(ws.ID, ws.Root, b)
				}
			}
		case "r":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) && !branches[v.histBranchIdx].Remote {
				a.openRenameBranchModal(ws, branches[v.histBranchIdx].Name)
			}
		case "d":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Remote || b.Current {
					a.Toast("Cannot delete current or remote branch here")
					return
				}
				root := ws.Root
				backend := a.gitBranchPort()
				a.openConfirmModal("Delete Branch?", "Run `git branch -d "+b.Name+"` in "+root, "Delete "+b.Name, func() {
					a.spawnBG(func(bgCtx context.Context) {
						ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
						defer cancel()
						err := backend.DeleteBranch(ctx, root, b.Name)
						if bgCtx.Err() != nil {
							return
						}
						a.Post(func() {
							a.invalidateHistoryState(root)
							if err != nil {
								a.ToastError("Delete branch failed: " + err.Error())
							} else {
								a.ToastSuccess("Deleted branch " + b.Name)
							}
						})
					})
				})
			}
		case "m":
			if v.histBranchIdx >= 0 && v.histBranchIdx < len(branches) {
				b := branches[v.histBranchIdx]
				if b.Current {
					a.Toast("Already on " + b.Name)
					return
				}
				root := ws.Root
				backend := a.gitBranchPort()
				a.openConfirmModal("Merge Branch?", "Merge "+b.Name+" into "+fallback(a.workspaceQueryPort().WorkspaceBranch(ws), "HEAD"), "Merge "+b.Name, func() {
					a.runCheckoutOpAsync(ws, "", "Merging "+b.Name, func(ctx context.Context) error {
						return backend.MergeBranch(ctx, root, b.Ref)
					}, func(err error) {
						if err != nil {
							a.ToastError("Merge failed: " + err.Error())
						} else {
							a.ToastSuccess("Merged " + b.Name)
						}
					})
				})
			}
		}

	case historySubStashes:
		switch name {
		case "j", "down":
			v.histStashManualScr = false
			if v.histStashIdx+1 < len(st.stashes) {
				v.histStashIdx++
			}
		case "k", "up":
			v.histStashManualScr = false
			if v.histStashIdx > 0 {
				v.histStashIdx--
			}
		case "n":
			a.openStashPushModal(ws)
		case "p":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				se := st.stashes[v.histStashIdx]
				root := ws.Root
				backend := a.gitHistoryPort()
				a.openConfirmModal("Pop Stash?", "Apply and drop "+se.Ref+" ("+se.Message+")", "Pop "+se.Ref, func() {
					a.runCheckoutOpAsync(ws, "", "Popping "+se.Ref, func(ctx context.Context) error {
						return backend.StashPop(ctx, root, se.Ref)
					}, func(err error) {
						if err != nil {
							a.ToastError("Stash pop failed: " + err.Error())
						} else {
							a.ToastSuccess("Popped " + se.Ref)
						}
					})
				})
			}
		case "a":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				ref := st.stashes[v.histStashIdx].Ref
				root := ws.Root
				backend := a.gitHistoryPort()
				a.runCheckoutOpAsync(ws, "", "Applying "+ref, func(ctx context.Context) error {
					return backend.StashApply(ctx, root, ref)
				}, func(err error) {
					if err != nil {
						a.ToastError("Stash apply failed: " + err.Error())
					} else {
						a.ToastSuccess("Applied " + ref)
					}
				})
			}
		case "d":
			if v.histStashIdx >= 0 && v.histStashIdx < len(st.stashes) {
				se := st.stashes[v.histStashIdx]
				root := ws.Root
				backend := a.gitHistoryPort()
				a.openConfirmModal("Drop Stash?", "Permanently drop "+se.Ref+" ("+se.Message+")", "Drop "+se.Ref, func() {
					a.spawnBG(func(bgCtx context.Context) {
						ctx, cancel := context.WithTimeout(bgCtx, 15*time.Second)
						defer cancel()
						err := backend.StashDrop(ctx, root, se.Ref)
						if bgCtx.Err() != nil {
							return
						}
						a.Post(func() {
							a.invalidateHistoryState(root)
							if err != nil {
								a.ToastError("Stash drop failed: " + err.Error())
							} else {
								a.Toast("Dropped " + se.Ref)
							}
						})
					})
				})
			}
		}
	}
}
