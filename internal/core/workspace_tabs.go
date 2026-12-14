package core

import (
	"fmt"
	"strings"

	"dodo/internal/terminal"
)

// PaneStatus summarizes one pane inside a workspace tab for sidebar and tab UI.
type PaneStatus struct {
	ID          int
	Tag         string // alphanumeric tag within workspace, e.g. "1a", "1b", "2a"
	FullTag     string // workspace-qualified tag, e.g. "1:1a"
	Kind        PaneKind
	Title       string // display label (custom title, agent name, or pane kind/title)
	CustomTitle bool   // true when the user set an explicit custom title on this pane
	AgentID     string // canonical agent id if an agent is open/detected
	AgentName   string // human display name of agent if open/detected
	State       string // "", "running", "idle", "permission", "error", "done"
	Tool        string // optional active tool name from external hook
	Active      bool
	Hidden      bool
	Running     bool
}

// paneLetter converts a 0-based pane index into a lowercase letter tag:
// 0->"a", 1->"b", ..., 25->"z", 26->"aa", ...
func paneLetter(idx int) string {
	if idx < 0 {
		return "a"
	}
	var rev []byte
	for {
		rev = append(rev, byte('a'+(idx%26)))
		idx = idx/26 - 1
		if idx < 0 {
			break
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return string(rev)
}

// parsePaneLetter converts a lowercase letter tag ("a".."z", "aa"..) back to a 0-based index.
func parsePaneLetter(s string) (int, bool) {
	if s == "" || len(s) > 3 {
		return 0, false
	}
	val := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c = c - 'A' + 'a'
		}
		if c < 'a' || c > 'z' {
			return 0, false
		}
		val = val*26 + int(c-'a') + 1
	}
	return val - 1, true
}

// parseTabPaneTag parses alphanumeric pane locators like "1a" (tab 1, pane a),
// "2b" (tab 2, pane b), or bare "a"/"b" (active tab, pane a/b).
func parseTabPaneTag(s string) (tabIndex int, paneIdx int, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, false
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == len(s) {
		return 0, 0, false
	}
	if i > 0 {
		num := 0
		for j := 0; j < i; j++ {
			num = num*10 + int(s[j]-'0')
		}
		if num <= 0 {
			return 0, 0, false
		}
		tabIndex = num
	}
	if i == 0 && len(s) != 1 {
		// Without a tab number prefix, only single-letter pane tags ("a".."z")
		// are accepted so 2-3 letter kind/direction aliases like "ai"/"sh"/"up"
		// never collide with pane tag resolution.
		return 0, 0, false
	}
	pIdx, ok := parsePaneLetter(s[i:])
	if !ok {
		return 0, 0, false
	}
	return tabIndex, pIdx, true
}

func (m *WorkspaceManager) paneTagLocked(ws *Workspace, tab *WorkspaceTab, paneID int) (tag, fullTag string) {
	if ws == nil || tab == nil || paneID <= 0 {
		return "", ""
	}
	tabIdx := 1
	for i, t := range ws.tabs {
		if t == tab {
			tabIdx = i + 1
			break
		}
	}
	paneIdx := -1
	ordered := tab.Layout.LeafIDs()
	seen := make(map[int]bool, len(ordered))
	for i, pid := range ordered {
		seen[pid] = true
		if pid == paneID {
			paneIdx = i
			break
		}
	}
	if paneIdx < 0 {
		idx := len(ordered)
		for _, hp := range tab.Hidden {
			if hp == nil || seen[hp.PaneID] {
				continue
			}
			if hp.PaneID == paneID {
				paneIdx = idx
				break
			}
			idx++
		}
	}
	if paneIdx < 0 {
		return "", ""
	}
	tag = fmt.Sprintf("%d%s", tabIdx, paneLetter(paneIdx))
	fullTag = fmt.Sprintf("%d:%s", ws.ID, tag)
	return tag, fullTag
}

// PaneTag returns the alphanumeric locator tag (e.g. "1a") and global
// workspace-qualified tag (e.g. "1:1a") for paneID.
func (m *WorkspaceManager) PaneTag(paneID int) (tag, fullTag string) {
	if m == nil || paneID <= 0 {
		return "", ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			return m.paneTagLocked(ws, p.tab, paneID)
		}
	}
	return "", ""
}

// PaneTagShort returns the short alphanumeric tag (e.g. "1a") for paneID.
func (m *WorkspaceManager) PaneTagShort(paneID int) string {
	tag, _ := m.PaneTag(paneID)
	return tag
}

