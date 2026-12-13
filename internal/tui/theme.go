package tui

import (
	"image/color"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/syntax"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

// Palette holds the semantic colors for the Warm Editorial Craft design system.
type Palette struct {
	BG            tcell.Color
	Surface       tcell.Color
	Raised        tcell.Color
	ChromeBG      tcell.Color
	FG            tcell.Color
	Muted         tcell.Color
	Disabled      tcell.Color
	Accent        tcell.Color
	OnAccent      tcell.Color
	Border        tcell.Color
	BorderFocus   tcell.Color
	Selection     tcell.Color
	Success       tcell.Color
	Warning       tcell.Color
	Danger        tcell.Color
	Info          tcell.Color
	DiffAddBG     tcell.Color
	DiffAddWordBG tcell.Color
	DiffAddFG     tcell.Color
	DiffDelBG     tcell.Color
	DiffDelWordBG tcell.Color
	DiffDelFG     tcell.Color
	CodeBG        tcell.Color
	InlineCodeBG  tcell.Color
	InlineCodeFG  tcell.Color
	TableHeaderBG tcell.Color
	QuoteBar      tcell.Color
	IsLight       bool
}

type Styles struct {
	Base        tcell.Style
	Surface     tcell.Style
	Raised      tcell.Style
	Chrome      tcell.Style
	Muted       tcell.Style
	Accent      tcell.Style
	AccentPill  tcell.Style
	Selection   tcell.Style
	Border      tcell.Style
	BorderFocus tcell.Style
	Success     tcell.Style
	SuccessPill tcell.Style
	Warning     tcell.Style
	WarningPill tcell.Style
	Danger      tcell.Style
	DangerPill  tcell.Style
	Info        tcell.Style
	DiffAdd     tcell.Style
	DiffAddWord tcell.Style
	DiffDel     tcell.Style
	DiffDelWord tcell.Style
	CodeBlock   tcell.Style
	CodeBorder  tcell.Style
	InlineCode  tcell.Style
	TableHeader tcell.Style
	QuoteBar    tcell.Style
	Link        tcell.Style
	Strike      tcell.Style
}

type terminalColorSource interface {
	DefaultColors() terminal.DefaultColors
	RequestColors()
}

func isTerminalAdaptiveTheme(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "auto" || n == "terminal-default"
}

func buildTheme(t config.Theme) (Palette, Styles) {
	return buildThemeWithColors(t, terminal.DefaultColors{})
}

func buildThemeWithColors(t config.Theme, termColors terminal.DefaultColors) (Palette, Styles) {
	bg := parseHexColor(t.Background, tcell.NewRGBColor(0x12, 0x11, 0x10))
	fg := parseHexColor(t.Foreground, tcell.NewRGBColor(0xED, 0xE8, 0xE1))
	accent := parseHexColor(t.Accent, tcell.NewRGBColor(0xE8, 0x7A, 0x48))

	themeName := strings.ToLower(strings.TrimSpace(t.Name))
	useTerminalPalette := themeName == "terminal-default"
	if isTerminalAdaptiveTheme(themeName) {
		if termColors.Background.Valid() {
			bg = termColors.Background
		}
		if colorIsLight(bg) {
			fg = tcell.NewRGBColor(0x24, 0x1F, 0x1C)
			accent = tcell.NewRGBColor(0xA8, 0x43, 0x18)
		}
		if termColors.Foreground.Valid() {
			fg = termColors.Foreground
		}
		if themeName == "auto" && !termColors.Background.Valid() {
			useTerminalPalette = true
		}
	}

	isLight := colorIsLight(bg)

	var p Palette
	p.BG = bg
	p.FG = fg
	p.Accent = accent
	p.IsLight = isLight

	if useTerminalPalette {
		p.BG = tcell.ColorDefault
		p.Surface = tcell.ColorDefault
		p.Raised = tcell.ColorDefault
		p.ChromeBG = tcell.ColorDefault
		p.FG = tcell.ColorDefault
		p.Muted = tcell.ColorGray
		p.Disabled = tcell.ColorDarkGray
		p.OnAccent = tcell.ColorBlack
		if isLight {
			p.OnAccent = tcell.ColorWhite
		}
		p.Border = tcell.ColorDarkGray
		p.BorderFocus = accent
		p.Selection = tcell.ColorNavy
		p.Success = tcell.ColorGreen
		p.Warning = tcell.ColorYellow
		p.Danger = tcell.ColorRed
		p.Info = tcell.ColorAqua
		p.DiffAddBG = tcell.ColorDefault
		p.DiffAddWordBG = tcell.ColorDarkGreen
		p.DiffAddFG = tcell.ColorGreen
		p.DiffDelBG = tcell.ColorDefault
		p.DiffDelWordBG = tcell.ColorMaroon
		p.DiffDelFG = tcell.ColorRed
		p.CodeBG = tcell.ColorDefault
		p.InlineCodeBG = tcell.ColorDefault
		p.InlineCodeFG = tcell.ColorAqua
		p.TableHeaderBG = tcell.ColorDefault
		p.QuoteBar = tcell.ColorDarkGray
	} else if isLight {
		p.Surface = mixColor(bg, fg, 5)
		p.Raised = mixColor(bg, fg, 10)
		p.ChromeBG = mixColor(bg, fg, 7)
		p.Muted = mixColor(fg, bg, 45)
		p.Disabled = mixColor(fg, bg, 65)
		p.OnAccent = tcell.NewRGBColor(0xFF, 0xFB, 0xF7)
		p.Border = mixColor(bg, fg, 18)
		p.BorderFocus = accent
		p.Selection = mixColor(bg, accent, 18)
		p.Success = tcell.NewRGBColor(0x1E, 0x7E, 0x48)
		p.Warning = tcell.NewRGBColor(0xB4, 0x5A, 0x0A)
		p.Danger = tcell.NewRGBColor(0xC2, 0x2F, 0x2F)
		p.Info = tcell.NewRGBColor(0x1F, 0x62, 0xA8)
		p.DiffAddBG = tcell.NewRGBColor(0xE2, 0xF2, 0xE6)
		p.DiffAddWordBG = tcell.NewRGBColor(0xBC, 0xE4, 0xC6)
		p.DiffAddFG = tcell.NewRGBColor(0x18, 0x61, 0x35)
		p.DiffDelBG = tcell.NewRGBColor(0xF8, 0xE2, 0xE2)
		p.DiffDelWordBG = tcell.NewRGBColor(0xF0, 0xB8, 0xB8)
		p.DiffDelFG = tcell.NewRGBColor(0xA8, 0x24, 0x24)
		p.CodeBG = mixColor(bg, fg, 6)
		p.InlineCodeBG = mixColor(bg, fg, 11)
		p.InlineCodeFG = mixColor(accent, fg, 35)
		p.TableHeaderBG = mixColor(bg, fg, 10)
		p.QuoteBar = mixColor(p.Border, accent, 45)
	} else {
		p.Surface = mixColor(bg, fg, 4)
		p.Raised = mixColor(bg, fg, 9)
		p.ChromeBG = mixColor(bg, fg, 5)
		p.Muted = mixColor(fg, bg, 42)
		p.Disabled = mixColor(fg, bg, 64)
		p.OnAccent = tcell.NewRGBColor(0x14, 0x11, 0x0F)
		p.Border = mixColor(bg, fg, 17)
		p.BorderFocus = accent
		p.Selection = mixColor(bg, accent, 22)
		p.Success = tcell.NewRGBColor(0x78, 0xC2, 0x7A)
		p.Warning = tcell.NewRGBColor(0xE6, 0xB4, 0x55)
		p.Danger = tcell.NewRGBColor(0xE0, 0x6C, 0x75)
		p.Info = tcell.NewRGBColor(0x73, 0xB8, 0xF1)
		p.DiffAddBG = tcell.NewRGBColor(0x1C, 0x2D, 0x20)
		p.DiffAddWordBG = tcell.NewRGBColor(0x2B, 0x4D, 0x32)
		p.DiffAddFG = tcell.NewRGBColor(0x8E, 0xDB, 0x93)
		p.DiffDelBG = tcell.NewRGBColor(0x33, 0x1D, 0x20)
		p.DiffDelWordBG = tcell.NewRGBColor(0x57, 0x2A, 0x30)
		p.DiffDelFG = tcell.NewRGBColor(0xF0, 0x88, 0x8F)
		p.CodeBG = mixColor(bg, fg, 5)
		p.InlineCodeBG = mixColor(bg, fg, 12)
		p.InlineCodeFG = mixColor(accent, fg, 45)
		p.TableHeaderBG = mixColor(bg, fg, 9)
		p.QuoteBar = mixColor(p.Border, accent, 45)
	}

	base := tcell.StyleDefault.Background(p.BG).Foreground(p.FG)
	st := Styles{
		Base:        base,
		Surface:     tcell.StyleDefault.Background(p.Surface).Foreground(p.FG),
		Raised:      tcell.StyleDefault.Background(p.Raised).Foreground(p.FG),
		Chrome:      tcell.StyleDefault.Background(p.ChromeBG).Foreground(p.FG),
		Muted:       base.Foreground(p.Muted),
		Accent:      base.Foreground(p.Accent),
		AccentPill:  tcell.StyleDefault.Background(p.Accent).Foreground(p.OnAccent).Bold(true),
		Selection:   tcell.StyleDefault.Background(p.Selection).Foreground(p.FG),
		Border:      base.Foreground(p.Border),
		BorderFocus: base.Foreground(p.BorderFocus),
		Success:     base.Foreground(p.Success),
		SuccessPill: tcell.StyleDefault.Background(p.Success).Foreground(p.OnAccent).Bold(true),
		Warning:     base.Foreground(p.Warning),
		WarningPill: tcell.StyleDefault.Background(p.Warning).Foreground(p.OnAccent).Bold(true),
		Danger:      base.Foreground(p.Danger),
		DangerPill:  tcell.StyleDefault.Background(p.Danger).Foreground(p.OnAccent).Bold(true),
		Info:        base.Foreground(p.Info),
		DiffAdd:     tcell.StyleDefault.Background(p.DiffAddBG).Foreground(p.DiffAddFG),
		DiffAddWord: tcell.StyleDefault.Background(p.DiffAddWordBG).Foreground(p.DiffAddFG).Bold(true),
		DiffDel:     tcell.StyleDefault.Background(p.DiffDelBG).Foreground(p.DiffDelFG),
		DiffDelWord: tcell.StyleDefault.Background(p.DiffDelWordBG).Foreground(p.DiffDelFG).Bold(true),
		CodeBlock:   tcell.StyleDefault.Background(p.CodeBG).Foreground(p.FG),
		CodeBorder:  tcell.StyleDefault.Background(p.CodeBG).Foreground(p.Border),
		InlineCode:  tcell.StyleDefault.Background(p.InlineCodeBG).Foreground(p.InlineCodeFG),
		TableHeader: tcell.StyleDefault.Background(p.TableHeaderBG).Foreground(p.FG).Bold(true),
		QuoteBar:    base.Foreground(p.QuoteBar),
		Link:        base.Foreground(p.Info).Underline(true),
		Strike:      base.Foreground(p.Muted).StrikeThrough(true),
	}
	return p, st
}

func colorIsLight(c tcell.Color) bool {
	if !c.Valid() {
		return false
	}
	r, g, b := c.RGB()
	lum := (299*int(r) + 587*int(g) + 114*int(b)) / 1000
	return lum > 128
}

func tcellColorToStd(c tcell.Color) color.Color {
	if !c.Valid() || c == tcell.ColorDefault || c == tcell.ColorReset {
		return nil
	}
	r, g, b := c.RGB()
	return color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}
}

