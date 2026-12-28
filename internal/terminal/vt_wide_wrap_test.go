package terminal

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuf) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func waitLockedBuf(t *testing.T, buf *lockedBuf, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for buffer to contain %q; got %q", want, buf.String())
}

func captureLines(s *Session) []string {
	capOut := s.CaptureScreen(CaptureOptions{})
	return strings.Split(capOut.Text, "\n")
}

func TestVTWideCharRightEdgeWrapEvenAndOddWidth(t *testing.T) {
	t.Run("even_width_10_cjk", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		s.Feed([]byte("你好世界命令怎么"))
		lines := captureLines(s)
		if lines[0] != "你好世界命" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "你好世界命")
		}
		if lines[1] != "令怎么" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "令怎么")
		}
		pos := s.VT.CursorPosition()
		if pos.X != 6 || pos.Y != 1 {
			t.Fatalf("cursor = (%d,%d), want (6,1)", pos.X, pos.Y)
		}
	})

	t.Run("odd_width_9_cjk", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 9, 4, nil)
		defer s.Close()

		s.Feed([]byte("你好世界命令怎么"))
		lines := captureLines(s)
		if lines[0] != "你好世界" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "你好世界")
		}
		if lines[1] != "命令怎么" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "命令怎么")
		}
	})

	t.Run("wide_at_width_minus_2_then_ascii", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		s.Feed([]byte("12345678中A"))
		lines := captureLines(s)
		if lines[0] != "12345678中" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "12345678中")
		}
		if lines[1] != "A" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "A")
		}
	})

	t.Run("wide_at_width_minus_2_then_crlf_no_double_wrap", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		s.Feed([]byte("12345678中\r\nX"))
		lines := captureLines(s)
		if lines[0] != "12345678中" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "12345678中")
		}
		if lines[1] != "X" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "X")
		}
	})

	t.Run("wide_at_width_minus_2_sgr_preserves_pending_wrap", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		s.Feed([]byte("12345678中\x1b[31mA\x1b[0m"))
		lines := captureLines(s)
		if lines[0] != "12345678中" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "12345678中")
		}
		if lines[1] != "A" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "A")
		}
		cell := s.VT.CellAt(0, 1)
		if cell == nil || cell.Content != "A" || cell.Style.Fg == nil {
			t.Fatalf("expected red styled 'A' at (0,1), got %+v", cell)
		}
	})

	t.Run("narrow_at_last_col_then_wide_no_double_wrap", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 9, 4, nil)
		defer s.Close()

		s.Feed([]byte("123456789中"))
		lines := captureLines(s)
		if lines[0] != "123456789" {
			t.Fatalf("row 0 = %q, want %q", lines[0], "123456789")
		}
		if lines[1] != "中" {
			t.Fatalf("row 1 = %q, want %q", lines[1], "中")
		}
	})

	t.Run("split_utf8_across_feeds", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		raw := []byte("你好世界命令怎么")
		// Split right inside the 3-byte UTF-8 sequence of '命' (bytes 12..14).
		s.Feed(raw[:13])
		s.Feed(raw[13:])
		lines := captureLines(s)
		if lines[0] != "你好世界命" || lines[1] != "令怎么" {
			t.Fatalf("split feed mismatch: row0=%q row1=%q", lines[0], lines[1])
		}
	})

	t.Run("decawm_disabled_does_not_wrap", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 4, nil)
		defer s.Close()

		s.Feed([]byte("\x1b[?7l12345678中A"))
		lines := captureLines(s)
		if len(lines) > 1 && lines[1] != "" {
			t.Fatalf("expected no wrap with DECAWM off, got row1=%q", lines[1])
		}
	})

	t.Run("width_2_cjk", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 2, 3, nil)
		defer s.Close()

		s.Feed([]byte("你好"))
		lines := captureLines(s)
		if lines[0] != "你" || lines[1] != "好" {
			t.Fatalf("width=2 mismatch: row0=%q row1=%q", lines[0], lines[1])
		}
	})

	t.Run("bottom_row_scrolls_into_scrollback", func(t *testing.T) {
		s := NewPipeSession(io.Discard, 10, 2, nil)
		defer s.Close()

		s.Feed([]byte("line0\r\n你好世界命令"))
		lines := captureLines(s)
		if lines[0] != "你好世界命" || lines[1] != "令" {
			t.Fatalf("bottom scroll mismatch: row0=%q row1=%q", lines[0], lines[1])
		}
		if s.VT.ScrollbackLen() < 1 {
			t.Fatalf("expected line0 pushed to scrollback, got sbLen=%d", s.VT.ScrollbackLen())
		}
	})
}

