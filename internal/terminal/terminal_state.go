package terminal

import (
	"bytes"
	"image/color"
	"math"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// CWDString returns the latest OSC 7 / initial working directory safely from any goroutine.
func (s *Session) CWDString() string {
	if s == nil {
		return ""
	}
	s.stateMu.RLock()
	cwd := s.CWD
	s.stateMu.RUnlock()
	return cwd
}

// EffectiveCWD returns the terminal's current working directory, preferring
// live OSC 7 updates and falling back to OS-level process CWD inspection
// (Darwin PROC_PIDVNODEPATHINFO / Linux /proc/<pid>/cwd) when the shell has
// not emitted OSC 7 yet.
func (s *Session) EffectiveCWD() string {
	if s == nil {
		return ""
	}
	s.stateMu.RLock()
	cwd := s.CWD
	osc7 := s.osc7Seen
	s.stateMu.RUnlock()
	if osc7 && cwd != "" {
		return cwd
	}
	if s.backend == nil {
		s.fdMu.RLock()
		closed := s.fdClosed
		var fd uintptr
		if !closed && s.file != nil {
			fd = s.file.Fd()
		}
		shellPID := 0
		if s.cmd != nil && s.cmd.Process != nil {
			shellPID = s.cmd.Process.Pid
		}
		s.fdMu.RUnlock()
		if !closed && fd > 0 {
			if fg := foregroundPGID(fd); fg > 0 {
				if p := processCWD(fg); p != "" {
					return p
				}
			}
		}
		if shellPID > 0 {
			if p := processCWD(shellPID); p != "" {
				return p
			}
		}
	}
	return cwd
}

// BracketedPasteEnabled reports whether DEC ?2004 bracketed paste is active safely from any goroutine.
func (s *Session) BracketedPasteEnabled() bool {
	if s == nil {
		return false
	}
	s.stateMu.RLock()
	on := s.BracketedPaste
	s.stateMu.RUnlock()
	return on
}

// ProgressState returns the latest OSC 9;4 progress indicator safely from any goroutine.
func (s *Session) ProgressState() ProgressInfo {
	if s == nil {
		return ProgressInfo{}
	}
	s.stateMu.RLock()
	p := s.progress
	s.stateMu.RUnlock()
	return p
}

// ClearProgress resets any active OSC 9;4 progress indicator to hidden.
func (s *Session) ClearProgress() {
	if s == nil {
		return
	}
	s.stateMu.Lock()
	changed := s.progress.State != ProgressHidden
	s.progress = ProgressInfo{}
	s.stateMu.Unlock()
	if changed && s.onProgress != nil {
		s.onProgress(ProgressInfo{})
	}
}

// LastOutputAt returns the timestamp of the most recent PTY output fed into the session.
func (s *Session) LastOutputAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.lastOutputUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// LastInterruptAt returns the timestamp of the most recent Ctrl+C or Esc sent to the PTY.
func (s *Session) LastInterruptAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.lastInterruptUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// LastInteractionAt returns the timestamp of the most recent non-submit UI
// interaction (focus, blur, mouse, resize, paste, or non-Enter keystroke).
func (s *Session) LastInteractionAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.lastInteractionUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// LastSubmitAt returns the timestamp of the most recent Enter/Submit action sent to the PTY.
func (s *Session) LastSubmitAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.lastSubmitUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// HasPendingPromptInput reports whether unsubmitted prompt edits are currently
// tracked on the session (independent of passive UI interactions like focus,
// mouse, or resize).
func (s *Session) HasPendingPromptInput() bool {
	if s == nil {
		return false
	}
	s.promptMu.Lock()
	pending := s.promptPending
	s.promptMu.Unlock()
	return pending
}

// LastAutonomousOutputAt returns the timestamp of the most recent visible PTY
// output judged to be autonomous execution rather than an interactive UI echo
// (focus/blur/mouse/resize/typing redraw).
func (s *Session) LastAutonomousOutputAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.lastAutonomousOutputUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// NoteInteraction records a non-submit UI interaction (focus, blur, mouse,
// resize, or prompt editing keystroke) so immediate TUI redraw echo is not
// mistaken for autonomous agent execution.
func (s *Session) NoteInteraction() {
	if s == nil {
		return
	}
	s.lastInteractionUnixNano.Store(time.Now().UnixNano())
}

// NoteSubmit records a submit action (Enter / programmatic Submit) on the PTY.
func (s *Session) NoteSubmit() {
	if s == nil {
		return
	}
	s.lastSubmitUnixNano.Store(time.Now().UnixNano())
}

// ResetAutonomousOutput clears tracked autonomous execution state (e.g. after
// returning to an idle shell prompt or completing an interrupt).
func (s *Session) ResetAutonomousOutput() {
	if s == nil {
		return
	}
	s.vtLifeMu.Lock()
	s.lastAutonomousOutputUnixNano.Store(0)
	s.lastSubmitUnixNano.Store(0)
	s.autoWindowStartNS = 0
	s.autoWindowLastNS = 0
	s.autoWindowBytes = 0
	s.autoWindowChunks = 0
	s.vtLifeMu.Unlock()
}

// visibleOutputBytes counts non-whitespace printable glyphs in p while skipping
// ANSI CSI, OSC, DCS/APC/PM/SOS, and 2-byte ESC control sequences across chunks.
// UTF-8 continuation bytes (0x80..0xBF, including 0x9B in CJK characters like 国)
// are never treated as 8-bit C1 controls.
func countVisibleOutputBytes(state *uint8, p []byte) int {
	st := visStateGround
	if state != nil {
		st = *state
	}
	vis := 0
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch st {
		case visStateGround:
			if b == 0x1b {
				st = visStateESC
				continue
			}
			// UTF-8-encoded C1 CSI (U+009B = 0xC2 0x9B)
			if b == 0xC2 && i+1 < len(p) && p[i+1] == 0x9B {
				i++
				st = visStateCSI
				continue
			}
			if b <= 0x20 || b == 0x7f {
				continue
			}
			// Count printable ASCII (0x21..0x7E) and UTF-8 lead bytes (>= 0xC0),
			// ignoring UTF-8 continuation bytes (0x80..0xBF).
			if b < 0x80 || b >= 0xC0 {
				vis++
			}
		case visStateESC:
			switch b {
			case '[':
				st = visStateCSI
			case ']':
				st = visStateOSC
			case 'P', 'X', '^', '_':
				st = visStateSTString
			case '(', ')', '*', '+', '-', '.', '/':
				st = visStateCharset
			default:
				st = visStateGround
			}
		case visStateCSI:
			if b >= 0x40 && b <= 0x7E {
				st = visStateGround
			}
		case visStateOSC:
			if b == 0x07 {
				st = visStateGround
			} else if b == 0x1b {
				st = visStateOSCESC
			}
		case visStateOSCESC:
			if b == '\\' {
				st = visStateGround
			} else if b != 0x1b {
				st = visStateOSC
			}
		case visStateSTString:
			if b == 0x1b {
				st = visStateSTESC
			}
		case visStateSTESC:
			if b == '\\' {
				st = visStateGround
			} else if b != 0x1b {
				st = visStateSTString
			}
		case visStateCharset:
			st = visStateGround
		}
	}
	if state != nil {
		*state = st
	}
	return vis
}

