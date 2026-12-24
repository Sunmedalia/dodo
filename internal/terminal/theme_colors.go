package terminal

import (
	"image/color"
	"strconv"
	"strings"
)

// ThemeColors carries the resolved default foreground/background, ANSI 0-15
// palette, and dark/light polarity synchronized into embedded PTYs.
type ThemeColors struct {
	FG           color.Color
	BG           color.Color
	Palette      *[16]color.Color
	IsLight      bool
	IsLightKnown bool
}

// ParseHexColor parses a #RGB or #RRGGBB hex string into an opaque color.Color.
func ParseHexColor(raw string) color.Color {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return nil
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return nil
	}
	return color.RGBA{R: uint8((v >> 16) & 0xff), G: uint8((v >> 8) & 0xff), B: uint8(v & 0xff), A: 0xff}
}

// ThemeColorsFromHex converts theme name + hex foreground/background/ANSI strings
// into ThemeColors. Returns an empty ThemeColors for "terminal-default".
func ThemeColorsFromHex(name, fgHex, bgHex string, ansi [16]string) ThemeColors {
	if strings.EqualFold(strings.TrimSpace(name), "terminal-default") {
		return ThemeColors{}
	}
	fg := ParseHexColor(fgHex)
	bg := ParseHexColor(bgHex)
	var pal [16]color.Color
	hasPal := false
	for i := range 16 {
		if c := ParseHexColor(ansi[i]); c != nil {
			pal[i] = c
			hasPal = true
		}
	}
	var palPtr *[16]color.Color
	if hasPal {
		palPtr = &pal
	}
	isLight := false
	if bg != nil {
		r, g, b, _ := bg.RGBA()
		isLight = (299*int(r>>8)+587*int(g>>8)+114*int(b>>8))/1000 > 128
	}
	return ThemeColors{FG: fg, BG: bg, Palette: palPtr, IsLight: isLight, IsLightKnown: bg != nil}
}

// ApplyThemeColors updates the session's default fg/bg, ANSI palette, and polarity.
func (s *Session) ApplyThemeColors(tc ThemeColors) {
	if s == nil {
		return
	}
	s.SetThemeColors(tc.FG, tc.BG, tc.Palette, tc.IsLight)
}
