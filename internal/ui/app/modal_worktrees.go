package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type worktreeChangesSnapMsg struct {
	wsRef string
	wsID  int
	snap  appport.WorktreeSnapshotResult
	err   error
}

type worktreeRemovedMsg struct {
	wsRef string
	wsID  int
	title string
	err   error
}

type opsTodosLoadedMsg struct {
	snaps []appport.ProjectTodoSnapshot
	err   error
}

// --- New Workspace / Close & Safe Worktree Removal ---

func (m *WorkbenchModel) openNewWorkspaceForm(defaultWorktree bool) {
	modeIdx := 0
	if defaultWorktree {
		modeIdx = 1
	}
	m.formModal.Open("New Workspace", "Create", []kit.FormField{
		{ID: "title", Label: "Name", Kind: kit.FieldText, Placeholder: "feature-auth", Required: true},
		{ID: "mode", Label: "Type", Kind: kit.FieldSelect, Options: []string{"Shared Workspace", "Git Worktree"}, OptionIdx: modeIdx},
		{ID: "branch", Label: "Branch (worktree)", Kind: kit.FieldText, Placeholder: "leave blank to use name"},
	}, formNewWorkspace)
	m.prefixArmed = false
	m.overlay = overlayForm
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func (m *WorkbenchModel) requestCloseWorkspace(ws appport.WorkspaceInfo) runtime.Cmd {
	wsRef := ws.Ref
	if wsRef == "" && ws.ID > 0 {
		wsRef = fmt.Sprintf("w%d", ws.ID)
	}
	title := ws.Title
	if title == "" {
		title = wsRef
	}
	isLast := len(m.store.Snapshot.Workspaces) <= 1
	var opts []kit.ConfirmOption
	if isLast {
		opts = append(opts,
			kit.ConfirmOption{ID: "close_reset", Key: "r", Label: "Close & reset workspace", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "close_quit", Key: "q", Label: "Close & quit dodo", Tone: kit.ToneError},
		)
	} else {
		opts = append(opts, kit.ConfirmOption{ID: "close", Key: "c", Label: "Close Space", Tone: kit.ToneWarning, Primary: true})
	}
	details := []string{}
	if ws.Root != "" {
		details = append(details, "Path: "+ws.Root)
	}
	if ws.IsWorktree {
		wtKey := "r"
		if isLast {
			wtKey = "w"
		}
		opts = append(opts, kit.ConfirmOption{ID: "close_remove_wt", Key: wtKey, Label: "Close & Remove Worktree", Tone: kit.ToneError})
		details = append(details, "Git worktree branch: "+ws.Branch)
	}
	opts = append(opts, kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral})
	m.confirmModal.Open(
		"Close Workspace?",
		fmt.Sprintf("Close workspace %q?", title),
		details,
		confirmPayload{kind: confirmCloseWorkspace, wsRef: wsRef, wsID: ws.ID, isWorktree: ws.IsWorktree, wsRoot: ws.Root},
		opts...,
	)
	m.overlay = overlayConfirm
	if ws.IsWorktree {
		return m.snapshotWorktreeChangesCmd(wsRef, ws.ID)
	}
	return nil
}

func (m *WorkbenchModel) snapshotWorktreeChangesCmd(wsRef string, wsID int) runtime.Cmd {
	gitPort := m.opts.Client.Git
	if gitPort == nil {
		return nil
	}
	safety, ok := gitPort.(appport.WorktreeSafetyPort)
	if !ok {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		snap, err := safety.SnapshotWorktreeChanges(ctx, appport.GitTargetRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
		})
		return worktreeChangesSnapMsg{wsRef: wsRef, wsID: wsID, snap: snap, err: err}
	}
}

func formatWorktreeChangeDetails(snap appport.WorktreeSnapshotResult) []string {
	if snap.Clean || len(snap.Changes) == 0 {
		return []string{"Worktree is clean."}
	}
	lines := []string{
		fmt.Sprintf("DIRTY WORKTREE — %d uncommitted change(s):", len(snap.Changes)),
	}
	limit := min(6, len(snap.Changes))
	for i := 0; i < limit; i++ {
		ch := snap.Changes[i]
		st := strings.TrimSpace(ch.Status)
		if st == "" {
			st = "M"
		}
		lines = append(lines, fmt.Sprintf("  %s %s", st, ch.Path))
	}
	if len(snap.Changes) > limit {
		lines = append(lines, fmt.Sprintf("  … and %d more", len(snap.Changes)-limit))
	}
	return lines
}

