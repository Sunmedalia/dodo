package store

import (
	"context"
	"errors"
	"reflect"
	goruntime "runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

// --- Lightweight In-Memory Port Fakes ---

type fakeQueryPort struct {
	mu      sync.Mutex
	calls   int
	snap    appport.WorkspaceSnapshot
	err     error
	onFetch func(ctx context.Context, call int) (appport.WorkspaceSnapshot, error)
}

func (f *fakeQueryPort) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	fn := f.onFetch
	snap := f.snap
	err := f.err
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, call)
	}
	return snap, err
}

func (f *fakeQueryPort) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeEventStreamPort struct {
	mu          sync.Mutex
	reqs        []appport.SubscribeRequest
	unsubCalls  atomic.Int32
	onSubscribe func(ctx context.Context, req appport.SubscribeRequest, attempt int) (<-chan appport.EventEnvelope, func(), error)
}

func (f *fakeEventStreamPort) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	attempt := len(f.reqs)
	fn := f.onSubscribe
	f.mu.Unlock()
	if fn == nil {
		return nil, func() {}, appport.NewError(appport.CodeUnavailable, "no subscriber")
	}
	ch, unsub, err := fn(ctx, req, attempt)
	wrappedUnsub := func() {
		f.unsubCalls.Add(1)
		if unsub != nil {
			unsub()
		}
	}
	return ch, wrappedUnsub, err
}

func (f *fakeEventStreamPort) Requests() []appport.SubscribeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.SubscribeRequest(nil), f.reqs...)
}

type fakeTerminalStreamPort struct {
	mu        sync.Mutex
	reqs      []appport.TerminalStreamRequest
	active    map[string]chan appport.TerminalFrame
	canceled  map[string]chan struct{}
	callCount map[string]int
	errFor    map[string]error
}

func newFakeTerminalStreamPort() *fakeTerminalStreamPort {
	return &fakeTerminalStreamPort{
		active:    make(map[string]chan appport.TerminalFrame),
		canceled:  make(map[string]chan struct{}),
		callCount: make(map[string]int),
		errFor:    make(map[string]error),
	}
}

func (f *fakeTerminalStreamPort) StreamTerminal(ctx context.Context, req appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.callCount[req.Target]++
	if err := f.errFor[req.Target]; err != nil {
		f.mu.Unlock()
		return nil, func() {}, err
	}
	ch := make(chan appport.TerminalFrame, 16)
	done := make(chan struct{})
	f.active[req.Target] = ch
	f.canceled[req.Target] = done
	f.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			close(done)
		})
	}
	return ch, unsub, nil
}

func (f *fakeTerminalStreamPort) FetchTerminalScrollback(context.Context, appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	return appport.TerminalScrollbackPage{}, nil
}
func (f *fakeTerminalStreamPort) SendTerminalMouse(context.Context, appport.TerminalMouseRequest) error {
	return nil
}
func (f *fakeTerminalStreamPort) SendTerminalFocus(context.Context, string, bool) error { return nil }
func (f *fakeTerminalStreamPort) ListTerminalTabs(context.Context, string) ([]appport.TerminalTabInfo, error) {
	return nil, nil
}
func (f *fakeTerminalStreamPort) NewTerminalTab(context.Context, string, string) (appport.TerminalTabInfo, error) {
	return appport.TerminalTabInfo{}, nil
}
func (f *fakeTerminalStreamPort) SwitchTerminalTab(context.Context, string, int) error { return nil }
func (f *fakeTerminalStreamPort) CloseTerminalTab(context.Context, string, int) error  { return nil }
func (f *fakeTerminalStreamPort) RestartTerminalTab(context.Context, string) error     { return nil }

type fakeTerminalIOPort struct {
	mu     sync.Mutex
	reqs   []appport.TerminalFollowRequest
	active map[string]chan appport.EventEnvelope
}

func newFakeTerminalIOPort() *fakeTerminalIOPort {
	return &fakeTerminalIOPort{
		active: make(map[string]chan appport.EventEnvelope),
	}
}

func (f *fakeTerminalIOPort) CapturePane(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}
func (f *fakeTerminalIOPort) CapturePaneANSI(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}
func (f *fakeTerminalIOPort) SendTerminalInput(context.Context, string, string, bool) error {
	return nil
}
func (f *fakeTerminalIOPort) SendTerminalKeys(context.Context, appport.TerminalSendRequest) error {
	return nil
}
func (f *fakeTerminalIOPort) ResizeTerminal(context.Context, string, int, int) error { return nil }
func (f *fakeTerminalIOPort) FollowPane(ctx context.Context, req appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	ch := make(chan appport.EventEnvelope, 16)
	f.active[req.Target] = ch
	f.mu.Unlock()
	return ch, func() {}, nil
}

type fakeLayoutPort struct {
	mu        sync.Mutex
	lastCall  string
	err       error
	splitPane appport.PaneInfo
	zoomRes   appport.ZoomPaneResult
	newWS     appport.WorkspaceInfo
	newTabRes appport.NewTabResult
	tabActRes appport.TabActionResult
}

func (f *fakeLayoutPort) record(name string) error {
	f.mu.Lock()
	f.lastCall = name
	err := f.err
	f.mu.Unlock()
	return err
}

