package clientapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

type flakyReconnectService struct {
	*parityMockClient
	rMu             sync.Mutex
	daemonID        string
	failListLeft    int
	failSubLeft     int
	failFollowLeft  int
	dropFollowImmed bool
	subErr          error
	beforeListHook  func()
	listCalls       int
	subCalls        int
	followCalls     int
	curEvCh         chan appport.EventEnvelope
	curEvCancel     func()
	curFollowCancel func()
	termLinesByPane map[string][]string
}

func newFlakyReconnectService() *flakyReconnectService {
	base := newParityMockClient()
	base.workspaces = append(base.workspaces, appport.WorkspaceInfo{
		ID: 2, Ref: "w2", Title: "worker-ws", Branch: "feat/reconnect",
		ActiveTabID: 2, ActivePaneID: 3, ActivePaneUID: "pn_t3",
		Tabs: []appport.TabInfo{
			{
				ID: 2, WorkspaceID: 2, Index: 1, Ref: "w2:t1", Title: "Term", Active: true, ActivePaneID: 3,
				Layout: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "pn_t3"},
			},
		},
	})
	base.panes = append(base.panes, appport.PaneInfo{
		WorkspaceID: 2, TabID: 2, PaneID: 3, Ref: "w2:t1:p3", UID: "pn_t3", Kind: "terminal", Title: "Build Shell", State: "running",
	})
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("build line %02d", i+1)
	}
	return &flakyReconnectService{
		parityMockClient: base,
		daemonID:         "daemon-v1",
		termLinesByPane:  map[string][]string{"pn_t3": lines},
	}
}

func (f *flakyReconnectService) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	f.rMu.Lock()
	f.listCalls++
	hook := f.beforeListHook
	f.beforeListHook = nil
	if f.failListLeft > 0 {
		f.failListLeft--
		f.rMu.Unlock()
		return appport.WorkspaceSnapshot{}, appport.NewError(appport.CodeUnavailable, "daemon restarting")
	}
	did := f.daemonID
	f.rMu.Unlock()
	if hook != nil {
		hook()
	}
	snap, err := f.parityMockClient.ListWorkspaces(ctx)
	snap.DaemonID = did
	return snap, err
}

func (f *flakyReconnectService) CapturePane(_ context.Context, uid string, _ int) (appport.TerminalCapture, error) {
	f.rMu.Lock()
	lines := append([]string(nil), f.termLinesByPane[uid]...)
	f.rMu.Unlock()
	if len(lines) == 0 {
		lines = []string{"$ ready"}
	}
	return appport.TerminalCapture{PaneUID: uid, Width: 80, Height: 20, Lines: lines}, nil
}

func (f *flakyReconnectService) CapturePaneANSI(ctx context.Context, uid string, n int) (appport.TerminalCapture, error) {
	c, err := f.CapturePane(ctx, uid, n)
	c.ANSI = true
	return c, err
}

func (f *flakyReconnectService) FollowPane(_ context.Context, req appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.rMu.Lock()
	f.followCalls++
	if f.failFollowLeft > 0 {
		f.failFollowLeft--
		f.rMu.Unlock()
		return nil, nil, appport.NewError(appport.CodeUnavailable, "follow stream unavailable")
	}
	dropNow := f.dropFollowImmed
	ch := make(chan appport.EventEnvelope, 8)
	var once sync.Once
	cancel := func() { once.Do(func() { close(ch) }) }
	lines := append([]string(nil), f.termLinesByPane[req.Target]...)
	f.curFollowCancel = cancel
	f.rMu.Unlock()
	if dropNow {
		cancel()
		return ch, cancel, nil
	}
	if req.IncludeSnapshot && len(lines) > 0 {
		ch <- appport.EventEnvelope{Type: "pane.snapshot", PaneUID: req.Target, Text: strings.Join(lines, "\n")}
	}
	return ch, cancel, nil
}

func (f *flakyReconnectService) SubscribeEvents(_ context.Context, _ appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.rMu.Lock()
	f.subCalls++
	if f.subErr != nil {
		err := f.subErr
		f.rMu.Unlock()
		return nil, nil, err
	}
	if f.failSubLeft > 0 {
		f.failSubLeft--
		f.rMu.Unlock()
		return nil, nil, appport.NewError(appport.CodeUnavailable, "socket dial refused")
	}
	ch := make(chan appport.EventEnvelope, 16)
	var once sync.Once
	cancel := func() { once.Do(func() { close(ch) }) }
	f.curEvCh = ch
	f.curEvCancel = cancel
	f.rMu.Unlock()
	return ch, cancel, nil
}

