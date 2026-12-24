package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/ports"
	"dodo/internal/core/session"
)

// SessionExitError describes a final session save or clear failure observed
// during daemon or TUI shutdown, preserving the affected path and recovery hint.
type SessionExitError struct {
	Operation string // "save" or "clear"
	Path      string
	Hint      string
	Err       error
}

func (e *SessionExitError) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	op := e.Operation
	if op == "" {
		op = "session"
	}
	fmt.Fprintf(&b, "final session %s failed", op)
	if e.Path != "" {
		fmt.Fprintf(&b, " (%s)", e.Path)
	}
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	if e.Hint != "" {
		fmt.Fprintf(&b, " — %s", e.Hint)
	}
	return b.String()
}

func (e *SessionExitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// SessionWorkbench is the narrow layout/resume port required by SessionService
// so session lifecycle, corrupt backup, and restore policies can be unit-tested
// without instantiating a full WorkspaceManager.
type SessionWorkbench interface {
	Root() string
	ConfigFilePath() string
	DumpWorkbenchSnapshot(ui *WorkbenchUIState) session.WorkbenchSnapshot
	RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap session.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error)
	RetryFailedRestoreItems(ctx context.Context, report *RestoreReport) RestoreReport
	CheckBusyForRestore() (busy bool, reason string)
	ResumePrimaryAgent(resumeID string) string
}

// sessionResumedNotifier is an optional hook implemented by managerSessionWorkbench
// so disposal actions that unpause auto-save immediately notify DaemonHost.
type sessionResumedNotifier interface {
	NotifySessionResumed()
}

// sessionPausedNotifier is the symmetric hook so pause transitions in
// SessionService immediately pause DaemonHost and SessionAutoSaver.
type sessionPausedNotifier interface {
	NotifySessionPaused()
}

// SessionServiceOptions configures a standalone or manager-backed SessionService.
type SessionServiceOptions struct {
	Workbench SessionWorkbench
	Repo      session.Repository
	Clock     ports.Clock
	Path      string
}

// SessionService is the single owner of workbench snapshot path selection,
// repository persistence, corrupt-file backup, startup restore policy, and
// session RPC coordination.
type SessionService struct {
	wb    SessionWorkbench
	repo  session.Repository
	clock ports.Clock

	saveMu        sync.Mutex
	mu            sync.RWMutex
	sessionPath   string
	uiStateFn     func() *WorkbenchUIState
	lastSaveAt    time.Time
	lastSaveErr   string
	lastRestore   *RestoreReport
	lastDisposals []string
	lastErrKind   string
	pauseAutoSave bool
	restoreGen    uint64
}

// NewSessionService constructs a SessionService wired with narrow ports.
func NewSessionService(opts SessionServiceOptions) *SessionService {
	repo := opts.Repo
	if repo == nil {
		repo = session.FileRepository{}
	}
	clk := opts.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &SessionService{
		wb:          opts.Workbench,
		repo:        repo,
		clock:       clk,
		sessionPath: strings.TrimSpace(opts.Path),
	}
}

type managerSessionWorkbench struct{ m *WorkspaceManager }

func (w managerSessionWorkbench) Root() string { return w.m.Root() }

func (w managerSessionWorkbench) ConfigFilePath() string {
	w.m.mu.RLock()
	p := w.m.cfg.FilePath
	w.m.mu.RUnlock()
	return p
}

func (w managerSessionWorkbench) DumpWorkbenchSnapshot(ui *WorkbenchUIState) session.WorkbenchSnapshot {
	return w.m.DumpWorkbenchSnapshot(ui)
}

func (w managerSessionWorkbench) RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap session.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	return w.m.RestoreWorkbenchSnapshotWithOptions(ctx, snap, opts)
}

func (w managerSessionWorkbench) RetryFailedRestoreItems(ctx context.Context, report *RestoreReport) RestoreReport {
	return w.m.RetryFailedRestoreItems(ctx, report)
}

