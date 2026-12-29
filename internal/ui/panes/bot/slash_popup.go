package bot

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/term/fuzzy"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type botPopupItem struct {
	label     string
	detail    string
	category  string
	insert    string
	directRun bool
	takesArgs bool
	argMode   bool
	argCmd    string
	matches   []int
	section   bool
}

func (m *Model) syncSlashPopup() {
	raw := m.composer.FullText()
	if !strings.HasPrefix(raw, "/") || strings.Contains(raw, "\n") {
		m.popupOpen = false
		return
	}

	// Detect `<cmd> <argQuery>` for second-level argument completion.
	if spIdx := strings.IndexAny(raw, " \t"); spIdx >= 0 {
		cmdToken := strings.ToLower(strings.TrimSpace(raw[:spIdx]))
		rest := strings.TrimLeft(raw[spIdx:], " \t")
		if strings.ContainsAny(rest, " \t") {
			m.popupOpen = false
			return
		}
		m.syncSlashArgPopup(cmdToken, strings.ToLower(rest))
		return
	}

	m.popupArgMode = false
	q := strings.ToLower(strings.TrimPrefix(raw, "/"))
	shiftMatches := func(indices []int) []int {
		if len(indices) == 0 {
			return nil
		}
		out := make([]int, len(indices))
		for i, pos := range indices {
			out[i] = pos + 1
		}
		return out
	}

	if q == "" {
		var grouped []botPopupItem
		firstSelectable := -1
		for _, cat := range botCmdCategories {
			var catItems []botPopupItem
			for _, sc := range botSlashCommands {
				if sc.category != cat.key || sc.secondary {
					continue
				}
				ins := sc.cmd
				if sc.takesArgs {
					ins += " "
				}
				det := sc.desc
				if sc.args != "" {
					det = sc.args + " — " + sc.desc
				}
				catItems = append(catItems, botPopupItem{
					label:     fmt.Sprintf("%-11s", sc.cmd),
					detail:    det,
					category:  cat.key,
					insert:    ins,
					directRun: sc.directRun,
					takesArgs: sc.takesArgs,
				})
			}
			if len(catItems) == 0 {
				continue
			}
			grouped = append(grouped, botPopupItem{label: cat.title, section: true})
			if firstSelectable < 0 {
				firstSelectable = len(grouped)
			}
			grouped = append(grouped, catItems...)
		}
		if len(grouped) == 0 {
			m.popupOpen = false
			return
		}
		m.popupOpen = true
		m.popupItems = grouped
		m.popupSelected = max(0, firstSelectable)
		return
	}

	type scored struct {
		item  botPopupItem
		score int
	}
	var results []scored
	for _, sc := range botSlashCommands {
		cmdName := strings.TrimPrefix(sc.cmd, "/")
		res := fuzzy.Score(q, cmdName, false)
		if !res.Matched {
			continue
		}
		score := res.Score
		if cmdName == q {
			score += 200
		} else if strings.HasPrefix(cmdName, q) {
			score += 40
		}
		if !sc.secondary {
			score += 5
		}
		ins := sc.cmd
		if sc.takesArgs {
			ins += " "
		}
		det := sc.desc
		if sc.args != "" {
			det = sc.args + " — " + sc.desc
		}
		results = append(results, scored{
			item: botPopupItem{
				label:     fmt.Sprintf("%-11s", sc.cmd),
				detail:    det,
				category:  sc.category,
				insert:    ins,
				directRun: sc.directRun,
				takesArgs: sc.takesArgs,
				matches:   shiftMatches(res.Indices),
			},
			score: score,
		})
	}
	if len(results) == 0 {
		m.popupOpen = false
		return
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		return len(results[i].item.insert) < len(results[j].item.insert)
	})
	items := make([]botPopupItem, len(results))
	for i, r := range results {
		items[i] = r.item
	}
	m.popupOpen = true
	m.popupItems = items
	m.popupSelected = 0
}

