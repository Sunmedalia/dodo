package tui

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type badgeTone uint8

const (
	toneDefault badgeTone = iota
	toneMuted
	toneInfo
	toneSuccess
	toneWarning
	toneDanger
	toneAccent
)

type ModalItem struct {
	buttons      []modalButton
	task         *taskRow
	warning      bool
	Section      bool
	Label        string
	AgentState   string // optional semantic color for agent status badges
	Detail       string
	Badge        string
	BadgeTone    badgeTone
	Value        string
	Active       bool
	MRUBoost     int
	Action       func()
	OnRightClick func(anchor core.Rect)
}

// Modal is the single unified overlay widget powering Command Palette, Quick Open,
// New Workspace/Worktree, Agent/Model/Theme pickers, and API Key setup.
type Modal struct {
	formOwner    *FormModal
	formFieldKey string
	taskTable    *viewTable
	list         viewList
	projectMode  string
	Title        string
	Placeholder  string
	Hint         string
	Input        string
	Secret       bool
	Filterable   bool
	IsFilePath   bool
	Items        []ModalItem
	Visible      []ModalItem
	Selected     int
	OnSubmit     func(input string)
	OnHighlight  func(item ModalItem, idx int)
	OnCancel     func()

	// Confirm modals accept y/n shortcuts in addition to Enter/Esc.
	Confirm bool

	// BodyLines renders optional multi-line read-only details above Items
	// (used by confirmation dialogs and operation summaries).
	BodyLines []string
	// ScrollableBody dynamically wraps BodyLines to the modal width and enables
	// vertical scrolling with a scrollbar instead of truncating at 12 lines.
	ScrollableBody bool
	// Wide uses a larger modal footprint (up to 110 cols) for inspecting long
	// commands or multi-line details.
	Wide bool
	// OnKey optionally intercepts key events before default modal handling.
	OnKey func(e *tcell.EventKey, name string) bool
	// OnInputChange runs when text input changes, before refiltering.
	OnInputChange func(input string)

	// Dropdown renders as a compact anchored menu at Anchor instead of a centered dialog.
	Dropdown bool
	Anchor   *core.Rect
	MaxRows  int
	NoBack   bool
	Loading  bool

	rect            core.Rect
	mouseSelect     bool
	itemRect        core.Rect
	firstItem       int
	bodyScroll      int
	bodyRect        core.Rect
	bodyWrapW       int
	bodyWrapped     []string
	bodyViewH       int
	visibleMatches  [][]int
	textInput       TextInput
	lastHiliteInit  bool
	lastHiliteEmpty bool
	lastHiliteKey   string
}

func (m *Modal) notifyHighlight() {
	if m == nil || m.OnHighlight == nil {
		return
	}
	if len(m.Visible) == 0 {
		if !m.lastHiliteInit || !m.lastHiliteEmpty {
			m.lastHiliteInit = true
			m.lastHiliteEmpty = true
			m.lastHiliteKey = ""
			m.OnHighlight(ModalItem{}, -1)
		}
		return
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = len(m.Visible) - 1
	}
	it := m.Visible[m.Selected]
	key := it.Value + "\x00" + it.Label + "\x00" + it.Detail
	if m.lastHiliteInit && !m.lastHiliteEmpty && m.lastHiliteKey == key {
		return
	}
	m.lastHiliteInit = true
	m.lastHiliteEmpty = false
	m.lastHiliteKey = key
	m.OnHighlight(it, m.Selected)
}

func (m *Modal) applyTextChange() {
	m.Input = m.textInput.Value()
	if m.OnInputChange != nil {
		m.OnInputChange(m.Input)
	}
	if m.Filterable {
		m.Selected = 0
	}
	m.refilter()
}

func (m *Modal) isSelectable(idx int) bool {
	return idx >= 0 && idx < len(m.Visible) && !m.Visible[idx].Section
}