func (m *WorkbenchModel) applyWorktreeSnapshotToConfirm(ev worktreeChangesSnapMsg) {
	if m.overlay != overlayConfirm || m.confirmModal == nil {
		return
	}
	payload, ok := m.confirmModal.Data.(confirmPayload)
	if !ok || (payload.kind != confirmCloseWorkspace && payload.kind != confirmRemoveWorktreeDirect) || payload.wsRef != ev.wsRef {
		return
	}
	if ev.err != nil {
		base := []string{}
		if payload.wsRoot != "" {
			base = append(base, "Path: "+payload.wsRoot)
		}
		base = append(base, "⚠ Unable to inspect uncommitted changes: "+ev.err.Error())
		m.confirmModal.Details = base
		for i := range m.confirmModal.Options {
			if m.confirmModal.Options[i].ID == "close_remove_wt" {
				m.confirmModal.Options[i].Label = "Close & Remove Worktree (status unknown)"
			} else if m.confirmModal.Options[i].ID == "remove_wt" {
				m.confirmModal.Options[i].Label = "Remove Worktree (status unknown)"
			}
		}
		return
	}
	cp := ev.snap
	payload.snap = &cp
	m.confirmModal.Data = payload
	base := []string{}
	if payload.wsRoot != "" {
		base = append(base, "Path: "+payload.wsRoot)
	}
	base = append(base, formatWorktreeChangeDetails(cp)...)
	m.confirmModal.Details = base
	if !cp.Clean {
		for i := range m.confirmModal.Options {
			if m.confirmModal.Options[i].ID == "close_remove_wt" {
				m.confirmModal.Options[i].Label = "Close & Force-Remove Worktree"
			} else if m.confirmModal.Options[i].ID == "remove_wt" {
				m.confirmModal.Options[i].Label = "Force-Remove Worktree"
			}
		}
	}
}

func (m *WorkbenchModel) removeWorktreeSafelyCmd(wsRef string, wsID int, title string, snap *appport.WorktreeSnapshotResult, force bool) runtime.Cmd {
	gitPort := m.opts.Client.Git
	if gitPort == nil {
		return store.KillWorkspaceCmd(m.opts.Client, wsRef, true)
	}
	return func(ctx context.Context) runtime.Msg {
		_, err := gitPort.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{
			Target:    wsRef,
			Force:     force || (snap != nil && !snap.Clean),
			Confirmed: snap,
		})
		return worktreeRemovedMsg{wsRef: wsRef, wsID: wsID, title: title, err: err}
	}
}

