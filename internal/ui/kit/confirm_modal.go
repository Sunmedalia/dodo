package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// ConfirmOption describes one selectable action button in a ConfirmModal.
type ConfirmOption struct {
	ID      string
	Key     string // Optional single-key shortcut (e.g. "y", "h", "d")
	Label   string
	Tone    BadgeTone
	Primary bool
}

// ConfirmResult describes the outcome of handling an event in ConfirmModal.
type ConfirmResult struct {
	Handled  bool
	OptionID string
	Canceled bool
}

// ConfirmModal renders a centered confirmation dialog with a message, optional
// scrollable detail lines, and 1..N selectable action buttons.
type ConfirmModal struct {
	Modal    *Modal
	Message  string
	Details  []string
	Options  []ConfirmOption
	Selected int
	Scroll   int
	HoverID  string
	Data     any

	lastDetailH int
}

// NewConfirmModal builds a centered ConfirmModal with Esc/backdrop cancel.
func NewConfirmModal(id, title, message string, options ...ConfirmOption) *ConfirmModal {
	m := NewModal(id, title)
	m.WidthPct = 58
	m.HeightPct = 42
	m.MinWidth = 40
	m.MaxWidth = 76
	m.MinHeight = 8
	m.MaxHeight = 22
	m.FooterHints = []KeyHint{
		{Key: "←/→", Label: "Choose"},
		{Key: "Enter", Label: "Confirm"},
		{Key: "Esc", Label: "Cancel"},
	}
	return &ConfirmModal{
		Modal:   m,
		Message: message,
		Options: options,
	}
}

// Open resets selection/scroll and replaces the dialog content.
func (cm *ConfirmModal) Open(title, message string, details []string, data any, options ...ConfirmOption) {
	if cm == nil {
		return
	}
	if cm.Modal != nil {
		cm.Modal.Title = title
	}
	cm.Message = message
	cm.Details = append([]string(nil), details...)
	cm.Options = append([]ConfirmOption(nil), options...)
	cm.Selected = 0
	cm.Scroll = 0
	cm.Data = data
}

// Render paints the modal frame, wrapped message, optional details, and action buttons.
func (cm *ConfirmModal) Render(c *render.Canvas, hm *render.HitMap, th theme.Theme) {
	if cm == nil || cm.Modal == nil || c == nil {
		return
	}
	if cm.Selected < 0 {
		cm.Selected = 0
	}
	if len(cm.Options) > 0 && cm.Selected >= len(cm.Options) {
		cm.Selected = len(cm.Options) - 1
	}

	// Size modal height cleanly to content so short dialogs don't float in empty space.
	estLines := 5 + len(cm.Details)
	if cm.Message != "" {
		estLines += max(1, len(strings.Split(cm.Message, "\n")))
	}
	cm.Modal.Height = min(max(9, estLines+4), 22)

	bodyZ := cm.Modal.BodyZIndex()
	bg := th.PopupBG()
	cm.Modal.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		y := rect.Y
		endY := rect.Y + rect.H
		x := rect.X + 1
		w := max(1, rect.W-2)

		// 1. Wrapped primary message.
		if cm.Message != "" && y < endY-2 {
			msgSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg).Bold(true)
			for _, ln := range render.WrapText(cm.Message, w) {
				if y >= endY-2 {
					break
				}
				body.DrawTextEllipsis(x, y, w, ln, msgSt)
				y++
			}
			if y < endY-2 {
				y++
			}
		}

		// 2. Optional scrollable detail lines above buttons.
		btnRowY := endY - 1
		detailH := max(0, btnRowY-y-1)
		cm.lastDetailH = detailH
		if len(cm.Details) > 0 && detailH > 0 {
			var wrapped []string
			for _, d := range cm.Details {
				wrapped = append(wrapped, render.WrapText(d, w)...)
			}
			maxScroll := max(0, len(wrapped)-detailH)
			if cm.Scroll > maxScroll {
				cm.Scroll = maxScroll
			}
			if cm.Scroll < 0 {
				cm.Scroll = 0
			}
			detSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
			for i := 0; i < detailH && cm.Scroll+i < len(wrapped); i++ {
				body.DrawTextEllipsis(x, y+i, w, wrapped[cm.Scroll+i], detSt)
			}
		}

		// 3. Action button row aligned cleanly along the bottom of the body.
		bx := x
		for i, opt := range cm.Options {
			if bx >= rect.X+rect.W-1 {
				break
			}
			lbl := opt.Label
			if opt.Key != "" {
				lbl = "[" + opt.Key + "] " + lbl
			}
			id := cm.buttonID(opt.ID)
			wBtn := DrawButton(body, hm, bx, btnRowY, rect.X+rect.W-1-bx, ButtonSpec{
				ID:      id,
				Label:   lbl,
				Tone:    opt.Tone,
				Hovered: cm.HoverID != "" && cm.HoverID == id,
				Active:  i == cm.Selected && !opt.Primary,
				Primary: opt.Primary || i == cm.Selected,
				ZIndex:  bodyZ + 2,
				Data:    confirmBtnHit{modalID: cm.Modal.ID, optionID: opt.ID},
			}, th)
			bx += wBtn + 1
		}
	})
}