func (f *flakyReconnectService) dropConnection(failSubs, failLists int, newDaemonID string) {
	f.rMu.Lock()
	f.failSubLeft = failSubs
	f.failListLeft = failLists
	if newDaemonID != "" {
		f.daemonID = newDaemonID
	}
	evCancel := f.curEvCancel
	f.curEvCancel = nil
	folCancel := f.curFollowCancel
	f.curFollowCancel = nil
	f.rMu.Unlock()
	if folCancel != nil {
		folCancel()
	}
	if evCancel != nil {
		evCancel()
	}
}

func TestClientAppReconnectResyncPreservesLocalState(t *testing.T) {
	svc := newFlakyReconnectService()
	client := svc.client()
	client.Queries = svc
	client.Terminal = svc
	client.Events = svc

	scr := newMockScreen(t, 120, 26)
	app := New(Options{
		ClientID:           "reconn-tui",
		Client:             client,
		Screen:             scr,
		ReconnectBaseDelay: 5 * time.Millisecond,
		ReconnectMaxDelay:  20 * time.Millisecond,
	})

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- app.Run(runCtx)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Run did not stop on context cancel")
		}
	}()

	waitForCondition(t, 2*time.Second, "initial connected state", func() bool {
		return app.ConnectionStatus().State == ConnConnected
	})

	// Establish rich client-local state before disconnect: workspace 2, terminal view,
	// custom scroll offset, and uncommitted draft text.
	if err := app.SelectWorkspace(runCtx, 2); err != nil {
		t.Fatalf("SelectWorkspace(2): %v", err)
	}
	// Press '4' via screen EventQ to switch to Terminal view and start FollowPane.
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "4", tcell.ModNone)

	waitForCondition(t, 2*time.Second, "initial FollowPane subscription", func() bool {
		svc.rMu.Lock()
		defer svc.rMu.Unlock()
		return svc.followCalls >= 1
	})
	waitForCondition(t, 2*time.Second, "initial terminal snapshot loaded", func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return len(app.terminals["pn_t3"].Lines) >= 20
	})

	app.SetDraft("unsent draft across restart")
	app.mu.Lock()
	app.view.TermScrollOffset = 5
	app.saveViewToFocusedPaneStateLocked()
	app.mu.Unlock()

	// Simulate daemon crash/restart with 2 transient subscribe failures and 1 transient ListWorkspaces failure.
	svc.dropConnection(2, 1, "daemon-v2")

	waitForCondition(t, 2*time.Second, "reconnecting state observed", func() bool {
		cs := app.ConnectionStatus()
		return cs.State == ConnReconnecting && cs.RetryAttempt >= 1
	})

	// Wait for automatic backoff recovery, full snapshot resync, and FollowPane re-subscription.
	waitForCondition(t, 3*time.Second, "reconnected to daemon-v2 with FollowPane re-subscribed", func() bool {
		cs := app.ConnectionStatus()
		vs := app.ViewState()
		svc.rMu.Lock()
		follows := svc.followCalls
		subs := svc.subCalls
		svc.rMu.Unlock()
		return cs.State == ConnConnected && cs.RetryAttempt == 0 && vs.DaemonID == "daemon-v2" && follows >= 2 && subs >= 4
	})

	vs := app.ViewState()
	if vs.DraftText != "unsent draft across restart" {
		t.Fatalf("DraftText lost across reconnect: got %q", vs.DraftText)
	}
	if vs.FocusedWorkspaceID != 2 || vs.FocusedPaneUID != "pn_t3" {
		t.Fatalf("focus lost across reconnect: ws=%d pane=%q", vs.FocusedWorkspaceID, vs.FocusedPaneUID)
	}
	if vs.ActiveView != ViewTerminal {
		t.Fatalf("view mode lost across reconnect: got %q", vs.ActiveView)
	}
	if vs.TermScrollOffset != 5 {
		t.Fatalf("TermScrollOffset lost across reconnect: got %d, want 5", vs.TermScrollOffset)
	}
	if vs.ResyncCount < 1 {
		t.Fatalf("expected ResyncCount >= 1 after recovery, got %d", vs.ResyncCount)
	}
}

