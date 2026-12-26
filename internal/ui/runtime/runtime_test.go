package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/core/layout"
	"dodo/internal/term/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

// fakeScreen is a thread-safe in-memory tcell.Screen for deterministic runtime tests.
type fakeScreen struct {
	tcell.Screen

	mu            sync.Mutex
	buf           *render.BufferSurface
	events        chan tcell.Event
	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	showCalls     int
	syncCalls     int
	ttyObj        tcell.Tty
}

func newFakeScreen(w, h int) *fakeScreen {
	return &fakeScreen{
		buf:    render.NewBufferSurface(w, h),
		events: make(chan tcell.Event, 128),
	}
}

func (s *fakeScreen) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Size()
}

func (s *fakeScreen) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Clear(tcell.StyleDefault)
}

func (s *fakeScreen) SetContent(x, y int, primary rune, combining []rune, style tcell.Style) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.SetContent(x, y, primary, combining, style)
}

func (s *fakeScreen) ShowCursor(x, y int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x < 0 || y < 0 {
		s.cursorVisible = false
		return
	}
	s.cursorVisible = true
	s.cursorX = x
	s.cursorY = y
}

func (s *fakeScreen) HideCursor() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorVisible = false
}

func (s *fakeScreen) SetCursorStyle(cs tcell.CursorStyle, _ ...tcell.Color) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorStyle = cs
}

func (s *fakeScreen) Show() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.showCalls++
}

func (s *fakeScreen) Sync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncCalls++
}

func (s *fakeScreen) EventQ() chan tcell.Event { return s.events }

func (s *fakeScreen) Tty() (tcell.Tty, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ttyObj == nil {
		return nil, false
	}
	return s.ttyObj, true
}

func (s *fakeScreen) setSize(w, h int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Resize(w, h)
}

func (s *fakeScreen) cursorState() (x, y int, visible bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursorX, s.cursorY, s.cursorVisible
}

func (s *fakeScreen) counts() (show, syncCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.showCalls, s.syncCalls
}

func (s *fakeScreen) rowText(y int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.RowText(y)
}

type fakeColorSchemeEv struct {
	tcell.EventTime
	scheme tty.ColorScheme
}

func (e *fakeColorSchemeEv) ColorScheme() tty.ColorScheme { return e.scheme }

// pipeTty implements tcell.Tty backed by an io.Pipe for testing ColorTty OSC 2031 push.
type pipeTty struct {
	tcell.Tty
	r *io.PipeReader
	w *io.PipeWriter
}

func newPipeTty() *pipeTty {
	r, w := io.Pipe()
	return &pipeTty{r: r, w: w}
}

func (p *pipeTty) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeTty) Write(b []byte) (int, error) { return len(b), nil }
func (p *pipeTty) Stop() error                 { return nil }
func (p *pipeTty) Close() error {
	_ = p.w.Close()
	return p.r.Close()
}

type burstMsg struct{ n int }

type coalesceModel struct {
	count      atomic.Int64
	viewCalls  atomic.Int64
	lastTarget int
	doneCh     chan struct{}
	doneOnce   sync.Once
}

func (m *coalesceModel) Init() Cmd { return nil }
func (m *coalesceModel) Update(msg Msg) (Model, Cmd) {
	if b, ok := msg.(burstMsg); ok {
		got := m.count.Add(1)
		if int(got) >= m.lastTarget || b.n == m.lastTarget {
			m.doneOnce.Do(func() { close(m.doneCh) })
		}
	}
	return m, nil
}
func (m *coalesceModel) View(c *render.Canvas, _ *render.HitMap) {
	m.viewCalls.Add(1)
	c.DrawText(0, 0, c.Width(), fmt.Sprintf("count=%d", m.count.Load()), tcell.StyleDefault)
}
func (m *coalesceModel) Subs() SubSet { return nil }

