//go:build !unix && !windows

package filelock

import (
	"path/filepath"
	"strings"
)

// ResolveTarget resolves symlinks on path (or its parent directory if path does not exist yet).
func ResolveTarget(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}

// Acquire is a no-op fallback on unsupported platforms.
func Acquire(string) (func(), error) {
	return func() {}, nil
}
