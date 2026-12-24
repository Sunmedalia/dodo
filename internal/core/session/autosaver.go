package session

import (
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultDebounce is the default coalesce window for dirty snapshot saves.
	DefaultDebounce = 5 * time.Second
	// DefaultPeriodic is the default fallback interval for periodic snapshot saves.
	DefaultPeriodic = 60 * time.Second
)

// AutoSaverOptions configures debounce, periodic save intervals, and error callback.
type AutoSaverOptions struct {
	Debounce    time.Duration
	Periodic    time.Duration
	OnSaveError func(error)
}

// AutoSaver periodically invokes saveFn using debouncing on state changes plus
// a periodic fallback timer, and supports synchronous pre-exit flushes.
type AutoSaver struct {
	saveFn      func() error
	onSaveError func(error)
	debounce    time.Duration
	periodic    time.Duration
	dirtyCh     chan struct{}
	stopCh      chan struct{}
	doneCh      chan struct{}
	startOnce   sync.Once
	started     atomic.Bool
	paused      atomic.Bool
	disabled    atomic.Bool
	stopOnce    sync.Once
	saveMu      sync.Mutex
}

// NewAutoSaver creates an AutoSaver calling saveFn on dirty debounce or periodic ticks.
func NewAutoSaver(saveFn func() error, opts AutoSaverOptions) *AutoSaver {
	debounce := opts.Debounce
	if debounce <= 0 {
		debounce = DefaultDebounce
	}
	periodic := opts.Periodic
	if periodic <= 0 {
		periodic = DefaultPeriodic
	}
	return &AutoSaver{
		saveFn:      saveFn,
		onSaveError: opts.OnSaveError,
		debounce:    debounce,
		periodic:    periodic,
		dirtyCh:     make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
}

// SetPaused suspends or resumes automatic snapshot writes (used in
// sessionRestore="prompt" mode so an un-restored saved snapshot is never
// clobbered by a fresh empty workspace).
func (s *AutoSaver) SetPaused(paused bool) {
	if s == nil {
		return
	}
	s.paused.Store(paused)
}

// IsPaused reports whether automatic snapshot writes are currently suspended.
func (s *AutoSaver) IsPaused() bool {
	if s == nil {
		return false
	}
	return s.paused.Load()
}

// Start launches the background debounce/periodic loop once.
func (s *AutoSaver) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		s.started.Store(true)
		go s.run()
	})
}

// MarkDirty schedules a debounced save unless paused or permanently disabled.
func (s *AutoSaver) MarkDirty() {
	if s == nil || s.paused.Load() || s.disabled.Load() {
		return
	}
	select {
	case s.dirtyCh <- struct{}{}:
	default:
	}
}

// SaveNow executes saveFn synchronously unless paused or permanently disabled.
func (s *AutoSaver) SaveNow() error {
	if s == nil || s.saveFn == nil || s.paused.Load() || s.disabled.Load() {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.paused.Load() || s.disabled.Load() {
		return nil
	}
	err := s.saveFn()
	if err != nil && s.onSaveError != nil {
		s.onSaveError(err)
	}
	return err
}

// StopWithoutFlush permanently disables future saves, waits for the background
// loop and any in-flight SaveNow to finish, and suppresses any final flush so a
// subsequent snapshot Clear/Remove can never be raced by a late write.
func (s *AutoSaver) StopWithoutFlush() {
	if s == nil {
		return
	}
	s.disabled.Store(true)
	s.paused.Store(true)
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
	s.saveMu.Lock()
	s.saveMu.Unlock()
}

// StopAndFlush halts the background loop and flushes synchronously unless paused
// or disabled.
func (s *AutoSaver) StopAndFlush() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	if s.started.Load() {
		<-s.doneCh
	}
	if s.paused.Load() || s.disabled.Load() {
		return nil
	}
	return s.SaveNow()
}

func (s *AutoSaver) run() {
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
