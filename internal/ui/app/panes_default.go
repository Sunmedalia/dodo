package app

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/agent"
	"dodo/internal/ui/panes/config"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/panes/inbox"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/panes/terminal"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

// DefaultPaneFactory returns the default pane.Factory for the workbench shell,
// wiring all concrete Wave U2 vertical panes (agent, terminal, review/diff,
// files) and falling back cleanly to FallbackPane for Wave U3/custom kinds.
func DefaultPaneFactory() pane.Factory {
	return func(kind, paneUID string, workspaceID int, client appport.WorkbenchClient) pane.Model {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "agent":
			pm := agent.New(paneUID, workspaceID, client.Agent, client.Approvals, client.Files)
			pm.SetConfigPort(client.Config)
			return pm
		case "terminal", "term", "shell":
			return terminal.New(paneUID, workspaceID, client.Terminal, client.TerminalStream)
		case "diff", "review":
			pm := review.New(paneUID, workspaceID, client.Review)
			pm.SetGitPort(client.Git)
			return pm
		case "files", "file", "code":
			return files.New(paneUID, workspaceID, client.Files)
		case "inbox":
			return inbox.New(paneUID, workspaceID, client.Inbox)
		case "group":
			pm := group.New(paneUID, workspaceID, client.Groups, client.GroupMembers, client.Files)
			pm.SetConfigPort(client.Config)
			return pm
		case "config", "settings":
			return config.New(paneUID, workspaceID, client.Config)
		default:
			return NewFallbackPane(kind, paneUID, workspaceID)
		}
	}
}

func applyReviewDefaultViewMode(pm pane.Model, mode string, force bool) {
	if rm, ok := pm.(*review.Model); ok && mode != "" {
		rm.SetDefaultViewMode(mode, force)
	}
}

// FallbackPane is a standalone placeholder pane.Model rendered for any pane
// kind that does not yet have a registered vertical pane implementation.
type FallbackPane struct {
	kind        string
	paneUID     string
	workspaceID int
	title       string
	lastAction  string
	lastKey     string
	frameCount  int
	eventCount  int
}

// NewFallbackPane constructs a placeholder pane.Model for kind and paneUID.
func NewFallbackPane(kind, paneUID string, workspaceID int) *FallbackPane {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		k = "pane"
	}
	return &FallbackPane{
		kind:        k,
		paneUID:     paneUID,
		workspaceID: workspaceID,
		title:       defaultTitleForKind(k),
	}
}

func defaultTitleForKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "":
		return "Pane"
	case "agent":
		return "dodo"
	case "terminal":
		return "Term"
	case "files":
		return "Files"
	case "diff", "review":
		return "Diff"
	default:
		r, sz := utf8.DecodeRuneInString(k)
		if r == utf8.RuneError && sz == 0 {
			return "Pane"
		}
		return string(unicode.ToUpper(r)) + k[sz:]
	}
}

// displayPaneTitle returns a clean, human-readable title for pane headers,
// sidebar rows, and context menus, stripping auto-generated internal mux refs
// such as "Term w1:t1:p3" or "Term p3".
func displayPaneTitle(info appport.PaneInfo, pm pane.Model) string {
	kind := strings.ToLower(strings.TrimSpace(info.Kind))
	raw := strings.TrimSpace(info.Title)

	if kind == "terminal" || kind == "term" || kind == "shell" {
		if raw != "" && !isAutoTermRefTitle(raw, info.Ref, info.PaneID) && !looksLikeHostCWDTitle(raw, info.CWD) {
			return appendTermTabCount(raw, info.TermTabs, info.ActiveTermTab)
		}
		if ext := strings.TrimSpace(info.ExternalAgent); ext != "" {
			return appendTermTabCount(ext, info.TermTabs, info.ActiveTermTab)
		}
		if pm != nil {
			if pt := strings.TrimSpace(pm.Title()); pt != "" &&
				!isAutoTermRefTitle(pt, info.Ref, info.PaneID) &&
				!looksLikeHostCWDTitle(pt, info.CWD) &&
				!strings.EqualFold(pt, "Term") && !strings.EqualFold(pt, "Terminal") {
				return pt
			}
		}
		if len(info.TermTabs) > 0 {
			idx := info.ActiveTermTab
			if idx < 0 || idx >= len(info.TermTabs) {
				idx = 0
				for i, tab := range info.TermTabs {
					if tab.Active {
						idx = i
						break
					}
				}
			}
			if tt := strings.TrimSpace(info.TermTabs[idx].Title); tt != "" &&
				!isAutoTermRefTitle(tt, info.Ref, info.PaneID) &&
				!looksLikeHostCWDTitle(tt, info.CWD) {
				return appendTermTabCount(tt, info.TermTabs, idx)
			}
		}
		if fg := baseProcessName(info.Foreground); fg != "" {
			return appendTermTabCount(fg, info.TermTabs, info.ActiveTermTab)
		}
		return appendTermTabCount(defaultTitleForKind("terminal"), info.TermTabs, info.ActiveTermTab)
	}

	if raw != "" {
		return raw
	}
	if pm != nil {
		if pt := strings.TrimSpace(pm.Title()); pt != "" {
			return pt
		}
	}
	return defaultTitleForKind(info.Kind)
}