func (m *Modal) clampSelection() {
	if len(m.Visible) == 0 {
		m.Selected = 0
		return
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = len(m.Visible) - 1
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	if !m.Visible[m.Selected].Section {
		return
	}
	for i := m.Selected + 1; i < len(m.Visible); i++ {
		if !m.Visible[i].Section {
			m.Selected = i
			return
		}
	}
	for i := m.Selected - 1; i >= 0; i-- {
		if !m.Visible[i].Section {
			m.Selected = i
			return
		}
	}
	m.Selected = 0
}

func (m *Modal) stepSelection(delta int) bool {
	if len(m.Visible) == 0 || delta == 0 {
		return false
	}
	prev := m.Selected
	if delta == 1 || delta == -1 {
		for i := m.Selected + delta; i >= 0 && i < len(m.Visible); i += delta {
			if !m.Visible[i].Section {
				m.Selected = i
				if m.Selected != prev {
					m.notifyHighlight()
					return true
				}
				return false
			}
		}
		return false
	}
	target := m.Selected + delta
	if target < 0 {
		target = 0
	} else if target >= len(m.Visible) {
		target = len(m.Visible) - 1
	}
	dir := 1
	if delta < 0 {
		dir = -1
	}
	for i := target; i >= 0 && i < len(m.Visible); i += dir {
		if !m.Visible[i].Section {
			m.Selected = i
			if m.Selected != prev {
				m.notifyHighlight()
				return true
			}
			return false
		}
	}
	for i := target - dir; i >= 0 && i < len(m.Visible); i -= dir {
		if !m.Visible[i].Section {
			m.Selected = i
			if m.Selected != prev {
				m.notifyHighlight()
				return true
			}
			return false
		}
	}
	return false
}

func (m *Modal) refilter() {
	if !m.Filterable {
		m.Visible = m.Items
		m.visibleMatches = nil
		m.clampSelection()
		return
	}
	q := strings.TrimSpace(m.Input)
	if q == "" {
		hasMRU := false
		for _, it := range m.Items {
			if it.MRUBoost > 0 {
				hasMRU = true
				break
			}
		}
		if hasMRU {
			out := make([]ModalItem, len(m.Items))
			copy(out, m.Items)
			sort.SliceStable(out, func(i, j int) bool {
				return out[i].MRUBoost > out[j].MRUBoost
			})
			m.Visible = out
		} else {
			m.Visible = m.Items
		}
		m.visibleMatches = nil
	} else {
		type scoredItem struct {
			item    ModalItem
			score   int
			matches []int
		}
		query := prepareFuzzyQuery(q)
		scored := make([]scoredItem, 0, min(128, len(m.Items)))
		for _, it := range m.Items {
			if it.Section {
				continue
			}
			if !query.possible(it.Label, it.Detail, it.Badge, it.Value) {
				continue
			}
			// Prefer fuzzy match directly against Label so highlights align cleanly;
			// fall back to combined Label + Detail + Badge for multi-field queries.
			if res := query.score(it.Label, m.IsFilePath); res.matched {
				scored = append(scored, scoredItem{
					item:    it,
					score:   res.score + 20 + it.MRUBoost,
					matches: res.indices,
				})
				continue
			}
			combined := it.Label
			if it.Detail != "" {
				combined += " " + it.Detail
			}
			if it.Badge != "" {
				combined += " " + it.Badge
			}
			if it.Value != "" {
				combined += " " + it.Value
			}
			if len(combined) == len(it.Label) {
				continue
			}
			if res := query.score(combined, m.IsFilePath); res.matched {
				lblLen := len([]rune(it.Label))
				var lblIdx []int
				for _, idx := range res.indices {
					if idx < lblLen {
						lblIdx = append(lblIdx, idx)
					}
				}
				scored = append(scored, scoredItem{
					item:    it,
					score:   res.score + it.MRUBoost,
					matches: lblIdx,
				})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			return scored[i].score > scored[j].score
		})
		out := make([]ModalItem, len(scored))
		matches := make([][]int, len(scored))
		for i, s := range scored {
			out[i] = s.item
			matches[i] = s.matches
		}
		m.Visible = out
		m.visibleMatches = matches
	}
	m.clampSelection()
}

func (c *modalController) openModal(m *Modal) {
	a := c.a
	if !a.inModalAction {
		c.dismissAllModals()
	} else if a.modal != nil && a.modal != m && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	m.refilter()
	m.clampSelection()
	if m.OnHighlight != nil && len(m.Visible) > 0 && m.Selected >= 0 && m.Selected < len(m.Visible) {
		it := m.Visible[m.Selected]
		m.lastHiliteInit = true
		m.lastHiliteEmpty = false
		m.lastHiliteKey = it.Value + "\x00" + it.Label + "\x00" + it.Detail
	}
	a.modal = m
}

func (c *modalController) closeModalOrBack() {
	a := c.a
	if a.modal != nil && a.modal.formOwner != nil {
		a.formModal = a.modal.formOwner
		a.modal = nil
		return
	}
	if a.modal != nil && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	if n := len(a.modalStack); n > 0 {
		a.modal = a.modalStack[n-1]
		a.modalStack = a.modalStack[:n-1]
		return
	}
	a.modal = nil
}

func (c *modalController) dismissAllModals() {
	a := c.a
	if a.formModal != nil && a.formModal.OnCancel != nil {
		a.formModal.OnCancel()
	}
	a.formModal = nil
	if a.modal != nil && a.modal.OnCancel != nil {
		a.modal.OnCancel()
	}
	for i := len(a.modalStack) - 1; i >= 0; i-- {
		if a.modalStack[i] != nil && a.modalStack[i].OnCancel != nil {
			a.modalStack[i].OnCancel()
		}
	}
	a.modal = nil
	a.modalStack = nil
}

func ensureModalBodyWrapped(m *Modal, width int) []string {
	if width < 4 {
		width = 4
	}
	if m.bodyWrapW == width && m.bodyWrapped != nil {
		return m.bodyWrapped
	}
	out := make([]string, 0, len(m.BodyLines))
	for _, raw := range m.BodyLines {
		if raw == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapText(raw, width)...)
	}
	m.bodyWrapW = width
	m.bodyWrapped = out
	return out
}

