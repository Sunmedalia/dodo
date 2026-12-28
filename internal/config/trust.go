package config

import (
	"path/filepath"
	"strings"

	"dodo/internal/pathcanon"
)

// IsLocalFolderTrusted reports whether dir equals or lies inside any directory
// listed in trustedFolders.
func IsLocalFolderTrusted(trustedFolders []string, dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" || strings.HasPrefix(dir, "ssh://") || len(trustedFolders) == 0 {
		return false
	}
	target := pathcanon.Canonical(dir)
	for _, tf := range trustedFolders {
		tf = strings.TrimSpace(tf)
		if tf == "" || strings.HasPrefix(tf, "ssh://") {
			continue
		}
		base := pathcanon.Canonical(tf)
		rel, err := filepath.Rel(base, target)
		if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
			return true
		}
	}
	return false
}
