package agent

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// --- @file Attachment Popup ---

type atPopupState struct {
	open         bool
	query        string
	fetchedQuery string
	loading      bool
	seq          uint64
	entries      []appport.FilesTreeEntry
	matchedIdx   [][]int
	selected     int
	errText      string
}

func (m *Model) closeComposerPopups() {
	m.atPopup.open = false
	m.atPopup.loading = false
	m.atPopup.fetchedQuery = ""
	m.atPopup.errText = ""
	m.slashPopup.open = false
	m.slashPopup.userNavigated = false
}

func (m *Model) syncComposerTriggers() runtime.Cmd {
	tr, ok := m.composer.ActiveTrigger()
	if !ok {
		m.closeComposerPopups()
		return nil
	}

	switch tr.Kind {
	case '@':
		m.slashPopup.open = false
		if m.files == nil {
			m.atPopup.open = false
			return nil
		}
		m.atPopup.open = true
		m.atPopup.query = tr.Query
		if tr.Query != m.atPopup.fetchedQuery || (!m.atPopup.loading && len(m.atPopup.entries) == 0 && m.atPopup.seq == 0) {
			m.atPopup.seq++
			m.atPopup.loading = true
			m.atPopup.fetchedQuery = tr.Query
			m.atPopup.errText = ""
			return m.listFilesTreeCmd(tr.Query, m.atPopup.seq)
		}
		return nil

	case '/':
		m.atPopup.open = false
		m.updateSlashPopup(tr.Query)
		if !m.depth.slashFetched && m.advPort() != nil {
			m.depth.slashFetched = true
			return m.listSlashCommandsCmd()
		}
		return nil
	}

	m.closeComposerPopups()
	return nil
}

func (m *Model) recordLocalMRUFile(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	if m.mruFiles == nil {
		m.mruFiles = make(map[string]int)
	}
	m.mruSeq++
	m.mruFiles[path] = m.mruSeq
}

func (m *Model) fileMRUBoost(path string) int {
	if len(m.mruFiles) == 0 {
		return 0
	}
	seq, ok := m.mruFiles[path]
	if !ok || seq <= 0 {
		return 0
	}
	age := m.mruSeq - seq
	if age < 0 {
		age = 0
	}
	boost := 60 - age*4
	if boost < 12 {
		boost = 12
	}
	return boost
}

func (m *Model) handleFileTreeMsg(msg fileTreeMsg) {
	if msg.err == nil && strings.TrimSpace(msg.res.Root) != "" {
		m.depth.workspaceRoot = strings.TrimSpace(msg.res.Root)
	}
	if !m.atPopup.open || msg.seq != m.atPopup.seq {
		return
	}
	m.atPopup.loading = false
	if msg.err != nil {
		m.atPopup.errText = msg.err.Error()
		m.atPopup.entries = nil
		return
	}
	m.atPopup.errText = ""

	q := strings.TrimSpace(m.atPopup.query)
	type scoredEntry struct {
		entry   appport.FilesTreeEntry
		score   int
		indices []int
	}
	var filesList, dirsList []scoredEntry
	for _, entry := range msg.res.Entries {
		path := entryDisplayPath(entry)
		if path == "" {
			continue
		}
		var indices []int
		score := m.fileMRUBoost(path)
		if q != "" {
			sc, idx, matched := kit.FuzzyMatch(q, path, true)
			if !matched {
				continue
			}
			score += sc
			indices = idx
		}
		se := scoredEntry{entry: entry, score: score, indices: indices}
		if entry.Dir {
			dirsList = append(dirsList, se)
		} else {
			filesList = append(filesList, se)
		}
	}
	if q != "" || len(m.mruFiles) > 0 {
		sort.SliceStable(filesList, func(i, j int) bool { return filesList[i].score > filesList[j].score })
		sort.SliceStable(dirsList, func(i, j int) bool { return dirsList[i].score > dirsList[j].score })
	}
	all := append(filesList, dirsList...)
	if q != "" && len(all) == 1 && entryDisplayPath(all[0].entry) == q {
		m.atPopup.open = false
		m.atPopup.entries = nil
		m.atPopup.matchedIdx = nil
		return
	}
	m.atPopup.entries = make([]appport.FilesTreeEntry, len(all))
	m.atPopup.matchedIdx = make([][]int, len(all))
	for i, it := range all {
		m.atPopup.entries[i] = it.entry
		m.atPopup.matchedIdx[i] = it.indices
	}
	if len(m.atPopup.entries) == 0 {
		m.atPopup.selected = -1
	} else if m.atPopup.selected < 0 || m.atPopup.selected >= len(m.atPopup.entries) {
		m.atPopup.selected = 0
	}
}

func entryDisplayPath(e appport.FilesTreeEntry) string {
	if e.RelPath != "" {
		return e.RelPath
	}
	if e.Path != "" {
		return e.Path
	}
	return e.Name
}

