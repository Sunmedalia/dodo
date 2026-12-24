package textutil

import (
	"strings"
	"unicode/utf8"
)

// SafeUTF8Prefix returns the longest prefix of s of at most maxBytes bytes
// without splitting a UTF-8 rune.
func SafeUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// SafeUTF8Suffix returns the longest suffix of s of at most maxBytes bytes
// without splitting a UTF-8 rune.
func SafeUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := len(s) - maxBytes
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

// TruncateBytes sanitizes s to valid UTF-8 and returns a prefix of at most
// maxBytes bytes without splitting a rune.
func TruncateBytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "")
	return SafeUTF8Prefix(s, maxBytes)
}

// TruncateBytesEllipsis sanitizes invalid UTF-8 and truncates s to at most
// maxBytes bytes on a UTF-8 rune boundary, appending ellipsis when truncated.
func TruncateBytesEllipsis(s string, maxBytes int, ellipsis string) string {
	if maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(ellipsis) {
		return SafeUTF8Prefix(s, maxBytes)
	}
	limit := maxBytes - len(ellipsis)
	return SafeUTF8Prefix(s, limit) + ellipsis
}

// TruncateRunesEllipsis truncates s to at most maxRunes runes, appending
// ellipsis when truncation occurs. A non-positive maxRunes disables truncation
// and returns s unchanged.
func TruncateRunesEllipsis(s string, maxRunes int, ellipsis string) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	eRunes := utf8.RuneCountInString(ellipsis)
	if maxRunes <= eRunes {
		return ellipsis
	}
	limit := maxRunes - eRunes
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= limit {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteString(ellipsis)
	return b.String()
}

// FirstNonEmpty returns the first value that is non-empty after trimming
// whitespace (without modifying the returned value).
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// StripANSI removes ECMA-48 / VT100 escape sequences (CSI, OSC, DCS/APC/PM/SOS,
// nF intermediate sequences, and short 2-byte ESC sequences) from s without
// external dependencies while preserving all valid UTF-8 multi-byte characters.
func StripANSI(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 && strings.IndexByte(s, 0x9b) < 0 {
		return s
	}
	skipCSI := func(start int) int {
		j := start
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			j++
		}
		return j
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x80 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == 0x9b { // UTF-8 encoded U+009B (C1 CSI)
				i = skipCSI(i + size)
				continue
			}
			if r == utf8.RuneError && size == 1 && c == 0x9b { // Raw 8-bit CSI byte
				i = skipCSI(i + 1)
				continue
			}
			b.WriteString(s[i : i+size])
			i += size
			continue
		}
		if c != '\x1b' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(s) {
			break
		}
		next := s[i+1]
		switch {
		case next == '[': // CSI: ESC [ params/intermediates (0x20..0x3f) final (0x40..0x7e)
			i = skipCSI(i + 2)
		case next == ']': // OSC: ESC ] ... (BEL or ST = ESC \)
			i += 2
			for i < len(s) {
				if s[i] == '\x07' {
					i++
					break
				}
				if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		case next == 'P' || next == 'X' || next == '^' || next == '_': // DCS, SOS, PM, APC: terminated by ST (ESC \)
			i += 2
			for i < len(s) {
				if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		case next >= 0x20 && next <= 0x2f: // ECMA-48 nF sequence: ESC intermediates (0x20..0x2f) final (0x30..0x7e)
			i += 2
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
				i++
			}
		case next >= 0x30 && next <= 0x7e: // 2-byte ESC sequence (Fp/Fe/Fs)
			i += 2
		default: // Stray ESC before control char, another ESC, or non-ASCII UTF-8
			i++
		}
	}
	return b.String()
}

// FirstNonEmptyTrimmed returns the first non-empty trimmed value.
func FirstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
