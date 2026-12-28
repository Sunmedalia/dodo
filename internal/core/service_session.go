package core

import (
	"strings"

	"dodo/internal/core/session"
)

// Re-export SessionService and its contracts from internal/core/session so all
// internal/core and external callers remain 100% source-compatible.
type (
	SessionExitError      = session.SessionExitError
	SessionWorkbench      = session.SessionWorkbench
	SessionServiceOptions = session.SessionServiceOptions
	SessionService        = session.SessionService
	SnapshotLoadMetadata  = session.LoadMetadata
)

// NewSessionService constructs a SessionService wired with narrow ports.
func NewSessionService(opts SessionServiceOptions) *SessionService {
	return session.NewSessionService(opts)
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
			if busy, reason := kernelPaneBusyRLocked(p); busy {
				return true, reason
			}
		}
	}
	return false, ""
}

func (w managerSessionWorkbench) ResumePrimaryAgent(resumeID string) string {
	_ = strings.TrimSpace(resumeID)
	return ""
}

// Sessions returns the persistent SessionService owned by this WorkspaceManager.
func (m *WorkspaceManager) Sessions() *SessionService {
	if m == nil {
		return nil
	}
	return m.sessionSvc
}
