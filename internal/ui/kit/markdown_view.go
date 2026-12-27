package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/syntax"
	"dodo/internal/term/color"
	"dodo/internal/term/md"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

const defaultMarkdownCacheCap = 512

// MarkdownCacheKey identifies the rendering inputs that determine a cached
// Markdown layout result for an item.
type MarkdownCacheKey struct {
	ItemID           string
	Width            int
	ContentLen       int
	ThemeName        string
	ThemeFingerprint uint64
	IsDark           bool
	Transparent      bool
	NoColor          bool
	ASCII            bool
	AgentOutput      bool
	Streaming        bool
	AllowFrontmatter bool
	ShowCodeLineNums bool
}

type mdCacheSlotKey struct {
	itemID string
	width  int
}

// MarkdownCacheStats tracks cache performance metrics for diagnostics and testing.
type MarkdownCacheStats struct {
	Hits               int64
	Misses             int64
	IncrementalUpdates int64
	Entries            int
}

type mdCacheEntry struct {
	key         MarkdownCacheKey
	content     string
	lines       []md.RenderedLine
	streamState md.StreamingState
	lastAccess  uint64
}

type mdRendererKey struct {
	themeName        string
	themeFingerprint uint64
	isDark           bool
	transparent      bool
	noColor          bool
	ascii            bool
	agentOutput      bool
}

// MarkdownCache wraps internal/tui/md with a memoized per-(itemID, width) cache
// plus incremental streaming tail state so 60fps streaming updates only re-layout
// the active tail block and scrollable width probes never thrash cache entries.
type MarkdownCache struct {
	MaxEntries int
	ASCII      bool

	entries   map[mdCacheSlotKey]*mdCacheEntry
	renderers map[mdRendererKey]*md.Renderer
	accessSeq uint64
	stats     MarkdownCacheStats
}

// NewMarkdownCache creates a MarkdownCache with bounded LRU capacity.
func NewMarkdownCache(maxEntries int) *MarkdownCache {
	if maxEntries <= 0 {
		maxEntries = defaultMarkdownCacheCap
	}
	return &MarkdownCache{
		MaxEntries: maxEntries,
		entries:    make(map[mdCacheSlotKey]*mdCacheEntry),
		renderers:  make(map[mdRendererKey]*md.Renderer),
	}
}

// NewMarkdownRenderer builds an *md.Renderer configured from th using theme
// tokens and shared SyntaxStyle highlighting.
func NewMarkdownRenderer(th theme.Theme, agentOutput bool) *md.Renderer {
	return NewMarkdownRendererWithASCII(th, agentOutput, false)
}

