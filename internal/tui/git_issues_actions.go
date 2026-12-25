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

func (c *gitController) confirmToggleIssueState(ws *core.Workspace, iss *gitservice.Issue) {
	a := c.a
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
	root := workspaceRootOf(a, ws)
	num := iss.Number
	backend := a.gitIssuePort()
	a.modalCtrl.openConfirmModal(title, iss.Title, btn, func() {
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
				c.invalidateAllIssueState(root)
				if closing {
					a.ToastSuccess(fmt.Sprintf("Closed issue #%d", num))
				} else {
					a.ToastSuccess(fmt.Sprintf("Reopened issue #%d", num))
				}
			})
		})
	})
}

func (c *gitController) openIssueInBrowserAsync(root string, number int) {
	a := c.a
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

func (c *gitController) sendIssueToAgent(iss *gitservice.Issue) {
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
	c.prefillAgentComposer(sb.String(), fmt.Sprintf("Loaded Issue #%d into Agent composer", iss.Number))
}

func (c *gitController) openIssueByNumberModal(ws *core.Workspace, v *diffPaneView) {
	a := c.a
	a.modalCtrl.openModal(&Modal{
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
			c.selectIssue(ws, v, n)
		},
	})
}

func (c *gitController) handleIssuesKey(ws *core.Workspace, v *diffPaneView, e *tcell.EventKey, name string) {
	a := c.a
	root := workspaceRootOf(a, ws)
	st := c.issueStateFor(root)
	curState := gitservice.NormalizeIssueState(v.issueState)
	lc := st.listFor(curState)

	if v.issueSearchOn {
		switch name {
		case "escape":
			v.issueSearchOn = false
			v.issueSearchQuery = ""
			v.issueSearchInput.Clear()
			c.fetchIssueList(root, curState, lc.limit, "")
		case "enter":
			v.issueSearchOn = false
			v.issueSearchQuery = strings.TrimSpace(v.issueSearchInput.Value())
			v.issueListIdx = 0
			v.issueListScroll = 0
			c.fetchIssueList(root, curState, lc.limit, v.issueSearchQuery)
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
			a.diffCtrl.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "2":
			a.diffCtrl.setWorkbenchTab(ws, v, gitTabHistory)
			return
		case "3", "p":
			a.diffCtrl.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "4":
			return
		case "[":
			a.diffCtrl.setWorkbenchTab(ws, v, gitTabPRs)
			return
		case "]":
			a.diffCtrl.setWorkbenchTab(ws, v, gitTabChanges)
			return
		case "#":
			c.openIssueByNumberModal(ws, v)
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
			c.switchIssueStateFilter(ws, v, issueStateTabs[nextIdx].state)
			return
		case "C":
			c.openCreateIssueModal(ws)
			return
		case "a":
			if activeIssue != nil {
				c.openCommentIssueModal(ws, activeIssue)
			}
			return
		case "X":
			if activeIssue != nil {
				c.confirmToggleIssueState(ws, activeIssue)
			}
			return
		case "A":
			if activeIssue != nil {
				c.sendIssueToAgent(activeIssue)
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
			c.fetchIssueList(root, curState, lc.limit, "")
			return
		}
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabChanges)
	case "i":
		a.diffCtrl.setWorkbenchTab(ws, v, gitTabChanges)
	case "tab":
		v.issueFocusList = !v.issueFocusList
	case "h", "left":
		v.issueFocusList = true
	case "l", "right":
		v.issueFocusList = false
	case "enter":
		if v.issueFocusList && v.issueListIdx >= 0 && v.issueListIdx < len(lc.items) {
			c.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			v.issueFocusList = false
		}
	case "g":
		if e.Str() == "G" {
			v.issueScroll += 10000
		} else {
			c.fetchIssueList(root, curState, lc.limit, v.issueSearchQuery)
			if v.issueNumber > 0 {
				c.fetchIssueDetail(root, v.issueNumber)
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
				c.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
			}
		} else {
			v.issueScroll++
		}
	case "k", "up":
		if v.issueFocusList {
			v.issueListManualScroll = false
			if v.issueListIdx > 0 {
				v.issueListIdx--
				c.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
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
			c.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "pageup", "ctrl+u":
		if !v.issueFocusList {
			v.issueScroll = max(0, v.issueScroll-12)
		} else if len(lc.items) > 0 {
			v.issueListManualScroll = false
			v.issueListIdx = max(0, v.issueListIdx-8)
			c.selectIssue(ws, v, lc.items[v.issueListIdx].Number)
		}
	case "m":
		if !lc.loading && len(lc.items) >= lc.limit {
			c.fetchIssueList(root, curState, lc.limit+issuePageSize, v.issueSearchQuery)
		}
	case "w":
		c.openIssueInBrowserAsync(root, v.issueNumber)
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
		c.selectIssue(ws, v, lc.items[next].Number)
	}
}
