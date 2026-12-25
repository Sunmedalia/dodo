package clientapp

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/tui/md"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// ThemeName identifies a built-in semantic color theme preset for clientapp.
type ThemeName string

const (
	ThemeDark  ThemeName = "dark"
	ThemeLight ThemeName = "light"
)

// Theme defines cohesive semantic style tokens for every clientapp surface.
type Theme struct {
	Name    ThemeName
	IsLight bool

	// Core text & chrome surfaces
	Base        tcell.Style
	Muted       tcell.Style
	HeaderBar   tcell.Style
	HeaderMeta  tcell.Style
	TabBar      tcell.Style
	ActiveTab   tcell.Style
	Divider     tcell.Style
	DraftPrefix tcell.Style
	DraftText   tcell.Style
	FooterBar   tcell.Style
	FooterKey   tcell.Style
	FooterHint  tcell.Style
	StatusToast tcell.Style
	StatusError tcell.Style

	// Pane borders, titles, and overlays
	BorderActive     tcell.Style
	BorderInactive   tcell.Style
	TitleActive      tcell.Style
	TitleInactive    tcell.Style
	OverlayBG        tcell.Style
	OverlaySelection tcell.Style

	// Semantic accents & view states
	Accent      tcell.Style
	Info        tcell.Style
	Success     tcell.Style
	Warning     tcell.Style
	Danger      tcell.Style
	Selected    tcell.Style
	UserRole    tcell.Style
	ToolNeutral tcell.Style
	Permission  tcell.Style
	TermInput   tcell.Style
	TermLineSel tcell.Style

	// Diff & review
	DiffAdd    tcell.Style
	DiffDel    tcell.Style
	DiffCtx    tcell.Style
	DiffHunk   tcell.Style
	DiffHunkHi tcell.Style

	// Search bar & match highlights
	SearchBar          tcell.Style
	SearchQuery        tcell.Style
	SearchMatch        tcell.Style
	SearchMatchCurrent tcell.Style
	SearchCounter      tcell.Style
	SearchNoMatch      tcell.Style

	// Connection status pills & banner
	ConnConnected    tcell.Style
	ConnReconnecting tcell.Style
	ConnDisconnected tcell.Style
	ConnBannerWarn   tcell.Style
	ConnBannerError  tcell.Style

	// Markdown tokens
	MDPalette md.Palette
	MDStyles  md.Styles
}

// ResolveTheme returns the built-in Theme matching name, defaulting to DarkTheme.
func ResolveTheme(name ThemeName) Theme {
	if strings.EqualFold(strings.TrimSpace(string(name)), string(ThemeLight)) {
		return LightTheme()
	}
	return DarkTheme()
}