func (s *Session) recordAutonomousOutputLocked(p []byte, nowNS int64) {
	vis := countVisibleOutputBytes(&s.visEscState, p)
	if vis == 0 {
		return
	}
	const (
		interactionEchoWindowNS = int64(700 * time.Millisecond)
		activeStreamWindowNS    = int64(1500 * time.Millisecond)
		activeEchoGuardNS       = int64(250 * time.Millisecond)
		recentSubmitWindowNS    = int64(30 * time.Second)
		burstWindowNS           = int64(1500 * time.Millisecond)
		burstMinChunkGapNS      = int64(100 * time.Millisecond)
		burstByteThreshold      = 120
	)
	lastInt := s.lastInteractionUnixNano.Load()
	lastSub := s.lastSubmitUnixNano.Load()
	prevAuto := s.lastAutonomousOutputUnixNano.Load()

	// Suppress echo/redraw bursts directly triggered by Focus, Blur, Mouse,
	// Resize, Paste, Interrupt, or non-submit prompt typing.
	if lastInt > 0 && nowNS >= lastInt && nowNS-lastInt < interactionEchoWindowNS && lastInt > lastSub {
		wasStreaming := prevAuto > 0 && nowNS-prevAuto <= activeStreamWindowNS
		if !wasStreaming {
			return
		}
		if nowNS-lastInt < activeEchoGuardNS && vis < 256 {
			return
		}
	}

	// Visible output following an explicit submit (not invalidated by a later
	// interrupt, and outside any short interaction echo guard above) reflects
	// active agent/command execution.
	if lastSub > 0 && nowNS >= lastSub && nowNS-lastSub < recentSubmitWindowNS {
		s.lastAutonomousOutputUnixNano.Store(nowNS)
		return
	}

	// Already actively streaming autonomous output -> extend immediately.
	if prevAuto > 0 && nowNS >= prevAuto && nowNS-prevAuto <= activeStreamWindowNS {
		s.lastAutonomousOutputUnixNano.Store(nowNS)
		return
	}

	// Without a recent submit, require sustained or substantial visible output
	// so periodic idle TUI clock/status ticks do not flip an idle pane to running.
	if s.autoWindowStartNS == 0 || nowNS-s.autoWindowStartNS > burstWindowNS {
		s.autoWindowStartNS = nowNS
		s.autoWindowLastNS = nowNS
		s.autoWindowBytes = vis
		s.autoWindowChunks = 1
	} else {
		s.autoWindowBytes += vis
		if nowNS-s.autoWindowLastNS >= burstMinChunkGapNS {
			s.autoWindowChunks++
			s.autoWindowLastNS = nowNS
		}
	}
	if s.autoWindowBytes >= burstByteThreshold || s.autoWindowChunks >= 3 {
		s.lastAutonomousOutputUnixNano.Store(nowNS)
	}
}

