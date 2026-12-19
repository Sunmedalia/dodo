package terminal

import (
	"bytes"
	"testing"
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
	if err := s.SubmitGuarded("ok", func() bool { return true }); err != nil || s.LastSubmitAt().IsZero() {
		t.Fatal("accepted job missing submission", err)
	}
}