func (f *fakeLayoutPort) NewWorkspace(_ context.Context, title string) (appport.WorkspaceInfo, error) {
	if err := f.record("NewWorkspace:" + title); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	return f.newWS, nil
}
func (f *fakeLayoutPort) SwitchWorkspace(_ context.Context, target string) error {
	return f.record("SwitchWorkspace:" + target)
}
func (f *fakeLayoutPort) KillWorkspace(_ context.Context, target string, _ bool) error {
	return f.record("KillWorkspace:" + target)
}
func (f *fakeLayoutPort) RenameWorkspace(_ context.Context, target, title string) error {
	return f.record("RenameWorkspace:" + target + ":" + title)
}
func (f *fakeLayoutPort) NewTab(_ context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	if err := f.record("NewTab:" + req.Title); err != nil {
		return appport.NewTabResult{}, err
	}
	return f.newTabRes, nil
}
func (f *fakeLayoutPort) SwitchTab(_ context.Context, ws, tab string) (appport.TabActionResult, error) {
	if err := f.record("SwitchTab:" + ws + ":" + tab); err != nil {
		return appport.TabActionResult{}, err
	}
	return f.tabActRes, nil
}
func (f *fakeLayoutPort) CloseTab(_ context.Context, ws, tab string, _ bool) (appport.TabActionResult, error) {
	if err := f.record("CloseTab:" + ws + ":" + tab); err != nil {
		return appport.TabActionResult{}, err
	}
	return f.tabActRes, nil
}
func (f *fakeLayoutPort) RenameTab(_ context.Context, ws, tab, title string) (appport.TabActionResult, error) {
	if err := f.record("RenameTab:" + ws + ":" + tab + ":" + title); err != nil {
		return appport.TabActionResult{}, err
	}
	return f.tabActRes, nil
}
func (f *fakeLayoutPort) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	if err := f.record("SplitPane:" + req.Target + ":" + req.Direction); err != nil {
		return appport.PaneInfo{}, err
	}
	return f.splitPane, nil
}
func (f *fakeLayoutPort) FocusPane(_ context.Context, target string) error {
	return f.record("FocusPane:" + target)
}
func (f *fakeLayoutPort) ClosePane(_ context.Context, target string) error {
	return f.record("ClosePane:" + target)
}
func (f *fakeLayoutPort) ResizePane(_ context.Context, req appport.ResizePaneRequest) error {
	return f.record("ResizePane:" + req.Target + ":" + req.Direction)
}
func (f *fakeLayoutPort) ZoomPane(_ context.Context, target, mode string) (appport.ZoomPaneResult, error) {
	if err := f.record("ZoomPane:" + target + ":" + mode); err != nil {
		return appport.ZoomPaneResult{}, err
	}
	return f.zoomRes, nil
}
func (f *fakeLayoutPort) SwapPane(_ context.Context, src, dst string) error {
	return f.record("SwapPane:" + src + ":" + dst)
}
func (f *fakeLayoutPort) ApplyLayoutPreset(_ context.Context, ws, tab, preset string) error {
	return f.record("ApplyLayoutPreset:" + ws + ":" + tab + ":" + preset)
}
func (f *fakeLayoutPort) BalanceLayout(_ context.Context, target string) error {
	return f.record("BalanceLayout:" + target)
}
func (f *fakeLayoutPort) HidePane(context.Context, string) error           { return nil }
func (f *fakeLayoutPort) ShowPane(context.Context, string) error           { return nil }
func (f *fakeLayoutPort) RenamePane(context.Context, string, string) error { return nil }
func (f *fakeLayoutPort) RespawnPane(context.Context, string) error        { return nil }

type fakeSurfacePort struct {
	mu        sync.Mutex
	lastCall  string
	err       error
	popupRes  appport.PopupResult
	syncState bool
}

func (f *fakeSurfacePort) record(name string) error {
	f.mu.Lock()
	f.lastCall = name
	err := f.err
	f.mu.Unlock()
	return err
}

func (f *fakeSurfacePort) SetSplitRatio(_ context.Context, req appport.SetSplitRatioRequest) error {
	return f.record("SetSplitRatio:" + req.Target)
}
func (f *fakeSurfacePort) MoveTab(_ context.Context, req appport.MoveTabRequest) error {
	return f.record("MoveTab:" + req.Workspace)
}
func (f *fakeSurfacePort) TogglePopup(_ context.Context, req appport.PopupRequest) (appport.PopupResult, error) {
	if err := f.record("TogglePopup:" + req.Workspace); err != nil {
		return appport.PopupResult{}, err
	}
	return f.popupRes, nil
}
func (f *fakeSurfacePort) ClosePopup(_ context.Context, ws string) error {
	return f.record("ClosePopup:" + ws)
}
func (f *fakeSurfacePort) ToggleSyncInput(_ context.Context, ws, tab string) (bool, error) {
	if err := f.record("ToggleSyncInput:" + ws + ":" + tab); err != nil {
		return false, err
	}
	return f.syncState, nil
}

// --- Test Helpers ---

func waitMsg(t *testing.T, ch <-chan runtime.Msg, timeout time.Duration, match func(runtime.Msg) bool) runtime.Msg {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case msg := <-ch:
			if match(msg) {
				return msg
			}
		case <-deadline.C:
			t.Fatalf("timed out after %v waiting for matching runtime.Msg", timeout)
		}
	}
}