type WorkspaceTabStatus struct {
	ID           int
	Index        int    // 1-based position in the workspace
	Title        string // user title, or auto "<primary pane>"
	RawTitle     string // explicit user-assigned title (empty when auto)
	CustomTitle  bool   // true when the user set an explicit tab title
	Active       bool
	Hidden       int // number of hidden (kept-alive) panes
	RunningCount int
	PermCount    int
	HasError     bool
	PaneIDs      []int
	Panes        []PaneStatus
}

// Label is the short display label, e.g. "1 Claude".
func (s WorkspaceTabStatus) Label() string {
	return fmt.Sprintf("%d %s", s.Index, s.Title)
}

func displayAgentLabel(agentID, agentName string) string {
	if s := strings.TrimSpace(agentName); s != "" {
		return s
	}
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude-code":
		return "Claude Code"
	case "codex", "openai-codex":
		return "Codex"
	case "agy", "antigravity":
		return "Antigravity"
	case "opencode":
		return "OpenCode"
	case "pi", "pi-coding-agent":
		return "Pi Agent"
	case "omp", "oh-my-pi":
		return "OMP"
	case "grok", "grok-cli":
		return "Grok"
	case "gemini", "gemini-cli":
		return "Gemini CLI"
	case "cursor", "cursor-agent":
		return "Cursor"
	case "aider":
		return "Aider"
	case "goose":
		return "Goose"
	default:
		return strings.TrimSpace(agentID)
	}
}

func paneStatusLocked(p *Pane, active, hidden bool) (ps PaneStatus, runningCount, permCount int, hasError bool) {
	if p == nil {
		return PaneStatus{}, 0, 0, false
	}
	ps = PaneStatus{
		ID:     p.ID,
		Kind:   p.Kind,
		Active: active,
		Hidden: hidden,
	}
	switch p.Kind {
	case PaneAgent:
		ps.Title = "Agent"
		if p.Agent != nil {
			as := p.Agent.summary()
			if name := strings.TrimSpace(p.Agent.Snapshot().AgentName); name != "" {
				ps.AgentName = name
				ps.Title = name
			}
			permCount = len(as.Permissions)
			switch {
			case permCount > 0:
				ps.State = "permission"
			case as.TurnActive:
				ps.State = "running"
				ps.Running = true
				runningCount = 1
			case as.State == "error":
				ps.State = "error"
				hasError = true
			default:
				ps.State = "idle"
			}
		}
	case PaneTerminal:
		ps.Title = "Term"
		if tab := p.ActiveTerminal(); tab != nil {
			tab.VTMu.Lock()
			if t := strings.TrimSpace(tab.Title); t != "" && tab.CustomTitle {
				ps.Title = t
			}
			sess := tab.Session
			exited := tab.Exited
			tab.VTMu.Unlock()
			var prog terminal.ProgressInfo
			if sess != nil && !exited {
				prog = sess.ProgressState()
			}
			ext := p.ExternalAgentStatus()
			det := p.DetectedAgentStatus()
			if det != nil && det.Agent != "" {
				ps.AgentID = det.Agent
				ps.AgentName = displayAgentLabel(det.Agent, det.AgentName)
			} else if ext != nil && ext.Agent != "" {
				ps.AgentID = ext.Agent
				ps.AgentName = displayAgentLabel(ext.Agent, "")
			}
			if ps.AgentName != "" && (ps.Title == "Term" || ps.Title == "") {
				ps.Title = ps.AgentName
			}
			switch {
			case ext != nil && ext.State == "permission":
				ps.Tool = ext.Tool
				ps.State = "permission"
				permCount = 1
			case det.IsScreenBlocked():
				ps.State = "permission"
				permCount = 1
			case ext != nil:
				ps.Tool = ext.Tool
				switch ext.State {
				case "running":
					ps.State = "running"
					ps.Running = true
					runningCount = 1
				case "error":
					ps.State = "error"
					hasError = true
				case "completed":
					ps.State = "done"
				case "idle":
					ps.State = "idle"
				}
			case prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal:
				ps.State = "running"
				ps.Running = true
				runningCount = 1
			case det != nil && det.CommandActive:
				if det.Agent != "" {
					if det.Running {
						ps.State = "running"
						ps.Running = true
						runningCount = 1
					} else {
						ps.State = "idle"
					}
				} else {
					ps.State = "running"
					ps.Running = true
					runningCount = 1
				}
			}
		} else {
			if ext := p.ExternalAgentStatus(); ext != nil {
				ps.AgentID = ext.Agent
				ps.AgentName = displayAgentLabel(ext.Agent, "")
				if ps.AgentName != "" {
					ps.Title = ps.AgentName
				}
				ps.Tool = ext.Tool
				switch ext.State {
				case "running":
					ps.State = "running"
					ps.Running = true
					runningCount = 1
				case "permission":
					ps.State = "permission"
					permCount = 1
				case "error":
					ps.State = "error"
					hasError = true
				case "completed":
					ps.State = "done"
				case "idle":
					ps.State = "idle"
				}
			}
		}
	case PaneDiff:
		ps.Title = "Diff"
	case PaneFiles:
		ps.Title = "Files"
	case PaneConfig:
		ps.Title = "Settings"
	case PaneInbox:
		ps.Title = "Inbox"
	default:
		ps.Title = string(p.Kind)
	}
	if ct := strings.TrimSpace(p.CustomTitle); ct != "" {
		ps.Title = ct
		ps.CustomTitle = true
	} else if p.Kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil {
			if title, custom := t.TitleSnapshot(); custom && strings.TrimSpace(title) != "" {
				ps.Title = strings.TrimSpace(title)
				ps.CustomTitle = true
			}
		}
	}
	return ps, runningCount, permCount, hasError
}