func (m *Model) handleAtPopupKey(name string, ctx pane.Context) (runtime.Cmd, bool) {
	switch name {
	case "escape":
		m.atPopup.open = false
		return nil, true
	case "up", "ctrl+p":
		if len(m.atPopup.entries) > 0 {
			m.atPopup.selected = (m.atPopup.selected - 1 + len(m.atPopup.entries)) % len(m.atPopup.entries)
		}
		return nil, true
	case "down", "ctrl+n":
		if len(m.atPopup.entries) > 0 {
			m.atPopup.selected = (m.atPopup.selected + 1) % len(m.atPopup.entries)
		}
		return nil, true
	case "tab", "enter":
		if m.atPopup.selected >= 0 && m.atPopup.selected < len(m.atPopup.entries) {
			m.confirmAtSelection(m.atPopup.selected, ctx)
			return nil, true
		}
		m.atPopup.open = false
		return nil, name == "tab"
	}
	return nil, false
}

func (m *Model) confirmAtSelection(idx int, ctx pane.Context) {
	if idx < 0 || idx >= len(m.atPopup.entries) {
		return
	}
	path := entryDisplayPath(m.atPopup.entries[idx])
	if path == "" {
		return
	}
	m.composer.AddAttachment(path)
	if strings.ContainsAny(path, " \t") {
		m.composer.ApplyTrigger(`@"` + path + `" `)
	} else {
		m.composer.ApplyTrigger("@" + path + " ")
	}
	m.recordLocalMRUFile(path)
	if ctx.HostAction != nil {
		ctx.HostAction(pane.HostAction{Kind: "mru_file", Target: path})
	}
	m.atPopup.open = false
}

func (m *Model) renderAtPopup(c *render.Canvas, hits *render.HitMap, bounds layout.Rect, anchorBottomY int, th theme.Theme) {
	if !m.atPopup.open || anchorBottomY <= bounds.Y+2 || bounds.W < 18 {
		return
	}
	maxRows := min(6, anchorBottomY-bounds.Y-2)
	if maxRows < 1 {
		return
	}
	itemRows := max(1, min(len(m.atPopup.entries), maxRows))
	boxH := itemRows + 2
	boxW := min(bounds.W-2, 56)
	boxRect := layout.Rect{
		X: bounds.X + 1,
		Y: anchorBottomY - boxH,
		W: boxW,
		H: boxH,
	}

	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         "@ Attach File",
		TitleStyle:    tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
		Subtitle:      "Tab/↵ attach",
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	if m.atPopup.loading {
		c.DrawTextEllipsis(inner.X, inner.Y, inner.W, "Loading workspace files…", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.atPopup.errText != "" {
		c.DrawTextEllipsis(inner.X, inner.Y, inner.W, "Error: "+m.atPopup.errText, tcell.StyleDefault.Foreground(th.Error).Background(bg))
		return
	}
	if len(m.atPopup.entries) == 0 {
		c.DrawTextEllipsis(inner.X, inner.Y, inner.W, "No matching files", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}

	start := 0
	if m.atPopup.selected >= inner.H {
		start = m.atPopup.selected - inner.H + 1
	}
	for row := 0; row < inner.H && start+row < len(m.atPopup.entries); row++ {
		idx := start + row
		entry := m.atPopup.entries[idx]
		sel := idx == m.atPopup.selected
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + row, W: inner.W, H: 1}
		st := fillSt
		if sel {
			st = th.SelectionStyle()
		}
		c.Fill(rowRect, ' ', st)
		label := entryDisplayPath(entry)
		if entry.Dir && !strings.HasSuffix(label, "/") {
			label += "/"
		}
		var mIdx []int
		if idx < len(m.atPopup.matchedIdx) {
			mIdx = m.atPopup.matchedIdx[idx]
		}
		hiSt := st.Foreground(th.Accent).Bold(true)
		kit.DrawFuzzyHighlightedText(c, inner.X+1, inner.Y+row, max(1, inner.W-2), label, mIdx, st, hiSt)
		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("agent:at:%d", idx),
				Index:  idx,
				Data:   atPopupHit{index: idx},
				ZIndex: 60,
			})
		}
	}
}

// --- Slash Command Autocomplete Popup ---

type slashCommandSpec struct {
	cmd  string
	args string
	desc string
}

