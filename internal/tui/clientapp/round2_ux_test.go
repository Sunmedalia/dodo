package clientapp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

type uxIsolationMock struct {
	mu            sync.Mutex
	focusCalls    int
	switchCalls   int
	resizes       [][2]int
	balanceTarget string
	showTarget    string
	groupFetches  []string
	inbox         appport.InboxListResult
	groups        []appport.GroupSummary
	detail        appport.GroupDetailResult
}

func (m *uxIsolationMock) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	return appport.WorkspaceSnapshot{
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_a",
		Workspaces: []appport.WorkspaceInfo{{
			ID: 1, Ref: "w1", Title: "main", Active: true, ActiveTabID: 1, ActivePaneID: 1, ActivePaneUID: "pn_a",
			Tabs: []appport.TabInfo{
				{
					ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "Tab1", Active: true, ActivePaneID: 1,
					Layout: &appport.LayoutNodeSpec{
						Axis: "horizontal", Ratio: 0.5,
						Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_a"},
						Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn_t"},
					},
				},
				{
					ID: 2, WorkspaceID: 1, Index: 2, Ref: "w1:t2", Title: "Tab2", ActivePaneID: 3,
					Layout: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "pn_b"},
				},
			},
		}},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 1, PaneID: 1, UID: "pn_a", Kind: "agent", Title: "Agent"},
			{WorkspaceID: 1, TabID: 1, PaneID: 2, UID: "pn_t", Kind: "terminal", Title: "Shell", State: "running"},
			{WorkspaceID: 1, TabID: 2, PaneID: 3, UID: "pn_b", Kind: "agent", Title: "Agent2"},
		},
	}, nil
}
func (m *uxIsolationMock) NewWorkspace(context.Context, string) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{}, nil
}
func (m *uxIsolationMock) SwitchWorkspace(context.Context, string) error         { return nil }
func (m *uxIsolationMock) KillWorkspace(context.Context, string, bool) error     { return nil }
func (m *uxIsolationMock) RenameWorkspace(context.Context, string, string) error { return nil }
func (m *uxIsolationMock) NewTab(context.Context, appport.NewTabRequest) (appport.NewTabResult, error) {
	return appport.NewTabResult{}, nil
}
func (m *uxIsolationMock) SwitchTab(context.Context, string, string) (appport.TabActionResult, error) {
	m.mu.Lock()
	m.switchCalls++
	m.mu.Unlock()
	return appport.TabActionResult{OK: true}, nil
}
func (m *uxIsolationMock) CloseTab(context.Context, string, string, bool) (appport.TabActionResult, error) {
	return appport.TabActionResult{OK: true}, nil
}
func (m *uxIsolationMock) RenameTab(context.Context, string, string, string) (appport.TabActionResult, error) {
	return appport.TabActionResult{OK: true}, nil
}
func (m *uxIsolationMock) SplitPane(context.Context, appport.SplitRequest) (appport.PaneInfo, error) {
	return appport.PaneInfo{}, nil
}
func (m *uxIsolationMock) FocusPane(context.Context, string) error {
	m.mu.Lock()
	m.focusCalls++
	m.mu.Unlock()
	return nil
}
func (m *uxIsolationMock) ClosePane(context.Context, string) error                     { return nil }
func (m *uxIsolationMock) ResizePane(context.Context, appport.ResizePaneRequest) error { return nil }
func (m *uxIsolationMock) ZoomPane(context.Context, string, string) (appport.ZoomPaneResult, error) {
	return appport.ZoomPaneResult{}, nil
}
func (m *uxIsolationMock) SwapPane(context.Context, string, string) error { return nil }
func (m *uxIsolationMock) ApplyLayoutPreset(context.Context, string, string, string) error {
	return nil
}
func (m *uxIsolationMock) BalanceLayout(_ context.Context, target string) error {
	m.mu.Lock()
	m.balanceTarget = target
	m.mu.Unlock()
	return nil
}
func (m *uxIsolationMock) HidePane(context.Context, string) error { return nil }
func (m *uxIsolationMock) ShowPane(_ context.Context, target string) error {
	m.mu.Lock()
	m.showTarget = target
	m.mu.Unlock()
	return nil
}
func (m *uxIsolationMock) RenamePane(context.Context, string, string) error { return nil }
func (m *uxIsolationMock) RespawnPane(context.Context, string) error        { return nil }

