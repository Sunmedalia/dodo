package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// NormalizeKey converts a tcell.EventKey into a canonical key chord string
// compatible with internal/ui/inputbuf.TextInput (e.g. "enter", "shift+enter",
// "alt+enter", "ctrl+j", "ctrl+w", "backspace", "escape", "pageup").
func NormalizeKey(ev *tcell.EventKey) string {
	if ev == nil {
		return ""
	}
	k := ev.Key()
	m := ev.Modifiers()
	name := ""
	switch {
	case k == tcell.KeyEnter:
		name = "enter"
	case k == tcell.KeyTab:
		name = "tab"
	case k == tcell.KeyBacktab:
		name = "tab"
		m |= tcell.ModShift
	case k == tcell.KeyEsc:
		name = "escape"
	case k == tcell.KeyBackspace, k == tcell.KeyBackspace2:
		name = "backspace"
	case k == tcell.KeyDelete:
		name = "delete"
	case k == tcell.KeyUp:
		name = "up"
	case k == tcell.KeyDown:
		name = "down"
	case k == tcell.KeyLeft:
		name = "left"
	case k == tcell.KeyRight:
		name = "right"
	case k == tcell.KeyHome:
		name = "home"
	case k == tcell.KeyEnd:
		name = "end"
	case k == tcell.KeyPgUp:
		name = "pageup"
	case k == tcell.KeyPgDn:
		name = "pagedown"
	case k == tcell.KeyNUL:
		name = "space"
		m |= tcell.ModCtrl
	case k == tcell.KeyFS:
		name = `\`
		m |= tcell.ModCtrl
	case k == tcell.KeyGS:
		name = "]"
		m |= tcell.ModCtrl
	case k == tcell.KeyRS:
		name = "^"
		m |= tcell.ModCtrl
	case k == tcell.KeyUS:
		name = "_"
		m |= tcell.ModCtrl
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		name = string(rune('a' + k - tcell.KeyCtrlA))
		if m&tcell.ModAlt == 0 || m&tcell.ModCtrl != 0 {
			m |= tcell.ModCtrl
		}
	case k == tcell.KeyRune:
		s := ev.Str()
		if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' && m&(tcell.ModCtrl|tcell.ModAlt) != 0 {
			m |= tcell.ModShift
			name = strings.ToLower(s)
		} else if len(s) == 1 && s[0] >= 'A' && s[0] <= 'Z' && m&tcell.ModShift != 0 {
			name = strings.ToLower(s)
		} else {
			name = s
		}
	default:
		name = strings.ToLower(tcell.KeyNames[k])
	}
	if name == " " {
		name = "space"
	}
	var prefix strings.Builder
	if m&tcell.ModCtrl != 0 {
		prefix.WriteString("ctrl+")
	}
	if m&tcell.ModAlt != 0 {
		prefix.WriteString("alt+")
	}
	if m&tcell.ModShift != 0 && (len(name) != 1 || (name[0] >= 'a' && name[0] <= 'z')) {
		prefix.WriteString("shift+")
	}
	return prefix.String() + name
}

// BadgeTone selects semantic badge background colors from a Theme.
type BadgeTone uint8

const (
	ToneNeutral BadgeTone = iota
	ToneAccent
	ToneInfo
	ToneSuccess
	ToneWarning
	ToneError
	TonePrefix
)

// ToneColor resolves the Theme background color for tone.
func ToneColor(tone BadgeTone, th theme.Theme) tcell.Color {
	switch tone {
	case ToneAccent:
		return th.Accent
	case ToneInfo:
		return th.Info
	case ToneSuccess:
		return th.Success
	case ToneWarning:
		return th.Warning
	case ToneError:
		return th.Error
	case TonePrefix:
		return th.PrefixBG
	default:
		return th.Surface2
	}
}

// MeasureBadge returns the terminal column width of a padded badge pill " label ".
func MeasureBadge(label string) int {
	if label == "" {
		return 0
	}
	return render.MeasureWidth(label) + 2
}

// DrawBadge renders a bold high-contrast pill " label " at (x, y) within maxW cells.
func DrawBadge(c *render.Canvas, x, y, maxW int, label string, tone BadgeTone, th theme.Theme) int {
	if c == nil || maxW <= 0 || label == "" {
		return 0
	}
	var st tcell.Style
	switch tone {
	case ToneNeutral:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2).Bold(true)
	case TonePrefix:
		st = th.PrefixPillStyle()
	default:
		st = th.BadgeStyle(ToneColor(tone, th))
	}
	if maxW <= 2 {
		return c.DrawTextEllipsis(x, y, maxW, label, st)
	}
	pill := " " + render.Truncate(label, maxW-2) + " "
	return c.DrawText(x, y, maxW, pill, st)
}

// DrawStatusChip renders a quiet, transparent-background status indicator
// (semantic-colored icon + clean text) without heavy solid badge blocks.
func DrawStatusChip(c *render.Canvas, x, y, maxW int, icon, label string, tone BadgeTone, th theme.Theme) int {
	if c == nil || maxW <= 0 || (icon == "" && label == "") {
		return 0
	}
	used := 0
	fg := th.TextSecondary
	if tone != ToneNeutral {
		fg = ToneColor(tone, th)
	}
	if icon != "" {
		iconSt := th.StatusChipStyle(fg).Bold(true)
		used += c.DrawTextEllipsis(x, y, maxW, icon, iconSt)
	}
	if label != "" && used < maxW {
		if used > 0 {
			c.SetCell(x+used, y, ' ', th.BaseStyle())
			used++
		}
		if used < maxW {
			lblSt := th.StatusChipStyle(th.TextSecondary)
			if tone == ToneError || tone == ToneWarning {
				lblSt = th.StatusChipStyle(fg).Bold(true)
			}
			used += c.DrawTextEllipsis(x+used, y, maxW-used, label, lblSt)
		}
	}
	return used
}

// ButtonSpec describes a quiet interactive button that stays clean on a
// transparent canvas at rest and highlights with Surface2/SurfaceAccent on
// hover or active states.
type ButtonSpec struct {
	ID      string
	Label   string
	Tone    BadgeTone
	Hovered bool
	Active  bool
	Primary bool
	ZIndex  int
	Data    any
}

// MeasureButton returns the rendered column width of a padded ButtonSpec.
func MeasureButton(label string) int {
	if label == "" {
		return 0
	}
	return render.MeasureWidth(label) + 2
}

// DrawButton renders a calm, monochrome-first interactive button at (x, y):
//   - Rest: transparent native background with quiet neutral TextSecondary ink
//   - Hover: subtle Surface2 slate tint + crisp TextPrimary (or soft Error tint on destructive buttons)
//   - Active: refined SurfaceAccent tint + crisp bold TextPrimary
//   - Primary: understated high-contrast neutral CTA (inverted ink on TextPrimary, or Accent when hovered)
func DrawButton(c *render.Canvas, hm *render.HitMap, x, y, maxW int, spec ButtonSpec, th theme.Theme) int {
	if c == nil || maxW <= 0 || spec.Label == "" {
		return 0
	}
	var st tcell.Style
	switch {
	case spec.Primary:
		if spec.Hovered {
			st = th.BadgeStyle(th.Accent)
		} else {
			st = tcell.StyleDefault.Foreground(th.TextInverted).Background(th.TextPrimary).Bold(true)
		}
	case spec.Active:
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.SurfaceAccent).Bold(true)
	case spec.Hovered:
		fg := th.TextPrimary
		if spec.Tone == ToneError {
			fg = th.Error
		}
		st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
	default:
		st = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.Surface0)
	}

	var w int
	if maxW <= 2 {
		w = c.DrawTextEllipsis(x, y, maxW, spec.Label, st)
	} else {
		pill := " " + render.Truncate(spec.Label, maxW-2) + " "
		w = c.DrawText(x, y, maxW, pill, st)
	}
	if hm != nil && spec.ID != "" && w > 0 {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: w, H: 1},
			Kind:   render.HitButton,
			ID:     spec.ID,
			Data:   spec.Data,
			ZIndex: spec.ZIndex,
		})
	}
	return w
}

// KeyHint pairs a key chord label with a short action description.
type KeyHint struct {
	Key   string
	Label string
}

// DrawKeyHint renders a single key-cap pill followed by its muted description.
func DrawKeyHint(c *render.Canvas, x, y, maxW int, hint KeyHint, th theme.Theme) int {
	if c == nil || maxW <= 0 || (hint.Key == "" && hint.Label == "") {
		return 0
	}
	used := 0
	if hint.Key != "" {
		keySt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2).Bold(true)
		keyText := hint.Key
		if maxW >= render.MeasureWidth(hint.Key)+2 {
			keyText = " " + hint.Key + " "
		}
		used += c.DrawTextEllipsis(x, y, maxW, keyText, keySt)
	}
	if hint.Label != "" && used < maxW {
		lblSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface1)
		if used > 0 {
			c.SetCell(x+used, y, ' ', lblSt)
			used++
		}
		if used < maxW {
			used += c.DrawTextEllipsis(x+used, y, maxW-used, hint.Label, lblSt)
		}
	}
	return used
}

// DrawKeyHints renders a horizontal strip of KeyHints separated by double spaces.
func DrawKeyHints(c *render.Canvas, x, y, maxW int, hints []KeyHint, th theme.Theme) int {
	if c == nil || maxW <= 0 || len(hints) == 0 {
		return 0
	}
	used := 0
	for i, h := range hints {
		if i > 0 {
			if used+2 >= maxW {
				break
			}
			used += 2
		}
		rem := maxW - used
		if rem <= 0 {
			break
		}
		w := DrawKeyHint(c, x+used, y, rem, h, th)
		if w == 0 {
			break
		}
		used += w
	}
	return used
}

// TabItem defines a single tab rendered inside TabBar.
type TabItem struct {
	ID        string
	Title     string
	Badge     string
	BadgeTone BadgeTone
	Dirty     bool
	Closable  bool
	Data      any
}

// TabClickResult describes a tab bar click event.
type TabClickResult struct {
	Handled  bool
	Index    int
	ID       string
	Close    bool
	NewTab   bool
	Overflow bool
}

// TabBar renders a single-row interactive tab strip with active styling,
// optional badges, dirty markers, close buttons, an optional trailing "+"
// new-tab button, hover highlighting, and HitMap registration.
type TabBar struct {
	ID               string
	Items            []TabItem
	ActiveIndex      int
	HoverID          string
	ShowNewButton    bool
	NewButtonID      string
	NewButtonLabel   string
	AlignLeftDivider bool
	ASCII            bool
	HitKind          render.HitKind
	ZIndex           int
	lastItemRects    []layout.Rect
	lastWindowLo     int
}

// ItemRects returns the rendered screen rectangles of each tab from the latest Render pass.
func (tb *TabBar) ItemRects() []layout.Rect {
	if tb == nil {
		return nil
	}
	return tb.lastItemRects
}

// NewTabBar constructs a TabBar defaulting to render.HitTab targets.
func NewTabBar(id string) *TabBar {
	return &TabBar{
		ID:      id,
		HitKind: render.HitTab,
	}
}

func (tb *TabBar) hitKind() render.HitKind {
	if tb.HitKind == render.HitNone {
		return render.HitTab
	}
	return tb.HitKind
}

type tabCloseHit struct {
	barID string
	index int
	id    string
}

type tabSelectHit struct {
	barID string
	index int
	id    string
}

type tabNewHit struct {
	barID string
}

// Render paints the 1-row tab strip in rect and registers each tab, close icon,
// and optional "+" button in hm.
func (tb *TabBar) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if tb == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	barSt := th.PanelStyle()
	c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', barSt)
	tb.lastItemRects = tb.lastItemRects[:0]

	x := rect.X
	endX := rect.X + rect.W
	newLabel := tb.NewButtonLabel
	if newLabel == "" {
		newLabel = "+"
	}
	newReserve := 0
	if tb.ShowNewButton && rect.W >= MeasureButton(newLabel)+1 {
		newReserve = MeasureButton(newLabel) + 1
	}
	tabEndX := endX - newReserve
	kind := tb.hitKind()
	lo, hi, overflow := computeTabWindow(tb.Items, tb.ActiveIndex, tb.HoverID, tabEndX-x)
	tb.lastWindowLo = lo
	if overflow && tabEndX-x >= 8 {
		tabEndX -= 4 // reserve " ▾ " overflow trigger
	}

	for i := lo; i < hi; i++ {
		item := tb.Items[i]
		if x+1 >= tabEndX {
			break
		}
		active := i == tb.ActiveIndex
		hovered := tb.HoverID != "" && tb.HoverID == item.ID
		closeHovered := tb.HoverID != "" && tb.HoverID == item.ID+":close"
		tabSt := barSt.Foreground(th.TextMuted)
		tabBG := th.Surface1
		if active {
			tabSt = th.SelectionStyle()
			tabBG = th.SurfaceAccent
		} else if hovered || closeHovered {
			tabSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
			tabBG = th.Surface2
		}
		startX := x

		tb.paintTabLeadingEdge(c, x, rect.Y, i == lo, active, hovered || closeHovered, tabSt, tabBG, th)
		x++
		if x >= tabEndX {
			break
		}

		title := item.Title
		if item.Dirty {
			if tb.ASCII {
				title = "* " + title
			} else {
				title = "● " + title
			}
		}
		rem := tabEndX - x
		closeReserve := 0
		if item.Closable && (active || hovered || closeHovered) && rem > 3 {
			closeReserve = 2
		}
		badgeReserve := 0
		if item.Badge != "" {
			bw := MeasureBadge(item.Badge) + 1
			if rem-closeReserve > bw+2 {
				badgeReserve = bw
			}
		}
		titleBudget := max(1, rem-closeReserve-badgeReserve-1)
		x += c.DrawTextEllipsis(x, rect.Y, titleBudget, title, tabSt)

		if badgeReserve > 0 && x+1 < tabEndX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
			x += DrawBadge(c, x, rect.Y, tabEndX-x-closeReserve, item.Badge, item.BadgeTone, th)
		}

		closeX := -1
		if closeReserve > 0 && x+2 <= tabEndX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
			closeX = x
			closeSt := tabSt.Foreground(th.TextMuted)
			if closeHovered {
				closeSt = tcell.StyleDefault.Foreground(th.Error).Background(tabBG).Bold(true)
			}
			closeGlyph := '×'
			if tb.ASCII {
				closeGlyph = 'x'
			}
			c.SetCell(closeX, rect.Y, closeGlyph, closeSt)
			x++
		}

		if x < tabEndX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
		}

		tabW := x - startX
		tabRect := layout.Rect{X: startX, Y: rect.Y, W: tabW, H: 1}
		tb.lastItemRects = append(tb.lastItemRects, tabRect)
		if hm != nil && tabW > 0 {
			hm.Add(render.HitTarget{
				Rect:   tabRect,
				Kind:   kind,
				ID:     item.ID,
				Index:  i,
				Data:   tabSelectHit{barID: tb.ID, index: i, id: item.ID},
				ZIndex: tb.ZIndex,
			})
			if closeX >= 0 {
				hm.Add(render.HitTarget{
					Rect:   layout.Rect{X: closeX, Y: rect.Y, W: 1, H: 1},
					Kind:   render.HitButton,
					ID:     item.ID + ":close",
					Index:  i,
					Data:   tabCloseHit{barID: tb.ID, index: i, id: item.ID},
					ZIndex: tb.ZIndex + 1,
				})
			}
		}

		if i < hi-1 && x < tabEndX {
			sepGlyph := '│'
			if tb.ASCII {
				sepGlyph = '|'
			}
			c.SetCell(x, rect.Y, sepGlyph, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface1))
			x++
		}
	}

	if overflow && x+3 <= endX-newReserve {
		ovID := tb.ID + ":overflow"
		ovLbl := "▾"
		if tb.ASCII {
			ovLbl = "v"
		}
		x++
		x += DrawButton(c, hm, x, rect.Y, endX-newReserve-x, ButtonSpec{
			ID:      ovID,
			Label:   ovLbl,
			Tone:    ToneNeutral,
			Hovered: tb.HoverID != "" && tb.HoverID == ovID,
			ZIndex:  tb.ZIndex + 1,
			Data:    tabOverflowHit{barID: tb.ID},
		}, th)
	}

	if tb.ShowNewButton && x < endX {
		if len(tb.Items) > 0 && x < endX {
			x++
		}
		if x < endX {
			newID := tb.NewButtonID
			if newID == "" {
				newID = tb.ID + ":new"
			}
			DrawButton(c, hm, x, rect.Y, endX-x, ButtonSpec{
				ID:      newID,
				Label:   newLabel,
				Tone:    ToneNeutral,
				Hovered: tb.HoverID != "" && tb.HoverID == newID,
				ZIndex:  tb.ZIndex + 1,
				Data:    tabNewHit{barID: tb.ID},
			}, th)
		}
	}
}

// HandleMouse is implemented in tabbar_overflow.go.

// StatusSegment defines one pill, key-hint strip, or text section in a StatusBar.
type StatusSegment struct {
	ID          string
	Text        string
	Badge       string
	KeyHints    []KeyHint
	Tone        BadgeTone
	Interactive bool
	Data        any
}

// StatusBar renders a 1-row chrome bar with optional prefix indicator pill,
// left/center/right segments, guaranteed breathing gap, hover highlighting,
// and clickable HitStatusPill regions.
type StatusBar struct {
	ID           string
	PrefixActive bool
	PrefixLabel  string
	HoverID      string
	MinGap       int
	Left         []StatusSegment
	Center       []StatusSegment
	Right        []StatusSegment
	ZIndex       int
}

// Render paints the status bar into row rect.Y of rect and registers interactive segments.
func (sb *StatusBar) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if sb == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	barSt := th.PanelStyle()
	c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', barSt)

	leftX := rect.X
	rightEdge := rect.X + rect.W
	minGap := sb.MinGap
	if minGap <= 0 {
		minGap = 2
	}

	if sb.PrefixActive {
		lbl := sb.PrefixLabel
		if lbl == "" {
			lbl = "PREFIX"
		}
		leftX += DrawBadge(c, leftX, rect.Y, rightEdge-leftX, lbl, TonePrefix, th) + 1
	}

	rightStart := rightEdge
	for i := len(sb.Right) - 1; i >= 0; i-- {
		seg := sb.Right[i]
		segW := measureStatusSegment(seg)
		if segW <= 0 {
			continue
		}
		avail := rightStart - leftX
		if avail <= 0 {
			break
		}
		drawW := min(segW, avail)
		sx := rightStart - drawW
		sb.drawSegment(c, hm, sx, rect.Y, drawW, seg, th)
		rightStart = sx
		if i > 0 && rightStart > leftX {
			rightStart--
		}
	}

	leftLimit := rightStart
	if len(sb.Right) > 0 && leftLimit-leftX > minGap {
		leftLimit -= minGap
	}

	for i, seg := range sb.Left {
		if leftX >= leftLimit {
			break
		}
		if i > 0 && leftX+1 < leftLimit {
			leftX++
		}
		leftX += sb.drawSegment(c, hm, leftX, rect.Y, leftLimit-leftX, seg, th)
	}

	if len(sb.Center) > 0 && rightStart-leftX >= 4 {
		centerTotal := 0
		for i, seg := range sb.Center {
			if i > 0 {
				centerTotal++
			}
			centerTotal += measureStatusSegment(seg)
		}
		gap := rightStart - leftX - 2
		if gap > 0 {
			cx := leftX + 1
			if centerTotal < gap {
				cx = leftX + 1 + (gap-centerTotal)/2
			}
			for i, seg := range sb.Center {
				if cx >= rightStart-1 {
					break
				}
				if i > 0 {
					cx++
				}
				cx += sb.drawSegment(c, hm, cx, rect.Y, rightStart-1-cx, seg, th)
			}
		}
	}
}

func measureStatusSegment(seg StatusSegment) int {
	if len(seg.KeyHints) > 0 {
		w := 0
		for i, h := range seg.KeyHints {
			if i > 0 {
				w += 2
			}
			if h.Key != "" {
				w += render.MeasureWidth(h.Key) + 2
			}
			if h.Label != "" {
				if h.Key != "" {
					w++
				}
				w += render.MeasureWidth(h.Label)
			}
		}
		return w
	}
	w := 0
	if seg.Badge != "" {
		w += MeasureBadge(seg.Badge)
	}
	if seg.Text != "" {
		if w > 0 {
			w++
		}
		if seg.Interactive && seg.Badge == "" {
			w += render.MeasureWidth(seg.Text) + 2
		} else {
			w += render.MeasureWidth(seg.Text)
		}
	}
	return w
}

func (sb *StatusBar) drawSegment(c *render.Canvas, hm *render.HitMap, x, y, maxW int, seg StatusSegment, th theme.Theme) int {
	if maxW <= 0 {
		return 0
	}
	if len(seg.KeyHints) > 0 {
		return DrawKeyHints(c, x, y, maxW, seg.KeyHints, th)
	}
	hovered := seg.Interactive && sb.HoverID != "" && seg.ID != "" && sb.HoverID == seg.ID
	used := 0
	if seg.Badge != "" {
		used += DrawBadge(c, x, y, maxW, seg.Badge, seg.Tone, th)
	}
	if seg.Text != "" && used < maxW {
		if used > 0 {
			used++
		}
		rem := maxW - used
		st := th.PanelStyle().Foreground(th.TextSecondary)
		if seg.Tone == ToneWarning || seg.Tone == ToneError {
			st = th.PanelStyle().Foreground(ToneColor(seg.Tone, th))
		}
		if hovered {
			fg := th.TextPrimary
			if seg.Tone == ToneError || seg.Tone == ToneWarning {
				fg = ToneColor(seg.Tone, th)
			}
			st = tcell.StyleDefault.Foreground(fg).Background(th.Surface2).Bold(true)
		}
		if seg.Interactive && seg.Badge == "" && rem > 2 {
			pill := " " + render.Truncate(seg.Text, rem-2) + " "
			used += c.DrawText(x+used, y, rem, pill, st)
		} else {
			used += c.DrawTextEllipsis(x+used, y, rem, seg.Text, st)
		}
	}
	if seg.Interactive && hm != nil && used > 0 {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: x, Y: y, W: used, H: 1},
			Kind:   render.HitStatusPill,
			ID:     seg.ID,
			Data:   seg.Data,
			ZIndex: sb.ZIndex,
		})
	}
	return used
}
