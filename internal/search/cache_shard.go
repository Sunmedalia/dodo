package search

import (
	"bytes"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

type contentEntry struct {
	size         int64
	mtimeNs      int64
	watcherID    uint64
	contentEpoch uint64
	genNum       uint64
	isBinary     bool
	refCount     atomic.Uint32
	data         []byte
}

func (e *contentEntry) costBytes() int {
	if e.isBinary {
		return binarySentinelCostBytes
	}
	return len(e.data)
}

type clockNode struct {
	key string
	gen uint64
}

type contentShard struct {
	mu         sync.RWMutex
	entries    map[string]*contentEntry
	ring       []clockNode
	nextGen    uint64
	invalGen   uint64 // monotonic counter bumped on every invalidation to prevent stale cold-miss inserts
	totalBytes int
	maxBytes   int
	hits       atomic.Uint64
	misses     atomic.Uint64
}

func newContentShard(maxBytes int) *contentShard {
	return &contentShard{
		entries:  make(map[string]*contentEntry, 64),
		maxBytes: maxBytes,
	}
}

func touchContentEntry(e *contentEntry) {
	for {
		cur := e.refCount.Load()
		if cur >= maxClockRef {
			return
		}
		if e.refCount.CompareAndSwap(cur, cur+1) {
			return
		}
	}
}

func (s *contentShard) compactLocked() {
	if len(s.ring) <= len(s.entries)*2+128 {
		return
	}
	kept := s.ring[:0]
	for _, n := range s.ring {
		if e, ok := s.entries[n.key]; ok && e.genNum == n.gen {
			kept = append(kept, n)
		}
	}
	s.ring = kept
}

func (s *contentShard) insertLocked(key string, size, mtimeNs int64, watcherID, contentEpoch uint64, isBinary bool, data []byte) {
	blen := len(data)
	if isBinary {
		blen = binarySentinelCostBytes
		data = nil
	}
	if (!isBinary && blen > maxSingleCachedFileBytes) || blen > s.maxBytes {
		s.removeLocked(key)
		return
	}
	if existing, ok := s.entries[key]; ok {
		newTotal := s.totalBytes - existing.costBytes() + blen
		if newTotal <= s.maxBytes {
			existing.size = size
			existing.mtimeNs = mtimeNs
			existing.watcherID = watcherID
			existing.contentEpoch = contentEpoch
			existing.isBinary = isBinary
			existing.data = data
			touchContentEntry(existing)
			s.totalBytes = newTotal
			return
		}
		s.totalBytes -= existing.costBytes()
		delete(s.entries, key)
	}

	maxSpins := len(s.ring)*(maxClockRef+1) + 4
	for spins := 0; s.totalBytes+blen > s.maxBytes && spins < maxSpins && len(s.ring) > 0; spins++ {
		head := s.ring[0]
		s.ring = s.ring[1:]
		e, ok := s.entries[head.key]
		if !ok || e.genNum != head.gen {
			continue
		}
		if rc := e.refCount.Load(); rc > 0 {
			e.refCount.Store(rc - 1)
			s.ring = append(s.ring, head)
			continue
		}
		s.totalBytes -= e.costBytes()
		delete(s.entries, head.key)
	}
	if s.totalBytes+blen > s.maxBytes {
		return
	}
	s.nextGen++
	gen := s.nextGen
	s.totalBytes += blen
	s.ring = append(s.ring, clockNode{key: key, gen: gen})
	s.entries[key] = &contentEntry{
		size:         size,
		mtimeNs:      mtimeNs,
		watcherID:    watcherID,
		contentEpoch: contentEpoch,
		genNum:       gen,
		isBinary:     isBinary,
		data:         data,
	}
	s.compactLocked()
}

func (s *contentShard) removeLocked(key string) {
	s.invalGen++
	if old, ok := s.entries[key]; ok {
		s.totalBytes -= old.costBytes()
		delete(s.entries, key)
		s.compactLocked()
	}
}

func (s *contentShard) removeUnderLocked(prefixClean, prefixSlash string) {
	s.invalGen++
	if len(s.entries) == 0 || prefixClean == "" {
		return
	}
	removedAny := false
	for k, e := range s.entries {
		if k == prefixClean || strings.HasPrefix(k, prefixSlash) {
			s.totalBytes -= e.costBytes()
			delete(s.entries, k)
			removedAny = true
		}
	}
	if removedAny {
		s.compactLocked()
	}
}

func (s *contentShard) clearLocked() {
	s.invalGen++
	clear(s.entries)
	s.ring = s.ring[:0]
	s.totalBytes = 0
}

func normalizeCacheKey(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		clean = strings.TrimPrefix(clean, `\\?\`)
		return strings.ToLower(clean)
	}
	return clean
}

func cacheKeyWithSep(clean string) string {
	sep := string(filepath.Separator)
	if strings.HasSuffix(clean, sep) {
		return clean
	}
	return clean + sep
}

func canonicalCacheRoot(root string) string {
	return canonicalCachePath(root)
}

// canonicalCachePath resolves abs + symlinks, walking up to the nearest
// existing ancestor when p itself has already been deleted (or not yet created)
// so macOS /var -> /private/var symlinks and Windows 8.3/junction paths always
// match cached tree and watcher keys.
func canonicalCachePath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if realPath, err := filepath.EvalSymlinks(p); err == nil && realPath != "" {
		return filepath.Clean(realPath)
	}
	cur := p
	var missing []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
		if realAnc, err := filepath.EvalSymlinks(cur); err == nil && realAnc != "" {
			for i := len(missing) - 1; i >= 0; i-- {
				realAnc = filepath.Join(realAnc, missing[i])
			}
			return filepath.Clean(realAnc)
		}
	}
}

func cacheKeysForPath(absPath string) []string {
	rawKey := normalizeCacheKey(absPath)
	canonKey := normalizeCacheKey(canonicalCachePath(absPath))
	if canonKey == "" || canonKey == rawKey {
		return []string{rawKey}
	}
	return []string{rawKey, canonKey}
}

func shardIndexForKey(key string) int {
	var h uint64 = 0xcbf29ce484222325
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 0x00000100000001b3
	}
	h ^= h >> 30
	h *= 0xbf58476d1ce4e5b9
	h ^= h >> 31
	return int(h & (cacheShardCount - 1))
}

func isBinarySample(sample []byte) bool {
	if len(sample) >= 2 && ((sample[0] == 0xFF && sample[1] == 0xFE) || (sample[0] == 0xFE && sample[1] == 0xFF)) {
		return false
	}
	return bytes.IndexByte(sample, 0) >= 0
}
