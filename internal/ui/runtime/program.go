package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/term/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultTargetFPS      = 60
	defaultInputQueueSize = 128
	defaultMsgQueueSize   = 256
	maxLowPrioBurst       = 32
	maxPasteBytes         = 4 * 1024 * 1024
)

// Options configures Program scheduling and terminal integration.
type Options struct {
	// TargetFPS sets the maximum render frame rate for dirty-frame coalescing.
	// Defaults to 60 (~16.67ms) when <= 0 and FrameInterval is unset.
	TargetFPS int
	// FrameInterval overrides TargetFPS when > 0.
	FrameInterval time.Duration
	// InputQueueSize configures the high-priority input channel buffer. Defaults to 128.
	InputQueueSize int
	// MsgQueueSize configures the normal-priority async message channel buffer. Defaults to 256.
	MsgQueueSize int
	// ColorTty optionally observes OSC 10/11 and DEC Mode 2031 live dark/light changes.
	// If nil and screen.Tty() exposes a *tty.ColorTty, it is discovered automatically.
	ColorTty *tty.ColorTty
	// OnRender is an optional callback invoked on the UI goroutine after each rendered frame.
	OnRender func(frameCount uint64)
}

// Program runs a single-goroutine MVU event loop with prioritized input dispatch,
// 60fps dirty-frame coalescing, managed keyed subscriptions, and IME cursor anchoring.
type Program struct {
	screen        tcell.Screen
	model         Model
	opts          Options
	frameInterval time.Duration

	highPrioCh       chan Msg
	lowPrioCh        chan Msg
	pendingHigh      Msg
	doneCh           chan struct{}
	doneOnce         sync.Once
	lastMouseButtons tcell.ButtonMask
	lastMouseMods    tcell.ModMask
	hasLastMouse     bool

	hitMap       *render.HitMap
	backBuf      *render.BufferSurface
	frontBuf     *render.BufferSurface
	frontValid   bool
	prevCursor   screenCursorState
	subMgr       *SubManager
	cmdWG        sync.WaitGroup
	colorTty     *tty.ColorTty
	dirty        bool
	needSync     bool
	lastRender   time.Time
	frameTimer   *time.Timer
	frameTimerCh <-chan time.Time
	frameCount   atomic.Uint64

	reasonMu   sync.Mutex
	exitReason string
	panicErr   error
}

// NewProgram creates a Program ready to run model on screen.
func NewProgram(screen tcell.Screen, model Model, opts Options) *Program {
	interval := opts.FrameInterval
	if interval <= 0 {
		fps := opts.TargetFPS
		if fps <= 0 {
			fps = defaultTargetFPS
		}
		interval = time.Second / time.Duration(fps)
	}
	inCap := opts.InputQueueSize
	if inCap <= 0 {
		inCap = defaultInputQueueSize
	}
	msgCap := opts.MsgQueueSize
	if msgCap <= 0 {
		msgCap = defaultMsgQueueSize
	}
	return &Program{
		screen:        screen,
		model:         model,
		opts:          opts,
		frameInterval: interval,
		highPrioCh:    make(chan Msg, inCap),
		lowPrioCh:     make(chan Msg, msgCap),
		doneCh:        make(chan struct{}),
		hitMap:        render.NewHitMap(),
	}
}

// Run constructs a Program and runs it until QuitMsg, screen closure, or ctx cancellation.
func Run(ctx context.Context, screen tcell.Screen, model Model, opts Options) error {
	return NewProgram(screen, model, opts).Run(ctx)
}

// Send injects msg into the running Program from any goroutine.
// Input, resize, focus, color-scheme, and quit messages use the high-priority queue.
func (p *Program) Send(msg Msg) {
	if p == nil || msg == nil {
		return
	}
	select {
	case <-p.doneCh:
		return
	default:
	}
	if isHighPriorityMsg(msg) {
		select {
		case p.highPrioCh <- msg:
		case <-p.doneCh:
		}
		return
	}
	select {
	case p.lowPrioCh <- msg:
	case <-p.doneCh:
	}
}