func TestProgramFrameCoalescing60FPS(t *testing.T) {
	scr := newFakeScreen(40, 5)
	model := &coalesceModel{
		lastTarget: 250,
		doneCh:     make(chan struct{}),
	}

	rendered2 := make(chan struct{})
	var rendered2Once sync.Once
	prog := NewProgram(scr, model, Options{
		FrameInterval: 30 * time.Millisecond,
		MsgQueueSize:  512,
		OnRender: func(frame uint64) {
			if frame >= 2 && model.count.Load() == 250 {
				rendered2Once.Do(func() { close(rendered2) })
			}
		},
	})

	runDone := make(chan error, 1)
	go func() { runDone <- prog.Run(context.Background()) }()

	// Wait for frame 1 initial render.
	deadline := time.After(2 * time.Second)
	for prog.FrameCount() < 1 {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for initial frame")
		default:
			time.Sleep(time.Millisecond)
		}
	}

	// Send 250 rapid stream updates within a tiny burst (< frameInterval).
	for i := 1; i <= 250; i++ {
		prog.Send(burstMsg{n: i})
	}

	select {
	case <-model.doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for 250 updates, got %d", model.count.Load())
	}
	select {
	case <-rendered2:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for coalesced render, frameCount=%d", prog.FrameCount())
	}

	prog.Quit("done")
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Program.Run error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Program.Run did not exit")
	}

	// 250 rapid updates must coalesce dramatically (initial frame + 1..3 coalesced frames max).
	frames := prog.FrameCount()
	if frames < 2 || frames > 4 {
		t.Fatalf("expected coalesced frames in [2,4] for 250 rapid updates, got %d", frames)
	}
	if got := scr.rowText(0); got != "count=250" {
		t.Fatalf("rendered row 0 = %q, want count=250", got)
	}
}

type subTickMsg struct{ key string }
type subSwitchMsg struct{ keys []string }

type subTestModel struct {
	mu       sync.Mutex
	wantKeys []string
	received map[string]int

	activeSubs  atomic.Int32
	startsByKey map[string]*atomic.Int32
	stoppedKeys map[string]chan struct{}
	subTickCh   chan string
	longCmdLive atomic.Int32
}

func newSubTestModel() *subTestModel {
	return &subTestModel{
		wantKeys: []string{"a", "b"},
		received: make(map[string]int),
		startsByKey: map[string]*atomic.Int32{
			"a": {},
			"b": {},
			"c": {},
		},
		stoppedKeys: map[string]chan struct{}{
			"a": make(chan struct{}),
			"b": make(chan struct{}),
			"c": make(chan struct{}),
		},
		subTickCh: make(chan string, 32),
	}
}

func (m *subTestModel) Init() Cmd {
	// Spawn a long-lived Cmd that must be cleanly canceled on shutdown.
	return func(ctx context.Context) Msg {
		m.longCmdLive.Add(1)
		defer m.longCmdLive.Add(-1)
		<-ctx.Done()
		return nil
	}
}

func (m *subTestModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case subTickMsg:
		m.mu.Lock()
		m.received[msg.key]++
		m.mu.Unlock()
		select {
		case m.subTickCh <- msg.key:
		default:
		}
	case subSwitchMsg:
		m.mu.Lock()
		m.wantKeys = append([]string(nil), msg.keys...)
		m.mu.Unlock()
	}
	return m, nil
}

func (m *subTestModel) View(c *render.Canvas, _ *render.HitMap) {
	c.DrawText(0, 0, c.Width(), "subs-test", tcell.StyleDefault)
}

func (m *subTestModel) Subs() SubSet {
	m.mu.Lock()
	keys := append([]string(nil), m.wantKeys...)
	m.mu.Unlock()

	set := make(SubSet, len(keys))
	for _, k := range keys {
		key := k
		set[key] = func(ctx context.Context, send func(Msg)) {
			m.activeSubs.Add(1)
			m.startsByKey[key].Add(1)
			defer func() {
				m.activeSubs.Add(-1)
				close(m.stoppedKeys[key])
			}()
			send(subTickMsg{key: key})
			<-ctx.Done()
		}
	}
	return set
}

