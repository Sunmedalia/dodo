package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/term/tty"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

type overflowAuditModel struct {
	mu        sync.Mutex
	pastes    []string
	overflows []PasteOverflowMsg
	eventCh   chan string
}

func newOverflowAuditModel() *overflowAuditModel {
	return &overflowAuditModel{eventCh: make(chan string, 16)}
}

func (m *overflowAuditModel) Init() Cmd    { return nil }
func (m *overflowAuditModel) Subs() SubSet { return nil }
func (m *overflowAuditModel) View(_ *render.Canvas, _ *render.HitMap) {
}

func (m *overflowAuditModel) Update(msg Msg) (Model, Cmd) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev := msg.(type) {
	case PasteMsg:
		m.pastes = append(m.pastes, ev.Text)
		m.eventCh <- "paste"
	case PasteOverflowMsg:
		m.overflows = append(m.overflows, ev)
		if ev.InputDropped {
			m.eventCh <- "input_overflow"
		} else {
			m.eventCh <- "paste_overflow"
		}
	}
	return m, nil
}

func TestRuntimeEventInputOverflowAndTruncatedPasteAbort(t *testing.T) {
	t.Parallel()

	scr := newFakeScreen(40, 10)
	model := newOverflowAuditModel()
	prog := NewProgram(scr, model, Options{FrameInterval: 5 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- prog.Run(ctx) }()

	// 1. Input overflow outside paste emits InputDropped=true.
	scr.events <- &tty.EventInputOverflow{}
	select {
	case got := <-model.eventCh:
		if got != "input_overflow" {
			t.Fatalf("expected input_overflow, got %q", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for input_overflow")
	}

	// 2. Overflow during bracketed paste aborts truncated text and emits PasteOverflowMsg without PasteMsg.
	scr.events <- tcell.NewEventPaste(true)
	scr.events <- tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone)
	scr.events <- tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone)
	scr.events <- &tty.EventInputOverflow{}
	scr.events <- tcell.NewEventPaste(false)

	select {
	case got := <-model.eventCh:
		if got != "paste_overflow" {
			t.Fatalf("expected paste_overflow, got %q", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for paste_overflow")
	}

	// 3. Normal paste still succeeds afterwards.
	scr.events <- tcell.NewEventPaste(true)
	scr.events <- tcell.NewEventKey(tcell.KeyRune, "o", tcell.ModNone)
	scr.events <- tcell.NewEventKey(tcell.KeyRune, "k", tcell.ModNone)
	scr.events <- tcell.NewEventPaste(false)

	select {
	case got := <-model.eventCh:
		if got != "paste" {
			t.Fatalf("expected paste, got %q", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for normal paste")
	}

	prog.Quit("done")
	if err := <-runDone; err != nil {
		t.Fatalf("Program.Run error: %v", err)
	}

	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.pastes) != 1 || model.pastes[0] != "ok" {
		t.Fatalf("truncated paste should have been aborted; got pastes=%v", model.pastes)
	}
	if len(model.overflows) != 2 || !model.overflows[0].InputDropped || model.overflows[1].InputDropped || model.overflows[1].Bytes != 2 {
		t.Fatalf("unexpected overflow records: %+v", model.overflows)
	}

	// 4. appendPasteKey reports overflow at maxPasteBytes without exceeding cap.
	var buf strings.Builder
	buf.Grow(maxPasteBytes)
	buf.WriteString(strings.Repeat("x", maxPasteBytes-1))
	prevCR := false
	if appendPasteKey(&buf, tcell.NewEventKey(tcell.KeyRune, "ab", tcell.ModNone), &prevCR) != true {
		t.Fatal("expected appendPasteKey to signal overflow when exceeding maxPasteBytes")
	}
}