func TestClientAppReconnectBackoffDisconnectedAndAgentScrollPreservation(t *testing.T) {
	// 1. Bounded exponential backoff sequence and Reset.
	b := newReconnectBackoff(10*time.Millisecond, 35*time.Millisecond)
	wantDelays := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 35 * time.Millisecond, 35 * time.Millisecond}
	for i, want := range wantDelays {
		d, att := b.Next()
		if d != want || att != i+1 {
			t.Fatalf("step %d: got (%v, %d), want (%v, %d)", i, d, att, want, i+1)
		}
	}
	b.Reset()
	if d, att := b.Next(); d != 10*time.Millisecond || att != 1 {
		t.Fatalf("after Reset: got (%v, %d), want (10ms, 1)", d, att)
	}

	// 2. Non-retryable error transitions directly to ConnDisconnected and renders pill + banner.
	svc := newFlakyReconnectService()
	client := svc.client()
	client.Queries = svc
	client.Events = svc
	svc.subErr = appport.NewError(appport.CodeUnauthorized, "token revoked")

	scr := newMockScreen(t, 120, 24)
	app := New(Options{
		ClientID:           "disc-tui",
		Client:             client,
		Screen:             scr,
		ReconnectBaseDelay: 5 * time.Millisecond,
		ReconnectMaxDelay:  15 * time.Millisecond,
	})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(runCtx) }()

	waitForCondition(t, 2*time.Second, "disconnected state on unauthorized error", func() bool {
		return app.ConnectionStatus().State == ConnDisconnected
	})
	cancel()
	<-done

	app.Draw()
	dump := screenDump(scr)
	if !strings.Contains(dump, "disconnected") || !strings.Contains(dump, "token revoked") {
		t.Fatalf("expected disconnected status badge and banner rendered:\n%s", dump)
	}

	// 3. Agent view scroll offset & draft strictly preserved across ResyncPreservingLocalState.
	svc2 := newFlakyReconnectService()
	var items []appport.TranscriptItem
	for i := 0; i < 30; i++ {
		items = append(items, appport.TranscriptItem{ID: fmt.Sprintf("i%d", i), Kind: "user", Text: fmt.Sprintf("turn %d", i)})
	}
	svc2.agentSnaps["pn_a1"] = appport.AgentTranscriptSnapshot{PaneUID: "pn_a1", Model: "gpt-5", Items: items}
	c2 := svc2.client()
	c2.Queries = svc2
	app2 := New(Options{ClientID: "agent-resync", Client: c2, Screen: newMockScreen(t, 100, 20)})
	if err := app2.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	app2.Draw()
	app2.SetDraft("pending agent prompt")
	app2.SetScroll(7)
	svc2.daemonID = "daemon-restarted"
	if err := app2.ResyncPreservingLocalState(context.Background()); err != nil {
		t.Fatalf("ResyncPreservingLocalState: %v", err)
	}
	vs := app2.ViewState()
	if vs.DraftText != "pending agent prompt" || vs.ScrollOffset != 7 || vs.DaemonID != "daemon-restarted" || vs.ActiveView != ViewAgent {
		t.Fatalf("local Agent state not preserved across resync: %+v", vs)
	}

	// 4. Transient RPC failure without an event stream still triggers reconnect & recovery.
	svc3 := newFlakyReconnectService()
	c3 := svc3.client()
	c3.Queries = svc3
	c3.Terminal = svc3
	c3.Events = nil
	scr3 := newMockScreen(t, 100, 24)
	app3 := New(Options{
		ClientID:           "rpc-only-reconn",
		Client:             c3,
		Screen:             scr3,
		ReconnectBaseDelay: 5 * time.Millisecond,
		ReconnectMaxDelay:  15 * time.Millisecond,
	})
	ctx3, cancel3 := context.WithCancel(context.Background())
	done3 := make(chan error, 1)
	go func() { done3 <- app3.Run(ctx3) }()
	defer func() {
		cancel3()
		<-done3
	}()

	waitForCondition(t, 2*time.Second, "rpc-only initial connect", func() bool {
		return app3.ConnectionStatus().State == ConnConnected
	})
	app3.SetDraft("draft during rpc outage")
	// Fail next 2 ListWorkspaces calls then recover on daemon-v3.
	svc3.rMu.Lock()
	svc3.failListLeft = 2
	svc3.daemonID = "daemon-v3"
	svc3.rMu.Unlock()
	// Trigger manual refresh via Ctrl+R -> fails transiently -> enters reconnecting -> auto retries & recovers.
	scr3.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl)

	waitForCondition(t, 2*time.Second, "rpc-only recovered to daemon-v3", func() bool {
		return app3.ConnectionStatus().State == ConnConnected && app3.ViewState().DaemonID == "daemon-v3"
	})
	if got := app3.ViewState().DraftText; got != "draft during rpc outage" {
		t.Fatalf("draft lost after RPC-only reconnect: got %q", got)
	}
}

