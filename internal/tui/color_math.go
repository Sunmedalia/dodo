package tui

import (
	tuicolor "dodo/internal/tui/color"

	"github.com/gdamore/tcell/v3"
)

func relativeLuminance(c tcell.Color) float64              { return tuicolor.RelativeLuminance(c) }
func contrastRatio(a, b tcell.Color) float64               { return tuicolor.ContrastRatio(a, b) }
func colorIsLightWCAG(c tcell.Color) bool                  { return tuicolor.IsLightWCAG(c) }
func rgbToOKLab(r, g, b uint8) (float64, float64, float64) { return tuicolor.RGBToOKLab(r, g, b) }
func oklabToRGB(L, a, ob float64) (uint8, uint8, uint8)    { return tuicolor.OKLabToRGB(L, a, ob) }
func mixOKLab(a, b tcell.Color, t float64) tcell.Color     { return tuicolor.MixOKLab(a, b, t) }
func ensureContrastOKLab(fg, bg tcell.Color, minRatio float64) tcell.Color {
	return tuicolor.EnsureContrastOKLab(fg, bg, minRatio)
}
func ensureContrastAgainstAll(fg tcell.Color, bgs []tcell.Color, minRatio float64) tcell.Color {
	return tuicolor.EnsureContrastAgainstAll(fg, bgs, minRatio)
}
func bestOnColor(bg tcell.Color) tcell.Color { return tuicolor.BestOnColor(bg) }
func ensureSelectionBG(bg, accent, fg tcell.Color, isLight bool) tcell.Color {
	return tuicolor.EnsureSelectionBG(bg, accent, fg, isLight)
}