func (m *WorkbenchModel) handleWorktreeRemovedMsg(ev worktreeRemovedMsg) runtime.Cmd {
	if ev.err != nil {
		var changed *appport.WorktreeChangedError
		if errors.As(ev.err, &changed) {
			cp := changed.Current
			// Do not hijack an unrelated active overlay opened while removal was in flight.
			if m.overlay != overlayNone && m.overlay != overlayConfirm && !(m.overlay == overlayOps && m.ops.kind == opsWorktrees) {
				return m.pushToast(kit.ToastWarning, "Worktree", "Worktree changed before removal — retry from Worktrees dashboard")
			}
			details := formatWorktreeChangeDetails(cp)
			title := "Worktree Changed — Force-Remove?"
			msg := "Uncommitted changes detected in " + nonEmptyStr(ev.title, ev.wsRef) + ". Force-remove anyway?"
			optLabel := "Force-Remove Worktree"
			if cp.Clean {
				title = "Worktree State Changed — Remove?"
				msg = "Worktree " + nonEmptyStr(ev.title, ev.wsRef) + " is now clean. Proceed with removal?"
				optLabel = "Remove Worktree"
			}
			m.confirmModal.Open(
				title,
				msg,
				details,
				confirmPayload{kind: confirmForceRemoveWorktree, wsRef: ev.wsRef, wsID: ev.wsID, isWorktree: true, wsRoot: ev.title, snap: &cp},
				kit.ConfirmOption{ID: "force_remove_wt", Key: "y", Label: optLabel, Tone: kit.ToneError, Primary: true},
				kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
			)
			m.overlay = overlayConfirm
			return nil
		}
		return m.pushToast(kit.ToastError, "Worktree", ev.err.Error())
	}
	cmds := []runtime.Cmd{
		m.pushToast(kit.ToastSuccess, "Worktree", "Removed worktree "+nonEmptyStr(ev.title, ev.wsRef)),
		store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()),
	}
	if m.overlay == overlayOps && m.ops.kind == opsWorktrees {
		cmds = append(cmds, m.loadOpsWorktreesCmd())
	}
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) executeWorktreeConfirmResult(payload confirmPayload, res kit.ConfirmResult) (runtime.Cmd, bool) {
	switch payload.kind {
	case confirmCloseWorkspace:
		if res.OptionID == "close_quit" {
			return runtime.Quit("detach"), true
		}
		removeWT := res.OptionID == "close_remove_wt"
		if removeWT && m.opts.Client.Git != nil {
			return m.removeWorktreeSafelyCmd(payload.wsRef, payload.wsID, payload.wsRoot, payload.snap, payload.snap != nil && !payload.snap.Clean), true
		}
		return store.KillWorkspaceCmd(m.opts.Client, payload.wsRef, removeWT), true
	case confirmRemoveWorktreeDirect:
		if res.OptionID == "remove_wt" {
			return m.removeWorktreeSafelyCmd(payload.wsRef, payload.wsID, payload.wsRoot, payload.snap, payload.snap != nil && !payload.snap.Clean), true
		}
		return nil, true
	case confirmForceRemoveWorktree:
		if res.OptionID == "force_remove_wt" {
			force := payload.snap == nil || !payload.snap.Clean
			return m.removeWorktreeSafelyCmd(payload.wsRef, payload.wsID, payload.wsRoot, payload.snap, force), true
		}
		return nil, true
	}
	return nil, false
}

// --- Worktrees & Ports Dashboard (opsWorktrees) ---

func (m *WorkbenchModel) loadOpsWorktreesCmd() runtime.Cmd {
	gitPort := m.opts.Client.Git
	scPort := m.opts.Client.Scripts
	wsRef := m.activeWorkspaceRef()
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	return func(ctx context.Context) runtime.Msg {
		if gitPort == nil {
			return opsWorktreesLoadedMsg{err: fmt.Errorf("git port unavailable")}
		}
		var psList []appport.WorkspacePSInfo
		seenRoots := make(map[string]struct{})
		if safety, ok := gitPort.(appport.WorktreeSafetyPort); ok {
			if psRes, err := safety.WorkspacePS(ctx, true, true); err == nil {
				for _, ws := range psRes.Workspaces {
					psList = append(psList, ws)
					if r := strings.TrimSpace(ws.Root); r != "" {
						seenRoots[filepath.Clean(r)] = struct{}{}
					}
				}
			}
		}
		wtRes, err := gitPort.ListWorktrees(ctx, appport.GitTargetRequest{Workspace: wsRef, WorkspaceID: wsID})
		if err != nil && len(psList) == 0 {
			return opsWorktreesLoadedMsg{err: err}
		}
		var ports []appport.PortInfo
		if len(psList) == 0 && scPort != nil {
			if pRes, pErr := scPort.ListPorts(ctx, wsRef); pErr == nil {
				ports = pRes.Ports
			}
		}
		for _, wt := range wtRes.Worktrees {
			cleanRoot := ""
			if wt.Path != "" {
				cleanRoot = filepath.Clean(wt.Path)
			}
			if _, dup := seenRoots[cleanRoot]; dup {
				continue
			}
			psList = append(psList, appport.WorkspacePSInfo{
				Ref:      nonEmptyStr(wt.WorkspaceRef, wt.Path),
				ID:       wt.WorkspaceID,
				Title:    nonEmptyStr(wt.Branch, filepath.Base(wt.Path)),
				Worktree: !wt.IsMain,
				Root:     wt.Path,
				Branch:   wt.Branch,
			})
		}
		return opsWorktreesLoadedMsg{worktrees: wtRes.Worktrees, psRows: psList, ports: ports}
	}
}