func TestClientAppManualCtrlRReconnectRecovery(t *testing.T) {
	svc := newFlakyReconnectService()
	client := svc.client()
	client.Queries = svc
	client.Terminal = svc
	client.Events = svc

	scr := newMockScreen(t, 120, 24)
	// Use a long reconnect delay and MaxReconnectAttempts=1 so only manual Ctrl+R can recover.
	app := New(Options{
		ClientID:             "ctrlr-tui",
		Client:               client,
		Screen:               scr,
		ReconnectBaseDelay:   10 * time.Millisecond,
		ReconnectMaxDelay:    50 * time.Millisecond,
		MaxReconnectAttempts: 1,
	})

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(runCtx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, 2*time.Second, "initial connect", func() bool {
		return app.ConnectionStatus().State == ConnConnected
	})

	// Drop connection and fail automatic retry so client lands in ConnDisconnected with evCh==nil.
	svc.dropConnection(2, 0, "daemon-manual-v2")
	waitForCondition(t, 2*time.Second, "disconnected after max reconnect attempts", func() bool {
		return app.ConnectionStatus().State == ConnDisconnected
	})

	// Recover mock daemon, then verify Ctrl+R in overlay is NOT hijacked for reconnect.
	svc.rMu.Lock()
	svc.failSubLeft = 0
	listsBefore := svc.listCalls
	subsBefore := svc.subCalls
	svc.rMu.Unlock()

	app.mu.Lock()
	app.view.Overlay = OverlayDiagnostics
	app.mu.Unlock()
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl)
	time.Sleep(30 * time.Millisecond)
	if app.ConnectionStatus().State != ConnDisconnected {
		t.Fatal("Ctrl+R inside modal overlay must not trigger manual reconnect")
	}

	// Close overlay and press manual Ctrl+R: must reset backoff, re-subscribe evCh, and do 1 resync.
	app.mu.Lock()
	app.view.Overlay = OverlayNone
	app.mu.Unlock()
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl)

	waitForCondition(t, 2*time.Second, "manual Ctrl+R reconnected and re-subscribed", func() bool {
		svc.rMu.Lock()
		subs := svc.subCalls
		svc.rMu.Unlock()
		return app.ConnectionStatus().State == ConnConnected && app.ViewState().DaemonID == "daemon-manual-v2" && subs == subsBefore+1
	})
	svc.rMu.Lock()
	listsAfter := svc.listCalls
	evCh := svc.curEvCh
	svc.rMu.Unlock()
	if listsAfter != listsBefore+1 {
		t.Fatalf("expected exactly 1 Refresh during manual Ctrl+R reconnect (no duplicate), got %d", listsAfter-listsBefore)
	}
	// Prove evCh is live by pushing a new event and observing LastEventSeq advance.
	evCh <- appport.EventEnvelope{DaemonID: "daemon-manual-v2", Seq: 77, Type: "agent.turn_end"}
	waitForCondition(t, 2*time.Second, "event delivered on re-subscribed evCh", func() bool {
		return app.ViewState().LastEventSeq == 77
	})
}