// NewMarkdownRendererWithASCII builds an *md.Renderer configured from th with
// explicit ASCII fallback mode, NoColor propagation, muted agent syntax, and
// agent diff line-marker coloring.
func NewMarkdownRendererWithASCII(th theme.Theme, agentOutput, ascii bool) *md.Renderer {
	codeBG := th.CodeBG
	if !codeBG.Valid() {
		codeBG = th.Surface0
	}
	inlineBG := th.InlineCodeBG
	if !inlineBG.Valid() {
		inlineBG = th.Surface2
	}
	inlineFG := th.InlineCodeFG
	if !inlineFG.Valid() || inlineFG == tcell.ColorDefault {
		inlineFG = color.EnsureContrastOKLab(th.Accent, inlineBG, 4.5)
		if !inlineBG.Valid() || inlineBG == tcell.ColorDefault {
			inlineFG = color.EnsureContrastOKLab(th.Accent, th.EffectiveBG(), 4.5)
		}
	}
	tableHdrBG := th.TableHeaderBG
	if !tableHdrBG.Valid() {
		tableHdrBG = th.Surface0
	}
	quoteBar := th.QuoteBar
	if !quoteBar.Valid() {
		quoteBar = th.AccentSoft
	}
	disabled := th.Disabled
	if !disabled.Valid() {
		disabled = th.TextMuted
	}
	pal := md.Palette{
		FG:            th.TextPrimary,
		Muted:         th.TextMuted,
		Disabled:      disabled,
		Border:        th.BorderUnfocused,
		Accent:        th.Accent,
		Info:          th.Info,
		Success:       th.Success,
		Warning:       th.Warning,
		CodeBG:        codeBG,
		TableHeaderBG: tableHdrBG,
		InlineCodeFG:  inlineFG,
		NoColor:       th.NoColor,
	}
	styles := md.Styles{
		Base:        th.BaseStyle(),
		Surface:     th.PanelStyle(),
		Muted:       th.MutedStyle(),
		Border:      th.UnfocusedBorderStyle(),
		Accent:      th.AccentStyle(),
		Info:        th.InfoStyle(),
		Success:     th.SuccessStyle(),
		QuoteBar:    tcell.StyleDefault.Foreground(quoteBar).Background(th.Surface0),
		CodeBlock:   tcell.StyleDefault.Foreground(th.TextPrimary).Background(codeBG),
		InlineCode:  tcell.StyleDefault.Foreground(inlineFG).Background(inlineBG),
		TableHeader: tcell.StyleDefault.Foreground(th.Accent).Background(tableHdrBG).Bold(true),
		DiffAdd:     th.DiffAddStyle(),
		DiffDel:     th.DiffDelStyle(),
	}
	if th.NoColor {
		styles.QuoteBar = tcell.StyleDefault.Dim(true)
		styles.CodeBlock = tcell.StyleDefault
		styles.InlineCode = tcell.StyleDefault.Bold(true)
		styles.TableHeader = tcell.StyleDefault.Bold(true).Underline(true)
	}
	mutedTheme := th
	if agentOutput && !th.NoColor {
		mutedTheme.Accent = th.TextMuted
		mutedTheme.Info = th.TextPrimary
		mutedTheme.Success = th.TextPrimary
		mutedTheme.Warning = th.TextPrimary
	}
	dotSep := " · "
	if ascii {
		dotSep = " . "
	}
	cb := md.Callbacks{
		SyntaxStyle: func(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
			return SyntaxStyle(th, tok, bg)
		},
		AgentSyntaxStyle: func(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
			return SyntaxStyle(mutedTheme, tok, bg)
		},
		AgentDiffRuns: func(line string, base tcell.Style) []md.StyledRun {
			if len(line) == 0 || (line[0] != '+' && line[0] != '-') {
				return []md.StyledRun{{Text: line, Style: base}}
			}
			marker := base.Bold(true)
			if !th.NoColor {
				fg := th.Success
				if line[0] == '-' {
					fg = th.Error
				}
				marker = tcell.StyleDefault.Foreground(fg).Background(base.GetBackground()).Bold(true)
			}
			return []md.StyledRun{
				{Text: line[:1], Style: marker},
				{Text: line[1:], Style: base},
			}
		},
		ASCII:  ascii,
		DotSep: dotSep,
	}
	return md.NewRenderer(pal, styles, cb, agentOutput)
}

func (mc *MarkdownCache) rendererFor(th theme.Theme, agentOutput bool) *md.Renderer {
	if mc.renderers == nil {
		mc.renderers = make(map[mdRendererKey]*md.Renderer)
	}
	rk := mdRendererKey{
		themeName:        th.Name,
		themeFingerprint: th.Fingerprint,
		isDark:           th.IsDark,
		transparent:      th.Surface0 == tcell.ColorDefault,
		noColor:          th.NoColor,
		ascii:            mc.ASCII,
		agentOutput:      agentOutput,
	}
	if r, ok := mc.renderers[rk]; ok {
		return r
	}
	if len(mc.renderers) >= 32 {
		clear(mc.renderers)
	}
	r := NewMarkdownRendererWithASCII(th, agentOutput, mc.ASCII)
	mc.renderers[rk] = r
	return r
}

