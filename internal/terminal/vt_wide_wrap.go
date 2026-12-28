package terminal

import (
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// AutoWrapEnabled reports whether DEC ?7 auto-wrap mode (DECAWM) is active.
func (s *Session) AutoWrapEnabled() bool {
	if s == nil {
		return true
	}
	s.stateMu.RLock()
	on := s.autoWrap
	s.stateMu.RUnlock()
	return on
}

// SyncOutputState reports whether DEC ?2026 synchronized output mode is active
// and the timestamp when the current synchronized update began.
func (s *Session) SyncOutputState() (active bool, since time.Time) {
	if s == nil {
		return false, time.Time{}
	}
	s.stateMu.RLock()
	active = s.SyncOutput
	since = s.syncOutputSince
	s.stateMu.RUnlock()
	return active, since
}

func hasNonASCIIByte(p []byte) bool {
	for _, b := range p {
		if b >= 0x80 {
			return true
		}
	}
	return false
}

// feedVTWithWideWrapGuardLocked feeds p into s.VT while working around
// charmbracelet/x/vt@v0.1.0's right-edge wide-character auto-wrap bug:
//   - vt sets atPhantom = (x >= width-1) instead of (x + cell.Width >= width),
//     so a width-2 glyph placed at x == width-2 fails to arm pending wrap and
//     the following glyph overwrites its right half (erasing it).
//   - A width-2 glyph arriving at x == width-1 overflows the single remaining
//     column and is silently dropped by ultraviolet's SetCell instead of
//     wrapping to column 0 of the next line.
//
// Caller must hold s.vtLifeMu and have verified !s.vtClosed && s.VT != nil.
func (s *Session) feedVTWithWideWrapGuardLocked(p []byte) {
	if !s.widePendingWrap && len(s.wideUTF8Carry) == 0 && !hasNonASCIIByte(p) {
		s.vtParserState.advance(p)
		_, _ = s.VT.Write(p)
		return
	}

	data := p
	if len(s.wideUTF8Carry) > 0 {
		merged := make([]byte, 0, len(s.wideUTF8Carry)+len(p))
		merged = append(merged, s.wideUTF8Carry...)
		merged = append(merged, p...)
		s.wideUTF8Carry = s.wideUTF8Carry[:0]
		data = merged
	}

	for i := 0; i < len(data); {
		if !s.vtParserState.inGround() {
			j, preserve := s.advanceNonGroundLocked(data, i)
			_, _ = s.VT.Write(data[i:j])
			if s.vtParserState.inGround() && !preserve {
				s.widePendingWrap = false
			}
			i = j
			continue
		}

		b := data[i]
		// Escape or 8-bit C1 sequence introducer.
		if b == 0x1b || b == 0x9b || b == 0x9d || b == 0x90 || b == 0x98 || b == 0x9e || b == 0x9f {
			s.vtParserState.advance(data[i : i+1])
			j, preserve := s.advanceNonGroundLocked(data, i+1)
			_, _ = s.VT.Write(data[i:j])
			if s.vtParserState.inGround() && !preserve {
				s.widePendingWrap = false
			}
			i = j
			continue
		}

		// Only cursor movement cancels pending wrap. BEL, NUL and DEL do not.
		if b < 0x20 || b == 0x7f {
			j := i + 1
			for j < len(data) && ((data[j] < 0x20 && data[j] != 0x1b) || data[j] == 0x7f) {
				j++
			}
			for _, control := range data[i:j] {
				if control >= '\b' && control <= '\r' {
					s.widePendingWrap = false
					break
				}
			}
			s.vtParserState.advance(data[i:j])
			_, _ = s.VT.Write(data[i:j])
			i = j
			continue
		}

		// Printable ASCII run in ground state.
		if b < 0x80 {
			if s.widePendingWrap {
				s.flushWidePendingWrapLocked()
			}
			j := i + 1
			for j < len(data) && data[j] >= 0x20 && data[j] < 0x7f {
				j++
			}
			// Keep the trailing ASCII rune attached to any immediately following
			// UTF-8 bytes so combining marks (e.g. e + U+0301) stay in one cluster.
			if j < len(data) && data[j] >= 0x80 {
				if j-i > 1 {
					j--
					_, _ = s.VT.Write(data[i:j])
					i = j
					continue
				}
				// Single ASCII byte followed by UTF-8 -> decode as grapheme below.
			} else {
				_, _ = s.VT.Write(data[i:j])
				i = j
				continue
			}
		}

		// Ground-state UTF-8 (or ASCII + combining UTF-8) grapheme cluster.
		if data[i] >= 0x80 && !utf8.FullRune(data[i:]) {
			s.wideUTF8Carry = append(s.wideUTF8Carry[:0], data[i:]...)
			return
		}
		// Also hold if an ASCII base is immediately followed by an incomplete UTF-8 sequence.
		if data[i] < 0x80 && i+1 < len(data) && data[i+1] >= 0x80 && !utf8.FullRune(data[i+1:]) {
			s.wideUTF8Carry = append(s.wideUTF8Carry[:0], data[i:]...)
			return
		}

		cluster, gw := ansi.FirstGraphemeCluster(data[i:], ansi.GraphemeWidth)
		if len(cluster) == 0 {
			cluster = data[i : i+1]
			gw = 1
		}

		w := s.VT.Width()
		awm := s.AutoWrapEnabled()
		if gw > 0 && s.widePendingWrap {
			s.flushWidePendingWrapLocked()
		}
		pos := s.VT.CursorPosition()
		if gw == 2 && awm && w >= 2 && pos.X >= w-1 {
			_, _ = s.VT.Write([]byte("\x1bD\r"))
			pos = s.VT.CursorPosition()
		}

		preX, preY := pos.X, pos.Y
		_, _ = s.VT.Write(cluster)
		if gw == 2 && awm && w >= 2 && preX == w-2 {
			post := s.VT.CursorPosition()
			s.widePendingWrap = true
			s.wideWrapX = post.X
			s.wideWrapY = preY
		}
		i += len(cluster)
	}
}

func (s *Session) flushWidePendingWrapLocked() {
	w := s.VT.Width()
	if s.AutoWrapEnabled() && w >= 2 {
		pos := s.VT.CursorPosition()
		if pos.X == s.wideWrapX && pos.Y == s.wideWrapY {
			_, _ = s.VT.Write([]byte("\x1bD\r"))
		}
	}
	s.widePendingWrap = false
}

// advanceNonGroundLocked scans forward until s.vtParserState returns to ground
// state or data ends, reporting whether a completed sequence preserves pending
// wrap. Mode changes such as synchronized output and cursor visibility
// may occur between glyphs. flushWidePendingWrapLocked rechecks position and DECAWM.
func (s *Session) advanceNonGroundLocked(data []byte, start int) (end int, preservePendingWrap bool) {
	j := start
	for j < len(data) && !s.vtParserState.inGround() {
		prevState := s.vtParserState.state
		b := data[j]
		s.vtParserState.advance(data[j : j+1])
		j++
		if s.vtParserState.inGround() {
			if (prevState == vtCSI && (b == 'm' || b == 'h' || b == 'l' || b == 'n' || b == 'p')) || prevState == vtOSC || prevState == vtOSCEsc {
				preservePendingWrap = true
			}
			break
		}
	}
	return j, preservePendingWrap
}