type confirmBtnHit struct {
	modalID  string
	optionID string
}

func (cm *ConfirmModal) buttonID(optID string) string {
	return cm.Modal.ID + ":opt:" + optID
}

// HandleKey processes arrows/Tab/Enter/Esc and direct option shortcut keys.
func (cm *ConfirmModal) HandleKey(ev *tcell.EventKey) ConfirmResult {
	if cm == nil || ev == nil {
		return ConfirmResult{}
	}
	name := NormalizeKey(ev)
	if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
		r := ev.Str()
		for _, opt := range cm.Options {
			if opt.Key != "" && strings.EqualFold(opt.Key, r) {
				return ConfirmResult{Handled: true, OptionID: opt.ID}
			}
		}
	}
	switch name {
	case "escape":
		return ConfirmResult{Handled: true, Canceled: true}
	case "left", "h", "shift+tab":
		if len(cm.Options) > 0 {
			cm.Selected = (cm.Selected - 1 + len(cm.Options)) % len(cm.Options)
		}
		return ConfirmResult{Handled: true}
	case "right", "l", "tab":
		if len(cm.Options) > 0 {
			cm.Selected = (cm.Selected + 1) % len(cm.Options)
		}
		return ConfirmResult{Handled: true}
	case "up", "k":
		if cm.Scroll > 0 {
			cm.Scroll--
		}
		return ConfirmResult{Handled: true}
	case "down", "j":
		cm.Scroll++
		return ConfirmResult{Handled: true}
	case "enter":
		if cm.Selected >= 0 && cm.Selected < len(cm.Options) {
			return ConfirmResult{Handled: true, OptionID: cm.Options[cm.Selected].ID}
		}
		return ConfirmResult{Handled: true, Canceled: true}
	}
	return ConfirmResult{Handled: true}
}

// HandleMouse processes button clicks, wheel scrolling over details, and backdrop cancel.
func (cm *ConfirmModal) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) ConfirmResult {
	if cm == nil || ev == nil {
		return ConfirmResult{}
	}
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 {
		if cm.Scroll > 0 {
			cm.Scroll--
		}
		return ConfirmResult{Handled: true}
	}
	if btns&tcell.WheelDown != 0 {
		cm.Scroll++
		return ConfirmResult{Handled: true}
	}
	if hm == nil {
		return ConfirmResult{}
	}
	x, y := ev.Position()
	target, ok := hm.Hit(x, y)
	if btns == tcell.ButtonNone {
		if ok {
			cm.HoverID = target.ID
		} else {
			cm.HoverID = ""
		}
		return ConfirmResult{}
	}
	if btns&tcell.ButtonPrimary == 0 {
		return ConfirmResult{}
	}
	if !ok {
		return ConfirmResult{}
	}
	if bh, isBtn := target.Data.(confirmBtnHit); isBtn && bh.modalID == cm.Modal.ID {
		return ConfirmResult{Handled: true, OptionID: bh.optionID}
	}
	if cm.Modal != nil && cm.Modal.HandleMouse(ev, hm) {
		return ConfirmResult{Handled: true, Canceled: true}
	}
	return ConfirmResult{Handled: true}
}
