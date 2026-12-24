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
// and short 2-byte ESC sequences) from s without external dependencies.
func StripANSI(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 && strings.IndexByte(s, 0x9b) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == '\x9b' { // 8-bit CSI
			i++
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			if i < len(s) {
				i++
			}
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
		switch next {
		case '[': // CSI: ESC [ params intermediate final (0x40-0x7E)
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			if i < len(s) {
				i++
			}
		case ']': // OSC: ESC ] ... (BEL or ST = ESC \)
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
		case 'P', 'X', '^', '_': // DCS, SOS, PM, APC: terminated by ST (ESC \)
			i += 2
			for i < len(s) {
				if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		case '(', ')', '*', '+', '-', '.', '/': // Character set designation (3 bytes)
			i += 3
			if i > len(s) {
				i = len(s)
			}
		default: // 2-byte ESC sequence
			i += 2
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