func tabStatusLocked(ws *Workspace, tab *WorkspaceTab, index int) WorkspaceTabStatus {
	visibleIDs := tab.Layout.LeafIDs()
	paneIDs := tab.allPaneIDs()
	rawTitle := strings.TrimSpace(tab.Title)
	ts := WorkspaceTabStatus{
		ID:          tab.ID,
		Index:       index + 1,
		Title:       tabTitleLocked(ws, tab),
		RawTitle:    rawTitle,
		CustomTitle: rawTitle != "",
		Active:      tab == ws.WorkspaceTab,
		Hidden:      len(tab.Hidden),
		PaneIDs:     paneIDs,
		Panes:       make([]PaneStatus, 0, len(paneIDs)),
	}
	seen := make(map[int]bool, len(visibleIDs))
	panePos := 0
	for _, pid := range visibleIDs {
		seen[pid] = true
		p := ws.Panes[pid]
		if p == nil {
			continue
		}
		ps, rc, pc, errFlag := paneStatusLocked(p, pid == tab.ActivePaneID, false)
		ps.Tag = fmt.Sprintf("%d%s", index+1, paneLetter(panePos))
		ps.FullTag = fmt.Sprintf("%d:%s", ws.ID, ps.Tag)
		panePos++
		ts.Panes = append(ts.Panes, ps)
		ts.RunningCount += rc
		ts.PermCount += pc
		if errFlag {
			ts.HasError = true
		}
	}
	for _, hp := range tab.Hidden {
		if hp == nil || seen[hp.PaneID] {
			continue
		}
		p := ws.Panes[hp.PaneID]
		if p == nil {
			continue
		}
		ps, rc, pc, errFlag := paneStatusLocked(p, false, true)
		ps.Tag = fmt.Sprintf("%d%s", index+1, paneLetter(panePos))
		ps.FullTag = fmt.Sprintf("%d:%s", ws.ID, ps.Tag)
		panePos++
		ts.Panes = append(ts.Panes, ps)
		ts.RunningCount += rc
		ts.PermCount += pc
		if errFlag {
			ts.HasError = true
		}
	}
	return ts
}

func (m *WorkspaceManager) WorkspaceTabs() (workspaceID int, tabs []WorkspaceTabStatus) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, nil
	}
	tabs = make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, tabStatusLocked(ws, tab, i))
	}
	return ws.ID, tabs
}

// tabBaseTitleLocked derives the default (un-numbered) title from the tab's first pane.
func tabBaseTitleLocked(ws *Workspace, tab *WorkspaceTab) string {
	ids := tab.Layout.LeafIDs()
	if len(ids) == 0 {
		return "Tab"
	}
	p := ws.Panes[ids[0]]
	if p == nil {
		return "Tab"
	}
	switch p.Kind {
	case PaneAgent:
		if p.Agent != nil {
			if name := strings.TrimSpace(p.Agent.Snapshot().AgentName); name != "" {
				return name
			}
		}
		return "Agent"
	case PaneTerminal:
		if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
			return displayAgentLabel(det.Agent, det.AgentName)
		}
		if ext := p.ExternalAgentStatus(); ext != nil && ext.Agent != "" {
			return displayAgentLabel(ext.Agent, "")
		}
		return "Term"
	case PaneDiff:
		return "Diff"
	case PaneFiles:
		return "Files"
	case PaneConfig:
		return "Settings"
	case PaneInbox:
		return "Inbox"
	}
	return "Tab"
}