// DarkTheme returns the default high-contrast dark theme preset.
func DarkTheme() Theme {
	hdrBG := tcell.NewRGBColor(24, 30, 42)
	ftrBG := tcell.NewRGBColor(20, 25, 35)
	ovlBG := tcell.NewRGBColor(22, 27, 36)
	fg := tcell.NewRGBColor(230, 237, 243)
	muted := tcell.NewRGBColor(139, 148, 158)
	borderInact := tcell.NewRGBColor(72, 82, 98)
	accent := tcell.NewRGBColor(88, 166, 255)
	info := tcell.NewRGBColor(57, 197, 207)
	success := tcell.NewRGBColor(63, 185, 80)
	warning := tcell.NewRGBColor(210, 153, 34)
	danger := tcell.NewRGBColor(248, 81, 73)
	matchBG := tcell.NewRGBColor(102, 80, 18)
	matchCurBG := tcell.NewRGBColor(240, 180, 41)
	darkInk := tcell.NewRGBColor(13, 17, 23)
	selBG := tcell.NewRGBColor(35, 52, 78)

	base := tcell.StyleDefault
	return Theme{
		Name:    ThemeDark,
		IsLight: false,

		Base:        base,
		Muted:       base.Foreground(muted),
		HeaderBar:   tcell.StyleDefault.Foreground(fg).Background(hdrBG).Bold(true),
		HeaderMeta:  tcell.StyleDefault.Foreground(muted).Background(hdrBG),
		TabBar:      base.Foreground(muted),
		ActiveTab:   base.Foreground(accent).Bold(true),
		Divider:     base.Foreground(borderInact),
		DraftPrefix: base.Foreground(accent).Bold(true),
		DraftText:   base,
		FooterBar:   tcell.StyleDefault.Foreground(muted).Background(ftrBG),
		FooterKey:   tcell.StyleDefault.Foreground(accent).Background(ftrBG).Bold(true),
		FooterHint:  tcell.StyleDefault.Foreground(muted).Background(ftrBG),
		StatusToast: tcell.StyleDefault.Foreground(success).Background(ftrBG).Bold(true),
		StatusError: tcell.StyleDefault.Foreground(danger).Background(ftrBG).Bold(true),

		BorderActive:     base.Foreground(accent),
		BorderInactive:   base.Foreground(borderInact),
		TitleActive:      base.Foreground(accent).Bold(true),
		TitleInactive:    base.Foreground(muted).Bold(true),
		OverlayBG:        tcell.StyleDefault.Foreground(fg).Background(ovlBG),
		OverlaySelection: tcell.StyleDefault.Foreground(accent).Background(selBG).Bold(true),

		Accent:      base.Foreground(accent),
		Info:        base.Foreground(info),
		Success:     base.Foreground(success),
		Warning:     base.Foreground(warning),
		Danger:      base.Foreground(danger),
		Selected:    base.Foreground(accent).Bold(true),
		UserRole:    base.Foreground(fg).Bold(true),
		ToolNeutral: base.Foreground(muted),
		Permission:  base.Foreground(warning).Bold(true),
		TermInput:   base.Foreground(success).Bold(true),
		TermLineSel: tcell.StyleDefault.Foreground(fg).Background(selBG),

		DiffAdd:    base.Foreground(success),
		DiffDel:    base.Foreground(danger),
		DiffCtx:    base.Foreground(muted),
		DiffHunk:   base.Foreground(info),
		DiffHunkHi: base.Foreground(info).Bold(true),

		SearchBar:          tcell.StyleDefault.Foreground(fg).Background(hdrBG),
		SearchQuery:        tcell.StyleDefault.Foreground(accent).Background(hdrBG).Bold(true),
		SearchMatch:        tcell.StyleDefault.Foreground(fg).Background(matchBG),
		SearchMatchCurrent: tcell.StyleDefault.Foreground(darkInk).Background(matchCurBG).Bold(true),
		SearchCounter:      tcell.StyleDefault.Foreground(info).Background(hdrBG).Bold(true),
		SearchNoMatch:      tcell.StyleDefault.Foreground(danger).Background(hdrBG).Bold(true),

		ConnConnected:    tcell.StyleDefault.Foreground(success).Background(hdrBG).Bold(true),
		ConnReconnecting: tcell.StyleDefault.Foreground(darkInk).Background(warning).Bold(true),
		ConnDisconnected: tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(danger).Bold(true),
		ConnBannerWarn:   tcell.StyleDefault.Foreground(warning).Background(ftrBG).Bold(true),
		ConnBannerError:  tcell.StyleDefault.Foreground(danger).Background(ftrBG).Bold(true),

		MDPalette: md.Palette{
			FG:            tcell.ColorDefault,
			Muted:         muted,
			Disabled:      borderInact,
			Border:        borderInact,
			Accent:        accent,
			Info:          info,
			Success:       success,
			Warning:       warning,
			CodeBG:        tcell.ColorDefault,
			TableHeaderBG: tcell.ColorDefault,
			InlineCodeFG:  info,
		},
		MDStyles: md.Styles{
			Base:        base,
			Surface:     base,
			Muted:       base.Foreground(muted),
			Border:      base.Foreground(borderInact),
			Accent:      base.Foreground(accent),
			Info:        base.Foreground(info),
			Success:     base.Foreground(success),
			QuoteBar:    base.Foreground(borderInact),
			CodeBlock:   base.Foreground(tcell.NewRGBColor(201, 209, 217)),
			InlineCode:  base.Foreground(info).Bold(true),
			TableHeader: base.Bold(true),
			DiffAdd:     base.Foreground(success),
			DiffDel:     base.Foreground(danger),
		},
	}
}