func TestSubManagerAddRemoveCancelZeroLeaks(t *testing.T) {
	scr := newFakeScreen(40, 5)
	model := newSubTestModel()
	prog := NewProgram(scr, model, Options{FrameInterval: 10 * time.Millisecond})

	runDone := make(chan error, 1)
	go func() { runDone <- prog.Run(context.Background()) }()

	waitForTick := func(want string) {
		t.Helper()
		timeout := time.After(2 * time.Second)
		for {
			select {
			case got := <-model.subTickCh:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for sub tick %q", want)
			}
		}
	}

	// Both initial subscriptions "a" and "b" start and emit ticks.
	seen := map[string]bool{}
	timeout := time.After(2 * time.Second)
	for len(seen) < 2 {
		select {
		case k := <-model.subTickCh:
			seen[k] = true
		case <-timeout:
			t.Fatalf("timed out waiting for initial subs a & b, saw %v", seen)
		}
	}

	// Switch from {a, b} -> {b, c}: "a" must cancel, "b" stays uninterrupted, "c" starts.
	prog.Send(subSwitchMsg{keys: []string{"b", "c"}})
	select {
	case <-model.stoppedKeys["a"]:
	case <-time.After(2 * time.Second):
		t.Fatal("removed sub 'a' was not canceled")
	}
	waitForTick("c")

	if got := model.startsByKey["b"].Load(); got != 1 {
		t.Fatalf("sub 'b' restarted %d times, want 1", got)
	}
	if got := model.activeSubs.Load(); got != 2 {
		t.Fatalf("active subs = %d, want 2 (b and c)", got)
	}

	// Quit and verify ZERO leaked sub or cmd goroutines remain after Run returns.
	prog.Quit("test-complete")
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Program.Run error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Program.Run did not exit cleanly")
	}

	if got := model.activeSubs.Load(); got != 0 {
		t.Fatalf("leaked %d subscription goroutines after exit", got)
	}
	if got := model.longCmdLive.Load(); got != 0 {
		t.Fatalf("leaked %d command goroutines after exit", got)
	}
	if prog.ExitReason() != "test-complete" {
		t.Fatalf("ExitReason = %q, want test-complete", prog.ExitReason())
	}
}

type barrierMsg struct {
	entered chan struct{}
	release chan struct{}
}
type streamItemMsg struct{ id int }

type priorityModel struct {
	mu          sync.Mutex
	order       []string
	keyReceived chan struct{}
	keyOnce     sync.Once
}

func (m *priorityModel) Init() Cmd { return nil }
func (m *priorityModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case barrierMsg:
		close(msg.entered)
		<-msg.release
	case KeyMsg:
		m.mu.Lock()
		m.order = append(m.order, "key:"+msg.Str())
		m.mu.Unlock()
		m.keyOnce.Do(func() { close(m.keyReceived) })
	case streamItemMsg:
		m.mu.Lock()
		m.order = append(m.order, fmt.Sprintf("stream:%d", msg.id))
		m.mu.Unlock()
	}
	return m, nil
}
func (m *priorityModel) View(*render.Canvas, *render.HitMap) {}
func (m *priorityModel) Subs() SubSet                        { return nil }

func TestPrioritizedInputAheadOfStreamBurst(t *testing.T) {
	scr := newFakeScreen(40, 5)
	model := &priorityModel{keyReceived: make(chan struct{})}
	prog := NewProgram(scr, model, Options{
		FrameInterval: 20 * time.Millisecond,
		MsgQueueSize:  256,
	})

	runDone := make(chan error, 1)
	go func() { runDone <- prog.Run(context.Background()) }()

	// Pause the UI goroutine deterministically with a barrier message.
	entered := make(chan struct{})
	release := make(chan struct{})
	prog.Send(barrierMsg{entered: entered, release: release})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for barrier")
	}

	// Flood 100 low-priority stream messages first, THEN enqueue 1 high-priority KeyMsg.
	for i := 0; i < 100; i++ {
		prog.Send(streamItemMsg{id: i})
	}
	prog.Send(KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone)})

	// Release barrier: KeyMsg MUST be processed FIRST ahead of all 100 queued stream messages!
	close(release)

	select {
	case <-model.keyReceived:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for KeyMsg")
	}

	prog.Quit("done")
	<-runDone

	model.mu.Lock()
	order := append([]string(nil), model.order...)
	model.mu.Unlock()

	if len(order) == 0 || order[0] != "key:x" {
		t.Fatalf("expected key:x to preempt 100 queued stream messages, got first=%v (len=%d)", order[:min(5, len(order))], len(order))
	}
}