// tabTitleLocked returns the user title or a name derived from the tab's first pane.
// When multiple auto-titled tabs in the same workspace share the same base name
// (e.g. multiple "Term" tabs), each gets its 1-based tab index suffix ("Term 2", "Term 3")
// so list-tabs and title lookups stay unambiguous.
func tabTitleLocked(ws *Workspace, tab *WorkspaceTab) string {
	if t := strings.TrimSpace(tab.Title); t != "" {
		return t
	}
	base := tabBaseTitleLocked(ws, tab)
	if ws == nil || len(ws.tabs) <= 1 {
		return base
	}
	sameCount := 0
	tabIdx := 0
	for i, other := range ws.tabs {
		if other == tab {
			tabIdx = i + 1
		}
		if strings.TrimSpace(other.Title) == "" && strings.EqualFold(tabBaseTitleLocked(ws, other), base) {
			sameCount++
		}
	}
	if sameCount > 1 && tabIdx > 0 {
		return fmt.Sprintf("%s %d", base, tabIdx)
	}
	return base
}

// RenameWorkspaceTab sets the active tab's title; an empty title restores the auto name.
func (m *WorkspaceManager) RenameWorkspaceTab(title string) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws != nil {
		ws.WorkspaceTab.Title = strings.TrimSpace(title)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
}

// CycleWorkspaceTab moves to the next (delta>0) or previous tab, wrapping around.
func (m *WorkspaceManager) CycleWorkspaceTab(delta int) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || len(ws.tabs) < 2 {
		m.mu.Unlock()
		return false
	}
	cur := 0
	for i, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			cur = i
			break
		}
	}
	n := len(ws.tabs)
	ws.WorkspaceTab = ws.tabs[((cur+delta)%n+n)%n]
	m.mu.Unlock()
	m.emitChange()
	return true
}

// ActiveWorkspaceTabID returns the active workspace and tab IDs.
func (m *WorkspaceManager) ActiveWorkspaceTabID() (workspaceID, tabID int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	return ws.ID, ws.WorkspaceTab.ID
}

// TabActivity reports whether closing tabID would stop a running agent or live shell.
func (m *WorkspaceManager) TabActivity(workspaceID, tabID int) (busy bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for _, tab := range ws.tabs {
			if tab.ID == tabID {
				for _, id := range tab.allPaneIDs() {
					if paneBusy(ws.Panes[id]) {
						return true
					}
				}
			}
		}
	}
	return false
}

// WorkspaceActivity reports whether closing the workspace would stop a running agent or live shell.
func (m *WorkspaceManager) WorkspaceActivity(workspaceID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID == workspaceID {
			for _, p := range ws.Panes {
				if paneBusy(p) {
					return true
				}
			}
		}
	}
	return false
}

// CanClosePane reports whether paneID can currently be closed without violating
// the invariant that a tab keeps at least one visible pane.
func (m *WorkspaceManager) CanClosePane(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return p.tab.hiddenIndex(paneID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1
		}
	}
	return false
}

// CanCloseWorkspaceTab reports whether closing tabID in workspaceID is allowed.
func (m *WorkspaceManager) CanCloseWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	return idx >= 0 && len(ws.tabs) > 1
}

// PaneBusy reports whether closing paneID would stop a running agent turn, pending permission, or active terminal command.
func (m *WorkspaceManager) PaneBusy(paneID int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return paneBusy(p)
		}
	}
	return false
}