func waitCond(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

// --- Stream & Reconnect Tests ---

func TestBuildSubsDiffingVisibleVsHiddenPanes(t *testing.T) {
	evPort := &fakeEventStreamPort{
		onSubscribe: func(ctx context.Context, _ appport.SubscribeRequest, _ int) (<-chan appport.EventEnvelope, func(), error) {
			ch := make(chan appport.EventEnvelope, 8)
			return ch, func() {}, nil
		},
	}
	termPort := newFakeTerminalStreamPort()

	client := appport.WorkbenchClient{
		Events:         evPort,
		TerminalStream: termPort,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	msgs := make(chan runtime.Msg, 64)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})
	defer mgr.StopAll()

	visible1 := []appport.PaneInfo{
		{UID: "term-1", Kind: "terminal", Width: 80, Height: 24},
		{UID: "term-keep", Kind: "terminal", Width: 80, Height: 24},
		{UID: "diff-1", Kind: "diff"},
		{UID: "term-collapsed", Kind: "terminal", Collapsed: true},
	}
	sizes := map[string][2]int{
		"term-1":    {120, 36},
		"term-keep": {80, 24},
		"term-2":    {100, 30},
	}

	mgr.Sync(BuildSubs(client, visible1, sizes))
	wantKeys1 := []string{"events", "term:term-1", "term:term-keep"}
	if got := mgr.ActiveKeys(); !reflect.DeepEqual(got, wantKeys1) {
		t.Fatalf("ActiveKeys = %v, want %v", got, wantKeys1)
	}

	// Wait for terminal streams to start, then push data through them.
	waitCond(t, time.Second, func() bool {
		termPort.mu.Lock()
		_, hasTerm := termPort.active["term-1"]
		_, hasKeep := termPort.active["term-keep"]
		termPort.mu.Unlock()
		return hasTerm && hasKeep
	}, "initial term-1 and term-keep streams")

	termPort.mu.Lock()
	var term1Req appport.TerminalStreamRequest
	for _, r := range termPort.reqs {
		if r.Target == "term-1" {
			term1Req = r
		}
	}
	if term1Req.Width != 120 || term1Req.Height != 36 || term1Req.MaxFPS != DefaultTerminalMaxFPS {
		t.Fatalf("unexpected TerminalStreamRequest for term-1: %+v", term1Req)
	}
	term1Ch := termPort.active["term-1"]
	term1Canceled := termPort.canceled["term-1"]
	termPort.mu.Unlock()

	term1Ch <- appport.TerminalFrame{FeedSeq: 1, Full: true, Width: 120, Height: 36}
	frameMsg := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		_, ok := m.(TerminalFrameMsg)
		return ok
	}).(TerminalFrameMsg)
	if frameMsg.PaneUID != "term-1" || frameMsg.Frame.PaneUID != "term-1" || frameMsg.Frame.FeedSeq != 1 {
		t.Fatalf("unexpected TerminalFrameMsg: %+v", frameMsg)
	}

	// Diff visibility: hide term-1, keep term-keep, show term-2.
	visible2 := []appport.PaneInfo{
		{UID: "term-keep", Kind: "terminal"},
		{UID: "term-2", Kind: "terminal"},
	}
	mgr.Sync(BuildSubs(client, visible2, sizes))
	wantKeys2 := []string{"events", "term:term-2", "term:term-keep"}
	if got := mgr.ActiveKeys(); !reflect.DeepEqual(got, wantKeys2) {
		t.Fatalf("ActiveKeys after diff = %v, want %v", got, wantKeys2)
	}

	// Hidden term-1 must be canceled promptly.
	select {
	case <-term1Canceled:
	case <-time.After(time.Second):
		t.Fatalf("hidden pane term-1 stream was not canceled")
	}

	// Unchanged term-keep must NOT have been restarted.
	termPort.mu.Lock()
	keepCalls := termPort.callCount["term-keep"]
	termPort.mu.Unlock()
	if keepCalls != 1 {
		t.Fatalf("expected term-keep to stay running with 1 call, got %d", keepCalls)
	}

	// Newly visible term-2 must start.
	waitCond(t, time.Second, func() bool {
		termPort.mu.Lock()
		defer termPort.mu.Unlock()
		return termPort.callCount["term-2"] == 1
	}, "term-2 stream start")
}