// Quit requests graceful shutdown with the given reason.
func (p *Program) Quit(reason string) {
	p.Send(QuitMsg{Reason: reason})
}

// ExitReason returns the recorded termination reason after Run finishes.
func (p *Program) ExitReason() string {
	if p == nil {
		return ""
	}
	p.reasonMu.Lock()
	defer p.reasonMu.Unlock()
	return p.exitReason
}

// FrameCount returns the total number of frames rendered so far.
func (p *Program) FrameCount() uint64 {
	if p == nil {
		return 0
	}
	return p.frameCount.Load()
}

func (p *Program) setExitReason(reason string) {
	p.reasonMu.Lock()
	p.exitReason = reason
	p.reasonMu.Unlock()
}

func (p *Program) setExitReasonIfEmpty(reason string) {
	p.reasonMu.Lock()
	if p.exitReason == "" {
		p.exitReason = reason
	}
	p.reasonMu.Unlock()
}

func (p *Program) recordPanic(r any, runCancel context.CancelFunc) {
	p.reasonMu.Lock()
	if p.panicErr == nil {
		p.panicErr = fmt.Errorf("runtime panic: %v", r)
	}
	if p.exitReason == "" {
		p.exitReason = "panic"
	}
	p.reasonMu.Unlock()
	if runCancel != nil {
		runCancel()
	}
}

func (p *Program) getPanicErr() error {
	p.reasonMu.Lock()
	defer p.reasonMu.Unlock()
	return p.panicErr
}

func isHighPriorityMsg(msg Msg) bool {
	switch msg.(type) {
	case KeyMsg, MouseMsg, PasteMsg, PasteOverflowMsg, ResizeMsg, FocusMsg, ColorSchemeMsg, QuitMsg:
		return true
	default:
		return false
	}
}

// Run executes the single-goroutine MVU event loop until termination and waits for
// all subscription, command, and event-reader goroutines to exit cleanly.
func (p *Program) Run(ctx context.Context) error {
	if p == nil {
		return errors.New("runtime: nil program")
	}
	if p.screen == nil {
		return errors.New("runtime: nil screen")
	}
	if p.model == nil {
		return errors.New("runtime: nil model")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runCtx, runCancel := context.WithCancel(ctx)

	// Wire ColorTty live dark/light notifications if present.
	p.attachColorTty(runCtx)

	// Start managed subscription supervisor.
	p.subMgr = NewSubManager(runCtx, func(subCtx context.Context, msg Msg) {
		p.deliverSubMsg(runCtx, subCtx, msg)
	})
	p.subMgr.SetPanicHandler(func(r any) {
		p.recordPanic(r, runCancel)
	})

	// Start screen event translator goroutine.
	evQ := p.screen.EventQ()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer func() {
			if r := recover(); r != nil {
				p.recordPanic(r, runCancel)
			}
		}()
		p.readScreenEvents(runCtx, evQ)
	}()

	defer func() {
		runCancel()
		p.doneOnce.Do(func() { close(p.doneCh) })
		p.stopFrameTimer()
		p.detachColorTty()
		p.subMgr.StopAll()
		p.cmdWG.Wait()
		<-readerDone
	}()

	// Initialize model, sync initial subscriptions, and paint frame 1 immediately.
	if initCmd := p.model.Init(); initCmd != nil {
		p.dispatchCmd(runCtx, runCancel, initCmd)
	}
	p.subMgr.Sync(p.model.Subs())
	p.renderFrame()

	err := p.eventLoop(runCtx, runCancel, ctx)
	if pErr := p.getPanicErr(); pErr != nil {
		return pErr
	}
	return err
}

