//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	kqueueVnodeNotes      = unix.NOTE_DELETE | unix.NOTE_WRITE | unix.NOTE_RENAME | unix.NOTE_EXTEND
	maxKqueueChildWatches = 1024
)

var errKqueueClosed = errors.New("kqueue watcher closed")

type kqueueWatch struct {
	fd        int
	path      string
	parentDir string
	isDir     bool
}

type dirEntrySig struct {
	dev uint64
	ino uint64
	ok  bool
}

// kqueueBackend is a leak-free, deadlock-free native kqueue watcher for macOS/BSD.
//
// Upstream fsnotify@v1.9.0's kqueue backend has multiple permanent FD leaks:
//  1. kqueue.Close() marks isClosed=true before calling Remove(), causing Remove()
//     to return early without closing any watched directory or child file FDs.
//  2. Concurrent dirChange() and Add()->watchDirectoryFiles() race on the same
//     child path without locking, overwriting w.path[child] and orphaning the
//     earlier FD forever, and Add() leaks opened FDs if watchDirectoryFiles fails
//     on a concurrently deleted file.
//  3. kqueue.Close() returns asynchronously before readEvents() exits and closes
//     kq/closepipe[0] or stops opening new child FDs.
//
// kqueueBackend owns every FD under mu, rejects late registrations once closed
// or once a parent directory is unwatched, and synchronously closes every
// watched FD, kq, and closepipe before Close() returns.
type kqueueBackend struct {
	kq        int
	closepipe [2]int

	maxChildren int
	events      chan watchBackendEvent
	errors      chan error
	quit        chan struct{}
	readDone    chan struct{}

	mu          sync.Mutex
	closed      bool
	byFD        map[int]kqueueWatch
	byPath      map[string]int
	watchedDirs map[string]struct{}
	children    map[string]map[int]struct{}
	dirEntries  map[string]map[string]dirEntrySig

	opWg sync.WaitGroup
}

func newWatchBackend(maxDirs int) (watchBackend, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(kq)

	var closepipe [2]int
	if err := unix.Pipe(closepipe[:]); err != nil {
		_ = unix.Close(kq)
		return nil, err
	}
	unix.CloseOnExec(closepipe[0])
	unix.CloseOnExec(closepipe[1])

	var changes [1]unix.Kevent_t
	unix.SetKevent(&changes[0], closepipe[0], unix.EVFILT_READ, unix.EV_ADD|unix.EV_ENABLE|unix.EV_ONESHOT)
	if _, err := unix.Kevent(kq, changes[:], nil, nil); err != nil {
		_ = unix.Close(kq)
		_ = unix.Close(closepipe[0])
		_ = unix.Close(closepipe[1])
		return nil, err
	}

	maxChildren := max(maxDirs*16, 256)
	if maxChildren > maxKqueueChildWatches {
		maxChildren = maxKqueueChildWatches
	}

	b := &kqueueBackend{
		kq:          kq,
		closepipe:   closepipe,
		maxChildren: maxChildren,
		events:      make(chan watchBackendEvent, 32),
		errors:      make(chan error, 8),
		quit:        make(chan struct{}),
		readDone:    make(chan struct{}),
		byFD:        make(map[int]kqueueWatch),
		byPath:      make(map[string]int),
		watchedDirs: make(map[string]struct{}),
		children:    make(map[string]map[int]struct{}),
		dirEntries:  make(map[string]map[string]dirEntrySig),
	}
	go b.readEvents()
	return b, nil
}

func (b *kqueueBackend) Events() <-chan watchBackendEvent { return b.events }
func (b *kqueueBackend) Errors() <-chan error             { return b.errors }

func (b *kqueueBackend) isClosed() bool {
	select {
	case <-b.quit:
		return true
	default:
		return false
	}
}

func (b *kqueueBackend) beginOp() bool {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	b.opWg.Add(1)
	b.mu.Unlock()
	return true
}