// LightTheme returns a crisp high-contrast light theme preset.
func LightTheme() Theme {
	hdrBG := tcell.NewRGBColor(234, 238, 242)
	ftrBG := tcell.NewRGBColor(240, 243, 246)
	ovlBG := tcell.NewRGBColor(246, 248, 250)
	fg := tcell.NewRGBColor(31, 35, 40)
	muted := tcell.NewRGBColor(87, 96, 106)
	borderInact := tcell.NewRGBColor(175, 184, 193)
	accent := tcell.NewRGBColor(9, 105, 218)
	info := tcell.NewRGBColor(5, 80, 174)
	success := tcell.NewRGBColor(26, 127, 55)
	warning := tcell.NewRGBColor(154, 103, 0)
	danger := tcell.NewRGBColor(207, 34, 46)
	matchBG := tcell.NewRGBColor(255, 242, 168)
	matchCurBG := tcell.NewRGBColor(212, 167, 44)
	selBG := tcell.NewRGBColor(218, 235, 255)

	base := tcell.StyleDefault.Foreground(fg)
	return Theme{
		Name:    ThemeLight,
		IsLight: true,

		Base:        base,
		Muted:       base.Foreground(muted),
		HeaderBar:   tcell.StyleDefault.Foreground(fg).Background(hdrBG).Bold(true),
		HeaderMeta:  tcell.StyleDefault.Foreground(muted).Background(hdrBG),
		TabBar:      base.Foreground(muted),
		ActiveTab:   base.Foreground(accent).Bold(true),
		Divider:     base.Foreground(borderInact),
		DraftPrefix: base.Foreground(accent).Bold(true),
		DraftText:   base,
		FooterBar:   tcell.StyleDefault.Foreground(muted).Background(ftrBG),
		FooterKey:   tcell.StyleDefault.Foreground(accent).Background(ftrBG).Bold(true),
		FooterHint:  tcell.StyleDefault.Foreground(muted).Background(ftrBG),
		StatusToast: tcell.StyleDefault.Foreground(success).Background(ftrBG).Bold(true),
		StatusError: tcell.StyleDefault.Foreground(danger).Background(ftrBG).Bold(true),

		BorderActive:     base.Foreground(accent),
		BorderInactive:   base.Foreground(borderInact),
		TitleActive:      base.Foreground(accent).Bold(true),
		TitleInactive:    base.Foreground(muted).Bold(true),
		OverlayBG:        tcell.StyleDefault.Foreground(fg).Background(ovlBG),
		OverlaySelection: tcell.StyleDefault.Foreground(accent).Background(selBG).Bold(true),

		Accent:      base.Foreground(accent),
		Info:        base.Foreground(info),
		Success:     base.Foreground(success),
		Warning:     base.Foreground(warning),
		Danger:      base.Foreground(danger),
		Selected:    base.Foreground(accent).Bold(true),
		UserRole:    base.Foreground(fg).Bold(true),
		ToolNeutral: base.Foreground(muted),
		Permission:  base.Foreground(warning).Bold(true),
		TermInput:   base.Foreground(success).Bold(true),
		TermLineSel: tcell.StyleDefault.Foreground(fg).Background(selBG),

		DiffAdd:    base.Foreground(success),
		DiffDel:    base.Foreground(danger),
		DiffCtx:    base.Foreground(muted),
		DiffHunk:   base.Foreground(info),
		DiffHunkHi: base.Foreground(info).Bold(true),

		SearchBar:          tcell.StyleDefault.Foreground(fg).Background(hdrBG),
		SearchQuery:        tcell.StyleDefault.Foreground(accent).Background(hdrBG).Bold(true),
		SearchMatch:        tcell.StyleDefault.Foreground(fg).Background(matchBG),
		SearchMatchCurrent: tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(matchCurBG).Bold(true),
		SearchCounter:      tcell.StyleDefault.Foreground(info).Background(hdrBG).Bold(true),
		SearchNoMatch:      tcell.StyleDefault.Foreground(danger).Background(hdrBG).Bold(true),

		ConnConnected:    tcell.StyleDefault.Foreground(success).Background(hdrBG).Bold(true),
		ConnReconnecting: tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(warning).Bold(true),
		ConnDisconnected: tcell.StyleDefault.Foreground(tcell.ColorWhite).Background(danger).Bold(true),
		ConnBannerWarn:   tcell.StyleDefault.Foreground(warning).Background(ftrBG).Bold(true),
		ConnBannerError:  tcell.StyleDefault.Foreground(danger).Background(ftrBG).Bold(true),

		MDPalette: md.Palette{
			FG:            fg,
			Muted:         muted,
			Disabled:      borderInact,
			Border:        borderInact,
			Accent:        accent,
			Info:          info,
			Success:       success,
			Warning:       warning,
			CodeBG:        tcell.ColorDefault,
			TableHeaderBG: tcell.ColorDefault,
			InlineCodeFG:  info,
		},
		MDStyles: md.Styles{
			Base:        base,
			Surface:     base,
			Muted:       base.Foreground(muted),
			Border:      base.Foreground(borderInact),
			Accent:      base.Foreground(accent),
			Info:        base.Foreground(info),
			Success:     base.Foreground(success),
			QuoteBar:    base.Foreground(borderInact),
			CodeBlock:   base.Foreground(tcell.NewRGBColor(36, 41, 47)),
			InlineCode:  base.Foreground(info).Bold(true),
			TableHeader: base.Bold(true),
			DiffAdd:     base.Foreground(success),
			DiffDel:     base.Foreground(danger),
		},
	}
}

