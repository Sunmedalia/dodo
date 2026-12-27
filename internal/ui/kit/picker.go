package kit

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/term/fuzzy"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// PickerItem describes a selectable entry in FuzzyPicker (commands, files,
// workspaces, models, etc.).
type PickerItem struct {
	ID           string
	Title        string
	Category     string
	CategoryTone BadgeTone
	Detail       string
	Shortcut     string
	Keywords     string
	MRUBoost     int
	Data         any
}

// PickerMatch pairs a filtered PickerItem with its fuzzy score and matched
// rune indices inside Item.Title.
type PickerMatch struct {
	Item         PickerItem
	ItemIndex    int
	Score        int
	TitleIndices []int
}

// PickerAction reports the outcome of a key or mouse event on FuzzyPicker.
type PickerAction struct {
	Handled          bool
	Changed          bool
	SelectionChanged bool
	TabChanged       bool
	TabIndex         int
	Confirmed        bool
	Canceled         bool
	Item             PickerItem
}

type pickerTabHit struct {
	pickerID string
	index    int
}

// FuzzyPicker is a reusable fuzzy-filtered command/file/workspace/model picker
// powered by internal/term/fuzzy, internal/ui/inputbuf.TextInput, and VirtualList.
type FuzzyPicker struct {
	ID                 string
	Prompt             string
	Placeholder        string
	EmptyText          string
	IsPath             bool
	DisableLocalFilter bool
	ClickConfirms      bool
	HoverSelects       bool
	Focused            bool
	ZIndex             int
	Tabs               []string
	ActiveTab          int

	Input inputbuf.TextInput
	List  *VirtualList
	Modal *Modal

	items    []PickerItem
	filtered []PickerMatch
}

// NewFuzzyPicker constructs a FuzzyPicker with a preconfigured Modal frame
// and VirtualList ready for command palette or file/model selection.
func NewFuzzyPicker(id, title string) *FuzzyPicker {
	modal := NewModal(id+":modal", title)
	modal.FooterHints = []KeyHint{
		{Key: "↑/↓", Label: "Navigate"},
		{Key: "Enter", Label: "Select"},
		{Key: "Esc", Label: "Close"},
	}
	list := NewVirtualList(id + ":list")
	list.HitKind = render.HitButton
	list.ZIndex = modal.BodyZIndex()

	return &FuzzyPicker{
		ID:            id,
		Prompt:        "❯ ",
		Placeholder:   "Type to filter…",
		EmptyText:     "No matching items",
		ClickConfirms: true,
		Focused:       true,
		ZIndex:        modal.BodyZIndex(),
		List:          list,
		Modal:         modal,
	}
}

// SetItems replaces the full candidate slice and recomputes fuzzy matches.
func (p *FuzzyPicker) SetItems(items []PickerItem) {
	if p == nil {
		return
	}
	p.items = slices.Clone(items)
	p.Refilter()
}

// Query returns the current live filter query text.
func (p *FuzzyPicker) Query() string {
	if p == nil {
		return ""
	}
	return p.Input.Value()
}

// SetQuery sets the filter input value and immediately re-filters candidates.
func (p *FuzzyPicker) SetQuery(q string) {
	if p == nil {
		return
	}
	p.Input.SetValue(q)
	p.Refilter()
}

// Reset clears the filter input and resets selection to the top item.
func (p *FuzzyPicker) Reset() {
	if p == nil {
		return
	}
	p.Input.Clear()
	p.Refilter()
}

// Filtered returns the currently visible filtered & ranked matches.
func (p *FuzzyPicker) Filtered() []PickerMatch {
	if p == nil || len(p.filtered) == 0 {
		return nil
	}
	out := make([]PickerMatch, len(p.filtered))
	copy(out, p.filtered)
	return out
}

// Selected returns the currently highlighted PickerItem, if any.
func (p *FuzzyPicker) Selected() (PickerItem, bool) {
	if p == nil || p.List == nil {
		return PickerItem{}, false
	}
	idx := p.List.Selection
	if idx < 0 || idx >= len(p.filtered) {
		return PickerItem{}, false
	}
	return p.filtered[idx].Item, true
}

