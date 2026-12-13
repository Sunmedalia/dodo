//go:build unix

package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// ResolveTarget resolves symlinks on path (or its parent directory if path does
// not yet exist) so symlink aliases and canonical targets serialize on the same
// lock file and preserve dotfiles symlinks on atomic rename.
func ResolveTarget(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	dir := filepath.Dir(path)
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(realDir, filepath.Base(path))
	}
	return filepath.Clean(path)
}

// Acquire takes an exclusive cross-process advisory file lock on
// ResolveTarget(path) + ".lock". Callers must also hold any necessary
// in-process synchronization if goroutines in the same process contend.
func Acquire(path string) (func(), error) {
	target := ResolveTarget(path)
	if target == "" {
		return nil, fmt.Errorf("filelock: empty path")
	}
	lockPath := target + ".lock"
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}, nil
}