// RenderLines returns memoized md.RenderedLine rows for (itemID, width, len(content), th).
// Historical unchanged items return in O(1); streaming prefix appends update only
// the unfrozen tail block via md.StreamingState.
func (mc *MarkdownCache) RenderLines(itemID, content string, width int, th theme.Theme, opts md.RenderOpts) []md.RenderedLine {
	if width < 1 {
		width = 1
	}
	if mc == nil {
		r := NewMarkdownRenderer(th, opts.AgentOutput)
		return r.Render(content, width, opts, nil)
	}
	if mc.entries == nil {
		mc.entries = make(map[mdCacheSlotKey]*mdCacheEntry)
	}
	mc.accessSeq++
	transparent := th.Surface0 == tcell.ColorDefault
	key := MarkdownCacheKey{
		ItemID:           itemID,
		Width:            width,
		ContentLen:       len(content),
		ThemeName:        th.Name,
		ThemeFingerprint: th.Fingerprint,
		IsDark:           th.IsDark,
		Transparent:      transparent,
		NoColor:          th.NoColor,
		ASCII:            mc.ASCII,
		AgentOutput:      opts.AgentOutput,
		Streaming:        opts.Streaming,
		AllowFrontmatter: opts.AllowFrontmatter,
		ShowCodeLineNums: opts.ShowCodeLineNums,
	}
	slot := mdCacheSlotKey{itemID: itemID, width: width}

	if itemID != "" {
		if entry, ok := mc.entries[slot]; ok {
			if entry.key == key && entry.content == content {
				entry.lastAccess = mc.accessSeq
				mc.stats.Hits++
				return entry.lines
			}
			// Incremental streaming fast-path: same layout width, theme & options, appended content.
			sameLayout := entry.key.Width == width &&
				entry.key.ThemeName == th.Name &&
				entry.key.ThemeFingerprint == th.Fingerprint &&
				entry.key.IsDark == th.IsDark &&
				entry.key.Transparent == transparent &&
				entry.key.NoColor == th.NoColor &&
				entry.key.ASCII == mc.ASCII &&
				entry.key.AgentOutput == opts.AgentOutput &&
				entry.key.AllowFrontmatter == opts.AllowFrontmatter &&
				entry.key.ShowCodeLineNums == opts.ShowCodeLineNums
			if sameLayout && len(content) > len(entry.content) && strings.HasPrefix(content, entry.content) {
				r := mc.rendererFor(th, opts.AgentOutput)
				lines := r.Render(content, width, opts, &entry.streamState)
				if !opts.Streaming {
					entry.streamState = md.StreamingState{}
				}
				entry.key = key
				entry.content = content
				entry.lines = lines
				entry.lastAccess = mc.accessSeq
				mc.stats.IncrementalUpdates++
				return lines
			}
			// Theme, options, or rewritten text invalidated the entry.
			r := mc.rendererFor(th, opts.AgentOutput)
			entry.streamState = md.StreamingState{}
			lines := r.Render(content, width, opts, &entry.streamState)
			if !opts.Streaming {
				entry.streamState = md.StreamingState{}
			}
			entry.key = key
			entry.content = content
			entry.lines = lines
			entry.lastAccess = mc.accessSeq
			mc.stats.Misses++
			return lines
		}
	}

	r := mc.rendererFor(th, opts.AgentOutput)
	entry := &mdCacheEntry{
		key:        key,
		content:    content,
		lastAccess: mc.accessSeq,
	}
	entry.lines = r.Render(content, width, opts, &entry.streamState)
	if !opts.Streaming {
		entry.streamState = md.StreamingState{}
	}
	mc.stats.Misses++
	if itemID != "" {
		mc.entries[slot] = entry
		mc.evictIfNeeded()
	}
	return entry.lines
}

func (mc *MarkdownCache) evictIfNeeded() {
	limit := mc.MaxEntries
	if limit <= 0 {
		limit = defaultMarkdownCacheCap
	}
	for len(mc.entries) > limit {
		var oldestKey mdCacheSlotKey
		var oldestSeq uint64
		first := true
		for k, e := range mc.entries {
			if first || e.lastAccess < oldestSeq {
				oldestKey = k
				oldestSeq = e.lastAccess
				first = false
			}
		}
		if first {
			break
		}
		delete(mc.entries, oldestKey)
	}
}

// FrozenByteOffset reports the number of frozen leading bytes cached for itemID.
func (mc *MarkdownCache) FrozenByteOffset(itemID string) int {
	if mc == nil {
		return 0
	}
	best := 0
	var bestAccess uint64
	for k, entry := range mc.entries {
		if k.itemID == itemID && entry.lastAccess >= bestAccess {
			bestAccess = entry.lastAccess
			best = entry.streamState.FrozenByteOffset()
		}
	}
	return best
}

// Invalidate removes all cached width variants of itemID from the cache.
func (mc *MarkdownCache) Invalidate(itemID string) {
	if mc == nil || mc.entries == nil {
		return
	}
	for k := range mc.entries {
		if k.itemID == itemID {
			delete(mc.entries, k)
		}
	}
}

// Clear flushes all cached Markdown layouts and resets renderer caches.
func (mc *MarkdownCache) Clear() {
	if mc == nil {
		return
	}
	clear(mc.entries)
	clear(mc.renderers)
}

