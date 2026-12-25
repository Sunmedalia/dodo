package kit

import (
	"fmt"
	"time"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// ToastLevel classifies toast notification severity.
type ToastLevel uint8

const (
	ToastInfo ToastLevel = iota
	ToastSuccess
	ToastWarning
	ToastError
)

// Toast represents a transient floating status notice.
type Toast struct {
	ID        int
	Level     ToastLevel
	Title     string
	Message   string
	CreatedAt time.Time
	Duration  time.Duration
}

type toastHit struct {
	stackID string
	toastID int
}

// ToastStack manages auto-expiring floating notification cards with
// Info/Success/Warning/Error badge styling.
type ToastStack struct {
	ID              string
	MaxVisible      int
	DefaultDuration time.Duration
	MaxWidth        int
	ZIndex          int

	items  []Toast
	nextID int
}

// NewToastStack constructs a ToastStack with default 4s expiry and ZIndex 200.
func NewToastStack(id string) *ToastStack {
	return &ToastStack{
		ID:              id,
		MaxVisible:      4,
		DefaultDuration: 4 * time.Second,
		MaxWidth:        44,
		ZIndex:          200,
		nextID:          1,
	}
}

// Push enqueues a toast created at now with optional duration (defaults to DefaultDuration).
func (ts *ToastStack) Push(level ToastLevel, title, message string, now time.Time, dur time.Duration) int {
	if ts == nil {
		return 0
	}
	if dur <= 0 {
		dur = ts.DefaultDuration
		if dur <= 0 {
			dur = 4 * time.Second
		}
	}
	if ts.nextID <= 0 {
		ts.nextID = 1
	}
	if !now.IsZero() {
		ts.Prune(now)
	}
	id := ts.nextID
	ts.nextID++
	ts.items = append(ts.items, Toast{
		ID:        id,
		Level:     level,
		Title:     title,
		Message:   message,
		CreatedAt: now,
		Duration:  dur,
	})
	maxCap := max(ts.MaxVisible*4, 32)
	if len(ts.items) > maxCap {
		drop := len(ts.items) - maxCap
		copy(ts.items, ts.items[drop:])
		clear(ts.items[len(ts.items)-drop:])
		ts.items = ts.items[:maxCap]
	}
	return id
}

// PushNow enqueues a toast stamped with time.Now().
func (ts *ToastStack) PushNow(level ToastLevel, title, message string) int {
	return ts.Push(level, title, message, time.Now(), 0)
}

// Dismiss removes the toast matching id.
func (ts *ToastStack) Dismiss(id int) bool {
	if ts == nil {
		return false
	}
	for i, item := range ts.items {
		if item.ID == id {
			copy(ts.items[i:], ts.items[i+1:])
			ts.items[len(ts.items)-1] = Toast{}
			ts.items = ts.items[:len(ts.items)-1]
			return true
		}
	}
	return false
}

// Clear removes all active toasts.
func (ts *ToastStack) Clear() {
	if ts != nil {
		clear(ts.items)
		ts.items = nil
	}
}

// Prune removes expired toasts at timestamp now and returns how many expired.
func (ts *ToastStack) Prune(now time.Time) int {
	if ts == nil || len(ts.items) == 0 {
		return 0
	}
	removed := 0
	kept := ts.items[:0]
	for _, item := range ts.items {
		if item.Duration > 0 && !now.Before(item.CreatedAt.Add(item.Duration)) {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	clear(ts.items[len(kept):])
	ts.items = kept
	return removed
}

// NextExpiry returns the shortest remaining lifetime among active toasts.
func (ts *ToastStack) NextExpiry(now time.Time) (time.Duration, bool) {
	if ts == nil || len(ts.items) == 0 {
		return 0, false
	}
	var best time.Duration
	found := false
	for _, item := range ts.items {
		if item.Duration <= 0 {
			continue
		}
		rem := item.CreatedAt.Add(item.Duration).Sub(now)
		if rem < 0 {
			rem = 0
		}
		if !found || rem < best {
			best = rem
			found = true
		}
	}
	return best, found
}

// Active prunes expired toasts at now and returns a snapshot of remaining toasts.
func (ts *ToastStack) Active(now time.Time) []Toast {
	if ts == nil {
		return nil
	}
	ts.Prune(now)
	if len(ts.items) == 0 {
		return nil
	}
	out := make([]Toast, len(ts.items))
	copy(out, ts.items)
	return out
}

func toastBadgeMeta(level ToastLevel) (string, BadgeTone) {
	switch level {
	case ToastSuccess:
		return "OK", ToneSuccess
	case ToastWarning:
		return "WARN", ToneWarning
	case ToastError:
		return "ERR", ToneError
	default:
		return "INFO", ToneInfo
	}
}

// Render prunes expired toasts and renders up to MaxVisible floating toast cards
// anchored at the top-right corner of bounds.
func (ts *ToastStack) Render(c *render.Canvas, hm *render.HitMap, bounds layout.Rect, th theme.Theme, now time.Time) {
	if ts == nil || c == nil || bounds.W < 10 || bounds.H < 3 {
		return
	}
	ts.Prune(now)
	if len(ts.items) == 0 {
		return
	}
	maxVis := ts.MaxVisible
	if maxVis <= 0 {
		maxVis = 4
	}
	startIdx := 0
	if len(ts.items) > maxVis {
		startIdx = len(ts.items) - maxVis
	}
	cardW := ts.MaxWidth
	if cardW <= 0 {
		cardW = 44
	}
	cardW = min(cardW, bounds.W-2)
	if cardW < 10 {
		cardW = bounds.W
	}

	y := bounds.Y + 1
	if bounds.H == 3 {
		y = bounds.Y
	}
	x := bounds.X + bounds.W - cardW - 1
	if x < bounds.X {
		x = bounds.X
	}

	for _, item := range ts.items[startIdx:] {
		if y+3 > bounds.Y+bounds.H {
			break
		}
		badgeLabel, tone := toastBadgeMeta(item.Level)
		accentCol := ToneColor(tone, th)
		bg := th.PopupBG()
		fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		cardRect := layout.Rect{X: x, Y: y, W: cardW, H: 3}
		inner := c.DrawBox(cardRect, render.BoxOptions{
			Border:      render.BorderRounded,
			BorderStyle: tcell.StyleDefault.Foreground(accentCol).Background(bg),
			Fill:        true,
			FillStyle:   fillSt,
			Title:       item.Title,
			TitleStyle:  tcell.StyleDefault.Foreground(accentCol).Background(bg).Bold(true),
		})
		if inner.W > 0 && inner.H > 0 {
			icon := "●"
			switch item.Level {
			case ToastSuccess:
				icon = "✓"
			case ToastWarning:
				icon = "⚠"
			case ToastError:
				icon = "✗"
			}
			bw := DrawStatusChip(c, inner.X, inner.Y, inner.W, icon, badgeLabel, tone, th)
			msgX := inner.X + bw + 1
			if msgX < inner.X+inner.W {
				c.DrawTextEllipsis(msgX, inner.Y, inner.X+inner.W-msgX, item.Message, fillSt)
			}
		}
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   cardRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:toast:%d", ts.ID, item.ID),
				Index:  item.ID,
				Data:   toastHit{stackID: ts.ID, toastID: item.ID},
				ZIndex: ts.ZIndex,
			})
		}
		y += 3
	}
}

// HandleMouse dismisses a clicked toast card and reports whether one was dismissed.
func (ts *ToastStack) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if ts == nil || ev == nil || hm == nil || ev.Buttons()&tcell.ButtonPrimary == 0 {
		return false
	}
	x, y := ev.Position()
	target, ok := hm.Hit(x, y)
	if !ok {
		return false
	}
	if hit, ok := target.Data.(toastHit); ok && hit.stackID == ts.ID {
		return ts.Dismiss(hit.toastID)
	}
	return false
}