// Theme returns the active semantic Theme for this client.
func (a *App) Theme() Theme {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.theme.Name == "" {
		return DarkTheme()
	}
	return a.theme
}

// SetTheme switches the active semantic Theme preset (dark or light) and updates Markdown rendering.
func (a *App) SetTheme(name ThemeName) {
	th := ResolveTheme(name)
	a.mu.Lock()
	a.theme = th
	a.status.setToast(&a.view, "Theme: "+string(th.Name))
	a.mu.Unlock()
	a.agent.SetTheme(th)
}

// ToggleTheme switches between Dark and Light presets.
func (a *App) ToggleTheme() ThemeName {
	a.mu.Lock()
	next := ThemeLight
	if a.theme.IsLight {
		next = ThemeDark
	}
	th := ResolveTheme(next)
	a.theme = th
	a.status.setToast(&a.view, "Theme: "+string(th.Name))
	a.mu.Unlock()
	a.agent.SetTheme(th)
	return next
}

func newClientMDRendererWithTheme(th Theme) *md.Renderer {
	if th.Name == "" {
		th = DarkTheme()
	}
	return md.NewRenderer(th.MDPalette, th.MDStyles, md.Callbacks{}, true)
}

func fillRow(scr tcell.Screen, y, w int, style tcell.Style) {
	if scr == nil || y < 0 || w <= 0 {
		return
	}
	sw, sh := scr.Size()
	if y >= sh {
		return
	}
	limit := min(w, sw)
	for x := 0; x < limit; x++ {
		scr.Put(x, y, " ", style)
	}
}

func drawHeaderBar(scr tcell.Screen, w int, view LocalViewState, conn ConnectionStatus, searchState SearchState, th Theme) {
	if scr == nil || w <= 0 {
		return
	}
	fillRow(scr, 0, w, th.HeaderBar)

	badgeText, badgeStyle := statusModeAndConnBadge(view.ModeLabel, conn, th, false)
	if uniseg.StringWidth(badgeText)+12 >= w {
		badgeText, badgeStyle = statusModeAndConnBadge(view.ModeLabel, conn, th, true)
	}
	rightW := 0
	if badgeText != "" {
		bw := uniseg.StringWidth(badgeText)
		if bw+2 < w {
			rx := w - bw
			drawClippedText(scr, rx, 0, bw, badgeText, badgeStyle)
			rightW = bw + 1
		}
	}
	if searchState.Active {
		counter := searchCounterLabel(searchState)
		cw := uniseg.StringWidth(counter)
		if cw+rightW+4 < w {
			cx := w - rightW - cw
			st := th.SearchCounter
			if searchState.Query != "" && len(searchState.Matches) == 0 {
				st = th.SearchNoMatch
			}
			drawClippedText(scr, cx, 0, cw, counter, st)
			rightW += cw + 1
		}
	}

	header := fmt.Sprintf("dodo-tui [%s] · view:%s · ws:%d · daemon:%s · seq:%d",
		view.ClientID, view.ActiveView, view.FocusedWorkspaceID, view.DaemonID, view.LastEventSeq)
	avail := max(1, w-rightW)
	drawClippedText(scr, 0, 0, avail, header, th.HeaderBar)
}