func (m *WorkbenchModel) filteredWorktreeRows() []appport.WorkspacePSInfo {
	q := strings.ToLower(strings.TrimSpace(m.ops.wtFilter))
	rows := m.ops.psRows
	if q == "" {
		return rows
	}
	var out []appport.WorkspacePSInfo
	for _, r := range rows {
		var portStrs []string
		for _, pt := range r.Ports {
			portStrs = append(portStrs, fmt.Sprintf(":%d", pt.Port))
		}
		hay := strings.ToLower(strings.Join([]string{
			r.Ref, r.Title, r.Branch, r.Root, r.AgentState, r.BlockSource, r.BlockSummary, strings.Join(portStrs, " "),
		}, " "))
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
}

func (m *WorkbenchModel) handleOpsWorktreesKeyEvent(ev *tcell.EventKey, name string) runtime.Cmd {
	if m.ops.wtFiltering {
		switch name {
		case "escape":
			m.ops.wtFiltering = false
			m.ops.wtFilter = ""
			m.ops.sel = 0
		case "enter":
			m.ops.wtFiltering = false
		case "backspace":
			if len(m.ops.wtFilter) > 0 {
				r := []rune(m.ops.wtFilter)
				m.ops.wtFilter = string(r[:len(r)-1])
				m.ops.sel = 0
			} else {
				m.ops.wtFiltering = false
			}
		case "space":
			m.ops.wtFilter += " "
			m.ops.sel = 0
		default:
			if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
				m.ops.wtFilter += ev.Str()
				m.ops.sel = 0
			}
		}
		return nil
	}

	rows := m.filteredWorktreeRows()
	switch name {
	case "/":
		m.ops.wtFiltering = true
	case "j", "down":
		if m.ops.sel < len(rows)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "pagedown":
		if len(rows) > 0 {
			m.ops.sel = min(len(rows)-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
	case "n":
		m.closeOverlay()
		m.openNewWorkspaceForm(true)
	case "r", "ctrl+r":
		m.ops.loading = true
		return m.loadOpsWorktreesCmd()
	case "x", "d":
		if m.ops.sel >= 0 && m.ops.sel < len(rows) {
			row := rows[m.ops.sel]
			target := row.Ref
			if target == "" {
				target = row.Root
			}
			if !row.Worktree {
				return m.pushToast(kit.ToastWarning, "Worktree", "Cannot remove main repository root")
			}
			m.ops.returnToOps = true
			m.confirmModal.Open(
				"Remove Worktree?",
				fmt.Sprintf("Remove worktree %q?", nonEmptyStr(row.Title, target)),
				[]string{"Path: " + row.Root},
				confirmPayload{kind: confirmRemoveWorktreeDirect, wsRef: target, wsID: row.ID, isWorktree: true, wsRoot: row.Root},
				kit.ConfirmOption{ID: "remove_wt", Key: "y", Label: "Remove Worktree", Tone: kit.ToneError, Primary: true},
				kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
			)
			m.overlay = overlayConfirm
			return m.snapshotWorktreeChangesCmd(target, row.ID)
		}
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(rows) {
			row := rows[m.ops.sel]
			m.closeOverlay()
			if row.BlockedPaneRef != "" {
				m.pendingFocusUID = row.BlockedPaneRef
			}
			var cmds []runtime.Cmd
			if row.ID > 0 {
				if ws := m.workspaceByID(row.ID); ws != nil {
					if cur := m.store.ActiveWorkspace(); cur == nil || cur.ID != ws.ID {
						cmds = append(cmds, m.switchToWorkspace(*ws))
					}
				} else {
					cmds = append(cmds, store.SwitchWorkspaceCmd(m.opts.Client, fmt.Sprintf("w%d", row.ID)))
				}
			} else if row.Ref != "" && !strings.Contains(row.Ref, "/") {
				cmds = append(cmds, store.SwitchWorkspaceCmd(m.opts.Client, row.Ref))
			}
			if row.BlockedPaneRef != "" {
				if cmd := m.focusPaneByTarget(row.BlockedPaneRef); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			return runtime.Batch(cmds...)
		}
	}
	return nil
}

func (m *WorkbenchModel) renderOpsWorktreesScreen(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	y := rect.Y
	h := rect.H
	if (m.ops.wtFiltering || m.ops.wtFilter != "") && h >= 2 {
		bar := "/ " + m.ops.wtFilter
		if m.ops.wtFiltering {
			bar += "▏"
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), bar, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		y++
		h--
	}
	rows := m.filteredWorktreeRows()
	if len(rows) == 0 {
		msg := "No workspaces or Git worktrees found. Press 'n' to create one."
		if m.ops.wtFilter != "" {
			msg = fmt.Sprintf("No workspaces matching %q.", m.ops.wtFilter)
		}
		c.DrawTextEllipsis(rect.X+1, y+1, max(1, rect.W-2), msg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel >= len(rows) {
		m.ops.sel = len(rows) - 1
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	wtViewH := h
	if len(m.ops.wtPorts) > 0 && h > 5 {
		wtViewH = max(2, h-min(len(m.ops.wtPorts)+2, h/2))
	}
	start := opsListWindowStart(m.ops.sel, len(rows), wtViewH)
	drawn := 0
	for i := start; i < len(rows) && drawn < wtViewH; i++ {
		ws := rows[i]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if i == m.ops.sel {
			st = th.SelectionStyle()
		}
		ry := y + drawn
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, i)

		head := nonEmptyStr(ws.Ref, filepath.Base(ws.Root))
		if ws.Title != "" && ws.Title != ws.Ref {
			head += " " + ws.Title
		}
		if ws.Active {
			head += " *"
		}
		var parts []string
		parts = append(parts, head)

		switch ws.AgentState {
		case "blocked":
			if ws.BlockSource != "" {
				parts = append(parts, fmt.Sprintf("⚠ blocked(%s)", ws.BlockSource))
			} else {
				parts = append(parts, "⚠ blocked")
			}
		case "error":
			parts = append(parts, "✕ error")
		case "running":
			parts = append(parts, fmt.Sprintf("◐ %d running", max(1, ws.RunningAgents)))
		default:
			if ws.ID > 0 {
				parts = append(parts, "● idle")
			}
		}
		if len(ws.Ports) > 0 {
			ps := make([]string, 0, len(ws.Ports))
			for _, pt := range ws.Ports {
				ps = append(ps, fmt.Sprintf(":%d", pt.Port))
			}
			parts = append(parts, strings.Join(ps, ","))
		}
		if ws.Branch != "" {
			br := "⎇ " + ws.Branch
			if ws.Ahead > 0 || ws.Behind > 0 {
				br += fmt.Sprintf(" ↑%d ↓%d", ws.Ahead, ws.Behind)
			}
			parts = append(parts, br)
		}
		if ws.Dirty {
			parts = append(parts, fmt.Sprintf("±%d dirty", ws.DirtyFiles))
		}
		if ws.MergeConflicts {
			parts = append(parts, "!conflict")
		}
		if ws.PendingReviews > 0 {
			parts = append(parts, fmt.Sprintf("Δ%d review", ws.PendingReviews))
		}
		c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), strings.Join(parts, " · "), st)
		drawn++
		var subParts []string
		if ws.SetupState != "" && ws.SetupState != "ok" {
			subParts = append(subParts, "setup:"+ws.SetupState)
		}
		if s := strings.TrimSpace(ws.BlockSummary); s != "" {
			subParts = append(subParts, s)
		} else if ws.Worktree && ws.Root != "" {
			subParts = append(subParts, ws.Root)
		}
		if len(subParts) > 0 && drawn < wtViewH {
			subSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if i == m.ops.sel {
				subSt = st
			}
			subRect := layout.Rect{X: rect.X, Y: y + drawn, W: rect.W, H: 1}
			c.Fill(subRect, ' ', subSt)
			m.addOpsRowHit(hm, subRect, i)
			c.DrawTextEllipsis(rect.X+4, y+drawn, max(1, rect.W-5), strings.Join(subParts, " · "), subSt)
			drawn++
		}
	}
	row := drawn
	if len(m.ops.wtPorts) > 0 && row+2 < h {
		row++
		c.DrawTextEllipsis(rect.X+1, y+row, max(1, rect.W-2), "Listening Ports:", tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		row++
		for _, pt := range m.ops.wtPorts {
			if row >= h {
				break
			}
			line := fmt.Sprintf("  :%d  %s  %s", pt.Port, pt.Process, pt.URL)
			c.DrawTextEllipsis(rect.X+1, y+row, max(1, rect.W-2), line, tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg))
			row++
		}
	}
}