type eventAuditModel struct {
	mu        sync.Mutex
	anchorOn  bool
	anchorX   int
	anchorY   int
	keys      []string
	mice      []string
	pastes    []string
	resizes   []ResizeMsg
	focuses   []bool
	schemes   []bool
	seqOrder  []int
	batchSeen map[int]bool
	eventCh   chan string
}

func newEventAuditModel() *eventAuditModel {
	return &eventAuditModel{
		anchorOn:  true,
		anchorX:   7,
		anchorY:   2,
		batchSeen: make(map[int]bool),
		eventCh:   make(chan string, 64),
	}
}

type toggleAnchorMsg struct {
	on   bool
	x, y int
}
type seqStepMsg struct{ step int }
type batchItemMsg struct{ id int }

func (m *eventAuditModel) Init() Cmd {
	return Batch(
		func(context.Context) Msg { return batchItemMsg{id: 1} },
		func(context.Context) Msg { return batchItemMsg{id: 2} },
		Sequence(
			func(context.Context) Msg { return seqStepMsg{step: 1} },
			After(2*time.Millisecond, func(time.Time) Msg { return seqStepMsg{step: 2} }),
			func(context.Context) Msg { return seqStepMsg{step: 3} },
		),
	)
}

func (m *eventAuditModel) Update(msg Msg) (Model, Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch msg := msg.(type) {
	case KeyMsg:
		m.keys = append(m.keys, msg.Str())
		m.eventCh <- "key:" + msg.Str()
	case MouseMsg:
		x, y := msg.Position()
		entry := fmt.Sprintf("%d,%d", x, y)
		m.mice = append(m.mice, entry)
		m.eventCh <- "mouse:" + entry
	case PasteMsg:
		m.pastes = append(m.pastes, msg.Text)
		m.eventCh <- "paste:" + msg.Text
	case ResizeMsg:
		m.resizes = append(m.resizes, msg)
		m.eventCh <- fmt.Sprintf("resize:%dx%d", msg.Width, msg.Height)
	case FocusMsg:
		m.focuses = append(m.focuses, msg.Focused)
		m.eventCh <- fmt.Sprintf("focus:%v", msg.Focused)
	case ColorSchemeMsg:
		m.schemes = append(m.schemes, msg.Dark)
		m.eventCh <- fmt.Sprintf("scheme:%v", msg.Dark)
	case toggleAnchorMsg:
		m.anchorOn = msg.on
		m.anchorX = msg.x
		m.anchorY = msg.y
		m.eventCh <- fmt.Sprintf("anchor:%v", msg.on)
	case seqStepMsg:
		m.seqOrder = append(m.seqOrder, msg.step)
		m.eventCh <- fmt.Sprintf("seq:%d", msg.step)
	case batchItemMsg:
		m.batchSeen[msg.id] = true
		m.eventCh <- fmt.Sprintf("batch:%d", msg.id)
	}
	return m, nil
}

func (m *eventAuditModel) View(c *render.Canvas, _ *render.HitMap) {
	m.mu.Lock()
	on, x, y := m.anchorOn, m.anchorX, m.anchorY
	m.mu.Unlock()
	c.DrawText(0, 0, c.Width(), "audit", tcell.StyleDefault)
	if on {
		c.SetIMEAnchor(x, y)
	}
}

func (m *eventAuditModel) Subs() SubSet { return nil }