// Refilter scores and ranks items against the current Input query using tui/fuzzy.
func (p *FuzzyPicker) Refilter() {
	if p == nil {
		return
	}
	if p.List == nil {
		p.List = NewVirtualList(p.ID + ":list")
		p.List.HitKind = render.HitButton
	}
	queryStr := strings.TrimSpace(p.Input.Value())
	p.filtered = p.filtered[:0]

	if p.DisableLocalFilter {
		for i, item := range p.items {
			p.filtered = append(p.filtered, PickerMatch{
				Item:      item,
				ItemIndex: i,
				Score:     item.MRUBoost,
			})
		}
	} else if queryStr == "" {
		hasBoost := false
		for i, item := range p.items {
			if item.MRUBoost != 0 {
				hasBoost = true
			}
			p.filtered = append(p.filtered, PickerMatch{
				Item:      item,
				ItemIndex: i,
				Score:     item.MRUBoost,
			})
		}
		if hasBoost {
			sort.SliceStable(p.filtered, func(i, j int) bool {
				return p.filtered[i].Score > p.filtered[j].Score
			})
		}
	} else {
		q := fuzzy.Prepare(queryStr)
		for i, item := range p.items {
			if !q.Possible(item.Title, item.Category, item.Detail, item.Keywords) {
				continue
			}
			titleRes := q.Score(item.Title, p.IsPath)
			if titleRes.Matched {
				p.filtered = append(p.filtered, PickerMatch{
					Item:         item,
					ItemIndex:    i,
					Score:        titleRes.Score + 50 + item.MRUBoost,
					TitleIndices: titleRes.Indices,
				})
				continue
			}
			if p.IsPath && item.Detail != "" {
				detRes := q.Score(item.Detail, true)
				if detRes.Matched {
					p.filtered = append(p.filtered, PickerMatch{
						Item:      item,
						ItemIndex: i,
						Score:     detRes.Score + 25 + item.MRUBoost,
					})
					continue
				}
			}
			combined := strings.TrimSpace(item.Category + " " + item.Title + " " + item.Detail + " " + item.Keywords)
			combRes := q.Score(combined, p.IsPath)
			if combRes.Matched {
				p.filtered = append(p.filtered, PickerMatch{
					Item:      item,
					ItemIndex: i,
					Score:     combRes.Score + item.MRUBoost,
				})
			}
		}
		sort.SliceStable(p.filtered, func(i, j int) bool {
			return p.filtered[i].Score > p.filtered[j].Score
		})
	}

	p.List.SetCount(len(p.filtered))
	if len(p.filtered) > 0 {
		p.List.Top()
	}
}

// RenderModal renders FuzzyPicker inside its centered Modal overlay frame.
func (p *FuzzyPicker) RenderModal(c *render.Canvas, hm *render.HitMap, th theme.Theme) layout.Rect {
	if p == nil || c == nil {
		return layout.Rect{}
	}
	if p.Modal == nil {
		p.Modal = NewModal(p.ID+":modal", "Picker")
	}
	p.ZIndex = p.Modal.BodyZIndex()
	if p.List != nil {
		p.List.ZIndex = p.ZIndex
	}
	return p.Modal.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		p.Render(body, hm, rect, th)
	})
}

