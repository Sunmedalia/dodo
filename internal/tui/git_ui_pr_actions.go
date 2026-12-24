package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"github.com/gdamore/tcell/v3"
)

func (a *App) checkoutPRAsync(ws *core.Workspace, number int) {
	if ws == nil || number <= 0 {
		return
	}
	root := ws.Root
	backend := a.mgr.Backend()
	a.openConfirmModal(fmt.Sprintf("Checkout PR #%d?", number), fmt.Sprintf("Run `gh pr checkout %d` in %s", number, root), fmt.Sprintf("Checkout PR #%d", number), func() {
		a.runCheckoutOpAsync(ws, "", fmt.Sprintf("Checking out PR #%d", number), func(ctx context.Context) error {
			return backend.GitCheckoutPullRequest(ctx, root, number)
		}, func(err error) {
			if err != nil {
				a.ToastError("Checkout PR failed: " + err.Error())
			} else {
				a.ToastSuccess(fmt.Sprintf("Checked out PR #%d", number))
			}
		})
	})
}

func (a *App) confirmTogglePRState(ws *core.Workspace, pr *gitservice.PullRequest) {
	if ws == nil || pr == nil {
		return
	}
	st := strings.ToUpper(pr.State)
	if st == "MERGED" {
		a.Toast("Merged PRs cannot be closed or reopened")
		return
	}
	closing := st == "OPEN"
	title := fmt.Sprintf("Reopen PR #%d?", pr.Number)
	btn := fmt.Sprintf("Reopen #%d", pr.Number)
	if closing {
		title = fmt.Sprintf("Close PR #%d?", pr.Number)
		btn = fmt.Sprintf("Close #%d", pr.Number)
	}
	root := ws.Root
	num := pr.Number
	backend := a.mgr.Backend()
	a.openConfirmModal(title, pr.Title, btn, func() {
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			var err error
			if closing {
				err = backend.GitClosePullRequest(ctx, root, num)
			} else {
				err = backend.GitReopenPullRequest(ctx, root, num)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.ToastError("PR update failed: " + err.Error())
					return
				}
				a.invalidateAllPRState(root)
				if closing {
					a.ToastSuccess(fmt.Sprintf("Closed PR #%d", num))
				} else {
					a.ToastSuccess(fmt.Sprintf("Reopened PR #%d", num))
				}
			})
		})
	})
}

func (a *App) sendPRToAgent(pr *gitservice.PullRequest) {
	if pr == nil {
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Please review pull request #%d: %s\n", pr.Number, pr.Title)
	fmt.Fprintf(&sb, "Branch: %s -> %s | State: %s | Changes: +%d -%d (%d files)\n", pr.HeadRef, pr.BaseRef, pr.State, pr.Additions, pr.Deletions, pr.ChangedFiles)
	if pr.URL != "" {
		fmt.Fprintf(&sb, "URL: %s\n", pr.URL)
	}
	if body := strings.TrimSpace(pr.Body); body != "" {
		body = truncateRunes(body, 2000, "\n...(truncated)")
		fmt.Fprintf(&sb, "\nDescription:\n%s\n", body)
	}
	a.prefillAgentComposer(sb.String(), fmt.Sprintf("Loaded PR #%d into Agent composer", pr.Number))
}

func truncateRunes(s string, maxRunes int, suffix string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + suffix
}

// openPRByNumberModal asks for a PR number, reaching PRs beyond the loaded list.
func (a *App) openPRByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a.openModal(&Modal{
		Title:       "Open Pull Request",
		Placeholder: "PR number (e.g. 123)…",
		Hint:        "Enter shows the PR in the Git Workbench · Esc cancels",
		OnSubmit: func(input string) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(input), "#"))
			if err != nil || n <= 0 {
				a.Toast("Enter a pull request number")
				return
			}
			v.prFocusList = false
			a.selectPR(ws, v, n)
		},
	})
}

