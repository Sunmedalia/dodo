package tui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"dodo/internal/clipboard"
)

type desktopNotifyProtocol uint8

const (
	notifyOSC777 desktopNotifyProtocol = iota // VTE, rxvt, Foot, generic fallback
	notifyOSC9                                // cmux, iTerm2, WezTerm, Windows Terminal / ConEmu
	notifyOSC99                               // Kitty, Ghostty
)

// detectDesktopNotifyProtocol selects the best terminal desktop notification
// escape protocol (OSC 99, OSC 9, or OSC 777) for the target terminal.
func detectDesktopNotifyProtocol(termName string, env map[string]string) desktopNotifyProtocol {
	lookup := func(k string) string {
		if env != nil {
			return strings.TrimSpace(env[k])
		}
		return strings.TrimSpace(os.Getenv(k))
	}
	termLow := strings.ToLower(strings.TrimSpace(termName))
	if termLow == "" {
		termLow = strings.ToLower(lookup("TERM"))
	}
	progLow := strings.ToLower(lookup("TERM_PROGRAM"))

	if lookup("KITTY_WINDOW_ID") != "" ||
		strings.Contains(termLow, "kitty") ||
		strings.Contains(progLow, "kitty") {
		return notifyOSC99
	}
	if lookup("GHOSTTY_RESOURCES_DIR") != "" ||
		strings.Contains(termLow, "ghostty") ||
		strings.Contains(progLow, "ghostty") {
		// Ghostty stably supports OSC 777 across 1.0-1.2+ (OSC 99 support in 1.0-1.1 is partial).
		return notifyOSC777
	}
	if lookup("CMUX_SURFACE_ID") != "" ||
		lookup("ITERM_SESSION_ID") != "" ||
		lookup("WEZTERM_EXECUTABLE") != "" ||
		lookup("WT_SESSION") != "" ||
		strings.Contains(progLow, "cmux") ||
		strings.Contains(progLow, "iterm") ||
		strings.Contains(progLow, "wezterm") ||
		strings.Contains(termLow, "wezterm") {
		return notifyOSC9
	}
	return notifyOSC777
}

