package tui

import (
	"fmt"
	"io"
	"strings"

	"dodo/internal/clipboard"
	"github.com/gdamore/tcell/v3"
)

// writeOSC52 writes text to the host terminal clipboard via OSC 52 (using tmux or
// GNU screen DCS passthrough when inside a multiplexer). When broadcast is false
// in daemon mode, only the active client receives OSC 52; when broadcast is true
// (e.g. async child PTY OnClipboard callbacks), all attached clients receive it.
func (a *App) writeOSC52(text string, broadcast bool) bool {
	if !clipboard.CanOSC52(text) {
		return false
	}

	writeToScreen := func(scr tcell.Screen, tty io.Writer, termName string, mux clipboard.Multiplexer) bool {
		if scr == nil {
			return false
		}
		if mux != clipboard.MultiplexerNone {
			seq := clipboard.EncodeOSC52Passthrough(text, mux)
			if seq == "" {
				return false
			}
			if tty == nil {
				if rawTTY, ok := scr.Tty(); ok {
					tty = rawTTY
				}
			}
			if tty != nil {
				_, err := io.WriteString(tty, seq)
				return err == nil
			}
			// Fallback to direct OSC 52 if no TTY writer is exposed (e.g. SimulationScreen).
			scr.SetClipboard([]byte(text))
			return true
		}
		if !clipboard.SupportsOSC52(termName) {
			return false
		}
		scr.SetClipboard([]byte(text))
		return true
	}

	if a.mirror != nil {
		sent := false
		if !broadcast && a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				var w io.Writer
				if c.colorTTY != nil {
					w = c.colorTTY
				}
				return writeToScreen(c.screen, w, c.termName, c.multiplexer)
			}
		}
		for _, c := range a.mirror.clients {
			var w io.Writer
			if c.colorTTY != nil {
				w = c.colorTTY
			}
			if writeToScreen(c.screen, w, c.termName, c.multiplexer) {
				sent = true
			}
		}
		return sent
	}

	if a.rawScreen != nil {
		return writeToScreen(a.rawScreen, nil, a.localTerm, a.localMux)
	}
	return false
}

func (a *App) activeClientPrefersOSC52() bool {
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.isSSH || c.multiplexer != clipboard.MultiplexerNone
			}
		}
		for _, c := range a.mirror.clients {
			if c.isSSH || c.multiplexer != clipboard.MultiplexerNone {
				return true
			}
		}
	}
	return clipboard.PreferOSC52() || a.localMux != clipboard.MultiplexerNone
}

// copyToClipboard writes text to the internal clipboard, attempts native OS
// clipboard + OSC 52 (for SSH/multiplexers/fallback), and always reports an
// honest Toast reflecting whether an external clipboard actually succeeded.
func (a *App) copyToClipboard(text, label string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)

	osOK := false
	if !clipboard.IsSSHSession() {
		osOK = a.clip.Write(text)
	}
	oscOK := false
	if !osOK || a.activeClientPrefersOSC52() {
		oscOK = a.writeOSC52(text, false)
	}

	lines := strings.Count(text, "\n") + 1
	sizeDesc := fmt.Sprintf("%d chars", len([]rune(text)))
	if lines > 1 {
		sizeDesc = fmt.Sprintf("%d lines", lines)
	}
	switch {
	case osOK:
		a.Toast(fmt.Sprintf("Copied %s (%s)", label, sizeDesc))
	case oscOK:
		a.Toast(fmt.Sprintf("Copied %s via OSC 52 (%s)", label, sizeDesc))
	default:
		a.Toast(fmt.Sprintf("Copy to system clipboard failed — saved %s internally", label))
	}
}

// HandleTerminalClipboard syncs OSC 52 writes emitted by child PTY applications
// (e.g. vim, tmux, claude, pi with PI_CLIPBOARD_OSC52=1) to the OS clipboard
// and all attached host terminals.
func (a *App) HandleTerminalClipboard(text string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	if !clipboard.IsSSHSession() {
		_ = a.clip.Write(text)
	}
	_ = a.writeOSC52(text, true)
}
