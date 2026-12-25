//go:build !(darwin || freebsd || openbsd || netbsd || dragonfly)

package workspace

import (
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

type fsnotifyBackend struct {
	fsw     *fsnotify.Watcher
	events  chan watchBackendEvent
	errors  chan error
	stop    chan struct{}
	closing atomic.Bool
	once    sync.Once
	wg      sync.WaitGroup
}

func newWatchBackend(_ int) (watchBackend, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	b := &fsnotifyBackend{
		fsw:    fsw,
		events: make(chan watchBackendEvent, 32),
		errors: make(chan error, 8),
		stop:   make(chan struct{}),
	}
	b.wg.Add(1)
	go b.forward()
	return b, nil
}

func (b *fsnotifyBackend) Add(dir string) error             { return b.fsw.Add(dir) }
func (b *fsnotifyBackend) Remove(dir string) error          { return b.fsw.Remove(dir) }
func (b *fsnotifyBackend) Events() <-chan watchBackendEvent { return b.events }
func (b *fsnotifyBackend) Errors() <-chan error             { return b.errors }

func closeFSNotify(fsw *fsnotify.Watcher) (error, bool) {
	if runtime.GOOS != "windows" {
		return fsw.Close(), false
	}
	// Work around fsnotify@v1.9.0 backend_windows.go sendError() discarding
	// w.done without re-queuing the reply channel when an error races Close().
	errCh := make(chan error, 1)
	go func() { errCh <- fsw.Close() }()
	select {
	case err := <-errCh:
		return err, false
	case <-time.After(500 * time.Millisecond):
		return nil, true
	}
}

func (b *fsnotifyBackend) Close() error {
	var err error
	b.once.Do(func() {
		b.closing.Store(true)
		var timedOut bool
		err, timedOut = closeFSNotify(b.fsw)
		if timedOut {
			close(b.stop)
			b.wg.Wait()
			return
		}
		done := make(chan struct{})
		go func() {
			b.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
			return
		case <-time.After(500 * time.Millisecond):
			close(b.stop)
			b.wg.Wait()
		}
	})
	return err
}

func (b *fsnotifyBackend) forward() {
	defer b.wg.Done()
	defer close(b.events)
	defer close(b.errors)

	eventsCh := b.fsw.Events
	errorsCh := b.fsw.Errors
	for eventsCh != nil || errorsCh != nil {
		select {
		case <-b.stop:
			return
		case ev, ok := <-eventsCh:
			if !ok {
				eventsCh = nil
				continue
			}
			if b.closing.Load() {
				continue
			}
			op := convertWatchOp(ev.Op)
			if op == 0 || ev.Name == "" {
				continue
			}
			select {
			case b.events <- watchBackendEvent{Path: filepath.Clean(ev.Name), Op: op}:
			case <-b.stop:
				return
			}
		case err, ok := <-errorsCh:
			if !ok {
				errorsCh = nil
				continue
			}
			if b.closing.Load() || err == nil {
				continue
			}
			select {
			case b.errors <- err:
			case <-b.stop:
				return
			}
		}
	}
}

func convertWatchOp(op fsnotify.Op) WatchOp {
	var out WatchOp
	if op.Has(fsnotify.Create) {
		out |= WatchCreate
	}
	if op.Has(fsnotify.Write) {
		out |= WatchWrite
	}
	if op.Has(fsnotify.Remove) {
		out |= WatchRemove
	}
	if op.Has(fsnotify.Rename) {
		out |= WatchRename
	}
	return out
}