func paneBusy(p *Pane) bool {
	if p == nil {
		return false
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return true
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil {
		if ext.State == "running" || ext.State == "permission" {
			return true
		}
	}
	for _, t := range p.Terms {
		t.VTMu.Lock()
		sess := t.Session
		exited := t.Exited
		t.VTMu.Unlock()
		if sess == nil || exited {
			continue
		}
		if sess.IsCommandRunning() {
			return true
		}
		if prog := sess.ProgressState(); (prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal) && !sess.IsShellIdle() {
			return true
		}
	}
	return false
}

func (m *WorkspaceManager) NewWorkspaceTab() {
	m.NewWorkspaceTabWithKind(PaneAgent)
}

func (m *WorkspaceManager) NewWorkspaceTabWithKind(kind PaneKind) *Pane {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	var p *Pane
	if ws != nil {
		p = m.newWorkspaceTabLocked(ws, kind)
	}
	m.mu.Unlock()
	if ws != nil {
		m.emitChange()
	}
	return p
}

// FocusOrOpenTabWithKind focuses an existing pane of kind in the active workspace
// (searching the active tab first, then other tabs, restoring hidden panes if needed)
// or opens a new workspace tab for kind. prevTabID is non-zero when switching from
// a different tab so callers can offer an Esc-to-return flow.
func (m *WorkspaceManager) FocusOrOpenTabWithKind(kind PaneKind) (pane *Pane, prevTabID int, openedNewTab bool) {
	if kind == "" {
		kind = PaneAgent
	}
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil, 0, false
	}
	curTab := ws.WorkspaceTab
	curTabID := 0
	if curTab != nil {
		curTabID = curTab.ID
	}

	findInTab := func(tab *WorkspaceTab) *Pane {
		if tab == nil {
			return nil
		}
		for _, id := range tab.Layout.LeafIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return p
			}
		}
		if idx := tab.hiddenIndexByKind(kind); idx >= 0 {
			if p := ws.Panes[tab.Hidden[idx].PaneID]; p != nil {
				m.ensureVisibleLocked(p)
				return p
			}
		}
		return nil
	}

	if p := findInTab(curTab); p != nil {
		if curTab.ZoomedPaneID != 0 && curTab.ZoomedPaneID != p.ID {
			curTab.ZoomedPaneID = 0
		}
		curTab.ActivePaneID = p.ID
		m.mu.Unlock()
		m.emitChange()
		return p, 0, false
	}

	for _, tab := range ws.tabs {
		if tab == curTab {
			continue
		}
		if p := findInTab(tab); p != nil {
			ws.WorkspaceTab = tab
			if tab.ZoomedPaneID != 0 && tab.ZoomedPaneID != p.ID {
				tab.ZoomedPaneID = 0
			}
			tab.ActivePaneID = p.ID
			m.mu.Unlock()
			m.emitChange()
			return p, curTabID, false
		}
	}

	p := m.newWorkspaceTabLocked(ws, kind)
	m.mu.Unlock()
	m.emitChange()
	return p, curTabID, true
}

func (m *WorkspaceManager) SwitchWorkspaceTab(workspaceID, tabID int) bool {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = ws.tabs[idx]
	m.mu.Unlock()
	m.emitChange()
	return true
}

// MoveWorkspaceTab reorders tabID within workspaceID to 0-based newIndex.
func (m *WorkspaceManager) MoveWorkspaceTab(workspaceID, tabID, newIndex int) bool {
	m.mu.Lock()
	ws, oldIdx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if oldIdx < 0 || len(ws.tabs) < 2 {
		m.mu.Unlock()
		return false
	}
	if newIndex < 0 {
		newIndex = 0
	}
	if newIndex >= len(ws.tabs) {
		newIndex = len(ws.tabs) - 1
	}
	if newIndex == oldIdx {
		m.mu.Unlock()
		return false
	}
	tab := ws.tabs[oldIdx]
	ws.tabs = append(ws.tabs[:oldIdx], ws.tabs[oldIdx+1:]...)
	ws.tabs = append(ws.tabs[:newIndex], append([]*WorkspaceTab{tab}, ws.tabs[newIndex:]...)...)
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) CloseWorkspaceTab(workspaceID, tabID int) error {
	m.mu.Lock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("tab %d not found in workspace %d", tabID, workspaceID)
	}
	if len(ws.tabs) == 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last tab in a workspace")
	}
	tab := ws.tabs[idx]
	ids := tab.allPaneIDs()
	panes := make([]*Pane, 0, len(ids))
	for _, id := range ids {
		panes = append(panes, ws.Panes[id])
		delete(ws.Panes, id)
	}
	ws.tabs = append(ws.tabs[:idx], ws.tabs[idx+1:]...)
	if tab == ws.WorkspaceTab {
		ws.WorkspaceTab = ws.tabs[min(idx, len(ws.tabs)-1)]
	}
	m.mu.Unlock()
	for _, p := range panes {
		go closePaneResources(p)
	}
	m.emitChange()
	return nil
}

func (m *WorkspaceManager) findWorkspaceTabLocked(workspaceID, tabID int) (*Workspace, int) {
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for idx, tab := range ws.tabs {
			if tab.ID == tabID {
				return ws, idx
			}
		}
	}
	return nil, -1
}

// RenameWorkspace sets a workspace's title; an empty title restores the auto
// name (branch, then root directory name).
func (m *WorkspaceManager) RenameWorkspace(wsID int, title string) bool {
	m.mu.Lock()
	var found bool
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Title = strings.TrimSpace(title)
			found = true
			break
		}
	}
	m.mu.Unlock()
	if found {
		m.emitChange()
	}
	return found
}