func (b *kqueueBackend) Add(dir string) error {
	if !b.beginOp() {
		return errKqueueClosed
	}
	defer b.opWg.Done()

	dir = filepath.Clean(dir)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return errKqueueClosed
	}
	if _, ok := b.watchedDirs[dir]; ok {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	fd, err := openKqueueFD(dir, false)
	if err != nil {
		return err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return errKqueueClosed
	}
	if _, ok := b.watchedDirs[dir]; ok {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return nil
	}
	if err := b.registerVnodeLocked(fd, unix.EV_ADD|unix.EV_CLEAR|unix.EV_ENABLE, kqueueVnodeNotes); err != nil {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return err
	}
	b.watchedDirs[dir] = struct{}{}
	b.byFD[fd] = kqueueWatch{fd: fd, path: dir, isDir: true}
	b.byPath[dir] = fd
	b.children[dir] = make(map[int]struct{})
	b.dirEntries[dir] = make(map[string]dirEntrySig)
	b.mu.Unlock()

	// Populate initial directory snapshot and child file watches without
	// failing Add() if transient files appear/disappear concurrently.
	b.syncDirChildren(dir, false)
	return nil
}

func (b *kqueueBackend) Remove(dir string) error {
	if !b.beginOp() {
		return nil
	}
	defer b.opWg.Done()

	dir = filepath.Clean(dir)
	b.mu.Lock()
	if !b.closed {
		b.removeDirLocked(dir)
	}
	b.mu.Unlock()
	return nil
}

func (b *kqueueBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.quit)
	if b.closepipe[1] >= 0 {
		_ = unix.Close(b.closepipe[1])
		b.closepipe[1] = -1
	}
	b.mu.Unlock()

	b.opWg.Wait()
	<-b.readDone
	return nil
}

