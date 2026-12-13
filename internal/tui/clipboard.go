package tui

import (
	"fmt"
	"io"
	"strings"

	"dodo/internal/clipboard"
	"github.com/gdamore/tcell/v3"
)

// writeOSC52 writes text to the host terminal clipboard via OSC 52.
//   - Inside tmux: emits BOTH standard OSC 52 (for `set-clipboard on`) and tmux
//     DCS passthrough (for `allow-passthrough on`).
//   - Inside GNU screen: emits chunked DCS passthrough.
//   - Outside multiplexers: uses tcell's SetClipboard when DA1 advertised 52,
//     or writes standard OSC 52 directly to the underlying TTY when TERM
//     supports OSC 52 (avoiding tcell's silent no-op on non-DA1-52 terminals).
func (a *App) writeOSC52(text string, broadcast bool) bool {
	if !clipboard.CanOSC52(text) {
		return false
	}

	writeToScreen := func(scr tcell.Screen, tty io.Writer, termName string, mux clipboard.Multiplexer) bool {
		if scr == nil {
			return false
		}
		resolveTTY := func() io.Writer {
			if tty != nil {
				return tty
			}
			if rawTTY, ok := scr.Tty(); ok {
				return rawTTY
			}
			return nil
		}

		switch mux {
		case clipboard.MultiplexerTmux:
			std := clipboard.EncodeOSC52(text)
			dcs := clipboard.EncodeOSC52Passthrough(text, clipboard.MultiplexerTmux)
			if w := resolveTTY(); w != nil {
				// Emit standard OSC 52 (tmux set-clipboard) + DCS passthrough (allow-passthrough).
				_, err := io.WriteString(w, std+dcs)
				return err == nil
			}
			if scr.HasClipboard() {
				scr.SetClipboard([]byte(text))
				return true
			}
			return false

		case clipboard.MultiplexerScreen:
			dcs := clipboard.EncodeOSC52Passthrough(text, clipboard.MultiplexerScreen)
			if dcs == "" {
				return false
			}
			if w := resolveTTY(); w != nil {
				_, err := io.WriteString(w, dcs)
				return err == nil
			}
			if scr.HasClipboard() {
				scr.SetClipboard([]byte(text))
				return true
			}
			return false

		default:
			if !clipboard.SupportsOSC52(termName) {
				return false
			}
			if scr.HasClipboard() {
				scr.SetClipboard([]byte(text))
				return true
			}
			if w := resolveTTY(); w != nil {
				_, err := io.WriteString(w, clipboard.EncodeOSC52(text))
				return err == nil
			}
			return false
		}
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

func (a *App) activeClientIsSSH() bool {
	if a.mirror != nil {
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				return c.isSSH
			}
		}
		return a.allClientsSSH()
	}
	return clipboard.IsSSHSession()
}

func (a *App) allClientsSSH() bool {
	if a.mirror != nil {
		if len(a.mirror.clients) == 0 {
			return clipboard.IsSSHSession()
		}
		for _, c := range a.mirror.clients {
			if !c.isSSH {
				return false
			}
		}
		return true
	}
	return clipboard.IsSSHSession()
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
		return false
	}
	return clipboard.PreferOSC52() || a.localMux != clipboard.MultiplexerNone
}

func formatCopySize(text string) string {
	lines := strings.Count(text, "\n") + 1
	if lines > 1 {
		return fmt.Sprintf("%d lines", lines)
	}
	return fmt.Sprintf("%d chars", len([]rune(text)))
}

func (a *App) toastCopyResult(label, sizeDesc string, osOK, oscOK bool) {
	switch {
	case osOK:
		a.Toast(fmt.Sprintf("Copied %s (%s)", label, sizeDesc))
	case oscOK:
		a.Toast(fmt.Sprintf("Copied %s via OSC 52 (%s)", label, sizeDesc))
	default:
		a.Toast(fmt.Sprintf("Copy to system clipboard failed — saved %s internally", label))
	}
}

// copyToClipboard saves text to the internal clipboard, attempts native OS
// clipboard (asynchronously when the UI loop is running so helper timeouts never
// stall input/rendering) + OSC 52, and always reports an honest Toast.
func (a *App) copyToClipboard(text, label string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	sizeDesc := formatCopySize(text)

	isSSH := a.activeClientIsSSH()
	preferOSC := a.activeClientPrefersOSC52()

	if isSSH {
		oscOK := a.writeOSC52(text, false)
		a.toastCopyResult(label, sizeDesc, false, oscOK)
		return
	}

	oscSent := false
	if preferOSC {
		oscSent = a.writeOSC52(text, false)
	}

	if a.loopRunning.Load() {
		clientID := a.activeClientID
		go func() {
			osOK := a.clip.Write(text)
			a.Post(func() {
				oscOK := oscSent
				if !osOK && !oscOK {
					prevID := a.activeClientID
					a.activeClientID = clientID
					oscOK = a.writeOSC52(text, false)
					a.activeClientID = prevID
				}
				a.toastCopyResult(label, sizeDesc, osOK, oscOK)
			})
		}()
		return
	}

	osOK := a.clip.Write(text)
	oscOK := oscSent
	if !osOK && !oscOK {
		oscOK = a.writeOSC52(text, false)
	}
	a.toastCopyResult(label, sizeDesc, osOK, oscOK)
}

// HandleTerminalClipboard syncs OSC 52 writes emitted by child PTY applications
// (e.g. vim, tmux, claude, pi with PI_CLIPBOARD_OSC52=1) to attached host
// terminals and asynchronously to the local OS clipboard when a local client is attached.
func (a *App) HandleTerminalClipboard(text string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	_ = a.writeOSC52(text, true)
	if !a.allClientsSSH() {
		if a.loopRunning.Load() {
			go func() { _ = a.clip.Write(text) }()
		} else {
			_ = a.clip.Write(text)
		}
	}
}