func (m *uxIsolationMock) CapturePane(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{PaneUID: "pn_t", Lines: []string{"$ echo ok"}}, nil
}
func (m *uxIsolationMock) CapturePaneANSI(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{PaneUID: "pn_t", ANSI: true, Lines: []string{"$ echo ok"}}, nil
}
func (m *uxIsolationMock) SendTerminalInput(context.Context, string, string, bool) error { return nil }
func (m *uxIsolationMock) SendTerminalKeys(context.Context, appport.TerminalSendRequest) error {
	return nil
}
func (m *uxIsolationMock) ResizeTerminal(_ context.Context, _ string, cols, rows int) error {
	m.mu.Lock()
	m.resizes = append(m.resizes, [2]int{cols, rows})
	m.mu.Unlock()
	return nil
}
func (m *uxIsolationMock) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	ch := make(chan appport.EventEnvelope)
	return ch, func() { close(ch) }, nil
}

func (m *uxIsolationMock) ListInbox(context.Context, appport.InboxListRequest) (appport.InboxListResult, error) {
	return m.inbox, nil
}
func (m *uxIsolationMock) GetInboxMessage(context.Context, uint64, string) (appport.InboxMessageResult, error) {
	return appport.InboxMessageResult{}, nil
}
func (m *uxIsolationMock) SendInboxMessage(context.Context, appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	return appport.InboxMessageResult{}, nil
}
func (m *uxIsolationMock) AckInbox(context.Context, appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{Affected: 1}, nil
}
func (m *uxIsolationMock) DeleteInbox(context.Context, appport.InboxDeleteRequest) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{}, nil
}
func (m *uxIsolationMock) ClearInbox(context.Context, int, bool) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{}, nil
}
func (m *uxIsolationMock) InboxPath(context.Context) (string, error) { return "", nil }
func (m *uxIsolationMock) InboxDelivery(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}
func (m *uxIsolationMock) PendingInboxRetries(context.Context) (appport.InboxPendingRetriesResult, error) {
	return appport.InboxPendingRetriesResult{}, nil
}
func (m *uxIsolationMock) RetryInboxSchedule(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}
func (m *uxIsolationMock) CompleteInboxDelivery(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}

func (m *uxIsolationMock) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	return appport.GroupListResult{Groups: m.groups}, nil
}
func (m *uxIsolationMock) GetGroup(_ context.Context, ref string, _ int) (appport.GroupDetailResult, error) {
	m.mu.Lock()
	m.groupFetches = append(m.groupFetches, ref)
	m.mu.Unlock()
	return m.detail, nil
}
func (m *uxIsolationMock) CreateGroup(context.Context, appport.GroupCreateRequest) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: "grp_new", Name: "new"}, nil
}
func (m *uxIsolationMock) PostGroupMessage(context.Context, appport.GroupPostRequest) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (m *uxIsolationMock) StopGroup(context.Context, string) (int, error)  { return 0, nil }
func (m *uxIsolationMock) ClearGroup(context.Context, string) (int, error) { return 0, nil }

