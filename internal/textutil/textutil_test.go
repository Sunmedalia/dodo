package textutil

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateAndUTF8Safety(t *testing.T) {
	cjk := "你好世界测试🚀ABC"
	if got := TruncateBytes(cjk, 7); !utf8.ValidString(got) || len(got) > 7 {
		t.Fatalf("TruncateBytes invalid: %q (len=%d)", got, len(got))
	}
	if got := TruncateBytesEllipsis(cjk, 8, "…"); !utf8.ValidString(got) || len(got) > 8 {
		t.Fatalf("TruncateBytesEllipsis invalid: %q (len=%d)", got, len(got))
	}
	if got := TruncateBytesEllipsis("hello", 5, "..."); got != "hello" {
		t.Fatalf("exact fit modified: %q", got)
	}
	if got := TruncateBytesEllipsis("a\xffb", 10, "…"); !utf8.ValidString(got) || got != "ab" {
		t.Fatalf("invalid UTF-8 under maxBytes should be sanitized: %q", got)
	}
	if got := TruncateBytesEllipsis("abcdef", 2, "..."); !utf8.ValidString(got) || len(got) > 2 {
		t.Fatalf("tiny maxBytes failed: %q", got)
	}
	if got := SafeUTF8Suffix(cjk, 6); !utf8.ValidString(got) || len(got) > 6 {
		t.Fatalf("SafeUTF8Suffix invalid: %q (len=%d)", got, len(got))
	}
	if got := TruncateRunesEllipsis("你好世界测试", 4, "…"); got != "你好世…" {
		t.Fatalf("TruncateRunesEllipsis = %q, want 你好世…", got)
	}
	if got := TruncateRunesEllipsis("unchanged", 0, "…"); got != "unchanged" {
		t.Fatalf("TruncateRunesEllipsis maxRunes=0 = %q, want unchanged", got)
	}
	if got := FirstNonEmpty("  ", " keep ", "other"); got != " keep " {
		t.Fatalf("FirstNonEmpty = %q", got)
	}
	if got := FirstNonEmptyTrimmed("  ", " keep ", "other"); got != "keep" {
		t.Fatalf("FirstNonEmptyTrimmed = %q", got)
	}
}

func TestStripANSI(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"plain text", "plain text"},
		{"\x1b[31mred\x1b[0m ok", "red ok"},
		{"\x1b]0;window title\x07hello\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\", "hellolink"},
		{"\x1bP1$r0m\x1b\\after-dcs", "after-dcs"},
		{"\x9b32m8bit\x9b0m", "8bit"},
	}
	for _, tc := range cases {
		if got := StripANSI(tc.in); got != tc.want {
			t.Fatalf("StripANSI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
