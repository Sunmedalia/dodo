package core

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"dodo/internal/appport"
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
	SnapshotPath         string    `json:"snapshotPath,omitempty"`
	LastSaveAt           time.Time `json:"lastSaveAt,omitempty"`
	LastSaveError        string    `json:"lastSaveError,omitempty"`
	LastExitOperation    string    `json:"lastExitOperation,omitempty"`
	LastExitError        string    `json:"lastExitError,omitempty"`
	LastExitHint         string    `json:"lastExitHint,omitempty"`
	PauseAutoSave        bool      `json:"pauseAutoSave,omitempty"`
	DisposalOptionsCount int       `json:"disposalOptionsCount,omitempty"`
	MigratedFrom         int       `json:"migratedFrom,omitempty"`
	RestoreSucceeded     int       `json:"restoreSucceeded,omitempty"`
	RestoreSkipped       int       `json:"restoreSkipped,omitempty"`
	RestoreFailed        int       `json:"restoreFailed,omitempty"`
	NeedsVerifyWorkers   int       `json:"needsVerifyWorkers,omitempty"`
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
	ActiveRuns         int                     `json:"activeRuns"`
	PendingNotices     bool                    `json:"pendingNotices"`
	PausedIntegrations []string                `json:"pausedIntegrations,omitempty"`
	BlockedTasks       []BlockedTaskDiagnostic `json:"blockedTasks,omitempty"`
	ReadError          string                  `json:"readError,omitempty"`
}

var (
	diagURLCredRE = regexp.MustCompile(`(https?|socks5|ssh)://[^/\s@]+:[^/\s@]+@`)
	diagTokenRE   = regexp.MustCompile(`(?i)\b(bearer\s+[a-z0-9._\-+/=]{8,}|sk-[a-z0-9_\-]{12,}|gh[pousr]_[a-z0-9]{16,}|xox[baprs]-[a-z0-9\-]{10,})`)
)

func isPathBoundary(s string, idx int) bool {
	if idx >= len(s) {
		return true
	}
	switch s[idx] {
	case '/', '\\', ' ', '\t', '\n', '\r', ':', ';', ',', '"', '\'', ')', ']', '}':
		return true
	}
	return false
}

func replacePathPrefix(s, target, repl string, caseInsensitive bool) string {
	if target == "" || len(target) < 2 {
		return s
	}
	hay := s
	needle := target
	if caseInsensitive {
		hay = strings.ToLower(s)
		needle = strings.ToLower(target)
	}
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		idx := strings.Index(hay[pos:], needle)
		if idx < 0 {
			b.WriteString(s[pos:])
			break
		}
		abs := pos + idx
		end := abs + len(needle)
		if isPathBoundary(s, end) {
			b.WriteString(s[pos:abs])
			b.WriteString(repl)
			pos = end
		} else {
			b.WriteString(s[pos : abs+1])
			pos = abs + 1
		}
	}
	return b.String()
}

func redactHomePrefix(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanP := filepath.Clean(p)
	cleanH := filepath.Clean(home)
	ci := runtime.GOOS == "windows"
	if (ci && strings.EqualFold(cleanP, cleanH)) || (!ci && cleanP == cleanH) {
		return "~"
	}
	prefix := cleanH + string(filepath.Separator)
	if (ci && len(cleanP) > len(prefix) && strings.EqualFold(cleanP[:len(prefix)], prefix)) ||
		(!ci && strings.HasPrefix(cleanP, prefix)) {
		return "~" + string(filepath.Separator) + cleanP[len(prefix):]
	}
	return p
}

func redactHomeInString(s string) string {
	if s == "" {
		return ""
	}
	out := s
	ci := runtime.GOOS == "windows"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanH := filepath.Clean(home)
		if cleanH != "" && cleanH != string(filepath.Separator) {
			out = replacePathPrefix(out, cleanH, "~", ci)
			if slashed := filepath.ToSlash(cleanH); slashed != cleanH {
				out = replacePathPrefix(out, slashed, "~", ci)
			}
		}
	}
	for _, envKey := range []string{"DODO_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		if dir := strings.TrimSpace(os.Getenv(envKey)); dir != "" {
			cleanD := filepath.Clean(dir)
			if cleanD != "" && cleanD != string(filepath.Separator) {
				out = replacePathPrefix(out, cleanD, "$"+envKey, ci)
				if slashed := filepath.ToSlash(cleanD); slashed != cleanD {
					out = replacePathPrefix(out, slashed, "$"+envKey, ci)
				}
			}
		}
	}
	out = diagURLCredRE.ReplaceAllString(out, "$1://[REDACTED]@")
	out = diagTokenRE.ReplaceAllString(out, "[REDACTED]")
	return out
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