// Stats returns a snapshot of cache hit/miss/incremental metrics.
func (mc *MarkdownCache) Stats() MarkdownCacheStats {
	if mc == nil {
		return MarkdownCacheStats{}
	}
	st := mc.stats
	st.Entries = len(mc.entries)
	return st
}

// DrawRenderedLine paints a single md.RenderedLine onto c inside the 1-row rect.
func DrawRenderedLine(c *render.Canvas, rect layout.Rect, line md.RenderedLine) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	if line.Fill {
		c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', line.Style)
	}
	if len(line.Runs) > 0 {
		x := rect.X
		rem := rect.W
		for _, run := range line.Runs {
			if rem <= 0 {
				break
			}
			w := c.DrawText(x, rect.Y, rem, run.Text, run.Style)
			x += w
			rem -= w
		}
		return
	}
	if line.Text != "" {
		c.DrawText(rect.X, rect.Y, rect.W, line.Text, line.Style)
	}
}

// DrawRenderedLineOnBG paints a single md.RenderedLine onto c inside the 1-row
// rect, substituting replaceBG backgrounds (such as th.Surface0 on tinted
// cards) with newBG while preserving distinct code/diff backgrounds.
func DrawRenderedLineOnBG(c *render.Canvas, rect layout.Rect, line md.RenderedLine, replaceBG, newBG tcell.Color) {
	if replaceBG == newBG {
		DrawRenderedLine(c, rect, line)
		return
	}
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	rebg := func(st tcell.Style) tcell.Style {
		if st.GetBackground() == replaceBG {
			return st.Background(newBG)
		}
		return st
	}
	if line.Fill {
		c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', rebg(line.Style))
	}
	if len(line.Runs) > 0 {
		x := rect.X
		rem := rect.W
		for _, run := range line.Runs {
			if rem <= 0 {
				break
			}
			w := c.DrawText(x, rect.Y, rem, run.Text, rebg(run.Style))
			x += w
			rem -= w
		}
		return
	}
	if line.Text != "" {
		c.DrawText(rect.X, rect.Y, rect.W, line.Text, rebg(line.Style))
	}
}

// MarkdownView renders a scrollable Markdown document backed by a MarkdownCache.
type MarkdownView struct {
	ID            string
	Cache         *MarkdownCache
	ItemID        string
	Content       string
	Opts          md.RenderOpts
	ShowScrollbar bool
	WheelStep     int
	ZIndex        int

	ScrollOffset int

	searchQuery string
	searchWidth int
	matchRows   []int
	activeMatch int

	lastLines int
	lastRect  layout.Rect
	lastViewH int
}

// NewMarkdownView constructs a MarkdownView sharing cache (or creating one if nil).
func NewMarkdownView(id string, cache *MarkdownCache) *MarkdownView {
	if cache == nil {
		cache = NewMarkdownCache(defaultMarkdownCacheCap)
	}
	return &MarkdownView{
		ID:            id,
		Cache:         cache,
		ShowScrollbar: true,
		WheelStep:     3,
		activeMatch:   -1,
	}
}

// SetContent updates the displayed Markdown item and content.
func (mv *MarkdownView) SetContent(itemID, content string) {
	if mv == nil {
		return
	}
	if mv.ItemID != itemID {
		mv.ScrollOffset = 0
	}
	mv.ItemID = itemID
	mv.Content = content
}

// Lines resolves the cached rendered lines for width and th.
func (mv *MarkdownView) Lines(width int, th theme.Theme) []md.RenderedLine {
	if mv == nil {
		return nil
	}
	if mv.Cache == nil {
		mv.Cache = NewMarkdownCache(defaultMarkdownCacheCap)
	}
	return mv.Cache.RenderLines(mv.ItemID, mv.Content, width, th, mv.Opts)
}

func (mv *MarkdownView) clampScroll(total, viewH int) {
	if mv.ScrollOffset < 0 {
		mv.ScrollOffset = 0
	}
	if viewH > 0 {
		maxOff := max(0, total-viewH)
		if mv.ScrollOffset > maxOff {
			mv.ScrollOffset = maxOff
		}
	}
}

// ScrollBy shifts ScrollOffset by delta lines.
func (mv *MarkdownView) ScrollBy(delta int) bool {
	if mv == nil || delta == 0 {
		return false
	}
	prev := mv.ScrollOffset
	mv.ScrollOffset += delta
	mv.clampScroll(mv.lastLines, max(1, mv.lastViewH))
	return mv.ScrollOffset != prev
}