func appendTermTabCount(base string, tabs []appport.TerminalTabInfo, activeIdx int) string {
	if len(tabs) <= 1 || strings.HasSuffix(base, ")") {
		return base
	}
	idx := activeIdx
	if idx < 0 || idx >= len(tabs) {
		idx = 0
		for i, tab := range tabs {
			if tab.Active {
				idx = i
				break
			}
		}
	}
	return fmt.Sprintf("%s (%d/%d)", base, idx+1, len(tabs))
}

func isAutoTermRefTitle(title, ref string, paneID int) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	if ref != "" && strings.EqualFold(t, "Term "+strings.TrimSpace(ref)) {
		return true
	}
	if paneID > 0 && strings.EqualFold(t, fmt.Sprintf("Term p%d", paneID)) {
		return true
	}
	rest, ok := strings.CutPrefix(t, "Term ")
	if !ok {
		return false
	}
	return looksLikePaneRef(strings.TrimSpace(rest))
}

func looksLikePaneRef(s string) bool {
	if s == "" {
		return false
	}
	parts := strings.Split(s, ":")
	last := parts[len(parts)-1]
	if len(last) < 2 || (last[0] != 'p' && last[0] != 'P') {
		return false
	}
	for i := 1; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			return false
		}
	}
	for _, seg := range parts[:len(parts)-1] {
		if len(seg) < 2 {
			return false
		}
		prefix := seg[0]
		if prefix != 'w' && prefix != 'W' && prefix != 't' && prefix != 'T' {
			return false
		}
		for i := 1; i < len(seg); i++ {
			if seg[i] < '0' || seg[i] > '9' {
				return false
			}
		}
	}
	return true
}

func looksLikeHostCWDTitle(title, cwd string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	c := strings.TrimSpace(cwd)
	if c != "" && (t == c || strings.HasSuffix(t, ":"+c) || strings.HasSuffix(t, ": "+c)) {
		return true
	}
	if t == "~" || strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~/") {
		return true
	}
	if at := strings.IndexByte(t, '@'); at > 0 {
		if colon := strings.IndexByte(t[at:], ':'); colon > 0 {
			rest := strings.TrimSpace(t[at+colon+1:])
			if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "~") {
				return true
			}
		}
	}
	return false
}

func baseProcessName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, "/\\"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return strings.TrimPrefix(s, "-")
}

// Kind implements pane.Model.
func (p *FallbackPane) Kind() string { return p.kind }

// PaneUID implements pane.Model.
func (p *FallbackPane) PaneUID() string { return p.paneUID }

// Title implements pane.Model.
func (p *FallbackPane) Title() string { return p.title }

// Badge implements pane.Model.
func (p *FallbackPane) Badge() string {
	if p.lastAction != "" {
		return p.lastAction
	}
	return ""
}

// AcceptsRawKeys reports false for the built-in placeholder pane.
func (p *FallbackPane) AcceptsRawKeys() bool { return false }

// FooterHints returns concise placeholder pane hints for the StatusBar.
func (p *FallbackPane) FooterHints() []pane.Hint {
	return []pane.Hint{
		{Key: "^B %", Label: "Split Right"},
		{Key: "^B \"", Label: "Split Down"},
		{Key: "^B z", Label: "Zoom"},
	}
}

// Update handles pane-targeted messages on the placeholder pane.
func (p *FallbackPane) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	switch m := msg.(type) {
	case pane.FocusActionMsg:
		if m.PaneUID != "" && m.PaneUID != p.paneUID {
			return nil
		}
		p.lastAction = m.Action
		if ctx.Notify != nil && m.Action != "" {
			ctx.Notify("info", fmt.Sprintf("%s: %s", p.title, m.Action))
		}
	case runtime.KeyMsg:
		if m.EventKey != nil {
			p.lastKey = kit.NormalizeKey(m.EventKey)
		}
	case store.TerminalFrameMsg:
		if m.PaneUID == p.paneUID {
			p.frameCount++
		}
	case store.AgentStreamMsg:
		if m.PaneUID == p.paneUID {
			p.eventCount++
		}
	}
	return nil
}

