package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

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
	canon := CanonicalPath(projectRoot)
	sum := sha256.Sum256([]byte(canon))
	key := hex.EncodeToString(sum[:8])
	return filepath.Join(base, "sessions", key+".json")
}
