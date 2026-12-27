package app

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) configureOpsModalGeometry() {
	if m.ops.modal == nil {
		return
	}
	if m.ops.kind == opsProjects {
		rows := m.opsProjectRows()
		running, recent := 0, 0
		for _, p := range m.ops.projects {
			if p.Running {
				running++
			} else {
				recent++
			}
		}
		var subParts []string
		if running > 0 {
			subParts = append(subParts, fmt.Sprintf("%d running", running))
		}
		if recent > 0 {
			subParts = append(subParts, fmt.Sprintf("%d recent", recent))
		}
		m.ops.modal.Subtitle = strings.Join(subParts, " · ")
		m.ops.modal.Width = 0
		m.ops.modal.WidthPct = 58
		m.ops.modal.MinWidth = 50
		m.ops.modal.MaxWidth = 78
		// Compact height fitted to content: border(2) + footer(2) + filter(2) + rows + divider(1) + padding(1).
		desiredH := len(rows) + 8
		if len(m.ops.projects) <= 1 && m.ops.projFilter == "" {
			desiredH += 2 // room for subtle tip line
		}
		m.ops.modal.Height = min(22, max(10, desiredH))
		m.ops.modal.MinHeight = 8
		m.ops.modal.MaxHeight = 24
		return
	}
	m.ops.modal.Subtitle = ""
	m.ops.modal.Width = 0
	m.ops.modal.Height = 0
	m.ops.modal.WidthPct = 82
	m.ops.modal.HeightPct = 78
	m.ops.modal.MinWidth = 32
	m.ops.modal.MinHeight = 8
	m.ops.modal.MaxWidth = 112
	m.ops.modal.MaxHeight = 36
}

func (m *WorkbenchModel) renderOpsModal(c *render.Canvas, hm *render.HitMap) {
	if m.ops.modal == nil {
		return
	}
	m.configureOpsModalGeometry()
	m.ops.modal.Render(c, hm, m.theme, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
		th := m.theme
		bg := th.PopupBG()
		fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		body.Fill(rect, ' ', fillSt)

		if m.ops.loading {
			body.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "Loading…", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			return
		}
		if m.ops.errText != "" {
			body.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "Error: "+m.ops.errText, tcell.StyleDefault.Foreground(th.Error).Background(bg))
			return
		}

		switch m.ops.kind {
		case opsTasks:
			m.renderOpsTasksScreen(body, hm, rect)
		case opsRestore:
			m.renderOpsRestoreBody(body, rect)
		case opsDiagnostics:
			m.renderOpsLinesBody(body, rect, m.formatDiagnosticsLines())
		case opsScripts:
			m.renderOpsScriptsBody(body, hm, rect)
		case opsProjects:
			m.renderOpsProjectsBody(body, hm, rect)
		case opsWorktrees:
			m.renderOpsWorktreesScreen(body, hm, rect)
		case opsTodos:
			m.renderOpsTodosScreen(body, hm, rect)
		case opsToasts:
			m.renderOpsToastsBody(body, hm, rect)
		}
	})
}

func (m *WorkbenchModel) addOpsRowHit(hm *render.HitMap, rect layout.Rect, idx int) {
	if hm == nil || m.ops.modal == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	hm.Add(render.HitTarget{
		Rect:   rect,
		Kind:   render.HitButton,
		ID:     fmt.Sprintf("ops:row:%d", idx),
		Index:  idx,
		ZIndex: m.ops.modal.BodyZIndex(),
	})
}

func (m *WorkbenchModel) renderOpsTasksBody(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	if m.ops.showDiff {
		lines := strings.Split(strings.ReplaceAll(m.ops.lastDiffText, "\r\n", "\n"), "\n")
		if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
			lines = []string{"(no diff output for this run)"}
		}
		m.renderOpsLinesBody(c, rect, lines)
		return
	}
	y0 := rect.Y
	availH := rect.H
	if (m.ops.tasksFiltering || m.ops.tasksFilter != "") && availH >= 2 {
		bar := "/ " + m.ops.tasksFilter
		if m.ops.tasksFiltering {
			bar += "▏"
		}
		c.DrawTextEllipsis(rect.X+1, y0, max(1, rect.W-2), bar, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		y0++
		availH--
	}
	entries := m.flatTaskEntries()
	if len(entries) == 0 {
		msg := "No orchestration runs active."
		if m.ops.tasksFilter != "" {
			msg = fmt.Sprintf("No runs or tasks matching %q.", m.ops.tasksFilter)
		}
		c.DrawTextEllipsis(rect.X+1, y0+1, max(1, rect.W-2), msg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	if m.ops.sel >= len(entries) {
		m.ops.sel = len(entries) - 1
	}
	start := opsListWindowStart(m.ops.sel, len(entries), availH)
	now := m.now()
	for row := 0; row < availH && start+row < len(entries); row++ {
		idx := start + row
		ent := entries[idx]
		sel := idx == m.ops.sel
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if sel {
			st = th.SelectionStyle()
		}
		y := y0 + row
		rowRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, idx)
		var line string
		if ent.task == nil {
			line = fmt.Sprintf("▸ RUN %s [%s] %s", ent.run.ID, ent.run.Status, ent.run.Title)
			if ent.run.Conflict != "" {
				line += "  ⚠ CONFLICT: " + ent.run.Conflict
			}
			if ent.run.Verification != nil {
				if ent.run.Verification.Passed {
					line += " · verified ✓"
				} else {
					line += " · verify ✗"
				}
			}
			st = st.Bold(true)
		} else {
			t := ent.task
			line = fmt.Sprintf("    • %s [%s] %s", t.ID, t.Status, t.Title)
			if t.Agent != "" {
				line += " (" + t.Agent + ")"
			}
			if el := taskElapsedStr(t, now); el != "" {
				line += " " + el
			}
			if t.Reason != "" {
				line += " · " + t.Reason
			}
			for _, g := range t.Gates {
				if g.Resolution == "" {
					line += "  ⚠ GATE: " + g.Question
				}
			}
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), line, st)
	}
}