func (w managerSessionWorkbench) NotifySessionResumed() {
	w.m.cbMu.RLock()
	fn := w.m.onSessionRestored
	w.m.cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (w managerSessionWorkbench) NotifySessionPaused() {
	w.m.cbMu.RLock()
	fn := w.m.onSessionPaused
	w.m.cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (w managerSessionWorkbench) CheckBusyForRestore() (bool, string) {
	w.m.mu.RLock()
	defer w.m.mu.RUnlock()
	for _, ws := range w.m.workspaces {
		for _, p := range ws.Panes {
			if busy, reason := paneBusyForMuxLocked(p); busy {
				return true, reason
			}
		}
	}
	return false, ""
}

func (w managerSessionWorkbench) ResumePrimaryAgent(resumeID string) string {
	resumeID = strings.TrimSpace(resumeID)
	if resumeID == "" {
		return ""
	}
	ws := w.m.ActiveWorkspace()
	if ws == nil || ws.PrimaryAgent() == nil {
		return ""
	}
	ag := ws.PrimaryAgent()
	if strings.EqualFold(resumeID, "latest") {
		sid, err := ag.ResumeLatestSession()
		if err != nil {
			return "Resume failed: " + err.Error()
		}
		return "Resumed session " + sid
	}
	if err := ag.ResumeSession(resumeID); err != nil {
		return "Resume failed: " + err.Error()
	}
	return "Resumed session " + resumeID
}

// Sessions returns the persistent SessionService owned by this WorkspaceManager.
func (m *WorkspaceManager) Sessions() *SessionService {
	if m == nil {
		return nil
	}
	return m.sessionSvc
}

// Repo returns the snapshot repository owned by SessionService.
func (s *SessionService) Repo() session.Repository {
	if s == nil || s.repo == nil {
		return session.FileRepository{}
	}
	return s.repo
}

// Path returns the effective snapshot path (explicit override or project default).
func (s *SessionService) Path() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	p := s.sessionPath
	s.mu.RUnlock()
	if p != "" {
		return p
	}
	if s.wb == nil {
		return ""
	}
	cfgDir := ""
	if cfgFile := s.wb.ConfigFilePath(); cfgFile != "" {
		cfgDir = filepath.Dir(cfgFile)
	}
	return DefaultSessionSnapshotPath(cfgDir, s.wb.Root())
}

// SetPath overrides the snapshot persistence path.
func (s *SessionService) SetPath(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.sessionPath = strings.TrimSpace(path)
	s.mu.Unlock()
}

// SetUIStateProvider registers an optional UI callback supplying sidebar state.
func (s *SessionService) SetUIStateProvider(fn func() *WorkbenchUIState) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.uiStateFn = fn
	s.mu.Unlock()
}

// Load reads a snapshot from path (or the service default path when empty).
func (s *SessionService) Load(path string) (session.WorkbenchSnapshot, error) {
	if s == nil {
		return session.WorkbenchSnapshot{}, os.ErrNotExist
	}
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	return s.Repo().Load(path)
}

// SnapshotLoadMetadata aliases session.LoadMetadata for callers outside core/session.
type SnapshotLoadMetadata = session.LoadMetadata

// LoadWithMigration reads and migrates a snapshot from path, writing a readable
// pre-migration backup unless skipBackup is true. On non-NotExist load errors,
// it records disposal guidance so UI/RPC callers can surface recovery choices.
func (s *SessionService) LoadWithMigration(path string, skipBackup bool) (session.WorkbenchSnapshot, SnapshotLoadMetadata, error) {
	if s == nil {
		return session.WorkbenchSnapshot{}, SnapshotLoadMetadata{}, os.ErrNotExist
	}
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	snap, meta, err := session.LoadWithMigrationWithOptions(s.Repo(), path, s.clock.Now(), session.LoadWithMigrationOptions{
		SkipBackup: skipBackup,
	})
	if err != nil && !os.IsNotExist(err) {
		errKind, disposals, _ := classifySnapshotLoadError(err, path, nil, s.clock.Now())
		if len(disposals) > 0 {
			s.setLastRestoreState(&RestoreReport{}, disposals, true, errKind)
		}
	}
	return snap, meta, err
}

