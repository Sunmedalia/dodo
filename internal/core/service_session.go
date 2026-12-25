package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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