// Render draws the live filter input, divider, and fuzzy-matched virtual list inside rect.
func (p *FuzzyPicker) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if p == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	if p.List == nil {
		p.List = NewVirtualList(p.ID + ":list")
		p.List.HitKind = render.HitButton
	}
	p.List.ZIndex = p.ZIndex

	bg := th.PopupBG()
	bgSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', bgSt)

	// Row 0: filter input + right-aligned match counter.
	p.renderInputRow(c, layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, th)
	if rect.H <= 1 {
		return
	}

	nextY := rect.Y + 1
	// Optional filter tab strip (e.g. provider tabs in /model picker).
	if len(p.Tabs) > 0 && rect.H >= 4 {
		tx := rect.X + 1
		endX := rect.X + rect.W - 1
		for i, lbl := range p.Tabs {
			if tx >= endX {
				break
			}
			w := DrawButton(c, hm, tx, nextY, endX-tx, ButtonSpec{
				ID:     fmt.Sprintf("%s:tab:%d", p.ID, i),
				Label:  lbl,
				Tone:   ToneAccent,
				Active: i == p.ActiveTab,
				ZIndex: p.ZIndex + 2,
				Data:   pickerTabHit{pickerID: p.ID, index: i},
			}, th)
			tx += w
		}
		nextY++
	}

	listRect := layout.Rect{X: rect.X, Y: nextY, W: rect.W, H: rect.Y + rect.H - nextY}
	if listRect.H >= 2 {
		divSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg)
		c.DrawHLine(rect.X, nextY, rect.W, '─', divSt)
		listRect.Y++
		listRect.H--
	}
	if listRect.H <= 0 {
		return
	}

	if len(p.filtered) == 0 {
		emptySt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		lc := c.Sub(listRect)
		if listRect.W <= 2 {
			lc.DrawTextEllipsis(listRect.X, listRect.Y, listRect.W, p.EmptyText, emptySt)
		} else {
			lc.DrawTextEllipsis(listRect.X+1, listRect.Y, listRect.W-2, p.EmptyText, emptySt)
		}
		return
	}

	p.List.Render(c, hm, listRect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(p.filtered) {
			return
		}
		p.renderMatchRow(rc, itemRect, p.filtered[idx], selected, th)
	})
}

func (p *FuzzyPicker) renderInputRow(c *render.Canvas, row layout.Rect, th theme.Theme) {
	bg := th.PopupBG()
	elevSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(row, ' ', elevSt)

	countLabel := fmt.Sprintf("%d/%d", len(p.filtered), len(p.items))
	countW := render.MeasureWidth(countLabel)
	promptW := render.MeasureWidth(p.Prompt)
	if promptW >= row.W {
		promptW = 0
	}

	inputX := row.X + promptW
	inputW := row.W - promptW
	if countW+2 < inputW {
		countSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		c.DrawText(row.X+row.W-countW-1, row.Y, countW, countLabel, countSt)
		inputW -= countW + 2
	}
	if promptW > 0 {
		promptSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		c.DrawText(row.X, row.Y, promptW, p.Prompt, promptSt)
	}
	if inputW <= 0 {
		return
	}

	runes := p.Input.Runes()
	cursor := p.Input.Cursor()
	if len(runes) == 0 {
		phSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		c.DrawTextEllipsis(inputX, row.Y, inputW, p.Placeholder, phSt)
		if p.Focused {
			c.SetIMEAnchor(inputX, row.Y)
		}
		return
	}

	cursorCol := render.MeasureWidth(string(runes[:cursor]))
	scrollX := p.Input.ScrollX()
	if cursorCol < scrollX {
		scrollX = cursorCol
	}
	if cursorCol >= scrollX+inputW {
		scrollX = cursorCol - inputW + 1
	}
	if scrollX < 0 {
		scrollX = 0
	}
	p.Input.SetScrollX(scrollX)

	textSt := elevSt
	if p.Input.SelectedAll() {
		textSt = th.SelectionStyle()
	}
	drawClippedInput(c, inputX, row.Y, inputW, scrollX, string(runes), textSt)
	if p.Focused {
		imeX := inputX + min(max(0, cursorCol-scrollX), inputW-1)
		c.SetIMEAnchor(imeX, row.Y)
	}
}

func drawClippedInput(c *render.Canvas, x, y, maxW, scrollX int, text string, st tcell.Style) {
	col := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		gw := render.GraphemeWidth(str)
		if gw <= 0 {
			continue
		}
		if col+gw <= scrollX {
			col += gw
			continue
		}
		vis := col - scrollX
		if vis >= maxW {
			break
		}
		if vis < 0 {
			c.SetCell(x, y, ' ', st)
		} else if vis+gw > maxW {
			c.SetCell(x+vis, y, ' ', st)
			break
		} else {
			c.DrawText(x+vis, y, gw, str, st)
		}
		col += gw
	}
}

