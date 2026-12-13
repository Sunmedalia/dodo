package tui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"dodo/internal/clipboard"
	"github.com/gdamore/tcell/v3"
)

type osc52Support uint8

const (
	osc52Unsupported osc52Support = iota
	osc52BestEffort               // live non-legacy TTY whose DA1 omitted capability 52
	osc52Confirmed                // screen.HasClipboard() == true (e.g. DA1 52)
)

func osc52CapabilityForScreen(scr tcell.Screen, term string) osc52Support {
	if scr == nil {
		return osc52Unsupported
	}
	if scr.HasClipboard() {
		return osc52Confirmed
	}
	if _, hasTTY := scr.Tty(); hasTTY && clipboard.SupportsOSC52(term) {
		return osc52BestEffort
	}
	return osc52Unsupported
}

func emitOSC52ToTarget(scr tcell.Screen, tty io.Writer, text string, support osc52Support, mux clipboard.Multiplexer) bool {
	if scr == nil || !clipboard.CanOSC52(text) || support == osc52Unsupported {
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
		// Emit both standard OSC 52 (for tmux `set-clipboard on`) and tmux DCS
		// passthrough (for `set-clipboard external` + `allow-passthrough on`),
		// even when tcell reports HasClipboard()==true.
		scr.SetClipboard([]byte(text))
		if w := resolveTTY(); w != nil {
			if seq := clipboard.EncodeOSC52Passthrough(text, mux); seq != "" {
				_, _ = w.Write([]byte(seq))
			}
		}
		return true
	case clipboard.MultiplexerScreen:
		// GNU screen drops raw OSC 52, so prefer chunked DCS passthrough even
		// when tcell reports HasClipboard()==true.
		if w := resolveTTY(); w != nil {
			if seq := clipboard.EncodeOSC52Passthrough(text, mux); seq != "" {
				if _, err := w.Write([]byte(seq)); err == nil {
					return true
				}
			}
		}
		if support == osc52Confirmed {
			scr.SetClipboard([]byte(text))
			return true
		}
		return false
	default:
		scr.SetClipboard([]byte(text))
		return true
	}
}

func (a *App) emitOSC52ForActiveClients(text string) (sent osc52Support, sshOnly bool) {
	canOSC52 := clipboard.CanOSC52(text)
	preferLocal := clipboard.PreferOSC52()
	if a.mirror != nil {
		var targets []*attachedClient
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				targets = []*attachedClient{c}
			}
		}
		if len(targets) == 0 {
			targets = a.mirror.clients
		}
		if len(targets) == 0 {
			return osc52Unsupported, clipboard.IsSSHSession()
		}
		allSSH := true
		for _, c := range targets {
			if c == nil || c.screen == nil {
				continue
			}
			isSSH := c.isSSH || clipboard.IsSSHSession()
			if !isSSH {
				allSSH = false
			}
			if !canOSC52 {
				continue
			}
			term := c.term
			if term == "" {
				term = os.Getenv("TERM")
			}
			sup := osc52CapabilityForScreen(c.screen, term)
			if sup == osc52Unsupported {
				continue
			}
			if !isSSH && !preferLocal {
				continue
			}
			var tty io.Writer
			if c.colorTTY != nil {
				tty = c.colorTTY
			}
			if emitOSC52ToTarget(c.screen, tty, text, sup, c.multiplexer) && sup > sent {
				sent = sup
			}
		}
		return sent, allSSH
	}

	isSSH := clipboard.IsSSHSession()
	if !canOSC52 || a.rawScreen == nil {
		return osc52Unsupported, isSSH
	}
	sup := osc52CapabilityForScreen(a.rawScreen, os.Getenv("TERM"))
	if sup == osc52Unsupported || (!isSSH && !preferLocal) {
		return osc52Unsupported, isSSH
	}
	var tty io.Writer
	if w, ok := a.colorSource.(io.Writer); ok {
		tty = w
	}
	mux := clipboard.DetectMultiplexer(os.Getenv)
	if emitOSC52ToTarget(a.rawScreen, tty, text, sup, mux) {
		return sup, isSSH
	}
	return osc52Unsupported, isSSH
}

// writeClipboard records text in the in-process clipboard, emits terminal OSC 52
// (including tmux/GNU screen DCS passthrough when applicable), writes to the host
// platform clipboard when running locally, and optionally shows a toast notice.
func (a *App) writeClipboard(text, label string) {
	if text == "" {
		return
	}
	a.clip.SetInternal(text)
	oscSent, sshSession := a.emitOSC52ForActiveClients(text)

	// In SSH sessions, do not invoke remote pbcopy/xclip/wl-copy on the server
	// host — it can stall up to 1s or pollute the remote machine's clipboard.
	systemOK := false
	if !sshSession {
		writeFn := a.clipWriteFn
		if writeFn == nil {
			writeFn = a.clip.Write
		}
		systemOK = writeFn(text)
	}

	if label == "" {
		return
	}
	lines := strings.Count(text, "\n") + 1
	detail := fmt.Sprintf("%d chars", len([]rune(text)))
	if lines > 1 {
		detail = fmt.Sprintf("%d lines", lines)
	}
	switch {
	case oscSent == osc52Confirmed && (sshSession || !systemOK):
		a.Toast(fmt.Sprintf("Copied %s (%s · terminal clipboard)", label, detail))
	case oscSent == osc52BestEffort && (sshSession || !systemOK):
		a.Toast(fmt.Sprintf("Copied %s (%s · terminal clipboard unconfirmed)", label, detail))
	case systemOK || oscSent != osc52Unsupported:
		a.Toast(fmt.Sprintf("Copied %s (%s)", label, detail))
	default:
		a.Toast(fmt.Sprintf("Copied %s (%s · internal only)", label, detail))
	}
}
