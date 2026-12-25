package clientapp

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// Draw renders the Git view header and active sub-tab into r.
func (v *gitView) Draw(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.Lock()
	v.diffBodyH = max(1, r.H-2)
	tab := v.activeTabLocked()
	st := v.status
	diff := v.diff
	diffScroll := v.diffScroll
	br := v.branches
	lg := v.commits
	wt := v.worktrees
	sel := v.selectedIdx
	v.mu.Unlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	branchLabel := st.Branch
	if branchLabel == "" {
		branchLabel = "(detached)"
	}
	tabStrip := func(name, label string) string {
		if tab == name {
			return "[" + label + "]"
		}
		return label
	}
	hdr := fmt.Sprintf("Git (%s ↑%d ↓%d) · %s %s %s %s — Tab:sub-tab  r:refresh",
		branchLabel, st.Ahead, st.Behind,
		tabStrip(gitTabStatus, "Status"),
		tabStrip(gitTabBranches, "Branches"),
		tabStrip(gitTabLog, "Log"),
		tabStrip(gitTabWorktrees, "Worktrees"),
	)
	drawClippedText(scr, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	body := Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	switch tab {
	case gitTabStatus:
		drawGitStatusTab(scr, body, st, diff, diffScroll, sel, th)
	case gitTabBranches:
		drawGitBranchesTab(scr, body, br, sel, th)
	case gitTabLog:
		drawGitLogTab(scr, body, lg, sel, th)
	case gitTabWorktrees:
		drawGitWorktreesTab(scr, body, wt, sel, th)
	}
}

func listWindow(total, sel, height int) int {
	if total <= height || height <= 0 {
		return 0
	}
	start := max(0, sel-height/2)
	if start+height > total {
		start = max(0, total-height)
	}
	return start
}

func drawGitStatusTab(scr tcell.Screen, r Rect, st appport.GitStatusResult, diff appport.GitDiffResult, diffScroll, sel int, th Theme) {
	listW := max(24, r.W*36/100)
	if r.W < 54 {
		listW = r.W
	}
	y := r.Y
	if len(st.Files) == 0 {
		drawClippedText(scr, r.X, y, listW, "(working tree clean)", th.Success)
	} else {
		start := listWindow(len(st.Files), sel, r.H)
		for i := start; i < len(st.Files) && y < r.Y+r.H; i++ {
			f := st.Files[i]
			mark, style := "  ", th.Base
			if i == sel {
				mark, style = "> ", th.Selected
			}
			badge := "[M]"
			switch {
			case f.Conflicted:
				badge = "[!]"
			case f.Untracked:
				badge = "[?]"
			case f.Staged && f.Changed:
				badge = "[SM]"
			case f.Staged:
				badge = "[S]"
			}
			drawClippedText(scr, r.X, y, listW, fmt.Sprintf("%s%s %s", mark, badge, f.Path), style)
			y++
		}
	}
	if r.W < 54 {
		return
	}
	for sepY := r.Y; sepY < r.Y+r.H; sepY++ {
		scr.Put(r.X+listW, sepY, "│", th.Divider)
	}
	dx, dw, dy := r.X+listW+1, r.W-listW-1, r.Y
	if diff.Path == "" || diff.Diff == "" {
		drawClippedText(scr, dx, dy, dw, "(select a changed file to inspect diff)", th.Muted)
		return
	}
	scope := "unstaged"
	if diff.Staged {
		scope = "staged"
	}
	drawClippedText(scr, dx, dy, dw, fmt.Sprintf("Diff: %s (%s)", diff.Path, scope), th.TitleActive)
	dy++
	lines := strings.Split(diff.Diff, "\n")
	for i := diffScroll; i < len(lines) && dy < r.Y+r.H; i++ {
		ln := lines[i]
		style := th.DiffCtx
		if strings.HasPrefix(ln, "@@") {
			style = th.DiffHunk
		} else if strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++") {
			style = th.DiffAdd
		} else if strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---") {
			style = th.DiffDel
		}
		drawClippedText(scr, dx, dy, dw, ln, style)
		dy++
	}
}

func drawGitBranchesTab(scr tcell.Screen, r Rect, br appport.GitBranchesResult, sel int, th Theme) {
	if len(br.Branches) == 0 {
		drawClippedText(scr, r.X, r.Y, r.W, "(no branches)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(br.Branches), sel, r.H); i < len(br.Branches) && y < r.Y+r.H; i++ {
		b := br.Branches[i]
		mark, st, cur, tag := "  ", th.Base, " ", ""
		if i == sel {
			mark, st = "> ", th.Selected
		} else if b.Current {
			st = th.Success
		}
		if b.Current {
			cur = "*"
		}
		if b.Remote {
			tag = " [remote]"
		}
		drawClippedText(scr, r.X, y, r.W, fmt.Sprintf("%s%s %s%s · %s %s", mark, cur, b.Name, tag, b.Hash, b.Subject), st)
		y++
	}
}

func drawGitLogTab(scr tcell.Screen, r Rect, lg appport.GitLogResult, sel int, th Theme) {
	if len(lg.Commits) == 0 {
		drawClippedText(scr, r.X, r.Y, r.W, "(no commits)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(lg.Commits), sel, r.H); i < len(lg.Commits) && y < r.Y+r.H; i++ {
		c := lg.Commits[i]
		mark, st, refs := "  ", th.Base, ""
		if i == sel {
			mark, st = "> ", th.Selected
		}
		if c.Refs != "" {
			refs = " (" + c.Refs + ")"
		}
		drawClippedText(scr, r.X, y, r.W, fmt.Sprintf("%s%s%s · %s · %s — %s", mark, c.Hash, refs, c.Age, c.Author, c.Subject), st)
		y++
	}
}

func drawGitWorktreesTab(scr tcell.Screen, r Rect, wt appport.WorktreeListResult, sel int, th Theme) {
	if len(wt.Worktrees) == 0 {
		drawClippedText(scr, r.X, r.Y, r.W, "(no worktrees)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(wt.Worktrees), sel, r.H); i < len(wt.Worktrees) && y < r.Y+r.H; i++ {
		w := wt.Worktrees[i]
		mark, st, kind, wsTag := "  ", th.Base, "[wt]", ""
		if i == sel {
			mark, st = "> ", th.Selected
		}
		if w.IsMain {
			kind = "[main]"
		}
		if w.WorkspaceRef != "" {
			wsTag = " (" + w.WorkspaceRef + ")"
		}
		drawClippedText(scr, r.X, y, r.W, fmt.Sprintf("%s%s%s %s — %s", mark, kind, wsTag, w.Branch, w.Path), st)
		y++
	}
}
