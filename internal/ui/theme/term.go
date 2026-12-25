package theme

import "github.com/gdamore/tcell/v3"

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
)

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