func drawWorkspaceTabBar(scr tcell.Screen, w int, view LocalViewState, workspaces []appport.WorkspaceInfo, tabs []appport.TabInfo, th Theme) {
	if scr == nil || w <= 0 {
		return
	}
	fillRow(scr, 1, w, th.TabBar)
	x := 0
	drawSeg := func(text string, st tcell.Style) {
		if x >= w || text == "" {
			return
		}
		drawClippedText(scr, x, 1, w-x, text, st)
		x += uniseg.StringWidth(text)
	}
	drawSeg("Workspaces: ", th.TabBar)
	for i, item := range workspaces {
		if i > 0 {
			drawSeg(" ", th.TabBar)
		}
		mark := " "
		st := th.TabBar
		if item.ID == view.FocusedWorkspaceID {
			mark = "*"
			st = th.ActiveTab
		}
		branch := ""
		if item.Branch != "" {
			branch = " (" + item.Branch + ")"
		}
		drawSeg(fmt.Sprintf("[%s%d:%s%s]", mark, item.ID, item.Title, branch), st)
	}
	if len(tabs) > 0 {
		drawSeg("  | Tabs: ", th.TabBar)
		for i, t := range tabs {
			if i > 0 {
				drawSeg(" ", th.TabBar)
			}
			tMark := " "
			st := th.TabBar
			if t.ID == view.FocusedTabID || (view.FocusedTabID == 0 && t.Active) {
				tMark = "*"
				st = th.ActiveTab
			}
			drawSeg(fmt.Sprintf("(%s%d:%s)", tMark, t.Index, t.Title), st)
		}
	}
}

// truncateDisplayWidth normalizes newlines/whitespace and truncates s by display
// cell width (uniseg.StringWidth) so wide CJK/emoji text fits inside maxCols cells.
func truncateDisplayWidth(s string, maxCols int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if maxCols <= 0 || s == "" {
		return ""
	}
	if uniseg.StringWidth(s) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	var b strings.Builder
	cols := 0
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		gw := g.Width()
		if gw < 1 {
			gw = 1
		}
		if cols+gw > maxCols-1 {
			break
		}
		b.WriteString(g.Str())
		cols += gw
	}
	b.WriteRune('…')
	return b.String()
}

func contextualFooterHints(view LocalViewState, searchState SearchState, focusedPaneKind string, hasPerms bool) string {
	if searchState.Active {
		if searchState.Editing {
			return "Type query · Enter:lock · ↑/↓:jump · Esc:clear"
		}
		if searchState.View == ViewAgent {
			return "Ctrl+F:search · n/N:match · Alt+Y:copy match · Esc:clear"
		}
		return "/:search · n/N:match · y:copy match · Esc:clear"
	}
	if view.TermFocusMode {
		return "TERMINAL INPUT · Ctrl+\\ or Ctrl+]:exit"
	}
	switch view.ActiveView {
	case ViewAgent:
		if hasPerms {
			return "y:allow once · a:always · n:deny · Ctrl+F:search · 1-7:views · Ctrl+P:cmd"
		}
		return "Ctrl+F:search · Alt+Y:copy turn · Tab:toggle · ↑/↓:scroll · 1-7:views · Ctrl+P:cmd · Ctrl+Q:detach"
	case ViewReview:
		return "/:search · y:copy hunk · n/N:hunk · e:ctx · a/r/u:hunk · A/R:file · 1-7:views"
	case ViewTerminal:
		return "i/Enter:input · /:search · y:copy line · ↑/↓:select · PgUp/Dn:scroll · 1-7:views"
	case ViewTasks:
		return "c:run · t:task · s/x:worker · R:retry · g:gate · I:integrate · V:verify · 1-7:views"
	case ViewWorkbench:
		if focusedPaneKind == "" || focusedPaneKind == "agent" {
			return "Alt+hjkl:nav · Alt+\\/-:split · Alt+z:zoom · Ctrl+F:search · Alt+Y:copy · 1-7:views"
		}
		return "Alt+hjkl:nav · Alt+\\/-:split · Alt+z:zoom · /:search · y:copy · i:term · 1-7:views"
	case ViewInbox:
		return "↑/↓:select · a:ack · r:refresh · 1-9,0:views · Ctrl+P:cmd · Ctrl+Q:detach"
	case ViewGroups:
		return "↑/↓:select · Tab:members · p:post · c:create · a:add · x:remove · t:topic · r:refresh"
	case ViewFiles:
		return "↑/↓:select · Enter/o:open/toggle · f:filter · s:search · c:clear · r:refresh · 1-9,0:views"
	case ViewGit:
		return "Tab:sub-tab · s:stage · S/U:all · c:commit · n:branch/wt · D:del · r:refresh · 1-9,0:views"
	case ViewSettings:
		return "↑/↓:select · Enter/Space:toggle/apply · Tab/m:models · r:reload · 1-9,0:views"
	default:
		return "1-9,0:views · Ctrl+F:search · Alt+Y:copy · Ctrl+P:cmd · [/]:ws · Ctrl+Q:detach"
	}
}