// ProgressUpdatedAt returns when OSC 9;4 progress was last updated.
func (s *Session) ProgressUpdatedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	ns := s.progressUpdatedUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func isInterruptInput(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	// Single-byte Ctrl+C (0x03) or Esc (0x1b), or Kitty/modifyOtherKeys Ctrl+C / Esc.
	return bytes.IndexByte(payload, 0x03) >= 0 || isInterruptKey(payload)
}

func isCtrlCKey(payload []byte) bool {
	return (len(payload) == 1 && payload[0] == 0x03) ||
		bytes.Equal(payload, []byte("\x1b[99;5u")) ||
		bytes.Equal(payload, []byte("\x1b[27;5;99~"))
}

func isEscapeKey(payload []byte) bool {
	return (len(payload) == 1 && payload[0] == 0x1b) ||
		bytes.Equal(payload, []byte("\x1b[27u"))
}

// A paste containing Ctrl+C alongside text can still leave a draft.
func isInterruptKey(payload []byte) bool {
	return isCtrlCKey(payload) || isEscapeKey(payload)
}

func isPassiveNavigationKey(k uv.Key) bool {
	return k.Code == uv.KeyPgUp || k.Code == uv.KeyPgDown
}

// AltScreenActive reports whether the alternate screen buffer is active safely from any goroutine.
func (s *Session) AltScreenActive() bool {
	if s == nil {
		return false
	}
	s.stateMu.RLock()
	on := s.AltScreen
	s.stateMu.RUnlock()
	return on
}

// CursorHidden reports whether DECTCEM (?25l) currently hides the hardware cursor.
// Tracked directly from DEC mode transitions so charmbracelet/x/vt's
// SaveCursor/RestoreCursor (DECSC/DECRC) cannot clobber cursor visibility.
func (s *Session) CursorHidden() bool {
	if s == nil {
		return false
	}
	s.stateMu.RLock()
	hidden := s.cursorHidden
	s.stateMu.RUnlock()
	return hidden
}

// CursorStyleState returns the child's explicit DECSCUSR cursor shape/blink and
// whether an explicit non-default style is active (false means outer terminal default).
func (s *Session) CursorStyleState() (vt.CursorStyle, bool, bool) {
	if s == nil {
		return vt.CursorBlock, false, false
	}
	s.stateMu.RLock()
	style, blink, explicit := s.cursorStyle, s.cursorBlink, s.cursorStyleSet
	s.stateMu.RUnlock()
	return style, blink, explicit
}

// KeyEncodingState returns the current key-encoding mode state for this session.
func (s *Session) KeyEncodingState() KeyEncodingState {
	if s == nil {
		return KeyEncodingState{}
	}
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	flags := s.kittyStacks[0].current()
	if s.AltScreen {
		flags = s.kittyStacks[1].current()
	}
	return KeyEncodingState{
		AppCursorKeys:   s.AppCursorKeys,
		KittyFlags:      flags,
		ModifyOtherKeys: s.modifyOtherKeys,
	}
}

func (s *Session) bumpFeedSeq() {
	s.FeedSeq++
	s.feedSeqAtomic.Add(1)
}

// CurrentFeedSeq returns the monotonic output/mutation counter safely from any goroutine.
func (s *Session) CurrentFeedSeq() uint64 {
	if s == nil {
		return 0
	}
	return s.feedSeqAtomic.Load()
}