func TestBuildSubsTerminalFollowFallback(t *testing.T) {
	followPort := newFakeTerminalIOPort()
	client := appport.WorkbenchClient{
		Terminal: followPort, // TerminalStream intentionally nil to verify FollowPane fallback
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	msgs := make(chan runtime.Msg, 32)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})
	defer mgr.StopAll()

	visible := []appport.PaneInfo{{UID: "term-fb", Kind: "terminal", Width: 80, Height: 24}}
	mgr.Sync(BuildSubs(client, visible, nil))

	waitCond(t, time.Second, func() bool {
		followPort.mu.Lock()
		defer followPort.mu.Unlock()
		_, ok := followPort.active["term-fb"]
		return ok
	}, "FollowPane start")

	followPort.mu.Lock()
	ch := followPort.active["term-fb"]
	followPort.mu.Unlock()

	ch <- appport.EventEnvelope{Type: "pane.snapshot", Seq: 1, Text: "line1\nline2\n"}
	snapFrame := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		fm, ok := m.(TerminalFrameMsg)
		return ok && fm.Frame.Full
	}).(TerminalFrameMsg)
	if len(snapFrame.Frame.Rows) != 2 || snapFrame.Frame.Rows[0].Runs[0].Text != "line1" || snapFrame.Frame.Rows[1].Runs[0].Text != "line2" {
		t.Fatalf("unexpected fallback snapshot frame: %+v", snapFrame.Frame)
	}

	exitCode := 0
	ch <- appport.EventEnvelope{Type: "pane.exited", Seq: 2, ExitCode: &exitCode}
	close(ch)

	exitFrame := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		fm, ok := m.(TerminalFrameMsg)
		return ok && fm.Frame.Exited
	}).(TerminalFrameMsg)
	if !exitFrame.Frame.Exited || exitFrame.Frame.ExitCode != 0 {
		t.Fatalf("unexpected exited frame: %+v", exitFrame.Frame)
	}

	closed := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		_, ok := m.(StreamClosedMsg)
		return ok
	}).(StreamClosedMsg)
	if closed.Key != "term:term-fb" || closed.Err != nil {
		t.Fatalf("expected clean StreamClosedMsg for exited terminal, got %+v", closed)
	}
}

func TestEventStreamResyncRequiredTriggersFullResync(t *testing.T) {
	evCh := make(chan appport.EventEnvelope, 16)
	evPort := &fakeEventStreamPort{
		onSubscribe: func(ctx context.Context, _ appport.SubscribeRequest, _ int) (<-chan appport.EventEnvelope, func(), error) {
			return evCh, func() {}, nil
		},
	}
	var seqCounter atomic.Uint64
	queryPort := &fakeQueryPort{
		onFetch: func(_ context.Context, call int) (appport.WorkspaceSnapshot, error) {
			return appport.WorkspaceSnapshot{
				DaemonID: "daemon-1",
				Version:  uint64(100 + call),
			}, nil
		},
	}

	client := appport.WorkbenchClient{
		Events:  evPort,
		Queries: queryPort,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	msgs := make(chan runtime.Msg, 32)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})
	defer mgr.StopAll()

	subs := BuildSubsWithOptions(client, nil, nil, StreamOptions{
		Reconnect:      ReconnectPolicy{BaseDelay: 5 * time.Millisecond, MaxDelay: 20 * time.Millisecond},
		NextRefreshSeq: func() uint64 { return seqCounter.Add(1) },
	})
	mgr.Sync(subs)

	// Wait for connected state.
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		rs, ok := m.(ReconnectStateMsg)
		return ok && rs.State == ConnConnected
	})

	// Normal event does not trigger automatic resync.
	evCh <- appport.EventEnvelope{DaemonID: "daemon-1", Seq: 5, Type: "pane.output"}
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		em, ok := m.(EventEnvelopeMsg)
		return ok && em.Event.Seq == 5
	})
	if queryPort.Calls() != 0 {
		t.Fatalf("normal event should not trigger automatic resync, got %d calls", queryPort.Calls())
	}

	// Resync-required event emits EventEnvelopeMsg AND automatically triggers full ListWorkspaces resync.
	evCh <- appport.EventEnvelope{
		DaemonID:       "daemon-1",
		Seq:            42,
		Type:           appport.EventTypeResyncRequired,
		ResyncRequired: true,
		ResyncReason:   appport.ResyncReasonSeqGap,
	}

	var gotEvent, gotSnapshot bool
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for !gotEvent || !gotSnapshot {
		select {
		case m := <-msgs:
			switch msg := m.(type) {
			case EventEnvelopeMsg:
				if msg.Event.NeedsResync() && msg.Event.Seq == 42 {
					gotEvent = true
				}
			case WorkspaceSnapshotMsg:
				if msg.Err == nil && msg.Snapshot.Version == 101 && msg.Seq == 1 {
					gotSnapshot = true
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for resync event (%v) and snapshot (%v)", gotEvent, gotSnapshot)
		}
	}
}

func TestEventStreamReconnectBackoffAndZeroGoroutineLeak(t *testing.T) {
	var firstCh, secondCh chan appport.EventEnvelope
	evPort := &fakeEventStreamPort{
		onSubscribe: func(ctx context.Context, req appport.SubscribeRequest, attempt int) (<-chan appport.EventEnvelope, func(), error) {
			switch attempt {
			case 1, 2:
				return nil, func() {}, appport.NewError(appport.CodeUnavailable, "daemon starting")
			case 3:
				firstCh = make(chan appport.EventEnvelope, 8)
				firstCh <- appport.EventEnvelope{DaemonID: "daemon-A", Seq: 7, Type: "pane.created"}
				return firstCh, func() {}, nil
			default:
				secondCh = make(chan appport.EventEnvelope, 8)
				return secondCh, func() {}, nil
			}
		},
	}
	queryPort := &fakeQueryPort{
		snap: appport.WorkspaceSnapshot{DaemonID: "daemon-A", Version: 77},
	}

	client := appport.WorkbenchClient{
		Events:  evPort,
		Queries: queryPort,
	}

	ctx, cancel := context.WithCancel(context.Background())
	msgs := make(chan runtime.Msg, 64)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})

	policy := ReconnectPolicy{
		BaseDelay: 5 * time.Millisecond,
		MaxDelay:  40 * time.Millisecond,
	}
	mgr.Sync(BuildSubsWithOptions(client, nil, nil, StreamOptions{Reconnect: policy}))

	// Expect Connecting -> Reconnecting(#1, 5ms) -> Reconnecting(#2, 10ms) -> Connected -> Event(seq=7) + recovery snapshot.
	var reconnectingAttempts []ReconnectStateMsg
	var gotSeq7, gotRecoverySnap bool
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for !gotSeq7 || !gotRecoverySnap {
		select {
		case m := <-msgs:
			switch msg := m.(type) {
			case ReconnectStateMsg:
				if msg.State == ConnReconnecting {
					reconnectingAttempts = append(reconnectingAttempts, msg)
				}
			case EventEnvelopeMsg:
				if msg.Event.Seq == 7 {
					gotSeq7 = true
				}
			case WorkspaceSnapshotMsg:
				if msg.Snapshot.Version == 77 {
					gotRecoverySnap = true
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for initial reconnect recovery (seq7=%v snap=%v)", gotSeq7, gotRecoverySnap)
		}
	}
	if len(reconnectingAttempts) < 2 {
		t.Fatalf("expected >= 2 reconnect attempts, got %+v", reconnectingAttempts)
	}
	if reconnectingAttempts[0].Attempt != 1 || reconnectingAttempts[0].NextRetryIn != 5*time.Millisecond {
		t.Fatalf("unexpected attempt 1 backoff: %+v", reconnectingAttempts[0])
	}
	if reconnectingAttempts[1].Attempt != 2 || reconnectingAttempts[1].NextRetryIn != 10*time.Millisecond {
		t.Fatalf("unexpected attempt 2 backoff: %+v", reconnectingAttempts[1])
	}

	// Simulate mid-stream drop; reconnect must carry SinceSeq=7 and ExpectedDaemonID="daemon-A".
	close(firstCh)
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		rs, ok := m.(ReconnectStateMsg)
		return ok && rs.State == ConnConnected
	})

	reqs := evPort.Requests()
	if len(reqs) < 4 {
		t.Fatalf("expected at least 4 SubscribeEvents calls, got %d", len(reqs))
	}
	lastReq := reqs[len(reqs)-1]
	if lastReq.SinceSeq != 7 || lastReq.ExpectedDaemonID != "daemon-A" || !lastReq.Replay {
		t.Fatalf("reconnect request did not preserve cursor: %+v", lastReq)
	}

	cancel()
	mgr.StopAll()
	if evPort.unsubCalls.Load() < 2 {
		t.Fatalf("expected unsub to be invoked on drop and shutdown, got %d", evPort.unsubCalls.Load())
	}
}

