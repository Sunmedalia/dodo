package tui

import (
	"strings"

	"dodo/internal/core"
	tuitable "dodo/internal/tui/table"

	"github.com/gdamore/tcell/v3"
)

type viewTable struct {
	tuitable.Grid
	rowCount int
}

func (v *viewTable) begin(cols int) {
	v.Grid.Begin(cols)
}

func (v *viewTable) add(text string, st tcell.Style, align tableAlign, expand int) {
	v.Grid.Add(text, st, tuitable.Align(align), expand)
}

type tableSurfaceAdapter struct{ s renderSurface }

func (t tableSurfaceAdapter) FillArea(x, y, w, h int, r rune, style tcell.Style) {
	t.s.FillArea(x, y, w, h, r, style)
}

func (t tableSurfaceAdapter) Put(x, y int, s string, style tcell.Style) {
	t.s.Put(x, y, s, style)
}

func (v *viewTable) draw(screen renderSurface, r core.Rect) {
	if screen == nil {
		return
	}
	v.Grid.Draw(tableSurfaceAdapter{s: screen}, tuitable.Rect{X: r.X, Y: r.Y, W: r.W, H: r.H})
	v.rowCount = v.Grid.RowCount
}

// Matches are rune indices into the label. Apply them when replaying the
// layout so wide glyphs are written once and never cross a column boundary.
func (a *App) highlightLabel(t *viewTable, m *Modal, row int) {
	idx := m.firstItem + row
	if idx >= len(m.visibleMatches) || len(m.visibleMatches[idx]) == 0 {
		return
	}
	c := &t.Cells[len(t.Cells)-1]
	c.Matches = m.visibleMatches[idx]
	c.Highlight = c.Style.Foreground(a.palette.Accent).Bold(true)
	if a.palette.NoColor {
		c.Highlight = c.Highlight.Underline(true)
	}
}

type settingText struct{ id, label, detail, badge, source string }

type viewSettings struct {
	viewTable
	source []settingText
	width  int
	ascii  bool
}

func (v *viewSettings) layout(a *App, rows []configItem, width int) {
	if v.width == width && v.ascii == a.ascii && len(rows) == len(v.source) {
		same := true
		for i, it := range rows {
			if v.source[i] != (settingText{it.id, it.label, it.detail, it.badge, it.sourceTag}) {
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
	values := 0
	for _, it := range rows {
		values = max(values, displayWidth(it.sourceTag)+1+displayWidth(it.badge))
	}
	values = min(values, width/2, max(0, width-7))
	label := max(1, width-values-6)
	detail := 0
	if label >= 36 {
		detail = label / 2
		label -= detail + 1
	}
	t := &v.viewTable
	cols := 3
	if detail > 0 {
		cols++
	}
	t.begin(cols)
	for _, it := range rows {
		v.source = append(v.source, settingText{it.id, it.label, it.detail, it.badge, it.sourceTag})
		st := tcell.StyleDefault
		t.add("  ", st, alignLeft, 0)
		name := a.cleanASCII(it.label)
		if detail > 0 {
			t.add(a.fit(name, label), st, alignLeft, 1)
			t.add(a.fit(a.cleanASCII(it.detail), detail), st, alignLeft, 1)
		} else {
			rootItem := strings.HasPrefix(it.id, "page.") || it.id == "action.reload"
			if !rootItem && it.detail != "" && label-displayWidth(name) >= 7 {
				name += a.dotSep() + a.cleanASCII(it.detail)
			}
			t.add(a.fit(name, label), st, alignLeft, 1)
		}
		val := it.badge
		if it.sourceTag != "" && displayWidth(it.sourceTag+" "+val) <= values {
			val = strings.TrimSpace(it.sourceTag + " " + val)
		}
		t.add(a.fit(a.cleanASCII(val), values), st, alignRight, 0)
	}
}

func (a *App) drawSettingsTable(v *configPaneView, rows []configItem, selected int) {
	r := v.listRect
	r.H = len(rows)
	v.table.layout(a, rows, r.W)
	t := &v.table.viewTable
	for i, it := range rows {
		st := a.styles.Base
		color := a.palette.Accent
		if i == selected {
			st = a.styles.Selection.Bold(true)
		} else if it.modified {
			color = a.palette.Info
		}
		cells := t.Cells[i*t.Cols : (i+1)*t.Cols]
		cells[0].Style = st.Foreground(color)
		cells[1].Style = st
		if t.Cols == 4 {
			cells[2].Style = st.Foreground(a.palette.Muted)
		}
		badge := st.Foreground(a.palette.Muted)
		switch it.badgeStyle {
		case "accent":
			badge = st.Foreground(a.palette.Accent).Bold(true)
		case "success":
			badge = st.Foreground(a.palette.Success).Bold(true)
		case "warning":
			badge = st.Foreground(a.palette.Warning).Bold(true)
		}
		cells[t.Cols-1].Style = badge
	}
	t.draw(a.screen, r)
	if r.W < 2 || a.screen == nil {
		return
	}
	for i, it := range rows {
		mark := "•"
		if a.ascii {
			mark = "*"
		}
		if i == selected {
			mark = a.caretRight()
		} else if !it.modified {
			continue
		}
		a.screen.Put(r.X+1, r.Y+i, mark, t.Cells[i*t.Cols].Style)
	}
}

func (a *App) taskStatusStyle(st tcell.Style, status string) tcell.Style {
	if a.palette.NoColor {
		return st.Bold(true)
	}
	switch status {
	case "succeeded", "done":
		return st.Foreground(a.palette.Success)
	case "pending", "blocked", "waiting":
		return st.Foreground(a.palette.Warning)
	case "failed", "cancelled":
		return st.Foreground(a.palette.Danger)
	default:
		return st.Foreground(a.palette.Accent)
	}
}

func (a *App) drawTaskTable(m *Modal) {
	r := m.itemRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	r.Y--
	r.H++
	t := m.taskTable
	agent, timeCol := r.W >= 48, r.W >= 68
	statusW := min(11, r.W/3)
	titleW := max(1, r.W-statusW-1)
	cols := 2
	if agent {
		cols++
		titleW -= 15
	}
	if timeCol {
		cols++
		titleW -= 13
	}
	t.begin(cols)
	header := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
	t.add("Task", header, alignLeft, 1)
	if agent {
		t.add("Agent", header, alignLeft, 0)
	}
	t.add("Status", header, alignLeft, 0)
	if timeCol {
		t.add("Time", header, alignRight, 0)
	}
	items := m.Visible[m.firstItem : m.firstItem+m.itemRect.H]
	for row, it := range items {
		st := a.styles.Raised
		if m.firstItem+row == m.Selected {
			st = a.styles.Selection.Bold(true)
		}
		if it.Value == "" {
			st = st.Bold(true)
		}
		label := it.Label
		if it.task.reason != "" {
			label += a.dotSep() + it.task.reason
		}
		t.add(a.fit(a.cleanASCII(label), titleW), st, alignLeft, 1)
		a.highlightLabel(t, m, row)
		if agent {
			t.add(a.fit(a.cleanASCII(it.task.agent), 14), st.Foreground(a.palette.Muted), alignLeft, 0)
		}
		t.add(a.fit(it.Badge, statusW), a.taskStatusStyle(st, it.Badge), alignLeft, 0)
		if timeCol {
			t.add(a.fit(it.task.elapsed, 11), st, alignRight, 0)
		}
	}
	t.draw(a.screen, r)
}