func (c *modalController) drawModal(screenW, screenH int) {
	a := c.a
	m := a.modal
	if m == nil {
		return
	}
	if m.Dropdown && m.Anchor != nil {
		c.drawDropdown(screenW, screenH, m)
		return
	}
	w := min(78, screenW-2, max(36, screenW-8))
	if m.Wide {
		w = min(110, screenW-2, max(44, screenW-4))
	}
	listH := min(14, max(0, len(m.Visible)))
	if (len(m.Items) > 0 || m.Loading) && listH == 0 {
		listH = 1 // show "No matches" or loading spinner
	}
	showInput := m.Filterable || m.OnSubmit != nil
	bodyH := 0
	var wrappedBody []string
	bodyHasSB := false
	bodyTextW := max(4, w-4)
	var h, y int
	if m.ScrollableBody && len(m.BodyLines) > 0 {
		maxH := max(8, screenH-4)
		if screenH < 14 {
			maxH = max(6, screenH-2)
		}
		fixedH := 4
		if listH == 0 {
			fixedH = 3
		}
		if showInput {
			fixedH += 2
		}
		if listH > 0 {
			listH = min(listH, 10, max(1, maxH-fixedH-2))
		}
		availBodyH := max(2, maxH-fixedH-listH)
		if m.bodyWrapW == max(4, w-5) && w-2 > 12 && m.bodyWrapped != nil && len(m.bodyWrapped) > availBodyH {
			bodyHasSB = true
			bodyTextW = max(4, w-5)
			wrappedBody = m.bodyWrapped
			bodyH = availBodyH
		} else {
			wrappedBody = ensureModalBodyWrapped(m, bodyTextW)
			bodyH = min(len(wrappedBody), availBodyH)
			if len(wrappedBody) > bodyH && w-2 > 12 {
				bodyHasSB = true
				bodyTextW = max(4, w-5)
				wrappedBody = ensureModalBodyWrapped(m, bodyTextW)
				bodyH = min(len(wrappedBody), availBodyH)
			}
		}
		h = min(maxH, fixedH+bodyH+listH)
		y = max(1, (screenH-h)/2)
		maxScroll := max(0, len(wrappedBody)-bodyH)
		if m.bodyScroll > maxScroll {
			m.bodyScroll = maxScroll
		}
		if m.bodyScroll < 0 {
			m.bodyScroll = 0
		}
	} else {
		if len(m.BodyLines) > 0 {
			bodyH = min(12, len(m.BodyLines))
		}
		if showInput {
			h = 5 + listH
			if bodyH > 0 {
				h += bodyH + 1
			}
		} else {
			h = 4 + bodyH + listH
		}
		if h > screenH-4 {
			h = max(6, screenH-4)
			if !showInput {
				avail := max(2, h-4)
				if listH > avail-1 {
					listH = max(1, avail/2)
				}
				bodyH = max(1, min(len(m.BodyLines), avail-listH))
			} else {
				listH = max(1, h-5)
				bodyH = 0
			}
		}
		y = max(1, (screenH-h)/3)
	}
	x := (screenW - w) / 2
	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}
	m.bodyRect = core.Rect{}
	m.bodyViewH = 0

	a.fill(m.rect, a.styles.Raised)
	escBadge := "Esc"
	if len(a.modalStack) > 0 {
		escBadge = "Esc back"
	}
	headerBadge := escBadge
	headerBadgeSt := a.styles.Muted
	switch {
	case m.Loading:
		headerBadge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		headerBadgeSt = a.styles.Accent.Bold(true)
	case m.ScrollableBody && len(wrappedBody) > bodyH && bodyH > 0:
		headerBadge = fmt.Sprintf("L%d-%d/%d", m.bodyScroll+1, min(len(wrappedBody), m.bodyScroll+bodyH), len(wrappedBody)) + a.dotSep() + escBadge
	case len(m.Items) > 0:
		visN := len(m.Visible)
		totN := len(m.Items)
		var countBadge string
		if visN == 0 {
			countBadge = fmt.Sprintf("0/%d", totN)
		} else if visN != totN {
			countBadge = fmt.Sprintf("%d/%d (%d)", m.Selected+1, visN, totN)
		} else {
			countBadge = fmt.Sprintf("%d/%d", m.Selected+1, totN)
		}
		headerBadge = countBadge + a.dotSep() + escBadge
	}
	inner := a.drawPaneFrame(m.rect, m.Title, headerBadge, headerBadgeSt, true, 0)

	curY := inner.Y
	if showInput {
		// Input field row with horizontal cursor-following panning
		inR := core.Rect{X: inner.X + 1, Y: curY, W: max(0, inner.W-2), H: 1}
		a.fill(inR, a.styles.Surface)
		m.textInput.SyncFrom(m.Input)
		cx := m.textInput.Render(
			a,
			inR.X+1, inR.Y, max(0, inR.W-2),
			a.styles.Surface.Foreground(a.palette.FG),
			a.styles.Surface.Foreground(a.palette.Muted),
			a.cleanASCII(m.Placeholder),
			m.Secret,
		)
		if a.screen != nil {
			a.screen.ShowCursor(cx, inR.Y)
		}
		curY += 2
	}

	if bodyH > 0 {
		if m.ScrollableBody && len(wrappedBody) > 0 {
			m.bodyRect = core.Rect{X: inner.X + 1, Y: curY, W: bodyTextW, H: bodyH}
			m.bodyViewH = bodyH
			for i := 0; i < bodyH && m.bodyScroll+i < len(wrappedBody); i++ {
				line := wrappedBody[m.bodyScroll+i]
				st := a.styles.Raised.Foreground(a.palette.FG)
				trim := strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(trim, "Risk:"):
					if strings.Contains(strings.ToUpper(trim), "HIGH") {
						st = a.styles.Raised.Foreground(a.palette.Danger).Bold(true)
					} else {
						st = a.styles.Raised.Foreground(a.palette.Warning).Bold(true)
					}
				case strings.HasPrefix(trim, "CWD:"), strings.HasPrefix(trim, "Tool:"), strings.HasPrefix(trim, "Title:"), strings.HasPrefix(trim, "Command:"), strings.HasPrefix(trim, "Payload:"):
					st = a.styles.Raised.Foreground(a.palette.Info).Bold(true)
				}
				a.put(inner.X+1, curY+i, bodyTextW, a.cleanASCII(line), st)
			}
			if bodyHasSB {
				a.drawScrollbar(inner.X+inner.W-1, curY, bodyH, len(wrappedBody), m.bodyScroll, bodyH)
			}
		} else {
			bodyW := max(0, inner.W-2)
			for i := 0; i < bodyH; i++ {
				line := m.BodyLines[i]
				if i == bodyH-1 && bodyH < len(m.BodyLines) {
					line = fmt.Sprintf("%s (+%d more)", a.ellipsis(), len(m.BodyLines)-bodyH+1)
				}
				st := a.styles.Raised.Foreground(a.palette.FG)
				trim := strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(trim, "[OK]"):
					st = a.styles.Raised.Foreground(a.palette.Success)
				case strings.HasPrefix(trim, "[FAIL]"), strings.HasPrefix(trim, "!"):
					st = a.styles.Raised.Foreground(a.palette.Warning)
				case strings.HasPrefix(trim, "("), strings.HasPrefix(trim, "Note:"):
					st = a.styles.Raised.Foreground(a.palette.Muted)
				}
				a.put(inner.X+1, curY+i, bodyW, a.fit(a.cleanASCII(line), bodyW), st)
			}
		}
		curY += bodyH + 1
	}

	// Items list with scrollbar
	listY := curY
	if m.Loading && len(m.Items) == 0 {
		a.put(inner.X+2, listY, max(0, inner.W-4), spinnerGlyph(a.animFrame, a.ascii)+" Loading"+a.ellipsis(), a.styles.Accent)
	} else if len(m.Items) > 0 {
		if len(m.Visible) == 0 {
			a.put(inner.X+2, listY, max(0, inner.W-4), "No matching items", a.styles.Muted)
		} else {
			start := 0
			if m.Selected >= listH {
				start = m.Selected - listH + 1
			}
			rows := min(listH, len(m.Visible)-start)
			hasSB := len(m.Visible) > listH && inner.W > 12
			itemW := max(0, inner.W-2)
			if hasSB {
				itemW = max(0, itemW-1)
			}
			m.itemRect = core.Rect{X: inner.X + 1, Y: listY, W: itemW, H: rows}
			m.firstItem = start
			if m.taskTable != nil {
				a.drawTaskTable(m)
			} else {
				a.drawModalList(m)
			}
			if hasSB {
				a.drawScrollbar(inner.X+inner.W-1, listY, listH, len(m.Visible), start, listH)
			}
		}
	}

	// Footer hint
	if m.Hint != "" && inner.H >= 3 {
		a.put(inner.X+1, inner.Y+inner.H-1, max(0, inner.W-2), a.fit(a.cleanASCII(m.Hint), max(0, inner.W-2)), a.styles.Muted)
	}
}