func TestProgramEventRoutingIMECursorBatchSequenceAndColorTty(t *testing.T) {
	scr := newFakeScreen(40, 10)
	ptty := newPipeTty()
	defer ptty.Close()
	ctty := tty.NewColorTty(ptty)
	scr.ttyObj = ctty

	model := newEventAuditModel()
	frameCh := make(chan uint64, 64)
	prog := NewProgram(scr, model, Options{
		FrameInterval: 5 * time.Millisecond,
		OnRender: func(n uint64) {
			select {
			case frameCh <- n:
			default:
			}
		},
	})

	runDone := make(chan error, 1)
	go func() { runDone <- prog.Run(context.Background()) }()

	waitEvent := func(want string) {
		t.Helper()
		timeout := time.After(2 * time.Second)
		for {
			select {
			case got := <-model.eventCh:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for event %q", want)
			}
		}
	}

	// Wait for initial frame + verify IME anchor ShowCursor(7, 2).
	select {
	case <-frameCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame 1")
	}
	cx, cy, vis := scr.cursorState()
	if !vis || cx != 7 || cy != 2 {
		t.Fatalf("initial cursor = (%d,%d,vis=%v), want (7,2,true)", cx, cy, vis)
	}

	// Wait for Init() Batch + Sequence commands to complete.
	waitEvent("seq:3")

	// Disable IME anchor and verify HideCursor() on next render.
	prevFrames := prog.FrameCount()
	prog.Send(toggleAnchorMsg{on: false})
	waitEvent("anchor:false")
	timeout := time.After(2 * time.Second)
	for prog.FrameCount() <= prevFrames {
		select {
		case <-frameCh:
		case <-timeout:
			t.Fatal("timed out waiting for post-anchor-toggle render")
		}
	}
	if _, _, vis := scr.cursorState(); vis {
		t.Fatal("expected HideCursor when IME anchor is unset")
	}

	// Verify key press delivered and key release (!Pressed()) filtered out.
	scr.EventQ() <- tcell.NewEventKeyEx(tcell.KeyRune, "r", tcell.ModNone, false, tcell.KeyRune, 0)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone)
	waitEvent("key:a")

	// Verify bracketed paste aggregation.
	scr.EventQ() <- tcell.NewEventPaste(true)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "hi", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "ok", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventPaste(false)
	waitEvent("paste:hi\n\tok")

	// Verify mouse, resize (triggering Sync), focus, and custom colorSchemeEvent.
	scr.EventQ() <- tcell.NewEventMouse(4, 3, tcell.Button1, tcell.ModNone)
	waitEvent("mouse:4,3")

	prevFrames = prog.FrameCount()
	scr.setSize(80, 24)
	scr.EventQ() <- tcell.NewEventResize(80, 24)
	waitEvent("resize:80x24")
	resizeDeadline := time.After(2 * time.Second)
	for prog.FrameCount() <= prevFrames {
		select {
		case <-frameCh:
		case <-resizeDeadline:
			t.Fatal("timed out waiting for post-resize render")
		}
	}

	scr.EventQ() <- tcell.NewEventFocus(false)
	waitEvent("focus:false")

	scr.EventQ() <- &fakeColorSchemeEv{scheme: tty.ColorSchemeLight}
	waitEvent("scheme:false")

	// Verify live DEC Mode 2031 report observed via ColorTty triggers ColorSchemeMsg!
	go func() {
		_, _ = ptty.w.Write([]byte("\x1b[?997;1n")) // CSI ? 997 ; 1 n => dark
	}()
	readBuf := make([]byte, 32)
	if _, err := ctty.Read(readBuf); err != nil {
		t.Fatalf("ctty.Read error: %v", err)
	}
	waitEvent("scheme:true")

	// Close screen EventQ -> Program exits cleanly with "screen closed".
	close(scr.events)
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Program.Run error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Program.Run did not exit on screen EventQ close")
	}

	if prog.ExitReason() != "screen closed" {
		t.Fatalf("ExitReason = %q, want %q", prog.ExitReason(), "screen closed")
	}
	_, syncCount := scr.counts()
	if syncCount < 1 {
		t.Fatalf("expected ResizeMsg to trigger screen.Sync(), got syncCalls=%d", syncCount)
	}

	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.keys) != 1 || model.keys[0] != "a" {
		t.Fatalf("keys = %v, want [a] (release must be ignored)", model.keys)
	}
	if len(model.seqOrder) != 3 || model.seqOrder[0] != 1 || model.seqOrder[1] != 2 || model.seqOrder[2] != 3 {
		t.Fatalf("Sequence order = %v, want [1 2 3]", model.seqOrder)
	}
	if !model.batchSeen[1] || !model.batchSeen[2] {
		t.Fatalf("Batch items missing: %v", model.batchSeen)
	}
}

