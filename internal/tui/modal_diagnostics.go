package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/server"
)

func formatDiagnosticsLines(d server.DiagnosticsSummary) []string {
	ver := strings.TrimSpace(d.Version)
	if ver == "" {
		ver = "unknown"
	}
	if d.BuildID != "" {
		ver += " (" + d.BuildID + ")"
	}
	lines := []string{
		fmt.Sprintf("Project: %s · Workspaces: %d · Version: %s", d.ProjectName, d.Workspaces, ver),
	}
	if d.DaemonID != "" {
		lines = append(lines, "Daemon: "+d.DaemonID)
	}
	lines = append(lines,
		"",
		"Session:",
		fmt.Sprintf("  Snapshot: %s", d.Session.SnapshotPath),
		fmt.Sprintf("  Auto-save paused: %v · Disposal options: %d", d.Session.PauseAutoSave, d.Session.DisposalOptionsCount),
		fmt.Sprintf("  Restore: succeeded=%d skipped=%d failed=%d needs_verify_workers=%d",
			d.Session.RestoreSucceeded, d.Session.RestoreSkipped, d.Session.RestoreFailed, d.Session.NeedsVerifyWorkers),
	)
	if !d.Session.LastSaveAt.IsZero() {
		lines = append(lines, "  Last save: "+d.Session.LastSaveAt.Format(time.RFC3339))
	}
	if d.Session.LastSaveError != "" {
		lines = append(lines, "  Last save error: "+d.Session.LastSaveError)
	}
	if d.Session.LastExitError != "" {
		lines = append(lines, fmt.Sprintf("  Last exit error [%s]: %s", d.Session.LastExitOperation, d.Session.LastExitError))
	}
	lines = append(lines,
		"",
		fmt.Sprintf("Events: seq=%d · seq_gaps=%d · daemon_changes=%d",
			d.Events.CurrentSeq, d.Events.SeqGapCount, d.Events.DaemonChangeCount),
		fmt.Sprintf("Inbox: total=%d · unread=%d · pending_schedule_retries=%d",
			d.Inbox.TotalMessages, d.Inbox.UnreadCount, len(d.Inbox.PendingScheduleRetries)),
	)
	if len(d.Inbox.PendingScheduleRetries) > 0 {
		lines = append(lines, "  Pending retries: "+strings.Join(d.Inbox.PendingScheduleRetries, ", "))
	}
	lines = append(lines,
		"",
		fmt.Sprintf("Orchestration: active_runs=%d · pending_notices=%v · paused_integrations=%d · blocked_tasks=%d",
			d.Orchestration.ActiveRuns, d.Orchestration.PendingNotices, len(d.Orchestration.PausedIntegrations), len(d.Orchestration.BlockedTasks)),
	)
	if d.Orchestration.ReadError != "" {
		lines = append(lines, "  Read error: "+d.Orchestration.ReadError)
	}
	for _, bt := range d.Orchestration.BlockedTasks {
		entry := fmt.Sprintf("  • %s/%s [%s]", bt.RunID, bt.TaskID, bt.Status)
		if bt.Agent != "" {
			entry += " agent=" + bt.Agent
		}
		if bt.OpenGateID != "" {
			entry += " gate=" + bt.OpenGateID
		}
		lines = append(lines, entry)
	}
	return lines
}

func (c *modalController) openDiagnosticsModal() {
	a := c.a
	dp := a.diagnosticsPort()
	if dp == nil {
		a.Toast("Diagnostics unavailable")
		return
	}
	var lastExit *core.SessionExitError
	if a.host != nil {
		lastExit = a.host.LastSessionExitError()
	}
	if lastExit == nil {
		lastExit = a.lastSessionExitErr.Load()
	}
	diagCtx, diagCancel := context.WithTimeout(context.Background(), 3*time.Second)
	d := dp.Summary(diagCtx, server.DiagnosticsOptions{
		Version:     a.version,
		LastExitErr: lastExit,
	})
	diagCancel()
	lines := formatDiagnosticsLines(d)

	items := []ModalItem{
		{
			Label:     "Refresh Diagnostics",
			Detail:    "Re-collect live redacted health summary",
			Badge:     "refresh",
			BadgeTone: toneInfo,
			Action: func() {
				c.openDiagnosticsModal()
			},
		},
		{
			Label:     "Copy Redacted Summary to Clipboard",
			Detail:    "Safe-by-default output (no credentials, bodies, or terminal contents)",
			Badge:     "copy",
			BadgeTone: toneAccent,
			Action: func() {
				a.copyToClipboard(strings.Join(lines, "\n"), "diagnostics summary")
			},
		},
	}
	if d.Session.RestoreFailed > 0 || d.Session.DisposalOptionsCount > 0 || d.Session.NeedsVerifyWorkers > 0 {
		items = append(items, ModalItem{
			Label:     "Open Restore Report & Disposal Actions",
			Detail:    "Retry failed restore items or manage protected snapshot",
			Badge:     "restore",
			BadgeTone: toneWarning,
			Action: func() {
				c.openCurrentRestoreReportModal()
			},
		})
	}
	if len(d.Orchestration.BlockedTasks) > 0 || len(d.Orchestration.PausedIntegrations) > 0 {
		items = append(items, ModalItem{
			Label:     "Open Tasks Modal",
			Detail:    "Inspect blocked/unknown tasks and paused integrations",
			Badge:     "tasks",
			BadgeTone: toneWarning,
			Action: func() {
				c.openTasks()
			},
		})
	}
	items = append(items, ModalItem{
		Label:  "Close",
		Detail: "Dismiss diagnostics modal",
		Action: func() {},
	})

	c.openModal(&Modal{
		Title:          "Workbench Diagnostics (Redacted)",
		Hint:           "↑/↓ select · PgUp/PgDn scroll · Enter run · Esc close",
		BodyLines:      lines,
		ScrollableBody: true,
		Wide:           true,
		Items:          items,
	})
}
