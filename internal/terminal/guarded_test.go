package terminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func (b *syncBuffer) String() string {
	return string(b.Bytes())
}

func TestGuardedInputChecksBeforePasteAndSubmit(t *testing.T) {
	var buf syncBuffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))
	if err := s.SubmitGuardedContext(context.Background(), "prompt", func() bool { return false }); err == nil || len(buf.Bytes()) != 0 {
		t.Fatalf("unexpected paste: %q, %v", buf.String(), err)
	}
	calls := 0
	err := s.SubmitGuardedContext(context.Background(), "prompt", func() bool { calls++; return calls == 1 })
	if err == nil || calls != 2 || !bytes.Contains(buf.Bytes(), []byte("prompt")) || bytes.Contains(buf.Bytes(), []byte("\r")) {
		t.Fatalf("unexpected submit %q, %v", buf.String(), err)
	}
	if !s.LastSubmitAt().IsZero() {
		t.Fatal("rejected job recorded a submission")
	}
	if err := s.SubmitGuardedContext(context.Background(), "retry", func() bool { return true }); !errors.Is(err, ErrPendingInput) {
		t.Fatalf("retry error = %v, want ErrPendingInput", err)
	}
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.ResetAutonomousOutput()
	if err := s.SubmitGuardedContext(context.Background(), "ok", func() bool { return true }); err != nil || s.LastSubmitAt().IsZero() {
		t.Fatal("accepted job missing submission", err)
	}
}