func (s *Session) Feed(p []byte) {
	if s == nil || len(p) == 0 {
		return
	}
	s.vtLifeMu.Lock()
	defer s.vtLifeMu.Unlock()
	if s.vtClosed || s.VT == nil {
		return
	}
	s.vtParserState.advance(p)
	_, _ = s.VT.Write(p)
	nowNS := time.Now().UnixNano()
	s.lastOutputUnixNano.Store(nowNS)
	s.recordAutonomousOutputLocked(p, nowNS)
	s.bumpFeedSeq()
}

// Key encodes and enqueues an interactive key press without blocking the UI loop.
func (s *Session) Key(k uv.Key) {
	if s == nil {
		return
	}
	seq := EncodeKey(k, s.KeyEncodingState())
	if seq == "" {
		return
	}
	isSubmit := (k.Code == uv.KeyEnter || k.Code == uv.KeyKpEnter) && (k.Mod&(uv.ModShift|uv.ModAlt|uv.ModCtrl) == 0)
	if !isSubmit && !isInterruptInput([]byte(seq)) {
		s.NoteInteraction()
	}
	if isPassiveNavigationKey(k) {
		_ = s.enqueueJob(inputJob{payload: []byte(seq)})
		return
	}
	_ = s.enqueuePrompt(inputJob{payload: []byte(seq)}, isSubmit)
}

// Paste enqueues user-pasted text asynchronously, wrapping with bracketed paste
// markers when DEC ?2004 is enabled.
func (s *Session) Paste(text string) {
	if s == nil || text == "" {
		return
	}
	bracketed := s.BracketedPasteEnabled()
	enter := !bracketed && (strings.HasSuffix(text, "\r") || strings.HasSuffix(text, "\n"))
	if !enter {
		s.NoteInteraction()
	}
	var payload []byte
	if bracketed {
		clean := stripBracketedPasteMarkers(text)
		payload = make([]byte, 0, len(ansi.BracketedPasteStart)+len(clean)+len(ansi.BracketedPasteEnd))
		payload = append(payload, ansi.BracketedPasteStart...)
		payload = append(payload, clean...)
		payload = append(payload, ansi.BracketedPasteEnd...)
	} else {
		payload = []byte(text)
	}
	_ = s.enqueuePrompt(inputJob{payload: payload}, enter)
}

func (s *Session) Mouse(m uv.MouseEvent) {
	if s == nil || s.VT == nil {
		return
	}
	s.stateMu.RLock()
	reporting := s.MouseReporting
	allowRelease := s.mouseModes[ansi.ModeMouseNormal] ||
		s.mouseModes[ansi.ModeMouseHighlight] ||
		s.mouseModes[ansi.ModeMouseButtonEvent] ||
		s.mouseModes[ansi.ModeMouseAnyEvent]
	allowAnyMotion := s.mouseModes[ansi.ModeMouseAnyEvent]
	allowDragMotion := s.mouseModes[ansi.ModeMouseButtonEvent] || allowAnyMotion
	s.stateMu.RUnlock()
	if !reporting {
		return
	}
	switch ev := m.(type) {
	case uv.MouseReleaseEvent:
		if !allowRelease {
			return
		}
	case uv.MouseMotionEvent:
		if ev.Button == uv.MouseNone {
			if !allowAnyMotion {
				return
			}
		} else if !allowDragMotion {
			return
		}
	}
	s.NoteInteraction()
	s.VT.SendMouse(m)
}

// Focus notifies the child terminal of focus gain if DEC ?1004 is active.
func (s *Session) Focus() {
	if s == nil {
		return
	}
	s.stateMu.RLock()
	on := s.FocusReporting
	s.stateMu.RUnlock()
	if on {
		s.NoteInteraction()
		_ = s.enqueueJob(inputJob{payload: []byte(ansi.Focus)})
	}
}

// Blur notifies the child terminal of focus loss if DEC ?1004 is active.
func (s *Session) Blur() {
	if s == nil {
		return
	}
	s.stateMu.RLock()
	on := s.FocusReporting
	s.stateMu.RUnlock()
	if on {
		s.NoteInteraction()
		_ = s.enqueueJob(inputJob{payload: []byte(ansi.Blur)})
	}
}