type counterModel struct {
	value   int
	clicks  int
	w, h    int
	lastErr error
}

type incMsg struct{ delta int }

func (m counterModel) Init() Cmd {
	return Sequence(
		func(context.Context) Msg { return incMsg{delta: 1} },
		Batch(
			func(context.Context) Msg { return incMsg{delta: 2} },
			func(context.Context) Msg { return incMsg{delta: 3} },
		),
	)
}

func (m counterModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case incMsg:
		m.value += msg.delta
	case KeyMsg:
		switch msg.Str() {
		case "+":
			m.value++
		case "q":
			return m, Quit("pressed-q")
		}
	case MouseMsg:
		m.clicks++
	case ResizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case ErrMsg:
		m.lastErr = msg.Err
	}
	return m, nil
}

func (m counterModel) View(c *render.Canvas, hm *render.HitMap) {
	inner := c.DrawBox(c.Bounds(), render.BoxOptions{
		Border:  render.BorderRounded,
		Title:   "Counter",
		Focused: true,
	})
	line := fmt.Sprintf("val=%d clicks=%d size=%dx%d", m.value, m.clicks, m.w, m.h)
	c.DrawText(inner.X, inner.Y, inner.W, line, tcell.StyleDefault)
	btnRect := layout.Rect{X: inner.X, Y: inner.Y + 1, W: 8, H: 1}
	c.DrawText(btnRect.X, btnRect.Y, btnRect.W, "[ +Add ]", tcell.StyleDefault)
	hm.Add(render.HitTarget{Rect: btnRect, Kind: render.HitButton, ID: "add-btn", ZIndex: 5})
	c.SetIMEAnchor(inner.X+len(line), inner.Y)
}

func (m counterModel) Subs() SubSet { return nil }

func TestHarnessSynchronousWorkflow(t *testing.T) {
	h := NewTestHarness(counterModel{}, 36, 6)
	if h.PendingCmdCount() != 1 {
		t.Fatalf("expected 1 init cmd queued, got %d", h.PendingCmdCount())
	}

	// Drain Init() nested Sequence+Batch synchronously: 1 + 2 + 3 = 6.
	n := h.DrainCmds(context.Background())
	if n != 3 {
		t.Fatalf("DrainCmds processed %d msgs, want 3", n)
	}

	h.Resize(40, 6)
	h.SendKey(tcell.KeyRune, '+', tcell.ModNone)
	h.SendMouse(3, 2, tcell.Button1, tcell.ModNone)
	h.Draw()

	if !strings.Contains(h.RowText(0), "Counter") {
		t.Fatalf("row 0 missing Counter header: %q", h.RowText(0))
	}
	if !strings.Contains(h.RowText(1), "val=7 clicks=1 size=40x6") {
		t.Fatalf("row 1 = %q, want val=7 clicks=1 size=40x6", h.RowText(1))
	}
	if !strings.Contains(h.ViewText(), "[ +Add ]") {
		t.Fatalf("ViewText missing button:\n%s", h.ViewText())
	}

	hit, ok := h.HitAt(3, 2)
	if !ok || hit.Kind != render.HitButton || hit.ID != "add-btn" {
		t.Fatalf("HitAt(3,2) = (%+v, %v), want add-btn", hit, ok)
	}
	ix, iy, iok := h.IMEAnchor()
	if !iok || iy != 1 || ix <= 1 {
		t.Fatalf("IMEAnchor() = (%d,%d,%v), want y=1 x>1", ix, iy, iok)
	}

	// Verify ErrMsg satisfies error + Unwrap.
	sentinel := errors.New("boom")
	errMsg := ErrMsg{Err: sentinel}
	if !errors.Is(errMsg, sentinel) || errMsg.Error() != "boom" {
		t.Fatalf("ErrMsg error/unwrap mismatch: %v", errMsg)
	}

	// Quit command drained synchronously.
	h.SendKey(tcell.KeyRune, 'q', tcell.ModNone)
	h.DrainCmds(context.Background())
	if reason, quit := h.Quit(); !quit || reason != "pressed-q" {
		t.Fatalf("Quit() = (%q, %v), want (pressed-q, true)", reason, quit)
	}
}