// DiagnosticsService exposes redacted diagnostics queries as a narrow service port.
type DiagnosticsService struct {
	m *WorkspaceManager
}

// Diagnostics returns a narrow DiagnosticsService bound to m.
func (m *WorkspaceManager) Diagnostics() *DiagnosticsService {
	if m == nil {
		return nil
	}
	return &DiagnosticsService{m: m}
}

// Summary collects a redacted local diagnostics report.
func (d *DiagnosticsService) Summary(ctx context.Context, opts DiagnosticsOptions) DiagnosticsSummary {
	if d == nil || d.m == nil {
		return DiagnosticsSummary{CapturedAt: time.Now().UTC()}
	}
	return d.m.DiagnosticsSummary(ctx, opts)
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
	if out.Version == "" {
		out.Version = m.version
	}
	if out.BuildID == "" {
		out.BuildID = m.buildID
	}
	out.DaemonID = m.daemonID
	if m.root != "" {
		out.ProjectName = filepath.Base(m.root)
	}
	out.Workspaces = len(m.workspaces)
	m.mu.RUnlock()

	restoreReport := opts.RestoreState
	if sess := m.Sessions(); sess != nil {
		out.Session.SnapshotPath = redactHomePrefix(sess.Path())
		lastAt, lastErr := sess.LastSaveStatus()
		out.Session.LastSaveAt = lastAt
		out.Session.LastSaveError = redactHomeInString(lastErr)
		storedReport, disposals, paused, _ := sess.LastRestoreState()
		out.Session.PauseAutoSave = paused
		out.Session.DisposalOptionsCount = len(disposals)
		if restoreReport == nil {
			restoreReport = storedReport
		}
	}
	if opts.LastExitErr != nil {
		out.Session.LastExitOperation = opts.LastExitErr.Operation
		out.Session.LastExitError = redactHomeInString(opts.LastExitErr.Error())
		out.Session.LastExitHint = redactHomeInString(opts.LastExitErr.Hint)
	}
	if restoreReport != nil {
		out.Session.MigratedFrom = restoreReport.MigratedFrom
		out.Session.RestoreSucceeded = restoreReport.Succeeded
		out.Session.RestoreSkipped = restoreReport.Skipped
		out.Session.RestoreFailed = restoreReport.Failed
		out.Session.NeedsVerifyWorkers = restoreReport.NeedsVerifyWorkers
	}

	if m.events != nil {
		out.Events.CurrentSeq = m.events.CurrentSeq()
	}
	out.Events.SeqGapCount = m.eventSeqGapCount.Load()
	out.Events.DaemonChangeCount = m.eventDaemonChangeCnt.Load()

	if inb := m.Inbox(); inb != nil {
		out.Inbox.TotalMessages = inb.Count()
		out.Inbox.UnreadCount = inb.UnreadCount("human", 0)
		for _, rec := range inb.PendingScheduleRetries() {
			out.Inbox.PendingScheduleRetries = append(out.Inbox.PendingScheduleRetries, rec.DisplayID)
		}
	}

	m.collectOrchestrationDiagnostics(ctx, &out.Orchestration)
	return out
}