func clientTerminalColors(c *attachedClient) (colors terminal.DefaultColors, fromOSC bool) {
	if c == nil {
		return terminal.DefaultColors{}, false
	}
	if c.colorTTY != nil {
		actual := c.colorTTY.DefaultColors()
		if actual.Foreground.Valid() || actual.Background.Valid() {
			if c.colorFGBG != "" {
				env := terminal.ColorsFromEnvValue(c.colorFGBG)
				if !actual.Foreground.Valid() {
					actual.Foreground = env.Foreground
				}
				if !actual.Background.Valid() {
					actual.Background = env.Background
				}
			}
			return actual, true
		}
	}
	if c.colorFGBG != "" {
		return terminal.ColorsFromEnvValue(c.colorFGBG), false
	}
	return terminal.DefaultColors{}, false
}

func (a *App) readTerminalColors() terminal.DefaultColors {
	if a.mirror != nil {
		// Prefer the active attaching client, then fall back to attached clients
		// in order — always taking FG/BG from a single client so light and dark
		// terminals never produce a low-contrast hybrid palette.
		var ordered []*attachedClient
		if a.activeClientID != 0 {
			if c := a.mirror.find(a.activeClientID); c != nil {
				ordered = append(ordered, c)
			}
		}
		for _, c := range a.mirror.clients {
			if c.id != a.activeClientID {
				ordered = append(ordered, c)
			}
		}
		var envFallback terminal.DefaultColors
		hasEnvFallback := false
		for _, c := range ordered {
			cand, fromOSC := clientTerminalColors(c)
			if fromOSC {
				return cand
			}
			if !hasEnvFallback && (cand.Background.Valid() || cand.Foreground.Valid()) {
				envFallback = cand
				hasEnvFallback = true
			}
		}
		return envFallback
	}
	colors := terminal.ColorsFromEnv()
	src := a.colorSource
	if src == nil && a.rawScreen != nil {
		if tty, ok := a.rawScreen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				src = cs
			}
		}
	}
	if src != nil {
		actual := src.DefaultColors()
		if actual.Foreground.Valid() {
			colors.Foreground = actual.Foreground
		}
		if actual.Background.Valid() {
			colors.Background = actual.Background
		}
	}
	return colors
}

