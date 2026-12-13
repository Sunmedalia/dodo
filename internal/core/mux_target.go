package core

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/terminal"
)

// --- Target Resolution v2 ---

func (m *WorkspaceManager) resolveTargetLocked(target string) (*Workspace, *Pane, error) {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)

	// 1. Empty / active / "." -> active pane in active workspace.
	if t == "" || low == "active" || t == "." {
		ws := m.activeWorkspaceLocked()
		if ws == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("no active pane")
		}
		return ws, p, nil
	}

	// 2. Global %N pane ID.
	if strings.HasPrefix(t, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(t, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + t)
		}
		return m.findPaneByIDLocked(id)
	}

	// 3. Relative / directional targets (tmux & WezTerm style).
	switch low {
	case "last", "{last}":
		if m.lastPaneID > 0 {
			if ws, p, err := m.findPaneByIDLocked(m.lastPaneID); err == nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no previous pane")
	case "next", "{next}", "prev", "{prev}":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		ids := ws.Layout.LeafIDs()
		if len(ids) == 0 {
			return nil, nil, notFoundControl("no visible panes")
		}
		curIdx := 0
		for i, id := range ids {
			if id == ws.ActivePaneID {
				curIdx = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "{prev}" {
			delta = -1
		}
		nextID := ids[(curIdx+delta+len(ids))%len(ids)]
		return ws, ws.Panes[nextID], nil
	case "left", "right", "up", "down":
		ws := m.activeWorkspaceLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, notFoundControl("no active workspace")
		}
		dir := DirLeft
		switch low {
		case "right":
			dir = DirRight
		case "up":
			dir = DirUp
		case "down":
			dir = DirDown
		}
		ids := ws.Layout.LeafIDs()
		rects := make(map[int]Rect, len(ids))
		for _, id := range ids {
			if p := ws.Panes[id]; p != nil && p.Rect.W > 0 && p.Rect.H > 0 {
				rects[id] = p.Rect
			}
		}
		if nextID, ok := NavigateRects(rects, ws.ActivePaneID, dir); ok {
			return ws, ws.Panes[nextID], nil
		}
		return nil, nil, notFoundControl("no pane in direction " + low)
	}

	// 4. Predicate selectors (Kitty-inspired): agent:<id>, title:<substr>, cwd:<substr>, state:<busy|idle|perm>, kind:<k>.
	if ws, p, matched, err := m.resolvePredicateTargetLocked(t); matched {
		return ws, p, err
	}

	// 5. Scoped target: ws:pane or ws:tab.pane (e.g. "fix-auth:term", "2:1.agent", "main:%3").
	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		ws := m.findWorkspaceByTargetLocked(wsPart)
		if ws == nil {
			return nil, nil, notFoundControl("workspace " + wsPart + " not found")
		}
		return m.resolvePaneInWorkspaceLocked(ws, panePart)
	}

	// 6. Pane kind alias (searches active tab visible -> active tab hidden -> other tabs -> other workspaces).
	if kind, ok := NormalizePaneKind(low); ok {
		if ws := m.activeWorkspaceLocked(); ws != nil {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range m.workspaces {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind))
	}

	// 7. Workspace target (ID, title, or branch).
	if ws := m.findWorkspaceByTargetLocked(t); ws != nil {
		if p := ws.ActivePane(); p != nil {
			return ws, p, nil
		}
	}

	// 8. Bare numeric pane ID fallback (e.g. "3" when no workspace has ID 3).
	if id, err := strconv.Atoi(t); err == nil {
		if ws, p, err := m.findPaneByIDLocked(id); err == nil {
			return ws, p, nil
		}
	}

	// 9. Pane title match (active workspace first, then all workspaces).
	if ws := m.activeWorkspaceLocked(); ws != nil {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	for _, ws := range m.workspaces {
		if p := m.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}

	return nil, nil, notFoundControl("target " + t + " not found")
}

func (m *WorkspaceManager) findPaneByIDLocked(id int) (*Workspace, *Pane, error) {
	for _, ws := range m.workspaces {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found", id))
}

func (m *WorkspaceManager) resolvePredicateTargetLocked(t string) (*Workspace, *Pane, bool, error) {
	colon := strings.IndexByte(t, ':')
	if colon <= 0 {
		return nil, nil, false, nil
	}
	prefix := strings.ToLower(strings.TrimSpace(t[:colon]))
	val := strings.TrimSpace(t[colon+1:])
	switch prefix {
	case "kind", "title", "cwd", "agent", "state":
	default:
		return nil, nil, false, nil
	}
	if val == "" {
		return nil, nil, true, invalidControl("empty predicate value in " + t)
	}
	valLow := strings.ToLower(val)

	// Search active workspace first, then remaining workspaces.
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				info, _ := m.paneInfoLocked(ws, p)
				switch prefix {
				case "kind":
					if k, ok := NormalizePaneKind(valLow); ok && p.Kind == k {
						return ws, p, true, nil
					}
				case "title":
					if strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "cwd":
					if strings.Contains(strings.ToLower(info.CWD), valLow) {
						return ws, p, true, nil
					}
				case "agent":
					if strings.EqualFold(info.AgentID, val) || strings.Contains(strings.ToLower(info.Title), valLow) {
						return ws, p, true, nil
					}
				case "state":
					switch valLow {
					case "busy", "running":
						if (!info.Exited && info.Idle != nil && !*info.Idle) || info.AgentTurnActive {
							return ws, p, true, nil
						}
					case "idle":
						if info.Idle != nil && *info.Idle && !info.Exited {
							return ws, p, true, nil
						}
					case "perm", "permission":
						if info.PendingPermissions > 0 {
							return ws, p, true, nil
						}
					case "hidden":
						if info.Collapsed {
							return ws, p, true, nil
						}
					case "exited":
						if info.Exited {
							return ws, p, true, nil
						}
					}
				}
			}
		}
	}
	return nil, nil, true, notFoundControl("no pane matching " + t)
}

