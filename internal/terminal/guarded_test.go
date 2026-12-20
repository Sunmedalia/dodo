package terminal

import (
	"bytes"
	"io"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestGuardedInputChecksBeforePasteAndSubmit(t *testing.T) {
	var buf bytes.Buffer
	s := NewPipeSession(&buf, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))
	if err := s.SubmitGuarded("prompt", func() bool { return false }); err == nil || buf.Len() != 0 {
		t.Fatalf("unexpected paste: %q, %v", buf.String(), err)
	}
	calls := 0
	err := s.SubmitGuarded("prompt", func() bool { calls++; return calls == 1 })
	if err == nil || calls != 2 || !bytes.Contains(buf.Bytes(), []byte("prompt")) || bytes.Contains(buf.Bytes(), []byte("\r")) {
		t.Fatalf("unexpected submit %q, %v", buf.String(), err)
	}
	if !s.LastSubmitAt().IsZero() {
		t.Fatal("rejected job recorded a submission")
	}
	if err := s.SubmitGuarded("retry", func() bool { return true }); err == nil {
		t.Fatal("retry would submit a stranded paste")
	}
	s.Key(uv.Key{Code: uv.KeyEnter})
	s.ResetAutonomousOutput()
	if err := s.SubmitGuarded("ok", func() bool { return true }); err != nil || s.LastSubmitAt().IsZero() {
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
	if err := s.Resize(90, 25); err != nil {
		t.Fatal(err)
	}
	if !s.LastInteractionAt().After(s.LastSubmitAt()) {
		t.Fatal("expected UI interaction after idle reset")
	}
	if err := s.SubmitGuarded("hello", func() bool {
		s.Blur()
		return true
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGuardedInputProtectsDraftAcrossIdle(t *testing.T) {
	for name, edit := range map[string]func(*Session){
		"control paste": func(s *Session) { s.Paste("draft\x03") },
		"key":           func(s *Session) { s.Key(uv.Key{Code: 'x', Text: "x"}) },
		"newline":       func(s *Session) { s.Key(uv.Key{Code: uv.KeyEnter, Mod: uv.ModShift}) },
		"paste":         func(s *Session) { s.Paste("draft") },
		"insert":        func(s *Session) { _ = s.SendInput("draft", InputOptions{}) },
	} {
		t.Run(name, func(t *testing.T) {
			s := NewPipeSession(io.Discard, 80, 24, nil)
			defer s.Close()
			s.Feed([]byte("\x1b[?2004h"))
			edit(s)
			s.ResetAutonomousOutput()
			if err := s.SubmitGuarded("hello", func() bool { return true }); err == nil {
				t.Fatal("would submit a draft")
			}
		})
	}
}

func TestGuardedInputDetectsEditsBeforeEnter(t *testing.T) {
	s := NewPipeSession(io.Discard, 80, 24, nil)
	defer s.Close()
	s.Feed([]byte("\x1b[?2004h"))
	calls := 0
	err := s.SubmitGuarded("hello", func() bool {
		calls++
		if calls == 2 {
			s.Paste("draft")
		}
		return true
	})
	if err == nil || calls != 2 || !s.LastSubmitAt().IsZero() {
		t.Fatalf("expected edit to prevent Enter, got %v after %d checks", err, calls)
	}
}