func TestGuardedInputIgnoresPassiveActivityAfterIdle(t *testing.T) {
	s := NewPipeSession(io.Discard, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h\x1b[?1004h\x1b[?1000h"))
	s.Paste("previous")
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.ResetAutonomousOutput()
	s.Focus()
	s.Mouse(uv.MouseClickEvent{X: 2, Y: 1, Button: uv.MouseLeft})
	s.Key(uv.Key{Code: uv.KeyPgUp})
	s.Key(uv.Key{Code: uv.KeyPgDown})
	s.Key(uv.Key{Code: uv.KeyEscape})
	if err := s.Resize(90, 25); err != nil {
		t.Fatal(err)
	}
	if !s.LastInteractionAt().After(s.LastSubmitAt()) {
		t.Fatal("expected UI interaction after idle reset")
	}
	if s.HasPendingPromptInput() {
		t.Fatal("passive activity marked prompt pending")
	}
	if err := s.SubmitGuardedContext(context.Background(), "hello", func() bool {
		s.Blur()
		s.Key(uv.Key{Code: uv.KeyPgUp})
		s.Key(uv.Key{Code: uv.KeyPgDown})
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGuardedInputEscapeMidFlightAborts(t *testing.T) {
	// Esc before paste aborts without leaving pending input.
	var buf1 syncBuffer
	s1 := NewPipeSession(&buf1, 80, 24, nil)
	defer s1.Close()
	s1.Feed([]byte("\x1b[?2004h"))
	calls := 0
	err := s1.SubmitGuardedContext(context.Background(), "hello", func() bool {
		calls++
		if calls == 1 {
			s1.Key(uv.Key{Code: uv.KeyEscape})
		}
		return true
	})
	if err == nil || errors.Is(err, ErrPendingInput) || calls != 1 {
		t.Fatalf("expected non-pending abort before paste after 1 call, got %v after %d calls", err, calls)
	}
	if bytes.Contains(buf1.Bytes(), []byte("hello")) || s1.HasPendingPromptInput() {
		t.Fatalf("unexpected state after pre-paste Esc: output=%q pending=%v", buf1.String(), s1.HasPendingPromptInput())
	}
	if err := s1.SubmitGuardedContext(context.Background(), "after-esc", func() bool { return true }); err != nil {
		t.Fatalf("expected subsequent submit after pre-paste Esc to succeed: %v", err)
	}

	// Esc before Enter (after paste) aborts Enter and preserves stranded paste as pending.
	var buf2 syncBuffer
	s2 := NewPipeSession(&buf2, 80, 24, nil)
	defer s2.Close()
	s2.Feed([]byte("\x1b[?2004h"))
	calls = 0
	err = s2.SubmitGuardedContext(context.Background(), "hello", func() bool {
		calls++
		if calls == 2 {
			s2.Key(uv.Key{Code: uv.KeyEscape})
		}
		return true
	})
	if !errors.Is(err, ErrPendingInput) || calls != 2 {
		t.Fatalf("expected ErrPendingInput after 2 calls, got %v after %d calls", err, calls)
	}
	got := buf2.Bytes()
	if !bytes.Contains(got, []byte("hello")) || bytes.Contains(got, []byte("\r")) || !s2.HasPendingPromptInput() {
		t.Fatalf("unexpected state after pre-Enter Esc: output=%q pending=%v", got, s2.HasPendingPromptInput())
	}
}

func TestGuardedInputProtectsDraftAcrossIdle(t *testing.T) {
	for name, edit := range map[string]func(*Session){
		"control paste": func(s *Session) { s.Paste("draft\x03") },
		"key":           func(s *Session) { s.Key(uv.Key{Code: 'x', Text: "x"}) },
		"newline":       func(s *Session) { s.Key(uv.Key{Code: uv.KeyEnter, Mod: uv.ModShift}) },
		"ctrl+enter": func(s *Session) {
			s.Key(uv.Key{Code: 'a', Text: "a"})
			s.Key(uv.Key{Code: uv.KeyEnter, Mod: uv.ModCtrl})
		},
		"paste":                            func(s *Session) { s.Paste("draft") },
		"bracketed trailing newline paste": func(s *Session) { s.Paste("draft\n") },
		"insert":                           func(s *Session) { _ = s.SendInput("draft", InputOptions{}) },
		"draft then esc":                   func(s *Session) { s.Paste("draft"); s.Key(uv.Key{Code: uv.KeyEscape}) },
		"draft then kitty esc": func(s *Session) {
			s.Feed([]byte("\x1b[>1u"))
			s.Paste("draft")
			s.Key(uv.Key{Code: uv.KeyEscape})
		},
	} {
		t.Run(name, func(t *testing.T) {
			var buf syncBuffer
			s := NewPipeSession(&buf, 80, 24, nil)
			defer s.Close()
			s.Feed([]byte("\x1b[?2004h"))
			edit(s)
			s.ResetAutonomousOutput()
			if !s.HasPendingPromptInput() {
				t.Fatal("expected pending prompt input")
			}
			if err := s.SubmitGuardedContext(context.Background(), "hello", func() bool { return true }); !errors.Is(err, ErrPendingInput) {
				t.Fatalf("got %v, want ErrPendingInput", err)
			}
			if bytes.Contains(buf.Bytes(), []byte("hello")) {
				t.Fatalf("wrote guarded payload despite draft: %q", buf.String())
			}
		})
	}
}

func TestGuardedInputDetectsEditsBeforeEnter(t *testing.T) {
	var buf syncBuffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))
	calls := 0
	err := s.SubmitGuardedContext(context.Background(), "hello", func() bool {
		calls++
		if calls == 2 {
			s.Paste("draft")
		}
		return true
	})
	if !errors.Is(err, ErrPendingInput) || calls != 2 || !s.LastSubmitAt().IsZero() {
		t.Fatalf("expected ErrPendingInput after 2 checks, got %v after %d checks (submit=%v)", err, calls, s.LastSubmitAt())
	}
	got := buf.Bytes()
	if !bytes.Contains(got, []byte("hello")) || bytes.Contains(got, []byte("\r")) {
		t.Fatalf("unexpected PTY output: %q", got)
	}
	if err := s.SubmitGuardedContext(context.Background(), "retry", func() bool { return true }); !errors.Is(err, ErrPendingInput) {
		t.Fatalf("retry error = %v, want ErrPendingInput", err)
	}
}

func TestGuardedInputCtrlCClearsDraftAndStrandedPaste(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kitty bool
	}{
		{name: "legacy"},
		{name: "kitty", kitty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf syncBuffer
			s := NewPipeSession(&buf, 80, 24, nil)
			defer s.Close()
			s.Feed([]byte("\x1b[?2004h"))
			if tc.kitty {
				s.Feed([]byte("\x1b[>1u"))
			}

			// Draft cleared by Ctrl+C without needing Enter or ResetAutonomousOutput.
			s.Key(uv.Key{Code: 'x', Text: "x"})
			if !s.HasPendingPromptInput() {
				t.Fatal("expected pending input after draft")
			}
			s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
			if s.HasPendingPromptInput() || !s.LastSubmitAt().IsZero() {
				t.Fatalf("Ctrl+C did not clear draft/submit state (pending=%v, submit=%v)", s.HasPendingPromptInput(), s.LastSubmitAt())
			}
			if err := s.SubmitGuardedContext(context.Background(), "after-draft", func() bool { return true }); err != nil {
				t.Fatalf("SubmitGuarded after Ctrl+C failed: %v", err)
			}

			// Stranded paste cleared by Ctrl+C.
			calls := 0
			err := s.SubmitGuardedContext(context.Background(), "stranded", func() bool { calls++; return calls == 1 })
			if err == nil || !s.HasPendingPromptInput() {
				t.Fatalf("expected rejected Enter to leave pending input, got %v (pending=%v)", err, s.HasPendingPromptInput())
			}
			s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
			if s.HasPendingPromptInput() || !s.LastSubmitAt().IsZero() {
				t.Fatalf("Ctrl+C did not clear stranded paste state (pending=%v, submit=%v)", s.HasPendingPromptInput(), s.LastSubmitAt())
			}
			if err := s.SubmitGuardedContext(context.Background(), "after-stranded", func() bool { return true }); err != nil {
				t.Fatalf("SubmitGuarded after clearing stranded paste failed: %v", err)
			}
		})
	}
}

func TestGuardedInputUnbracketedPasteLaunchDoesNotStickPending(t *testing.T) {
	for _, cmd := range []string{"pi\n", "pi\r"} {
		s := NewPipeSession(io.Discard, 80, 24, nil)
		s.Paste(cmd)
		s.Feed([]byte("\x1b[?2004h"))
		s.ResetAutonomousOutput()
		if s.HasPendingPromptInput() {
			s.Close()
			t.Fatalf("unbracketed paste %q left prompt pending", cmd)
		}
		if err := s.SubmitGuardedContext(context.Background(), "hello", func() bool { return true }); err != nil {
			s.Close()
			t.Fatalf("SubmitGuarded after %q failed: %v", cmd, err)
		}
		s.Close()
	}
}

func TestGuardedInputDetectsConcurrentEditDuringSubmitDelay(t *testing.T) {
	var buf syncBuffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))
	var calls atomic.Int32
	done := make(chan struct{})
	err := s.SubmitGuardedContext(context.Background(), "hello", func() bool {
		if calls.Add(1) == 1 {
			go func() {
				defer close(done)
				time.Sleep(50 * time.Millisecond)
				s.Key(uv.Key{Code: 'x', Text: "x"})
			}()
		}
		return true
	})
	<-done
	if !errors.Is(err, ErrPendingInput) {
		t.Fatalf("got %v, want ErrPendingInput", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected fast-path revision check to skip 2nd guard call, got %d calls", got)
	}
	if bytes.Contains(buf.Bytes(), []byte("\r")) || !s.HasPendingPromptInput() {
		t.Fatalf("unexpected state after concurrent edit: output=%q pending=%v", buf.String(), s.HasPendingPromptInput())
	}
}

func TestSubmitGuardedContextCancelsBeforeEnqueue(t *testing.T) {
	var buf syncBuffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := s.SubmitGuardedContext(ctx, "never-sent", func() bool {
		t.Fatal("guard must not be called for pre-cancelled context")
		return true
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if buf.String() != "" || s.HasPendingPromptInput() {
		t.Fatalf("unexpected state after pre-cancelled submit: buf=%q pending=%v", buf.String(), s.HasPendingPromptInput())
	}
}

func TestSubmitGuardedContextCancelsDuringSubmitDelayAndKeepsSessionAlive(t *testing.T) {
	var buf syncBuffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))

	ctx, cancel := context.WithCancel(context.Background())
	start := time.Now()
	err := s.SubmitGuardedContext(ctx, "hello", func() bool {
		go func() {
			time.Sleep(40 * time.Millisecond)
			cancel()
		}()
		return true
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("cancellation waited too long (%v), expected prompt abort during 300ms submit delay", elapsed)
	}
	if !bytes.Contains(buf.Bytes(), []byte("hello")) || bytes.Contains(buf.Bytes(), []byte("\r")) {
		t.Fatalf("unexpected PTY output after delay cancel: %q", buf.String())
	}
	if !s.HasPendingPromptInput() || !s.LastSubmitAt().IsZero() {
		t.Fatalf("expected stranded paste pending and no submit recorded (pending=%v, submit=%v)", s.HasPendingPromptInput(), s.LastSubmitAt())
	}

	// Clear stranded paste and verify runSendLoop is still alive for subsequent submits.
	s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	if err := s.SubmitGuardedContext(context.Background(), "after-cancel", func() bool { return true }); err != nil {
		t.Fatalf("session send loop did not stay alive after cancel: %v", err)
	}
}

type cancelAfterFirstWrite struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	writes int
	cancel context.CancelFunc
}

func (w *cancelAfterFirstWrite) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.writes++
	first := w.writes == 1
	cancel := w.cancel
	w.mu.Unlock()
	if first && cancel != nil {
		cancel()
	}
	return n, err
}