// RecordRestoreReport updates the last recorded restore report (for manual
// TUI/CLI restores) and clears active snapshot disposal guidance.
func (s *SessionService) RecordRestoreReport(r *RestoreReport) {
	s.setLastRestoreState(r, nil, false, "")
}

// Clear removes the persisted snapshot at the default path under saveMu so
// concurrent saves cannot interleave with an explicit clear.
func (s *SessionService) Clear() error {
	if s == nil {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	path := s.Path()
	if strings.TrimSpace(path) == "" {
		return nil
	}
	return s.Repo().Remove(path)
}

// Dump captures the current workbench snapshot without writing to the repository.
func (s *SessionService) Dump(ui *WorkbenchUIState) session.WorkbenchSnapshot {
	if s == nil || s.wb == nil {
		return session.WorkbenchSnapshot{}
	}
	return s.wb.DumpWorkbenchSnapshot(ui)
}

// LastSaveStatus returns the timestamp and error string (empty on success) of
// the most recent Save attempt.
func (s *SessionService) LastSaveStatus() (time.Time, string) {
	if s == nil {
		return time.Time{}, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSaveAt, s.lastSaveErr
}

// LastRestoreReport returns a snapshot copy of the most recent RestoreReport.
func (s *SessionService) LastRestoreReport() *RestoreReport {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastRestore == nil {
		return nil
	}
	cp := *s.lastRestore
	cp.Items = append([]RestoreReportItem(nil), s.lastRestore.Items...)
	return &cp
}

// LastDisposalOptions returns a copy of the active snapshot disposal options.
func (s *SessionService) LastDisposalOptions() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.lastDisposals...)
}

// LastRestoreState returns a snapshot copy of the latest restore report,
// disposal options, auto-save pause state, and snapshot error classification.
func (s *SessionService) LastRestoreState() (report *RestoreReport, disposals []string, pauseAutoSave bool, errKind string) {
	if s == nil {
		return nil, nil, false, ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastRestore != nil {
		cp := *s.lastRestore
		cp.Items = append([]RestoreReportItem(nil), s.lastRestore.Items...)
		report = &cp
	}
	return report, append([]string(nil), s.lastDisposals...), s.pauseAutoSave, s.lastErrKind
}

func (s *SessionService) setLastRestoreReport(r *RestoreReport, disposals []string) {
	s.setLastRestoreState(r, disposals, len(disposals) > 0, "")
}

func (s *SessionService) setLastRestoreState(r *RestoreReport, disposals []string, pauseAutoSave bool, errKind string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if r != nil {
		cp := *r
		cp.Items = append([]RestoreReportItem(nil), r.Items...)
		s.lastRestore = &cp
	} else {
		s.lastRestore = nil
	}
	s.lastDisposals = append([]string(nil), disposals...)
	s.pauseAutoSave = pauseAutoSave
	s.lastErrKind = errKind
	s.restoreGen++
	s.mu.Unlock()
	if pauseAutoSave {
		if n, ok := s.wb.(sessionPausedNotifier); ok {
			n.NotifySessionPaused()
		}
	}
}

func (s *SessionService) currentRestoreGen() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.restoreGen
}

// beginAsyncRestoreRun resets restore state before spawning async file/agent
// restore tasks so concurrent recordAsyncRestoreItem calls accumulate cleanly
// without being clobbered when RestoreWithOptions returns.
func (s *SessionService) beginAsyncRestoreRun() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	s.restoreGen++
	gen := s.restoreGen
	s.lastRestore = &RestoreReport{}
	s.lastDisposals = nil
	s.pauseAutoSave = false
	s.lastErrKind = ""
	s.mu.Unlock()
	return gen
}

