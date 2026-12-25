package core

import (
	"regexp"
	"time"
	"unicode"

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

// TermCopyState snapshots terminal geometry, scroll offset, and OSC 133 prompt
// row markers under VTMu for Copy Mode navigation.
type TermCopyState struct {
	SBLen      int
	Width      int
	Height     int
	CursorX    int
	CursorY    int
	Scroll     int
	PromptRows []int
}

// TermCopyWordMotion identifies a Vi-style line/word cursor motion inside Copy Mode.
type TermCopyWordMotion uint8

const (
	TermCopyLineFirstNonBlank TermCopyWordMotion = iota // ^
	TermCopyLineEnd                                     // $
	TermCopyWordForward                                 // w
	TermCopyWordBackward                                // b
	TermCopyWordEnd                                     // e
)

// TermSearchMatch identifies one regex match span in absolute terminal rows.
type TermSearchMatch struct {
	AbsRow   int
	StartCol int
	EndCol   int
}

// TermCopySearchResult holds the outcome of a Copy Mode regex search performed
// atomically under VTMu.
type TermCopySearchResult struct {
	HasSession   bool
	Matches      []TermSearchMatch
	MatchIdx     int
	RegexErr     string
	CursorAbsRow int
	CursorCol    int
	Scroll       int
}

// TermHintsSnapshot holds visible rows, OSC 8 links, and resolved CWD captured
// for Quick-Hint URL/file scanning outside VTMu.
type TermHintsSnapshot struct {
	CWD  string
	Rows []terminal.HintSnapshotRow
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

// CopyModeState snapshots scrollback geometry, scroll offset, cursor, and OSC
// 133 prompt rows under VTMu.
func (t *TerminalTab) CopyModeState() (TermCopyState, bool) {
	if t == nil {
		return TermCopyState{}, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return TermCopyState{}, false
	}
	sbLen, vtW, vtH, curX, curY := t.Session.VTGeometry()
	return TermCopyState{
		SBLen:      sbLen,
		Width:      vtW,
		Height:     vtH,
		CursorX:    curX,
		CursorY:    curY,
		Scroll:     t.Scroll,
		PromptRows: t.Session.PromptRows(),
	}, true
}

func clampCopyCursorLocked(t *TerminalTab, sbLen, vtW, vtH, absRow, col int) (int, int, int) {
	totalRows := max(1, sbLen+vtH)
	if absRow < 0 {
		absRow = 0
	} else if absRow >= totalRows {
		absRow = totalRows - 1
	}
	if col < 0 {
		col = 0
	} else if vtW > 0 && col >= vtW {
		col = vtW - 1
	}
	topAbs := sbLen - t.Scroll
	botAbs := topAbs + vtH - 1
	if absRow < topAbs {
		t.Scroll = sbLen - absRow
	} else if absRow > botAbs {
		t.Scroll = sbLen - (absRow - vtH + 1)
	}
	if t.Scroll < 0 {
		t.Scroll = 0
	}
	if t.Scroll > sbLen {
		t.Scroll = sbLen
	}
	return absRow, col, t.Scroll
}

// ClampCopyCursor clamps a Copy Mode cursor position to current VT bounds and
// updates tab scrollback so the cursor stays visible.
func (t *TerminalTab) ClampCopyCursor(absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)
	nextRow, nextCol, scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, scroll, true
}

func isCopyWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

// CopyWordMotion executes a Vi-style line/word motion (^, $, w, b, e) under
// VTMu and clamps/follows the tab scroll offset.
func (t *TerminalTab) CopyWordMotion(motion TermCopyWordMotion, absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)

	switch motion {
	case TermCopyLineFirstNonBlank:
		line, colOfByte, _ := t.Session.RowText(sbLen, absRow, vtW)
		col = 0
		for i, r := range line {
			if !unicode.IsSpace(r) && i < len(colOfByte) {
				col = colOfByte[i]
				break
			}
		}
	case TermCopyLineEnd:
		line, colOfByte, _ := t.Session.RowText(sbLen, absRow, vtW)
		if len(line) > 0 && len(colOfByte) > 0 {
			col = colOfByte[len(line)-1]
		} else {
			col = 0
		}
	case TermCopyWordForward:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx < len(runes) {
			inWord := isCopyWordChar(runes[rIdx])
			for rIdx < len(runes) && isCopyWordChar(runes[rIdx]) == inWord && !unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			if rIdx < len(runes) {
				bOff := len(string(runes[:rIdx]))
				if bOff < len(colOfByte) {
					col = colOfByte[bOff]
					moved = true
				}
			}
		}
		if !moved && absRow+1 < sbLen+vtH {
			absRow++
			col = 0
		}
	case TermCopyWordBackward:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx > 0 {
			rIdx--
			for rIdx > 0 && unicode.IsSpace(runes[rIdx]) {
				rIdx--
			}
			inWord := isCopyWordChar(runes[rIdx])
			for rIdx > 0 && isCopyWordChar(runes[rIdx-1]) == inWord && !unicode.IsSpace(runes[rIdx-1]) {
				rIdx--
			}
			bOff := len(string(runes[:rIdx]))
			if bOff < len(colOfByte) {
				col = colOfByte[bOff]
				moved = true
			}
		}
		if !moved && absRow > 0 {
			absRow--
			prevLine, prevCol, _ := t.Session.RowText(sbLen, absRow, vtW)
			if len(prevLine) > 0 && len(prevCol) > 0 {
				col = prevCol[len(prevLine)-1]
			} else {
				col = 0
			}
		}
	case TermCopyWordEnd:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx+1 < len(runes) {
			rIdx++
			for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			if rIdx < len(runes) {
				inWord := isCopyWordChar(runes[rIdx])
				for rIdx+1 < len(runes) && isCopyWordChar(runes[rIdx+1]) == inWord && !unicode.IsSpace(runes[rIdx+1]) {
					rIdx++
				}
				bOff := len(string(runes[:rIdx]))
				if bOff < len(colOfByte) {
					col = colOfByte[bOff]
					moved = true
				}
			}
		}
		if !moved && absRow+1 < sbLen+vtH {
			absRow++
			col = 0
		}
	}

	nextRow, nextCol, scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, scroll, true
}