func TestReconnectCancellationMidBackoffZeroLeak(t *testing.T) {
	// Stabilize baseline goroutine count before starting subscriptions.
	goruntime.GC()
	time.Sleep(10 * time.Millisecond)
	baseGoroutines := goruntime.NumGoroutine()

	evPort := &fakeEventStreamPort{
		onSubscribe: func(ctx context.Context, _ appport.SubscribeRequest, _ int) (<-chan appport.EventEnvelope, func(), error) {
			return nil, func() {}, appport.NewError(appport.CodeUnavailable, "offline")
		},
	}
	termPort := newFakeTerminalStreamPort()
	termPort.errFor["t-backoff"] = appport.NewError(appport.CodeUnavailable, "offline")
	queryBlocked := make(chan struct{})
	queryPort := &fakeQueryPort{
		onFetch: func(ctx context.Context, _ int) (appport.WorkspaceSnapshot, error) {
			close(queryBlocked)
			<-ctx.Done()
			return appport.WorkspaceSnapshot{}, ctx.Err()
		},
	}

	client := appport.WorkbenchClient{
		Events:         evPort,
		Queries:        queryPort,
		TerminalStream: termPort,
	}

	ctx, cancel := context.WithCancel(context.Background())
	msgs := make(chan runtime.Msg, 32)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})

	// Deliberately long 10s backoff to prove cancellation wakes immediately instead of sleeping.
	subs := BuildSubsWithOptions(client, []appport.PaneInfo{
		{UID: "t-backoff", Kind: "terminal"},
	}, nil, StreamOptions{
		Reconnect: ReconnectPolicy{BaseDelay: 10 * time.Second, MaxDelay: 10 * time.Second},
	})
	mgr.Sync(subs)

	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		rs, ok := m.(ReconnectStateMsg)
		return ok && rs.State == ConnReconnecting
	})

	start := time.Now()
	cancel()
	mgr.StopAll()
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("StopAll blocked for %v during 10s backoff; expected immediate cancellation", elapsed)
	}

	waitCond(t, time.Second, func() bool {
		goruntime.GC()
		return goruntime.NumGoroutine() <= baseGoroutines+2
	}, "goroutine count return to baseline")
}