func TestProgramContextCancelAndNilValidation(t *testing.T) {
	if err := Run(context.Background(), nil, counterModel{}, Options{}); err == nil {
		t.Fatal("expected error for nil screen")
	}
	if err := Run(context.Background(), newFakeScreen(10, 5), nil, Options{}); err == nil {
		t.Fatal("expected error for nil model")
	}

	scr := newFakeScreen(20, 5)
	model := newSubTestModel()
	ctx, cancel := context.WithCancel(context.Background())

	runDone := make(chan error, 1)
	go func() { runDone <- Run(ctx, scr, model, Options{FrameInterval: 10 * time.Millisecond}) }()

	// Wait until at least one subscription starts.
	select {
	case <-model.subTickCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sub tick")
	}

	cancel()
	select {
	case err := <-runDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit on ctx cancel")
	}
	if got := model.activeSubs.Load(); got != 0 {
		t.Fatalf("leaked %d subs after ctx cancel", got)
	}
	if got := model.longCmdLive.Load(); got != 0 {
		t.Fatalf("leaked %d cmds after ctx cancel", got)
	}
}

type seqQuitModel struct {
	mu      sync.Mutex
	applied bool
	reason  string
}

type markAppliedMsg struct{}

func (m *seqQuitModel) Init() Cmd {
	return Sequence(
		func(context.Context) Msg { return markAppliedMsg{} },
		Quit("seq-finished"),
	)
}
func (m *seqQuitModel) Update(msg Msg) (Model, Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch msg := msg.(type) {
	case markAppliedMsg:
		m.applied = true
	case QuitMsg:
		m.reason = msg.Reason
	}
	return m, nil
}
func (m *seqQuitModel) View(*render.Canvas, *render.HitMap) {}
func (m *seqQuitModel) Subs() SubSet                        { return nil }

