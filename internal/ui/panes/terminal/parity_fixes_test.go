package terminal

import (
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/store"
)

func TestParityLinkIDUrlIdStyleHintWorkspaceFallbackAndAlertAck(t *testing.T) {
	// 1. OSC 8 LinkID sets Style.UrlId so terminals group multi-segment hyperlinks cleanly.
	h := newTermHarness(40, 6)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   40,
			Height:  6,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{
					{Text: "docs", URL: "https://dodo.dev", LinkID: "grp-1"},
				}},
			},
		},
	})
	h.draw()
	cell, _ := h.surface.CellAt(0, 0)
	gotID, gotURL := cell.Style.GetUrl()
	if gotURL != "https://dodo.dev" || gotID != "grp-1" {
		t.Fatalf("expected OSC 8 URL and UrlId='grp-1', got url=%q id=%q", gotURL, gotID)
	}

	// 2. resolveHintPath: uses workspace root fallback when cwd differs and rejects non-existent local files.
	wsDir := t.TempDir()
	otherCwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	wsFile := filepath.Join(wsDir, "internal", "ok.go")
	if err := os.WriteFile(wsFile, []byte("package internal\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.m.buf.cwd = otherCwd
	h.send(store.WorkspaceSnapshotMsg{
		Snapshot: appport.WorkspaceSnapshot{
			Workspaces: []appport.WorkspaceInfo{{ID: 1, Root: wsDir}},
			Panes:      []appport.PaneInfo{{UID: "pn_term_1", WorkspaceID: 1}},
		},
	})
	if got, ok := h.m.resolveHintPath("internal/ok.go"); !ok || got != wsFile {
		t.Fatalf("expected wsRoot fallback to resolve %q, got %q (ok=%v)", wsFile, got, ok)
	}
	if got, ok := h.m.resolveHintPath("internal/missing.go"); ok {
		t.Fatalf("expected nonexistent local file to be rejected, got %q", got)
	}
	if got, ok := h.m.resolveHintPath("internal"); ok {
		t.Fatalf("expected directory path to be rejected, got %q", got)
	}

	// 3. Unfocused OSC notification preserves hasNotify; gaining focus acknowledges active tab alert.
	h.ctx.Focused = false
	h.send(store.WorkspaceSnapshotMsg{
		Snapshot: appport.WorkspaceSnapshot{
			Workspaces: []appport.WorkspaceInfo{{ID: 1, Root: wsDir}},
			Panes: []appport.PaneInfo{{
				UID:           "pn_term_1",
				WorkspaceID:   1,
				ActiveTermTab: 0,
				TermTabs: []appport.TerminalTabInfo{
					{ID: 10, Title: "sh1", UnreadAlert: true},
					{ID: 11, Title: "sh2", UnreadAlert: false},
				},
			}},
		},
	})
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:     "pn_term_1",
			Full:        true,
			Width:       40,
			Height:      6,
			NotifyTitle: "Build",
			NotifyBody:  "Done",
		},
	})
	if !h.m.hasNotify {
		t.Fatal("expected unfocused NotifyTitle/NotifyBody to set hasNotify=true")
	}

	// Focusing pane clears hasNotify and acks active tab 10.
	h.ctx.Focused = true
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "noop"})
	if h.m.hasNotify {
		t.Fatal("expected focus to clear hasNotify")
	}
	if !h.m.ackedAlerts[10] {
		t.Fatal("expected focus to acknowledge active tab 10 UnreadAlert")
	}
}