func drawFooterBar(scr tcell.Screen, w, h int, hints, toast, lastErr string, searchState SearchState, modeLabel string, conn ConnectionStatus, th Theme) {
	if scr == nil || w <= 0 || h < 1 {
		return
	}
	y := h - 1
	fillRow(scr, y, w, th.FooterBar)

	availRight := w
	if pill, pillStyle := footerConnPill(modeLabel, conn, th); pill != "" {
		pw := uniseg.StringWidth(pill)
		if pw+20 < w {
			drawClippedText(scr, w-pw, y, pw, pill, pillStyle)
			availRight = w - pw - 1
		}
	}

	x := 0
	if searchState.Active {
		counter := searchCounterLabel(searchState) + " "
		st := th.SearchCounter
		if searchState.Query != "" && len(searchState.Matches) == 0 {
			st = th.SearchNoMatch
		}
		drawClippedText(scr, x, y, max(0, availRight-x), counter, st)
		x += uniseg.StringWidth(counter)
	}

	status := toast
	statusStyle := th.StatusToast
	if lastErr != "" {
		status = "Error: " + lastErr
		statusStyle = th.StatusError
	}

	if status != "" {
		sep := " │ "
		statusMax := max(12, availRight/2)
		if uniseg.StringWidth(status) > statusMax {
			status = truncateDisplayWidth(status, statusMax)
		}
		statusW := uniseg.StringWidth(sep) + uniseg.StringWidth(status)
		hintW := max(0, availRight-x-statusW)
		if hintW > 0 {
			drawClippedText(scr, x, y, hintW, hints, th.FooterHint)
			x += min(hintW, uniseg.StringWidth(hints))
		}
		if x < availRight {
			drawClippedText(scr, x, y, availRight-x, sep, th.FooterBar)
			x += uniseg.StringWidth(sep)
		}
		if x < availRight {
			drawClippedText(scr, x, y, availRight-x, status, statusStyle)
		}
		return
	}
	drawClippedText(scr, x, y, max(0, availRight-x), hints, th.FooterHint)
}

func drawDraftBar(scr tcell.Screen, w, h int, draftText string, cursorPos int, showCursor bool, th Theme) {
	if scr == nil || h < 2 || w <= 0 {
		return
	}
	prefix := "Draft> "
	availW := max(1, w-len(prefix))
	runes := []rune(draftText)
	if cursorPos < 0 {
		cursorPos = 0
	}
	if cursorPos > len(runes) {
		cursorPos = len(runes)
	}
	cursorCol := uniseg.StringWidth(string(runes[:cursorPos]))
	scrollCols := 0
	if cursorCol >= availW {
		scrollCols = cursorCol - availW + 1
	}
	visibleText, droppedCols := sliceFromDisplayCol(draftText, scrollCols)
	drawClippedText(scr, 0, h-2, len(prefix), prefix, th.DraftPrefix)
	drawClippedText(scr, len(prefix), h-2, max(0, w-len(prefix)), visibleText, th.DraftText)
	cx := len(prefix) + cursorCol - droppedCols
	if showCursor && cx >= len(prefix) && cx < w {
		ch, st, _ := scr.Get(cx, h-2)
		if ch == "" {
			ch = " "
		}
		scr.Put(cx, h-2, ch, st.Reverse(true))
	}
}
