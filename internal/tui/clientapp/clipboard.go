package clientapp

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/gdamore/tcell/v3"
)

const (
	maxOSC52Bytes        = 100 * 1024
	defaultToastDuration = 3 * time.Second
)

// EncodeOSC52 returns an OSC 52 clipboard write sequence (\x1b]52;c;<base64>\x07)
// (wrapped in tmux DCS passthrough when TMUX is set). Returns "" if text is empty or oversized.
func EncodeOSC52(text string) string {
	if text == "" || len(text) > maxOSC52Bytes {
		return ""
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if strings.TrimSpace(os.Getenv("TMUX")) != "" {
		return "\x1bPtmux;\x1b\x1b]52;c;" + encoded + "\x07\x1b\\"
	}
	return "\x1b]52;c;" + encoded + "\x07"
}

// WriteOSC52 writes the OSC 52 clipboard escape sequence for text to w.
func WriteOSC52(w io.Writer, text string) error {
	if text == "" {
		return nil
	}
	seq := EncodeOSC52(text)
	if seq == "" {
		return fmt.Errorf("clipboard text exceeds %d bytes", maxOSC52Bytes)
	}
	if w == nil {
		return fmt.Errorf("clipboard writer unavailable")
	}
	_, err := io.WriteString(w, seq)
	return err
}

// statusController holds client-local error, toast expiration, and clipboard sinks.
// Protected by App.mu when embedded in App.
type statusController struct {
	lastErr       string
	toastText     string
	toastUntil    time.Time
	toastWake     chan struct{}
	clipboardCopy func(text string) error
	osc52Writer   io.Writer
}

func (s *statusController) setToast(view *LocalViewState, msg string) {
	if view != nil {
		view.StatusNotice = msg
	}
	s.toastText = msg
	if msg == "" {
		s.toastUntil = time.Time{}
	} else {
		s.toastUntil = time.Now().Add(defaultToastDuration)
	}
	s.signalToastWake()
}

func (s *statusController) setPersistentNotice(view *LocalViewState, msg string) {
	if view != nil {
		view.StatusNotice = msg
	}
	s.toastText = ""
	s.toastUntil = time.Time{}
	s.signalToastWake()
}

func (s *statusController) signalToastWake() {
	if s.toastWake != nil {
		select {
		case s.toastWake <- struct{}{}:
		default:
		}
	}
}

func (s *statusController) activeToast(viewNotice string, now time.Time) string {
	if viewNotice == "" {
		return ""
	}
	// Only expire notices that originated from setToast; direct or persistent
	// StatusNotice writes are never hidden by an older toastUntil timestamp.
	if !s.toastUntil.IsZero() && viewNotice == s.toastText && now.After(s.toastUntil) {
		return ""
	}
	return viewNotice
}

func (s *statusController) expireToast(view *LocalViewState, now time.Time) {
	if !s.toastUntil.IsZero() && !now.Before(s.toastUntil) {
		if view != nil && view.StatusNotice == s.toastText {
			view.StatusNotice = ""
		}
		s.toastText = ""
		s.toastUntil = time.Time{}
	}
}

func deliverClipboard(cb func(string) error, oscW io.Writer, scr tcell.Screen, text string) error {
	switch {
	case cb != nil:
		return cb(text)
	case oscW != nil:
		return WriteOSC52(oscW, text)
	case scr != nil:
		scr.SetClipboard([]byte(text))
		return nil
	default:
		return WriteOSC52(os.Stdout, text)
	}
}

// CopySelection copies the current search match, active review file/hunk,
// terminal active/selected line, or active agent turn via Options.ClipboardCopy
// or the built-in OSC 52 helper, and displays a brief status toast.
func (a *App) CopySelection() (string, error) {
	text, label := resolveCopyTarget(a)

	a.mu.RLock()
	cb := a.status.clipboardCopy
	oscW := a.status.osc52Writer
	scr := a.screen
	a.mu.RUnlock()

	if text == "" {
		a.mu.Lock()
		a.status.setToast(&a.view, "Nothing to copy")
		a.mu.Unlock()
		return "", nil
	}

	if err := deliverClipboard(cb, oscW, scr, text); err != nil {
		a.mu.Lock()
		a.status.lastErr = err.Error()
		a.status.setToast(&a.view, "Copy failed: "+err.Error())
		a.mu.Unlock()
		return "", err
	}
	a.mu.Lock()
	a.status.lastErr = ""
	a.status.setToast(&a.view, fmt.Sprintf("Copied %s (%d chars)", label, len([]rune(text))))
	a.mu.Unlock()
	return text, nil
}

func resolveCopyTarget(a *App) (string, string) {
	// 1. Active search match takes precedence.
	if m, ok := a.search.CurrentMatch(); ok {
		out := strings.TrimRight(m.Text, " ")
		if out == "" {
			out = m.Snippet
		}
		return out, "search match"
	}

	targetView, paneUID := activeSearchTarget(a)
	switch targetView {
	case ViewReview:
		return a.review.ExtractCopyText()
	case ViewTerminal:
		return a.terminal.ExtractCopyText(paneUID)
	case ViewAgent:
		a.mu.RLock()
		th := a.theme
		a.mu.RUnlock()
		return a.agent.ExtractCopyText(paneUID, th)
	}
	return "", ""
}