func TestClientAppFollowPaneBackoffPreventsStorm(t *testing.T) {
	svc := newFlakyReconnectService()
	svc.rMu.Lock()
	svc.failFollowLeft = 100
	svc.rMu.Unlock()
	client := svc.client()
	client.Queries = svc
	client.Terminal = svc
	client.Events = svc

	scr := newMockScreen(t, 120, 24)
	app := New(Options{
		ClientID:           "follow-backoff",
		Client:             client,
		Screen:             scr,
		ReconnectBaseDelay: 80 * time.Millisecond,
		ReconnectMaxDelay:  300 * time.Millisecond,
	})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(runCtx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, 2*time.Second, "initial connect", func() bool {
		return app.ConnectionStatus().State == ConnConnected
	})
	if err := app.SelectWorkspace(runCtx, 2); err != nil {
		t.Fatal(err)
	}
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "4", tcell.ModNone)

	waitForCondition(t, 2*time.Second, "first FollowPane attempt", func() bool {
		svc.rMu.Lock()
		defer svc.rMu.Unlock()
		return svc.followCalls >= 1
	})
	// Flood redraw/key events while backoff is active: must NOT trigger synchronous re-dials.
	for i := 0; i < 15; i++ {
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone)
	}
	time.Sleep(50 * time.Millisecond)
	svc.rMu.Lock()
	callsDuringBackoff := svc.followCalls
	svc.failFollowLeft = 0
	svc.rMu.Unlock()
	if callsDuringBackoff > 2 {
		t.Fatalf("FollowPane retry storm during backoff: got %d calls in 50ms, want <= 2", callsDuringBackoff)
	}

	// Once backoff timer fires and server recovers, FollowPane succeeds.
	waitForCondition(t, 2*time.Second, "FollowPane recovered after backoff", func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return app.followedPaneUID == "pn_t3"
	})

	// Also verify immediate unexpected stream drops (EOF without RPC error) do NOT
	// spin in a 30ms refresh->redraw->FollowPane storm.
	svc.rMu.Lock()
	svc.dropFollowImmed = true
	callsBeforeDrop := svc.followCalls
	folCancel := svc.curFollowCancel
	svc.curFollowCancel = nil
	svc.rMu.Unlock()
	if folCancel != nil {
		folCancel()
	}
	time.Sleep(110 * time.Millisecond)
	svc.rMu.Lock()
	callsAfterDrop := svc.followCalls - callsBeforeDrop
	svc.dropFollowImmed = false
	svc.rMu.Unlock()
	if callsAfterDrop > 2 {
		t.Fatalf("unexpected FollowPane EOF drop caused retry storm: %d retries in 110ms, want <= 2", callsAfterDrop)
	}
}

func TestClientAppWorkbenchBSPDrawRaceAndConcurrentDraftResync(t *testing.T) {
	ctx := context.Background()
	svc := newFlakyReconnectService()
	client := svc.client()
	client.Queries = svc
	client.Terminal = svc

	scr := newMockScreen(t, 120, 26)
	app := New(Options{ClientID: "race-bsp", Client: client, Screen: scr})
	if err := app.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Concurrent drawWorkbenchBSP + pane.exited mutations must be race-free under -race.
	app.SetView(ViewWorkbench)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			app.mu.Lock()
			if p := app.paneByUIDLocked("pn_t2"); p != nil {
				if i%2 == 0 {
					p.State = "exited"
					p.Exited = true
				} else {
					p.State = "idle"
					p.Exited = false
				}
			}
			app.mu.Unlock()
		}
	}()
	for i := 0; i < 40; i++ {
		app.Draw()
	}
	wg.Wait()

	// 2. ResyncPreservingLocalState preserves mid-draft cursor when unchanged.
	app.SetDraft("hello world")
	app.mu.Lock()
	app.draftInput.SetCursor(5)
	app.mu.Unlock()
	if err := app.ResyncPreservingLocalState(ctx); err != nil {
		t.Fatal(err)
	}
	app.mu.RLock()
	gotDraft := app.view.DraftText
	gotCursor := app.draftInput.Cursor()
	app.mu.RUnlock()
	if gotDraft != "hello world" || gotCursor != 5 {
		t.Fatalf("expected draft 'hello world' with cursor 5 preserved, got (%q, %d)", gotDraft, gotCursor)
	}

	// 3. Concurrent SetDraft while Refresh is in-flight must NOT be clobbered by ResyncPreservingLocalState.
	svc.rMu.Lock()
	svc.beforeListHook = func() {
		app.SetDraft("concurrent newer draft")
	}
	svc.rMu.Unlock()
	if err := app.ResyncPreservingLocalState(ctx); err != nil {
		t.Fatal(err)
	}
	if got := app.ViewState().DraftText; got != "concurrent newer draft" {
		t.Fatalf("ResyncPreservingLocalState clobbered concurrent SetDraft: got %q", got)
	}
}