// View renders an informative, crisp placeholder surface inside c.Bounds().
func (p *FallbackPane) View(c *render.Canvas, _ *render.HitMap, ctx pane.Context) {
	if c == nil {
		return
	}
	bounds := c.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	th := ctx.Theme
	c.Fill(bounds, ' ', th.BaseStyle())

	title := ctx.Title
	if title == "" {
		title = p.title
	}

	y := bounds.Y
	if bounds.H >= 5 {
		y = bounds.Y + 1
	}
	x := bounds.X + 1
	availW := bounds.W - 2
	if availW <= 0 {
		x = bounds.X
		availW = bounds.W
	}

	bw := kit.DrawBadge(c, x, y, availW, strings.ToUpper(p.kind), paneKindTone(p.kind), th)
	if x+bw+1 < bounds.X+bounds.W {
		c.DrawTextEllipsis(x+bw+1, y, availW-bw-1, title, th.AccentStyle())
	}
	y++

	if y < bounds.Y+bounds.H {
		meta := fmt.Sprintf("uid=%s  ws=%d  size=%dx%d", p.paneUID, p.workspaceID, bounds.W, bounds.H)
		c.DrawTextEllipsis(x, y, availW, meta, th.MutedStyle())
		y++
	}

	if y < bounds.Y+bounds.H {
		y++ // visual breathing room when space permits
	}
	if y < bounds.Y+bounds.H {
		c.DrawTextEllipsis(x, y, availW, "Press ^B : for Command Palette or ^B ? for Help", th.SecondaryStyle())
		y++
	}

	if p.lastAction != "" && y < bounds.Y+bounds.H {
		st := tcell.StyleDefault.Foreground(th.Info).Background(th.Surface0)
		c.DrawTextEllipsis(x, y, availW, "Last action: "+p.lastAction, st)
		y++
	}
	if p.lastKey != "" && y < bounds.Y+bounds.H {
		c.DrawTextEllipsis(x, y, availW, "Last key: "+p.lastKey, th.MutedStyle())
		y++
	}
	if (p.frameCount > 0 || p.eventCount > 0) && y < bounds.Y+bounds.H {
		stats := fmt.Sprintf("Stream frames=%d events=%d", p.frameCount, p.eventCount)
		c.DrawTextEllipsis(x, y, availW, stats, th.MutedStyle())
	}
}

// LastAction exposes the most recent FocusActionMsg received by the placeholder pane.
func (p *FallbackPane) LastAction() string { return p.lastAction }

// LastKey exposes the most recent key received by the placeholder pane.
func (p *FallbackPane) LastKey() string { return p.lastKey }

func paneKindTone(kind string) kit.BadgeTone {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agent":
		return kit.ToneAccent
	case "terminal":
		return kit.ToneSuccess
	case "files":
		return kit.ToneInfo
	case "diff", "review":
		return kit.ToneWarning
	default:
		return kit.ToneNeutral
	}
}

func paneKindShortLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agent":
		return "AGENT"
	case "terminal":
		return "TERM"
	case "files":
		return "FILES"
	case "diff", "review":
		return "DIFF"
	case "config":
		return "CFG"
	case "inbox":
		return "INBOX"
	case "group":
		return "GROUP"
	default:
		if kind == "" {
			return "PANE"
		}
		return strings.ToUpper(kind)
	}
}

// clampRect ensures r stays inside parent bounds.
func clampRect(r, parent layout.Rect) layout.Rect {
	if r.W > parent.W {
		r.W = parent.W
	}
	if r.H > parent.H {
		r.H = parent.H
	}
	if r.W < 0 {
		r.W = 0
	}
	if r.H < 0 {
		r.H = 0
	}
	if r.X < parent.X {
		r.X = parent.X
	}
	if r.Y < parent.Y {
		r.Y = parent.Y
	}
	if r.X+r.W > parent.X+parent.W {
		r.X = max(parent.X, parent.X+parent.W-r.W)
	}
	if r.Y+r.H > parent.Y+parent.H {
		r.Y = max(parent.Y, parent.Y+parent.H-r.H)
	}
	return r
}

func (m *WorkbenchModel) bindHistoryScope(pm pane.Model, info appport.PaneInfo) {
	if pm == nil {
		return
	}
	var wsUID, wsRoot string
	for _, ws := range m.store.Snapshot.Workspaces {
		if ws.ID == info.WorkspaceID {
			wsUID = ws.UID
			wsRoot = ws.Root
			break
		}
	}
	if wsUID == "" && wsRoot == "" {
		return
	}
	if scoped, ok := pm.(interface{ SetHistoryScope(string) }); ok && wsUID != "" {
		scoped.SetHistoryScope(wsUID)
	}
	if rooted, ok := pm.(interface{ SetWorkspaceRoot(string) }); ok && wsRoot != "" {
		rooted.SetWorkspaceRoot(wsRoot)
	}
}