func (p *Program) eventLoop(runCtx context.Context, runCancel context.CancelFunc, parentCtx context.Context) error {
	for {
		if runCtx.Err() != nil {
			if pErr := p.getPanicErr(); pErr != nil {
				return pErr
			}
			p.setExitReasonIfEmpty("context canceled")
			return parentCtx.Err()
		}

		// Priority 1: Always process high-priority input/resize/quit ahead of stream traffic.
		if msg, ok := p.popHighPrio(); ok {
			msg = p.coalesceMouseMotion(msg)
			if p.handleMsg(runCtx, runCancel, msg) {
				return nil
			}
			// Keep frame cadence responsive and prevent low-priority stream/RPC starvation
			// even during continuous high-rate mouse motion or divider drags.
			select {
			case <-p.frameTimerCh:
				p.clearFrameTimer()
				p.renderFrame()
				if p.drainLowPrioOnce(runCtx, runCancel) {
					return nil
				}
			default:
			}
			continue
		}

		// Priority 2: Flush a coalesced dirty frame once its deadline has arrived.
		select {
		case <-p.frameTimerCh:
			p.clearFrameTimer()
			p.renderFrame()
			continue
		default:
		}

		// Priority 3: Wait for next event, timer tick, or cancellation.
		select {
		case <-runCtx.Done():
			if pErr := p.getPanicErr(); pErr != nil {
				return pErr
			}
			p.setExitReasonIfEmpty("context canceled")
			return parentCtx.Err()
		case msg := <-p.highPrioCh:
			msg = p.coalesceMouseMotion(msg)
			if p.handleMsg(runCtx, runCancel, msg) {
				return nil
			}
		case <-p.frameTimerCh:
			p.clearFrameTimer()
			p.renderFrame()
		case msg := <-p.lowPrioCh:
			if p.handleMsg(runCtx, runCancel, msg) {
				return nil
			}
			if p.drainLowPrioBurst(runCtx, runCancel) {
				return nil
			}
		}
	}
}

func (p *Program) popHighPrio() (Msg, bool) {
	if p.pendingHigh != nil {
		msg := p.pendingHigh
		p.pendingHigh = nil
		return msg, true
	}
	select {
	case msg := <-p.highPrioCh:
		return msg, true
	default:
		return nil, false
	}
}

func isCoalescableMouseMove(msg Msg) (tcell.ButtonMask, tcell.ModMask, bool) {
	mm, ok := msg.(MouseMsg)
	if !ok || mm.EventMouse == nil {
		return 0, 0, false
	}
	btns := mm.EventMouse.Buttons()
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		return 0, 0, false
	}
	return btns, mm.EventMouse.Modifiers(), true
}

// coalesceMouseMotion collapses consecutive buffered pure mouse-motion events
// that share the exact same button mask and modifier state as the previously
// delivered MouseMsg, preserving every press, release, modifier change, wheel,
// and non-mouse event in order.
func (p *Program) coalesceMouseMotion(msg Msg) Msg {
	btns, mods, ok := isCoalescableMouseMove(msg)
	if !ok {
		return msg
	}
	// Never coalesce a button-state or modifier transition (press/release edge);
	// its exact origin coordinates must be delivered intact.
	if !p.hasLastMouse || btns != p.lastMouseButtons || mods != p.lastMouseMods {
		return msg
	}
	for {
		select {
		case next := <-p.highPrioCh:
			if nextBtns, nextMods, ok := isCoalescableMouseMove(next); ok && nextBtns == btns && nextMods == mods {
				msg = next
				continue
			}
			p.pendingHigh = next
			return msg
		default:
			return msg
		}
	}
}

func (p *Program) drainLowPrioOnce(runCtx context.Context, runCancel context.CancelFunc) (quit bool) {
	for range 4 {
		select {
		case lp := <-p.lowPrioCh:
			if p.handleMsg(runCtx, runCancel, lp) {
				return true
			}
		default:
			return false
		}
	}
	return false
}

