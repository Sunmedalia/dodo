package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/filelock"
	"github.com/fsnotify/fsnotify"
)

const defaultConfigWatchDebounce = 120 * time.Millisecond

// WatchEvent is emitted by ConfigWatcher whenever a watched config or secrets
// file changes on disk. When Err != nil, the user's file is never overwritten
// and callers should retain the last valid Config while displaying Err.
type WatchEvent struct {
	Config      Config
	Err         error
	ChangedPath string
}

type watcherFileStat struct {
	exists  bool
	size    int64
	modNano int64
	info    os.FileInfo
}

// ConfigWatcher monitors global config, its symlink target, the secrets sidecar,
// and the active workspace's .dodo/config.jsonc via fsnotify parent-dir watches.
type ConfigWatcher struct {
	fsw      *fsnotify.Watcher
	debounce time.Duration

	mu         sync.Mutex
	opts       LoadOptions
	fileStats  map[string]watcherFileStat
	fileHashes map[string][32]byte
	lastFP     string
	lastHadErr bool
	writeGen   uint64 // monotonic counter bumped on MarkSelfWrite / SetWorkspaceRoot to drop stale in-flight reloads
	closed     bool

	// fswMu serializes fsnotify Add/Remove/Close and watchedDirs without ever
	// being acquired by run(), preventing deadlocks with Windows fsnotify's
	// synchronous input/Events handshakes.
	fswMu       sync.Mutex
	watchedDirs map[string]struct{}
	closing     atomic.Bool
	syncQueued  atomic.Bool

	events chan WatchEvent
	done   chan struct{}
	wg     sync.WaitGroup
}

// NewConfigWatcher starts watching the global config, secrets sidecar, and
// optional workspace project config for live hot-reload.
func NewConfigWatcher(opts LoadOptions) (*ConfigWatcher, error) {
	return NewConfigWatcherWithDebounce(opts, defaultConfigWatchDebounce)
}