func TestNonRetryableEventErrorStopsWithoutRetry(t *testing.T) {
	evPort := &fakeEventStreamPort{
		onSubscribe: func(_ context.Context, _ appport.SubscribeRequest, _ int) (<-chan appport.EventEnvelope, func(), error) {
			return nil, func() {}, appport.NewError(appport.CodeUnauthorized, "bad token")
		},
	}
	client := appport.WorkbenchClient{Events: evPort}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	msgs := make(chan runtime.Msg, 16)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})
	defer mgr.StopAll()

	mgr.Sync(BuildSubs(client, nil, nil))

	disc := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		rs, ok := m.(ReconnectStateMsg)
		return ok && rs.State == ConnDisconnected
	}).(ReconnectStateMsg)
	if !appport.IsCode(disc.Err, appport.CodeUnauthorized) {
		t.Fatalf("expected unauthorized error, got %v", disc.Err)
	}
	closed := waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		_, ok := m.(StreamClosedMsg)
		return ok
	}).(StreamClosedMsg)
	if closed.Key != SubKeyEvents {
		t.Fatalf("expected events StreamClosedMsg, got %+v", closed)
	}
	if len(evPort.Requests()) != 1 {
		t.Fatalf("non-retryable error must not retry, got %d requests", len(evPort.Requests()))
	}
}

func TestReconnectPolicyDelayBounds(t *testing.T) {
	p := ReconnectPolicy{BaseDelay: 100 * time.Millisecond, MaxDelay: 500 * time.Millisecond}
	if got := p.Delay(1); got != 100*time.Millisecond {
		t.Fatalf("attempt 1 = %v, want 100ms", got)
	}
	if got := p.Delay(2); got != 200*time.Millisecond {
		t.Fatalf("attempt 2 = %v, want 200ms", got)
	}
	if got := p.Delay(3); got != 400*time.Millisecond {
		t.Fatalf("attempt 3 = %v, want 400ms", got)
	}
	if got := p.Delay(4); got != 500*time.Millisecond {
		t.Fatalf("attempt 4 = %v, want 500ms", got)
	}
	if got := p.Delay(100); got != 500*time.Millisecond {
		t.Fatalf("attempt 100 = %v, want 500ms", got)
	}
}

