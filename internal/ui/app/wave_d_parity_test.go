package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func TestWaveDZenNarrowASCIIAndEcosystemModals(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Workspaces[0].PendingReviews = 2
	fb.snap.Panes[0].PendingPermissions = 1
	fb.snap.Panes[0].BlockSummary = "Run bash command"

	var copied []string
	m := New(Options{
		Client:      fb.client(),
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
		ASCII:       true,
		ClipboardCopy: func(s string) error {
			copied = append(copied, s)
			return nil
		},
		ListProjects: func() []ProjectEntry {
			return []ProjectEntry{
				{Name: "dodo", Root: "/repo/dodo", Running: true, Active: true},
				{Name: "other", Root: "/repo/other", Running: true, PendingPermissions: 2},
			}
		},
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond

	h := runtime.NewTestHarness(m, 120, 32)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 120, Height: 32})
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// 1. ASCII icon mode uses ASCII theme icon ('D' for dark) and ASCII pane glyphs.
	if m.themeIconGlyph() != "D" || m.paneGlyph("agent") != "*" || m.paneGlyph("terminal") != ">" {
		t.Fatalf("expected ASCII glyphs, got theme=%q agent=%q term=%q", m.themeIconGlyph(), m.paneGlyph("agent"), m.paneGlyph("terminal"))
	}

	// 2. Zen Mode (^B Z) hides TopBar, Sidebar, and StatusBar so mainRect spans 100% of terminal.
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyRune, 'Z', tcell.ModShift)
	h.DrainCmds(ctx)
	h.Draw()
	if !m.ops.zenMode || m.topBarRect.H != 0 || m.statusBarRect.H != 0 || m.mainRect.H != 32 {
		t.Fatalf("expected Zen Mode full-screen bounds, zen=%v top=%+v status=%+v main=%+v", m.ops.zenMode, m.topBarRect, m.statusBarRect, m.mainRect)
	}
	// Toggle Zen Mode back off.
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyRune, 'Z', tcell.ModShift)
	h.DrainCmds(ctx)
	h.Draw()
	if m.ops.zenMode || m.topBarRect.H != 1 || m.statusBarRect.H != 1 {
		t.Fatalf("expected Zen Mode disabled with chrome restored")
	}

	// 3. Ultra-narrow (< 56 cols) degrades multi-pane tab to active single pane automatically.
	h.Resize(50, 24)
	h.Send(runtime.ResizeMsg{Width: 50, Height: 24})
	h.Draw()
	if len(m.paneRects) != 1 {
		t.Fatalf("expected ultra-narrow (<56 cols) single-pane degradation, got %d visible panes", len(m.paneRects))
	}
	h.Resize(120, 32)
	h.Send(runtime.ResizeMsg{Width: 120, Height: 32})
	h.Draw()
	if len(m.paneRects) < 2 {
		t.Fatalf("expected multi-pane layout restored at 120 cols, got %d panes", len(m.paneRects))
	}

	// 4. Workbench Todos modal (^B Y) aggregates approvals + reviews and jumps cleanly on Enter.
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyRune, 'Y', tcell.ModShift)
	h.DrainCmds(ctx)
	view := h.ViewText()
	if !strings.Contains(view, "Approval") || !strings.Contains(view, "Review") {
		t.Fatalf("expected Approval and Review todos in modal:\n%s", view)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 5. Notification History logs toasts, copies all ('y'), and clears ('c').
	m.pushToast(kit.ToastWarning, "Build", "Test notice")
	m.executePaletteAction("open_toasts")
	h.Draw()
	if !strings.Contains(h.ViewText(), "Test notice") {
		t.Fatalf("expected toast history modal to show 'Test notice':\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(copied) == 0 || !strings.Contains(copied[len(copied)-1], "Test notice") {
		t.Fatalf("expected 'y' in Notification History to copy log, got %v", copied)
	}
	h.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	if len(m.ops.toastLog) != 0 {
		t.Fatalf("expected 'c' to clear toast log")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 6. Worktrees & Ports dashboard opens via palette action.
	m.executePaletteAction("open_worktrees")
	h.DrainCmds(ctx)
	if m.overlay != overlayOps || m.ops.kind != opsWorktrees {
		t.Fatalf("expected Worktrees & Ports modal open")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 7. Project Switcher (^B E) renders discovered projects and emits Quit("switch:/repo/other").
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyRune, 'E', tcell.ModShift)
	h.Draw()
	if !strings.Contains(h.ViewText(), "/repo/other") {
		t.Fatalf("expected /repo/other in Project Switcher:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if reason, quitted := h.Quit(); !quitted || reason != "switch:/repo/other" {
		t.Fatalf("expected Quit('switch:/repo/other'), got quitted=%v reason=%q", quitted, reason)
	}
}