func (a *App) requestTerminalColors() {
	if a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c.colorTTY != nil {
				c.colorTTY.RequestColors()
			}
		}
		return
	}
	src := a.colorSource
	if src == nil && a.rawScreen != nil {
		if tty, ok := a.rawScreen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				src = cs
			}
		}
	}
	if src != nil {
		src.RequestColors()
	}
}

func (a *App) syncAdaptiveTerminalColors() {
	if a.mgr == nil || !isTerminalAdaptiveTheme(a.cfg.Theme.Name) {
		return
	}
	fg := tcellColorToStd(a.terminalColors.Foreground)
	bg := tcellColorToStd(a.terminalColors.Background)
	if strings.EqualFold(strings.TrimSpace(a.cfg.Theme.Name), "auto") {
		if pfg := tcellColorToStd(a.palette.FG); pfg != nil {
			fg = pfg
		}
		if pbg := tcellColorToStd(a.palette.BG); pbg != nil {
			bg = pbg
		}
	}
	a.mgr.SetTerminalDefaultColors(fg, bg)
}

func (a *App) refreshTerminalTheme() {
	if !isTerminalAdaptiveTheme(a.cfg.Theme.Name) {
		return
	}
	actual := a.readTerminalColors()
	if actual == a.terminalColors {
		return
	}
	a.terminalColors = actual
	a.palette, a.styles = buildThemeWithColors(a.cfg.Theme, actual)
	a.syncAdaptiveTerminalColors()
}

