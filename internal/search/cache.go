package search

import (
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultMaxCacheContentBytes = 32 * 1024 * 1024 // 32 MiB across 16 shards
	maxSingleCachedFileBytes    = 512 * 1024       // 512 KiB per cached file
	maxCachedTreeEntries        = 50_000
	maxWatchedRoots             = 8
	cacheShardCount             = 16
	maxClockRef                 = 3
	binarySentinelCostBytes     = 256
	watchFailBackoff            = 10 * time.Minute
)

type cacheCtxKey struct{}

// WithCache attaches a WorkspaceCache to ctx so search.Run and search.ListFiles
// can serve warm in-memory results without altering their function signatures.
func WithCache(ctx context.Context, c *WorkspaceCache) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, cacheCtxKey{}, c)
}

// CacheFromContext retrieves the WorkspaceCache attached to ctx, if any.
func CacheFromContext(ctx context.Context) *WorkspaceCache {
	if ctx == nil {
		return nil
	}
	if c, ok := ctx.Value(cacheCtxKey{}).(*WorkspaceCache); ok {
		return c
	}
	return nil
}

// SearchReadKind describes the result of a content cache lookup during search.
type SearchReadKind uint8

const (
	SearchReadBytes SearchReadKind = iota
	SearchReadSkipBinary
	SearchReadStreamFromDisk
)

// SearchReadResult holds the outcome of reading a file through WorkspaceCache.
type SearchReadResult struct {
	Kind SearchReadKind
	Data []byte
}

type treeKey struct {
	rootKey       string
	includeHidden bool
}

type treeRecord struct {
	root         string
	files        []string
	watcherID    uint64
	watcherEpoch uint64
	builtAt      time.Time
}

type treeInFlight struct {
	done chan struct{}
	rec  *treeRecord
	err  error
}

// WorkspaceCache maintains a bounded, 16-shard CLOCK file-content cache and
// workspace file-tree cache invalidated by OS directory change watchers (single-
// handle recursive ReadDirectoryChangesW on Windows, fsnotify on Unix) and
// explicit write-through calls on all platforms.
type WorkspaceCache struct {
	enabled atomic.Bool
	closed  atomic.Bool

	treeMu       sync.RWMutex
	trees        map[treeKey]*treeRecord
	inFlightTree map[treeKey]*treeInFlight

	watchMu          sync.RWMutex
	watchers         []watchedRoot
	failedWatchUntil map[string]time.Time
	watchStartMu     sync.Mutex
	watchInFlight    map[string]*watchStartInFlight

	shards [cacheShardCount]*contentShard

	treeHits   atomic.Uint64
	treeMisses atomic.Uint64
}

// NewWorkspaceCache constructs a WorkspaceCache honoring DODO_NO_SEARCH_CACHE.
func NewWorkspaceCache() *WorkspaceCache {
	disabled := isSearchCacheDisabledEnv()
	return NewWorkspaceCacheWithCapacity(!disabled, defaultMaxCacheContentBytes)
}

// NewWorkspaceCacheWithCapacity constructs a WorkspaceCache with an explicit
// enable flag and total content byte cap (primarily for tests).
func NewWorkspaceCacheWithCapacity(enabled bool, maxContentBytes int) *WorkspaceCache {
	perShard := 0
	if maxContentBytes > 0 {
		perShard = max(1, maxContentBytes/cacheShardCount)
	}
	c := &WorkspaceCache{
		trees:            make(map[treeKey]*treeRecord, 8),
		inFlightTree:     make(map[treeKey]*treeInFlight, 4),
		failedWatchUntil: make(map[string]time.Time, 4),
		watchInFlight:    make(map[string]*watchStartInFlight, 4),
	}
	c.enabled.Store(enabled)
	for i := range c.shards {
		c.shards[i] = newContentShard(perShard)
	}
	return c
}