func TestCSI3JClearsScrollbackWithoutWipingScreen(t *testing.T) {
	s := NewPipeSession(io.Discard, 20, 3, nil)
	defer s.Close()

	s.Feed([]byte("old-1\r\nold-2\r\nvis-1\r\nvis-2\r\nvis-3"))
	if s.VT.ScrollbackLen() < 2 {
		t.Fatalf("expected scrollback >= 2 before CSI 3 J, got %d", s.VT.ScrollbackLen())
	}

	s.Feed([]byte("\x1b[3J"))
	if s.VT.ScrollbackLen() != 0 {
		t.Fatalf("expected scrollback cleared after CSI 3 J, got %d", s.VT.ScrollbackLen())
	}
	lines := captureLines(s)
	if lines[0] != "vis-1" || lines[1] != "vis-2" || lines[2] != "vis-3" {
		t.Fatalf("CSI 3 J wiped visible screen: %#v", lines)
	}
}

func TestDECSynchronizedOutputTrackingAndDECRQM(t *testing.T) {
	buf := &lockedBuf{}
	s := NewPipeSession(buf, 40, 10, nil)
	defer s.Close()

	if active, _ := s.SyncOutputState(); active {
		t.Fatal("expected SyncOutput initially inactive")
	}

	s.Feed([]byte("\x1b[?2026$p"))
	waitLockedBuf(t, buf, "\x1b[?2026;2$y")
	buf.Reset()

	s.Feed([]byte("\x1b[?2026h"))
	active, since := s.SyncOutputState()
	if !active || since.IsZero() {
		t.Fatalf("expected SyncOutput active with timestamp, got active=%v since=%v", active, since)
	}
	s.Feed([]byte("\x1b[?2026$p"))
	waitLockedBuf(t, buf, "\x1b[?2026;1$y")
	buf.Reset()

	s.Feed([]byte("\x1b[?2026l"))
	if active, _ := s.SyncOutputState(); active {
		t.Fatal("expected SyncOutput inactive after ?2026l")
	}
	s.Feed([]byte("\x1b[?2026$p"))
	waitLockedBuf(t, buf, "\x1b[?2026;2$y")

	// RIS resets synchronized output mode if left enabled.
	s.Feed([]byte("\x1b[?2026h\x1bc"))
	if active, _ := s.SyncOutputState(); active {
		t.Fatal("expected RIS to reset SyncOutput")
	}
}

func TestSendLiteralBypassesBracketedPaste(t *testing.T) {
	buf := &lockedBuf{}
	s := NewPipeSession(buf, 80, 24, nil)
	defer s.Close()

	// Enable DEC ?2004 bracketed paste (as Pi, Claude Code, and zsh do).
	s.Feed([]byte("\x1b[?2004h"))
	if !s.BracketedPasteEnabled() {
		t.Fatal("expected BracketedPasteEnabled() == true")
	}

	if err := s.SendLiteral("/"); err != nil {
		t.Fatalf("SendLiteral: %v", err)
	}
	waitLockedBuf(t, buf, "/")
	time.Sleep(20 * time.Millisecond)
	if got := buf.String(); got != "/" {
		t.Fatalf("SendLiteral with ?2004h sent %q, want raw %q", got, "/")
	}

	buf.Reset()
	s.Paste("/")
	waitLockedBuf(t, buf, "\x1b[200~/\x1b[201~")
}

func TestWideWrapAcrossNonMovingControls(t *testing.T) {
	for _, seq := range []string{"\a", "\x1b[?2026l\x1b[?2026h", "\x1b[?25l"} {
		s := NewPipeSession(io.Discard, 4, 3, nil)
		s.Feed([]byte("ab中"))
		for _, b := range []byte(seq) {
			s.Feed([]byte{b})
		}
		s.Feed([]byte("X"))
		lines := captureLines(s)
		s.Close()
		if len(lines) < 2 || lines[0] != "ab中" || lines[1] != "X" {
			t.Errorf("after %q got %q", seq, lines)
		}
	}
}

func TestResizePreservesSplitUTF8(t *testing.T) {
	s := NewPipeSession(io.Discard, 10, 3, nil)
	defer s.Close()
	data := []byte("a中")
	s.Feed(data[:2])
	if err := s.Resize(12, 3); err != nil {
		t.Fatal(err)
	}
	s.Feed(data[2:])
	if got := captureLines(s)[0]; got != "a中" {
		t.Fatalf("got %q", got)
	}
}
