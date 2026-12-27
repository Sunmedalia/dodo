package runtime

import (
	"context"
	"strings"
	"sync"

	"dodo/internal/term/tty"
	"github.com/gdamore/tcell/v3"
)

type colorSchemeEvent interface {
	ColorScheme() tty.ColorScheme
}

type darkModeEvent interface {
	Dark() bool
}

func (p *Program) readScreenEvents(runCtx context.Context, evQ chan tcell.Event) {
	if evQ == nil {
		return
	}
	var (
		pasting       bool
		pasteOverflow bool
		prevCR        bool
		pasteBuf      strings.Builder
	)

	sendHigh := func(msg Msg) bool {
		select {
		case p.highPrioCh <- msg:
			return true
		case <-runCtx.Done():
			return false
		}
	}

	for {
		select {
		case <-runCtx.Done():
			return
		case ev, ok := <-evQ:
			if !ok {
				sendHigh(QuitMsg{Reason: "screen closed"})
				return
			}
			switch e := ev.(type) {
			case *tcell.EventPaste:
				if e.Start() {
					pasting = true
					pasteOverflow = false
					prevCR = false
					pasteBuf.Reset()
				} else if e.End() && pasting {
					text := pasteBuf.String()
					droppedBytes := pasteBuf.Len()
					overflowed := pasteOverflow
					pasteBuf.Reset()
					pasting = false
					pasteOverflow = false
					prevCR = false
					if overflowed {
						if !sendHigh(PasteOverflowMsg{Bytes: droppedBytes}) {
							return
						}
					} else if !sendHigh(PasteMsg{Text: text}) {
						return
					}
				}
			case *tty.EventInputOverflow:
				if pasting {
					pasteOverflow = true
				} else if !sendHigh(PasteOverflowMsg{InputDropped: true}) {
					return
				}
			case *tcell.EventKey:
				if !e.Pressed() {
					continue
				}
				if pasting {
					if appendPasteKey(&pasteBuf, e, &prevCR) {
						pasteOverflow = true
					}
					continue
				}
				if !sendHigh(KeyMsg{EventKey: e}) {
					return
				}
			case *tcell.EventMouse:
				if !sendHigh(MouseMsg{EventMouse: e}) {
					return
				}
			case *tcell.EventResize:
				w, h := e.Size()
				if !sendHigh(ResizeMsg{Width: w, Height: h}) {
					return
				}
			case *tcell.EventFocus:
				if !sendHigh(FocusMsg{Focused: e.Focused}) {
					return
				}
			case *tcell.EventInterrupt:
				if !p.handleInterruptEvent(e, sendHigh) {
					return
				}
			case colorSchemeEvent:
				switch e.ColorScheme() {
				case tty.ColorSchemeDark:
					if !sendHigh(ColorSchemeMsg{Dark: true, Scheme: tty.ColorSchemeDark}) {
						return
					}
				case tty.ColorSchemeLight:
					if !sendHigh(ColorSchemeMsg{Dark: false, Scheme: tty.ColorSchemeLight}) {
						return
					}
				}
			case darkModeEvent:
				if !sendHigh(ColorSchemeMsg{Dark: e.Dark()}) {
					return
				}
			}
		}
	}
}

func (p *Program) handleInterruptEvent(e *tcell.EventInterrupt, sendHigh func(Msg) bool) bool {
	if e == nil {
		return true
	}
	switch d := e.Data().(type) {
	case ColorSchemeMsg:
		return sendHigh(d)
	case tty.ColorScheme:
		switch d {
		case tty.ColorSchemeDark:
			return sendHigh(ColorSchemeMsg{Dark: true, Scheme: tty.ColorSchemeDark})
		case tty.ColorSchemeLight:
			return sendHigh(ColorSchemeMsg{Dark: false, Scheme: tty.ColorSchemeLight})
		}
	case Msg:
		if d != nil {
			return sendHigh(d)
		}
	}
	return true
}

func appendPasteKey(buf *strings.Builder, ev *tcell.EventKey, prevCR *bool) bool {
	if buf.Len() >= maxPasteBytes {
		return true
	}
	appendStr := func(s string) bool {
		if s == "" {
			return false
		}
		if buf.Len()+len(s) > maxPasteBytes {
			return true
		}
		buf.WriteString(s)
		return false
	}
	switch ev.Key() {
	case tcell.KeyEnter:
		*prevCR = true
		return appendStr("\n")
	case tcell.KeyCtrlJ:
		// Coalesce CRLF into a single LF while preserving standalone LF lines.
		overflowed := false
		if !*prevCR {
			overflowed = appendStr("\n")
		}
		*prevCR = false
		return overflowed
	case tcell.KeyTab:
		*prevCR = false
		return appendStr("\t")
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			// In tcell/v3 advanced/Kitty mode, pasted LF (0x0A) arrives as Ctrl+J rune.
			s := ev.Str()
			overflowed := false
			if (s == "j" || s == "J") && !*prevCR {
				overflowed = appendStr("\n")
			}
			*prevCR = false
			return overflowed
		}
		*prevCR = false
		return appendStr(ev.Str())
	default:
		*prevCR = false
		return false
	}
}

func (p *Program) attachColorTty(runCtx context.Context) {
	ct := p.opts.ColorTty
	if ct == nil && p.screen != nil {
		if rawTty, ok := p.screen.Tty(); ok {
			if found, ok := rawTty.(*tty.ColorTty); ok {
				ct = found
			}
		}
	}
	if ct == nil {
		return
	}
	p.colorTty = ct
	var (
		mu         sync.Mutex
		hasLast    bool
		lastDark   bool
		lastScheme tty.ColorScheme
		lastColors tty.DefaultColors
	)
	check := func() {
		scheme := ct.ColorScheme()
		colors := ct.DefaultColors()
		hasColors := colors.Foreground.Valid() || colors.Background.Valid()
		isLight, known := tty.DetectedLightMode(scheme, colors, tty.ColorsFromEnv())
		if !known && !hasColors {
			return
		}
		mu.Lock()
		dark := !isLight
		if !known {
			if hasLast {
				dark = lastDark
			} else {
				dark = true
			}
		}
		changed := !hasLast || lastDark != dark || lastScheme != scheme || lastColors != colors
		hasLast = true
		lastDark = dark
		lastScheme = scheme
		lastColors = colors
		mu.Unlock()
		if !changed {
			return
		}
		select {
		case p.highPrioCh <- ColorSchemeMsg{
			Dark:      dark,
			Colors:    colors,
			HasColors: hasColors,
			Scheme:    scheme,
		}:
		case <-runCtx.Done():
		}
	}
	ct.SetOnChange(check)
	// Emit any color scheme reply that arrived between RequestColors() and SetOnChange().
	check()
}

func (p *Program) detachColorTty() {
	if p.colorTty != nil {
		p.colorTty.SetOnChange(nil)
		p.colorTty = nil
	}
}