func isSearchCacheDisabledEnv() bool {
	v := strings.TrimSpace(os.Getenv("DODO_NO_SEARCH_CACHE"))
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

// Enabled reports whether caching is currently active.
func (c *WorkspaceCache) Enabled() bool {
	return c != nil && c.enabled.Load() && !c.closed.Load()
}

// Close stops all OS directory watchers and releases cached entries.
func (c *WorkspaceCache) Close() {
	if c == nil || !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.watchMu.Lock()
	ws := c.watchers
	c.watchers = nil
	c.watchMu.Unlock()
	for _, w := range ws {
		if w.watcher != nil {
			w.watcher.Stop()
		}
	}
	c.treeMu.Lock()
	clear(c.trees)
	clear(c.inFlightTree)
	c.treeMu.Unlock()
	for _, sh := range c.shards {
		sh.mu.Lock()
		sh.clearLocked()
		sh.mu.Unlock()
	}
}

// GetOrBuildTree returns a cached workspace file list when an active recursive
// watcher is protecting root (deduplicating concurrent cold walks via
// singleflight). Without an active watcher, build is executed directly so
// external disk changes are never masked.
func (c *WorkspaceCache) GetOrBuildTree(ctx context.Context, root string, includeHidden bool, build func(context.Context, string) ([]string, error)) ([]string, error) {
	files, err := c.getOrBuildTreeShared(ctx, root, includeHidden, build)
	if err != nil || len(files) == 0 {
		return files, err
	}
	return append([]string(nil), files...), nil
}

// getOrBuildTreeShared returns a read-only view of the cached file list with
// capped capacity ([:n:n]) so callers cannot mutate the shared backing array.
func (c *WorkspaceCache) getOrBuildTreeShared(ctx context.Context, root string, includeHidden bool, build func(context.Context, string) ([]string, error)) ([]string, error) {
	if !c.Enabled() {
		return build(ctx, root)
	}
	canon := canonicalCacheRoot(root)
	tk := treeKey{rootKey: normalizeCacheKey(canon), includeHidden: includeHidden}
	w := c.ensureWatcher(canon)
	watched := w != nil && w.Active()
	var wID, wEpoch uint64
	if watched {
		wID = w.ID()
		wEpoch = w.TreeEpoch()
		c.treeMu.RLock()
		rec := c.trees[tk]
		c.treeMu.RUnlock()
		if rec != nil && rec.watcherID == wID && rec.watcherEpoch == wEpoch && w.Active() {
			c.treeHits.Add(1)
			return rec.files[:len(rec.files):len(rec.files)], nil
		}
	}

	// Singleflight deduplication across concurrent list_files / search_files / repo_map calls,
	// even when a huge repository exceeds watch limits and skips persistent tree caching.
	c.treeMu.Lock()
	if inflight, ok := c.inFlightTree[tk]; ok {
		c.treeMu.Unlock()
		select {
		case <-inflight.done:
			if inflight.err != nil {
				return nil, inflight.err
			}
			if inflight.rec != nil {
				return inflight.rec.files[:len(inflight.rec.files):len(inflight.rec.files)], nil
			}
			return build(ctx, root)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	inflight := &treeInFlight{done: make(chan struct{})}
	c.inFlightTree[tk] = inflight
	c.treeMu.Unlock()

	c.treeMisses.Add(1)
	var startEpoch uint64
	if watched {
		startEpoch = w.TreeEpoch()
	}
	files, err := build(ctx, root)
	if err == nil {
		stored := &treeRecord{
			root:         canon,
			files:        append([]string(nil), files...),
			watcherID:    wID,
			watcherEpoch: startEpoch,
			builtAt:      time.Now(),
		}
		inflight.rec = stored
	}
	inflight.err = err

	// Invalidation detaches an old scan. Its original waiters can still read
	// the result, but it must not publish over or remove a newer scan.
	c.treeMu.Lock()
	if c.inFlightTree[tk] == inflight {
		if err == nil && watched && len(files) <= maxCachedTreeEntries && w.Active() && w.TreeEpoch() == startEpoch {
			c.trees[tk] = inflight.rec
		}
		delete(c.inFlightTree, tk)
	}
	c.treeMu.Unlock()
	close(inflight.done)

	return files, err
}

// ReadForSearch returns cached file bytes (or a binary sentinel) for absPath.
// When an active recursive watcher covers absPath and its content epoch matches,
// cache hits avoid all OS stat/open syscalls. Otherwise hits are validated
// against (size, mtimeNs) so external writes are never served stale.
func (c *WorkspaceCache) ReadForSearch(absPath string) (SearchReadResult, error) {
	if !c.Enabled() {
		return SearchReadResult{Kind: SearchReadStreamFromDisk}, nil
	}
	key := normalizeCacheKey(absPath)
	w := c.activeWatcherForKey(key)
	if w == nil {
		if canonKey := normalizeCacheKey(canonicalCachePath(absPath)); canonKey != "" && canonKey != key {
			if cw := c.activeWatcherForKey(canonKey); cw != nil {
				// Store & look up under the canonical key so OS directory watcher
				// notifications (which emit canonical paths, e.g. long Windows paths
				// instead of 8.3 short paths like RUNNER~1) always evict this entry.
				key = canonKey
				w = cw
			}
		}
	}
	sh := c.shards[shardIndexForKey(key)]

	if w != nil && w.Active() {
		wID := w.ID()
		cEpoch := w.ContentEpoch()
		sh.mu.RLock()
		e, ok := sh.entries[key]
		if ok && e.watcherID == wID && e.contentEpoch == cEpoch {
			touchContentEntry(e)
			isBin := e.isBinary
			data := e.data
			sh.mu.RUnlock()
			sh.hits.Add(1)
			if isBin {
				return SearchReadResult{Kind: SearchReadSkipBinary}, nil
			}
			return SearchReadResult{Kind: SearchReadBytes, Data: data}, nil
		}
		sh.mu.RUnlock()
	}

	st, err := os.Stat(absPath)
	if err != nil {
		return SearchReadResult{}, err
	}
	if !st.Mode().IsRegular() {
		return SearchReadResult{Kind: SearchReadSkipBinary}, nil
	}
	size := st.Size()
	mtimeNs := st.ModTime().UnixNano()
	if size > maxSingleCachedFileBytes {
		return SearchReadResult{Kind: SearchReadStreamFromDisk}, nil
	}

	// Snapshot shard invalidation generation BEFORE reading from disk so a
	// concurrent InvalidatePath/InvalidatePrefix cannot be overwritten by stale bytes.
	sh.mu.RLock()
	startInvalGen := sh.invalGen
	if e, ok := sh.entries[key]; ok && e.size == size && e.mtimeNs == mtimeNs {
		touchContentEntry(e)
		isBin := e.isBinary
		data := e.data
		sh.mu.RUnlock()
		sh.hits.Add(1)
		if isBin {
			return SearchReadResult{Kind: SearchReadSkipBinary}, nil
		}
		return SearchReadResult{Kind: SearchReadBytes, Data: data}, nil
	}
	sh.mu.RUnlock()

	sh.misses.Add(1)
	var wID, cEpoch uint64
	if w != nil && w.Active() {
		wID = w.ID()
		cEpoch = w.ContentEpoch()
	}

	f, err := os.Open(absPath)
	if err != nil {
		return SearchReadResult{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSingleCachedFileBytes+1))
	_ = f.Close()
	if err != nil {
		return SearchReadResult{}, err
	}
	if len(data) > maxSingleCachedFileBytes {
		return SearchReadResult{Kind: SearchReadStreamFromDisk}, nil
	}

	sample := data[:min(len(data), 8192)]
	isBin := isBinarySample(sample)
	if w != nil && (!w.Active() || w.ContentEpoch() != cEpoch) {
		wID = 0
		cEpoch = 0
	}

	sh.mu.Lock()
	if sh.invalGen == startInvalGen {
		sh.insertLocked(key, size, mtimeNs, wID, cEpoch, isBin, data)
	}
	sh.mu.Unlock()

	if isBin {
		return SearchReadResult{Kind: SearchReadSkipBinary}, nil
	}
	return SearchReadResult{Kind: SearchReadBytes, Data: data}, nil
}

// CacheStats returns lightweight hit/miss telemetry for diagnostics and tests.
type CacheStats struct {
	TreeHits      uint64
	TreeMisses    uint64
	ContentHits   uint64
	ContentMisses uint64
	ContentBytes  int
}

// Stats returns a snapshot of cache counters.
func (c *WorkspaceCache) Stats() CacheStats {
	if c == nil {
		return CacheStats{}
	}
	st := CacheStats{
		TreeHits:   c.treeHits.Load(),
		TreeMisses: c.treeMisses.Load(),
	}
	for _, sh := range c.shards {
		st.ContentHits += sh.hits.Load()
		st.ContentMisses += sh.misses.Load()
		sh.mu.RLock()
		st.ContentBytes += sh.totalBytes
		sh.mu.RUnlock()
	}
	return st
}
