package runtime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/tui/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultTargetFPS      = 60
	defaultInputQueueSize = 128
	defaultMsgQueueSize   = 256
	maxLowPrioBurst       = 32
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

	highPrioCh  chan Msg
	lowPrioCh   chan Msg
	pendingHigh Msg
	doneCh      chan struct{}
	doneOnce   sync.Once

	hitMap       *render.HitMap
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

func isHighPriorityMsg(msg Msg) bool {
	switch msg.(type) {
	case KeyMsg, MouseMsg, PasteMsg, ResizeMsg, FocusMsg, ColorSchemeMsg, QuitMsg:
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

	// Start screen event translator goroutine.
	evQ := p.screen.EventQ()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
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
		p.dispatchCmd(runCtx, initCmd)
	}
	p.subMgr.Sync(p.model.Subs())
	p.renderFrame()

	return p.eventLoop(runCtx, ctx)
}

func (p *Program) eventLoop(runCtx, parentCtx context.Context) error {
	for {
		if runCtx.Err() != nil {
			p.setExitReasonIfEmpty("context canceled")
			return parentCtx.Err()
		}

		// Priority 1: Always process high-priority input/resize/quit ahead of stream traffic.
		if msg, ok := p.popHighPrio(); ok {
			msg = p.coalesceMouseMotion(msg)
			if p.handleMsg(runCtx, msg) {
				return nil
			}
			// Keep frame cadence responsive and prevent low-priority stream/RPC starvation
			// even during continuous high-rate mouse motion or divider drags.
			select {
			case <-p.frameTimerCh:
				p.clearFrameTimer()
				p.renderFrame()
				if p.drainLowPrioOnce(runCtx) {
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
			p.setExitReasonIfEmpty("context canceled")
			return parentCtx.Err()
		case msg := <-p.highPrioCh:
			msg = p.coalesceMouseMotion(msg)
			if p.handleMsg(runCtx, msg) {
				return nil
			}
		case <-p.frameTimerCh:
			p.clearFrameTimer()
			p.renderFrame()
		case msg := <-p.lowPrioCh:
			if p.handleMsg(runCtx, msg) {
				return nil
			}
			if p.drainLowPrioBurst(runCtx) {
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

func isCoalescableMouseMove(msg Msg) (tcell.ButtonMask, bool) {
	mm, ok := msg.(MouseMsg)
	if !ok || mm.EventMouse == nil {
		return 0, false
	}
	btns := mm.EventMouse.Buttons()
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		return 0, false
	}
	return btns, true
}

// coalesceMouseMotion collapses consecutive buffered mouse-motion events that
// share the exact same button mask into the latest pointer position, preserving
// every press, release, wheel, and non-mouse event in order.
func (p *Program) coalesceMouseMotion(msg Msg) Msg {
	btns, ok := isCoalescableMouseMove(msg)
	if !ok {
		return msg
	}
	for {
		select {
		case next := <-p.highPrioCh:
			if nextBtns, ok := isCoalescableMouseMove(next); ok && nextBtns == btns {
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

func (p *Program) drainLowPrioOnce(runCtx context.Context) (quit bool) {
	for range 4 {
		select {
		case lp := <-p.lowPrioCh:
			if p.handleMsg(runCtx, lp) {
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
func (p *Program) drainLowPrioBurst(runCtx context.Context) (quit bool) {
	for range maxLowPrioBurst - 1 {
		select {
		case <-runCtx.Done():
			return false
		case hp := <-p.highPrioCh:
			return p.handleMsg(runCtx, hp)
		case <-p.frameTimerCh:
			p.clearFrameTimer()
			p.renderFrame()
			return false
		default:
		}
		select {
		case lp := <-p.lowPrioCh:
			if p.handleMsg(runCtx, lp) {
				return true
			}
		default:
			return false
		}
	}
	return false
}

func (p *Program) handleMsg(runCtx context.Context, msg Msg) (quit bool) {
	if msg == nil {
		return false
	}
	switch m := msg.(type) {
	case QuitMsg:
		next, _ := p.model.Update(m)
		if next != nil {
			p.model = next
		}
		p.setExitReason(m.Reason)
		return true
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
		p.dispatchCmd(runCtx, cmd)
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
	p.screen.Clear()
	p.hitMap.Clear()

	canvas := render.NewCanvas(render.NewScreenSurface(p.screen))
	p.model.View(canvas, p.hitMap)

	anchorX, anchorY, hasAnchor := canvas.IMEAnchor()
	if hasAnchor {
		p.screen.ShowCursor(anchorX, anchorY)
	} else {
		p.screen.HideCursor()
	}

	if p.colorTty != nil {
		p.colorTty.BeginSyncFrame()
	}
	if p.needSync {
		p.screen.Sync()
		p.needSync = false
	} else {
		p.screen.Show()
	}
	if p.colorTty != nil {
		// ShowCursor already emits the visible cursor position; pass hasAnchor=false
		// so EndSyncFrame flushes atomically without rewriting visible cursor sequences.
		p.colorTty.EndSyncFrame(w, h, anchorX, anchorY, false)
	}

	p.dirty = false
	p.lastRender = time.Now()
	count := p.frameCount.Add(1)
	if p.opts.OnRender != nil {
		p.opts.OnRender(count)
	}
}

func (p *Program) dispatchCmd(runCtx context.Context, cmd Cmd) {
	if cmd == nil || runCtx.Err() != nil {
		return
	}
	p.cmdWG.Add(1)
	go func() {
		defer p.cmdWG.Done()
		p.execCmd(runCtx, cmd, false)
	}()
}

func (p *Program) execCmd(runCtx context.Context, cmd Cmd, inSequence bool) {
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
					p.execCmd(runCtx, subCmd, true)
				}()
			}
			wg.Wait()
			return
		}
		for _, sub := range m {
			if sub != nil {
				p.dispatchCmd(runCtx, sub)
			}
		}
	case SequenceMsg:
		for _, sub := range m {
			if runCtx.Err() != nil {
				return
			}
			p.execCmd(runCtx, sub, true)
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

type colorSchemeEvent interface {
	ColorScheme() tty.ColorScheme
}

type darkModeEvent interface {
	Dark() bool
}

func (p *Program) readScreenEvents(runCtx context.Context, evQ chan tcell.Event) {
	if evQ == nil {
		return
	}
	var (
		pasting  bool
		pasteBuf strings.Builder
	)

	sendHigh := func(msg Msg) bool {
		select {
		case p.highPrioCh <- msg:
			return true
		case <-runCtx.Done():
			return false
		}
	}

	for {
		select {
		case <-runCtx.Done():
			return
		case ev, ok := <-evQ:
			if !ok {
				sendHigh(QuitMsg{Reason: "screen closed"})
				return
			}
			switch e := ev.(type) {
			case *tcell.EventPaste:
				if e.Start() {
					pasting = true
					pasteBuf.Reset()
				} else if e.End() && pasting {
					text := pasteBuf.String()
					pasteBuf.Reset()
					pasting = false
					if !sendHigh(PasteMsg{Text: text}) {
						return
					}
				}
			case *tcell.EventKey:
				if !e.Pressed() {
					continue
				}
				if pasting {
					appendPasteKey(&pasteBuf, e)
					continue
				}
				if !sendHigh(KeyMsg{EventKey: e}) {
					return
				}
			case *tcell.EventMouse:
				if !sendHigh(MouseMsg{EventMouse: e}) {
					return
				}
			case *tcell.EventResize:
				w, h := e.Size()
				if !sendHigh(ResizeMsg{Width: w, Height: h}) {
					return
				}
			case *tcell.EventFocus:
				if !sendHigh(FocusMsg{Focused: e.Focused}) {
					return
				}
			case *tcell.EventInterrupt:
				if !p.handleInterruptEvent(e, sendHigh) {
					return
				}
			case colorSchemeEvent:
				switch e.ColorScheme() {
				case tty.ColorSchemeDark:
					if !sendHigh(ColorSchemeMsg{Dark: true}) {
						return
					}
				case tty.ColorSchemeLight:
					if !sendHigh(ColorSchemeMsg{Dark: false}) {
						return
					}
				}
			case darkModeEvent:
				if !sendHigh(ColorSchemeMsg{Dark: e.Dark()}) {
					return
				}
			}
		}
	}
}

func (p *Program) handleInterruptEvent(e *tcell.EventInterrupt, sendHigh func(Msg) bool) bool {
	if e == nil {
		return true
	}
	switch d := e.Data().(type) {
	case ColorSchemeMsg:
		return sendHigh(d)
	case tty.ColorScheme:
		switch d {
		case tty.ColorSchemeDark:
			return sendHigh(ColorSchemeMsg{Dark: true})
		case tty.ColorSchemeLight:
			return sendHigh(ColorSchemeMsg{Dark: false})
		}
	case Msg:
		if d != nil {
			return sendHigh(d)
		}
	}
	return true
}

func appendPasteKey(buf *strings.Builder, ev *tcell.EventKey) {
	switch ev.Key() {
	case tcell.KeyRune:
		buf.WriteString(ev.Str())
	case tcell.KeyEnter:
		buf.WriteByte('\n')
	case tcell.KeyTab:
		buf.WriteByte('\t')
	}
}

func (p *Program) attachColorTty(runCtx context.Context) {
	ct := p.opts.ColorTty
	if ct == nil && p.screen != nil {
		if rawTty, ok := p.screen.Tty(); ok {
			if found, ok := rawTty.(*tty.ColorTty); ok {
				ct = found
			}
		}
	}
	if ct == nil {
		return
	}
	p.colorTty = ct
	var (
		mu       sync.Mutex
		hasLast  bool
		lastDark bool
	)
	ct.SetOnChange(func() {
		isLight, known := tty.DetectedLightMode(ct.ColorScheme(), ct.DefaultColors(), tty.ColorsFromEnv())
		if !known {
			return
		}
		dark := !isLight
		mu.Lock()
		changed := !hasLast || lastDark != dark
		hasLast = true
		lastDark = dark
		mu.Unlock()
		if !changed {
			return
		}
		select {
		case p.highPrioCh <- ColorSchemeMsg{Dark: dark}:
		case <-runCtx.Done():
		}
	})
}

func (p *Program) detachColorTty() {
	if p.colorTty != nil {
		p.colorTty.SetOnChange(nil)
		p.colorTty = nil
	}
}