// Top scrolls to the top of the document.
func (mv *MarkdownView) Top() {
	if mv != nil {
		mv.ScrollOffset = 0
	}
}

// Bottom scrolls to the bottom of the document.
func (mv *MarkdownView) Bottom() {
	if mv == nil {
		return
	}
	mv.ScrollOffset = max(0, mv.lastLines-max(1, mv.lastViewH))
}

// PageUp scrolls upward by one viewport height.
func (mv *MarkdownView) PageUp() bool {
	if mv == nil {
		return false
	}
	return mv.ScrollBy(-max(1, mv.lastViewH))
}

// PageDown scrolls downward by one viewport height.
func (mv *MarkdownView) PageDown() bool {
	if mv == nil {
		return false
	}
	return mv.ScrollBy(max(1, mv.lastViewH))
}

// Render paints the visible Markdown rows and optional scrollbar inside rect.
func (mv *MarkdownView) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if mv == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	mv.lastRect = rect
	mv.lastViewH = rect.H
	c.Fill(rect, ' ', th.BaseStyle())

	contentRect := rect
	lines := mv.Lines(contentRect.W, th)
	hasScrollbar := mv.ShowScrollbar && len(lines) > rect.H && rect.W > 1
	if hasScrollbar {
		contentRect.W--
		lines = mv.Lines(contentRect.W, th)
	}
	mv.lastLines = len(lines)
	if mv.searchQuery != "" && mv.searchWidth != contentRect.W {
		mv.searchWidth = contentRect.W
		mv.recomputeMatches(lines)
	}
	mv.clampScroll(len(lines), rect.H)

	qLow := strings.ToLower(mv.searchQuery)
	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)
	activeRow := -1
	if mv.activeMatch >= 0 && mv.activeMatch < len(mv.matchRows) {
		activeRow = mv.matchRows[mv.activeMatch]
	}

	for row := 0; row < contentRect.H; row++ {
		idx := mv.ScrollOffset + row
		if idx >= len(lines) {
			break
		}
		rRect := layout.Rect{X: contentRect.X, Y: contentRect.Y + row, W: contentRect.W, H: 1}
		if qLow != "" {
			hlSt := matchSt
			if idx == activeRow {
				hlSt = activeMatchSt
			}
			drawRenderedLineHighlighted(c, rRect, lines[idx], qLow, hlSt)
		} else {
			DrawRenderedLine(c, rRect, lines[idx])
		}
	}

	if hasScrollbar {
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, len(lines), rect.H, mv.ScrollOffset, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     mv.ID,
				ZIndex: mv.ZIndex,
			})
		}
	}
}

// HandleKey processes vertical scrolling keys.
func (mv *MarkdownView) HandleKey(ev *tcell.EventKey) bool {
	if mv == nil || ev == nil {
		return false
	}
	switch NormalizeKey(ev) {
	case "up", "k":
		return mv.ScrollBy(-1)
	case "down", "j":
		return mv.ScrollBy(1)
	case "pageup":
		return mv.PageUp()
	case "pagedown":
		return mv.PageDown()
	case "home", "g":
		mv.Top()
		return true
	case "end", "G", "shift+g":
		mv.Bottom()
		return true
	}
	return false
}

// HandleMouse processes wheel scrolling and scrollbar clicks.
func (mv *MarkdownView) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if mv == nil || ev == nil {
		return false
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	step := mv.WheelStep
	if step <= 0 {
		step = 3
	}
	if btns&tcell.WheelUp != 0 && mv.lastRect.Contains(x, y) {
		return mv.ScrollBy(-step)
	}
	if btns&tcell.WheelDown != 0 && mv.lastRect.Contains(x, y) {
		return mv.ScrollBy(step)
	}
	if btns&tcell.ButtonPrimary != 0 && hm != nil {
		target, ok := hm.Hit(x, y)
		if ok && target.Kind == render.HitScrollTrack && target.ID == mv.ID && target.Rect.H > 0 {
			maxOff := max(0, mv.lastLines-max(1, mv.lastViewH))
			if maxOff == 0 || target.Rect.H == 1 {
				mv.ScrollOffset = 0
			} else {
				relY := y - target.Rect.Y
				mv.ScrollOffset = (relY*maxOff + (target.Rect.H-1)/2) / (target.Rect.H - 1)
			}
			mv.clampScroll(mv.lastLines, max(1, mv.lastViewH))
			return true
		}
	}
	return false
}