// sanitizeNotifyText strips all C0/C1 control sequences and protocol delimiters
// so untrusted agent titles/messages can never inject terminal escape sequences.
func sanitizeNotifyText(s string, maxRunes int) string {
	var b strings.Builder
	b.Grow(min(len(s), maxRunes*2))
	count := 0
	prevSpace := false
	for _, r := range s {
		if r == '\r' || r == '\n' || r == '\t' {
			r = ' '
		}
		// Strip C0, DEL, and C1 control ranges (ESC, BEL, ST, etc.).
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || !unicode.IsPrint(r) {
			continue
		}
		// Semicolon is a parameter separator in OSC 777 / OSC 99.
		if r == ';' {
			r = ':'
		}
		if r == ' ' {
			if prevSpace || count == 0 {
				continue
			}
			prevSpace = true
		} else {
			prevSpace = false
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

const screenNotifyDCSChunkSize = 252

// encodeDesktopNotification formats an OSC 99, OSC 9, or OSC 777 notification
// and wraps it in tmux or GNU screen DCS passthrough when inside a multiplexer.
func encodeDesktopNotification(proto desktopNotifyProtocol, title, body string, mux clipboard.Multiplexer) string {
	t := sanitizeNotifyText(title, 64)
	b := sanitizeNotifyText(body, 180)
	if t == "" && b == "" {
		return ""
	}
	if t == "" {
		t = "dodo"
	}
	// Inside GNU screen DCS passthrough (\x1bP...\x1b\\), an inner ST (\x1b\\)
	// would prematurely close the outer DCS wrapper and corrupt terminal state.
	// Use BEL (\x07) to terminate inner OSC sequences under GNU screen.
	termSeq := "\x1b\\"
	if mux == clipboard.MultiplexerScreen {
		termSeq = "\x07"
	}
	var seq string
	switch proto {
	case notifyOSC99:
		if b != "" {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=0:p=title;%s%s\x1b]99;i=dodo:d=1:p=body;%s%s", t, termSeq, b, termSeq)
		} else {
			seq = fmt.Sprintf("\x1b]99;i=dodo:d=1:p=title;%s%s", t, termSeq)
		}
	case notifyOSC9:
		msg := t
		if b != "" {
			msg = t + ": " + b
		}
		seq = fmt.Sprintf("\x1b]9;%s\x07", msg)
	default: // notifyOSC777
		seq = fmt.Sprintf("\x1b]777;notify;%s;%s%s", t, b, termSeq)
	}
	return wrapMultiplexerPassthrough(seq, mux)
}

func wrapMultiplexerPassthrough(seq string, mux clipboard.Multiplexer) string {
	if seq == "" {
		return ""
	}
	switch mux {
	case clipboard.MultiplexerTmux:
		return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
	case clipboard.MultiplexerScreen:
		// GNU screen 4.0.3 enforces MAXSTR=256 on DCS strings; chunk bodies to <=252 bytes
		// (aligned with clipboard.EncodeOSC52Passthrough). Never end a chunk on a bare ESC
		// byte (\x1b), which would merge with the closing \x1b\\ terminator.
		var out strings.Builder
		out.Grow(len(seq) + (len(seq)/screenNotifyDCSChunkSize+1)*4)
		for i := 0; i < len(seq); {
			end := min(i+screenNotifyDCSChunkSize, len(seq))
			if end < len(seq) && end-i > 1 && seq[end-1] == '\x1b' {
				end--
			}
			out.WriteString("\x1bP")
			out.WriteString(seq[i:end])
			out.WriteString("\x1b\\")
			i = end
		}
		return out.String()
	default:
		return seq
	}
}

func (a *App) emitDesktopNotification(title, body string) {
	mode := a.cfg.EffectiveDesktopNotifications()
	if mode == "off" {
		return
	}
	if a.notifyWriter != nil {
		proto := detectDesktopNotifyProtocol("", nil)
		mux := clipboard.DetectMultiplexer(os.Getenv)
		if seq := encodeDesktopNotification(proto, title, body, mux); seq != "" {
			_, _ = io.WriteString(a.notifyWriter, seq)
		}
		return
	}
	if a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c == nil || c.screen == nil {
				continue
			}
			termName, _ := c.screen.Terminal()
			if termName == "" {
				termName = c.term
			}
			proto := detectDesktopNotifyProtocol(termName, c.clientEnv)
			mux := c.multiplexer
			if mux == clipboard.MultiplexerNone && c.clientEnv != nil {
				mux = clipboard.DetectMultiplexer(func(k string) string { return c.clientEnv[k] })
			}
			seq := encodeDesktopNotification(proto, title, body, mux)
			if seq == "" {
				continue
			}
			var w io.Writer
			if c.colorTTY != nil {
				w = c.colorTTY
			} else if tty, ok := c.screen.Tty(); ok {
				w = tty
			}
			if w != nil {
				_, _ = io.WriteString(w, seq)
			} else {
				c.screen.ShowNotification(sanitizeNotifyText(title, 64), sanitizeNotifyText(body, 180))
			}
		}
		return
	}
	if a.rawScreen != nil {
		termName, _ := a.rawScreen.Terminal()
		if termName == "" {
			termName = a.resolveLocalTerm()
		}
		proto := detectDesktopNotifyProtocol(termName, nil)
		mux := a.resolveLocalMux()
		seq := encodeDesktopNotification(proto, title, body, mux)
		if seq == "" {
			return
		}
		var w io.Writer
		if cw, ok := a.colorSource.(io.Writer); ok {
			w = cw
		} else if tty, ok := a.rawScreen.Tty(); ok {
			w = tty
		}
		if w != nil {
			_, _ = io.WriteString(w, seq)
		} else {
			a.rawScreen.ShowNotification(sanitizeNotifyText(title, 64), sanitizeNotifyText(body, 180))
		}
	}
}
