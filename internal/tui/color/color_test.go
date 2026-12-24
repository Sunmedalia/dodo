package color

import (
	"math"
	"testing"

	"github.com/gdamore/tcell/v3"
)

func TestContrastRatioAndLuminance(t *testing.T) {
	black := tcell.NewRGBColor(0, 0, 0)
	white := tcell.NewRGBColor(255, 255, 255)

	if cr := ContrastRatio(black, white); math.Abs(cr-21.0) > 0.01 {
		t.Fatalf("ContrastRatio(black, white) = %.3f, want ~21.0", cr)
	}
	if cr := ContrastRatio(white, black); math.Abs(cr-21.0) > 0.01 {
		t.Fatalf("ContrastRatio must be symmetric, got %.3f", cr)
	}
	if IsLightWCAG(black) {
		t.Fatal("black must not be light")
	}
	if !IsLightWCAG(white) {
		t.Fatal("white must be light")
	}
}

func TestMixAndOKLabRoundTrip(t *testing.T) {
	a := tcell.NewRGBColor(0x20, 0x40, 0x80)
	b := tcell.NewRGBColor(0xE0, 0xA0, 0x40)
	if got := MixOKLab(a, b, 0); got != a {
		t.Fatalf("MixOKLab t=0 got %v want %v", got, a)
	}
	if got := MixOKLab(a, b, 1); got != b {
		t.Fatalf("MixOKLab t=1 got %v want %v", got, b)
	}
	L, oa, ob := RGBToOKLab(0x33, 0x88, 0xCC)
	r, g, bl := OKLabToRGB(L, oa, ob)
	if math.Abs(float64(r)-0x33) > 1 || math.Abs(float64(g)-0x88) > 1 || math.Abs(float64(bl)-0xCC) > 1 {
		t.Fatalf("OKLab round-trip drift: got (%d,%d,%d)", r, g, bl)
	}
}

func TestEnsureContrastAndBestOnColor(t *testing.T) {
	bgDark := tcell.NewRGBColor(0x18, 0x18, 0x1B)
	lowFG := tcell.NewRGBColor(0x30, 0x30, 0x36)
	adj := EnsureContrastOKLab(lowFG, bgDark, 4.5)
	if cr := ContrastRatio(adj, bgDark); cr < 4.5 {
		t.Fatalf("EnsureContrastOKLab dark bg ratio %.2f < 4.5", cr)
	}

	bgLight := tcell.NewRGBColor(0xFA, 0xFA, 0xFA)
	adjL := EnsureContrastOKLab(tcell.NewRGBColor(0xCC, 0xCC, 0xCC), bgLight, 4.5)
	if cr := ContrastRatio(adjL, bgLight); cr < 4.5 {
		t.Fatalf("EnsureContrastOKLab light bg ratio %.2f < 4.5", cr)
	}

	for _, bg := range []tcell.Color{
		tcell.NewRGBColor(0x00, 0x00, 0x00),
		tcell.NewRGBColor(0xFF, 0xFF, 0xFF),
		tcell.NewRGBColor(0x77, 0x77, 0x77),
		tcell.NewRGBColor(0x25, 0x63, 0xEB),
		tcell.NewRGBColor(0xF5, 0x9E, 0x0B),
	} {
		on := BestOnColor(bg)
		if cr := ContrastRatio(on, bg); cr < 4.5 {
			t.Fatalf("BestOnColor(%v) = %v ratio %.2f < 4.5", bg, on, cr)
		}
	}

	sel := EnsureSelectionBG(bgDark, tcell.NewRGBColor(0x3B, 0x82, 0xF6), tcell.NewRGBColor(0xF4, 0xF4, 0xF5), false)
	if cr := ContrastRatio(tcell.NewRGBColor(0xF4, 0xF4, 0xF5), sel); cr < 4.5 {
		t.Fatalf("EnsureSelectionBG contrast %.2f < 4.5", cr)
	}
}
