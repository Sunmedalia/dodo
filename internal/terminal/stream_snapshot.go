package terminal

import (
	"fmt"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// ModeSnapshot captures interactive terminal mode flags without exposing
// charmbracelet/x/ansi or ultraviolet types outside internal/terminal.
type ModeSnapshot struct {
	AltScreen      bool
	BracketedPaste bool
	MouseMode      uint8 // 0=none, 1=click, 2=drag, 3=any
	MouseSGR       bool
	FocusEvents    bool
	CursorHidden   bool
	CursorShape    CursorShape
}

// SidebandSnapshot holds the latest OSC 52 clipboard and OSC 9/99/777
// notification entries tagged with monotonic sequence numbers so streaming
// subscribers deliver each sideband event at most once.
type SidebandSnapshot struct {
	ClipboardSeq  uint64
	ClipboardText string
	NotifySeq     uint64
	NotifyTitle   string
	NotifyBody    string
}

func (s *Session) recordClipboard(text string) {
	if s == nil || text == "" {
		return
	}
	s.stateMu.Lock()
	s.lastClipboardSeq++
	s.lastClipboardText = text
	s.stateMu.Unlock()
}

func (s *Session) recordNotification(title, body string) {
	if s == nil || (title == "" && body == "") {
		return
	}
	s.stateMu.Lock()
	s.lastNotifySeq++
	s.lastNotifyTitle = title
	s.lastNotifyBody = body
	s.stateMu.Unlock()
}

// SidebandState returns the latest clipboard and notification metadata safely
// from any goroutine.
func (s *Session) SidebandState() SidebandSnapshot {
	if s == nil {
		return SidebandSnapshot{}
	}
	s.stateMu.RLock()
	out := SidebandSnapshot{
		ClipboardSeq:  s.lastClipboardSeq,
		ClipboardText: s.lastClipboardText,
		NotifySeq:     s.lastNotifySeq,
		NotifyTitle:   s.lastNotifyTitle,
		NotifyBody:    s.lastNotifyBody,
	}
	s.stateMu.RUnlock()
	return out
}

// TitleString returns the latest OSC 0/2 window title safely from any goroutine.
func (s *Session) TitleString() string {
	if s == nil {
		return ""
	}
	s.stateMu.RLock()
	t := s.Title
	s.stateMu.RUnlock()
	return t
}

// ModeSnapshot returns a thread-safe snapshot of interactive terminal mode flags.
func (s *Session) ModeSnapshot() ModeSnapshot {
	if s == nil {
		return ModeSnapshot{}
	}
	s.stateMu.RLock()
	var mouseMode uint8
	switch {
	case s.mouseModes[ansi.ModeMouseAnyEvent]:
		mouseMode = 3
	case s.mouseModes[ansi.ModeMouseButtonEvent]:
		mouseMode = 2
	case s.MouseReporting:
		mouseMode = 1
	}
	shape := CursorShapeBlock
	switch s.cursorStyle {
	case vt.CursorUnderline:
		shape = CursorShapeUnderline
	case vt.CursorBar:
		shape = CursorShapeBar
	}
	out := ModeSnapshot{
		AltScreen:      s.AltScreen,
		BracketedPaste: s.BracketedPaste,
		MouseMode:      mouseMode,
		MouseSGR:       s.MouseSGR,
		FocusEvents:    s.FocusReporting,
		CursorHidden:   s.cursorHidden,
		CursorShape:    shape,
	}
	s.stateMu.RUnlock()
	return out
}

// SnapshotScrollbackRange captures a styled slice of absolute rows spanning
// scrollback and live viewport [0, sbLen+height). Negative offset counts from
// the bottom of the buffer. Caller must hold the owning TerminalTab.VTMu.
func (s *Session) SnapshotScrollbackRange(offset, limit int) (width, height, sbLen, totalRows, startRow, numRows int, cells []SnapshotCell) {
	if s == nil || s.VT == nil {
		return 0, 0, 0, 0, 0, 0, nil
	}
	width = s.VT.Width()
	height = s.VT.Height()
	if width <= 0 || height <= 0 {
		return width, height, 0, 0, 0, 0, nil
	}
	sbLen = s.VT.ScrollbackLen()
	if s.AltScreenActive() {
		sbLen = 0
	}
	totalRows = sbLen + height
	if offset < 0 {
		startRow = totalRows + offset
		if startRow < 0 {
			startRow = 0
		}
	} else {
		startRow = offset
	}
	if startRow > totalRows {
		startRow = totalRows
	}
	if limit <= 0 {
		limit = height
	}
	const maxScrollbackPageRows = 4096
	if limit > maxScrollbackPageRows {
		limit = maxScrollbackPageRows
	}
	avail := totalRows - startRow
	if avail <= 0 {
		return width, height, sbLen, totalRows, startRow, 0, nil
	}
	numRows = min(limit, avail)
	cells = make([]SnapshotCell, width*numRows)

	var styleCache [4]struct {
		uv    uv.Style
		cs    CellStyle
		valid bool
	}
	styleCacheNext := 0

	for r := 0; r < numRows; r++ {
		absRow := startRow + r
		rowOff := r * width
		for col := 0; col < width; col++ {
			cell := s.absCellAt(sbLen, absRow, col)
			if cell == nil || cell.Width == 0 {
				cells[rowOff+col] = SnapshotCell{}
				continue
			}
			ch := cell.Content
			if ch == "" {
				ch = " "
			}
			var cs CellStyle
			hit := false
			for ci := range styleCache {
				if styleCache[ci].valid && cell.Style.Equal(&styleCache[ci].uv) {
					cs = styleCache[ci].cs
					hit = true
					break
				}
			}
			if !hit {
				cs = StyleFromUV(cell.Style, s)
				styleCache[styleCacheNext].uv = cell.Style
				styleCache[styleCacheNext].cs = cs
				styleCache[styleCacheNext].valid = true
				styleCacheNext = (styleCacheNext + 1) % len(styleCache)
			}
			var linkID string
			if cell.Link.URL != "" {
				linkID = ParseOSC8ID(cell.Link.Params)
			}
			cells[rowOff+col] = SnapshotCell{
				Content: ch,
				Width:   cell.Width,
				Style:   cs,
				LinkURL: cell.Link.URL,
				LinkID:  linkID,
			}
		}
	}
	return width, height, sbLen, totalRows, startRow, numRows, cells
}

func mapMouseButton(button int, defaultLeft bool) uv.MouseButton {
	switch button {
	case 0:
		if defaultLeft {
			return uv.MouseLeft
		}
		return uv.MouseNone
	case 1:
		return uv.MouseLeft
	case 2:
		return uv.MouseMiddle
	case 3:
		return uv.MouseRight
	default:
		if button >= 4 && button <= 11 {
			return uv.MouseButton(button)
		}
		if defaultLeft {
			return uv.MouseLeft
		}
		return uv.MouseNone
	}
}

// SendMouseAction translates a structured mouse action ("press", "release",
// "move", "wheel_up", "wheel_down", "wheel_left", "wheel_right") into a
// uv.MouseEvent and dispatches it through Session.Mouse (or SendAltScroll for
// alt-screen wheel fallback). Caller holds the owning TerminalTab.VTMu.
func (s *Session) SendMouseAction(kind string, button, x, y int, mods MouseMod) error {
	if s == nil || s.VT == nil {
		return fmt.Errorf("terminal session unavailable")
	}
	uvMod := mouseModToUV(mods)
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "press":
		s.Mouse(uv.MouseClickEvent{
			X:      x,
			Y:      y,
			Button: mapMouseButton(button, true),
			Mod:    uvMod,
		})
		return nil
	case "release":
		s.Mouse(uv.MouseReleaseEvent{
			X:      x,
			Y:      y,
			Button: mapMouseButton(button, true),
			Mod:    uvMod,
		})
		return nil
	case "move":
		s.Mouse(uv.MouseMotionEvent{
			X:      x,
			Y:      y,
			Button: mapMouseButton(button, false),
			Mod:    uvMod,
		})
		return nil
	case "wheel_up":
		if !s.ForwardWheel(x, y, WheelUp, mods) && s.AltScreenActive() && s.AltScroll {
			s.SendAltScroll(-1)
		}
		return nil
	case "wheel_down":
		if !s.ForwardWheel(x, y, WheelDown, mods) && s.AltScreenActive() && s.AltScroll {
			s.SendAltScroll(1)
		}
		return nil
	case "wheel_left":
		s.ForwardWheel(x, y, WheelLeft, mods)
		return nil
	case "wheel_right":
		s.ForwardWheel(x, y, WheelRight, mods)
		return nil
	default:
		return fmt.Errorf("invalid mouse event kind %q", kind)
	}
}