// drainLowPrioBurst coalesces additional immediately buffered low-priority messages
// while yielding immediately to any high-priority message, frame deadline, or cancellation.
func (p *Program) drainLowPrioBurst(runCtx context.Context, runCancel context.CancelFunc) (quit bool) {
	for range maxLowPrioBurst - 1 {
		select {
		case <-runCtx.Done():
			return false
		case hp := <-p.highPrioCh:
			hp = p.coalesceMouseMotion(hp)
			return p.handleMsg(runCtx, runCancel, hp)
		case <-p.frameTimerCh:
			p.clearFrameTimer()
			p.renderFrame()
			return false
		default:
		}
		select {
		case lp := <-p.lowPrioCh:
			if p.handleMsg(runCtx, runCancel, lp) {
				return true
			}
		default:
			return false
		}
	}
	return false
}

func (p *Program) handleMsg(runCtx context.Context, runCancel context.CancelFunc, msg Msg) (quit bool) {
	if msg == nil {
		return false
	}
	switch m := msg.(type) {
	case MouseCaptureMsg:
		if p.screen != nil {
			if m.Enabled {
				p.screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
			} else {
				p.screen.DisableMouse()
			}
		}
		return false
	case QuitMsg:
		next, _ := p.model.Update(m)
		if next != nil {
			p.model = next
		}
		p.setExitReason(m.Reason)
		return true
	case MouseMsg:
		if m.EventMouse != nil {
			btns := m.EventMouse.Buttons()
			if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) == 0 {
				p.lastMouseButtons = btns
				p.lastMouseMods = m.EventMouse.Modifiers()
				p.hasLastMouse = true
			}
		}
	case FocusMsg:
		if m.Focused && p.colorTty != nil {
			p.colorTty.RequestColors()
		}
	case ResizeMsg:
		if m.Width <= 0 || m.Height <= 0 {
			m.Width, m.Height = p.screen.Size()
			msg = m
		}
		p.needSync = true
	}

	next, cmd := p.model.Update(msg)
	if next != nil {
		p.model = next
	}
	p.subMgr.Sync(p.model.Subs())
	if cmd != nil {
		p.dispatchCmd(runCtx, runCancel, cmd)
	}
	p.dirty = true
	p.armFrameTimer()
	return false
}

func (p *Program) armFrameTimer() {
	if !p.dirty || p.frameTimer != nil {
		return
	}
	wait := p.frameInterval - time.Since(p.lastRender)
	if wait < 0 {
		wait = 0
	}
	p.frameTimer = time.NewTimer(wait)
	p.frameTimerCh = p.frameTimer.C
}

func (p *Program) clearFrameTimer() {
	p.frameTimer = nil
	p.frameTimerCh = nil
}

func (p *Program) stopFrameTimer() {
	if p.frameTimer == nil {
		return
	}
	if !p.frameTimer.Stop() {
		select {
		case <-p.frameTimer.C:
		default:
		}
	}
	p.frameTimer = nil
	p.frameTimerCh = nil
}