var builtinSlashCommands = []slashCommandSpec{
	{"/help", "", "Show commands & shortcuts"},
	{"/mode", "[mode]", "Switch mode (auto|plan|ask|bypass)"},
	{"/bypass", "", "Bypass approvals (YOLO)"},
	{"/effort", "[level]", "Reasoning effort (off|low|medium|high|max)"},
	{"/thinking", "[mode]", "Thinking display (stream_collapse|expanded|collapsed|hidden)"},
	{"/think", "[mode]", "Alias for /thinking"},
	{"/settings", "", "Open Settings pane (theme, hooks, preferences)"},
	{"/config", "", "Alias for /settings"},
	{"/hooks", "", "Open Settings → External Hooks"},
	{"/group", "", "Open multi-agent @mention Group chat pane"},
	{"/worktree", "", "Manage Git worktree workspaces"},
	{"/model", "[id]", "Switch provider/model"},
	{"/models", "", "Manage configured & remote models"},
	{"/provider", "", "Manage LLM providers & endpoints"},
	{"/apikey", "", "Manage provider API keys & secrets"},
	{"/skills", "", "Manage agent skills & directories"},
	{"/safety", "", "Manage agent safety, web & execution defaults"},
	{"/theme", "[name]", "Open live Theme Picker or apply a theme preset"},
	{"/inbox", "[@agent] [msg]", "Open shared Inbox or send quick inbox message"},
	{"/verify", "[policy]", "Post-edit auto-verify (off|on_failure|always)"},
	{"/goal", "[objective]", "Autonomous goal run (start|pause|resume|stop)"},
	{"/loop", "[interval] [prompt]", "Periodic/continuous loop (pause|resume|trigger|stop)"},
	{"/plan", "", "Toggle plan progress bar"},
	{"/usage", "", "Show context, cache & token details"},
	{"/clear", "", "Clear transcript history"},
	{"/compact", "[focus]", "Compact conversation context"},
	{"/cancel", "", "Cancel active agent turn"},
	{"/rewind", "[id]", "Rewind checkpoint (code + conversation)"},
	{"/resume", "[id|latest]", "Resume saved session (or 'latest')"},
	{"/sessions", "[id|latest]", "Alias for /resume"},
	{"/search", "[query]", "Full-text search across saved sessions"},
	{"/queue", "<prompt>", "Queue follow-up prompt"},
	{"/mcp", "[manage|reconnect <srv>]", "Inspect, manage, or reconnect MCP servers"},
	{"/copy", "", "Copy latest assistant reply"},
	{"/paste", "", "Inspect or expand folded pastes"},
	{"/switch", "<agent>", "Switch agent backend"},
}

func (m *Model) allSlashCommands() []slashCommandSpec {
	out := make([]slashCommandSpec, 0, len(builtinSlashCommands)+len(m.depth.dynamicSlash))
	seen := make(map[string]bool, len(builtinSlashCommands)+len(m.depth.dynamicSlash))
	for _, s := range builtinSlashCommands {
		seen[strings.ToLower(s.cmd)] = true
		out = append(out, s)
	}
	for _, s := range m.depth.dynamicSlash {
		key := strings.ToLower(s.cmd)
		if !seen[key] {
			seen[key] = true
			out = append(out, s)
		}
	}
	return out
}

type slashPopupState struct {
	open          bool
	query         string
	items         []slashCommandSpec
	matchedIdx    [][]int
	selected      int
	userNavigated bool
}

func (m *Model) updateSlashPopup(query string) {
	q := strings.TrimSpace(query)
	type scoredSlash struct {
		spec    slashCommandSpec
		score   int
		indices []int
	}
	var scored []scoredSlash
	for _, spec := range m.allSlashCommands() {
		if q == "" {
			scored = append(scored, scoredSlash{spec: spec})
			continue
		}
		name := strings.TrimPrefix(spec.cmd, "/")
		if sc, idx, ok := kit.FuzzyMatch(q, name, false); ok {
			// Offset match indices by +1 to align over the leading '/' on draw.
			shifted := make([]int, len(idx))
			for i, pos := range idx {
				shifted[i] = pos + 1
			}
			scored = append(scored, scoredSlash{spec: spec, score: sc + 50, indices: shifted})
			continue
		}
		if sc, _, ok := kit.FuzzyMatch(q, spec.desc, false); ok {
			scored = append(scored, scoredSlash{spec: spec, score: sc})
		}
	}
	if len(scored) == 0 {
		m.slashPopup.open = false
		m.slashPopup.items = nil
		m.slashPopup.matchedIdx = nil
		return
	}
	if q != "" {
		sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })
	}
	matched := make([]slashCommandSpec, len(scored))
	matchIdx := make([][]int, len(scored))
	for i, s := range scored {
		matched[i] = s.spec
		matchIdx[i] = s.indices
	}
	if q != "" && len(matched) == 1 && strings.EqualFold(matched[0].cmd, "/"+q) {
		m.slashPopup.open = false
		m.slashPopup.items = nil
		m.slashPopup.matchedIdx = nil
		return
	}
	m.slashPopup.open = true
	m.slashPopup.query = query
	m.slashPopup.items = matched
	m.slashPopup.matchedIdx = matchIdx
	m.slashPopup.userNavigated = false
	if m.slashPopup.selected < 0 || m.slashPopup.selected >= len(matched) {
		m.slashPopup.selected = 0
	}
}

