package search

import (
	"strings"
	"time"
)

type dirWatcher interface {
	ID() uint64
	Active() bool
	CoversDir(canonDir string) bool
	TreeEpoch() uint64
	ContentEpoch() uint64
	BumpTreeEpoch()
	BumpContentEpoch()
	Stop()
}

type watchedRoot struct {
	root     string
	keyClean string
	keySlash string
	watcher  dirWatcher
}

type watchStartInFlight struct {
	done chan struct{}
	w    dirWatcher
}

func (c *WorkspaceCache) ensureWatcher(canonRoot string) dirWatcher {
	if !c.Enabled() {
		return nil
	}
	keyClean := normalizeCacheKey(canonRoot)
	c.watchMu.RLock()
	for _, wr := range c.watchers {
		if wr.watcher != nil && wr.watcher.Active() && (wr.keyClean == keyClean || (strings.HasPrefix(keyClean, wr.keySlash) && wr.watcher.CoversDir(canonRoot))) {
			w := wr.watcher
			c.watchMu.RUnlock()
			return w
		}
	}
	if until, failed := c.failedWatchUntil[keyClean]; failed && time.Now().Before(until) {
		c.watchMu.RUnlock()
		return nil
	}
	c.watchMu.RUnlock()

	// Deduplicate concurrent watcher startups per root WITHOUT holding c.watchMu
	// across recursive filesystem scans so other workspaces stay completely unblocked.
	c.watchStartMu.Lock()
	if inflight, ok := c.watchInFlight[keyClean]; ok {
		c.watchStartMu.Unlock()
		<-inflight.done
		if inflight.w != nil && inflight.w.Active() {
			return inflight.w
		}
		return nil
	}
	inflight := &watchStartInFlight{done: make(chan struct{})}
	if c.watchInFlight == nil {
		c.watchInFlight = make(map[string]*watchStartInFlight, 4)
	}
	c.watchInFlight[keyClean] = inflight
	c.watchStartMu.Unlock()

	defer func() {
		close(inflight.done)
		c.watchStartMu.Lock()
		delete(c.watchInFlight, keyClean)
		c.watchStartMu.Unlock()
	}()

	// Re-check after winning the per-root slot.
	c.watchMu.RLock()
	if !c.Enabled() {
		c.watchMu.RUnlock()
		return nil
	}
	for _, wr := range c.watchers {
		if wr.watcher != nil && wr.watcher.Active() && (wr.keyClean == keyClean || (strings.HasPrefix(keyClean, wr.keySlash) && wr.watcher.CoversDir(canonRoot))) {
			inflight.w = wr.watcher
			c.watchMu.RUnlock()
			return wr.watcher
		}
	}
	if until, failed := c.failedWatchUntil[keyClean]; failed && time.Now().Before(until) {
		c.watchMu.RUnlock()
		return nil
	}
	c.watchMu.RUnlock()

	w := startPlatformDirWatcher(canonRoot, c)
	if w == nil {
		c.watchMu.Lock()
		if c.failedWatchUntil == nil {
			c.failedWatchUntil = make(map[string]time.Time, 4)
		}
		c.failedWatchUntil[keyClean] = time.Now().Add(watchFailBackoff)
		c.watchMu.Unlock()
		return nil
	}
	if c.closed.Load() {
		w.Stop()
		return nil
	}

	c.watchMu.Lock()
	if c.closed.Load() {
		c.watchMu.Unlock()
		w.Stop()
		return nil
	}
	delete(c.failedWatchUntil, keyClean)
	var evicted []dirWatcher
	// Replace inactive entry for same key or evict oldest when full.
	kept := c.watchers[:0]
	for _, wr := range c.watchers {
		if wr.keyClean == keyClean {
			if wr.watcher != nil {
				evicted = append(evicted, wr.watcher)
			}
			continue
		}
		kept = append(kept, wr)
	}
	c.watchers = kept
	for len(c.watchers) >= maxWatchedRoots {
		if c.watchers[0].watcher != nil {
			evicted = append(evicted, c.watchers[0].watcher)
		}
		c.watchers = c.watchers[1:]
	}
	c.watchers = append(c.watchers, watchedRoot{
		root:     canonRoot,
		keyClean: keyClean,
		keySlash: cacheKeyWithSep(keyClean),
		watcher:  w,
	})
	inflight.w = w
	c.watchMu.Unlock()

	for _, old := range evicted {
		old.Stop()
	}
	return w
}

