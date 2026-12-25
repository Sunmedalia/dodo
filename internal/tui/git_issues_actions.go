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

func (a *App) confirmToggleIssueState(ws *core.Workspace, iss *gitservice.Issue) {
	if ws == nil || iss == nil {
		return
	}
	closing := strings.EqualFold(iss.State, "OPEN")
	title := fmt.Sprintf("Reopen Issue #%d?", iss.Number)
	btn := fmt.Sprintf("Reopen #%d", iss.Number)
	if closing {
		title = fmt.Sprintf("Close Issue #%d?", iss.Number)
		btn = fmt.Sprintf("Close #%d", iss.Number)
	}
	root := ws.Root
	num := iss.Number
	backend := a.gitIssuePort()
	a.openConfirmModal(title, iss.Title, btn, func() {
		a.spawnBG(func(bgCtx context.Context) {
			ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
			defer cancel()
			var err error
			if closing {
				err = backend.CloseIssue(ctx, root, num)
			} else {
				err = backend.ReopenIssue(ctx, root, num)
			}
			if bgCtx.Err() != nil {
				return
			}
			a.Post(func() {
				if err != nil {
					a.ToastError("Issue update failed: " + err.Error())
					return
				}
				a.invalidateAllIssueState(root)
				if closing {
					a.ToastSuccess(fmt.Sprintf("Closed issue #%d", num))
				} else {
					a.ToastSuccess(fmt.Sprintf("Reopened issue #%d", num))
				}
			})
		})
	})
}

func (a *App) openIssueInBrowserAsync(root string, number int) {
	if number <= 0 {
		a.Toast("No issue selected")
		return
	}
	backend := a.gitIssuePort()
	a.spawnBG(func(bgCtx context.Context) {
		ctx, cancel := context.WithTimeout(bgCtx, ghTimeout)
		defer cancel()
		err := backend.OpenIssue(ctx, root, number)
		if bgCtx.Err() != nil {
			return
		}
		a.Post(func() {
			if err != nil {
				a.ToastError("Open issue failed: " + err.Error())
			}
		})
	})
}

func (a *App) sendIssueToAgent(iss *gitservice.Issue) {
	if iss == nil {
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Please investigate and resolve GitHub Issue #%d: %s\n", iss.Number, iss.Title)
	if len(iss.Labels) > 0 {
		var names []string
		for _, l := range iss.Labels {
			names = append(names, l.Name)
		}
		fmt.Fprintf(&sb, "Labels: %s\n", strings.Join(names, ", "))
	}
	if iss.URL != "" {
		fmt.Fprintf(&sb, "URL: %s\n", iss.URL)
	}
	if body := strings.TrimSpace(iss.Body); body != "" {
		body = truncateRunes(body, 2500, "\n...(truncated)")
		fmt.Fprintf(&sb, "\nIssue Description:\n%s\n", body)
	}
	if n := len(iss.Comments); n > 0 {
		start := max(0, n-3)
		sb.WriteString("\nRecent Comments:\n")
		for _, cm := range iss.Comments[start:] {
			txt := truncateRunes(strings.TrimSpace(cm.Body), 500, "...")
			fmt.Fprintf(&sb, "- @%s: %s\n", fallback(cm.Author, "user"), txt)
		}
	}
	a.prefillAgentComposer(sb.String(), fmt.Sprintf("Loaded Issue #%d into Agent composer", iss.Number))
}

func (a *App) openIssueByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a.openModal(&Modal{
		Title:       "Open Issue",
		Placeholder: "Issue number (e.g. 42)…",
		Hint:        "Enter shows the issue in the Git Workbench · Esc cancels",
		OnSubmit: func(input string) {
			n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(input), "#"))
			if err != nil || n <= 0 {
				a.Toast("Enter an issue number")
				return
			}
			v.issueFocusList = false
			a.selectIssue(ws, v, n)
		},
	})
}

