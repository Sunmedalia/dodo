package tui

import (
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

type termCell struct {
	ch   string
	st   tcell.Style
	skip bool
}

func termCursorShapeToTcell(shape terminal.CursorShape, blink bool) tcell.CursorStyle {
	switch shape {
	case terminal.CursorShapeUnderline:
		if blink {
			return tcell.CursorStyleBlinkingUnderline
		}
		return tcell.CursorStyleSteadyUnderline
	case terminal.CursorShapeBar:
		if blink {
			return tcell.CursorStyleBlinkingBar
		}
		return tcell.CursorStyleSteadyBar
	default:
		if blink {
			return tcell.CursorStyleBlinkingBlock
		}
		return tcell.CursorStyleSteadyBlock
	}
}

func colorLuminanceDiff(a, b tcell.Color) int {
	if !a.IsRGB() || !b.IsRGB() {
		return 255
	}
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	la := (299*int(ar) + 587*int(ag) + 114*int(ab)) / 1000
	lb := (299*int(br) + 587*int(bg) + 114*int(bb)) / 1000
	if la > lb {
		return la - lb
	}
	return lb - la
}

func (ctrl *termController) termCellStyle(cs terminal.CellStyle) tcell.Style {
	a := ctrl.a
	fg := a.palette.FG
	bg := a.palette.BG
	if !a.palette.NoColor {
		if cs.Fg.Kind != terminal.CellColorDefault {
			if c := ctrl.termColorToTcell(cs.Fg); c.Valid() {
				fg = c
			}
		}
		if cs.Bg.Kind != terminal.CellColorDefault {
			if c := ctrl.termColorToTcell(cs.Bg); c.Valid() {
				bg = c
			}
		}
	}

	faint := cs.Attrs&terminal.CellAttrFaint != 0
	reverse := cs.Attrs&terminal.CellAttrReverse != 0
	conceal := cs.Attrs&terminal.CellAttrConceal != 0
	resolvedRGB := fg.IsRGB() && bg.IsRGB() && !a.palette.NoColor
	reverseHandled := false

	if reverse && !a.palette.NoColor {
		refBG := bg
		if !refBG.IsRGB() && a.palette.ReferenceBG.IsRGB() {
			refBG = a.palette.ReferenceBG
		}
		if resolvedRGB {
			if colorLuminanceDiff(fg, bg) < 40 {
				// Guard against invisible reverse-video cursors when a child TUI
				// uses dark-mode white foreground on a light workbench background.
				fg, bg = a.palette.BG, a.palette.FG
			} else {
				fg, bg = bg, fg
			}
			reverseHandled = true
		} else if a.palette.TransparentBG && fg.IsRGB() && refBG.IsRGB() && colorLuminanceDiff(fg, refBG) < 40 {
			// Guard against low-contrast reverse cursor in transparent background mode
			// using ReferenceBG so the cursor stays legible over frosted glass.
			fg, bg = a.palette.ReferenceBG, a.palette.FG
			reverseHandled = true
		}
	}
	if conceal && resolvedRGB {
		fg = bg
	}

	st := tcell.StyleDefault.Foreground(fg).Background(bg)
	if cs.Attrs&terminal.CellAttrBold != 0 {
		st = st.Bold(true)
	}
	if cs.Attrs&terminal.CellAttrItalic != 0 {
		st = st.Italic(true)
	}
	if reverse && !reverseHandled {
		st = st.Reverse(true)
	}
	if faint {
		// Always pass native SGR 2 (Dim) through to the outer terminal without
		// mutating RGB colors, matching outer-terminal faint/opacity rendering
		// and avoiding double-dimming.
		st = st.Dim(true)
	}
	if cs.Attrs&terminal.CellAttrBlink != 0 {
		st = st.Blink(true)
	}
	if cs.Attrs&terminal.CellAttrStrikethrough != 0 {
		st = st.StrikeThrough(true)
	}
	if cs.Attrs&terminal.CellAttrUnderline != 0 {
		st = st.Underline(true)
	}
	return st
}

func (c *termController) resolveANSIIndex(idx int) tcell.Color {
	a := c.a
	if idx < 0 || idx > 255 {
		return tcell.ColorDefault
	}
	if a.palette.UseTerminalPalette {
		return tcell.PaletteColor(idx)
	}
	if idx < 16 && a.palette.ANSI[idx].Valid() {
		return a.palette.ANSI[idx]
	}
	r, g, b, ok := terminal.IndexedRGB(uint8(idx))
	if !ok {
		return tcell.ColorDefault
	}
	return tcell.NewRGBColor(int32(r), int32(g), int32(b))
}

func (ctrl *termController) termColorToTcell(c terminal.CellColor) tcell.Color {
	switch c.Kind {
	case terminal.CellColorIndexed:
		return ctrl.resolveANSIIndex(int(c.Index))
	case terminal.CellColorRGB:
		return tcell.NewRGBColor(int32(c.R), int32(c.G), int32(c.B))
	default:
		return tcell.ColorDefault
	}
}

func tcellEventToUVKey(e *tcell.EventKey) (uv.Key, bool) {
	var mod uv.KeyMod
	if e.Modifiers()&tcell.ModShift != 0 {
		mod |= uv.ModShift
	}
	if e.Modifiers()&tcell.ModAlt != 0 {
		mod |= uv.ModAlt
	}
	if e.Modifiers()&tcell.ModCtrl != 0 {
		mod |= uv.ModCtrl
	}

	k := e.Key()
	switch {
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		return uv.Key{Code: rune('a' + (k - tcell.KeyCtrlA)), Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyNUL:
		return uv.Key{Code: ' ', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyFS:
		return uv.Key{Code: '\\', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyGS:
		return uv.Key{Code: ']', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyRS:
		return uv.Key{Code: '^', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyUS:
		return uv.Key{Code: '_', Mod: mod | uv.ModCtrl}, true
	case k == tcell.KeyEnter:
		return uv.Key{Code: uv.KeyEnter, Mod: mod}, true
	case k == tcell.KeyTab:
		return uv.Key{Code: uv.KeyTab, Mod: mod}, true
	case k == tcell.KeyBacktab:
		return uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift}, true
	case k == tcell.KeyBackspace, k == tcell.KeyBackspace2:
		return uv.Key{Code: uv.KeyBackspace, Mod: mod}, true
	case k == tcell.KeyDelete:
		return uv.Key{Code: uv.KeyDelete, Mod: mod}, true
	case k == tcell.KeyEsc:
		return uv.Key{Code: uv.KeyEscape, Mod: mod}, true
	case k == tcell.KeyUp:
		return uv.Key{Code: uv.KeyUp, Mod: mod}, true
	case k == tcell.KeyDown:
		return uv.Key{Code: uv.KeyDown, Mod: mod}, true
	case k == tcell.KeyLeft:
		return uv.Key{Code: uv.KeyLeft, Mod: mod}, true
	case k == tcell.KeyRight:
		return uv.Key{Code: uv.KeyRight, Mod: mod}, true
	case k == tcell.KeyHome:
		return uv.Key{Code: uv.KeyHome, Mod: mod}, true
	case k == tcell.KeyEnd:
		return uv.Key{Code: uv.KeyEnd, Mod: mod}, true
	case k == tcell.KeyPgUp:
		return uv.Key{Code: uv.KeyPgUp, Mod: mod}, true
	case k == tcell.KeyPgDn:
		return uv.Key{Code: uv.KeyPgDown, Mod: mod}, true
	case k == tcell.KeyInsert:
		return uv.Key{Code: uv.KeyInsert, Mod: mod}, true
	case k == tcell.KeyF1:
		return uv.Key{Code: uv.KeyF1, Mod: mod}, true
	case k == tcell.KeyF2:
		return uv.Key{Code: uv.KeyF2, Mod: mod}, true
	case k == tcell.KeyF3:
		return uv.Key{Code: uv.KeyF3, Mod: mod}, true
	case k == tcell.KeyF4:
		return uv.Key{Code: uv.KeyF4, Mod: mod}, true
	case k == tcell.KeyF5:
		return uv.Key{Code: uv.KeyF5, Mod: mod}, true
	case k == tcell.KeyF6:
		return uv.Key{Code: uv.KeyF6, Mod: mod}, true
	case k == tcell.KeyF7:
		return uv.Key{Code: uv.KeyF7, Mod: mod}, true
	case k == tcell.KeyF8:
		return uv.Key{Code: uv.KeyF8, Mod: mod}, true
	case k == tcell.KeyF9:
		return uv.Key{Code: uv.KeyF9, Mod: mod}, true
	case k == tcell.KeyF10:
		return uv.Key{Code: uv.KeyF10, Mod: mod}, true
	case k == tcell.KeyF11:
		return uv.Key{Code: uv.KeyF11, Mod: mod}, true
	case k == tcell.KeyF12:
		return uv.Key{Code: uv.KeyF12, Mod: mod}, true
	case k == tcell.KeyRune:
		s := e.Str()
		if s == "" {
			return uv.Key{}, false
		}
		runes := []rune(s)
		return uv.Key{Code: runes[0], Text: s, Mod: mod}, true
	}
	return uv.Key{}, false
}
