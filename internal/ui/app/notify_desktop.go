package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

func sanitizeOSCField(s string, maxLen int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for _, r := range s {
		// Strip C0 (0x00..0x1F, 0x7F), C1 (0x80..0x9F), raw invalid UTF-8 (e.g. 0x9B CSI), and ';'.
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == utf8.RuneError || r == ';' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
		if b.Len() >= maxLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// wrapMultiplexerPassthrough wraps an OSC escape sequence for tmux or GNU screen
// (splitting GNU screen DCS frames into <=252-byte chunks to stay below screen's
// 256-byte DCS buffer limit).
func wrapMultiplexerPassthrough(seq string) string {
	if seq == "" {
		return ""
	}
	if strings.TrimSpace(os.Getenv("TMUX")) != "" {
		escaped := strings.ReplaceAll(seq, "\x1b", "\x1b\x1b")
		return "\x1bPtmux;" + escaped + "\x1b\\"
	}
	if strings.TrimSpace(os.Getenv("STY")) != "" {
		const chunkSize = 252
		var out strings.Builder
		for i := 0; i < len(seq); {
			end := min(len(seq), i+chunkSize)
			// Avoid splitting a multi-byte UTF-8 rune across GNU screen DCS chunks.
			for end < len(seq) && end > i && !utf8.RuneStart(seq[end]) {
				end--
			}
			// Never leave a trailing ESC byte at the end of a DCS chunk, which
			// collides with the \x1b\\ ST terminator in GNU screen.
			for end < len(seq) && end-1 > i && seq[end-1] == '\x1b' {
				end--
			}
			if end == i {
				_, sz := utf8.DecodeRuneInString(seq[i:])
				end = min(len(seq), i+max(1, sz))
			}
			out.WriteString("\x1bP")
			out.WriteString(seq[i:end])
			out.WriteString("\x1b\\")
			i = end
		}
		return out.String()
	}
	return seq
}

// encodeDesktopNotification formats a host terminal notification sequence
// (OSC 99 for Kitty with explicit p=title/p=body, OSC 777 for Ghostty/VTE/Foot,
// OSC 9 for cmux/iTerm2/WezTerm/Windows Terminal), wrapped in tmux or GNU screen
// DCS passthrough when nested inside a multiplexer.
func encodeDesktopNotification(title, body string) string {
	t := sanitizeOSCField(title, 80)
	b := sanitizeOSCField(body, 200)
	if t == "" && b == "" {
		return ""
	}
	if t == "" {
		t = "Dodo"
	}
	termProg := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	termEnv := strings.ToLower(os.Getenv("TERM"))
	var seq string
	switch {
	case os.Getenv("KITTY_WINDOW_ID") != "" || strings.Contains(termEnv, "kitty"):
		// Inside GNU screen (without tmux), ESC-\ terminates DCS passthrough early,
		// so use BEL as the OSC 99 terminator (accepted by Kitty and safe inside DCS).
		oscEnd := "\x1b\\"
		if strings.TrimSpace(os.Getenv("TMUX")) == "" && strings.TrimSpace(os.Getenv("STY")) != "" {
			oscEnd = "\x07"
		}
		if b == "" {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=1:p=title;%s%s", t, oscEnd)
		} else {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=0:p=title;%s%s\x1b]99;i=dodo:d=1:p=body;%s%s", t, oscEnd, b, oscEnd)
		}
	case os.Getenv("CMUX_SURFACE_ID") != "" ||
		strings.Contains(termProg, "cmux") ||
		os.Getenv("ITERM_SESSION_ID") != "" ||
		os.Getenv("WEZTERM_EXECUTABLE") != "" ||
		os.Getenv("WT_SESSION") != "":
		msg := t
		if b != "" {
			msg = t + ": " + b
		}
		seq = fmt.Sprintf("\x1b]9;%s\x07", msg)
	case os.Getenv("GHOSTTY_RESOURCES_DIR") != "" ||
		strings.Contains(termProg, "ghostty") ||
		strings.Contains(termEnv, "foot") ||
		strings.Contains(termEnv, "rxvt") ||
		os.Getenv("VTE_VERSION") != "":
		seq = fmt.Sprintf("\x1b]777;notify;%s;%s\x07", t, b)
	default:
		msg := t
		if b != "" {
			msg = t + ": " + b
		}
		seq = fmt.Sprintf("\x1b]9;%s\x07", msg)
	}
	return wrapMultiplexerPassthrough(seq)
}

func writeDesktopNotification(w io.Writer, title, body string) error {
	if w == nil {
		return nil
	}
	seq := encodeDesktopNotification(title, body)
	if seq == "" {
		return nil
	}
	_, err := io.WriteString(w, seq)
	return err
}

// forwardTerminalProgress emits host OSC 9;4 terminal progress sequences when
// the focused terminal pane changes progress state/value.
func (m *WorkbenchModel) forwardTerminalProgress(paneUID string, state uint8, value int) {
	if m == nil || m.opts.OSC52Writer == nil || paneUID != m.store.FocusedPaneUID || state > 4 {
		return
	}
	clamped := max(0, min(100, value))
	if state == m.lastProgressState && clamped == m.lastProgressValue {
		return
	}
	m.lastProgressState = state
	m.lastProgressValue = clamped
	seq := wrapMultiplexerPassthrough(fmt.Sprintf("\x1b]9;4;%d;%d\x07", state, clamped))
	_, _ = io.WriteString(m.opts.OSC52Writer, seq)
}

// clearTerminalProgressOnFocusChange clears any lingering host OSC 9;4 progress
// indicator when focus moves to another pane.
func (m *WorkbenchModel) clearTerminalProgressOnFocusChange() {
	if m == nil || m.opts.OSC52Writer == nil {
		return
	}
	if m.lastProgressState == 0 && m.lastProgressValue == 0 {
		return
	}
	m.lastProgressState = 0
	m.lastProgressValue = 0
	seq := wrapMultiplexerPassthrough("\x1b]9;4;0;0\x07")
	_, _ = io.WriteString(m.opts.OSC52Writer, seq)
}
