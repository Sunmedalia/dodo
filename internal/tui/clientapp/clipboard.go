package clientapp

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dodo/internal/appport"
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

// CopySelection copies the current search match, active review file/hunk,
// terminal active/selected line, or active agent turn via Options.ClipboardCopy
// or the built-in OSC 52 helper, and displays a brief status toast.
func (a *App) CopySelection() (string, error) {
	a.mu.RLock()
	text, label := a.resolveCopyTargetLocked()
	cb := a.clipboardCopy
	oscW := a.osc52Writer
	scr := a.screen
	a.mu.RUnlock()

	if text == "" {
		a.mu.Lock()
		a.setToastLocked("Nothing to copy")
		a.mu.Unlock()
		return "", nil
	}

	var err error
	switch {
	case cb != nil:
		err = cb(text)
	case oscW != nil:
		err = WriteOSC52(oscW, text)
	case scr != nil:
		scr.SetClipboard([]byte(text))
	default:
		err = WriteOSC52(os.Stdout, text)
	}
	if err != nil {
		a.mu.Lock()
		a.lastErr = err.Error()
		a.setToastLocked("Copy failed: " + err.Error())
		a.mu.Unlock()
		return "", err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setToastLocked(fmt.Sprintf("Copied %s (%d chars)", label, len([]rune(text))))
	a.mu.Unlock()
	return text, nil
}

func (a *App) resolveCopyTargetLocked() (text string, label string) {
	// 1. Active search match takes precedence.
	if a.search.Active && a.search.Current >= 0 && a.search.Current < len(a.search.Matches) {
		m := a.search.Matches[a.search.Current]
		out := strings.TrimRight(m.Text, " ")
		if out == "" {
			out = m.Snippet
		}
		return out, "search match"
	}

	targetView := a.activeSearchViewLocked()
	switch targetView {
	case ViewReview:
		return a.extractActiveReviewCopyLocked()
	case ViewTerminal:
		return a.extractActiveTerminalLineLocked()
	case ViewAgent:
		return a.extractActiveAgentTurnLocked()
	}
	return "", ""
}

func (a *App) extractActiveReviewCopyLocked() (string, string) {
	fi := a.view.SelectedReviewIdx
	if fi < 0 || fi >= len(a.review.Files) {
		return "", ""
	}
	f := a.review.Files[fi]
	hi := a.view.SelectedHunkIdx
	if hi >= 0 && hi < len(f.Hunks) {
		h := f.Hunks[hi]
		exp := a.expandedHunks[reviewExpandKey(f.Path, f.Revision, hi)]
		var b strings.Builder
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n%s\n", f.RelPath, f.RelPath, h.Header)
		writeDiffLines := func(lines []appport.ReviewDiffLine) {
			for _, ln := range lines {
				prefix := " "
				switch ln.Kind {
				case "add":
					prefix = "+"
				case "del":
					prefix = "-"
				}
				b.WriteString(prefix)
				b.WriteString(ln.Text)
				b.WriteByte('\n')
			}
		}
		writeDiffLines(exp.Above)
		writeDiffLines(h.Lines)
		writeDiffLines(exp.Below)
		return strings.TrimRight(b.String(), "\n"), fmt.Sprintf("review hunk %s#%d", f.RelPath, hi+1)
	}
	if f.Diff != "" {
		return f.Diff, "review file " + f.RelPath
	}
	return f.RelPath, "review file " + f.RelPath
}

func (a *App) extractActiveTerminalLineLocked() (string, string) {
	paneUID := a.view.FocusedPaneUID
	term := a.terminal
	if paneUID != "" && a.terminals != nil {
		if cached, ok := a.terminals[paneUID]; ok {
			term = cached
		}
	}
	if len(term.Lines) == 0 {
		return "", ""
	}
	// 1. Explicitly selected terminal line (e.g. via Up/Down or search).
	if a.view.TermSelectedLine >= 0 && a.view.TermSelectedLine < len(term.Lines) {
		line := strings.TrimRight(stripANSI(term.Lines[a.view.TermSelectedLine]), " ")
		if line != "" {
			return line, "terminal line"
		}
	}
	// 2. Active cursor row when not scrolled up.
	if a.view.TermScrollOffset == 0 {
		viewportStart := 0
		if term.Height > 0 && len(term.Lines) > term.Height {
			viewportStart = len(term.Lines) - term.Height
		}
		curIdx := viewportStart + term.CursorY
		if curIdx >= 0 && curIdx < len(term.Lines) {
			if line := strings.TrimRight(stripANSI(term.Lines[curIdx]), " "); line != "" {
				return line, "terminal line"
			}
		}
	}
	// 3. Last non-empty visible line in current scroll viewport.
	bodyH := a.termBodyH
	if bodyH <= 0 {
		bodyH = len(term.Lines)
	}
	start := max(0, len(term.Lines)-bodyH-a.view.TermScrollOffset)
	end := min(len(term.Lines)-1, start+bodyH-1)
	for i := end; i >= start; i-- {
		if line := strings.TrimRight(stripANSI(term.Lines[i]), " "); line != "" {
			return line, "terminal line"
		}
	}
	return "", ""
}

func (a *App) extractActiveAgentTurnLocked() (string, string) {
	paneUID := a.view.FocusedPaneUID
	ag := a.agent
	if paneUID != "" && a.agents != nil {
		if cached, ok := a.agents[paneUID]; ok {
			ag = cached
		}
	}
	if len(ag.Items) == 0 {
		return "", ""
	}
	// If scrolled partway into a long transcript, copy the turn at the top of the viewport.
	if a.view.ScrollOffset > 0 {
		var expanded map[string]bool
		if st := a.paneStates[paneUID]; st != nil {
			expanded = st.ExpandedItems
		}
		w := a.agentRenderW
		if w <= 0 {
			w = 80
		}
		lines := a.buildAgentLinesLocked(ag, expanded, w)
		bodyH := max(1, a.agentBodyH)
		maxScroll := max(0, len(lines)-bodyH)
		if a.view.ScrollOffset < maxScroll && a.view.ScrollOffset < len(lines) {
			idx := lines[a.view.ScrollOffset].itemIdx
			if idx >= 0 && idx < len(ag.Items) {
				if txt := transcriptItemCopyText(ag.Items[idx]); txt != "" {
					return txt, "agent turn"
				}
			}
		}
	}
	// Otherwise prefer the latest assistant turn, falling back to the latest non-empty item.
	for i := len(ag.Items) - 1; i >= 0; i-- {
		if ag.Items[i].Kind == "assistant" {
			if txt := transcriptItemCopyText(ag.Items[i]); txt != "" {
				return txt, "agent turn"
			}
		}
	}
	for i := len(ag.Items) - 1; i >= 0; i-- {
		if txt := transcriptItemCopyText(ag.Items[i]); txt != "" {
			return txt, "agent turn"
		}
	}
	return "", ""
}

func transcriptItemCopyText(it appport.TranscriptItem) string {
	if strings.TrimSpace(it.Text) != "" {
		return it.Text
	}
	if strings.TrimSpace(it.Detail) != "" {
		return it.Detail
	}
	return strings.TrimSpace(it.Summary)
}

func (a *App) setToastLocked(msg string) {
	a.view.StatusNotice = msg
	a.toastText = msg
	if msg == "" {
		a.toastUntil = time.Time{}
	} else {
		a.toastUntil = time.Now().Add(defaultToastDuration)
	}
	if a.toastTimerWake != nil {
		select {
		case a.toastTimerWake <- struct{}{}:
		default:
		}
	}
}

func (a *App) setPersistentNoticeLocked(msg string) {
	a.view.StatusNotice = msg
	a.toastText = ""
	a.toastUntil = time.Time{}
	if a.toastTimerWake != nil {
		select {
		case a.toastTimerWake <- struct{}{}:
		default:
		}
	}
}

func (a *App) activeToastLocked(now time.Time) string {
	if a.view.StatusNotice == "" {
		return ""
	}
	// Only expire notices that originated from setToastLocked; direct or persistent
	// StatusNotice writes are never hidden by an older toastUntil timestamp.
	if !a.toastUntil.IsZero() && a.view.StatusNotice == a.toastText && now.After(a.toastUntil) {
		return ""
	}
	return a.view.StatusNotice
}
