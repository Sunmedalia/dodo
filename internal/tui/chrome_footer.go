package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// workspaceBadge picks the single most important live status glyph for a workspace row.
func (a *App) workspaceBadge(st core.WorkspaceStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case st.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), st.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case st.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case st.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), st.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.workspaceHasUnreadDone(st):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case st.ReviewFiles > 0:
		return fmt.Sprintf("%s%d", pick("Δ", "D"), st.ReviewFiles), rowSt.Foreground(a.palette.Info)
	default:
		return "", rowSt
	}
}

// drawBottomBar renders Menu and active focus on the left, transient prefix/toast
// notifications in the middle when active, and branch + tab pickers on the right.
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	vs := a.currentView()
	ws := vs.WS
	stats := a.frameGlobalStats()
	// Both Diff controls open the current client's workspace.
	pendingReviews := 0
	for _, status := range a.frameWorkspaceStatuses() {
		if status.WorkspaceID == vs.WSID {
			pendingReviews = status.ReviewFiles
			break
		}
	}
	muted := a.styles.Chrome.Foreground(a.palette.Muted)

	// Left block: unified Menu button and active focus pill.
	menuLabel := " Menu ▴ "
	if a.ascii {
		menuLabel = " Menu ^ "
	}
	if r.W < 42 {
		menuLabel = " ☰ "
		if a.ascii {
			menuLabel = " = "
		}
	}
	x := r.X
	mw := a.drawPill(x, r.Y, menuLabel, muted)
	menuRect := core.Rect{X: x, Y: r.Y, W: mw, H: 1}
	a.registerClick(menuRect, func() {
		a.openTopActionsDropdown(menuRect, ws, pendingReviews, stats.UnreadInbox)
	})
	x += mw

	if a.paneReturn.from > 0 || a.paneReturn.groupID != "" {
		label := fmt.Sprintf(" Back to p%d ", a.paneReturn.from)
		if r.W < 42 {
			label = " Back "
		}
		if a.paneReturn.groupID != "" {
			label = " Hide & return to group "
			if r.W < 60 {
				label = " Hide "
			}
		}
		bw := a.drawPill(x, r.Y, label, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, a.returnFromNotification)
		x += bw + 1
	}
	if (a.paneReturn.from == 0 && a.paneReturn.groupID == "") || r.W >= 42 {
		fw := a.drawPill(x, r.Y, " "+a.focusLabel()+" ", a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		x += fw + 1
	}
	if vs.SyncInput {
		sw := a.drawPill(x, r.Y, " SYNC ", a.styles.WarningPill)
		x += sw + 1
	}

	if a.activeTermLocked() {
		lockLabel := " LOCKED · Ctrl+Space g "
		if a.ascii {
			lockLabel = " LOCKED (Ctrl+Space g) "
		}
		lw := a.drawPill(x, r.Y, lockLabel, a.styles.WarningPill)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: lw, H: 1}, a.unlockAllTerminalLocks)
		x += lw + 1
	}

	// Right block: branch switcher (tabs live cleanly in the Top Bar without triple-duplication).
	rx := r.X + r.W
	minMiddle := 1
	activePfx := a.activePrefix()
	if activePfx != "" || a.toast != "" {
		minMiddle = 20
	}
	if ws != nil {
		if branch := a.workspaceQueryPort().WorkspaceBranch(ws); branch != "" {
			brMark := "⎇ "
			caret := " ▴"
			if a.ascii {
				brMark = "git:"
				caret = " ^"
			}
			syncSuffix := ""
			if rev := workspaceReviewPort(ws); rev != nil {
				if gst := rev.GitStatus(); gst.Ahead > 0 || gst.Behind > 0 {
					if a.ascii {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" +%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" -%d", gst.Behind)
						}
					} else {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" ↑%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" ↓%d", gst.Behind)
						}
					}
				}
			}
			maxBrW := min(34, rx-x-minMiddle-2)
			brFixedW := displayWidth(brMark) + displayWidth(syncSuffix) + displayWidth(caret)
			if maxBrW >= brFixedW+2 {
				brLabel := " " + brMark + a.fit(branch, maxBrW-brFixedW) + syncSuffix + caret + " "
				bw := displayWidth(brLabel)
				if rx-bw >= x+minMiddle {
					rx -= bw
					a.drawPill(rx, r.Y, brLabel, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
					branchRect := core.Rect{X: rx, Y: r.Y, W: bw, H: 1}
					a.registerClick(branchRect, func() { a.gitCtrl.openBranchDropdown(branchRect) })
				}
			}
		}
	}

	avail := max(0, rx-x-1)
	if activePfx != "" {
		var msg string
		if a.activeTermLocked() {
			msg = fmt.Sprintf("Locked Prefix (%s): g Unlock · Ctrl+Space Send ^@ · Esc Cancel", activePfx)
		} else if activePfx == "ctrl+space" {
			msg = "Prefix: g Lock · Ctrl+Space Send ^@ · m Projects · a Agent · t Term · d Diff · f Files · z Zoom · , . Tab · + New Tab · & Close Tab · c New Workspace · x Close · hjkl Nav · 1-9 Workspace"
		} else {
			msg = fmt.Sprintf("Prefix (%s): Esc Cancel", activePfx)
		}
		a.put(x, r.Y, avail, a.fit(a.cleanASCII(msg), avail), a.styles.Chrome.Foreground(a.palette.Warning).Bold(true))
		return
	}
	if a.toast != "" && avail > 0 {
		toastSt := a.styles.Chrome.Foreground(a.palette.Info).Bold(true)
		icon := ""
		switch a.toastLevel {
		case ToastError:
			toastSt = a.styles.Chrome.Foreground(a.palette.Danger).Bold(true)
			icon = a.crossGlyph() + " "
		case ToastWarn:
			toastSt = a.styles.Chrome.Foreground(a.palette.Warning).Bold(true)
			icon = a.warnGlyph() + " "
		case ToastSuccess:
			toastSt = a.styles.Chrome.Foreground(a.palette.Success).Bold(true)
			icon = a.checkGlyph() + " "
		}
		txt := a.cleanASCII(a.toast)
		if icon != "" && !strings.HasPrefix(txt, icon) && !strings.HasPrefix(txt, "!") && !strings.HasPrefix(txt, "x ") && !strings.HasPrefix(txt, "ok ") && !strings.HasPrefix(txt, "⚠") && !strings.HasPrefix(txt, "✕") && !strings.HasPrefix(txt, "✓") {
			txt = icon + txt
		}
		drawn := a.fit(txt, avail)
		dw := a.put(x, r.Y, avail, drawn, toastSt)
		if dw > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: dw, H: 1}, a.openToastHistoryModal)
		}
		return
	}
	if a.settingsCtrl.configWatchErr != "" && avail > 0 {
		msg := a.warnGlyph() + " Config error: " + a.cleanASCII(a.settingsCtrl.configWatchErr)
		w := a.put(x, r.Y, avail, a.fit(msg, avail), a.styles.Chrome.Foreground(a.palette.Danger).Bold(true))
		if w > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() { a.settingsCtrl.openConfigPane() })
		}
	}

	if a.settingsCtrl.configWatchErr != "" {
		return
	}
	summary := func(label string, st tcell.Style, fn func(core.Rect), rfn func(core.Rect)) {
		width := displayWidth(label)
		if width > avail {
			return
		}
		a.put(x, r.Y, width, label, st)
		rect := core.Rect{X: x, Y: r.Y, W: width, H: 1}
		if fn != nil {
			a.registerClick(rect, func() { fn(rect) })
		}
		if rfn != nil {
			a.registerRightClick(rect, func() { rfn(rect) })
		}
		x += width + 2
		avail -= width + 2
	}
	if pendingReviews > 0 {
		mark := "Δ"
		if a.ascii {
			mark = "D"
		}
		label := fmt.Sprintf("%s%d change", mark, pendingReviews)
		if pendingReviews > 1 {
			label += "s"
		}
		summary(label, a.styles.Chrome.Foreground(a.palette.Info), func(core.Rect) { a.focusKind(core.PaneDiff); a.SyncFocusWithActivePane() }, nil)
	}
	if stats.PendingPermissions > 0 {
		summary(
			fmt.Sprintf("%d blocked", stats.PendingPermissions),
			a.styles.Chrome.Foreground(a.palette.Warning),
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("permission", &rect, false) },
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("permission", &rect, true) },
		)
	}
	if n := len(a.attention.unreadDone); n > 0 {
		summary(
			fmt.Sprintf("%d done", n),
			a.styles.Chrome.Foreground(a.palette.Success),
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("done", &rect, false) },
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("done", &rect, true) },
		)
	}
	if stats.RunningAgents > 0 {
		summary(
			fmt.Sprintf("%d active", stats.RunningAgents),
			a.styles.Chrome.Foreground(a.palette.Info),
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, false) },
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, true) },
		)
	}
}
