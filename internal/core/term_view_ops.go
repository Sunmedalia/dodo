package core

import (
	"time"

	"dodo/internal/terminal"
)

// TermHeaderSnapshot captures thread-safe display metadata for a terminal tab's
// pane header and status badges under VTMu.
type TermHeaderSnapshot struct {
	Title       string
	CustomTitle bool
	Exited      bool
	ExitCode    int
	ExitErr     error
	Scroll      int
	UnreadAlert bool
}

// TermRenderRequest carries the caller's cached viewport state so RenderFrame
// can skip VT grid snapshotting on idle cache hits under a single VTMu lock.
type TermRenderRequest struct {
	Width        int
	Height       int
	DrainBytes   int
	CopyActive   bool
	CacheValid   bool
	SessionToken any
	FeedSeq      uint64
	CachedScroll int
	CachedSBLen  int
}

// TermRenderResult is the lock-safe output of TerminalTab.RenderFrame.
type TermRenderResult struct {
	HasSession    bool
	StartingAt    time.Time
	ExitErr       error
	Drained       int
	MoreOutput    bool
	CacheHit      bool
	SessionToken  any
	Scroll        int
	ScrollbackLen int
	Snapshot      terminal.ViewportSnapshot
}

// ViewHeaderSnapshot returns a lock-safe snapshot of tab header/badge state.
// When clearUnread is true, the unread alert indicator is cleared atomically.
func (t *TerminalTab) ViewHeaderSnapshot(clearUnread bool) TermHeaderSnapshot {
	if t == nil {
		return TermHeaderSnapshot{Exited: true}
	}
	if clearUnread {
		t.UnreadAlert.Store(false)
	}
	t.VTMu.Lock()
	snap := TermHeaderSnapshot{
		Title:       t.Title,
		CustomTitle: t.CustomTitle,
		Exited:      t.Exited,
		ExitCode:    t.ExitCode,
		ExitErr:     t.ExitErr,
		Scroll:      t.Scroll,
		UnreadAlert: t.UnreadAlert.Load(),
	}
	t.VTMu.Unlock()
	return snap
}

// IsDead reports whether the terminal tab has exited or has neither an active
// session nor an in-flight startup.
func (t *TerminalTab) IsDead() bool {
	if t == nil {
		return true
	}
	t.VTMu.Lock()
	dead := t.Exited || (t.Session == nil && t.startingAt.IsZero())
	t.VTMu.Unlock()
	return dead
}

// HasLiveSession reports whether the terminal tab has a non-exited live session.
func (t *TerminalTab) HasLiveSession() bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	live := !t.Exited && t.Session != nil
	t.VTMu.Unlock()
	return live
}

// LiveSessionToken returns an opaque comparable identity token for the tab's
// live session, or nil when exited or not yet started.
func (t *TerminalTab) LiveSessionToken() any {
	if t == nil {
		return nil
	}
	t.VTMu.Lock()
	var tok any
	if !t.Exited && t.Session != nil {
		tok = t.Session
	}
	t.VTMu.Unlock()
	return tok
}

// ResetScroll returns the viewport scrollback offset to the live bottom under VTMu.
func (t *TerminalTab) ResetScroll() {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Scroll = 0
	t.VTMu.Unlock()
}

// DrainPendingOutput drains up to maxBytes of buffered PTY output if pending,
// holding VTMu strictly inside core.
func (t *TerminalTab) DrainPendingOutput(maxBytes int) (drained int, more bool) {
	if t == nil {
		return 0, false
	}
	t.VTMu.Lock()
	if t.Session != nil && t.Session.HasPendingOutput() {
		drained, more = t.DrainOutputLocked(maxBytes)
	}
	t.VTMu.Unlock()
	return drained, more
}