func (w *cancelAfterFirstWrite) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf.Bytes()...)
}

func TestSubmitGuardedContextMidPasteCancelClosesBracketedPaste(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &cancelAfterFirstWrite{cancel: cancel}
	s := NewPipeSession(w, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))

	longText := strings.Repeat("a", inputChunkSize*2+128)
	err := s.SubmitGuardedContext(ctx, longText, func() bool { return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}

	// Wait for runSendLoop to emit the closing bracketed-paste sequence.
	deadline := time.Now().Add(2 * time.Second)
	var out []byte
	for {
		out = w.Bytes()
		if bytes.HasSuffix(out, []byte(ansi.BracketedPasteEnd)) || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	fullLen := len(ansi.BracketedPasteStart) + len(longText) + len(ansi.BracketedPasteEnd)
	if !bytes.HasPrefix(out, []byte(ansi.BracketedPasteStart)) {
		t.Fatalf("expected output to start with BracketedPasteStart, got %q", out)
	}
	if !bytes.HasSuffix(out, []byte(ansi.BracketedPasteEnd)) {
		t.Fatalf("expected output to end with BracketedPasteEnd after mid-paste cancel, got len=%d tail=%q", len(out), out[max(0, len(out)-16):])
	}
	if bytes.Contains(out, []byte("\r")) {
		t.Fatalf("mid-paste cancel must not send Enter (\\r), got len=%d", len(out))
	}
	if len(out) >= fullLen {
		t.Fatalf("expected mid-paste abort before writing full payload, got len=%d >= full=%d", len(out), fullLen)
	}

	// Clear pending prompt state and verify subsequent input works cleanly.
	s.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	if err := s.SubmitGuardedContext(context.Background(), "after-mid-cancel", func() bool { return true }); err != nil {
		t.Fatalf("subsequent SubmitGuardedContext failed after mid-paste cancel: %v", err)
	}
}
