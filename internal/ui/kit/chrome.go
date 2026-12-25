package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// NormalizeKey converts a tcell.EventKey into a canonical key chord string
// compatible with internal/tui/composer.TextInput (e.g. "enter", "shift+enter",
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
	Handled bool
	Index   int
	ID      string
	Close   bool
}

// TabBar renders a single-row interactive tab strip with active styling,
// optional badges, dirty markers, close buttons, and HitMap registration.
type TabBar struct {
	ID          string
	Items       []TabItem
	ActiveIndex int
	HitKind     render.HitKind
	ZIndex      int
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

// Render paints the 1-row tab strip in rect and registers each tab and close icon in hm.
func (tb *TabBar) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if tb == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	barSt := th.PanelStyle()
	c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', barSt)
	if len(tb.Items) == 0 {
		return
	}

	x := rect.X
	endX := rect.X + rect.W
	kind := tb.hitKind()

	for i, item := range tb.Items {
		if x >= endX {
			break
		}
		active := i == tb.ActiveIndex
		tabSt := barSt.Foreground(th.TextSecondary)
		if active {
			tabSt = th.SelectionStyle()
		}
		startX := x

		if active {
			c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent))
		} else {
			c.SetCell(x, rect.Y, ' ', tabSt)
		}
		x++
		if x >= endX {
			break
		}

		title := item.Title
		if item.Dirty {
			title = "● " + title
		}
		rem := endX - x
		closeReserve := 0
		if item.Closable && rem > 3 {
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

		if badgeReserve > 0 && x+1 < endX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
			x += DrawBadge(c, x, rect.Y, endX-x-closeReserve, item.Badge, item.BadgeTone, th)
		}

		closeX := -1
		if closeReserve > 0 && x+2 <= endX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
			closeX = x
			c.SetCell(closeX, rect.Y, '×', tabSt.Foreground(th.TextMuted))
			x++
		}

		if x < endX {
			c.SetCell(x, rect.Y, ' ', tabSt)
			x++
		}

		tabW := x - startX
		if hm != nil && tabW > 0 {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: startX, Y: rect.Y, W: tabW, H: 1},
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

		if i < len(tb.Items)-1 && x < endX {
			c.SetCell(x, rect.Y, '│', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface1))
			x++
		}
	}
}

// HandleMouse detects tab selection or tab close clicks via hm.
func (tb *TabBar) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) TabClickResult {
	if tb == nil || ev == nil || hm == nil {
		return TabClickResult{}
	}
	if ev.Buttons()&tcell.ButtonPrimary == 0 {
		return TabClickResult{}
	}
	x, y := ev.Position()
	target, ok := hm.Hit(x, y)
	if !ok {
		return TabClickResult{}
	}
	if ch, ok := target.Data.(tabCloseHit); ok && ch.barID == tb.ID {
		return TabClickResult{Handled: true, Index: ch.index, ID: ch.id, Close: true}
	}
	if sh, ok := target.Data.(tabSelectHit); ok && sh.barID == tb.ID {
		tb.ActiveIndex = sh.index
		return TabClickResult{Handled: true, Index: sh.index, ID: sh.id}
	}
	return TabClickResult{}
}

// StatusSegment defines one pill or text section in a StatusBar.
type StatusSegment struct {
	ID          string
	Text        string
	Badge       string
	Tone        BadgeTone
	Interactive bool
	Data        any
}

// StatusBar renders a 1-row chrome bar with optional prefix indicator pill,
// left/center/right segments, and clickable HitStatusPill regions.
type StatusBar struct {
	ID           string
	PrefixActive bool
	PrefixLabel  string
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

	for i, seg := range sb.Left {
		if leftX >= rightStart {
			break
		}
		if i > 0 && leftX+1 < rightStart {
			leftX++
		}
		leftX += sb.drawSegment(c, hm, leftX, rect.Y, rightStart-leftX, seg, th)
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
	w := 0
	if seg.Badge != "" {
		w += MeasureBadge(seg.Badge)
	}
	if seg.Text != "" {
		if w > 0 {
			w++
		}
		w += render.MeasureWidth(seg.Text)
	}
	return w
}

func (sb *StatusBar) drawSegment(c *render.Canvas, hm *render.HitMap, x, y, maxW int, seg StatusSegment, th theme.Theme) int {
	if maxW <= 0 {
		return 0
	}
	used := 0
	if seg.Badge != "" {
		used += DrawBadge(c, x, y, maxW, seg.Badge, seg.Tone, th)
	}
	if seg.Text != "" && used < maxW {
		if used > 0 {
			used++
		}
		st := th.PanelStyle().Foreground(th.TextSecondary)
		if seg.Tone != ToneNeutral {
			st = th.PanelStyle().Foreground(ToneColor(seg.Tone, th))
		}
		used += c.DrawTextEllipsis(x+used, y, maxW-used, seg.Text, st)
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