func (c *WorkspaceCache) activeWatcherForKey(pathKey string) dirWatcher {
	c.watchMu.RLock()
	defer c.watchMu.RUnlock()
	for _, wr := range c.watchers {
		if wr.watcher == nil || !wr.watcher.Active() {
			continue
		}
		if pathKey == wr.keyClean || strings.HasPrefix(pathKey, wr.keySlash) {
			return wr.watcher
		}
	}
	return nil
}

// HasActiveWatcher reports whether canonRoot currently has an active recursive
// OS directory watcher keeping zero-syscall cache hits valid.
func (c *WorkspaceCache) HasActiveWatcher(root string) bool {
	if !c.Enabled() {
		return false
	}
	canon := canonicalCacheRoot(root)
	return c.ensureWatcher(canon) != nil
}

// attachWatcherForTest registers a custom dirWatcher for unit testing watched
// tree and content cache semantics on non-Windows platforms.
func (c *WorkspaceCache) attachWatcherForTest(root string, w dirWatcher) {
	canon := canonicalCacheRoot(root)
	keyClean := normalizeCacheKey(canon)
	c.watchMu.Lock()
	c.watchers = append(c.watchers, watchedRoot{
		root:     canon,
		keyClean: keyClean,
		keySlash: cacheKeyWithSep(keyClean),
		watcher:  w,
	})
	c.watchMu.Unlock()
}

// InvalidatePath synchronously evicts absPath (and any nested paths if it was
// a directory) from content shards and marks covering tree caches stale.
func (c *WorkspaceCache) InvalidatePath(absPath string, treeDirty bool) {
	if c == nil || absPath == "" {
		return
	}
	keys := cacheKeysForPath(absPath)
	for _, key := range keys {
		sh := c.shards[shardIndexForKey(key)]
		sh.mu.Lock()
		sh.removeLocked(key)
		sh.mu.Unlock()
	}
	if treeDirty {
		for _, key := range keys {
			c.invalidateTreesCovering(key)
		}
	}
}

// InvalidatePaths evicts a batch of modified paths (e.g. from LocalWatcher or
// ReadDirectoryChangesW) and optionally marks covering trees stale.
func (c *WorkspaceCache) InvalidatePaths(paths []string, treeDirty bool) {
	if c == nil || len(paths) == 0 {
		return
	}
	var byShard [cacheShardCount][]string
	var normKeys []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		for _, k := range cacheKeysForPath(p) {
			normKeys = append(normKeys, k)
			idx := shardIndexForKey(k)
			byShard[idx] = append(byShard[idx], k)
		}
	}
	for i := range byShard {
		if len(byShard[i]) == 0 {
			continue
		}
		sh := c.shards[i]
		sh.mu.Lock()
		for _, k := range byShard[i] {
			sh.removeLocked(k)
		}
		sh.mu.Unlock()
	}
	if treeDirty {
		for _, k := range normKeys {
			c.invalidateTreesCovering(k)
		}
	}
}

// InvalidatePrefix evicts all cached content and trees under dirPath.
func (c *WorkspaceCache) InvalidatePrefix(dirPath string) {
	if c == nil || dirPath == "" {
		return
	}
	for _, clean := range cacheKeysForPath(dirPath) {
		slash := cacheKeyWithSep(clean)
		for _, sh := range c.shards {
			sh.mu.Lock()
			sh.removeUnderLocked(clean, slash)
			sh.mu.Unlock()
		}
		c.invalidateTreesCovering(clean)
	}
}

// InvalidateAll clears every cached tree and content entry.
func (c *WorkspaceCache) InvalidateAll() {
	if c == nil {
		return
	}
	c.watchMu.RLock()
	for _, wr := range c.watchers {
		if wr.watcher != nil {
			wr.watcher.BumpTreeEpoch()
			wr.watcher.BumpContentEpoch()
		}
	}
	c.watchMu.RUnlock()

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

func (c *WorkspaceCache) invalidateTreesCovering(key string) {
	covers := func(root string) bool {
		return key == root || strings.HasPrefix(key, cacheKeyWithSep(root)) || strings.HasPrefix(root, cacheKeyWithSep(key))
	}
	c.watchMu.RLock()
	for _, wr := range c.watchers {
		if wr.watcher != nil && covers(wr.keyClean) {
			wr.watcher.BumpTreeEpoch()
		}
	}
	c.watchMu.RUnlock()

	c.treeMu.Lock()
	for tk := range c.trees {
		if covers(tk.rootKey) {
			delete(c.trees, tk)
		}
	}
	for tk := range c.inFlightTree {
		if covers(tk.rootKey) {
			delete(c.inFlightTree, tk)
		}
	}
	c.treeMu.Unlock()
}
