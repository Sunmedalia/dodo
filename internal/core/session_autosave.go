package core

import (
	"time"

	"dodo/internal/core/session"
)

// SessionAutoSaver periodically persists workbench snapshots using debouncing
// on state changes plus a periodic fallback timer, and supports synchronous
// pre-exit flushes.
type SessionAutoSaver struct {
	inner *session.AutoSaver
}

// NewSessionAutoSaver creates a SessionAutoSaver bound to mgr and an optional
// UI state snapshot callback.
func NewSessionAutoSaver(mgr *WorkspaceManager, uiFn func() *WorkbenchUIState) *SessionAutoSaver {
	if mgr == nil {
		return &SessionAutoSaver{}
	}
	return &SessionAutoSaver{
		inner: session.NewAutoSaver(func() error {
			var ui *WorkbenchUIState
			if uiFn != nil {
				ui = uiFn()
			}
			_, _, err := mgr.SaveWorkbenchSnapshot("", ui)
			return err
		}, session.AutoSaverOptions{
			Debounce: defaultSessionDebounce,
			Periodic: defaultSessionPeriodic,
		}),
	}
}

func newSessionAutoSaverForWorkbench(wb ManagedWorkbench, uiFn func() *WorkbenchUIState, onSaveErr func(error), debounce, periodic time.Duration) *SessionAutoSaver {
	if wb == nil {
		return &SessionAutoSaver{}
	}
	if debounce <= 0 {
		debounce = defaultSessionDebounce
	}
	if periodic <= 0 {
		periodic = defaultSessionPeriodic
	}
	return &SessionAutoSaver{
		inner: session.NewAutoSaver(func() error {
			var ui *WorkbenchUIState
			if uiFn != nil {
				ui = uiFn()
			}
			_, _, err := wb.SaveWorkbenchSnapshot("", ui)
			return err
		}, session.AutoSaverOptions{
			Debounce:    debounce,
			Periodic:    periodic,
			OnSaveError: onSaveErr,
		}),
	}
}

// SetPaused suspends or resumes automatic snapshot writes.
func (s *SessionAutoSaver) SetPaused(paused bool) {
	if s == nil {
		return
	}
	s.inner.SetPaused(paused)
}

// IsPaused reports whether automatic snapshot writes are currently suspended.
func (s *SessionAutoSaver) IsPaused() bool {
	if s == nil {
		return false
	}
	return s.inner.IsPaused()
}

// Start launches the background debounce/periodic loop once.
func (s *SessionAutoSaver) Start() {
	if s == nil {
		return
	}
	s.inner.Start()
}

// MarkDirty schedules a debounced snapshot save unless paused.
func (s *SessionAutoSaver) MarkDirty() {
	if s == nil {
		return
	}
	s.inner.MarkDirty()
}

// SaveNow executes a synchronous snapshot save unless paused.
func (s *SessionAutoSaver) SaveNow() error {
	if s == nil {
		return nil
	}
	return s.inner.SaveNow()
}

// StopWithoutFlush halts the saver without flushing.
func (s *SessionAutoSaver) StopWithoutFlush() {
	if s == nil {
		return
	}
	s.inner.StopWithoutFlush()
}

// StopAndFlush halts the saver and performs a final synchronous flush unless paused.
func (s *SessionAutoSaver) StopAndFlush() error {
	if s == nil {
		return nil
	}
	return s.inner.StopAndFlush()
}