func TestProgramSequenceDeliversWorkBeforeQuit(t *testing.T) {
	scr := newFakeScreen(20, 5)
	model := &seqQuitModel{}
	prog := NewProgram(scr, model, Options{FrameInterval: 10 * time.Millisecond})

	if err := prog.Run(context.Background()); err != nil {
		t.Fatalf("Program.Run error: %v", err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if !model.applied {
		t.Fatal("expected Sequence step 1 (markAppliedMsg) to be applied before QuitMsg")
	}
	if model.reason != "seq-finished" || prog.ExitReason() != "seq-finished" {
		t.Fatalf("quit reason = (%q, %q), want seq-finished", model.reason, prog.ExitReason())
	}
}

func TestSubManagerActiveKeysAndNilSub(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := NewSubManager(ctx, func(context.Context, Msg) {})
	mgr.Sync(SubSet{
		"z":   func(c context.Context, _ func(Msg)) { <-c.Done() },
		"a":   func(c context.Context, _ func(Msg)) { <-c.Done() },
		"nil": nil,
	})
	if mgr.ActiveCount() != 2 {
		t.Fatalf("ActiveCount = %d, want 2", mgr.ActiveCount())
	}
	keys := mgr.ActiveKeys()
	if strings.Join(keys, ",") != "a,z" {
		t.Fatalf("ActiveKeys = %v, want [a z]", keys)
	}
	mgr.StopAll()
	if mgr.ActiveCount() != 0 {
		t.Fatalf("ActiveCount after StopAll = %d, want 0", mgr.ActiveCount())
	}
}

func TestCoalesceMouseMotionPreservesPressAndReleaseOrigins(t *testing.T) {
	prog := NewProgram(nil, nil, Options{})
	press := MouseMsg{EventMouse: tcell.NewEventMouse(40, 10, tcell.ButtonPrimary, tcell.ModNone)}
	drag1 := MouseMsg{EventMouse: tcell.NewEventMouse(43, 10, tcell.ButtonPrimary, tcell.ModNone)}
	drag2 := MouseMsg{EventMouse: tcell.NewEventMouse(48, 10, tcell.ButtonPrimary, tcell.ModNone)}
	prog.highPrioCh <- drag1
	prog.highPrioCh <- drag2

	// Press edge (no prior mouse state) must NOT be coalesced into drag coordinates.
	got := prog.coalesceMouseMotion(press).(MouseMsg)
	gx, gy := got.EventMouse.Position()
	if gx != 40 || gy != 10 {
		t.Fatalf("press origin lost: got (%d,%d), want (40,10)", gx, gy)
	}

	// Simulate press having been delivered; subsequent drags with identical buttons/mods coalesce to latest.
	prog.hasLastMouse = true
	prog.lastMouseButtons = tcell.ButtonPrimary
	prog.lastMouseMods = tcell.ModNone
	next, ok := prog.popHighPrio()
	if !ok {
		t.Fatal("expected queued drag1")
	}
	gotDrag := prog.coalesceMouseMotion(next).(MouseMsg)
	dx, dy := gotDrag.EventMouse.Position()
	if dx != 48 || dy != 10 {
		t.Fatalf("drags did not coalesce to latest: got (%d,%d), want (48,10)", dx, dy)
	}
}

func TestAppendPasteKeyHandlesLegacyCtrlJAndKittyCtrlJ(t *testing.T) {
	var buf strings.Builder
	var prevCR bool
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone), &prevCR)
	// Legacy LF -> KeyCtrlJ
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyCtrlJ, "", tcell.ModNone), &prevCR)
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModNone), &prevCR)
	// Kitty/advanced LF -> KeyRune("j") with ModCtrl
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModCtrl), &prevCR)
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "c", tcell.ModNone), &prevCR)
	// CRLF -> KeyEnter followed by KeyCtrlJ collapses into one '\n'
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), &prevCR)
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyCtrlJ, "", tcell.ModNone), &prevCR)
	appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone), &prevCR)

	if got := buf.String(); got != "a\nb\nc\nd" {
		t.Fatalf("appendPasteKey = %q, want %q", got, "a\nb\nc\nd")
	}
}

func TestSubManagerReSubscribesAfterSelfExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var runs atomic.Int32
	doneFirst := make(chan struct{})
	mgr := NewSubManager(ctx, func(context.Context, Msg) {})
	sub := func(_ context.Context, _ func(Msg)) {
		if runs.Add(1) == 1 {
			close(doneFirst)
		}
	}
	mgr.Sync(SubSet{"term:p1": sub})
	<-doneFirst
	// Wait briefly for cleanup defer to clear m.active["term:p1"].
	deadline := time.Now().Add(time.Second)
	for mgr.ActiveCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if mgr.ActiveCount() != 0 {
		t.Fatalf("expected self-exited sub to clear active slot, got %d", mgr.ActiveCount())
	}
	doneSecond := make(chan struct{})
	mgr.Sync(SubSet{"term:p1": func(_ context.Context, _ func(Msg)) {
		runs.Add(1)
		close(doneSecond)
	}})
	select {
	case <-doneSecond:
	case <-time.After(time.Second):
		t.Fatal("expected SubManager.Sync to restart self-exited subscription key")
	}
	mgr.StopAll()
}
