package core

import (
	"strconv"
	"strings"

	"dodo/internal/daemon"
)

const (
	UIDPrefixWorkspace = daemon.UIDPrefixWorkspace
	UIDPrefixTab       = daemon.UIDPrefixTab
	UIDPrefixPane      = daemon.UIDPrefixPane
)

// NewEntityUID generates a short, opaque, URL-safe unique identifier with a
// typed prefix (e.g. "ws_9f2a8c1b", "tb_3d7e10a4", "pn_7c1e4a09").
func NewEntityUID(prefix string) string { return daemon.NewEntityUID(prefix) }

// ValidEntityUID reports whether s is a well-formed opaque UID for prefix.
func ValidEntityUID(s, prefix string) bool { return daemon.ValidEntityUID(s, prefix) }

// WorkspaceRef formats the canonical scoped workspace handle (e.g. "w1").
func WorkspaceRef(wsID int) string { return daemon.WorkspaceRef(wsID) }

// TabRef formats the canonical scoped tab handle (e.g. "w1:t2").
func TabRef(wsID, tabID int) string { return daemon.TabRef(wsID, tabID) }

// PaneRef formats the canonical scoped pane handle (e.g. "w1:t2:p5").
func PaneRef(wsID, tabID, paneID int) string { return daemon.PaneRef(wsID, tabID, paneID) }

// ScopedRefKind identifies the granularity of a parsed canonical ref.
type ScopedRefKind = daemon.ScopedRefKind

const (
	ScopedRefWorkspace = daemon.ScopedRefWorkspace
	ScopedRefTab       = daemon.ScopedRefTab
	ScopedRefPane      = daemon.ScopedRefPane
)

// ScopedRef represents a parsed canonical handle such as "w1", "w1:t2", or "w1:t2:p5".
type ScopedRef = daemon.ScopedRef

// ParseScopedRef parses canonical scoped handles ("w<N>", "w<N>:t<M>", "w<N>:t<M>:p<K>").
func ParseScopedRef(raw string) (ScopedRef, bool) { return daemon.ParseScopedRef(raw) }

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parsePrefixedPositiveInt(s string, prefix byte) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 2 {
		return 0, false
	}
	c := s[0]
	if c != prefix && c != prefix-('a'-'A') {
		return 0, false
	}
	if !isAllDigits(s[1:]) {
		return 0, false
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
