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
	// defaultErrorCallbackWait caps how long a slow or wedged OnSaveError callback
	// can delay background ticks or shutdown.
	defaultErrorCallbackWait = 100 * time.Millisecond
)

// AutoSaverOptions configures debounce, periodic save intervals, and error callback.
type AutoSaverOptions struct {
	Debounce          time.Duration
	Periodic          time.Duration
	OnSaveError       func(error)
	ErrorCallbackWait time.Duration
}

// AutoSaver periodically invokes saveFn using debouncing on state changes plus
// a periodic fallback timer, and supports synchronous pre-exit flushes.
type AutoSaver struct {
	saveFn            func() error
	onSaveError       func(error)
	debounce          time.Duration
	periodic          time.Duration
	errorCallbackWait time.Duration
	dirtyCh           chan struct{}
	stopCh            chan struct{}
	doneCh            chan struct{}
	lifeMu            sync.Mutex
	started           bool
	paused            atomic.Bool
	disabled          atomic.Bool
	notifyActive      atomic.Bool
	stopOnce          sync.Once
	saveMu            sync.Mutex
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
	errWait := opts.ErrorCallbackWait
	if errWait <= 0 {
		errWait = defaultErrorCallbackWait
	}
	return &AutoSaver{
		saveFn:            saveFn,
		onSaveError:       opts.OnSaveError,
		debounce:          debounce,
		periodic:          periodic,
		errorCallbackWait: errWait,
		dirtyCh:           make(chan struct{}, 1),
		stopCh:            make(chan struct{}),
		doneCh:            make(chan struct{}),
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

// Start launches the background debounce/periodic loop once unless already stopped.
func (s *AutoSaver) Start() {
	if s == nil {
		return
	}
	s.lifeMu.Lock()
	if s.started || s.disabled.Load() {
		s.lifeMu.Unlock()
		return
	}
	select {
	case <-s.stopCh:
		s.lifeMu.Unlock()
		return
	default:
	}
	s.started = true
	s.lifeMu.Unlock()
	go s.run()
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
// Error callbacks run outside saveMu with a bounded wait so a slow or full UI
// queue can never block shutdown or deadlock concurrent callers.
func (s *AutoSaver) SaveNow() error {
	return s.save(true)
}

func (s *AutoSaver) save(notify bool) error {
	if s == nil || s.saveFn == nil || s.paused.Load() || s.disabled.Load() {
		return nil
	}
	s.saveMu.Lock()
	if s.paused.Load() || s.disabled.Load() {
		s.saveMu.Unlock()
		return nil
	}
	err := s.saveFn()
	s.saveMu.Unlock()
	if err != nil && notify && !s.disabled.Load() {
		s.notifyError(err)
	}
	return err
}

func (s *AutoSaver) notifyError(err error) {
	if err == nil || s.onSaveError == nil || s.disabled.Load() {
		return
	}
	select {
	case <-s.stopCh:
		return
	default:
	}
	// Single-flight guard prevents a wedged UI error callback from leaking
	// unbounded goroutines across periodic ticks.
	if !s.notifyActive.CompareAndSwap(false, true) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer s.notifyActive.Store(false)
		defer close(done)
		if s.disabled.Load() {
			return
		}
		s.onSaveError(err)
	}()
	timer := time.NewTimer(s.errorCallbackWait)
	defer timer.Stop()
	select {
	case <-done:
	case <-s.stopCh:
	case <-timer.C:
	}
}

func (s *AutoSaver) stopLoop() {
	s.lifeMu.Lock()
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	wasStarted := s.started
	s.lifeMu.Unlock()
	if wasStarted {
		<-s.doneCh
	}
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
	s.stopLoop()
	s.saveMu.Lock()
	s.saveMu.Unlock()
}

// StopAndFlush halts the background loop and performs one final synchronous
// flush unless paused or disabled. The final flush error is returned directly
// without firing OnSaveError a second time so callers report each failure once.
func (s *AutoSaver) StopAndFlush() error {
	if s == nil {
		return nil
	}
	s.stopLoop()
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.paused.Load() || s.disabled.Load() || s.saveFn == nil {
		s.disabled.Store(true)
		return nil
	}
	err := s.saveFn()
	s.disabled.Store(true)
	return err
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