func openKqueueFD(path string, noFollow bool) (int, error) {
	flags := kqueueOpenMode
	if noFollow {
		flags |= unix.O_NOFOLLOW
	}
	for {
		fd, err := unix.Open(path, flags, 0)
		if err == nil {
			return fd, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return -1, err
	}
}

func (b *kqueueBackend) registerVnodeLocked(fd int, flags uint16, fflags uint32) error {
	if b.kq < 0 {
		return errKqueueClosed
	}
	var ch [1]unix.Kevent_t
	unix.SetKevent(&ch[0], fd, unix.EVFILT_VNODE, int(flags))
	ch[0].Fflags = fflags
	_, err := unix.Kevent(b.kq, ch[:], nil, nil)
	return err
}

func (b *kqueueBackend) closeWatchFDLocked(fd int) {
	if b.kq >= 0 {
		var ch [1]unix.Kevent_t
		unix.SetKevent(&ch[0], fd, unix.EVFILT_VNODE, unix.EV_DELETE)
		_, _ = unix.Kevent(b.kq, ch[:], nil, nil)
	}
	_ = unix.Close(fd)
}

func (b *kqueueBackend) removeDirLocked(dir string) {
	delete(b.watchedDirs, dir)
	delete(b.dirEntries, dir)

	if fd, ok := b.byPath[dir]; ok {
		b.closeWatchFDLocked(fd)
		delete(b.byPath, dir)
		delete(b.byFD, fd)
	}
	if childFDs, ok := b.children[dir]; ok {
		for cfd := range childFDs {
			if info, exists := b.byFD[cfd]; exists {
				if cur, mapped := b.byPath[info.path]; mapped && cur == cfd {
					delete(b.byPath, info.path)
				}
				delete(b.byFD, cfd)
			}
			b.closeWatchFDLocked(cfd)
		}
		delete(b.children, dir)
	}
}

func (b *kqueueBackend) removeChildFDLocked(fd int) {
	info, ok := b.byFD[fd]
	if !ok {
		return
	}
	delete(b.byFD, fd)
	if cur, mapped := b.byPath[info.path]; mapped && cur == fd {
		delete(b.byPath, info.path)
	}
	if childFDs, ok := b.children[info.parentDir]; ok {
		delete(childFDs, fd)
	}
	b.closeWatchFDLocked(fd)
}

func (b *kqueueBackend) removeWatchIfFD(path string, fd int) {
	b.mu.Lock()
	if info, ok := b.byFD[fd]; ok && info.path == path {
		b.removeChildFDLocked(fd)
	}
	b.mu.Unlock()
}

func (b *kqueueBackend) addChildWatch(dir, childPath string) bool {
	if b.isClosed() {
		return false
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	if _, ok := b.watchedDirs[dir]; !ok {
		b.mu.Unlock()
		return false
	}
	if _, exists := b.byPath[childPath]; exists {
		b.mu.Unlock()
		return true
	}
	if len(b.byFD)-len(b.watchedDirs) >= b.maxChildren {
		b.mu.Unlock()
		return false
	}
	b.mu.Unlock()

	fd, err := openKqueueFD(childPath, true)
	if err != nil {
		if errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE) {
			return false
		}
		return true
	}

	var stFD unix.Stat_t
	if err := unix.Fstat(fd, &stFD); err != nil || (stFD.Mode&unix.S_IFMT) != unix.S_IFREG {
		_ = unix.Close(fd)
		return true
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return false
	}
	if _, ok := b.watchedDirs[dir]; !ok {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return false
	}
	if _, exists := b.byPath[childPath]; exists {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return true
	}
	if len(b.byFD)-len(b.watchedDirs) >= b.maxChildren {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return false
	}
	if err := b.registerVnodeLocked(fd, unix.EV_ADD|unix.EV_CLEAR|unix.EV_ENABLE, kqueueVnodeNotes); err != nil {
		b.mu.Unlock()
		_ = unix.Close(fd)
		return true
	}
	b.byFD[fd] = kqueueWatch{fd: fd, path: childPath, parentDir: dir, isDir: false}
	b.byPath[childPath] = fd
	if b.children[dir] == nil {
		b.children[dir] = make(map[int]struct{})
	}
	b.children[dir][fd] = struct{}{}
	b.mu.Unlock()

	// Catch unlink/replace that occurred between Open and EV_ADD so unlinked
	// descriptors do not linger while the watcher remains open.
	var stPath unix.Stat_t
	if err := unix.Lstat(childPath, &stPath); err != nil || stPath.Dev != stFD.Dev || stPath.Ino != stFD.Ino {
		b.removeWatchIfFD(childPath, fd)
	}
	return true
}

func (b *kqueueBackend) syncDirChildren(dir string, emitEvents bool) {
	if b.isClosed() {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	current := make(map[string]dirEntrySig, len(entries))
	regularFiles := make([]string, 0, len(entries))
	for _, entry := range entries {
		if b.isClosed() {
			return
		}
		name := entry.Name()
		typ := entry.Type()
		var sig dirEntrySig
		if fi, infoErr := entry.Info(); infoErr == nil {
			dev, ino, ok := fileIdentity(fi)
			sig = dirEntrySig{dev: dev, ino: ino, ok: ok}
			if typ == 0 {
				typ = fi.Mode().Type()
			}
		}
		current[name] = sig
		if typ.IsRegular() {
			regularFiles = append(regularFiles, name)
		}
	}

	var added, replaced, removed []string
	var needWatch []string

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if _, ok := b.watchedDirs[dir]; !ok {
		b.mu.Unlock()
		return
	}
	prev := b.dirEntries[dir]
	if prev == nil {
		prev = make(map[string]dirEntrySig, len(current))
		b.dirEntries[dir] = prev
	}

	for name, curSig := range current {
		prevSig, existed := prev[name]
		if !existed {
			added = append(added, name)
		} else if curSig.ok && prevSig.ok && (curSig.dev != prevSig.dev || curSig.ino != prevSig.ino) {
			replaced = append(replaced, name)
			// Close stale child FD pointing to the unlinked inode.
			childPath := filepath.Join(dir, name)
			if oldFD, watched := b.byPath[childPath]; watched {
				b.removeChildFDLocked(oldFD)
			}
		}
	}
	for name := range prev {
		if _, stillPresent := current[name]; !stillPresent {
			removed = append(removed, name)
		}
	}

	clear(prev)
	for name, sig := range current {
		prev[name] = sig
	}

	// Close any child FDs whose filenames disappeared from the directory.
	if childFDs := b.children[dir]; childFDs != nil {
		var staleFDs []int
		for cfd := range childFDs {
			info, ok := b.byFD[cfd]
			if !ok {
				delete(childFDs, cfd)
				continue
			}
			if _, stillPresent := current[filepath.Base(info.path)]; !stillPresent {
				staleFDs = append(staleFDs, cfd)
			}
		}
		for _, cfd := range staleFDs {
			b.removeChildFDLocked(cfd)
		}
	}

	for _, name := range regularFiles {
		childPath := filepath.Join(dir, name)
		if _, watched := b.byPath[childPath]; !watched {
			needWatch = append(needWatch, childPath)
		}
	}
	b.mu.Unlock()

	if emitEvents {
		for _, name := range removed {
			if !b.sendEvent(watchBackendEvent{Path: filepath.Join(dir, name), Op: WatchRemove}) {
				return
			}
		}
		for _, name := range added {
			if !b.sendEvent(watchBackendEvent{Path: filepath.Join(dir, name), Op: WatchCreate}) {
				return
			}
		}
		for _, name := range replaced {
			if !b.sendEvent(watchBackendEvent{Path: filepath.Join(dir, name), Op: WatchCreate | WatchWrite}) {
				return
			}
		}
	}

	for _, childPath := range needWatch {
		if !b.addChildWatch(dir, childPath) {
			break
		}
	}
}

func (b *kqueueBackend) sendEvent(ev watchBackendEvent) bool {
	if ev.Op == 0 || ev.Path == "" {
		return true
	}
	select {
	case <-b.quit:
		return false
	case b.events <- ev:
		return true
	}
}

func (b *kqueueBackend) sendError(err error) bool {
	if err == nil {
		return true
	}
	select {
	case <-b.quit:
		return false
	case b.errors <- err:
		return true
	}
}

func (b *kqueueBackend) readEvents() {
	defer func() {
		b.mu.Lock()
		for fd := range b.byFD {
			_ = unix.Close(fd)
		}
		clear(b.byFD)
		clear(b.byPath)
		clear(b.watchedDirs)
		clear(b.children)
		clear(b.dirEntries)
		if b.kq >= 0 {
			_ = unix.Close(b.kq)
			b.kq = -1
		}
		if b.closepipe[0] >= 0 {
			_ = unix.Close(b.closepipe[0])
			b.closepipe[0] = -1
		}
		b.mu.Unlock()

		close(b.events)
		close(b.errors)
		close(b.readDone)
	}()

	eventBuf := make([]unix.Kevent_t, 32)
	for {
		if b.isClosed() {
			return
		}
		n, err := unix.Kevent(b.kq, nil, eventBuf, nil)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if b.isClosed() {
				return
			}
			if !b.sendError(err) {
				return
			}
			continue
		}

		for i := 0; i < n; i++ {
			if b.isClosed() {
				return
			}
			ev := eventBuf[i]
			wd := int(ev.Ident)
			if ev.Filter == unix.EVFILT_READ && wd == b.closepipe[0] {
				return
			}

			b.mu.Lock()
			info, ok := b.byFD[wd]
			b.mu.Unlock()
			if !ok {
				continue
			}

			mask := uint32(ev.Fflags)
			if info.isDir {
				if mask&(unix.NOTE_DELETE|unix.NOTE_RENAME) != 0 {
					b.mu.Lock()
					b.removeDirLocked(info.path)
					b.mu.Unlock()
					var op WatchOp
					if mask&unix.NOTE_DELETE != 0 {
						op |= WatchRemove
					}
					if mask&unix.NOTE_RENAME != 0 {
						op |= WatchRename
					}
					if !b.sendEvent(watchBackendEvent{Path: info.path, Op: op}) {
						return
					}
					continue
				}
				if mask&(unix.NOTE_WRITE|unix.NOTE_EXTEND) != 0 {
					b.syncDirChildren(info.path, true)
				}
				continue
			}

			// Child regular file event.
			if mask&(unix.NOTE_DELETE|unix.NOTE_RENAME) != 0 {
				b.mu.Lock()
				b.removeChildFDLocked(wd)
				b.mu.Unlock()

				if fi, lerr := os.Lstat(info.path); lerr == nil && !fi.IsDir() {
					// File was atomically replaced in place (e.g. rename tmp -> target).
					dev, ino, sigOK := fileIdentity(fi)
					b.mu.Lock()
					if entries := b.dirEntries[info.parentDir]; entries != nil {
						entries[filepath.Base(info.path)] = dirEntrySig{dev: dev, ino: ino, ok: sigOK}
					}
					b.mu.Unlock()
					if !b.sendEvent(watchBackendEvent{Path: info.path, Op: WatchCreate | WatchWrite}) {
						return
					}
					if fi.Mode().IsRegular() {
						b.addChildWatch(info.parentDir, info.path)
					}
					continue
				}

				b.mu.Lock()
				if entries := b.dirEntries[info.parentDir]; entries != nil {
					delete(entries, filepath.Base(info.path))
				}
				b.mu.Unlock()
				var op WatchOp
				if mask&unix.NOTE_DELETE != 0 {
					op |= WatchRemove
				}
				if mask&unix.NOTE_RENAME != 0 {
					op |= WatchRename
				}
				if !b.sendEvent(watchBackendEvent{Path: info.path, Op: op}) {
					return
				}
				continue
			}

			if mask&(unix.NOTE_WRITE|unix.NOTE_EXTEND) != 0 {
				if !b.sendEvent(watchBackendEvent{Path: info.path, Op: WatchWrite}) {
					return
				}
			}
		}
	}
}
