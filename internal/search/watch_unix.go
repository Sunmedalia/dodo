//go:build darwin || linux || freebsd || openbsd || netbsd

package search

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/unix"
)

var (
	unixWatcherSeq atomic.Uint64
	// unixWatchMaxDirsForTest optionally overrides the per-watcher directory
	// limit in tests to verify clean fail-closed degradation on large trees.
	unixWatchMaxDirsForTest atomic.Int32
)

func unixWatchMaxDirs() int {
	if ov := int(unixWatchMaxDirsForTest.Load()); ov > 0 {
		return ov
	}
	if runtime.GOOS == "darwin" {
		// macOS kqueue holds one file descriptor per watched directory.
		// Cap strictly below RLIMIT_NOFILE so we never starve the process.
		limit := 512
		var rl unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &rl); err == nil && rl.Cur > 0 {
			quarter := int(rl.Cur / 4)
			if quarter < limit {
				limit = max(64, quarter)
			}
		}
		return limit
	}
	return 4096
}

type unixDirWatcher struct {
	id           uint64
	root         string
	cache        *WorkspaceCache
	fsw          *fsnotify.Watcher
	maxDirs      int
	active       atomic.Bool
	treeEpoch    atomic.Uint64
	contentEpoch atomic.Uint64

	mu          sync.Mutex
	watchedDirs map[string]struct{}
	rules       []ignoreRule

	stopOnce sync.Once
	done     chan struct{}
}

func startPlatformDirWatcher(canonRoot string, cache *WorkspaceCache) dirWatcher {
	if canonRoot == "" || cache == nil {
		return nil
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil
	}
	maxDirs := unixWatchMaxDirs()
	w := &unixDirWatcher{
		id:          unixWatcherSeq.Add(1),
		root:        canonRoot,
		cache:       cache,
		fsw:         fsw,
		maxDirs:     maxDirs,
		watchedDirs: make(map[string]struct{}, 64),
		done:        make(chan struct{}),
	}
	w.treeEpoch.Store(1)
	w.contentEpoch.Store(1)

	// Register every non-ignored directory recursively. If the tree exceeds
	// maxDirs or hits an OS FD/inotify limit, abort cleanly and return nil so
	// WorkspaceCache never serves zero-stat hits over partially-watched trees.
	rootRules := readIgnores(canonRoot, nil)
	w.rules = rootRules
	if !w.addDirTree(canonRoot, rootRules) {
		_ = fsw.Close()
		return nil
	}
	w.active.Store(true)
	go w.loop()
	return w
}

func (w *unixDirWatcher) ID() uint64           { return w.id }
func (w *unixDirWatcher) Active() bool         { return w.active.Load() }
func (w *unixDirWatcher) TreeEpoch() uint64    { return w.treeEpoch.Load() }
func (w *unixDirWatcher) ContentEpoch() uint64 { return w.contentEpoch.Load() }
func (w *unixDirWatcher) BumpTreeEpoch()       { w.treeEpoch.Add(1) }
func (w *unixDirWatcher) BumpContentEpoch()    { w.contentEpoch.Add(1) }

func (w *unixDirWatcher) Stop() {
	w.stopOnce.Do(func() {
		w.active.Store(false)
		_ = w.fsw.Close()
		<-w.done
	})
}

// addDirTree adds dir and all non-ignored subdirectories under dir.
// Caller must hold w.mu (or be in single-threaded initialization).
func (w *unixDirWatcher) addDirTree(startDir string, inherited []ignoreRule) bool {
	type dirItem struct {
		path  string
		rules []ignoreRule
	}
	stack := []dirItem{{path: startDir, rules: inherited}}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if _, exists := w.watchedDirs[cur.path]; !exists {
			if len(w.watchedDirs) >= w.maxDirs {
				return false
			}
			if err := w.fsw.Add(cur.path); err != nil {
				return false
			}
			w.watchedDirs[cur.path] = struct{}{}
		}

		entries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		dirRules := cur.rules
		if cur.path != startDir {
			dirRules = readIgnores(cur.path, cur.rules)
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			name := ent.Name()
			if name == ".git" {
				continue
			}
			if ent.Type()&fs.ModeSymlink != 0 {
				continue
			}
			child := filepath.Join(cur.path, name)
			if isIgnored(child, name, true, dirRules) {
				continue
			}
			stack = append(stack, dirItem{path: child, rules: dirRules})
		}
	}
	return true
}

func (w *unixDirWatcher) degradeAndInvalidate() {
	w.active.Store(false)
	w.BumpTreeEpoch()
	w.BumpContentEpoch()
	w.cache.InvalidatePrefix(w.root)
	_ = w.fsw.Close()
}

func (w *unixDirWatcher) loop() {
	defer close(w.done)
	for {
		select {
		case ev, ok := <-w.fsw.Events:
			if !ok {
				w.active.Store(false)
				return
			}
			w.handleEvent(ev)
		case err, ok := <-w.fsw.Errors:
			if !ok {
				w.active.Store(false)
				return
			}
			if err != nil {
				// Queue overflow or watcher error: conservatively invalidate root.
				w.BumpTreeEpoch()
				w.BumpContentEpoch()
				w.cache.InvalidatePrefix(w.root)
			}
		}
	}
}

func (w *unixDirWatcher) handleEvent(ev fsnotify.Event) {
	p := filepath.Clean(ev.Name)
	if p == "" {
		return
	}
	rel, err := filepath.Rel(w.root, p)
	if err == nil {
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
			return
		}
	}
	base := strings.ToLower(filepath.Base(p))
	isIgnoreFile := base == ".gitignore" || base == ".ignore" || base == ".rgignore"
	if isIgnoreFile {
		// Ignore rules changed: invalidate root and deactivate so the next
		// ensureWatcher rebuilds the directory watch set with fresh rules.
		w.degradeAndInvalidate()
		return
	}

	if ev.Op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
		if ev.Op&fsnotify.Create != 0 {
			if st, serr := os.Lstat(p); serr == nil && st.IsDir() {
				w.mu.Lock()
				ignored := isIgnored(p, filepath.Base(p), true, w.rules)
				added := true
				if !ignored {
					added = w.addDirTree(p, w.rules)
				}
				w.mu.Unlock()
				if !added {
					// Exceeded watch cap: fail closed so stale entries are never served.
					w.degradeAndInvalidate()
					return
				}
			}
		}
		if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
			w.mu.Lock()
			prefix := p + string(filepath.Separator)
			for d := range w.watchedDirs {
				if d == p || strings.HasPrefix(d, prefix) {
					_ = w.fsw.Remove(d)
					delete(w.watchedDirs, d)
				}
			}
			w.mu.Unlock()
		}
		w.cache.InvalidatePrefix(p)
		return
	}

	if ev.Op&(fsnotify.Write|fsnotify.Chmod) != 0 {
		w.cache.InvalidatePath(p, false)
	}
}
