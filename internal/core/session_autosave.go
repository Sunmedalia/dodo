package core

import (
	"sync"
	"sync/atomic"
	"time"
)

// SessionAutoSaver periodically persists workbench snapshots using debouncing
// on state changes plus a periodic fallback timer, and supports synchronous
// pre-exit flushes.
type SessionAutoSaver struct {
	mgr       *WorkspaceManager
	uiFn      func() *WorkbenchUIState
	debounce  time.Duration
	periodic  time.Duration
	dirtyCh   chan struct{}
	stopCh    chan struct{}
	doneCh    chan struct{}
	startOnce sync.Once
	started   atomic.Bool
	paused    atomic.Bool
	stopOnce  sync.Once
	saveMu    sync.Mutex
}

func NewSessionAutoSaver(mgr *WorkspaceManager, uiFn func() *WorkbenchUIState) *SessionAutoSaver {
	return &SessionAutoSaver{
		mgr:      mgr,
		uiFn:     uiFn,
		debounce: defaultSessionDebounce,
		periodic: defaultSessionPeriodic,
		dirtyCh:  make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
}

// SetPaused suspends or resumes automatic snapshot writes (used in
// sessionRestore="prompt" mode so an un-restored saved snapshot is never
// clobbered by a fresh empty workspace).
func (s *SessionAutoSaver) SetPaused(paused bool) {
	if s == nil {
		return
	}
	s.paused.Store(paused)
}

// IsPaused reports whether automatic snapshot writes are currently suspended.
func (s *SessionAutoSaver) IsPaused() bool {
	if s == nil {
		return false
	}
	return s.paused.Load()
}

func (s *SessionAutoSaver) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		s.started.Store(true)
		go s.run()
	})
}

func (s *SessionAutoSaver) MarkDirty() {
	if s == nil || s.paused.Load() {
		return
	}
	select {
	case s.dirtyCh <- struct{}{}:
	default:
	}
}

func (s *SessionAutoSaver) SaveNow() error {
	if s == nil || s.mgr == nil || s.paused.Load() {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.paused.Load() {
		return nil
	}
	var ui *WorkbenchUIState
	if s.uiFn != nil {
		ui = s.uiFn()
	}
	_, _, err := s.mgr.SaveWorkbenchSnapshot("", ui)
	return err
}

func (s *SessionAutoSaver) StopWithoutFlush() {
	if s == nil {
		return
	}
	s.paused.Store(true)
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
}

func (s *SessionAutoSaver) StopAndFlush() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
	if s.paused.Load() {
		return nil
	}
	return s.SaveNow()
}

func (s *SessionAutoSaver) run() {
	defer close(s.doneCh)
	debounceTimer := time.NewTimer(time.Hour)
	if !debounceTimer.Stop() {
		select {
		case <-debounceTimer.C:
		default:
		}
	}
	defer debounceTimer.Stop()
	periodicTicker := time.NewTicker(s.periodic)
	defer periodicTicker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-s.dirtyCh:
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer.Reset(s.debounce)
		case <-debounceTimer.C:
			_ = s.SaveNow()
		case <-periodicTicker.C:
			_ = s.SaveNow()
		}
	}
}
