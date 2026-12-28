package app

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestDesktopNotificationProtocolsC1AndScreenChunking(t *testing.T) {
	// Kitty OSC 99 includes explicit :p=title; and :p=body;
	t.Setenv("KITTY_WINDOW_ID", "1")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")
	seq := encodeDesktopNotification("Dodo\x9bTitle", "Done\x07;body")
	if !strings.Contains(seq, "\x1b]99;i=dodo:d=0:p=title;Dodo Title\x1b\\") || !strings.Contains(seq, "\x1b]99;i=dodo:d=1:p=body;Done  body\x1b\\") {
		t.Fatalf("unexpected OSC 99 sequence: %q", seq)
	}

	// Ghostty OSC 777 + GNU screen 252-byte chunked DCS passthrough.
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("GHOSTTY_RESOURCES_DIR", "/Applications/Ghostty.app")
	t.Setenv("STY", "1234.pts-0.host")
	longBody := strings.Repeat("a", 190)
	scrSeq := encodeDesktopNotification("Dodo · main", longBody)
	if !strings.HasPrefix(scrSeq, "\x1bP\x1b]777;notify;") || !strings.HasSuffix(scrSeq, "\x1b\\") {
		t.Fatalf("unexpected GNU screen OSC 777 sequence: %q", scrSeq)
	}
}

func TestAutoModeNotificationGatingUnreadDoneReturnJumpAndToastHistory(t *testing.T) {
	fb := newFakeBackend()
	var oscBuf bytes.Buffer
	now := time.Now()

	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.OSC52Writer = &oscBuf
		o.DesktopNotifications = "auto"
		o.ListProjects = func() []ProjectEntry {
			return []ProjectEntry{
				{Name: "other-proj", Root: "/tmp/other", Running: true, Active: false, PendingPermissions: 2},
			}
		}
	})
	m.nowFn = func() time.Time { return now }
	ctx := context.Background()
	h.DrainCmds(ctx)

	// Window IS focused, focused pane is pn_term, pn_agent is another pane in same tab.
	m.windowFocused = true
	m.store.FocusPane("pn_term")

	// 1. Permission prompt on unfocused pane while window IS focused -> MUST notify in auto mode!
	snap := m.Store().Snapshot
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].PendingPermissions++
			snap.Panes[i].ExternalAgent = "claude"
			snap.Panes[i].ExternalState = "running"
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	if oscBuf.Len() == 0 {
		t.Fatal("expected auto mode to emit desktop notification for unfocused pane approval while window is focused")
	}

	// 2. Agent finishes -> unreadDone set + 6s recentDone pill; then restarts -> unreadDone cleared!
	now = now.Add(5 * time.Second)
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].PendingPermissions = 0
			snap.Panes[i].ExternalState = "idle"
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	if m.unreadDone["pn_agent"] == "" {
		t.Fatal("expected unreadDone set when background agent finishes")
	}
	if m.activeRecentDone() == nil {
		t.Fatal("expected 6s recentDone pill populated")
	}

	// Jump via notification records paneReturn ("← Back to ...") and restores on returnFromNotification!
	h.Send(m.openAttentionDropdown("done", 10, 1, false, false))
	h.DrainCmds(ctx)
	if m.paneReturnLabel() == "" {
		t.Fatal("expected paneReturnLabel after notification jump")
	}
	h.Send(m.returnFromNotification())
	h.DrainCmds(ctx)
	if m.paneReturnLabel() != "" {
		t.Fatalf("expected paneReturnLabel cleared after return, got %q", m.paneReturnLabel())
	}

	// 3. Re-trigger completion, then restart turn -> unreadDone must clear immediately!
	m.store.FocusPane("pn_term")
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].ExternalState = "running"
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].ExternalState = "idle"
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	if m.unreadDone["pn_agent"] == "" {
		t.Fatal("expected unreadDone set on second completion")
	}
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].ExternalState = "running"
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	if m.unreadDone["pn_agent"] != "" {
		t.Fatal("expected unreadDone cleared when agent starts a new turn")
	}

	// 4. Focus gained while sidebar focused must NOT clear unreadDone!
	m.unreadDone["pn_term"] = "Term"
	m.sidebarFocused = true
	h.Send(runtime.FocusMsg{Focused: true})
	if m.unreadDone["pn_term"] == "" {
		t.Fatal("FocusMsg must not clear unreadDone while sidebar holds focus")
	}

	// 5. Tab attention badge must include collapsed (hidden) panes!
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	tabID := 10
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].Collapsed = true
			snap.Panes[i].PendingPermissions = 1
			tabID = snap.Panes[i].TabID
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	badge, _ := m.tabAttentionBadge(1, tabID)
	if !strings.Contains(badge, "1") {
		t.Fatalf("tabAttentionBadge must include collapsed pane approvals, got %q", badge)
	}

	// 6. Cross-project attention badge reflects other running project approvals!
	pb, _ := m.otherProjectsAttentionBadge()
	if pb != "!2" {
		t.Fatalf("otherProjectsAttentionBadge = %q, want !2", pb)
	}

	// 7. Toast 1s deduplication + clicking status:toast opens filterable history modal!
	m.ops.toastLog = nil
	m.pushToast(kit.ToastWarning, "Build", "Retrying")
	m.pushToast(kit.ToastWarning, "Build", "Retrying")
	if len(m.ops.toastLog) != 1 {
		t.Fatalf("expected 1s toast dedupe to keep 1 record, got %d", len(m.ops.toastLog))
	}
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:toast" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	if m.ActiveOverlay() != "ops" || m.ops.kind != opsToasts {
		t.Fatalf("clicking status:toast should open Notification History modal, got overlay=%q kind=%v", m.ActiveOverlay(), m.ops.kind)
	}
}