func (m *Model) handleSlashPopupKey(name string) (runtime.Cmd, bool) {
	switch name {
	case "escape":
		m.slashPopup.open = false
		return nil, true
	case "up", "ctrl+p":
		if len(m.slashPopup.items) > 0 {
			m.slashPopup.selected = (m.slashPopup.selected - 1 + len(m.slashPopup.items)) % len(m.slashPopup.items)
			m.slashPopup.userNavigated = true
		}
		return nil, true
	case "down", "ctrl+n":
		if len(m.slashPopup.items) > 0 {
			m.slashPopup.selected = (m.slashPopup.selected + 1) % len(m.slashPopup.items)
			m.slashPopup.userNavigated = true
		}
		return nil, true
	case "tab":
		if m.slashPopup.selected >= 0 && m.slashPopup.selected < len(m.slashPopup.items) {
			m.applySlashSuggestion(m.slashPopup.selected)
			return nil, true
		}
	case "enter":
		if m.slashPopup.selected >= 0 && m.slashPopup.selected < len(m.slashPopup.items) {
			spec := m.slashPopup.items[m.slashPopup.selected]
			isExact := strings.EqualFold(spec.cmd, "/"+strings.TrimSpace(m.slashPopup.query))
			if m.slashPopup.userNavigated || !isExact {
				m.applySlashSuggestion(m.slashPopup.selected)
				if spec.args != "" {
					return nil, true
				}
				return nil, false
			}
		}
	}
	return nil, false
}

func (m *Model) applySlashSuggestion(idx int) {
	if idx < 0 || idx >= len(m.slashPopup.items) {
		return
	}
	spec := m.slashPopup.items[idx]
	rep := spec.cmd
	if spec.args != "" {
		rep += " "
	}
	m.composer.ApplyTrigger(rep)
	m.slashPopup.open = false
	m.slashPopup.userNavigated = false
}

func (m *Model) renderSlashPopup(c *render.Canvas, hits *render.HitMap, bounds layout.Rect, anchorBottomY int, th theme.Theme) {
	if !m.slashPopup.open || len(m.slashPopup.items) == 0 || anchorBottomY <= bounds.Y+2 || bounds.W < 20 {
		return
	}
	itemRows := min(len(m.slashPopup.items), min(6, anchorBottomY-bounds.Y-2))
	if itemRows < 1 {
		return
	}
	boxH := itemRows + 2
	boxW := min(bounds.W-2, 54)
	boxRect := layout.Rect{
		X: bounds.X + 1,
		Y: anchorBottomY - boxH,
		W: boxW,
		H: boxH,
	}
	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	inner := c.DrawBox(boxRect, render.BoxOptions{
		Border:        render.BorderRounded,
		Focused:       true,
		BorderStyle:   tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg),
		FocusedStyle:  tcell.StyleDefault.Foreground(th.BorderFocused).Background(bg),
		Fill:          true,
		FillStyle:     fillSt,
		Title:         "/ Commands",
		TitleStyle:    tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true),
		Subtitle:      "Tab complete",
		SubtitleStyle: tcell.StyleDefault.Foreground(th.TextMuted).Background(bg),
	})
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	start := 0
	if m.slashPopup.selected >= inner.H {
		start = m.slashPopup.selected - inner.H + 1
	}
	for row := 0; row < inner.H && start+row < len(m.slashPopup.items); row++ {
		idx := start + row
		spec := m.slashPopup.items[idx]
		sel := idx == m.slashPopup.selected
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + row, W: inner.W, H: 1}
		st := fillSt
		descSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if sel {
			st = th.SelectionStyle()
			descSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(th.SurfaceAccent)
		}
		c.Fill(rowRect, ' ', st)
		cmdLbl := spec.cmd
		if spec.args != "" {
			cmdLbl += " " + spec.args
		}
		var mIdx []int
		if idx < len(m.slashPopup.matchedIdx) {
			mIdx = m.slashPopup.matchedIdx[idx]
		}
		used := kit.DrawFuzzyHighlightedText(c, inner.X+1, inner.Y+row, max(1, inner.W-2), cmdLbl, mIdx, st.Bold(true), st.Foreground(th.Accent).Bold(true))
		if rem := inner.W - 3 - used; rem > 4 {
			c.DrawTextEllipsis(inner.X+2+used, inner.Y+row, rem, spec.desc, descSt)
		}
		if hits != nil {
			hits.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     "agent:slash:" + spec.cmd,
				Index:  idx,
				Data:   slashPopupHit{index: idx},
				ZIndex: 60,
			})
		}
	}
}