func parseHexColor(hex string, fallback tcell.Color) tcell.Color {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return tcell.NewRGBColor(int32((v>>16)&0xff), int32((v>>8)&0xff), int32(v&0xff))
}

func mixColor(a, b tcell.Color, pct int) tcell.Color {
	if !a.Valid() || !b.Valid() {
		return a
	}
	ar, ag, ab := a.RGB()
	br, bg, bb := b.RGB()
	r := (int(ar)*(100-pct) + int(br)*pct) / 100
	g := (int(ag)*(100-pct) + int(bg)*pct) / 100
	bl := (int(ab)*(100-pct) + int(bb)*pct) / 100
	return tcell.NewRGBColor(int32(r), int32(g), int32(bl))
}

// syntaxStyle maps a lightweight syntax.TokenKind into a theme-harmonized style.
func (p Palette) syntaxStyle(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
	base := tcell.StyleDefault.Background(bg).Foreground(p.FG)
	switch tok {
	case syntax.TokenComment:
		return base.Foreground(p.Muted).Italic(true)
	case syntax.TokenKeyword:
		return base.Foreground(p.Accent).Bold(true)
	case syntax.TokenString:
		return base.Foreground(p.Success)
	case syntax.TokenNumber:
		return base.Foreground(p.Warning)
	case syntax.TokenFunction:
		return base.Foreground(p.Info)
	case syntax.TokenType:
		return base.Foreground(p.Warning)
	case syntax.TokenDecorator:
		return base.Foreground(p.Accent)
	case syntax.TokenOperator:
		return base.Foreground(p.Muted)
	default:
		return base
	}
}
