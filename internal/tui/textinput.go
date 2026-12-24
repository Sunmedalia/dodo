package tui

import (
	"dodo/internal/tui/composer"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// TextInput wraps composer.TextInput with App-backed rendering.
type TextInput struct {
	composer.TextInput
}

// Render draws the single-line input inside [x, x+width) on row y, scrolling
// horizontally to keep the cursor visible, and returns the screen X coordinate
// where the terminal cursor should be placed.
func (ti *TextInput) Render(a *App, x, y, width int, style, placeholderSt tcell.Style, placeholder string, secret bool) int {
	if width <= 0 {
		return x
	}
	runes := ti.Runes()
	if len(runes) == 0 {
		ti.SetScrollX(0)
		if placeholder != "" {
			a.put(x, y, width, a.fit(a.cleanASCII(placeholder), width), placeholderSt)
		}
		return x
	}

	type cluster struct {
		str      string
		width    int
		colStart int
	}
	var clusters []cluster
	g := uniseg.NewGraphemes(string(runes))
	runePos := 0
	colPos := 0
	cursorCol := 0
	cursorWidth := 1
	cursorFound := false
	cursor := ti.Cursor()
	for g.Next() {
		gr := g.Str()
		rc := len([]rune(gr))
		disp := gr
		gw := max(1, g.Width())
		if secret {
			disp = a.secretMask()
			gw = max(1, displayWidth(disp))
		}
		if !cursorFound && cursor <= runePos {
			cursorCol = colPos
			cursorWidth = gw
			cursorFound = true
		}
		clusters = append(clusters, cluster{
			str:      disp,
			width:    gw,
			colStart: colPos,
		})
		runePos += rc
		colPos += gw
	}
	if !cursorFound {
		cursorCol = colPos
		cursorWidth = 1
	}

	scrollX := ti.ScrollX()
	visibleSpan := max(1, width-1)
	if cursorCol < scrollX {
		scrollX = cursorCol
	} else if cursorCol+cursorWidth > scrollX+width {
		scrollX = cursorCol + cursorWidth - width
	} else if cursorCol > scrollX+visibleSpan {
		scrollX = cursorCol - visibleSpan
	}
	if scrollX < 0 {
		scrollX = 0
	}
	ti.SetScrollX(scrollX)

	drawSt := style
	if ti.SelectedAll() {
		drawSt = a.styles.Selection
	}
	for _, c := range clusters {
		if c.colStart+c.width <= scrollX {
			continue
		}
		if c.colStart < scrollX {
			continue
		}
		dx := c.colStart - scrollX
		if dx+c.width > width {
			break
		}
		if a.screen != nil {
			a.screen.Put(x+dx, y, c.str, drawSt)
		}
	}

	cx := x + cursorCol - scrollX
	if cx < x {
		cx = x
	}
	if cx >= x+width {
		cx = x + width - 1
	}
	return cx
}

func prevWordBoundary(runes []rune, cursor int) int {
	return composer.PrevWordBoundary(runes, cursor)
}

func nextWordBoundary(runes []rune, cursor int) int {
	return composer.NextWordBoundary(runes, cursor)
}