// mergeSyncRestoreReport merges synchronous restore items into s.lastRestore
// while preserving any asynchronous items already recorded concurrently.
func (s *SessionService) mergeSyncRestoreReport(syncReport *RestoreReport) RestoreReport {
	if s == nil {
		if syncReport == nil {
			return RestoreReport{}
		}
		return *syncReport
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var merged RestoreReport
	if syncReport != nil {
		merged.MigratedFrom = syncReport.MigratedFrom
		merged.MigrationBackup = syncReport.MigrationBackup
	}
	seen := make(map[string]bool)
	addUnique := func(it RestoreReportItem) {
		key := it.Category + "\x00" + it.ID + "\x00" + it.FilePath + "\x00" + it.SessionID
		if seen[key] {
			return
		}
		seen[key] = true
		merged.Add(it)
	}
	if syncReport != nil {
		for _, it := range syncReport.Items {
			addUnique(it)
		}
	}
	if s.lastRestore != nil {
		for _, it := range s.lastRestore.Items {
			addUnique(it)
		}
	}
	cp := merged
	cp.Items = append([]RestoreReportItem(nil), merged.Items...)
	s.lastRestore = &cp
	s.lastDisposals = nil
	s.pauseAutoSave = false
	s.lastErrKind = ""
	return merged
}

func (s *SessionService) recordAsyncRestoreItem(gen uint64, item RestoreReportItem) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if gen != 0 && s.restoreGen != gen {
		s.mu.Unlock()
		return
	}
	if s.lastRestore == nil {
		s.lastRestore = &RestoreReport{}
	}
	s.lastRestore.Add(item)
	s.mu.Unlock()
}

// RetryFailedRestore re-attempts retryable failed items from the most recent
// RestoreReport and updates stored restore state.
func (s *SessionService) RetryFailedRestore(ctx context.Context) (RestoreReport, error) {
	if s == nil || s.wb == nil {
		return RestoreReport{}, fmt.Errorf("session workbench unavailable")
	}
	s.mu.RLock()
	gen := s.restoreGen
	if s.lastRestore == nil {
		s.mu.RUnlock()
		return RestoreReport{}, nil
	}
	report := *s.lastRestore
	report.Items = slices.Clone(report.Items)
	s.mu.RUnlock()

	updated := s.wb.RetryFailedRestoreItems(ctx, &report)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Async restores append results. A different generation or a changed
	// prefix means a new restore or another retry has superseded this one.
	n := len(report.Items)
	if s.restoreGen != gen || s.lastRestore == nil || len(s.lastRestore.Items) < n ||
		!slices.Equal(report.Items, s.lastRestore.Items[:n]) {
		return RestoreReport{}, errors.New("restore report changed during retry")
	}
	for _, item := range s.lastRestore.Items[n:] {
		updated.Add(item)
	}
	cp := updated
	cp.Items = append([]RestoreReportItem(nil), updated.Items...)
	s.lastRestore = &cp
	return updated, nil
}

// Dispose executes a user-confirmed snapshot disposal action when startup or
// manual restore paused auto-save to protect an incompatible/unrestored snapshot.
func (s *SessionService) Dispose(action string) (backupPath string, pauseAutoSave bool, err error) {
	if s == nil {
		return "", false, fmt.Errorf("session service unavailable")
	}
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "keep":
		s.mu.Lock()
		s.pauseAutoSave = true
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionPausedNotifier); ok {
			n.NotifySessionPaused()
		}
		return "", true, nil
	case "resume_autosave", "resume-autosave":
		s.mu.Lock()
		s.pauseAutoSave = false
		s.lastDisposals = nil
		s.lastErrKind = ""
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionResumedNotifier); ok {
			n.NotifySessionResumed()
		}
		return "", false, nil
	case "backup_and_clear", "backup-and-clear":
		s.saveMu.Lock()
		snapPath := s.Path()
		var bp string
		if snapPath != "" {
			if b, bErr := s.Repo().BackupCorrupt(snapPath, s.clock.Now()); bErr == nil {
				bp = b
			} else if !os.IsNotExist(bErr) {
				s.saveMu.Unlock()
				return "", true, fmt.Errorf("backup snapshot before clear: %w", bErr)
			}
			if rmErr := s.Repo().Remove(snapPath); rmErr != nil && !os.IsNotExist(rmErr) {
				s.saveMu.Unlock()
				return bp, true, fmt.Errorf("remove snapshot after backup: %w", rmErr)
			}
		}
		s.saveMu.Unlock()
		s.mu.Lock()
		s.pauseAutoSave = false
		s.lastDisposals = nil
		s.lastErrKind = ""
		s.restoreGen++
		s.mu.Unlock()
		if n, ok := s.wb.(sessionResumedNotifier); ok {
			n.NotifySessionResumed()
		}
		return bp, false, nil
	default:
		return "", true, fmt.Errorf("invalid disposal action %q (expected keep|resume_autosave|backup_and_clear)", action)
	}
}