func (m *Model) syncSlashArgPopup(cmdToken, q string) {
	type argCand struct {
		value  string
		detail string
	}
	var cands []argCand
	switch cmdToken {
	case "/mode":
		cur := m.effectivePermissionMode()
		for _, opt := range []struct{ val, desc string }{
			{modeBypass, "execute tools & CLI without confirmation"},
			{modeConfirm, "prompt before destructive actions"},
			{modeReadOnly, "read-only inspection"},
		} {
			det := opt.desc
			if opt.val == cur {
				det += " (current)"
			}
			cands = append(cands, argCand{value: opt.val, detail: det})
		}

	case "/bot", "/delete":
		for _, b := range m.bots {
			if cmdToken == "/delete" && strings.EqualFold(b.ID, "default") {
				continue
			}
			det := b.Driver
			if strings.EqualFold(b.Driver, "harness") && b.Harness != "" {
				det = b.Harness
			} else if b.Model != "" {
				det = b.Model
			}
			if b.Busy {
				det += " · running"
			}
			if strings.EqualFold(b.ID, m.BotID()) {
				det += " (current)"
			}
			cands = append(cands, argCand{value: b.ID, detail: nonEmpty(b.Name, b.ID) + " · " + det})
		}

	case "/harness", "/new":
		for _, h := range m.availableHarnessChoices() {
			det := "hooked harness"
			if cmdToken == "/harness" && strings.EqualFold(h, m.snap.Harness) {
				det += " (current)"
			}
			cands = append(cands, argCand{value: h, detail: det})
		}

	default:
		m.popupOpen = false
		return
	}

	type scored struct {
		item  botPopupItem
		score int
	}
	var results []scored
	for _, c := range cands {
		var score int
		var matches []int
		if q == "" {
			score = 100
		} else {
			res := fuzzy.Score(q, c.value, false)
			if !res.Matched {
				res2 := fuzzy.Score(q, c.detail, false)
				if !res2.Matched {
					continue
				}
				score = res2.Score
			} else {
				score = res.Score + 40
				if strings.EqualFold(c.value, q) {
					score += 200
				} else if strings.HasPrefix(strings.ToLower(c.value), q) {
					score += 60
				}
				matches = res.Indices
			}
		}
		ins := c.value
		if cmdToken == "/new" {
			ins += " "
		}
		results = append(results, scored{
			item: botPopupItem{
				label:     fmt.Sprintf("%-12s", c.value),
				detail:    c.detail,
				insert:    ins,
				directRun: true,
				argMode:   true,
				argCmd:    cmdToken,
				matches:   matches,
			},
			score: score,
		})
	}
	if len(results) == 0 {
		m.popupOpen = false
		return
	}
	if q != "" {
		sort.SliceStable(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		return len(results[i].item.insert) < len(results[j].item.insert)
	})
	}
	items := make([]botPopupItem, len(results))
	for i, r := range results {
		items[i] = r.item
	}
	m.popupOpen = true
	m.popupArgMode = true
	m.popupItems = items
	m.popupSelected = 0
}

func (m *Model) availableHarnessChoices() []string {
	if m.hookedLoaded {
		return append([]string(nil), m.hookedHarnesses...)
	}
	seen := make(map[string]bool)
	var out []string
	add := func(h string) {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" || seen[h] {
			return
		}
		seen[h] = true
		out = append(out, h)
	}
	for _, h := range m.hookedHarnesses {
		add(h)
	}
	for _, b := range m.bots {
		add(b.Harness)
	}
	add(m.snap.Harness)
	if len(out) == 0 {
		for _, h := range []string{"claude", "codex", "gemini", "opencode", "pi", "agy", "cursor"} {
			add(h)
		}
	}
	return out
}

func (m *Model) movePopupSelection(step int) {
	n := len(m.popupItems)
	if n == 0 {
		return
	}
	for range n {
		m.popupSelected = (m.popupSelected + step + n) % n
		if !m.popupItems[m.popupSelected].section {
			return
		}
	}
}

func (m *Model) handlePopupKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	if !m.popupOpen {
		return nil, false
	}
	switch name {
	case "escape":
		m.popupOpen = false
		return nil, true
	case "up", "ctrl+p":
		m.movePopupSelection(-1)
		return nil, true
	case "down", "ctrl+n":
		m.movePopupSelection(1)
		return nil, true
	case "tab":
		if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
			if m.popupItems[m.popupSelected].section {
				m.movePopupSelection(1)
				return nil, true
			}
			return m.acceptPopupItem(m.popupItems[m.popupSelected], false, ctx), true
		}
	case "enter":
		if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
			if m.popupItems[m.popupSelected].section {
				m.movePopupSelection(1)
				return nil, true
			}
			it := m.popupItems[m.popupSelected]
			if it.argMode {
				return m.acceptPopupItem(it, true, ctx), true
			}
			cur := strings.TrimSpace(m.composer.FullText())
			ins := strings.TrimSpace(it.insert)
			if it.directRun && (!it.takesArgs || strings.EqualFold(cur, ins)) {
				m.popupOpen = false
				m.composer.Clear()
				return m.executeSlashCommand(ins, ctx), true
			}
			return m.acceptPopupItem(it, false, ctx), true
		}
	}
	return nil, false
}

func (m *Model) acceptPopupItem(it botPopupItem, execute bool, ctx pane.Context) runtime.Cmd {
	if it.section {
		return nil
	}
	m.popupOpen = false
	if it.argMode {
		full := strings.TrimSpace(it.argCmd + " " + strings.TrimSpace(it.insert))
		if execute {
			m.composer.Clear()
			return m.executeSlashCommand(full, ctx)
		}
		m.composer.SetValue(it.argCmd + " " + it.insert)
		return nil
	}
	if execute {
		m.composer.Clear()
		return m.executeSlashCommand(strings.TrimSpace(it.insert), ctx)
	}
	m.composer.SetValue(it.insert)
	if it.takesArgs {
		m.syncSlashPopup()
	}
	return nil
}

