package core

import (
	"context"
	"path/filepath"
	"time"

	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
)

// DiagnosticsOptions configures non-sensitive metadata included in a local
// diagnostics snapshot.
type DiagnosticsOptions struct {
	Version      string
	BuildID      string
	LastExitErr  *SessionExitError
	RestoreState *RestoreReport
}

// SessionDiagnostics captures snapshot persistence health without leaking raw
// document or terminal content.
type SessionDiagnostics struct {
	SnapshotPath       string `json:"snapshotPath,omitempty"`
	LastExitOperation  string `json:"lastExitOperation,omitempty"`
	LastExitError      string `json:"lastExitError,omitempty"`
	LastExitHint       string `json:"lastExitHint,omitempty"`
	RestoreSucceeded   int    `json:"restoreSucceeded,omitempty"`
	RestoreSkipped     int    `json:"restoreSkipped,omitempty"`
	RestoreFailed      int    `json:"restoreFailed,omitempty"`
	NeedsVerifyWorkers int    `json:"needsVerifyWorkers,omitempty"`
}

// EventDiagnostics reports bus sequence progress and detected resync gaps.
type EventDiagnostics struct {
	CurrentSeq        uint64 `json:"currentSeq"`
	SeqGapCount       uint64 `json:"seqGapCount"`
	DaemonChangeCount uint64 `json:"daemonChangeCount"`
}

// InboxDiagnostics summarizes inbox backlog and pending schedule retries using
// strictly IDs and counts (never message bodies or sender payload content).
type InboxDiagnostics struct {
	TotalMessages          int      `json:"totalMessages"`
	UnreadCount            int      `json:"unreadCount"`
	PendingScheduleRetries []string `json:"pendingScheduleRetries,omitempty"`
}

// BlockedTaskDiagnostic summarizes one blocked or unknown orchestration task
// using strictly IDs and state labels (never specs, prompts, or credentials).
type BlockedTaskDiagnostic struct {
	RunID      string `json:"runId"`
	TaskID     string `json:"taskId"`
	DispatchID string `json:"dispatchId,omitempty"`
	WorkerID   string `json:"workerId,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Status     string `json:"status"`
	OpenGateID string `json:"openGateId,omitempty"`
}

// OrchestrationDiagnostics summarizes active runs, unacked notices, and blocked/unknown tasks.
type OrchestrationDiagnostics struct {
	ActiveRuns     int                     `json:"activeRuns"`
	PendingNotices bool                    `json:"pendingNotices"`
	BlockedTasks   []BlockedTaskDiagnostic `json:"blockedTasks,omitempty"`
}

// DiagnosticsSummary is a safe-by-default local diagnostic report that excludes
// credentials, message bodies, terminal screen buffers, and full environment variables.
type DiagnosticsSummary struct {
	CapturedAt    time.Time                `json:"capturedAt"`
	Version       string                   `json:"version,omitempty"`
	BuildID       string                   `json:"buildId,omitempty"`
	DaemonID      string                   `json:"daemonId,omitempty"`
	ProjectName   string                   `json:"projectName,omitempty"`
	Workspaces    int                      `json:"workspaces"`
	Session       SessionDiagnostics       `json:"session"`
	Events        EventDiagnostics         `json:"events"`
	Inbox         InboxDiagnostics         `json:"inbox"`
	Orchestration OrchestrationDiagnostics `json:"orchestration"`
}

// DiagnosticsSummary collects a redacted local diagnostics report for m.
func (m *WorkspaceManager) DiagnosticsSummary(ctx context.Context, opts DiagnosticsOptions) DiagnosticsSummary {
	out := DiagnosticsSummary{
		CapturedAt: time.Now().UTC(),
		Version:    opts.Version,
		BuildID:    opts.BuildID,
	}
	if m == nil {
		return out
	}
	m.mu.RLock()
	out.DaemonID = m.daemonID
	if m.root != "" {
		out.ProjectName = filepath.Base(m.root)
	}
	out.Workspaces = len(m.workspaces)
	m.mu.RUnlock()

	if sess := m.Sessions(); sess != nil {
		out.Session.SnapshotPath = sess.Path()
	}
	if opts.LastExitErr != nil {
		out.Session.LastExitOperation = opts.LastExitErr.Operation
		out.Session.LastExitError = opts.LastExitErr.Error()
		out.Session.LastExitHint = opts.LastExitErr.Hint
	}
	if opts.RestoreState != nil {
		out.Session.RestoreSucceeded = opts.RestoreState.Succeeded
		out.Session.RestoreSkipped = opts.RestoreState.Skipped
		out.Session.RestoreFailed = opts.RestoreState.Failed
		out.Session.NeedsVerifyWorkers = opts.RestoreState.NeedsVerifyWorkers
	}

	if m.events != nil {
		out.Events.CurrentSeq = m.events.CurrentSeq()
	}
	out.Events.SeqGapCount = m.eventSeqGapCount.Load()
	out.Events.DaemonChangeCount = m.eventDaemonChangeCnt.Load()

	if inb := m.Inbox(); inb != nil {
		msgs := inb.List(inbox.Filter{Limit: 1000, IncludeSuperseded: true})
		out.Inbox.TotalMessages = len(msgs)
		out.Inbox.UnreadCount = inb.UnreadCount("dodo", 0)
		for _, rec := range inb.PendingScheduleRetries() {
			out.Inbox.PendingScheduleRetries = append(out.Inbox.PendingScheduleRetries, rec.DisplayID)
		}
	}

	m.orch.mu.Lock()
	eng := m.orch.engine
	m.orch.mu.Unlock()
	if eng != nil {
		out.Orchestration.PendingNotices = eng.HasPendingNotices(ctx)
		if res, err := eng.Do(ctx, o.Request{Op: "run.list"}); err == nil {
			for _, r := range res.Runs {
				if r.Status == "running" || r.Status == "blocked" {
					out.Orchestration.ActiveRuns++
				}
				for _, t := range r.Tasks {
					if t.Status != "blocked" && t.Status != "unknown" {
						continue
					}
					item := BlockedTaskDiagnostic{
						RunID:  r.ID,
						TaskID: t.ID,
						Agent:  t.Agent,
						Status: t.Status,
					}
					if d := t.Current(); d != nil {
						item.DispatchID = d.ID
						item.WorkerID = d.Worker
					}
					if g := t.OpenGate(); g != nil {
						item.OpenGateID = g.ID
					}
					out.Orchestration.BlockedTasks = append(out.Orchestration.BlockedTasks, item)
				}
			}
		}
	}
	return out
}