func classifySnapshotLoadError(loadErr error, snapPath string, repo session.Repository, now time.Time) (errKind string, disposals []string, toast string) {
	switch {
	case errors.Is(loadErr, session.ErrFutureSnapshotVersion):
		return "future_version", []string{
			"Keep future-version snapshot intact (auto-save paused)",
			"Upgrade Dodo to restore this snapshot",
			"Start fresh with --no-session",
		}, fmt.Sprintf("Snapshot requires a newer Dodo version: %v (auto-save paused; original preserved)", loadErr)
	case errors.Is(loadErr, session.ErrUnsupportedSnapshotLayout):
		return "unsupported_layout", []string{
			"Keep snapshot intact (auto-save paused)",
			"Inspect or repair layout in " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Unsupported snapshot layout: %v (auto-save paused; original preserved)", loadErr)
	case !errors.Is(loadErr, session.ErrInvalidSnapshot):
		return "unreadable", []string{
			"Keep snapshot intact (auto-save paused)",
			"Check file permissions on " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Cannot read session snapshot: %v (auto-save paused)", loadErr)
	default:
		if repo != nil {
			if backupPath, renErr := repo.BackupCorrupt(snapPath, now); renErr == nil {
				return "corrupt", nil, fmt.Sprintf("Corrupt session snapshot backed up to %s", filepath.Base(backupPath))
			} else {
				return "corrupt", []string{
					"Keep corrupt snapshot intact (auto-save paused)",
					"Inspect or remove " + snapPath,
					"Start fresh with --no-session",
				}, fmt.Sprintf("Cannot back up corrupt session snapshot: %v (auto-save paused)", renErr)
			}
		}
		return "corrupt", []string{
			"Keep corrupt snapshot intact (auto-save paused)",
			"Inspect or remove " + snapPath,
			"Start fresh with --no-session",
		}, fmt.Sprintf("Corrupt session snapshot: %v (auto-save paused)", loadErr)
	}
}

// Save dumps and persists the current workbench snapshot under saveMu.
func (s *SessionService) Save(path string, ui *WorkbenchUIState) (string, session.WorkbenchSnapshot, error) {
	if s == nil || s.wb == nil {
		return path, session.WorkbenchSnapshot{}, nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	if ui == nil {
		s.mu.RLock()
		fn := s.uiStateFn
		s.mu.RUnlock()
		if fn != nil {
			ui = fn()
		}
	}
	snap := s.wb.DumpWorkbenchSnapshot(ui)
	err := s.Repo().Save(path, snap)
	now := s.clock.Now()
	s.mu.Lock()
	s.lastSaveAt = now
	if err != nil {
		s.lastSaveErr = err.Error()
	} else {
		s.lastSaveErr = ""
	}
	s.mu.Unlock()
	if err != nil {
		return path, snap, err
	}
	return path, snap, nil
}

// Restore reconstructs workbench state from snap with default synchronous options.
func (s *SessionService) Restore(ctx context.Context, snap session.WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return s.RestoreWithOptions(ctx, snap, RestoreOptions{})
}

// RestoreWithOptions reconstructs workbench state from snap using opts.
func (s *SessionService) RestoreWithOptions(ctx context.Context, snap session.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	if s == nil || s.wb == nil {
		return nil, fmt.Errorf("session workbench unavailable")
	}
	return s.wb.RestoreWorkbenchSnapshotWithOptions(ctx, snap, opts)
}

// RestoreStartup executes startup snapshot loading, historical migration with
// pre-migration backup, corrupt-file backup, future/unsupported protection with
// disposal options, prompt-mode protection, and optional native agent resume.
func (s *SessionService) RestoreStartup(ctx context.Context, cfg config.Config, opts StartupRestoreOptions) StartupRestoreResult {
	var out StartupRestoreResult
	if s == nil || s.wb == nil {
		return out
	}
	if !opts.NoSession && (opts.ForceRestore || cfg.SessionRestore != "off") {
		snapPath := s.Path()
		repo := s.Repo()
		mode := cfg.SessionRestore
		if opts.ForceRestore {
			mode = "auto"
		}
		if snap, meta, loadErr := session.LoadWithMigrationWithOptions(repo, snapPath, s.clock.Now(), session.LoadWithMigrationOptions{
			SkipBackup: mode == "prompt",
		}); loadErr == nil {
			switch mode {
			case "prompt":
				out.PauseAutoSave = true
				out.Report.MigratedFrom = meta.MigratedFrom
				out.Report.MigrationBackup = meta.MigrationBackup
				out.DisposalOptions = []string{
					"Restore saved snapshot",
					"Keep snapshot intact (auto-save paused)",
					"Resume auto-save (overwrite saved snapshot on next save)",
				}
				s.setLastRestoreState(&out.Report, out.DisposalOptions, true, "prompt")
				out.StartupToast = "Saved session available — Ctrl+K -> Restore Last Snapshot (auto-save paused)"
			default: // "auto"
				s.beginAsyncRestoreRun()
				if res, restErr := s.RestoreWithOptions(ctx, snap, RestoreOptions{
					AsyncAgents: true,
					AsyncViews:  !opts.Headless,
				}); restErr == nil {
					res.Report.MigratedFrom = meta.MigratedFrom
					res.Report.MigrationBackup = meta.MigrationBackup
					out.Report = s.mergeSyncRestoreReport(&res.Report)
					out.SidebarOpen = res.SidebarOpen
					out.SidebarWidth = res.SidebarWidth
					out.StartupToast = fmt.Sprintf("Restored session (%d workspace(s), %d tab(s), %d pane(s))", res.Workspaces, res.Tabs, res.Panes)
					if meta.MigratedFrom > 0 && meta.MigrationBackup != "" {
						out.StartupToast += fmt.Sprintf(" · upgraded v%d (backup: %s)", meta.MigratedFrom, filepath.Base(meta.MigrationBackup))
					}
					if len(res.Warnings) > 0 {
						out.StartupToast += " · " + res.Warnings[0]
					}
				} else {
					out.PauseAutoSave = true
					out.DisposalOptions = []string{
						"Keep snapshot intact (auto-save paused)",
						"Retry restore after fixing missing workspace/layout",
						"Start fresh with --no-session",
					}
					s.setLastRestoreState(&out.Report, out.DisposalOptions, true, "restore_failed")
					out.StartupToast = fmt.Sprintf("Session restore failed: %v (auto-save paused)", restErr)
				}
			}
		} else if !os.IsNotExist(loadErr) {
			errKind, disposals, toast := classifySnapshotLoadError(loadErr, snapPath, repo, s.clock.Now())
			out.StartupToast = toast
			if len(disposals) > 0 {
				out.PauseAutoSave = true
				out.DisposalOptions = disposals
				s.setLastRestoreState(&out.Report, out.DisposalOptions, true, errKind)
			}
		}
	}

	if msg := s.ApplyStartupResume(opts.ResumeID); msg != "" {
		if out.StartupToast != "" {
			out.StartupToast += " · " + msg
		} else {
			out.StartupToast = msg
		}
	}
	return out
}

// ApplyStartupResume resumes a saved native agent session by ID or "latest".
func (s *SessionService) ApplyStartupResume(resumeID string) string {
	if s == nil || s.wb == nil {
		return ""
	}
	return s.wb.ResumePrimaryAgent(resumeID)
}
