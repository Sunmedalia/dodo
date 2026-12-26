package theme

import (
	"dodo/internal/term/color"
	"github.com/gdamore/tcell/v3"
)

// Compact wire-format terminal color encoding tags.
// Mirrors the compact terminal frame encoding without coupling to backend port packages.
const (
	TermColorDefault   uint32 = 0
	TermColorIndexed   uint32 = 0x01000000 // low 8 bits = 256-color palette index (0..255)
	TermColorTrueColor uint32 = 0x02000000 // low 24 bits = 0xRRGGBB
	TermColorTagMask   uint32 = 0xFF000000
	TermColorValueMask uint32 = 0x00FFFFFF
)

// Compact wire-format terminal cell attribute bitmask.
const (
	TermAttrBold uint16 = 1 << iota
	TermAttrDim
	TermAttrItalic
	TermAttrUnderline
	TermAttrBlink
	TermAttrReverse
	TermAttrStrike
	TermAttrCurlyUnderline
	TermAttrDoubleUnderline
	TermAttrDottedUnderline
	TermAttrDashedUnderline
	TermAttrConceal
)

// ColorLuminanceDiff returns the approximate perceived luminance delta (0..255)
// between two RGB tcell colors (or 255 if either is non-RGB).
func ColorLuminanceDiff(a, b tcell.Color) int {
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

// DecodeTermColor converts a compact uint32 terminal color tag into a tcell.Color.
// Tag 0 returns fallback; 0x01000000|idx decodes 256-color palette index;
// 0x02000000|rgb decodes 24-bit truecolor. Unknown tags return fallback.
func DecodeTermColor(encoded uint32, fallback tcell.Color) tcell.Color {
	if encoded == TermColorDefault {
		return fallback
	}
	switch encoded & TermColorTagMask {
	case TermColorIndexed:
		return tcell.PaletteColor(int(encoded & 0xFF))
	case TermColorTrueColor:
		r := int32((encoded >> 16) & 0xFF)
		g := int32((encoded >> 8) & 0xFF)
		b := int32(encoded & 0xFF)
		return tcell.NewRGBColor(r, g, b)
	default:
		return fallback
	}
}

// DecodeTermColorWithTheme converts a compact uint32 terminal color tag into a
// tcell.Color, remapping ANSI 0..15 indices onto th.ANSI when the active theme
// defines a theme palette (neither terminal-default nor NO_COLOR).
func DecodeTermColorWithTheme(encoded uint32, fallback tcell.Color, th Theme) tcell.Color {
	if th.NoColor {
		return tcell.ColorDefault
	}
	if encoded == TermColorDefault {
		return fallback
	}
	switch encoded & TermColorTagMask {
	case TermColorIndexed:
		idx := int(encoded & 0xFF)
		if idx >= 0 && idx < 16 && !th.UseTerminalPalette && !th.LowColor {
			if c := th.ANSI[idx]; c.Valid() && c != tcell.ColorDefault {
				return c
			}
		}
		return tcell.PaletteColor(idx)
	case TermColorTrueColor:
		r := int32((encoded >> 16) & 0xFF)
		g := int32((encoded >> 8) & 0xFF)
		b := int32(encoded & 0xFF)
		return tcell.NewRGBColor(r, g, b)
	default:
		return fallback
	}
}

// ApplyTermAttrs applies compact terminal cell attribute bits onto base.
func ApplyTermAttrs(base tcell.Style, attrs uint16) tcell.Style {
	if attrs == 0 {
		return base
	}
	st := base
	if attrs&TermAttrBold != 0 {
		st = st.Bold(true)
	}
	if attrs&TermAttrDim != 0 {
		st = st.Dim(true)
	}
	if attrs&TermAttrItalic != 0 {
		st = st.Italic(true)
	}
	if attrs&TermAttrBlink != 0 {
		st = st.Blink(true)
	}
	if attrs&TermAttrReverse != 0 {
		st = st.Reverse(true)
	}
	if attrs&TermAttrStrike != 0 {
		st = st.StrikeThrough(true)
	}
	switch {
	case attrs&TermAttrCurlyUnderline != 0:
		st = st.Underline(tcell.UnderlineStyleCurly)
	case attrs&TermAttrDoubleUnderline != 0:
		st = st.Underline(tcell.UnderlineStyleDouble)
	case attrs&TermAttrDottedUnderline != 0:
		st = st.Underline(tcell.UnderlineStyleDotted)
	case attrs&TermAttrDashedUnderline != 0:
		st = st.Underline(tcell.UnderlineStyleDashed)
	case attrs&TermAttrUnderline != 0:
		st = st.Underline(tcell.UnderlineStyleSolid)
	}
	return st
}

// BlockCursorStyle computes a legible block cursor style from the underlying
// cell style, guarding against invisible reverse-video cursors when FG/BG
// lack contrast or fall back to ColorDefault on transparent canvases.
func BlockCursorStyle(cellSt tcell.Style, th Theme) tcell.Style {
	if th.NoColor || th.UseTerminalPalette {
		return cellSt.Reverse(!cellSt.HasReverse())
	}
	fg := cellSt.GetForeground()
	bg := cellSt.GetBackground()
	effFG := fg
	if !effFG.Valid() || effFG == tcell.ColorDefault {
		effFG = th.TextPrimary
	}
	effBG := bg
	if !effBG.Valid() || effBG == tcell.ColorDefault {
		effBG = th.EffectiveBG()
	}
	if effFG.IsRGB() && effBG.IsRGB() && color.ContrastRatio(effFG, effBG) < 3.0 {
		curBG := th.Accent
		if !curBG.Valid() || curBG == tcell.ColorDefault {
			curBG = th.TextPrimary
		}
		return tcell.StyleDefault.Background(curBG).Foreground(color.BestOnColor(curBG))
	}
	return cellSt.Reverse(!cellSt.HasReverse())
}
