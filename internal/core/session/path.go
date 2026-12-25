package session

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// canonicalPath returns an absolute, clean path with symlinks resolved on the
// longest existing prefix so /tmp and /private/tmp (or non-existent files inside
// symlinked dirs) always compare equal. Filesystem whitespace is preserved verbatim.
func canonicalPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(real)
	}
	// Resolve symlinks on the longest existing ancestor when leaf doesn't exist yet.
	cur := path
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
	}
}

// DefaultSessionSnapshotPath returns the per-project session snapshot file path
// under the user's Dodo config directory (leaving the repository clean).
func DefaultSessionSnapshotPath(cfgDir, projectRoot string) string {
	base := strings.TrimSpace(cfgDir)
	if base == "" {
		if uc, err := os.UserConfigDir(); err == nil && uc != "" {
			base = filepath.Join(uc, "dodo")
		} else {
			base = ".dodo"
		}
	}
	canon := canonicalPath(projectRoot)
	sum := sha256.Sum256([]byte(canon))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "sessions", key+".json")
}

// DefaultSnapshotPath is an alias for DefaultSessionSnapshotPath.
func DefaultSnapshotPath(cfgDir, projectRoot string) string {
	return DefaultSessionSnapshotPath(cfgDir, projectRoot)
}