func (p *Program) renderFrame() {
	w, h := p.screen.Size()
	p.hitMap.Clear()

	if p.backBuf == nil {
		p.backBuf = render.NewBufferSurface(w, h)
	} else {
		p.backBuf.ResetSize(w, h, tcell.StyleDefault)
	}

	canvas := render.NewCanvas(p.backBuf)
	p.model.View(canvas, p.hitMap)

	fw, fh := 0, 0
	if p.frontBuf != nil {
		fw, fh = p.frontBuf.Size()
	}
	fullRedraw := !p.frontValid || p.needSync || p.frontBuf == nil || fw != w || fh != h

	changedCells := flushDoubleBuffer(p.screen, p.frontBuf, p.backBuf, fullRedraw)
	p.frontBuf, p.backBuf = p.backBuf, p.frontBuf
	p.frontValid = true

	curCursor, anchorX, anchorY, hiddenAnchor := computeCursorState(canvas)
	cursorChanged := fullRedraw || !p.prevCursor.valid || p.prevCursor != curCursor

	if cursorChanged {
		p.screen.SetCursorStyle(curCursor.style)
		if curCursor.visible {
			p.screen.ShowCursor(anchorX, anchorY)
		} else {
			p.screen.HideCursor()
		}
		p.prevCursor = curCursor
	}

	if fullRedraw || changedCells > 0 || cursorChanged {
		func() {
			if p.colorTty != nil {
				p.colorTty.BeginSyncFrame()
				// When cursor is visible, ShowCursor already emits the cursor position;
				// when hidden with a logical IME anchor (e.g. Claude Code / Gemini CLI / Pi),
				// pass hasAnchor=true so EndSyncFrame rewrites tcell's bottom-right park
				// to (anchorX, anchorY) while keeping the hardware cursor hidden.
				// Deferred so a panic in Sync()/Show() never leaves colorTty capturing terminal reset sequences.
				defer p.colorTty.EndSyncFrame(w, h, anchorX, anchorY, hiddenAnchor)
			}
			if p.needSync {
				p.screen.Sync()
				p.needSync = false
			} else {
				p.screen.Show()
			}
		}()
		if p.colorTty == nil && hiddenAnchor && anchorX >= 0 && anchorY >= 0 && anchorX < w && anchorY < h {
			if rawTty, ok := p.screen.Tty(); ok && rawTty != nil {
				_, _ = fmt.Fprintf(rawTty, "\x1b[%d;%dH", anchorY+1, anchorX+1)
			}
		}
	}

	p.dirty = false
	p.lastRender = time.Now()
	count := p.frameCount.Add(1)
	if p.opts.OnRender != nil {
		p.opts.OnRender(count)
	}
}

func (p *Program) dispatchCmd(runCtx context.Context, runCancel context.CancelFunc, cmd Cmd) {
	if cmd == nil || runCtx.Err() != nil {
		return
	}
	p.cmdWG.Add(1)
	go func() {
		defer p.cmdWG.Done()
		defer func() {
			if r := recover(); r != nil {
				p.recordPanic(r, runCancel)
			}
		}()
		p.execCmd(runCtx, runCancel, cmd, false)
	}()
}

func (p *Program) execCmd(runCtx context.Context, runCancel context.CancelFunc, cmd Cmd, inSequence bool) {
	if cmd == nil || runCtx.Err() != nil {
		return
	}
	msg := cmd(runCtx)
	if msg == nil || runCtx.Err() != nil {
		return
	}
	switch m := msg.(type) {
	case BatchMsg:
		if inSequence {
			var wg sync.WaitGroup
			for _, sub := range m {
				if sub == nil {
					continue
				}
				subCmd := sub
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer func() {
						if r := recover(); r != nil {
							p.recordPanic(r, runCancel)
						}
					}()
					p.execCmd(runCtx, runCancel, subCmd, true)
				}()
			}
			wg.Wait()
			return
		}
		for _, sub := range m {
			if sub != nil {
				p.dispatchCmd(runCtx, runCancel, sub)
			}
		}
	case SequenceMsg:
		for _, sub := range m {
			if runCtx.Err() != nil {
				return
			}
			p.execCmd(runCtx, runCancel, sub, true)
		}
	default:
		p.deliverCmdMsg(runCtx, msg, inSequence)
	}
}

func (p *Program) deliverCmdMsg(runCtx context.Context, msg Msg, preserveOrder bool) {
	if !preserveOrder && isHighPriorityMsg(msg) {
		select {
		case p.highPrioCh <- msg:
		case <-runCtx.Done():
		}
		return
	}
	select {
	case p.lowPrioCh <- msg:
	case <-runCtx.Done():
	}
}

func (p *Program) deliverSubMsg(runCtx, subCtx context.Context, msg Msg) {
	if _, isQuit := msg.(QuitMsg); isQuit {
		select {
		case p.highPrioCh <- msg:
		case <-subCtx.Done():
		case <-runCtx.Done():
		}
		return
	}
	select {
	case p.lowPrioCh <- msg:
	case <-subCtx.Done():
	case <-runCtx.Done():
	}
}