func (p *FuzzyPicker) renderMatchRow(c *render.Canvas, rect layout.Rect, m PickerMatch, selected bool, th theme.Theme) {
	rowBG := th.PopupBG()
	rowSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
	if selected {
		rowBG = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	}
	c.Fill(rect, ' ', rowSt)

	x := rect.X
	endX := rect.X + rect.W

	// Selection indicator.
	if selected {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
	} else {
		c.SetCell(x, rect.Y, ' ', rowSt)
	}
	x++
	if x < endX {
		c.SetCell(x, rect.Y, ' ', rowSt)
		x++
	}

	// Reserve right-aligned shortcut hint if present.
	shortcutW := 0
	if m.Item.Shortcut != "" {
		sw := render.MeasureWidth(m.Item.Shortcut)
		if endX-x > sw+4 {
			shortcutW = sw + 2
			shortSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
			if selected {
				shortSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
			}
			c.DrawText(endX-sw-1, rect.Y, sw, m.Item.Shortcut, shortSt)
		}
	}
	rightLimit := endX - shortcutW

	// Subtle category tag with optional semantic tone when unselected.
	if m.Item.Category != "" && x < rightLimit {
		catW := min(10, rightLimit-x)
		catFG := th.TextMuted
		if !selected && m.Item.CategoryTone != ToneNeutral {
			catFG = ToneColor(m.Item.CategoryTone, th)
		} else if selected {
			catFG = th.TextSecondary
		}
		catSt := tcell.StyleDefault.Foreground(catFG).Background(rowBG)
		drawn := c.DrawTextEllipsis(x, rect.Y, catW, m.Item.Category, catSt)
		if drawn < catW && catW <= 10 {
			x += catW
		} else {
			x += drawn
		}
		if x < rightLimit {
			x++
		}
	}

	// Title with fuzzy match highlight indices.
	if x < rightLimit {
		titleSt := rowSt
		if selected {
			titleSt = titleSt.Bold(false)
		}
		matchSt := tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true).Underline(true)
		tw := DrawFuzzyHighlightedText(c, x, rect.Y, rightLimit-x, m.Item.Title, m.TitleIndices, titleSt, matchSt)
		x += tw
	}

	// Optional muted detail suffix.
	if m.Item.Detail != "" && x+2 < rightLimit {
		detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG)
		if selected {
			detSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
		}
		c.DrawText(x, rect.Y, 2, "  ", rowSt)
		x += 2
		c.DrawTextEllipsis(x, rect.Y, rightLimit-x, m.Item.Detail, detSt)
	}
}

// FuzzyMatch scores candidate text against query using internal/tui/fuzzy and
// returns matched rune indices for highlight rendering.
func FuzzyMatch(query, candidate string, isPath bool) (score int, indices []int, matched bool) {
	q := fuzzy.Prepare(query)
	if strings.TrimSpace(query) == "" {
		return 0, nil, true
	}
	res := q.Score(candidate, isPath)
	return res.Score, res.Indices, res.Matched
}

// DrawFuzzyHighlightedText draws text truncated to maxW while highlighting any
// rune offsets present in indices using matchSt.
func DrawFuzzyHighlightedText(
	c *render.Canvas,
	x, y, maxW int,
	text string,
	indices []int,
	baseSt, matchSt tcell.Style,
) int {
	if maxW <= 0 || text == "" {
		return 0
	}
	if len(indices) == 0 {
		return c.DrawTextEllipsis(x, y, maxW, text, baseSt)
	}
	col := 0
	runeIdx := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		str := g.Str()
		gw := render.GraphemeWidth(str)
		rCount := utf8.RuneCountInString(str)
		if gw <= 0 {
			runeIdx += rCount
			continue
		}
		if col+gw > maxW {
			if maxW-col >= 1 {
				c.SetCell(x+col, y, '…', baseSt)
				col++
			}
			break
		}
		st := baseSt
		pos, _ := slices.BinarySearch(indices, runeIdx)
		if pos < len(indices) && indices[pos] < runeIdx+rCount {
			st = matchSt
		}
		col += c.DrawText(x+col, y, maxW-col, str, st)
		runeIdx += rCount
	}
	return col
}

