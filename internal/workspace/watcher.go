package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	defaultWatcherDebounce = 100 * time.Millisecond
	maxBatchUniquePaths    = 512
)

func defaultMaxWatchedDirs() int {
	if runtime.GOOS == "darwin" {
		// macOS kqueue holds one file descriptor per watched directory.
		return 512
	}
	return 2048
}

// LocalWatcher wraps fsnotify with a strict directory watch cap, priority-ordered
// sync, debounced event coalescing, and non-blocking overflow handling.
type LocalWatcher struct {
	fsw      *fsnotify.Watcher
	maxDirs  int
	debounce time.Duration

	mu      sync.Mutex
	watched map[string]struct{}
	closed  bool
	closing atomic.Bool

	events chan WatchBatch
	done   chan struct{}
	wg     sync.WaitGroup
}

// NewLocalWatcher constructs a bounded fsnotify watcher for local workspaces.
func NewLocalWatcher() (*LocalWatcher, error) {
	return NewLocalWatcherWithOptions(defaultMaxWatchedDirs(), defaultWatcherDebounce)
}

// NewLocalWatcherWithOptions allows tests to configure watch limits and debounce.
func NewLocalWatcherWithOptions(maxDirs int, debounce time.Duration) (*LocalWatcher, error) {
	if maxDirs <= 0 {
		maxDirs = defaultMaxWatchedDirs()
	}
	if debounce <= 0 {
		debounce = defaultWatcherDebounce
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &LocalWatcher{
		fsw:      fsw,
		maxDirs:  maxDirs,
		debounce: debounce,
		watched:  make(map[string]struct{}),
		events:   make(chan WatchBatch, 32),
		done:     make(chan struct{}),
	}
	w.wg.Add(1)
	go w.run()
	return w, nil
}

// Events returns the debounced WatchBatch stream.
func (w *LocalWatcher) Events() <-chan WatchBatch {
	if w == nil {
		return nil
	}
	return w.events
}

// SyncDirs updates the watched directory set to match dirs in priority order
// (earlier entries take precedence when hitting maxDirs or OS FD/watch limits).
func (w *LocalWatcher) SyncDirs(dirs []string) (int, bool) {
	if w == nil {
		return 0, true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, true
	}

	desiredOrder := make([]string, 0, min(len(dirs), w.maxDirs))
	desiredSet := make(map[string]struct{}, min(len(dirs), w.maxDirs))
	degraded := false

	for _, raw := range dirs {
		if raw == "" {
			continue
		}
		dir := filepath.Clean(raw)
		if _, dup := desiredSet[dir]; dup {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if len(desiredOrder) >= w.maxDirs {
			degraded = true
			break
		}
		desiredSet[dir] = struct{}{}
		desiredOrder = append(desiredOrder, dir)
	}

	// Remove directories no longer desired first to free FDs before adding new ones.
	for existing := range w.watched {
		if _, keep := desiredSet[existing]; !keep {
			_ = w.fsw.Remove(existing)
			delete(w.watched, existing)
		}
	}

	// Add newly desired directories in priority order.
	for _, dir := range desiredOrder {
		if _, ok := w.watched[dir]; ok {
			continue
		}
		if err := w.fsw.Add(dir); err != nil {
			degraded = true
			continue
		}
		w.watched[dir] = struct{}{}
	}
	return len(w.watched), degraded
}

func isKqueueOS() bool {
	switch runtime.GOOS {
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		return true
	default:
		return false
	}
}

func closeFSNotify(fsw *fsnotify.Watcher) error {
	if runtime.GOOS != "windows" {
		return fsw.Close()
	}
	// Work around fsnotify@v1.9.0 backend_windows.go sendError() discarding
	// w.done without re-queuing the reply channel when an error races Close().
	errCh := make(chan error, 1)
	go func() { errCh <- fsw.Close() }()
	select {
	case err := <-errCh:
		return err
	case <-time.After(500 * time.Millisecond):
		return nil
	}
}

// Close stops the watcher goroutine and releases underlying OS handles.
func (w *LocalWatcher) Close() error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	w.closing.Store(true)
	var dirs []string
	if isKqueueOS() {
		dirs = make([]string, 0, len(w.watched))
		for dir := range w.watched {
			dirs = append(dirs, dir)
		}
	}
	clear(w.watched)
	w.mu.Unlock()

	// On BSD/macOS kqueue backends (fsnotify v1.9.0), remove active watches
	// before Close() so directory and child file descriptors are released.
	// Keep w.mu unlocked and w.run() draining fsw.Events/fsw.Errors while
	// Remove() and Close() execute so unbuffered sends cannot deadlock.
	for _, dir := range dirs {
		_ = w.fsw.Remove(dir)
	}
	err := closeFSNotify(w.fsw)
	close(w.done)
	w.wg.Wait()
	return err
}

func (w *LocalWatcher) run() {
	defer w.wg.Done()
	defer close(w.events)

	pending := make(map[string]WatchOp)
	overflow := false
	var timer *time.Timer
	var timerC <-chan time.Time

	armTimer := func() {
		if timer == nil {
			timer = time.NewTimer(w.debounce)
			timerC = timer.C
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.debounce)
			timerC = timer.C
		}
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	flush := func() {
		timerC = nil
		if w.closing.Load() || (len(pending) == 0 && !overflow) {
			return
		}
		batch := WatchBatch{Overflow: overflow}
		if !overflow {
			paths := make([]string, 0, len(pending))
			for p := range pending {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			batch.Events = make([]WatchEvent, 0, len(paths))
			for _, p := range paths {
				batch.Events = append(batch.Events, WatchEvent{Path: p, Op: pending[p]})
			}
		}
		clear(pending)
		overflow = false

		select {
		case w.events <- batch:
		case <-w.done:
		default:
			if !w.closing.Load() {
				// Channel full: collapse future delivery into an overflow rescan signal.
				overflow = true
				armTimer()
			}
		}
	}

	eventsCh := w.fsw.Events
	errorsCh := w.fsw.Errors
	for {
		select {
		case <-w.done:
			return
		case ev, ok := <-eventsCh:
			if !ok {
				eventsCh = nil
				if errorsCh == nil {
					return
				}
				continue
			}
			if w.closing.Load() {
				continue
			}
			op := convertWatchOp(ev.Op)
			if op == 0 || ev.Name == "" {
				continue
			}
			path := filepath.Clean(ev.Name)
			if !overflow {
				if _, exists := pending[path]; !exists && len(pending) >= maxBatchUniquePaths {
					overflow = true
					clear(pending)
				} else {
					pending[path] |= op
				}
			}
			armTimer()
		case _, ok := <-errorsCh:
			if !ok {
				errorsCh = nil
				if eventsCh == nil {
					return
				}
				continue
			}
			if w.closing.Load() {
				continue
			}
			overflow = true
			armTimer()
		case <-timerC:
			flush()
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

// ProjectName keeps linked worktrees under the name of their main checkout.
// The caller still uses the original directory for project identity.
func ProjectName(root string) string {
	_, common := resolveGitDirs(root)
	if common != "" {
		if st, err := os.Stat(common); err == nil && st.IsDir() {
			if filepath.Base(common) == ".git" {
				return filepath.Base(filepath.Dir(common))
			}
			// A worktree can also be linked to a bare repository.
			if name, ok := strings.CutSuffix(filepath.Base(common), ".git"); ok && name != "" {
				return name
			}
		}
	}
	return filepath.Base(root)
}

func resolveGitDirs(gitRoot string) (gitDir, common string) {
	if gitRoot == "" {
		return "", ""
	}
	dotGit := filepath.Join(gitRoot, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", ""
	}
	gitDir = dotGit
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return "", ""
		}
		// Linked worktree: `.git` is a text file containing `gitdir: <path>`.
		data, err := os.ReadFile(dotGit)
		if err != nil {
			return "", ""
		}
		line := strings.TrimSpace(string(data))
		target, ok := strings.CutPrefix(line, "gitdir:")
		if !ok {
			return "", ""
		}
		target = strings.TrimSpace(target)
		if !filepath.IsAbs(target) {
			target = filepath.Join(gitRoot, target)
		}
		gitDir = filepath.Clean(target)
	}
	if raw, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common = strings.TrimSpace(string(raw))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(gitDir, common)
			}
			common = filepath.Clean(common)
		}
	}
	return gitDir, common
}
