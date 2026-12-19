package tui

import (
	"slices"
	"strings"

	"dodo/internal/core"

	"codeberg.org/tslocum/cview"
	"github.com/gdamore/tcell/v3"
)

// Cache visible text only. Actions, matches and styles always come from the
// current modal, even if an asynchronous refresh keeps the same labels.
type listText struct{ label, detail, badge string }
type viewList struct {
	table          viewTable
	source, fitted []listText
	width          int
	ascii, details bool
}

func (v *viewList) layout(a *App, items []ModalItem, width int) {
	same := v.width == width && v.ascii == a.ascii && len(v.source) == len(items)
	if same {
		for i, it := range items {
			if v.source[i] != (listText{it.Label, it.Detail, it.Badge}) {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	v.width, v.ascii = width, a.ascii
	v.source = v.source[:0]
	v.fitted = v.fitted[:0]
	label, badge := 0, 0
	hasDetail := false
	for _, it := range items {
		v.source = append(v.source, listText{it.Label, it.Detail, it.Badge})
		row := listText{a.cleanASCII(it.Label), a.cleanASCII(it.Detail), a.cleanASCII(it.Badge)}
		v.fitted = append(v.fitted, row)
		label = max(label, displayWidth(row.label))
		badge = max(badge, displayWidth(row.badge))
		hasDetail = hasDetail || row.detail != ""
	}
	// The right-aligned column includes one padding cell and a separator.
	badge = min(badge, width/2, max(0, width-6))
	available := max(1, width-2-badge)
	v.details = hasDetail && available >= 32 && available-label >= 10
	detail := 0
	if v.details {
		detail = available - label - 1
	} else {
		label = available
	}
	for i, row := range v.fitted {
		v.fitted[i] = listText{a.fit(row.label, label), a.fit(row.detail, detail), a.fit(row.badge, badge)}
	}
}

func (a *App) badgeToneStyle(base tcell.Style, tone badgeTone) tcell.Style {
	switch tone {
	case toneMuted:
		return base.Foreground(a.palette.Muted)
	case toneInfo:
		return base.Foreground(a.palette.Info).Bold(true)
	case toneSuccess:
		return base.Foreground(a.palette.Success).Bold(true)
	case toneWarning:
		return base.Foreground(a.palette.Warning).Bold(true)
	case toneDanger:
		return base.Foreground(a.palette.Danger).Bold(true)
	case toneAccent:
		return base.Foreground(a.palette.Accent)
	default:
		return base.Foreground(a.palette.Accent)
	}
}

func (a *App) drawModalList(m *Modal) {
	r := m.itemRect
	if r.H <= 0 || r.W <= 0 || a.screen == nil {
		return
	}
	items := m.Visible[m.firstItem : m.firstItem+r.H]
	v := &m.list
	// Keep the marker outside the text columns to avoid moving search matches.
	if r.W >= 5 {
		r.X += 2
		r.W -= 2
	}
	v.layout(a, items, r.W)
	t := &v.table
	cols := 2
	if v.details {
		cols++
	}
	t.begin(cols)
	for i, row := range v.fitted {
		it := items[i]
		selected := m.firstItem+i == m.Selected
		st := a.styles.Raised
		if selected {
			st = a.styles.Selection.Bold(true)
		} else if it.Active {
			st = st.Foreground(a.palette.Accent).Bold(true)
		}
		if r.X > m.itemRect.X {
			mark := " "
			if selected {
				mark = a.caretRight()
			}
			a.put(m.itemRect.X, r.Y+i, 2, mark+" ", st)
		}
		name := st
		if it.warning || (m.Confirm && m.firstItem+i == 0) {
			name = st.Foreground(a.palette.Warning).Bold(true)
		}
		expand := 1
		if v.details {
			expand = 0
		}
		t.add(row.label, name, cview.AlignLeft, expand)
		a.highlightLabel(t, m, i)
		if v.details {
			muted := st.Foreground(a.palette.Muted)
			if a.palette.NoColor {
				muted = st.Dim(true)
			}
			if selected {
				muted = st
			}
			t.add(row.detail, muted, cview.AlignLeft, 1)
		}
		badge := st.Foreground(a.palette.Accent)
		switch {
		case it.AgentState != "":
			_, badge = a.paneStatusBadge(it.AgentState, st)
		case it.BadgeTone != toneDefault:
			badge = a.badgeToneStyle(st, it.BadgeTone)
		case strings.EqualFold(it.Badge, "danger") || strings.EqualFold(it.Badge, "bypass"):
			badge = st.Foreground(a.palette.Warning).Bold(true)
		case it.Active || strings.EqualFold(it.Badge, "active"):
			badge = st.Foreground(a.palette.Success).Bold(true)
		}
		if a.palette.NoColor {
			badge = st.Bold(true)
		}
		t.add(row.badge, badge, cview.AlignRight, 0)
	}
	t.draw(a.screen, r)
}

type viewTree struct {
	table           viewTable
	rows            []core.TreeRow
	width           int
	ascii, filtered bool
}

func (a *App) drawTreeRows(v *viewTree, r core.Rect, rows []core.TreeRow, selected int, filtered bool) {
	if r.W <= 0 || len(rows) == 0 {
		return
	}
	t := &v.table
	if r.W != v.width || a.ascii != v.ascii || v.filtered != filtered || !slices.Equal(rows, v.rows) {
		v.width, v.ascii, v.filtered = r.W, a.ascii, filtered
		v.rows = append(v.rows[:0], rows...)
		t.begin(1)
		for _, ent := range rows {
			icon := "·"
			if a.ascii {
				icon = "-"
			}
			if ent.Dir {
				icon = a.caretRight()
				if ent.Expanded {
					icon = a.caretDown()
				}
			}
			// Bound indentation before allocating it, preserving room for the basename.
			indent := min(max(ent.Depth, 0), max(0, (r.W-14)/2))
			prefix := " " + strings.Repeat("  ", indent) + icon + " "
			if r.W < 7 {
				prefix = ""
			}
			width := max(1, r.W-displayWidth(prefix)-1)
			name := ent.Name
			if filtered {
				name = a.fitFilePath(name, width)
			} else {
				name = a.fit(name, width)
			}
			t.add(prefix+name, tcell.StyleDefault, cview.AlignLeft, 1)
		}
	}
	for i, ent := range rows {
		st := a.styles.Surface.Foreground(a.palette.FG)
		if ent.Dir {
			st = st.Foreground(a.palette.Info).Bold(true)
		}
		if i == selected {
			st = a.styles.Selection.Bold(true)
		}
		t.cells[i].style = st
	}
	t.draw(a.screen, r)
}