// NewConfigWatcherWithDebounce allows tests to specify a custom debounce window.
func NewConfigWatcherWithDebounce(opts LoadOptions, debounce time.Duration) (*ConfigWatcher, error) {
	if debounce <= 0 {
		debounce = defaultConfigWatchDebounce
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &ConfigWatcher{
		fsw:         fsw,
		debounce:    debounce,
		opts:        opts,
		watchedDirs: map[string]struct{}{},
		events:      make(chan WatchEvent, 8),
		done:        make(chan struct{}),
	}
	w.applyWatchedDirs(w.desiredDirsLocked())
	w.lastFP = w.computeFingerprintLocked()
	w.wg.Add(1)
	go w.run()
	return w, nil
}

// Events returns the channel of debounced config reload events.
func (w *ConfigWatcher) Events() <-chan WatchEvent {
	if w == nil {
		return nil
	}
	return w.events
}

// SetWorkspaceRoot updates the watched project config directory when the active
// workspace changes.
func (w *ConfigWatcher) SetWorkspaceRoot(root string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	clean := filepath.Clean(strings.TrimSpace(root))
	if strings.TrimSpace(root) == "" {
		clean = ""
	}
	if w.opts.WorkspaceRoot == clean {
		w.mu.Unlock()
		return
	}
	w.opts.WorkspaceRoot = clean
	w.writeGen++
	desired := w.desiredDirsLocked()
	w.lastFP = w.computeFingerprintLocked()
	w.mu.Unlock()
	w.applyWatchedDirs(desired)
}

// MarkSelfWrite refreshes the recorded file content fingerprint right after an
// in-process UI write so the watcher suppresses a redundant self-reload and
// discards any concurrent in-flight flush reading older state.
func (w *ConfigWatcher) MarkSelfWrite() {
	if w == nil {
		return
	}
	w.mu.Lock()
	var desired map[string]struct{}
	if !w.closed {
		w.writeGen++
		desired = w.desiredDirsLocked()
		w.lastFP = w.computeFingerprintLocked()
		w.lastHadErr = false
	}
	w.mu.Unlock()
	if desired != nil {
		w.applyWatchedDirs(desired)
	}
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

// Close stops the watcher goroutine and releases fsnotify handles.
func (w *ConfigWatcher) Close() error {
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
	w.mu.Unlock()

	w.fswMu.Lock()
	var dirs []string
	if isKqueueOS() {
		dirs = make([]string, 0, len(w.watchedDirs))
		for dir := range w.watchedDirs {
			dirs = append(dirs, dir)
		}
	}
	clear(w.watchedDirs)
	// On BSD/macOS kqueue backends (fsnotify v1.9.0), remove active watches
	// before Close() so directory and child file descriptors are released.
	// Keep w.mu unlocked and w.run() draining fsw.Events/fsw.Errors while
	// Remove() and Close() execute so unbuffered sends cannot deadlock.
	for _, dir := range dirs {
		_ = w.fsw.Remove(dir)
	}
	err := closeFSNotify(w.fsw)
	w.fswMu.Unlock()

	close(w.done)
	w.wg.Wait()
	return err
}

func (w *ConfigWatcher) targetFilesLocked() []string {
	var files []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		files = append(files, p)
		if resolved := filelock.ResolveTarget(p); resolved != "" && resolved != p {
			files = append(files, resolved)
		}
	}
	if w.opts.GlobalPath != "" {
		add(w.opts.GlobalPath)
		add(AgentSecretsPath(w.opts.GlobalPath))
		add(w.opts.GlobalPath + ".agent-secrets.dpapi")
		if alt := ResolveReadableAgentSecretsPath(w.opts.GlobalPath); alt != "" {
			add(alt)
		}
	}
	if w.opts.WorkspaceRoot != "" {
		add(filepath.Join(w.opts.WorkspaceRoot, ".dodo", "config.jsonc"))
		add(filepath.Join(w.opts.WorkspaceRoot, ".dodo", "config.json"))
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func nearestExistingDir(dir string) string {
	cur := filepath.Clean(strings.TrimSpace(dir))
	for cur != "" && cur != "." {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func (w *ConfigWatcher) desiredDirsLocked() map[string]struct{} {
	desired := map[string]struct{}{}
	addDir := func(dir string) {
		if existing := nearestExistingDir(dir); existing != "" {
			desired[existing] = struct{}{}
		}
	}
	for _, f := range w.targetFilesLocked() {
		addDir(filepath.Dir(f))
	}
	if w.opts.WorkspaceRoot != "" {
		addDir(w.opts.WorkspaceRoot)
		addDir(filepath.Join(w.opts.WorkspaceRoot, ".dodo"))
	}
	return desired
}

func (w *ConfigWatcher) applyWatchedDirs(desired map[string]struct{}) {
	if w.closing.Load() {
		return
	}
	w.fswMu.Lock()
	defer w.fswMu.Unlock()
	if w.closing.Load() {
		return
	}
	for existing := range w.watchedDirs {
		if _, keep := desired[existing]; !keep {
			_ = w.fsw.Remove(existing)
			delete(w.watchedDirs, existing)
		}
	}
	for dir := range desired {
		if _, ok := w.watchedDirs[dir]; ok {
			continue
		}
		if err := w.fsw.Add(dir); err == nil {
			w.watchedDirs[dir] = struct{}{}
		}
	}
}

// scheduleWatchSync runs a single-flight background watch sync off run() so
// run() never blocks on fsnotify Add/Remove while draining Events/Errors.
func (w *ConfigWatcher) scheduleWatchSync() {
	if w.closing.Load() || !w.syncQueued.CompareAndSwap(false, true) {
		return
	}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		defer w.syncQueued.Store(false)
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		desired := w.desiredDirsLocked()
		w.mu.Unlock()
		w.applyWatchedDirs(desired)
	}()
}

func (w *ConfigWatcher) isRelevantEventLocked(evPath string) (relevant bool, needSync bool) {
	if evPath == "" {
		return false, false
	}
	clean := filepath.Clean(evPath)
	base := filepath.Base(clean)
	if strings.HasPrefix(base, ".dodo-config-") ||
		strings.HasPrefix(base, ".dodo-hook-") ||
		strings.HasSuffix(base, ".lock") ||
		strings.Contains(base, ".corrupt-") {
		return false, false
	}
	// Watch .dodo directory creation so newly created project configs are picked up.
	if w.opts.WorkspaceRoot != "" {
		dodoDir := filepath.Clean(filepath.Join(w.opts.WorkspaceRoot, ".dodo"))
		if pathsEqual(clean, dodoDir) {
			return true, true
		}
	}
	// Watch global config parent dir creation if it didn't exist initially.
	if w.opts.GlobalPath != "" {
		cfgDir := filepath.Clean(filepath.Dir(w.opts.GlobalPath))
		if pathsEqual(clean, cfgDir) {
			return true, true
		}
	}
	for _, target := range w.targetFilesLocked() {
		if pathsEqual(clean, target) {
			return true, false
		}
	}
	return false, false
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (w *ConfigWatcher) computeFingerprintLocked() string {
	if w.fileStats == nil {
		w.fileStats = make(map[string]watcherFileStat)
	}
	if w.fileHashes == nil {
		w.fileHashes = make(map[string][32]byte)
	}
	h := sha256.New()
	for _, f := range w.targetFilesLocked() {
		_, _ = h.Write([]byte(f))
		_, _ = h.Write([]byte{0})
		info, serr := os.Stat(f)
		if serr != nil {
			w.fileStats[f] = watcherFileStat{exists: false}
			delete(w.fileHashes, f)
			_, _ = h.Write([]byte("MISSING"))
			_, _ = h.Write([]byte{0})
			continue
		}
		st := watcherFileStat{
			exists:  true,
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
			info:    info,
		}
		if prev, ok := w.fileStats[f]; ok &&
			prev.exists &&
			prev.size == st.size &&
			prev.modNano == st.modNano &&
			prev.info != nil &&
			os.SameFile(prev.info, info) &&
			time.Since(info.ModTime()) > 2*time.Second {
			if prevHash, hok := w.fileHashes[f]; hok {
				_, _ = h.Write(prevHash[:])
				_, _ = h.Write([]byte{0})
				continue
			}
		}
		data, err := os.ReadFile(f)
		if err != nil {
			w.fileStats[f] = watcherFileStat{exists: false}
			delete(w.fileHashes, f)
			_, _ = h.Write([]byte("MISSING"))
		} else {
			fh := sha256.Sum256(data)
			w.fileStats[f] = st
			w.fileHashes[f] = fh
			_, _ = h.Write(fh[:])
		}
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (w *ConfigWatcher) run() {
	defer w.wg.Done()
	defer close(w.events)

	var timer *time.Timer
	var timerC <-chan time.Time
	lastChanged := ""

	arm := func(changed string) {
		if changed != "" {
			lastChanged = changed
		}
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
		changed := lastChanged
		lastChanged = ""

		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			return
		}
		fp := w.computeFingerprintLocked()
		if fp == w.lastFP && !w.lastHadErr {
			w.mu.Unlock()
			w.scheduleWatchSync()
			return
		}
		opts := w.opts
		genBefore := w.writeGen
		w.mu.Unlock()
		w.scheduleWatchSync()

		InvalidateSecretStoreCache()
		fresh, err := LoadWithOptions(opts)

		w.mu.Lock()
		if w.closed || w.writeGen != genBefore {
			w.mu.Unlock()
			return
		}
		w.lastFP = fp
		w.lastHadErr = err != nil
		w.mu.Unlock()

		ev := WatchEvent{
			Config:      fresh,
			Err:         err,
			ChangedPath: changed,
		}
		select {
		case w.events <- ev:
		case <-w.done:
		default:
			// Drop stale queued event and enqueue latest without blocking Close.
			select {
			case <-w.events:
			default:
			}
			select {
			case w.events <- ev:
			case <-w.done:
			default:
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
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			w.mu.Lock()
			if w.closed {
				w.mu.Unlock()
				continue
			}
			relevant, needSync := w.isRelevantEventLocked(ev.Name)
			w.mu.Unlock()
			if needSync {
				w.scheduleWatchSync()
			}
			if relevant {
				arm(ev.Name)
			}
		case _, ok := <-errorsCh:
			if !ok {
				errorsCh = nil
				if eventsCh == nil {
					return
				}
				continue
			}
			if !w.closing.Load() {
				arm("")
			}
		case <-timerC:
			flush()
		}
	}
}