func (m *WorkbenchModel) renderOpsRestoreBody(c *render.Canvas, rect layout.Rect) {
	st := m.ops.restore
	var lines []string
	if st.Path != "" {
		lines = append(lines, "Snapshot: "+st.Path)
	}
	if st.PauseAutoSave {
		lines = append(lines, "⚠ Auto-save is PAUSED to protect the saved snapshot. Choose [R] Restore, [K] Keep Intact, [b] Backup & Clear, or [u] Resume Overwrite.")
	}
	if st.SnapshotErrorKind != "" {
		lines = append(lines, "Snapshot error: "+st.SnapshotErrorKind)
	}
	migFrom := st.MigratedFrom
	migBackup := st.MigrationBackup
	if st.Report != nil {
		r := st.Report
		if migFrom == 0 {
			migFrom = r.MigratedFrom
		}
		if migBackup == "" {
			migBackup = r.MigrationBackup
		}
		lines = append(lines, fmt.Sprintf("Summary: %d succeeded · %d skipped · %d failed · %d verify-workers",
			r.Succeeded, r.Skipped, r.Failed, r.NeedsVerifyWorkers))
		if migFrom > 0 {
			mig := fmt.Sprintf("Migrated snapshot from v%d", migFrom)
			if migBackup != "" {
				mig += " (backup: " + migBackup + ")"
			}
			lines = append(lines, mig)
		}
		lines = append(lines, "")
		for _, it := range r.Items {
			line := fmt.Sprintf("[%s] %s — %s", strings.ToUpper(it.Status), it.Category, it.Label)
			if it.Detail != "" {
				line += " (" + it.Detail + ")"
			}
			lines = append(lines, line)
		}
	} else {
		if migFrom > 0 {
			mig := fmt.Sprintf("Migrated snapshot from v%d", migFrom)
			if migBackup != "" {
				mig += " (backup: " + migBackup + ")"
			}
			lines = append(lines, mig)
		}
		lines = append(lines, "No startup restore report recorded.")
	}
	if len(st.DisposalOptions) > 0 {
		lines = append(lines, "", "Snapshot guidance:")
		for i, opt := range st.DisposalOptions {
			lines = append(lines, fmt.Sprintf("  %d. %s", i+1, opt))
		}
	}
	lines = append(lines,
		"",
		"Actions:",
		"  [R] Restore Saved Snapshot Now",
		"  [K] Keep Snapshot Intact (Auto-Save Paused)",
		"  [b] Backup & Clear Snapshot, Resume Auto-Save",
		"  [u] Resume Auto-Save (Overwrite on Next Save)",
		"  [r] Retry Failed Items   [t] Open Tasks Verification",
	)
	m.renderOpsLinesBody(c, rect, lines)
}