// humanEnum turns GitHub enum values like CHANGES_REQUESTED into "changes requested".
func humanEnum(s, def string) string {
	if s == "" {
		return def
	}
	return strings.ToLower(strings.ReplaceAll(s, "_", " "))
}

// handlePRKey handles keys while the Git Workbench shows the PRs tab.
func (a *App) handlePRKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.prStateFor(ws.Root)
	curState := gitservice.NormalizePRState(v.prState)
	lc := st.listFor(curState)

	if v.prSearchOn {
		switch name {
		case "escape":
			v.prSearchOn = false
			v.prSearchQuery = ""
			v.prSearchInput.Clear()
			a.fetchPRListState(ws.Root, curState, lc.limit, "")
		case "enter":
			v.prSearchOn = false
			v.prSearchQuery = strings.TrimSpace(v.prSearchInput.Value())
			v.prListIdx = 0
			v.prListScroll = 0
			a.fetchPRListState(ws.Root, curState, lc.limit, v.prSearchQuery)
		default:
			_, _ = v.prSearchInput.HandleKey(e, name)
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
			return
		case "4", "i":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabIssues)
			return
		case "#":
			a.openPRByNumberModal(ws, v)
			return
		case "/":
			v.prSearchOn = true
			v.prSearchInput.SetValue(v.prSearchQuery)
			return
		case "f":
			nextIdx := 0
			for i, item := range prStateTabs {
				if item.state == curState {
					nextIdx = (i + 1) % len(prStateTabs)
					break
				}
			}
			a.switchPRStateFilter(ws, v, prStateTabs[nextIdx].state)
			return
		case "C":
			a.openCreatePRModal(ws)
			return
		case "d":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				v.prShowDiff = !v.prShowDiff
				v.prFocusList = false
				if v.prShowDiff {
					a.ensurePRDiff(ws.Root, d.pr.Number)
				}
			}
			return
		case "x":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.checkoutPRAsync(ws, d.pr.Number)
			}
			return
		case "M":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openMergePRModal(ws, d.pr)
			}
			return
		case "R":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openReviewPRModal(ws, d.pr)
			}
			return
		case "a":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.openCommentPRModal(ws, d.pr)
			}
			return
		case "X":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.confirmTogglePRState(ws, d.pr)
			}
			return
		case "A":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				a.sendPRToAgent(d.pr)
			}
			return
		case "y":
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil && d.pr.URL != "" {
				a.copyToClipboard(d.pr.URL, "PR URL")
			}
			return
		}
	}

	switch name {
	case "escape":
		if v.prSearchQuery != "" {
			v.prSearchQuery = ""
			v.prSearchInput.Clear()
			a.fetchPRListState(ws.Root, curState, lc.limit, "")
			return
		}
		if v.prShowDiff {
			v.prShowDiff = false
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "p":
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "tab":
		v.prFocusList = !v.prFocusList
	case "h", "left":
		v.prFocusList = true
	case "l", "right":
		v.prFocusList = false
	case "enter":
		if v.prFocusList && v.prListIdx >= 0 && v.prListIdx < len(lc.items) {
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			v.prFocusList = false
		}
	case "g":
		if e.Str() == "G" {
			if v.prShowDiff {
				v.prDiffScroll += 10000
			} else {
				v.prScroll += 10000
			}
		} else {
			a.refreshPR(ws, v)
			a.Toast("Refreshing pull requests…")
		}
	case "shift+g", "end":
		if v.prShowDiff {
			v.prDiffScroll += 10000
		} else {
			v.prScroll += 10000
		}
	case "home":
		if v.prShowDiff {
			v.prDiffScroll = 0
		} else {
			v.prScroll = 0
		}
	case "j", "down":
		if v.prFocusList {
			v.prListManualScroll = false
			if v.prListIdx+1 < len(lc.items) {
				v.prListIdx++
				a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			}
		} else if v.prShowDiff {
			v.prDiffScroll++
		} else {
			v.prScroll++
		}
	case "k", "up":
		if v.prFocusList {
			v.prListManualScroll = false
			if v.prListIdx > 0 {
				v.prListIdx--
				a.selectPR(ws, v, lc.items[v.prListIdx].Number)
			}
		} else if v.prShowDiff {
			v.prDiffScroll = max(0, v.prDiffScroll-1)
		} else {
			v.prScroll = max(0, v.prScroll-1)
		}
	case "pagedown", "ctrl+d":
		if v.prShowDiff {
			v.prDiffScroll += 12
		} else if !v.prFocusList {
			v.prScroll += 12
		} else if len(lc.items) > 0 {
			v.prListManualScroll = false
			v.prListIdx = min(len(lc.items)-1, v.prListIdx+8)
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
		}
	case "pageup", "ctrl+u":
		if v.prShowDiff {
			v.prDiffScroll = max(0, v.prDiffScroll-12)
		} else if !v.prFocusList {
			v.prScroll = max(0, v.prScroll-12)
		} else if len(lc.items) > 0 {
			v.prListIdx = max(0, v.prListIdx-8)
			a.selectPR(ws, v, lc.items[v.prListIdx].Number)
		}
	case "c":
		if v.prNumber != 0 {
			a.selectPR(ws, v, 0)
		}
	case "m":
		if !lc.loading && len(lc.items) >= lc.limit {
			a.fetchPRListState(ws.Root, curState, lc.limit+prPageSize, v.prSearchQuery)
		}
	case "w":
		number := v.prNumber
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			number = d.pr.Number
		} else if number == 0 {
			a.Toast("No pull request loaded for this branch")
			return
		}
		root := ws.Root
		backend := a.mgr.Backend()
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			err := backend.GitOpenPullRequest(ctx, root, number)
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.Toast("Open PR failed: " + err.Error())
				}
			})
		})
	case "n", "shift+n":
		step := 1
		if name == "shift+n" || e.Str() == "N" {
			step = -1
		}
		if v.prShowDiff {
			if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
				if df := st.diffs[d.pr.Number]; df != nil && len(df.files) > 0 {
					v.prDiffFileIdx = (v.prDiffFileIdx + step + len(df.files)) % len(df.files)
					v.prDiffScroll = 0
					return
				}
			}
		}
		if len(lc.items) == 0 {
			return
		}
		idx := -1
		if _, d := a.prSelection(ws, v); d != nil && d.pr != nil {
			for i, s := range lc.items {
				if s.Number == d.pr.Number {
					idx = i
				}
			}
		}
		next := (idx + step + len(lc.items)) % len(lc.items)
		if idx < 0 && step < 0 {
			next = len(lc.items) - 1
		}
		v.prListIdx = next
		a.selectPR(ws, v, lc.items[next].Number)
	}
}

