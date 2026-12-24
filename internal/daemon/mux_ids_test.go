package daemon

import (
	"strings"
	"testing"
)

func TestNewAndValidEntityUID(t *testing.T) {
	for _, prefix := range []string{UIDPrefixWorkspace, UIDPrefixTab, UIDPrefixPane} {
		uid := NewEntityUID(prefix)
		if !strings.HasPrefix(uid, prefix) {
			t.Fatalf("NewEntityUID(%q) = %q, missing prefix", prefix, uid)
		}
		if !ValidEntityUID(uid, prefix) {
			t.Fatalf("ValidEntityUID(%q, %q) = false, want true", uid, prefix)
		}
	}

	cases := []struct {
		s      string
		prefix string
		want   bool
	}{
		{"pn_9f2a8c1b", UIDPrefixPane, true},
		{"  TB_3D7E10A4  ", UIDPrefixTab, false}, // prefix check is case-sensitive
		{"  tb_3D7E10A4  ", UIDPrefixTab, true},
		{"ws_12345", UIDPrefixWorkspace, false},                      // too short (<6)
		{"ws_123456", UIDPrefixWorkspace, true},                      // min len 6
		{"ws_" + strings.Repeat("a", 32), UIDPrefixWorkspace, true},  // max len 32
		{"ws_" + strings.Repeat("a", 33), UIDPrefixWorkspace, false}, // too long (>32)
		{"ws_12345g", UIDPrefixWorkspace, false},                     // non-hex
		{"pn_123456", UIDPrefixTab, false},                           // wrong prefix
		{"", UIDPrefixPane, false},
	}
	for _, tc := range cases {
		if got := ValidEntityUID(tc.s, tc.prefix); got != tc.want {
			t.Errorf("ValidEntityUID(%q, %q) = %v, want %v", tc.s, tc.prefix, got, tc.want)
		}
	}
}

func TestScopedRefFormatAndParse(t *testing.T) {
	if got := WorkspaceRef(0); got != "" {
		t.Errorf("WorkspaceRef(0) = %q, want empty", got)
	}
	if got := WorkspaceRef(2); got != "w2" {
		t.Errorf("WorkspaceRef(2) = %q, want w2", got)
	}
	if got := TabRef(2, 3); got != "w2:t3" {
		t.Errorf("TabRef(2, 3) = %q, want w2:t3", got)
	}
	if got := TabRef(2, 0); got != "" {
		t.Errorf("TabRef(2, 0) = %q, want empty", got)
	}
	if got := PaneRef(2, 3, 5); got != "w2:t3:p5" {
		t.Errorf("PaneRef(2, 3, 5) = %q, want w2:t3:p5", got)
	}
	if got := PaneRef(0, 3, 5); got != "" {
		t.Errorf("PaneRef(0, 3, 5) = %q, want empty", got)
	}

	valid := []struct {
		raw  string
		want ScopedRef
	}{
		{"w1", ScopedRef{Kind: ScopedRefWorkspace, WorkspaceID: 1}},
		{" W12 ", ScopedRef{Kind: ScopedRefWorkspace, WorkspaceID: 12}},
		{"w1:t2", ScopedRef{Kind: ScopedRefTab, WorkspaceID: 1, TabID: 2}},
		{"W1:T9", ScopedRef{Kind: ScopedRefTab, WorkspaceID: 1, TabID: 9}},
		{"w1:t2:p5", ScopedRef{Kind: ScopedRefPane, WorkspaceID: 1, TabID: 2, PaneID: 5}},
		{"W3:T4:P10", ScopedRef{Kind: ScopedRefPane, WorkspaceID: 3, TabID: 4, PaneID: 10}},
	}
	for _, tc := range valid {
		got, ok := ParseScopedRef(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseScopedRef(%q) = (%+v, %v), want (%+v, true)", tc.raw, got, ok, tc.want)
		}
	}

	for _, bad := range []string{"", "w0", "w-1", "t1", "w1:p2", "w1:t0", "w1:t2:p0", "w1:t2:p3:x4", "w1:t2:pabc"} {
		if got, ok := ParseScopedRef(bad); ok {
			t.Errorf("ParseScopedRef(%q) = (%+v, true), want false", bad, got)
		}
	}
}
