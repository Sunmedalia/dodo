package terminal

import (
	"strings"
	"testing"
)

func TestResizeReflowNarrowWidenHardNewlinesWideCharsAndAltScreen(t *testing.T) {
	// 1. Primary screen narrowing & widening preserves full long line without truncation.
	s := newTestVTOnlySession(40, 10)
	longLine := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ" // 62 chars
	s.Feed([]byte("header\r\n" + longLine))

	// Starts at width 40: header (row 0), 40 chars (row 1), 22 chars (row 2)
	if err := s.Resize(20, 10); err != nil {
		t.Fatal(err)
	}
	narrowCap := s.CaptureScreen(CaptureOptions{ScrollbackLines: 100, JoinWrapped: true})
	if !strings.Contains(narrowCap.Text, longLine) {
		t.Fatalf("narrowing to 20 cols truncated line; captured=%q", narrowCap.Text)
	}
	if !strings.Contains(narrowCap.Text, "header\n") {
		t.Fatalf("hard newline after 'header' must not merge on narrow; captured=%q", narrowCap.Text)
	}

	// Widen to 80 cols -> longLine must unwrap back onto a single physical row!
	if err := s.Resize(80, 10); err != nil {
		t.Fatal(err)
	}
	wideCap := s.CaptureScreen(CaptureOptions{ScrollbackLines: 100, JoinWrapped: false})
	lines := strings.Split(wideCap.Text, "\n")
	if len(lines) < 2 || lines[0] != "header" || lines[1] != longLine {
		t.Fatalf("expected unwrapped single physical row at width 80:\nwant row0='header', row1=%q\ngot lines=%q", longLine, lines)
	}
	// Cursor must follow end of unwrapped longLine at col 62, row 1!
	pos := s.VT.CursorPosition()
	if pos.Y != 1 || pos.X != len(longLine) {
		t.Fatalf("expected reflowed cursor at (62, 1), got (%d, %d)", pos.X, pos.Y)
	}

	// 2. Wide CJK characters never split across narrow odd width boundary.
	s2 := newTestVTOnlySession(20, 6)
	cjk := "中文测试宽字符回流"
	s2.Feed([]byte(cjk))
	if err := s2.Resize(9, 6); err != nil {
		t.Fatal(err)
	}
	if err := s2.Resize(30, 6); err != nil {
		t.Fatal(err)
	}
	cjkCap := s2.CaptureScreen(CaptureOptions{ScrollbackLines: 50})
	if strings.TrimSpace(cjkCap.Text) != cjk {
		t.Fatalf("wide CJK reflow corrupted content: got %q, want %q", strings.TrimSpace(cjkCap.Text), cjk)
	}

	// 3. Alternate screen must NOT reflow (delegate directly to VT.Resize).
	s3 := newTestVTOnlySession(40, 10)
	s3.Feed([]byte("\x1b[?1049h" + strings.Repeat("X", 40) + "Y"))
	if !s3.AltScreenActive() {
		t.Fatal("expected alt screen active")
	}
	if err := s3.Resize(20, 10); err != nil {
		t.Fatal(err)
	}
	if s3.VT.Width() != 20 || s3.VT.Height() != 10 {
		t.Fatalf("expected alt screen resized to 20x10, got %dx%d", s3.VT.Width(), s3.VT.Height())
	}
}
