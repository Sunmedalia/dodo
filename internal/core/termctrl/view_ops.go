package termctrl

import (
	"time"

	"dodo/internal/core/layout"
	"dodo/internal/terminal"
)

// HeaderSnapshot captures thread-safe display metadata for a terminal tab's
// pane header and status badges under VTMu.
type HeaderSnapshot struct {
	Title       string
	CustomTitle bool
	Exited      bool
	ExitCode    int
	ExitErr     error
	Scroll      int
	UnreadAlert bool
}

// RenderRequest carries the caller's cached viewport state so RenderFrame
// can skip VT grid snapshotting on idle cache hits under a single VTMu lock.
type RenderRequest struct {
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

// RenderResult is the lock-safe output of Tab.RenderFrame.
type RenderResult struct {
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

// RenderSessionFrameLocked drains bounded PTY output and either confirms a
// cache hit or captures a lock-free ViewportSnapshot. Caller holds VTMu.
func RenderSessionFrameLocked(
	sess *terminal.Session,
	startingAt time.Time,
	exitErr error,
	scroll *int,
	req RenderRequest,
	cellsBuf []terminal.SnapshotCell,
) RenderResult {
	if sess == nil {
		return RenderResult{
			HasSession: false,
			StartingAt: startingAt,
			ExitErr:    exitErr,
		}
	}

	drained, more := DrainSessionOutputLocked(sess, req.DrainBytes)
	curSeq := sess.CurrentFeedSeq()
	tok := any(sess)

	clampedScroll := *scroll
	if req.SessionToken == tok && req.FeedSeq == curSeq && clampedScroll > req.CachedSBLen {
		clampedScroll = req.CachedSBLen
		*scroll = clampedScroll
	}
	if !req.CopyActive && req.CacheValid &&
		req.SessionToken == tok &&
		req.FeedSeq == curSeq &&
		req.CachedScroll == clampedScroll {
		return RenderResult{
			HasSession:    true,
			Drained:       drained,
			MoreOutput:    more,
			CacheHit:      true,
			SessionToken:  tok,
			Scroll:        clampedScroll,
			ScrollbackLen: req.CachedSBLen,
		}
	}

	snap, newScroll := sess.SnapshotViewport(req.Width, req.Height, *scroll, !req.CopyActive, cellsBuf)
	*scroll = newScroll
	return RenderResult{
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

// ScrollSessionLocked adjusts *scroll by delta lines (+up into history, -down
// toward live bottom), clamping to [0, ScrollbackLen]. Caller holds VTMu.
func ScrollSessionLocked(sess *terminal.Session, scroll *int, delta int, respectAltScreen bool) bool {
	if sess == nil {
		return false
	}
	if respectAltScreen && sess.AltScreen {
		return false
	}
	sbLen := sess.ScrollbackLen()
	*scroll = max(0, min(sbLen, *scroll+delta))
	return true
}

// HandleSessionWheelLocked processes a mouse wheel event for sess. Caller holds VTMu.
func HandleSessionWheelLocked(
	sess *terminal.Session,
	scroll *int,
	relX, relY, delta int,
	dir terminal.WheelDirection,
	mods terminal.MouseMod,
	shiftHeld, inContent bool,
) {
	if sess == nil {
		return
	}
	if !shiftHeld && inContent && sess.ForwardWheel(relX, relY, dir, mods) {
		return
	}
	if sess.AltScreen {
		sess.SendAltScroll(delta)
		return
	}
	if delta != 0 {
		sbLen := sess.ScrollbackLen()
		*scroll = max(0, min(sbLen, *scroll-delta))
	}
}

// ForwardSessionMouseLocked forwards button/drag/hover events to sess when
// DEC mouse reporting is enabled. Caller holds VTMu.
func ForwardSessionMouseLocked(
	sess *terminal.Session,
	exited bool,
	relX, relY int,
	btns, prevBtns terminal.MouseButtons,
	mods terminal.MouseMod,
) bool {
	if exited || sess == nil {
		return false
	}
	return sess.ForwardMouse(relX, relY, btns, prevBtns, mods)
}

// SessionHyperlinkAtLocked returns any OSC 8 hyperlink URL at viewport-relative
// (col, row). Caller holds VTMu.
func SessionHyperlinkAtLocked(sess *terminal.Session, scroll, col, row int) string {
	if sess == nil {
		return ""
	}
	sbLen := sess.ScrollbackLen()
	return sess.AbsCellHyperlink(sbLen, sbLen-scroll+row, col)
}

// FocusSessionLocked delivers DEC ?1004 Focus if sess matches token (or token is nil).
// Caller holds VTMu.
func FocusSessionLocked(sess *terminal.Session, token any) {
	if sess != nil && (token == nil || any(sess) == token) {
		sess.Focus()
	}
}

// BlurSessionLocked delivers DEC ?1004 Blur if sess matches token (or token is nil).
// Caller holds VTMu.
func BlurSessionLocked(sess *terminal.Session, token any) {
	if sess != nil && (token == nil || any(sess) == token) {
		sess.Blur()
	}
}

// ExtractSessionViewportSelectionLocked extracts drag-selected text from the
// visible viewport rectangle (rx, ry, rw, rh) with ordered screen coordinates.
// Caller holds VTMu.
func ExtractSessionViewportSelectionLocked(
	sess *terminal.Session,
	rx, ry, rw, rh, sx, sy, ex, ey, scroll int,
) (string, bool) {
	if sess == nil {
		return "", false
	}
	return sess.ExtractViewportSelection(rx, ry, rw, rh, sx, sy, ex, ey, scroll)
}

// ClearUnreadAlert clears the tab's unread alert indicator atomically.
func (t *Tab) ClearUnreadAlert() {
	if t == nil {
		return
	}
	t.UnreadAlert.Store(false)
}

// ViewHeaderSnapshot returns a lock-safe snapshot of tab header/badge state.
// When clearUnread is true, the unread alert indicator is cleared atomically.
func (t *Tab) ViewHeaderSnapshot(clearUnread bool) HeaderSnapshot {
	if t == nil {
		return HeaderSnapshot{Exited: true}
	}
	if clearUnread {
		t.UnreadAlert.Store(false)
	}
	t.VTMu.Lock()
	snap := HeaderSnapshot{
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
func (t *Tab) IsDead() bool {
	if t == nil {
		return true
	}
	t.VTMu.Lock()
	dead := t.Exited || (t.Session == nil && t.startingAt.IsZero())
	t.VTMu.Unlock()
	return dead
}

// HasLiveSession reports whether the terminal tab has a non-exited live session.
func (t *Tab) HasLiveSession() bool {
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
func (t *Tab) LiveSessionToken() any {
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
func (t *Tab) ResetScroll() {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Scroll = 0
	t.VTMu.Unlock()
}

// DrainPendingOutput drains up to maxBytes of buffered PTY output if pending,
// holding VTMu strictly inside termctrl.
func (t *Tab) DrainPendingOutput(maxBytes int) (drained int, more bool) {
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
func (t *Tab) RenderFrame(req RenderRequest, cellsBuf []terminal.SnapshotCell) RenderResult {
	if t == nil {
		return RenderResult{}
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return RenderSessionFrameLocked(t.Session, t.startingAt, t.ExitErr, &t.Scroll, req, cellsBuf)
}

// SendKey resets scrollback to live bottom and forwards key to the PTY (or
// buffers it during startup). Returns false when dead or input buffer overflows.
func (t *Tab) SendKey(key terminal.Key) bool {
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
func (t *Tab) SendPaste(text string) bool {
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
// toward live bottom), clamping to [0, ScrollbackLen].
func (t *Tab) ScrollBy(delta int, respectAltScreen bool) bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return ScrollSessionLocked(t.Session, &t.Scroll, delta, respectAltScreen)
}

// HandleWheel processes a mouse wheel event for this terminal tab under VTMu.
func (t *Tab) HandleWheel(relX, relY, delta int, dir terminal.WheelDirection, mods terminal.MouseMod, shiftHeld, inContent bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	HandleSessionWheelLocked(t.Session, &t.Scroll, relX, relY, delta, dir, mods, shiftHeld, inContent)
}

// ForwardMouse forwards button/drag/hover events to the PTY when DEC mouse
// reporting is enabled.
func (t *Tab) ForwardMouse(relX, relY int, btns, prevBtns terminal.MouseButtons, mods terminal.MouseMod) bool {
	if t == nil {
		return false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return ForwardSessionMouseLocked(t.Session, t.Exited, relX, relY, btns, prevBtns, mods)
}

// HyperlinkAt returns any OSC 8 hyperlink URL at viewport-relative (col, row).
func (t *Tab) HyperlinkAt(col, row int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return SessionHyperlinkAtLocked(t.Session, t.Scroll, col, row)
}

// FocusSession delivers DEC ?1004 Focus if the tab's live session matches token
// (or token is nil).
func (t *Tab) FocusSession(token any) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	FocusSessionLocked(t.Session, token)
	t.VTMu.Unlock()
}

// BlurSession delivers DEC ?1004 Blur if the tab's live session matches token
// (or token is nil).
func (t *Tab) BlurSession(token any) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	BlurSessionLocked(t.Session, token)
	t.VTMu.Unlock()
}

// ExtractViewportSelectionRect extracts drag-selected text from the visible
// viewport rectangle (x, y, w, h) with ordered screen coordinates.
func (t *Tab) ExtractViewportSelectionRect(x, y, w, h, sx, sy, ex, ey int) (string, bool) {
	if t == nil {
		return "", false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return ExtractSessionViewportSelectionLocked(t.Session, x, y, w, h, sx, sy, ex, ey, t.Scroll)
}

// ExtractViewportSelection extracts drag-selected text from the visible
// viewport rectangle r with ordered screen coordinates (sx, sy) -> (ex, ey).
func (t *Tab) ExtractViewportSelection(r layout.Rect, sx, sy, ex, ey int) (string, bool) {
	return t.ExtractViewportSelectionRect(r.X, r.Y, r.W, r.H, sx, sy, ex, ey)
}
