package terminal

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

func (s *Session) registerHandlers() {
	setMode := func(mode ansi.Mode, enabled bool) {
		s.stateMu.Lock()
		defer s.stateMu.Unlock()
		switch mode {
		case ansi.ModeMouseX10, ansi.ModeMouseNormal, ansi.ModeMouseHighlight, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent:
			s.mouseModes[mode] = enabled
			s.MouseReporting = false
			for _, on := range s.mouseModes {
				s.MouseReporting = s.MouseReporting || on
			}
		case ansi.ModeMouseExtSgr:
			s.MouseSGR = enabled
		case ansi.ModeBracketedPaste:
			s.BracketedPaste = enabled
		case ansi.ModeCursorKeys:
			s.AppCursorKeys = enabled
		case ansi.ModeTextCursorEnable:
			s.cursorHidden = !enabled
		case ansi.ModeFocusEvent:
			s.FocusReporting = enabled
		case ansi.ModeLightDark:
			s.ColorSchemeReporting = enabled
		case ansi.ModeAutoWrap:
			s.autoWrap = enabled
		case ansi.ModeSynchronizedOutput:
			if enabled {
				if !s.SyncOutput {
					s.syncOutputSince = time.Now()
				}
			} else {
				s.syncOutputSince = time.Time{}
			}
			s.SyncOutput = enabled
		case decModeAltScroll:
			s.AltScroll = enabled
		}
	}
	s.VT.SetCallbacks(vt.Callbacks{
		EnableMode:  func(mode ansi.Mode) { setMode(mode, true) },
		DisableMode: func(mode ansi.Mode) { setMode(mode, false) },
		AltScreen: func(enabled bool) {
			s.stateMu.Lock()
			s.AltScreen = enabled
			s.stateMu.Unlock()
		},
		Title: func(title string) {
			sanitized := sanitizeTitle(title)
			s.stateMu.Lock()
			s.Title = sanitized
			s.stateMu.Unlock()
		},
		WorkingDirectory: func(raw string) {
			if p := s.ParseFileURI(raw); p != "" {
				s.stateMu.Lock()
				s.CWD = p
				s.osc7Seen = true
				s.stateMu.Unlock()
			}
		},
		Bell: func() {
			if s.onBell != nil {
				s.onBell()
			}
		},
	})
	// Kitty Keyboard Protocol CSI handlers (main and alt screens have separate stacks).
	activeKittyLocked := func() *kittyStack {
		if s.AltScreen {
			return &s.kittyStacks[1]
		}
		return &s.kittyStacks[0]
	}
	s.VT.RegisterCsiHandler(ansi.Command('>', 0, 'u'), func(params ansi.Params) bool {
		flags, _, _ := params.Param(0, 0)
		s.stateMu.Lock()
		activeKittyLocked().push(flags)
		s.stateMu.Unlock()
		return true
	})
	s.VT.RegisterCsiHandler(ansi.Command('<', 0, 'u'), func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 1)
		s.stateMu.Lock()
		activeKittyLocked().pop(n)
		s.stateMu.Unlock()
		return true
	})
	s.VT.RegisterCsiHandler(ansi.Command('=', 0, 'u'), func(params ansi.Params) bool {
		flags, _, _ := params.Param(0, 0)
		mode, _, _ := params.Param(1, 1)
		s.stateMu.Lock()
		activeKittyLocked().set(flags, mode)
		s.stateMu.Unlock()
		return true
	})
	s.VT.RegisterCsiHandler(ansi.Command('?', 0, 'u'), func(ansi.Params) bool {
		s.stateMu.RLock()
		flags := activeKittyLocked().current()
		s.stateMu.RUnlock()
		s.VT.SendText(fmt.Sprintf("\x1b[?%du", flags))
		return true
	})
	// XTerm modifyOtherKeys: CSI > 4 ; level m
	s.VT.RegisterCsiHandler(ansi.Command('>', 0, 'm'), func(params ansi.Params) bool {
		resource, _, ok := params.Param(0, -1)
		if !ok || resource != 4 {
			return false
		}
		level, _, _ := params.Param(1, 0)
		if level < 0 {
			level = 0
		}
		s.stateMu.Lock()
		s.modifyOtherKeys = level
		s.stateMu.Unlock()
		return true
	})
	// XTerm modifyOtherKeys query: CSI ? 4 m -> CSI > 4 ; level m
	s.VT.RegisterCsiHandler(ansi.Command('?', 0, 'm'), func(params ansi.Params) bool {
		resource, _, ok := params.Param(0, -1)
		if !ok || resource != 4 {
			return false
		}
		s.stateMu.RLock()
		level := s.modifyOtherKeys
		s.stateMu.RUnlock()
		s.VT.SendText(fmt.Sprintf("\x1b[>4;%dm", level))
		return true
	})
	// CSI 3 J (xterm ED 3): clear scrollback only without wiping the visible
	// active screen (charmbracelet/x/vt@v0.1.0 erroneously clears both).
	s.VT.RegisterCsiHandler('J', func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		if n != 3 {
			return false
		}
		s.VT.ClearScrollback()
		return true
	})
	// DEC Mode 2031: color scheme query CSI ? 996 n -> CSI ? 997 ; 1/2 n
	s.VT.RegisterCsiHandler(ansi.Command('?', 0, 'n'), func(params ansi.Params) bool {
		n, _, ok := params.Param(0, 0)
		if !ok || n != 996 {
			return false
		}
		s.VT.SendText(ansi.LightDarkReport(!s.isLight))
		return true
	})
	// DEC Mode 2031 & 2026: DECRQM query CSI ? Ps $ p -> CSI ? Ps ; 1/2 $ y
	s.VT.RegisterCsiHandler(ansi.Command('?', '$', 'p'), func(params ansi.Params) bool {
		mode, _, ok := params.Param(0, 0)
		if !ok {
			return false
		}
		switch ansi.DECMode(mode) {
		case ansi.ModeLightDark:
			status := 2
			s.stateMu.RLock()
			if s.ColorSchemeReporting {
				status = 1
			}
			s.stateMu.RUnlock()
			s.VT.SendText(fmt.Sprintf("\x1b[?2031;%d$y", status))
			return true
		case ansi.ModeSynchronizedOutput:
			status := 2
			s.stateMu.RLock()
			if s.SyncOutput {
				status = 1
			}
			s.stateMu.RUnlock()
			s.VT.SendText(fmt.Sprintf("\x1b[?2026;%d$y", status))
			return true
		default:
			return false
		}
	})
	// DECSCUSR (CSI Ps SP q): track explicit cursor shape independently of
	// charmbracelet/x/vt's SaveCursor/RestoreCursor (DECSC/DECRC must not
	// clobber cursor style) and preserve default (0 / unset) outer terminal shape.
	s.VT.RegisterCsiHandler(ansi.Command(0, ' ', 'q'), func(params ansi.Params) bool {
		n, _, _ := params.Param(0, 0)
		s.stateMu.Lock()
		switch n {
		case 0:
			s.cursorStyleSet = false
			s.cursorStyle = vt.CursorBlock
			s.cursorBlink = false
		case 1:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorBlock
			s.cursorBlink = true
		case 2:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorBlock
			s.cursorBlink = false
		case 3:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorUnderline
			s.cursorBlink = true
		case 4:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorUnderline
			s.cursorBlink = false
		case 5:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorBar
			s.cursorBlink = true
		case 6:
			s.cursorStyleSet = true
			s.cursorStyle = vt.CursorBar
			s.cursorBlink = false
		}
		s.stateMu.Unlock()
		return false
	})
	// Reset custom protocol & mode mirror state on RIS (ESC c), falling through to vt's fullReset.
	s.VT.RegisterEscHandler('c', func() bool {
		s.stateMu.Lock()
		s.kittyStacks[0].reset()
		s.kittyStacks[1].reset()
		s.modifyOtherKeys = 0
		s.AppCursorKeys = false
		s.FocusReporting = false
		s.ColorSchemeReporting = false
		s.cursorHidden = false
		s.cursorStyleSet = false
		s.cursorStyle = vt.CursorBlock
		s.cursorBlink = false
		s.osc4Override = [256]bool{}
		if s.hasThemePalette {
			for i := 0; i < 16; i++ {
				s.VT.SetIndexedColor(i, s.themePalette[i])
			}
		} else {
			for i := 0; i < 16; i++ {
				s.VT.SetIndexedColor(i, nil)
			}
		}
		for i := 16; i < 256; i++ {
			s.VT.SetIndexedColor(i, nil)
		}
		s.BracketedPaste = false
		s.AltScroll = true
		s.autoWrap = true
		s.SyncOutput = false
		s.syncOutputSince = time.Time{}
		clear(s.mouseModes)
		s.MouseReporting = false
		s.MouseSGR = false
		s.progress = ProgressInfo{}
		s.stateMu.Unlock()
		s.osc133.reset()
		s.osc99.reset()
		return false
	})
	// OSC 4: set/query indexed palette color (e.g. OSC 4;11;? BEL)
	s.VT.RegisterOscHandler(4, func(data []byte) bool {
		parts := bytes.Split(data, []byte{';'})
		if len(parts) < 3 {
			return true
		}
		mutated := false
		for i := 1; i+1 < len(parts); i += 2 {
			idx, err := strconv.Atoi(strings.TrimSpace(string(parts[i])))
			if err != nil || idx < 0 || idx > 255 {
				continue
			}
			spec := strings.TrimSpace(string(parts[i+1]))
			if spec == "?" {
				c := s.VT.IndexedColor(idx)
				if c != nil {
					xrgb := ansi.XRGBColor{Color: c}
					s.VT.SendText(fmt.Sprintf("\x1b]4;%d;%s\x07", idx, xrgb.String()))
				}
			} else if c := ansi.XParseColor(spec); c != nil {
				s.osc4Override[idx] = true
				s.VT.SetIndexedColor(idx, c)
				mutated = true
			}
		}
		if mutated {
			s.bumpFeedSeq()
		}
		return true
	})
	// OSC 104: reset indexed palette color(s) back to active theme palette or default.
	s.VT.RegisterOscHandler(104, func(data []byte) bool {
		parts := bytes.Split(data, []byte{';'})
		mutated := false
		resetSlot := func(idx int) {
			if idx < 0 || idx > 255 {
				return
			}
			s.osc4Override[idx] = false
			if idx < 16 && s.hasThemePalette && s.themePalette[idx] != nil {
				s.VT.SetIndexedColor(idx, s.themePalette[idx])
			} else {
				s.VT.SetIndexedColor(idx, nil)
			}
			mutated = true
		}
		if len(parts) <= 1 || (len(parts) == 2 && len(bytes.TrimSpace(parts[1])) == 0) {
			for i := 0; i < 256; i++ {
				resetSlot(i)
			}
			if mutated {
				s.bumpFeedSeq()
			}
			return true
		}
		for _, rawIdx := range parts[1:] {
			if idx, err := strconv.Atoi(strings.TrimSpace(string(rawIdx))); err == nil {
				resetSlot(idx)
			}
		}
		if mutated {
			s.bumpFeedSeq()
		}
		return true
	})
	// OSC 133 shell integration (FinalTerm / Kitty / Ghostty / WezTerm).
	s.VT.RegisterOscHandler(133, s.handleOSC133)
	// Modern OSC 9 (iTerm2 notify & ConEmu/WT 9;4 progress), OSC 99 (Kitty notify), OSC 777 (VTE notify).
	s.VT.RegisterOscHandler(9, s.handleOSC9)
	s.VT.RegisterOscHandler(99, s.handleOSC99)
	s.VT.RegisterOscHandler(777, s.handleOSC777)
	// OSC 52 write-only clipboard support (never answer '?' read queries).
	s.VT.RegisterOscHandler(52, func(data []byte) bool {
		parts := bytes.SplitN(data, []byte{';'}, 3)
		if len(parts) != 3 {
			return true
		}
		decoded, ok := decodeOSC52Payload(parts[2])
		if !ok {
			return true
		}
		s.recordClipboard(decoded)
		if s.onClipboard != nil {
			s.onClipboard(decoded)
		}
		return true
	})
}

// ParseFileURI parses an OSC 7 working directory payload or OSC 8 file: URI
// using this session's target OS and remote host rules.
func (s *Session) ParseFileURI(raw string) string {
	if s == nil {
		return ParseOSC7Path(raw)
	}
	return parseOSC7PathForTarget(raw, s.targetOS, s.targetHost)
}

func decodeOSC52Payload(raw []byte) (string, bool) {
	maxEncoded := base64.StdEncoding.EncodedLen(maxOSC52DecodedBytes)
	cleaned := make([]byte, 0, min(len(raw), maxEncoded))
	for _, b := range raw {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		}
		if len(cleaned) >= maxEncoded {
			return "", false
		}
		cleaned = append(cleaned, b)
	}
	if len(cleaned) == 0 || bytes.Equal(cleaned, []byte("?")) {
		return "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(string(cleaned))
	if err != nil && !bytes.ContainsRune(cleaned, '=') {
		decoded, err = base64.RawStdEncoding.DecodeString(string(cleaned))
	}
	if err != nil || len(decoded) == 0 || len(decoded) > maxOSC52DecodedBytes {
		return "", false
	}
	return string(decoded), true
}