func TestRefreshCmdAndLayoutSurfaceCommands(t *testing.T) {
	ctx := context.Background()

	// RefreshCmd nil port & success & error.
	if res := RefreshCmd(appport.WorkbenchClient{}, 3)(ctx).(WorkspaceSnapshotMsg); !appport.IsCode(res.Err, appport.CodeUnavailable) || res.Seq != 3 {
		t.Fatalf("expected unavailable RefreshCmd error, got %+v", res)
	}
	qp := &fakeQueryPort{snap: appport.WorkspaceSnapshot{DaemonID: "d-ok", Version: 9}}
	if res := RefreshCmd(appport.WorkbenchClient{Queries: qp}, 4)(ctx).(WorkspaceSnapshotMsg); res.Err != nil || res.Seq != 4 || res.Snapshot.Version != 9 {
		t.Fatalf("unexpected RefreshCmd result: %+v", res)
	}

	lp := &fakeLayoutPort{
		splitPane: appport.PaneInfo{WorkspaceID: 1, TabID: 10, UID: "p-new", Kind: "terminal"},
		zoomRes:   appport.ZoomPaneResult{WorkspaceID: 1, PaneID: 2, Zoomed: true, ZoomedPaneID: 2},
		newWS:     appport.WorkspaceInfo{ID: 3, Title: "gamma", ActiveTabID: 30, ActivePaneUID: "p30"},
		newTabRes: appport.NewTabResult{
			Tab:  appport.TabInfo{ID: 12, WorkspaceID: 1, Title: "shell"},
			Pane: appport.PaneInfo{UID: "p12"},
		},
		tabActRes: appport.TabActionResult{OK: true, WorkspaceID: 1, TabID: 12, PaneUID: "p12"},
	}
	sp := &fakeSurfacePort{
		popupRes: appport.PopupResult{
			OK:      true,
			Visible: true,
			Floating: &appport.FloatingPaneInfo{
				PaneID:  99,
				PaneUID: "p-pop",
				Kind:    "terminal",
				Visible: true,
			},
		},
		syncState: true,
	}
	client := appport.WorkbenchClient{Layout: lp, Surface: sp}

	cases := []struct {
		name       string
		cmd        runtime.Cmd
		wantAction string
		check      func(t *testing.T, res ActionResultMsg)
	}{
		{
			name:       "SplitPaneCmd",
			cmd:        SplitPaneCmd(client, appport.SplitRequest{Target: "p1", Direction: "right", Kind: "terminal"}),
			wantAction: "split_pane",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.PaneUID != "p-new" || res.WorkspaceID != 1 || res.TabID != 10 {
					t.Fatalf("unexpected SplitPane result: %+v", res)
				}
			},
		},
		{name: "ClosePaneCmd", cmd: ClosePaneCmd(client, "p1"), wantAction: "close_pane"},
		{name: "FocusPaneCmd", cmd: FocusPaneCmd(client, "p2"), wantAction: "focus_pane"},
		{name: "ResizePaneCmd", cmd: ResizePaneCmd(client, appport.ResizePaneRequest{Target: "p1", Direction: "right", Step: 0.05}), wantAction: "resize_pane"},
		{name: "SetSplitRatioCmd", cmd: SetSplitRatioCmd(client, appport.SetSplitRatioRequest{Target: "p1", Axis: "horizontal", Ratio: 0.6}), wantAction: "set_split_ratio"},
		{
			name:       "ZoomPaneCmd",
			cmd:        ZoomPaneCmd(client, "p2", ""),
			wantAction: "zoom_pane",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.Zoomed == nil || !*res.Zoomed || lp.lastCall != "ZoomPane:p2:toggle" {
					t.Fatalf("unexpected ZoomPane result=%+v lastCall=%q", res, lp.lastCall)
				}
			},
		},
		{name: "SwapPaneCmd", cmd: SwapPaneCmd(client, "p1", "p2"), wantAction: "swap_pane"},
		{name: "ApplyPresetCmd", cmd: ApplyPresetCmd(client, "w1", "t1", "grid"), wantAction: "apply_preset"},
		{name: "BalanceLayoutCmd", cmd: BalanceLayoutCmd(client, "w1"), wantAction: "balance_layout"},
		{
			name:       "NewWorkspaceCmd",
			cmd:        NewWorkspaceCmd(client, "gamma"),
			wantAction: "new_workspace",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.WorkspaceID != 3 || res.PaneUID != "p30" {
					t.Fatalf("unexpected NewWorkspace result: %+v", res)
				}
			},
		},
		{name: "SwitchWorkspaceCmd", cmd: SwitchWorkspaceCmd(client, "w2"), wantAction: "switch_workspace"},
		{name: "KillWorkspaceCmd", cmd: KillWorkspaceCmd(client, "w2", false), wantAction: "kill_workspace"},
		{name: "RenameWorkspaceCmd", cmd: RenameWorkspaceCmd(client, "w1", "renamed"), wantAction: "rename_workspace"},
		{
			name:       "NewTabCmd",
			cmd:        NewTabCmd(client, appport.NewTabRequest{Workspace: "w1", Kind: "terminal", Title: "shell"}),
			wantAction: "new_tab",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.TabID != 12 || res.PaneUID != "p12" {
					t.Fatalf("unexpected NewTab result: %+v", res)
				}
			},
		},
		{name: "SwitchTabCmd", cmd: SwitchTabCmd(client, "w1", "t2"), wantAction: "switch_tab"},
		{name: "CloseTabCmd", cmd: CloseTabCmd(client, "w1", "t2", false), wantAction: "close_tab"},
		{name: "RenameTabCmd", cmd: RenameTabCmd(client, "w1", "t1", "work"), wantAction: "rename_tab"},
		{
			name:       "TogglePopupCmd",
			cmd:        TogglePopupCmd(client, appport.PopupRequest{Workspace: "w1", Toggle: true}),
			wantAction: "toggle_popup",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.Popup == nil || !res.Popup.Visible || res.PaneUID != "p-pop" {
					t.Fatalf("unexpected TogglePopup result: %+v", res)
				}
			},
		},
		{name: "ClosePopupCmd", cmd: ClosePopupCmd(client, "w1"), wantAction: "close_popup"},
		{
			name:       "ToggleSyncInputCmd",
			cmd:        ToggleSyncInputCmd(client, "w1", "t1"),
			wantAction: "toggle_sync_input",
			check: func(t *testing.T, res ActionResultMsg) {
				if res.SyncInput == nil || !*res.SyncInput {
					t.Fatalf("unexpected ToggleSyncInput result: %+v", res)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := tc.cmd(ctx)
			res, ok := msg.(ActionResultMsg)
			if !ok {
				t.Fatalf("expected ActionResultMsg, got %T", msg)
			}
			if res.Err != nil {
				t.Fatalf("unexpected error: %v", res.Err)
			}
			if res.Action != tc.wantAction {
				t.Fatalf("action = %q, want %q", res.Action, tc.wantAction)
			}
			if tc.check != nil {
				tc.check(t, res)
			}
		})
	}

	// Verify nil ports return CodeUnavailable cleanly without panicking.
	nilClient := appport.WorkbenchClient{}
	if res := SplitPaneCmd(nilClient, appport.SplitRequest{})(ctx).(ActionResultMsg); !appport.IsCode(res.Err, appport.CodeUnavailable) {
		t.Fatalf("expected unavailable error for nil Layout port, got %+v", res)
	}
	if res := SetSplitRatioCmd(nilClient, appport.SetSplitRatioRequest{})(ctx).(ActionResultMsg); !appport.IsCode(res.Err, appport.CodeUnavailable) {
		t.Fatalf("expected unavailable error for nil Surface port, got %+v", res)
	}

	// Verify backend error propagation.
	lp.err = errors.New("split denied")
	if res := ClosePaneCmd(client, "p1")(ctx).(ActionResultMsg); !errors.Is(res.Err, lp.err) {
		t.Fatalf("expected propagated error, got %+v", res)
	}
}

