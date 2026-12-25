package tui

import (
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	vt "github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v3"
)

func (a *App) uvCellStyle(us uv.Style) tcell.Style {
	return a.termUI.termCellStyle(terminal.StyleFromUV(us, nil))
}

func (a *App) uvCellStyleForSession(us uv.Style, sess *terminal.Session) tcell.Style {
	return a.termUI.termCellStyle(terminal.StyleFromUV(us, sess))
}

func vtCursorStyleToTcell(style vt.CursorStyle, blink bool) tcell.CursorStyle {
	switch style {
	case vt.CursorUnderline:
		return termCursorShapeToTcell(terminal.CursorShapeUnderline, blink)
	case vt.CursorBar:
		return termCursorShapeToTcell(terminal.CursorShapeBar, blink)
	default:
		return termCursorShapeToTcell(terminal.CursorShapeBlock, blink)
	}
}