// ExtractCopySelection extracts plain text for a Copy Mode selection under VTMu.
func (t *TerminalTab) ExtractCopySelection(mode terminal.CopySelectionMode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return ""
	}
	sbLen, vtW, _, _, _ := t.Session.VTGeometry()
	return t.Session.ExtractCopySelection(mode, sbLen, max(1, vtW), anchorAbsRow, anchorCol, cursorAbsRow, cursorCol)
}

// SearchCopyMode runs a regex search over scrollback + viewport under VTMu,
// jumps to the nearest match in the requested direction, and updates scrollback.
func (t *TerminalTab) SearchCopyMode(query string, cursorAbsRow, cursorCol int, backward, incremental bool) TermCopySearchResult {
	res := TermCopySearchResult{
		MatchIdx:     -1,
		CursorAbsRow: cursorAbsRow,
		CursorCol:    cursorCol,
	}
	if t == nil {
		return res
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return res
	}
	res.HasSession = true
	res.Scroll = t.Scroll
	if query == "" {
		return res
	}

	re, err := regexp.Compile("(?i)" + query)
	if err != nil {
		res.RegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}

	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)
	totalRows := sbLen + vtH
	startRow, endRow := 0, totalRows
	const maxIncrementalRows = 5000
	if incremental && totalRows > maxIncrementalRows {
		startRow = max(0, cursorAbsRow-maxIncrementalRows/2)
		endRow = startRow + maxIncrementalRows
		if endRow > totalRows {
			endRow = totalRows
			startRow = max(0, endRow-maxIncrementalRows)
		}
	}

	const maxMatches = 2000
	for r := startRow; r < endRow && len(res.Matches) < maxMatches; r++ {
		line, colOfByte, _ := t.Session.RowText(sbLen, r, vtW)
		if line == "" {
			continue
		}
		locs := re.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			if loc[0] >= len(colOfByte) || loc[1] <= loc[0] {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[1]-1, len(colOfByte)-1)] + 1
			res.Matches = append(res.Matches, TermSearchMatch{
				AbsRow:   r,
				StartCol: sc,
				EndCol:   ec,
			})
			if len(res.Matches) >= maxMatches {
				break
			}
		}
	}
	if len(res.Matches) == 0 {
		return res
	}

	if backward {
		idx := len(res.Matches) - 1
		for i := len(res.Matches) - 1; i >= 0; i-- {
			m := res.Matches[i]
			if m.AbsRow < cursorAbsRow || (m.AbsRow == cursorAbsRow && m.StartCol <= cursorCol) {
				idx = i
				break
			}
		}
		res.MatchIdx = idx
	} else {
		idx := 0
		for i, m := range res.Matches {
			if m.AbsRow > cursorAbsRow || (m.AbsRow == cursorAbsRow && m.StartCol >= cursorCol) {
				idx = i
				break
			}
		}
		res.MatchIdx = idx
	}

	m := res.Matches[res.MatchIdx]
	res.CursorAbsRow, res.CursorCol, res.Scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, m.AbsRow, m.StartCol)
	return res
}

// SnapshotHints captures visible rows and OSC 8 links under VTMu, then resolves
// EffectiveCWD outside VTMu so hint scanning never holds the terminal lock.
func (t *TerminalTab) SnapshotHints(wsRoot string) (TermHintsSnapshot, bool) {
	if t == nil {
		return TermHintsSnapshot{}, false
	}
	t.VTMu.Lock()
	if t.Session == nil {
		t.VTMu.Unlock()
		return TermHintsSnapshot{}, false
	}
	sess := t.Session
	dir := t.Dir
	rows := sess.SnapshotHintRows(t.Scroll)
	t.VTMu.Unlock()

	cwd := sess.EffectiveCWD()
	if cwd == "" {
		cwd = dir
	}
	if cwd == "" {
		cwd = wsRoot
	}
	return TermHintsSnapshot{
		CWD:  cwd,
		Rows: rows,
	}, true
}