func (m *WorkspaceManager) resolvePaneInWorkspaceLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace has no active pane")
		}
		return ws, p, nil
	}

	// Support tab.pane syntax (e.g. "1.term", "@2.agent", "tests.%5").
	var targetTab *WorkspaceTab
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		if tb := m.findTabInWorkspaceLocked(ws, tabPart); tb != nil {
			targetTab = tb
			panePart = rest
			if panePart == "" || strings.EqualFold(panePart, "active") {
				if p := ws.Panes[tb.ActivePaneID]; p != nil {
					return ws, p, nil
				}
				if ids := tb.allPaneIDs(); len(ids) > 0 {
					return ws, ws.Panes[ids[0]], nil
				}
				return nil, nil, notFoundControl("tab has no panes")
			}
		}
	}

	// %N or bare N inside workspace.
	numStr := strings.TrimPrefix(panePart, "%")
	if id, err := strconv.Atoi(numStr); err == nil {
		if p := ws.Panes[id]; p != nil && (targetTab == nil || p.tab == targetTab) {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found in workspace %s", id, ws.DisplayTitle()))
	}

	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if targetTab != nil {
			for _, id := range targetTab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Kind == kind {
					return ws, p, nil
				}
			}
			return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in tab")
		}
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in workspace " + ws.DisplayTitle())
	}

	// Title match.
	if targetTab != nil {
		low := strings.ToLower(panePart)
		for _, id := range targetTab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil {
				info, _ := m.paneInfoLocked(ws, p)
				if strings.EqualFold(info.Title, panePart) || strings.Contains(strings.ToLower(info.Title), low) {
					return ws, p, nil
				}
			}
		}
		return nil, nil, notFoundControl("pane " + panePart + " not found in tab")
	}
	if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
		return ws, p, nil
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in workspace " + ws.DisplayTitle())
}

func (m *WorkspaceManager) findPaneByTitleInWorkspaceLocked(ws *Workspace, title string) *Pane {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return nil
	}
	var partial *Pane
	for _, tab := range ws.tabs {
		for _, id := range tab.allPaneIDs() {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			info, _ := m.paneInfoLocked(ws, p)
			tLow := strings.ToLower(info.Title)
			if tLow == low {
				return p
			}
			if partial == nil && strings.Contains(tLow, low) {
				partial = p
			}
		}
	}
	return partial
}