// drawReviewIssues lists changed files left out of the review (their baseline
// could not be read safely) above the diff and returns the remaining area.
func (a *App) drawReviewIssues(r core.Rect, issues []core.ReviewIssue) core.Rect {
	rows := min(len(issues), 3) + 1
	if r.H-rows < 3 {
		rows = 1
	}
	st := a.styles.Surface.Foreground(a.palette.Warning)
	a.fill(core.Rect{X: r.X, Y: r.Y, W: r.W, H: rows}, a.styles.Surface)
	head := fmt.Sprintf("%s %d changed file(s) not reviewable%sg retries", a.warnGlyph(), len(issues), a.dotSep())
	a.put(r.X+1, r.Y, max(0, r.W-2), a.fit(head, max(0, r.W-2)), st.Bold(true))
	for i := 1; i < rows; i++ {
		is := issues[i-1]
		line := "  " + fallback(is.Path, "(repository)") + ": " + is.Reason
		if i == rows-1 && len(issues) > rows-1 {
			line = fmt.Sprintf("  %s and %d more", a.ellipsis(), len(issues)-(rows-2))
		}
		a.put(r.X+1, r.Y+i, max(0, r.W-2), a.fit(line, max(0, r.W-2)), st)
	}
	return core.Rect{X: r.X, Y: r.Y + rows, W: r.W, H: r.H - rows}
}