// HandleKey processes filter typing, list navigation, Enter confirmation, and Esc cancel.
func (p *FuzzyPicker) HandleKey(ev *tcell.EventKey) PickerAction {
	if p == nil || ev == nil {
		return PickerAction{}
	}
	prevItem, hadPrev := p.Selected()
	finishNav := func(changed bool) PickerAction {
		cur, ok := p.Selected()
		selChanged := ok && (!hadPrev || cur.ID != prevItem.ID)
		return PickerAction{
			Handled:          true,
			Changed:          changed,
			SelectionChanged: selChanged,
			Item:             cur,
		}
	}
	name := NormalizeKey(ev)
	switch name {
	case "escape":
		return PickerAction{Handled: true, Canceled: true}
	case "enter":
		if sel, ok := p.Selected(); ok {
			return PickerAction{Handled: true, Confirmed: true, Item: sel}
		}
		return PickerAction{Handled: true}
	case "tab":
		if len(p.Tabs) > 1 {
			p.ActiveTab = (p.ActiveTab + 1) % len(p.Tabs)
			return PickerAction{Handled: true, TabChanged: true, TabIndex: p.ActiveTab}
		}
	case "shift+tab":
		if len(p.Tabs) > 1 {
			p.ActiveTab = (p.ActiveTab - 1 + len(p.Tabs)) % len(p.Tabs)
			return PickerAction{Handled: true, TabChanged: true, TabIndex: p.ActiveTab}
		}
	case "up", "ctrl+p":
		if p.List != nil {
			p.List.SelectPrev()
		}
		return finishNav(false)
	case "down", "ctrl+n":
		if p.List != nil {
			p.List.SelectNext()
		}
		return finishNav(false)
	case "pageup":
		if p.List != nil {
			p.List.PageUp()
		}
		return finishNav(false)
	case "pagedown":
		if p.List != nil {
			p.List.PageDown()
		}
		return finishNav(false)
	}

	if handled, changed := p.Input.HandleKey(ev, name); handled {
		if changed {
			p.Refilter()
		}
		return finishNav(changed)
	}
	return PickerAction{}
}

// HandleMouse handles backdrop dismissal, wheel scrolling, hover preview, and row click selection.
func (p *FuzzyPicker) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) PickerAction {
	if p == nil || ev == nil {
		return PickerAction{}
	}
	if p.Modal != nil && p.Modal.HandleMouse(ev, hm) {
		return PickerAction{Handled: true, Canceled: true}
	}
	if len(p.Tabs) > 0 && hm != nil && ev.Buttons()&tcell.ButtonPrimary != 0 {
		x, y := ev.Position()
		if target, ok := hm.Hit(x, y); ok {
			if thit, ok := target.Data.(pickerTabHit); ok && thit.pickerID == p.ID && thit.index >= 0 && thit.index < len(p.Tabs) {
				if p.ActiveTab != thit.index {
					p.ActiveTab = thit.index
					return PickerAction{Handled: true, TabChanged: true, TabIndex: thit.index}
				}
				return PickerAction{Handled: true}
			}
		}
	}
	if p.List != nil {
		prevItem, hadPrev := p.Selected()
		if p.HoverSelects && ev.Buttons() == tcell.ButtonNone && hm != nil {
			x, y := ev.Position()
			if target, ok := hm.Hit(x, y); ok {
				if idx, matched := p.List.SelectHit(target); matched && idx >= 0 && idx < len(p.filtered) {
					cur := p.filtered[idx].Item
					if !hadPrev || cur.ID != prevItem.ID {
						return PickerAction{Handled: true, SelectionChanged: true, Item: cur}
					}
					return PickerAction{Handled: true}
				}
			}
		}
		handled, idx := p.List.HandleMouse(ev, hm)
		if handled {
			if idx >= 0 && idx < len(p.filtered) && p.ClickConfirms {
				return PickerAction{
					Handled:   true,
					Confirmed: true,
					Item:      p.filtered[idx].Item,
				}
			}
			cur, ok := p.Selected()
			selChanged := ok && (!hadPrev || cur.ID != prevItem.ID)
			return PickerAction{Handled: true, SelectionChanged: selChanged, Item: cur}
		}
	}
	// Consume any remaining clicks/scrolls inside the modal or its backdrop so
	// events never leak through to panes underneath an open picker.
	if p.Modal != nil && hm != nil {
		x, y := ev.Position()
		if target, ok := hm.Hit(x, y); ok && target.ID == p.Modal.ID &&
			(target.Kind == render.HitModal || target.Kind == render.HitBackdrop) {
			return PickerAction{Handled: true}
		}
	}
	return PickerAction{}
}