func (m *Model) composerStatusLine(ctx pane.Context) (string, kit.BadgeTone) {
	if m.noticeText != "" {
		return m.noticeText, m.noticeTone
	}
	if m.popupOpen && len(m.popupItems) > 0 {
		if m.popupSelected >= 0 && m.popupSelected < len(m.popupItems) {
			it := m.popupItems[m.popupSelected]
			cur := strings.TrimSpace(m.composer.FullText())
			if !it.section && it.directRun && (it.argMode || !it.takesArgs || strings.EqualFold(cur, strings.TrimSpace(it.insert))) {
				return "Enter run · Tab fill · Esc dismiss", kit.ToneInfo
			}
		}
		return "Tab complete · Esc dismiss", kit.ToneInfo
	}
	raw := strings.TrimSpace(m.composer.FullText())
	if strings.HasPrefix(raw, "/") {
		cmd := strings.ToLower(strings.Fields(raw)[0])
		for _, sc := range botSlashCommands {
			if sc.cmd == cmd {
				if sc.args != "" {
					return sc.cmd + " " + sc.args + " — " + sc.desc, kit.ToneInfo
				}
				return sc.cmd + " — " + sc.desc + " (Enter)", kit.ToneInfo
			}
		}
		return cmd + " -> pass to bot/harness", kit.ToneNeutral
	}
	_ = ctx
	return "", kit.ToneNeutral
}

func (m *Model) renderSlashPopup(c *render.Canvas, bounds layout.Rect, anchorY int, th theme.Theme, ctx pane.Context) {
	if !m.popupOpen || len(m.popupItems) == 0 || anchorY <= bounds.Y+2 || bounds.W < 20 {
		return
	}
	rows := min(len(m.popupItems), min(12, anchorY-bounds.Y-2))
	if rows < 1 {
		return
	}
	selectableTotal, selectablePos := 0, 0
	for i, it := range m.popupItems {
		if it.section {
			continue
		}
		selectableTotal++
		if i == m.popupSelected {
			selectablePos = selectableTotal
		}
	}
	boxH := rows + 2
	boxW := min(bounds.W-2, 66)
	boxRect := layout.Rect{X: bounds.X + 1, Y: anchorY - boxH, W: boxW, H: boxH}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	title := fmt.Sprintf("Commands (/) %d/%d", selectablePos, selectableTotal)
	if m.popupArgMode {
		title = fmt.Sprintf("Select %d/%d", selectablePos, selectableTotal)
	}
	border := render.BorderRounded
	if ctx.ASCII {
		border = render.BorderASCII
	}
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:       border,
		Focused:      true,
		BorderStyle:  tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		FocusedStyle: tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		Fill:         true,
		FillStyle:    fillSt,
		Title:        title,
		TitleStyle:   tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
	})
	m.hits.Add(render.HitTarget{
		Rect:   boxRect,
		Kind:   render.HitModal,
		ID:     m.btnID("popup_box"),
		ZIndex: 59,
	})
	start := 0
	if m.popupSelected >= inner.H {
		start = m.popupSelected - inner.H + 1
	}
	if inner.H > 1 && start > 0 && start == m.popupSelected && m.popupItems[start-1].section {
		start--
	}
	secPrefix := uiGlyph(ctx, "── ", "-- ")
	for r := 0; r < inner.H && start+r < len(m.popupItems); r++ {
		idx := start + r
		it := m.popupItems[idx]
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + r, W: inner.W, H: 1}
		if it.section {
			c.Fill(rowRect, ' ', fillSt)
			c.DrawTextEllipsis(inner.X+1, inner.Y+r, max(1, inner.W-2), secPrefix+it.label, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
			continue
		}
		sel := idx == m.popupSelected
		st := fillSt
		detSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		hiSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		if sel {
			st = th.SelectionStyle()
			detSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.SurfaceAccent)
			hiSt = tcell.StyleDefault.Foreground(th.Accent).Background(th.SurfaceAccent).Bold(true)
		}
		c.Fill(rowRect, ' ', st)
		used := drawBotHighlighted(c, inner.X+1, inner.Y+r, max(1, inner.W-2), it.label, it.matches, st.Bold(true), hiSt)
		if rem := inner.X + inner.W - 1 - (inner.X + 2 + used); rem > 4 && it.detail != "" {
			c.DrawTextEllipsis(inner.X+2+used, inner.Y+r, rem, it.detail, detSt)
		}
		m.hits.Add(render.HitTarget{
			Rect:   rowRect,
			Kind:   render.HitButton,
			ID:     fmt.Sprintf("%s:popup:%d", m.paneUID, idx),
			Index:  idx,
			Data:   idx,
			ZIndex: 60,
		})
	}
}

func drawBotHighlighted(c *render.Canvas, x, y, maxW int, text string, matches []int, baseSt, hiSt tcell.Style) int {
	if len(matches) == 0 {
		return c.DrawText(x, y, maxW, text, baseSt)
	}
	hi := make(map[int]bool, len(matches))
	for _, pos := range matches {
		hi[pos] = true
	}
	col := 0
	for i, r := range []rune(text) {
		if col >= maxW {
			break
		}
		st := baseSt
		if hi[i] {
			st = hiSt
		}
		w := c.DrawText(x+col, y, maxW-col, string(r), st)
		if w <= 0 {
			break
		}
		col += w
	}
	return col
}
