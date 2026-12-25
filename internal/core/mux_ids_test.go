package core

import (
	"testing"

	"dodo/internal/daemon"
)

func TestMuxIDsParityWithDaemon(t *testing.T) {
	t.Parallel()

	if UIDPrefixWorkspace != daemon.UIDPrefixWorkspace ||
		UIDPrefixTab != daemon.UIDPrefixTab ||
		UIDPrefixPane != daemon.UIDPrefixPane {
		t.Fatalf("UID prefixes diverged from daemon")
	}

	for _, prefix := range []string{UIDPrefixWorkspace, UIDPrefixTab, UIDPrefixPane} {
		uid := NewEntityUID(prefix)
		if !ValidEntityUID(uid, prefix) || !daemon.ValidEntityUID(uid, prefix) {
			t.Fatalf("NewEntityUID(%q) = %q failed validation", prefix, uid)
		}
		duid := daemon.NewEntityUID(prefix)
		if !ValidEntityUID(duid, prefix) {
			t.Fatalf("daemon.NewEntityUID(%q) = %q rejected by core.ValidEntityUID", prefix, duid)
		}
	}

	validCases := []struct {
		raw    string
		prefix string
	}{
		{"pn_9f2a8c1b", UIDPrefixPane},
		{"  tb_3D7E10A4  ", UIDPrefixTab},
		{"  TB_3D7E10A4  ", UIDPrefixTab},
		{"ws_12345", UIDPrefixWorkspace},
		{"ws_123456", UIDPrefixWorkspace},
		{"ws_12345g", UIDPrefixWorkspace},
		{"pn_123456", UIDPrefixTab},
		{"", UIDPrefixPane},
	}
	for _, tc := range validCases {
		gotCore := ValidEntityUID(tc.raw, tc.prefix)
		gotDaemon := daemon.ValidEntityUID(tc.raw, tc.prefix)
		if gotCore != gotDaemon {
			t.Fatalf("ValidEntityUID(%q, %q): core=%v daemon=%v", tc.raw, tc.prefix, gotCore, gotDaemon)
		}
	}

	for _, id := range []int{-1, 0, 1, 12} {
		if WorkspaceRef(id) != daemon.WorkspaceRef(id) {
			t.Fatalf("WorkspaceRef(%d): core=%q daemon=%q", id, WorkspaceRef(id), daemon.WorkspaceRef(id))
		}
		if TabRef(id, 2) != daemon.TabRef(id, 2) {
			t.Fatalf("TabRef(%d, 2): core=%q daemon=%q", id, TabRef(id, 2), daemon.TabRef(id, 2))
		}
		if PaneRef(id, 2, 3) != daemon.PaneRef(id, 2, 3) {
			t.Fatalf("PaneRef(%d, 2, 3): core=%q daemon=%q", id, PaneRef(id, 2, 3), daemon.PaneRef(id, 2, 3))
		}
	}

	refInputs := []string{
		"w1", " W12 ", "w1:t2", "W1:T9", "w1:t2:p5", "W3:T4:P10",
		"", "w0", "w1:t0", "w1:t1:p0", "t1", "p2", "w1:p2", "w1:t2:p3:x4", "w1:t2:p-1", "w1 :t2",
	}
	for _, raw := range refInputs {
		cg, cok := ParseScopedRef(raw)
		dg, dok := daemon.ParseScopedRef(raw)
		if cok != dok || string(cg.Kind) != string(dg.Kind) ||
			cg.WorkspaceID != dg.WorkspaceID || cg.TabID != dg.TabID || cg.PaneID != dg.PaneID {
			t.Fatalf("ParseScopedRef(%q) mismatch: core=(%+v,%v) daemon=(%+v,%v)", raw, cg, cok, dg, dok)
		}
	}
}