// RenderFrame drains bounded PTY output and either confirms a cache hit or
// captures a lock-free ViewportSnapshot under a single VTMu acquisition.
func (t *TerminalTab) RenderFrame(req TermRenderRequest, cellsBuf []terminal.SnapshotCell) TermRenderResult {
	if t == nil {
		return TermRenderResult{}
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()

	if t.Session == nil {
		return TermRenderResult{
			HasSession: false,
			StartingAt: t.startingAt,
			ExitErr:    t.ExitErr,
		}
	}

	drained, more := t.DrainOutputLocked(req.DrainBytes)
	curSeq := t.Session.CurrentFeedSeq()
	tok := any(t.Session)

	clampedScroll := t.Scroll
	if req.SessionToken == tok && req.FeedSeq == curSeq && clampedScroll > req.CachedSBLen {
		clampedScroll = req.CachedSBLen
		t.Scroll = clampedScroll
	}
	if !req.CopyActive && req.CacheValid &&
		req.SessionToken == tok &&
		req.FeedSeq == curSeq &&
		req.CachedScroll == clampedScroll {
		return TermRenderResult{
			HasSession:    true,
			Drained:       drained,
			MoreOutput:    more,
			CacheHit:      true,
			SessionToken:  tok,
			Scroll:        clampedScroll,
			ScrollbackLen: req.CachedSBLen,
		}
	}

	snap, newScroll := t.Session.SnapshotViewport(req.Width, req.Height, t.Scroll, !req.CopyActive, cellsBuf)
	t.Scroll = newScroll
	return TermRenderResult{
		HasSession:    true,
		Drained:       drained,
		MoreOutput:    more,
		CacheHit:      false,
		SessionToken:  tok,
		Scroll:        newScroll,
		ScrollbackLen: snap.ScrollbackLen,
		Snapshot:      snap,
	}
}

// SendKey resets scrollback to live bottom and forwards key to the PTY (or
// buffers it during startup). Returns false when dead or input buffer overflows.
func (t *TerminalTab) SendKey(key terminal.Key) bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Exited || (t.Session == nil && t.startingAt.IsZero()) {
		return false
	}
	t.Scroll = 0
	return t.SendInputLocked(key, "")
}

// SendPaste resets scrollback to live bottom and forwards pasted text to the PTY.
func (t *TerminalTab) SendPaste(text string) bool {
	if t == nil || text == "" {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Exited {
		return false
	}
	t.Scroll = 0
	return t.SendInputLocked(terminal.Key{}, text)
}

// ScrollBy adjusts the scrollback offset by delta lines (+up into history, -down
// toward live bottom), clamping to [0, ScrollbackLen]. When respectAltScreen is
// true, scrolling is skipped while alternate screen is active.
func (t *TerminalTab) ScrollBy(delta int, respectAltScreen bool) bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return false
	}
	if respectAltScreen && t.Session.AltScreen {
		return false
	}
	sbLen := t.Session.ScrollbackLen()
	t.Scroll = max(0, min(sbLen, t.Scroll+delta))
	return true
}

// HandleWheel processes a mouse wheel event for this terminal tab under VTMu:
// forwarding to PTY mouse reporting when enabled, translating to Up/Down keys
// for DEC ?1007 AltScroll, or scrolling scrollback history.
func (t *TerminalTab) HandleWheel(relX, relY, delta int, dir terminal.WheelDirection, mods terminal.MouseMod, shiftHeld, inContent bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return
	}
	if !shiftHeld && inContent && t.Session.ForwardWheel(relX, relY, dir, mods) {
		return
	}
	if t.Session.AltScreen {
		t.Session.SendAltScroll(delta)
		return
	}
	if delta != 0 {
		sbLen := t.Session.ScrollbackLen()
		t.Scroll = max(0, min(sbLen, t.Scroll-delta))
	}
}

// ForwardMouse forwards button/drag/hover events to the PTY when DEC mouse
// reporting is enabled.
func (t *TerminalTab) ForwardMouse(relX, relY int, btns, prevBtns terminal.MouseButtons, mods terminal.MouseMod) bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Exited || t.Session == nil {
		return false
	}
	return t.Session.ForwardMouse(relX, relY, btns, prevBtns, mods)
}

// HyperlinkAt returns any OSC 8 hyperlink URL at viewport-relative (col, row).
func (t *TerminalTab) HyperlinkAt(col, row int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return ""
	}
	sbLen := t.Session.ScrollbackLen()
	return t.Session.AbsCellHyperlink(sbLen, sbLen-t.Scroll+row, col)
}

// FocusSession delivers DEC ?1004 Focus if the tab's live session matches token
// (or token is nil).
func (t *TerminalTab) FocusSession(token any) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	if t.Session != nil && (token == nil || any(t.Session) == token) {
		t.Session.Focus()
	}
	t.VTMu.Unlock()
}

// BlurSession delivers DEC ?1004 Blur if the tab's live session matches token
// (or token is nil).
func (t *TerminalTab) BlurSession(token any) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	if t.Session != nil && (token == nil || any(t.Session) == token) {
		t.Session.Blur()
	}
	t.VTMu.Unlock()
}

// ExtractViewportSelection extracts drag-selected text from the visible
// viewport rectangle r with ordered screen coordinates (sx, sy) -> (ex, ey).
func (t *TerminalTab) ExtractViewportSelection(r Rect, sx, sy, ex, ey int) (string, bool) {
	if t == nil {
		return "", false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return "", false
	}
	return t.Session.ExtractViewportSelection(r.X, r.Y, r.W, r.H, sx, sy, ex, ey, t.Scroll)
}