func stdColorIsLight(c color.Color) bool {
	if c == nil {
		return false
	}
	r16, g16, b16, _ := c.RGBA()
	lin := func(v uint32) float64 {
		x := float64(v>>8) / 255.0
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	lum := 0.2126*lin(r16) + 0.7152*lin(g16) + 0.0722*lin(b16)
	return lum > 0.179
}

// HasOSC4Override reports whether the child process explicitly set indexed
// palette slot idx via OSC 4 (and has not reset it with OSC 104 or RIS).
func (s *Session) HasOSC4Override(idx int) bool {
	if s == nil || idx < 0 || idx >= len(s.osc4Override) {
		return false
	}
	return s.osc4Override[idx]
}

// SetThemeColors updates default fg/bg/cursor, syncs the ANSI 0-15 indexed
// color palette into charmbracelet/x/vt (preserving any explicit child OSC 4
// overrides), bumps FeedSeq, and notifies child TUIs subscribed to DEC Mode
// 2031 whenever dark/light polarity changes.
func (s *Session) SetThemeColors(fg, bg color.Color, palette *[16]color.Color, isLight bool) {
	if s == nil || s.VT == nil {
		return
	}
	s.VT.SetDefaultForegroundColor(fg)
	s.VT.SetDefaultBackgroundColor(bg)
	s.VT.SetDefaultCursorColor(fg)
	if palette != nil {
		s.themePalette = *palette
		s.hasThemePalette = true
		for i := 0; i < 16; i++ {
			if !s.osc4Override[i] {
				s.VT.SetIndexedColor(i, palette[i])
			}
		}
	} else {
		s.themePalette = [16]color.Color{}
		s.hasThemePalette = false
		for i := 0; i < 16; i++ {
			if !s.osc4Override[i] {
				s.VT.SetIndexedColor(i, nil)
			}
		}
	}
	s.bumpFeedSeq()
	prevLight := s.isLight
	s.isLight = isLight
	if s.ColorSchemeReporting && prevLight != isLight {
		s.NoteInteraction()
		_ = s.enqueueJob(inputJob{payload: []byte(ansi.LightDarkReport(!isLight))})
	}
}

// ClearScrollback wipes the main-screen scrollback buffer.
func (s *Session) ClearScrollback() {
	if s != nil && s.VT != nil {
		s.VT.ClearScrollback()
		s.bumpFeedSeq()
	}
}

// SetScrollbackSize updates the maximum number of retained scrollback lines.
func (s *Session) SetScrollbackSize(maxLines int) {
	if s != nil && s.VT != nil && maxLines > 0 {
		if s.scrollbackSize == maxLines {
			return
		}
		s.scrollbackSize = maxLines
		s.VT.SetScrollbackSize(maxLines)
		s.bumpFeedSeq()
	}
}

// foregroundAndShellPID returns the PTY's current foreground process group ID
// and the shell's PID when available on local Unix PTYs.
func (s *Session) foregroundAndShellPID() (fgPGID, shellPID int) {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0, 0
	}
	shellPID = s.cmd.Process.Pid
	if shellPID <= 0 {
		return 0, 0
	}
	s.fdMu.RLock()
	if !s.fdClosed && s.file != nil {
		fgPGID = foregroundPGID(s.file.Fd())
	}
	s.fdMu.RUnlock()
	return fgPGID, shellPID
}

// IsShellIdle reports whether the shell is currently idle at a prompt.
// On local Unix PTYs it cross-checks TIOCGPGRP first so a missed OSC 133;D
// (for example after Ctrl+C or a subshell exit) never leaves the shell stuck
// in a non-idle state, and a running child process is never misreported idle.
func (s *Session) IsShellIdle() bool {
	if s == nil || s.directProgram {
		return false
	}
	if fgPGID, shellPID := s.foregroundAndShellPID(); fgPGID > 0 && shellPID > 0 {
		return fgPGID == shellPID
	}
	if snap := s.osc133.snapshot(); snap.Supported {
		return snap.State == ShellStatePrompt || snap.State == ShellStateInput
	}
	return false
}

// IsCommandRunning reports whether a foreground command or child program is
// actively running inside the terminal (false when idle at a shell prompt or
// when a newly opened shell has not yet launched any child process).
func (s *Session) IsCommandRunning() bool {
	if s == nil {
		return false
	}
	if s.directProgram {
		select {
		case <-s.done:
			return false
		default:
			return true
		}
	}
	if fgPGID, shellPID := s.foregroundAndShellPID(); fgPGID > 0 && shellPID > 0 {
		return fgPGID != shellPID
	}
	if snap := s.osc133.snapshot(); snap.Supported {
		return snap.State == ShellStateRunning
	}
	return false
}