func (m *WorkspaceManager) collectOrchestrationDiagnostics(ctx context.Context, dst *OrchestrationDiagnostics) {
	if m == nil || dst == nil {
		return
	}
	m.orch.mu.Lock()
	eng := m.orch.engine
	m.orch.mu.Unlock()

	var (
		res o.Response
		err error
	)
	if eng != nil {
		dst.PendingNotices = eng.HasPendingNotices(ctx)
		res, err = eng.Do(ctx, o.Request{Op: "run.list"})
	} else if path := m.orchestrationPath(); path != "" {
		if _, statErr := os.Stat(path); statErr == nil {
			st, openErr := o.OpenReadOnly(path)
			if openErr != nil {
				dst.ReadError = redactHomeInString(openErr.Error())
				return
			}
			defer st.Close()
			dst.PendingNotices = st.HasPendingNotices(ctx)
			res, err = st.Do(ctx, o.Request{Op: "run.list"})
		} else if !os.IsNotExist(statErr) {
			dst.ReadError = redactHomeInString(statErr.Error())
			return
		} else {
			return
		}
	} else {
		return
	}
	if err != nil {
		dst.ReadError = redactHomeInString(err.Error())
		return
	}
	for _, r := range res.Runs {
		if r.Status == "running" || r.Status == "blocked" {
			dst.ActiveRuns++
		}
		if r.Conflict != "" {
			dst.PausedIntegrations = append(dst.PausedIntegrations, r.ID)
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
			dst.BlockedTasks = append(dst.BlockedTasks, item)
		}
	}
}

// ToAppPort converts DiagnosticsSummary to the transport-free appport model.
func (sum DiagnosticsSummary) ToAppPort() appport.DiagnosticsSummary {
	blocked := make([]appport.BlockedTaskDiagnostic, 0, len(sum.Orchestration.BlockedTasks))
	for _, b := range sum.Orchestration.BlockedTasks {
		blocked = append(blocked, appport.BlockedTaskDiagnostic{
			RunID:      b.RunID,
			TaskID:     b.TaskID,
			DispatchID: b.DispatchID,
			WorkerID:   b.WorkerID,
			Agent:      b.Agent,
			Status:     b.Status,
			OpenGateID: b.OpenGateID,
		})
	}
	return appport.DiagnosticsSummary{
		CapturedAt:  sum.CapturedAt,
		Version:     sum.Version,
		BuildID:     sum.BuildID,
		DaemonID:    sum.DaemonID,
		ProjectName: sum.ProjectName,
		Workspaces:  sum.Workspaces,
		Session: appport.SessionDiagnostics{
			SnapshotPath:         sum.Session.SnapshotPath,
			LastSaveAt:           sum.Session.LastSaveAt,
			LastSaveError:        sum.Session.LastSaveError,
			LastExitOperation:    sum.Session.LastExitOperation,
			LastExitError:        sum.Session.LastExitError,
			LastExitHint:         sum.Session.LastExitHint,
			PauseAutoSave:        sum.Session.PauseAutoSave,
			DisposalOptionsCount: sum.Session.DisposalOptionsCount,
			MigratedFrom:         sum.Session.MigratedFrom,
			RestoreSucceeded:     sum.Session.RestoreSucceeded,
			RestoreSkipped:       sum.Session.RestoreSkipped,
			RestoreFailed:        sum.Session.RestoreFailed,
			NeedsVerifyWorkers:   sum.Session.NeedsVerifyWorkers,
		},
		Events: appport.EventDiagnostics{
			CurrentSeq:        sum.Events.CurrentSeq,
			SeqGapCount:       sum.Events.SeqGapCount,
			DaemonChangeCount: sum.Events.DaemonChangeCount,
		},
		Inbox: appport.InboxDiagnostics{
			TotalMessages:          sum.Inbox.TotalMessages,
			UnreadCount:            sum.Inbox.UnreadCount,
			PendingScheduleRetries: append([]string(nil), sum.Inbox.PendingScheduleRetries...),
		},
		Orchestration: appport.OrchestrationDiagnostics{
			ActiveRuns:         sum.Orchestration.ActiveRuns,
			PendingNotices:     sum.Orchestration.PendingNotices,
			PausedIntegrations: append([]string(nil), sum.Orchestration.PausedIntegrations...),
			BlockedTasks:       blocked,
			ReadError:          sum.Orchestration.ReadError,
		},
	}
}

// DiagnosticsSnapshot implements muxrpc.DiagnosticsBackend without daemon wire DTOs.
func (d *DiagnosticsService) DiagnosticsSnapshot(ctx context.Context) appport.DiagnosticsSummary {
	return d.Summary(ctx, DiagnosticsOptions{}).ToAppPort()
}
