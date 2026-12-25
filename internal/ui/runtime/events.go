package runtime

import (
	"context"
	"strings"
	"sync"

	"dodo/internal/tui/tty"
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
		pasting  bool
		prevCR   bool
		pasteBuf strings.Builder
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
					prevCR = false
					pasteBuf.Reset()
				} else if e.End() && pasting {
					text := pasteBuf.String()
					pasteBuf.Reset()
					pasting = false
					prevCR = false
					if !sendHigh(PasteMsg{Text: text}) {
						return
					}
				}
			case *tcell.EventKey:
				if !e.Pressed() {
					continue
				}
				if pasting {
					appendPasteKey(&pasteBuf, e, &prevCR)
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
					if !sendHigh(ColorSchemeMsg{Dark: true}) {
						return
					}
				case tty.ColorSchemeLight:
					if !sendHigh(ColorSchemeMsg{Dark: false}) {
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
			return sendHigh(ColorSchemeMsg{Dark: true})
		case tty.ColorSchemeLight:
			return sendHigh(ColorSchemeMsg{Dark: false})
		}
	case Msg:
		if d != nil {
			return sendHigh(d)
		}
	}
	return true
}

func appendPasteKey(buf *strings.Builder, ev *tcell.EventKey, prevCR *bool) {
	if buf.Len() >= maxPasteBytes {
		return
	}
	switch ev.Key() {
	case tcell.KeyEnter:
		buf.WriteByte('\n')
		*prevCR = true
	case tcell.KeyCtrlJ:
		// Coalesce CRLF into a single LF while preserving standalone LF lines.
		if !*prevCR {
			buf.WriteByte('\n')
		}
		*prevCR = false
	case tcell.KeyTab:
		buf.WriteByte('\t')
		*prevCR = false
	case tcell.KeyRune:
		if ev.Modifiers()&tcell.ModCtrl != 0 {
			// In tcell/v3 advanced/Kitty mode, pasted LF (0x0A) arrives as Ctrl+J rune.
			s := ev.Str()
			if s == "j" || s == "J" {
				if !*prevCR {
					buf.WriteByte('\n')
				}
			}
			*prevCR = false
			return
		}
		s := ev.Str()
		if buf.Len()+len(s) <= maxPasteBytes {
			buf.WriteString(s)
		}
		*prevCR = false
	default:
		*prevCR = false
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
		mu       sync.Mutex
		hasLast  bool
		lastDark bool
	)
	check := func() {
		isLight, known := tty.DetectedLightMode(ct.ColorScheme(), ct.DefaultColors(), tty.ColorsFromEnv())
		if !known {
			return
		}
		dark := !isLight
		mu.Lock()
		changed := !hasLast || lastDark != dark
		hasLast = true
		lastDark = dark
		mu.Unlock()
		if !changed {
			return
		}
		select {
		case p.highPrioCh <- ColorSchemeMsg{Dark: dark}:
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