func (m *WorkspaceManager) findTabInWorkspaceLocked(ws *Workspace, spec string) *WorkspaceTab {
	if ws == nil {
		return nil
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		return ws.WorkspaceTab
	}
	// @ID matches exact tab.ID.
	if strings.HasPrefix(s, "@") {
		if id, err := strconv.Atoi(strings.TrimPrefix(s, "@")); err == nil {
			for _, tab := range ws.tabs {
				if tab.ID == id {
					return tab
				}
			}
		}
		return nil
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" {
		if len(ws.tabs) == 0 {
			return nil
		}
		cur := 0
		for i, tab := range ws.tabs {
			if tab == ws.WorkspaceTab {
				cur = i
				break
			}
		}
		delta := 1
		if low == "prev" {
			delta = -1
		}
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)]
	}
	// Numeric: prefer exact tab.ID, then 1-based index.
	if n, err := strconv.Atoi(s); err == nil {
		for _, tab := range ws.tabs {
			if tab.ID == n {
				return tab
			}
		}
		if n >= 1 && n <= len(ws.tabs) {
			return ws.tabs[n-1]
		}
	}
	// Title match.
	for _, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			return tab
		}
	}
	return nil
}

func (m *WorkspaceManager) findWorkspaceByTargetLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		return m.activeWorkspaceLocked()
	}
	if id, err := strconv.Atoi(t); err == nil {
		for _, ws := range m.workspaces {
			if ws.ID == id {
				return ws
			}
		}
	}
	low := strings.ToLower(t)
	for _, ws := range m.workspaces {
		if strings.ToLower(ws.DisplayTitle()) == low || strings.ToLower(ws.Branch) == low {
			return ws
		}
	}
	return nil
}

// --- Busy Protection Helper ---

func paneBusyForMuxLocked(p *Pane) (bool, string) {
	if p == nil {
		return false, ""
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if snap.TurnActive {
			return true, fmt.Sprintf("agent pane %%%d has an active turn (use -f/--force to close)", p.ID)
		}
		if len(snap.Permissions) > 0 {
			return true, fmt.Sprintf("agent pane %%%d has %d pending permission(s) (use -f/--force to close)", p.ID, len(snap.Permissions))
		}
	}
	if p.Kind == PaneTerminal {
		for _, t := range p.Terms {
			if t.Session != nil && !t.IsExited() && !t.Session.IsShellIdle() {
				return true, fmt.Sprintf("terminal pane %%%d has a running foreground command (use -f/--force to close)", p.ID)
			}
		}
	}
	return false, ""
}

// --- Capture ---

// preResolveAgentPredicate resolves `agent:<id>` selectors against live
// terminal-hosted AI agents (e.g. Claude Code / Codex running inside a PTY)
// without holding m.mu during OS process-table inspection.
func (m *WorkspaceManager) preResolveAgentPredicate(target string) string {
	trimmed := strings.TrimSpace(target)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 || !strings.EqualFold(strings.TrimSpace(trimmed[:colon]), "agent") {
		return target
	}
	val := strings.TrimSpace(trimmed[colon+1:])
	if val == "" {
		return target
	}
	// Fast path: already matches a PaneAgent or pane title under lock.
	m.mu.RLock()
	if _, _, err := m.resolveTargetLocked(trimmed); err == nil {
		m.mu.RUnlock()
		return target
	}
	type termCand struct {
		paneID int
		snap   terminal.MetadataSnapshot
	}
	var cands []termCand
	order := make([]*Workspace, 0, len(m.workspaces))
	if aws := m.activeWorkspaceLocked(); aws != nil {
		order = append(order, aws)
	}
	for _, ws := range m.workspaces {
		if len(order) > 0 && ws == order[0] {
			continue
		}
		order = append(order, ws)
	}
	for _, ws := range order {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				t := p.ActiveTerminal()
				if t == nil || t.Session == nil || t.IsExited() {
					continue
				}
				t.VTMu.Lock()
				snap := t.Session.SnapshotMetadata(m.cfg.Shell)
				t.VTMu.Unlock()
				cands = append(cands, termCand{paneID: p.ID, snap: snap})
			}
		}
	}
	m.mu.RUnlock()

	valLow := strings.ToLower(val)
	for _, c := range cands {
		insp := terminal.InspectSnapshot(c.snap)
		if insp.Agent != "" && (strings.EqualFold(insp.Agent, val) || strings.Contains(strings.ToLower(insp.AgentName), valLow)) {
			return fmt.Sprintf("%%%d", c.paneID)
		}
	}
	return target
}
