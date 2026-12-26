package runtime

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

type recPipeTty struct {
	*pipeTty
	mu  sync.Mutex
	buf bytes.Buffer
}

func (r *recPipeTty) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(b)
}

func (r *recPipeTty) output() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

type imeBlinkModel struct {
	mu     sync.Mutex
	hidden bool
	blink  bool
	shape  uint8
	ax, ay int
}

func (m *imeBlinkModel) Init() Cmd { return nil }
func (m *imeBlinkModel) Update(msg Msg) (Model, Cmd) {
	switch msg.(type) {
	case KeyMsg:
		m.mu.Lock()
		m.hidden = !m.hidden
		m.blink = !m.blink
		m.mu.Unlock()
	}
	return m, nil
}
func (m *imeBlinkModel) View(c *render.Canvas, _ *render.HitMap) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.DrawText(0, 0, c.Width(), "ime-test", tcell.StyleDefault)
	if m.hidden {
		c.SetHiddenIMEAnchor(m.ax, m.ay)
		c.SetCursorShape(m.shape)
		c.SetCursorBlink(m.blink)
		return
	}
	c.SetCursorBlink(m.blink)
	c.SetCursorShape(m.shape)
	c.SetIMEAnchor(m.ax, m.ay)
}
func (m *imeBlinkModel) Subs() SubSet { return nil }

func TestWave1DRuntimeBlinkCursorStyleAndHiddenIMETtyFallback(t *testing.T) {
	scr := newFakeScreen(40, 10)
	tty := &recPipeTty{pipeTty: newPipeTty()}
	defer tty.Close()
	scr.ttyObj = tty

	model := &imeBlinkModel{
		hidden: true,
		blink:  true,
		shape:  2, // Bar shape
		ax:     7,
		ay:     3,
	}

	frameCh := make(chan uint64, 16)
	prog := NewProgram(scr, model, Options{
		FrameInterval: 10 * time.Millisecond,
		OnRender: func(frame uint64) {
			select {
			case frameCh <- frame:
			default:
			}
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- prog.Run(ctx) }()

	// Wait for frame 1 (hidden=true, ColorTty=nil -> tty receives \x1b[4;8H).
	select {
	case <-frameCh:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timeout waiting for initial render")
	}

	gotTTY := tty.output()
	if !strings.Contains(gotTTY, "\x1b[4;8H") {
		cancel()
		t.Fatalf("expected non-ColorTty hidden IME fallback CUP \\x1b[4;8H on tty, got %q", gotTTY)
	}
	if _, _, vis := scr.cursorState(); vis {
		cancel()
		t.Fatal("expected screen hardware cursor hidden when IME anchor is hidden")
	}

	// Toggle via KeyMsg to visible=true, blink=false, shape=2 -> steady bar.
	prog.Send(KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone)})
	select {
	case <-frameCh:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timeout waiting for second render")
	}

	x, y, vis := scr.cursorState()
	scr.mu.Lock()
	cs := scr.cursorStyle
	scr.mu.Unlock()
	if !vis || x != 7 || y != 3 {
		cancel()
		t.Fatalf("expected visible cursor at (7,3), got (%d,%d,%v)", x, y, vis)
	}
	if cs != tcell.CursorStyleSteadyBar {
		cancel()
		t.Fatalf("expected steady bar cursor style when blink=false, got %v", cs)
	}

	// Switch to visible=true, blink=true, shape=2 -> blinking bar.
	model.mu.Lock()
	model.hidden = true
	model.blink = false
	model.mu.Unlock()
	prog.Send(KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone)})
	select {
	case <-frameCh:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timeout waiting for third render")
	}
	scr.mu.Lock()
	cs2 := scr.cursorStyle
	scr.mu.Unlock()
	if cs2 != tcell.CursorStyleBlinkingBar {
		cancel()
		t.Fatalf("expected blinking bar cursor style when blink=true, got %v", cs2)
	}

	cancel()
	select {
	case err := <-done:
		if err != context.Canceled && err != nil {
			t.Fatalf("Program.Run error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Program.Run did not exit")
	}
}