func (m *WorkbenchModel) formatDiagnosticsLines() []string {
	d := m.ops.diag
	lines := []string{
		fmt.Sprintf("Version: %s  Build: %s  Daemon: %s", nonEmptyStr(d.Version, "dev"), nonEmptyStr(d.BuildID, "-"), nonEmptyStr(d.DaemonID, "standalone")),
		fmt.Sprintf("Project: %s  Workspaces: %d", nonEmptyStr(d.ProjectName, "-"), d.Workspaces),
		"",
		"── Session Persistence ──",
		fmt.Sprintf("Snapshot: %s", nonEmptyStr(d.Session.SnapshotPath, "(none)")),
		fmt.Sprintf("Auto-Save Paused: %v  Disposal Options: %d  Restore: %d ok / %d skipped / %d failed / %d verify-workers",
			d.Session.PauseAutoSave, d.Session.DisposalOptionsCount, d.Session.RestoreSucceeded, d.Session.RestoreSkipped, d.Session.RestoreFailed, d.Session.NeedsVerifyWorkers),
	}
	if !d.Session.LastSaveAt.IsZero() {
		lines = append(lines, "Last Save At: "+d.Session.LastSaveAt.Format("2006-01-02 15:04:05"))
	}
	if d.Session.LastSaveError != "" {
		lines = append(lines, "Last Save Error: "+d.Session.LastSaveError)
	}
	if d.Session.LastExitOperation != "" {
		lines = append(lines, "Last Exit Operation: "+d.Session.LastExitOperation)
	}
	if d.Session.LastExitError != "" {
		lines = append(lines, "Last Exit Error: "+d.Session.LastExitError)
	}
	if d.Session.LastExitHint != "" {
		lines = append(lines, "Last Exit Hint: "+d.Session.LastExitHint)
	}
	lines = append(lines,
		"",
		"── Event Bus ──",
		fmt.Sprintf("Seq: %d  Seq Gaps: %d  Daemon Changes: %d", d.Events.CurrentSeq, d.Events.SeqGapCount, d.Events.DaemonChangeCount),
		"",
		"── Inbox ──",
		fmt.Sprintf("Messages: %d  Unread: %d  Pending Retries: %d", d.Inbox.TotalMessages, d.Inbox.UnreadCount, len(d.Inbox.PendingScheduleRetries)),
	)
	if len(d.Inbox.PendingScheduleRetries) > 0 {
		lines = append(lines, "  Retry IDs: "+strings.Join(d.Inbox.PendingScheduleRetries, ", "))
	}
	lines = append(lines,
		"",
		"── Orchestration ──",
		fmt.Sprintf("Active Runs: %d  Pending Notices: %v  Blocked Tasks: %d", d.Orchestration.ActiveRuns, d.Orchestration.PendingNotices, len(d.Orchestration.BlockedTasks)),
	)
	if len(d.Orchestration.PausedIntegrations) > 0 {
		lines = append(lines, "Paused Integrations: "+strings.Join(d.Orchestration.PausedIntegrations, ", "))
	}
	if d.Orchestration.ReadError != "" {
		lines = append(lines, "Read Error: "+d.Orchestration.ReadError)
	}
	for _, bt := range d.Orchestration.BlockedTasks {
		lines = append(lines, fmt.Sprintf("  • %s/%s [%s] agent=%s gate=%s", bt.RunID, bt.TaskID, bt.Status, bt.Agent, bt.OpenGateID))
	}
	return lines
}

func (m *WorkbenchModel) renderOpsScriptsBody(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	nScripts := len(m.ops.scripts.Scripts)
	nPorts := len(m.ops.ports.Ports)
	total := nScripts + nPorts
	if total == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No scripts or listening ports discovered in active workspace.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	if m.ops.sel >= total {
		m.ops.sel = total - 1
	}

	y := rect.Y
	trustTag := "untrusted"
	if m.ops.scripts.WorkspaceTrusted {
		trustTag = "trusted ✓"
	}
	c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), fmt.Sprintf("Workspace: %s (%s)", nonEmptyStr(m.ops.scripts.WorkspaceRoot, "."), trustTag), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	y++
	availH := rect.Y + rect.H - y
	if availH <= 0 {
		return
	}

	start := opsListWindowStart(m.ops.sel, total, availH)
	for row := 0; row < availH && start+row < total; row++ {
		idx := start + row
		sel := idx == m.ops.sel
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if sel {
			st = th.SelectionStyle()
		}
		ry := y + row
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, idx)
		var line string
		if idx < nScripts {
			sc := m.ops.scripts.Scripts[idx]
			line = fmt.Sprintf("▸ [SCRIPT:%s] %s — %s", nonEmptyStr(sc.Source, "cfg"), sc.Name, sc.Cmd)
		} else {
			pt := m.ops.ports.Ports[idx-nScripts]
			line = fmt.Sprintf("● [PORT] :%d %s (%s) %s", pt.Port, pt.Process, pt.PaneTitle, pt.URL)
		}
		c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), line, st)
	}
}

func (m *WorkbenchModel) renderOpsLinesBody(c *render.Canvas, rect layout.Rect, lines []string) {
	th := m.theme
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	bodyW := max(1, rect.W-3)
	var wrapped []string
	for _, ln := range lines {
		if ln == "" {
			wrapped = append(wrapped, "")
			continue
		}
		wrapped = append(wrapped, render.WrapText(ln, bodyW)...)
	}
	maxOff := max(0, len(wrapped)-rect.H)
	if m.ops.scroll > maxOff {
		m.ops.scroll = maxOff
	}
	if m.ops.scroll < 0 {
		m.ops.scroll = 0
	}
	for r := 0; r < rect.H && m.ops.scroll+r < len(wrapped); r++ {
		c.DrawTextEllipsis(rect.X+1, rect.Y+r, bodyW, wrapped[m.ops.scroll+r], st)
	}
	if len(wrapped) > rect.H && rect.W > 2 {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: rect.H}
		c.DrawScrollbar(sbRect, len(wrapped), rect.H, m.ops.scroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg), tcell.StyleDefault.Foreground(th.Accent).Background(bg))
	}
}
