package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/ports"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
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
	DumpWorkbenchSnapshot(ui *WorkbenchUIState) daemon.WorkbenchSnapshot
	RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error)
	CheckBusyForRestore() (busy bool, reason string)
	ResumePrimaryAgent(resumeID string) string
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

func (w managerSessionWorkbench) DumpWorkbenchSnapshot(ui *WorkbenchUIState) daemon.WorkbenchSnapshot {
	return w.m.DumpWorkbenchSnapshot(ui)
}

func (w managerSessionWorkbench) RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	return w.m.RestoreWorkbenchSnapshotWithOptions(ctx, snap, opts)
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
func (s *SessionService) Load(path string) (daemon.WorkbenchSnapshot, error) {
	if s == nil {
		return daemon.WorkbenchSnapshot{}, os.ErrNotExist
	}
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	return s.Repo().Load(path)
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
func (s *SessionService) Dump(ui *WorkbenchUIState) daemon.WorkbenchSnapshot {
	if s == nil || s.wb == nil {
		return daemon.WorkbenchSnapshot{}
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

func (s *SessionService) setLastRestoreReport(r *RestoreReport, disposals []string) {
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
	s.mu.Unlock()
}

func (s *SessionService) recordAsyncRestoreItem(item RestoreReportItem) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.lastRestore == nil {
		s.lastRestore = &RestoreReport{}
	}
	s.lastRestore.Add(item)
	s.mu.Unlock()
}

// Save dumps and persists the current workbench snapshot under saveMu.
func (s *SessionService) Save(path string, ui *WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	if s == nil || s.wb == nil {
		return path, daemon.WorkbenchSnapshot{}, nil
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
func (s *SessionService) Restore(ctx context.Context, snap daemon.WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return s.RestoreWithOptions(ctx, snap, RestoreOptions{})
}

// RestoreWithOptions reconstructs workbench state from snap using opts.
func (s *SessionService) RestoreWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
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
				out.StartupToast = "Saved session available — Ctrl+K -> Restore Last Snapshot (auto-save paused)"
			default: // "auto"
				if res, restErr := s.RestoreWithOptions(ctx, snap, RestoreOptions{
					AsyncAgents: true,
					AsyncViews:  !opts.Headless,
				}); restErr == nil {
					res.Report.MigratedFrom = meta.MigratedFrom
					res.Report.MigrationBackup = meta.MigrationBackup
					out.Report = res.Report
					s.setLastRestoreReport(&out.Report, nil)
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
					s.setLastRestoreReport(&out.Report, out.DisposalOptions)
					out.StartupToast = fmt.Sprintf("Session restore failed: %v (auto-save paused)", restErr)
				}
			}
		} else if !os.IsNotExist(loadErr) {
			switch {
			case errors.Is(loadErr, session.ErrFutureSnapshotVersion):
				out.PauseAutoSave = true
				out.DisposalOptions = []string{
					"Keep future-version snapshot intact (auto-save paused)",
					"Upgrade Dodo to restore this snapshot",
					"Start fresh with --no-session",
				}
				s.setLastRestoreReport(&out.Report, out.DisposalOptions)
				out.StartupToast = fmt.Sprintf("Snapshot requires a newer Dodo version: %v (auto-save paused; original preserved)", loadErr)
			case errors.Is(loadErr, session.ErrUnsupportedSnapshotLayout):
				out.PauseAutoSave = true
				out.DisposalOptions = []string{
					"Keep snapshot intact (auto-save paused)",
					"Inspect or repair layout in " + snapPath,
					"Start fresh with --no-session",
				}
				s.setLastRestoreReport(&out.Report, out.DisposalOptions)
				out.StartupToast = fmt.Sprintf("Unsupported snapshot layout: %v (auto-save paused; original preserved)", loadErr)
			case !errors.Is(loadErr, session.ErrInvalidSnapshot):
				out.PauseAutoSave = true
				out.DisposalOptions = []string{
					"Keep snapshot intact (auto-save paused)",
					"Check file permissions on " + snapPath,
					"Start fresh with --no-session",
				}
				s.setLastRestoreReport(&out.Report, out.DisposalOptions)
				out.StartupToast = fmt.Sprintf("Cannot read session snapshot: %v (auto-save paused)", loadErr)
			default:
				if backupPath, renErr := repo.BackupCorrupt(snapPath, s.clock.Now()); renErr == nil {
					out.StartupToast = fmt.Sprintf("Corrupt session snapshot backed up to %s", filepath.Base(backupPath))
				} else {
					out.PauseAutoSave = true
					out.DisposalOptions = []string{
						"Keep corrupt snapshot intact (auto-save paused)",
						"Inspect or remove " + snapPath,
						"Start fresh with --no-session",
					}
					s.setLastRestoreReport(&out.Report, out.DisposalOptions)
					out.StartupToast = fmt.Sprintf("Cannot back up corrupt session snapshot: %v (auto-save paused)", renErr)
				}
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

// SaveSession handles the `mux.save-session` RPC action.
func (s *SessionService) SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path, snap, err := s.Save(req.Path, nil)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("save session failed: " + err.Error())
	}
	tabs, panes, hidden := 0, 0, 0
	for _, ws := range snap.Workspaces {
		tabs += len(ws.Tabs)
		for _, t := range ws.Tabs {
			panes += countLayoutLeaves(t.Layout)
			hidden += len(t.HiddenPanes)
		}
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  len(snap.Workspaces),
		Tabs:        tabs,
		Panes:       panes,
		HiddenPanes: hidden,
	}, nil
}

// RestoreSession handles the `mux.restore-session` RPC action.
func (s *SessionService) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		path = s.Path()
	}
	snap, meta, err := session.LoadWithMigration(s.Repo(), path, s.clock.Now())
	if err != nil {
		if os.IsNotExist(err) {
			return daemon.MuxSessionSnapshotResponse{}, notFoundControl("no saved session snapshot found at " + path)
		}
		return daemon.MuxSessionSnapshotResponse{}, invalidControl(err.Error())
	}
	if !req.Force && s.wb != nil {
		if busy, reason := s.wb.CheckBusyForRestore(); busy {
			return daemon.MuxSessionSnapshotResponse{}, busyControl("cannot restore session while " + reason + " (pass force=true to override)")
		}
	}
	res, err := s.Restore(ctx, snap)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("restore session failed: " + err.Error())
	}
	res.Report.MigratedFrom = meta.MigratedFrom
	res.Report.MigrationBackup = meta.MigrationBackup
	s.setLastRestoreReport(&res.Report, nil)
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.ResumedAgent,
		Warnings:    res.Warnings,
	}, nil
}