func TestEventStreamDaemonChangedResetsCursorOnReconnect(t *testing.T) {
	var ch1, ch2 chan appport.EventEnvelope
	evPort := &fakeEventStreamPort{
		onSubscribe: func(_ context.Context, _ appport.SubscribeRequest, attempt int) (<-chan appport.EventEnvelope, func(), error) {
			if attempt == 1 {
				ch1 = make(chan appport.EventEnvelope, 8)
				return ch1, func() {}, nil
			}
			ch2 = make(chan appport.EventEnvelope, 8)
			return ch2, func() {}, nil
		},
	}
	queryPort := &fakeQueryPort{snap: appport.WorkspaceSnapshot{DaemonID: "daemon-B", Version: 1}}
	client := appport.WorkbenchClient{Events: evPort, Queries: queryPort}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	msgs := make(chan runtime.Msg, 32)
	mgr := runtime.NewSubManager(ctx, func(_ context.Context, msg runtime.Msg) {
		msgs <- msg
	})
	defer mgr.StopAll()

	mgr.Sync(BuildSubsWithOptions(client, nil, nil, StreamOptions{
		InitialSeq: 9,
		DaemonID:   "daemon-A",
		Reconnect:  ReconnectPolicy{BaseDelay: 5 * time.Millisecond, MaxDelay: 10 * time.Millisecond},
	}))

	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		rs, ok := m.(ReconnectStateMsg)
		return ok && rs.State == ConnConnected
	})

	ch1 <- appport.EventEnvelope{
		DaemonID:       "daemon-B",
		Seq:            1,
		Type:           appport.EventTypeResyncRequired,
		ResyncRequired: true,
		ResyncReason:   appport.ResyncReasonDaemonChanged,
	}
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		sm, ok := m.(WorkspaceSnapshotMsg)
		return ok && sm.Snapshot.DaemonID == "daemon-B"
	})
	close(ch1)

	waitCond(t, time.Second, func() bool {
		return len(evPort.Requests()) >= 2
	}, "second SubscribeEvents after daemon change")

	reqs := evPort.Requests()
	if reqs[0].SinceSeq != 9 || reqs[0].ExpectedDaemonID != "daemon-A" {
		t.Fatalf("unexpected initial request: %+v", reqs[0])
	}
	if reqs[1].SinceSeq != 1 || reqs[1].ExpectedDaemonID != "daemon-B" {
		t.Fatalf("reconnect after daemon_changed did not reset cursor: %+v", reqs[1])
	}
}

func TestTerminalStreamReconnectsImmediatelyOnResyncRequired(t *testing.T) {
	streamPort := newFakeTerminalStreamPort()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	msgs := make(chan runtime.Msg, 16)
	sub := newTerminalStreamSub(streamPort, "pn_term_1", "cli-1", 80, 24, 60, ReconnectPolicy{
		BaseDelay: 5 * time.Second, // large backoff proves resync reconnects immediately!
		MaxDelay:  10 * time.Second,
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		sub(ctx, func(msg runtime.Msg) { msgs <- msg })
	}()

	waitCond(t, time.Second, func() bool {
		streamPort.mu.Lock()
		defer streamPort.mu.Unlock()
		return streamPort.callCount["pn_term_1"] >= 1
	}, "initial StreamTerminal connection")

	streamPort.mu.Lock()
	ch1 := streamPort.active["pn_term_1"]
	streamPort.mu.Unlock()

	// Initial full frame on stream #1.
	ch1 <- appport.TerminalFrame{PaneUID: "pn_term_1", Full: true, Width: 80, Height: 24, FeedSeq: 1}
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		tf, ok := m.(TerminalFrameMsg)
		return ok && tf.Frame.Full && tf.Frame.FeedSeq == 1
	})

	// Overflow resync signal on stream #1 must trigger immediate reconnect without waiting for backoff.
	ch1 <- appport.TerminalFrame{PaneUID: "pn_term_1", ResyncRequired: true, ResyncReason: "overflow"}
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		tf, ok := m.(TerminalFrameMsg)
		return ok && tf.Frame.ResyncRequired
	})

	waitCond(t, time.Second, func() bool {
		streamPort.mu.Lock()
		defer streamPort.mu.Unlock()
		return streamPort.callCount["pn_term_1"] >= 2
	}, "immediate second StreamTerminal connection after ResyncRequired")

	streamPort.mu.Lock()
	ch2 := streamPort.active["pn_term_1"]
	streamPort.mu.Unlock()

	// Stream #2 delivers the fresh Full=true recovery frame.
	ch2 <- appport.TerminalFrame{PaneUID: "pn_term_1", Full: true, Width: 80, Height: 24, FeedSeq: 99}
	waitMsg(t, msgs, time.Second, func(m runtime.Msg) bool {
		tf, ok := m.(TerminalFrameMsg)
		return ok && tf.Frame.Full && tf.Frame.FeedSeq == 99
	})

	cancel()
	<-done
}

type overflowOnlyStream struct {
	appport.TerminalStreamPort
	calls int
}

func (p *overflowOnlyStream) StreamTerminal(context.Context, appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	p.calls++
	ch := make(chan appport.TerminalFrame, 1)
	ch <- appport.TerminalFrame{ResyncRequired: true}
	close(ch)
	return ch, nil, nil
}

func TestTerminalResyncHonorsRetryBudget(t *testing.T) {
	port := &overflowOnlyStream{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	sub := newTerminalStreamSub(port, "pane", "client", 80, 24, 60, ReconnectPolicy{MaxAttempts: 1, BaseDelay: time.Millisecond})
	var closed bool
	sub(ctx, func(msg runtime.Msg) {
		if m, ok := msg.(StreamClosedMsg); ok {
			closed = m.Err != nil
		}
	})
	// Initial stream, immediate resync, then one retry with backoff.
	if !closed || port.calls != 3 {
		t.Fatalf("closed with error=%v, calls=%d", closed, port.calls)
	}
}
