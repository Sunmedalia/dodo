//go:build windows

package filelock

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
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

// Acquire takes an exclusive cross-process file lock on ResolveTarget(path) + ".lock".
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
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, nil
}