func TestClientAppFocusIsolationVTResizeComposerAndDomains(t *testing.T) {
	ctx := context.Background()
	scr := newMockScreen(t, 100, 30)

	mock := &uxIsolationMock{
		inbox: appport.InboxListResult{
			Total: 1, Unread: 1,
			Messages: []appport.InboxMessage{{ID: 1, Code: "msg_a1b2c3d4", From: "claude", To: "human", Kind: "message", Title: "Review ready"}},
		},
		groups: []appport.GroupSummary{{ID: "grp_1", Name: "design", Topic: "round2", MemberCount: 2}},
		detail: appport.GroupDetailResult{
			Group:    appport.GroupSummary{ID: "grp_1", Name: "design", Topic: "round2"},
			Messages: []appport.GroupMessageSummary{{SenderAlias: "codex", Body: "looks clean"}},
		},
	}

	app := New(Options{
		ClientID: "c-isolated",
		Screen:   scr,
		Client: appport.WorkbenchClient{
			Queries:  mock,
			Layout:   mock,
			Terminal: mock,
			Inbox:    mock,
			Groups:   mock,
		},
	})
	if err := app.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	app.SetView(ViewWorkbench)
	app.Draw()

	// 1. Directional navigation & mouse click & SwitchTab MUST NOT call server FocusPane or SwitchTab!
	if err := app.FocusDirection(ctx, "right"); err != nil {
		t.Fatal(err)
	}
	if app.ViewState().FocusedPaneUID != "pn_t" {
		t.Fatalf("expected local focus pn_t, got %q", app.ViewState().FocusedPaneUID)
	}
	if err := app.SwitchTab(ctx, "next"); err != nil {
		t.Fatal(err)
	}
	if app.ViewState().FocusedTabID != 2 || app.ViewState().FocusedPaneUID != "pn_b" {
		t.Fatalf("expected local tab 2 / pane pn_b, got %+v", app.ViewState())
	}
	mock.mu.Lock()
	fc, sc, resizes := mock.focusCalls, mock.switchCalls, append([][2]int(nil), mock.resizes...)
	mock.mu.Unlock()
	if fc != 0 || sc != 0 {
		t.Fatalf("multi-client focus isolation violated: FocusPane=%d SwitchTab=%d (want 0, 0)", fc, sc)
	}
	// 2. Drawing the BSP terminal pane automatically invoked ResizeTerminal.
	if len(resizes) == 0 {
		t.Fatal("expected ResizeTerminal to be invoked when terminal pane rendered")
	}

	// 3. Client-side VT buffer handles \r spinner overwrites, FeedLineChunk without staircasing,
	// CJK wide chars in scrollback without extra spaces, and exact cursor row alignment.
	vtBuf := newClientVTBuffer(80, 10)
	vtBuf.Feed("loading 10%\rloading 100%\r\ndone\r\n")
	lines, _, h, _, _ := vtBuf.Snapshot()
	if len(lines) < h {
		t.Fatalf("expected at least %d active screen rows preserved, got %d", h, len(lines))
	}
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "10%") || !strings.Contains(joined, "loading 100%") || !strings.Contains(joined, "done") {
		t.Fatalf("client VT buffer failed to process CR overwrite cleanly: %q", joined)
	}

	vtLines := newClientVTBuffer(80, 4)
	vtLines.Reset("$ ls\nfile1", 80, 4)
	vtLines.FeedLineChunk("file2\nfile3")
	lOut, _, _, _, _ := vtLines.Snapshot()
	lJoined := strings.Join(lOut, "\n")
	if strings.Contains(lJoined, "file1file2") || !strings.Contains(lJoined, "file2") || !strings.Contains(lJoined, "file3") {
		t.Fatalf("FeedLineChunk concatenated or dropped lines: %q", lJoined)
	}
	// Overflow into scrollback with CJK text and verify no spurious spaces injected.
	vtCJK := newClientVTBuffer(40, 4)
	vtCJK.Reset("中国测试\nL2\nL3\nL4\nL5\nL6", 40, 4)
	cjkLines, _, _, _, _ := vtCJK.Snapshot()
	if !strings.Contains(strings.Join(cjkLines, "\n"), "中国测试") {
		t.Fatalf("CJK text corrupted in VT scrollback: %q", strings.Join(cjkLines, "\n"))
	}

	// 4. Composer cursor editing in Draft bar (insert, left, insert in middle) + CJK draw safety.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "a", 0))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "c", 0))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyLeft, "", 0))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "b", 0))
	if got := app.ViewState().DraftText; got != "abc" {
		t.Fatalf("composer cursor insert failed: got %q, want %q", got, "abc")
	}

	// 5. BalanceFocusedLayout passes workspace ref ("w1"), not pane UID.
	if err := app.BalanceFocusedLayout(ctx); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	balTarget := mock.balanceTarget
	mock.mu.Unlock()
	if balTarget != "w1" {
		t.Fatalf("BalanceFocusedLayout target = %q, want %q", balTarget, "w1")
	}

	// 6. Inbox & Groups views load, scroll, and refresh group detail when selection changes.
	mock.groups = []appport.GroupSummary{
		{ID: "grp_1", Name: "design", Topic: "round2", MemberCount: 2},
		{ID: "grp_2", Name: "qa", Topic: "verify", MemberCount: 1},
	}
	if err := app.RefreshInbox(ctx); err != nil {
		t.Fatal(err)
	}
	app.SetView(ViewInbox)
	app.Draw()
	if err := app.RefreshGroups(ctx); err != nil {
		t.Fatal(err)
	}
	app.SetView(ViewGroups)
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, "", 0))
	app.Draw()
	mock.mu.Lock()
	fetches := append([]string(nil), mock.groupFetches...)
	mock.mu.Unlock()
	if len(fetches) < 2 || fetches[len(fetches)-1] != "grp_2" {
		t.Fatalf("expected ViewGroups Down key to fetch grp_2 detail, got fetches=%v", fetches)
	}

	// 7. Desired terminal size preserves synced resize dimensions over stale capture dims,
	// and horizontal draft slicing keeps long prompts visible without panic.
	app.terminal.mu.Lock()
	app.terminal.terminals["pn_t"] = appport.TerminalCapture{PaneUID: "pn_t", Width: 80, Height: 24}
	app.terminal.syncedSizes["pn_t"] = [2]int{120, 35}
	app.terminal.mu.Unlock()
	gotW, gotH := app.terminal.DesiredSize("pn_t", nil)
	if gotW != 120 || gotH != 35 {
		t.Fatalf("desiredTerminalSizeLocked = %dx%d, want 120x35", gotW, gotH)
	}
	suffix, dropped := sliceFromDisplayCol("hello world", 6)
	if suffix != "world" || dropped != 6 {
		t.Fatalf("sliceFromDisplayCol = (%q, %d), want (\"world\", 6)", suffix, dropped)
	}
}
