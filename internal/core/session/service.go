package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Clock abstracts wall-clock time for deterministic session logic and tests.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// WorkbenchUIState carries optional TUI-level view state persisted alongside
// the core workspace/tab/pane layout snapshot.
type WorkbenchUIState struct {
	SidebarOpen  *bool
	SidebarWidth int
}

// RestoreReportItem classifies one restored, skipped, failed, or verification-
// required element across layout, agent session, restarted PTY, and worker boundaries.
type RestoreReportItem struct {
	Category    string `json:"category"` // "layout" | "session" | "pty" | "worker"
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"` // "succeeded" | "skipped" | "failed" | "needs_verify"
	Detail      string `json:"detail,omitempty"`
	Retryable   bool   `json:"retryable,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	FilePath    string `json:"filePath,omitempty"`
}

// RestoreReport summarizes restoration boundaries and retryable failures.
type RestoreReport struct {
	Items              []RestoreReportItem `json:"items,omitempty"`
	Succeeded          int                 `json:"succeeded"`
	Skipped            int                 `json:"skipped"`
	Failed             int                 `json:"failed"`
	NeedsVerifyWorkers int                 `json:"needsVerifyWorkers"`
	MigratedFrom       int                 `json:"migratedFrom,omitempty"`
	MigrationBackup    string              `json:"migrationBackup,omitempty"`
}

// Add appends item to the report and updates aggregate status counters.
func (r *RestoreReport) Add(item RestoreReportItem) {
	r.Items = append(r.Items, item)
	switch item.Status {
	case "succeeded":
		r.Succeeded++
	case "skipped":
		r.Skipped++
	case "failed":
		r.Failed++
	case "needs_verify":
		r.NeedsVerifyWorkers++
	}
}

// RestoreOptions customizes how workbench state is reconstructed from a snapshot.
type RestoreOptions struct {
	// AsyncAgents runs potentially slow session resumes and git branch probes in
	// a background goroutine so daemon startup never blocks SignalReady().
	AsyncAgents bool
	// AsyncViews restores file previews in the background and schedules visible shells first with up to four shell workers.
	AsyncViews bool
}

// WorkbenchRestoreResult summarizes what RestoreWorkbenchSnapshot reconstructed.
type WorkbenchRestoreResult struct {
	Workspaces   int
	Tabs         int
	Panes        int
	HiddenPanes  int
	ResumedAgent int
	SidebarOpen  *bool
	SidebarWidth int
	Warnings     []string
	Report       RestoreReport
}

// StartupRestoreOptions controls how a newly started workbench or daemon
// restores persisted session state and resumes a native agent session.
type StartupRestoreOptions struct {
	NoSession    bool
	ForceRestore bool
	Headless     bool
	ResumeID     string
}

// StartupRestoreResult summarizes restored UI layout state, restore boundaries,
// disposal options on incompatible snapshots, and startup notices.
type StartupRestoreResult struct {
	SidebarOpen     *bool
	SidebarWidth    int
	PauseAutoSave   bool
	StartupToast    string
	DisposalOptions []string
	Report          RestoreReport
}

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
	DumpWorkbenchSnapshot(ui *WorkbenchUIState) WorkbenchSnapshot
	RestoreWorkbenchSnapshotWithOptions(ctx context.Context, snap WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error)
	RetryFailedRestoreItems(ctx context.Context, report *RestoreReport) RestoreReport
	CheckBusyForRestore() (busy bool, reason string)
	ResumePrimaryAgent(resumeID string) string
}

// SessionResumedNotifier is an optional hook implemented by workbench adapters
// so disposal actions that unpause auto-save immediately notify DaemonHost.
type SessionResumedNotifier interface {
	NotifySessionResumed()
}

// SessionPausedNotifier is the symmetric hook so pause transitions in
// SessionService immediately pause DaemonHost and SessionAutoSaver.
type SessionPausedNotifier interface {
	NotifySessionPaused()
}

// SessionServiceOptions configures a standalone or manager-backed SessionService.
type SessionServiceOptions struct {
	Workbench SessionWorkbench
	Repo      Repository
	Clock     Clock
	Path      string
}

// SessionService is the single owner of workbench snapshot path selection,
// repository persistence, corrupt-file backup, startup restore policy, and
// session RPC coordination.
type SessionService struct {
	wb    SessionWorkbench
	repo  Repository
	clock Clock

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
		repo = FileRepository{}
	}
	clk := opts.Clock
	if clk == nil {
		clk = realClock{}
	}
	return &SessionService{
		wb:          opts.Workbench,
		repo:        repo,
		clock:       clk,
		sessionPath: strings.TrimSpace(opts.Path),
	}
}

// Repo returns the snapshot repository owned by SessionService.
func (s *SessionService) Repo() Repository {
	if s == nil || s.repo == nil {
		return FileRepository{}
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
func (s *SessionService) Load(path string) (WorkbenchSnapshot, error) {
	if s == nil {
		return WorkbenchSnapshot{}, os.ErrNotExist
	}
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	return s.Repo().Load(path)
}

// LoadWithMigration reads and migrates a snapshot from path, writing a readable
// pre-migration backup unless skipBackup is true. On non-NotExist load errors,
// it records disposal guidance so UI/RPC callers can surface recovery choices.
func (s *SessionService) LoadWithMigration(path string, skipBackup bool) (WorkbenchSnapshot, LoadMetadata, error) {
	if s == nil {
		return WorkbenchSnapshot{}, LoadMetadata{}, os.ErrNotExist
	}
	if strings.TrimSpace(path) == "" {
		path = s.Path()
	}
	snap, meta, err := LoadWithMigrationWithOptions(s.Repo(), path, s.clock.Now(), LoadWithMigrationOptions{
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
func (s *SessionService) Dump(ui *WorkbenchUIState) WorkbenchSnapshot {
	if s == nil || s.wb == nil {
		return WorkbenchSnapshot{}
	}
	return s.wb.DumpWorkbenchSnapshot(ui)
}

// Save dumps and persists the current workbench snapshot under saveMu.
func (s *SessionService) Save(path string, ui *WorkbenchUIState) (string, WorkbenchSnapshot, error) {
	if s == nil || s.wb == nil {
		return path, WorkbenchSnapshot{}, nil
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
func (s *SessionService) Restore(ctx context.Context, snap WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return s.RestoreWithOptions(ctx, snap, RestoreOptions{})
}

// RestoreWithOptions reconstructs workbench state from snap using opts.
func (s *SessionService) RestoreWithOptions(ctx context.Context, snap WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	if s == nil || s.wb == nil {
		return nil, fmt.Errorf("session workbench unavailable")
	}
	return s.wb.RestoreWorkbenchSnapshotWithOptions(ctx, snap, opts)
}