func (a *App) handleIssuesKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	st := a.issueStateFor(ws.Root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	lc := st.listFor(curState)

	if v.issueSearchOn {
		switch name {
		case "escape":
			v.issueSearchOn = false
			v.issueSearchQuery = ""
			v.issueSearchInput.Clear()
			a.fetchIssueList(ws.Root, curState, lc.limit, "")
		case "enter":
			v.issueSearchOn = false
			v.issueSearchQuery = strings.TrimSpace(v.issueSearchInput.Value())
			v.issueListIdx = 0
			v.issueListScroll = 0
			a.fetchIssueList(ws.Root, curState, lc.limit, v.issueSearchQuery)
		default:
			_, _ = v.issueSearchInput.HandleKey(e, name)
		}
		return
	}

	var activeIssue *gitservice.Issue
	if v.issueNumber > 0 {
		if d := st.details[v.issueNumber]; d != nil {
			activeIssue = d.issue
		}
	}

	if e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		switch e.Str() {
		case "1":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			a.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3", "p":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4":
			return
		case "[":
			a.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "]":
			a.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "#":
			a.openIssueByNumberModal(ws, v)
			return
		case "/":
			v.issueSearchOn = true
			v.issueSearchInput.SetValue(v.issueSearchQuery)
			return
		case "f":
			nextIdx := 0
			for i, item := range issueStateTabs {
				if item.state == curState {
					nextIdx = (i + 1) % len(issueStateTabs)
					break
				}
			}
			a.switchIssueStateFilter(ws, v, issueStateTabs[nextIdx].state)
			return
		case "C":
			a.openCreateIssueModal(ws)
			return
		case "a":
			if activeIssue != nil {
				a.openCommentIssueModal(ws, activeIssue)
			}
			return
		case "X":
			if activeIssue != nil {
				a.confirmToggleIssueState(ws, activeIssue)
			}
			return
		case "A":
			if activeIssue != nil {
				a.sendIssueToAgent(activeIssue)
			}
			return
		case "y":
			if activeIssue != nil && activeIssue.URL != "" {
				a.copyToClipboard(activeIssue.URL, "Issue URL")
			}
			return
		}
	}

	switch name {
	case "escape":
		if v.issueSearchQuery != "" {
			v.issueSearchQuery = ""
			v.issueSearchInput.Clear()
			a.fetchIssueList(ws.Root, curState, lc.limit, "")
			return
		}
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "i":
		a.setWorkbenchTab(ws, v, gitTabChanges)
	case "tab":
		v.issueFocusList = !v.issueFocusList
	case "h", "left":
		v.issueFocusList = true
	case "l", "right":
		v.issueFocusList = false
	case "enter":
		if v.issueFocusList && v.issueListIdx >= 0 && v.issueListIdx < len(lc.items) {
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			v.issueFocusList = false
		}
	case "g":
		if e.Str() == "G" {
			v.issueScroll += 10000
		} else {
			a.fetchIssueList(ws.Root, curState, lc.limit, v.issueSearchQuery)
			if v.issueNumber > 0 {
				a.fetchIssueDetail(ws.Root, v.issueNumber)
			}
			a.Toast("Refreshing issues…")
		}
	case "shift+g", "end":
		v.issueScroll += 10000
	case "home":
		v.issueScroll = 0
	case "j", "down":
		if v.issueFocusList {
			v.issueListManualScroll = false
			if v.issueListIdx+1 < len(lc.items) {
				v.issueListIdx++
				a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			}
		} else {
			v.issueScroll++
		}
	case "k", "up":
		if v.issueFocusList {
			v.issueListManualScroll = false
			if v.issueListIdx > 0 {
				v.issueListIdx--
				a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			}
		} else {
			v.issueScroll = max(0, v.issueScroll-1)
		}
	case "pagedown", "ctrl+d":
		if !v.issueFocusList {
			v.issueScroll += 12
		} else if len(lc.items) > 0 {
			v.issueListManualScroll = false
			v.issueListIdx = min(len(lc.items)-1, v.issueListIdx+8)
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "pageup", "ctrl+u":
		if !v.issueFocusList {
			v.issueScroll = max(0, v.issueScroll-12)
		} else if len(lc.items) > 0 {
			v.issueListManualScroll = false
			v.issueListIdx = max(0, v.issueListIdx-8)
			a.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "m":
		if !lc.loading && len(lc.items) >= lc.limit {
			a.fetchIssueList(ws.Root, curState, lc.limit+issuePageSize, v.issueSearchQuery)
		}
	case "w":
		a.openIssueInBrowserAsync(ws.Root, v.issueNumber)
	case "n", "shift+n":
		if len(lc.items) == 0 {
			return
		}
		step := 1
		if name == "shift+n" || e.Str() == "N" {
			step = -1
		}
		idx := -1
		for i, s := range lc.items {
			if s.Number == v.issueNumber {
				idx = i
			}
		}
		next := (idx + step + len(lc.items)) % len(lc.items)
		if idx < 0 && step < 0 {
			next = len(lc.items) - 1
		}
		v.issueListIdx = next
		a.selectIssue(ws, v, lc.items[next].Number)
	}
}
