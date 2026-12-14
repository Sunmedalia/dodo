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

	// 1.1 Canonical opaque entity UIDs: pn_<hex>, tb_<hex>, ws_<hex>.
	if ws, p, matched, err := m.resolveOpaqueUIDLocked(t); matched {
		return ws, p, err
	}

	// 1.2 Canonical scoped stable handles: w<N>:t<N>:p<N>, w<N>:t<N>, w<N>.
	if ref, ok := ParseScopedRef(t); ok {
		return m.resolveScopedRefLocked(ref)
	}

	strict := IsStrictTargetMode()

	// 2. [DEPRECATED LEGACY] Global %N pane ID.
	if strings.HasPrefix(t, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(t, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + t)
		}
		ws, p, ferr := m.findPaneByIDLocked(id)
		if strict {
			canonical := ""
			if ferr == nil && ws != nil && p != nil {
				canonical = p.ScopeRef(ws.ID)
			}
			return nil, nil, legacyTargetError(t, canonical)
		}
		return ws, p, ferr
	}

	// 2.2 [DEPRECATED LEGACY] Global @N tab ID (or @N.<pane> scoped to tab @N).
	if strings.HasPrefix(t, "@") {
		tabSpec := t
		panePart := ""
		if dot := strings.IndexByte(t, '.'); dot > 0 {
			tabSpec = strings.TrimSpace(t[:dot])
			panePart = strings.TrimSpace(t[dot+1:])
		}
		ws, tab, err := m.findTabAcrossWorkspacesLocked(tabSpec)
		if err != nil {
			if strict {
				return nil, nil, legacyTargetError(t, "")
			}
			return nil, nil, err
		}
		var p *Pane
		var pErr error
		if panePart == "" {
			p, pErr = tabActivePaneLocked(ws, tab)
		} else {
			ws, p, pErr = m.resolvePaneInTabLocked(ws, tab, panePart)
		}
		if strict {
			canonical := tab.ScopeRef(ws.ID)
			if pErr == nil && p != nil && panePart != "" {
				canonical = p.ScopeRef(ws.ID)
			}
			return nil, nil, legacyTargetError(t, canonical)
		}
		return ws, p, pErr
	}

	// 2.5 [DEPRECATED LEGACY] Alphanumeric positional pane tag in active workspace: "1a", "2b", or "a"/"b".
	if tabIdx, paneIdx, ok := parseTabPaneTag(t); ok {
		if ws := m.activeWorkspaceLocked(); ws != nil {
			if p := m.findPaneByTagInWorkspaceLocked(ws, tabIdx, paneIdx); p != nil {
				if strict {
					return nil, nil, legacyTargetError(t, p.ScopeRef(ws.ID))
				}
				return ws, p, nil
			}
		}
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

	// 5. Scoped target: ws:pane or ws:tab.pane (e.g. "w1:term", "fix-auth:term", "w1:t2:p3").
	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		if strict {
			if id, err := strconv.Atoi(wsPart); err == nil {
				ws := m.findWorkspaceByIDLocked(id)
				canonical := ""
				if ws != nil {
					if _, p, perr := m.resolvePaneInWorkspaceLocked(ws, panePart); perr == nil && p != nil {
						canonical = p.ScopeRef(ws.ID)
					} else {
						canonical = ws.ScopeRef()
					}
				}
				return nil, nil, legacyTargetError(t, canonical)
			}
		}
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

	// 7. Workspace target (canonical wN/ws_uid, title, branch, or [DEPRECATED] bare numeric ID).
	if id, numErr := strconv.Atoi(t); numErr == nil {
		if ws := m.findWorkspaceByIDLocked(id); ws != nil {
			if strict {
				return nil, nil, legacyTargetError(t, ws.ScopeRef())
			}
			if p := ws.ActivePane(); p != nil {
				return ws, p, nil
			}
		}
		if ws, p, err := m.findPaneByIDLocked(id); err == nil {
			if strict {
				return nil, nil, legacyTargetError(t, p.ScopeRef(ws.ID))
			}
			return ws, p, nil
		}
		if strict {
			return nil, nil, legacyTargetError(t, "")
		}
	} else if ws := m.findWorkspaceByTargetLocked(t); ws != nil {
		if p := ws.ActivePane(); p != nil {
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

func (m *WorkspaceManager) resolveOpaqueUIDLocked(raw string) (*Workspace, *Pane, bool, error) {
	s := strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(s, UIDPrefixPane):
		for _, ws := range m.workspaces {
			for _, p := range ws.Panes {
				if p != nil && strings.EqualFold(p.UID, s) {
					return ws, p, true, nil
				}
			}
		}
		return nil, nil, true, notFoundControl("pane uid " + s + " not found")
	case strings.HasPrefix(s, UIDPrefixTab):
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				if tab != nil && strings.EqualFold(tab.UID, s) {
					p, err := tabActivePaneLocked(ws, tab)
					return ws, p, true, err
				}
			}
		}
		return nil, nil, true, notFoundControl("tab uid " + s + " not found")
	case strings.HasPrefix(s, UIDPrefixWorkspace):
		for _, ws := range m.workspaces {
			if strings.EqualFold(ws.UID, s) {
				p := ws.ActivePane()
				if p == nil {
					return nil, nil, true, notFoundControl("workspace " + ws.ScopeRef() + " has no active pane")
				}
				return ws, p, true, nil
			}
		}
		return nil, nil, true, notFoundControl("workspace uid " + s + " not found")
	default:
		return nil, nil, false, nil
	}
}

func (m *WorkspaceManager) resolveScopedRefLocked(ref ScopedRef) (*Workspace, *Pane, error) {
	var ws *Workspace
	for _, cand := range m.workspaces {
		if cand.ID == ref.WorkspaceID {
			ws = cand
			break
		}
	}
	if ws == nil {
		return nil, nil, notFoundControl("workspace " + WorkspaceRef(ref.WorkspaceID) + " not found")
	}
	switch ref.Kind {
	case ScopedRefWorkspace:
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace " + ws.ScopeRef() + " has no active pane")
		}
		return ws, p, nil
	case ScopedRefTab:
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				p, err := tabActivePaneLocked(ws, tab)
				return ws, p, err
			}
		}
		return nil, nil, notFoundControl("tab " + TabRef(ref.WorkspaceID, ref.TabID) + " not found")
	case ScopedRefPane:
		p := ws.Panes[ref.PaneID]
		if p == nil || p.tab == nil || p.tab.ID != ref.TabID {
			return nil, nil, notFoundControl("pane " + PaneRef(ref.WorkspaceID, ref.TabID, ref.PaneID) + " not found")
		}
		return ws, p, nil
	default:
		return nil, nil, invalidControl("invalid scoped ref")
	}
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
	case "uid", "ref", "kind", "title", "cwd", "agent", "state", "tag":
	default:
		return nil, nil, false, nil
	}
	if val == "" {
		return nil, nil, true, invalidControl("empty predicate value in " + t)
	}
	if prefix == "uid" {
		ws, p, matched, err := m.resolveOpaqueUIDLocked(val)
		if matched {
			return ws, p, true, err
		}
		return nil, nil, true, notFoundControl("uid " + val + " not found")
	}
	if prefix == "ref" {
		ref, ok := ParseScopedRef(val)
		if !ok {
			return nil, nil, true, invalidControl("invalid scoped ref " + val)
		}
		ws, p, err := m.resolveScopedRefLocked(ref)
		return ws, p, true, err
	}
	if prefix == "tag" && IsStrictTargetMode() {
		return nil, nil, true, legacyTargetError(t, "")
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
				case "tag":
					if strings.EqualFold(info.Tag, val) || strings.EqualFold(info.FullTag, val) {
						return ws, p, true, nil
					}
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
					case "perm", "permission", "blocked":
						if info.Blocked || info.PendingPermissions > 0 {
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

func tabActivePaneLocked(ws *Workspace, tab *WorkspaceTab) (*Pane, error) {
	if ws == nil || tab == nil {
		return nil, notFoundControl("tab not found")
	}
	if p := ws.Panes[tab.ActivePaneID]; p != nil {
		return p, nil
	}
	if ids := tab.allPaneIDs(); len(ids) > 0 {
		if p := ws.Panes[ids[0]]; p != nil {
			return p, nil
		}
	}
	return nil, notFoundControl("tab has no panes")
}

func (m *WorkspaceManager) findTabAcrossWorkspacesLocked(tabSpec string) (*Workspace, *WorkspaceTab, error) {
	if aws := m.activeWorkspaceLocked(); aws != nil {
		if tb, err := m.findTabInWorkspaceStrictLocked(aws, tabSpec); err == nil && tb != nil {
			return aws, tb, nil
		}
	}
	for _, ws := range m.workspaces {
		if tb, err := m.findTabInWorkspaceStrictLocked(ws, tabSpec); err == nil && tb != nil {
			return ws, tb, nil
		}
	}
	return nil, nil, notFoundControl("tab " + tabSpec + " not found")
}

func (m *WorkspaceManager) resolvePaneInTabLocked(ws *Workspace, tab *WorkspaceTab, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p, err := tabActivePaneLocked(ws, tab)
		return ws, p, err
	}
	// Canonical opaque pane UID inside this tab.
	if strings.HasPrefix(panePart, UIDPrefixPane) {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in tab %s", panePart, tab.ScopeRef(ws.ID)))
	}
	// Canonical local p<N> pane ref inside this tab.
	if id, ok := parsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil && p.tab == tab {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in tab %s", PaneRef(ws.ID, tab.ID, id), tab.ScopeRef(ws.ID)))
	}
	// [DEPRECATED LEGACY] Single-letter or alphanumeric pane tag inside tab (e.g. "1:2.b", "@2.a").
	if tabIdx, paneIdx, ok := parseTabPaneTag(panePart); ok && tabIdx == 0 {
		if p := findPaneAtIndexInTabLocked(ws, tab, paneIdx); p != nil {
			if IsStrictTargetMode() {
				return nil, nil, legacyTargetError(panePart, p.ScopeRef(ws.ID))
			}
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in tab %s", panePart, tab.ScopeRef(ws.ID)))
	}
	// [DEPRECATED LEGACY] Explicit %N global pane ID inside this tab.
	if strings.HasPrefix(panePart, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(panePart, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + panePart)
		}
		if p := ws.Panes[id]; p != nil && p.tab == tab {
			if IsStrictTargetMode() {
				return nil, nil, legacyTargetError(panePart, p.ScopeRef(ws.ID))
			}
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found in tab %s", id, tab.ScopeRef(ws.ID)))
	}
	// [DEPRECATED LEGACY] Bare 1-based pane index within the tab (e.g. "1:2.2").
	if idx, err := strconv.Atoi(panePart); err == nil {
		if idx >= 1 {
			if p := findPaneAtIndexInTabLocked(ws, tab, idx-1); p != nil {
				if IsStrictTargetMode() {
					return nil, nil, legacyTargetError(panePart, p.ScopeRef(ws.ID))
				}
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane index %d not found in tab %s (use %s:p<N> for stable pane ref)", idx, tab.ScopeRef(ws.ID), tab.ScopeRef(ws.ID)))
	}
	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in tab")
	}
	// Title match within tab.
	low := strings.ToLower(panePart)
	for _, id := range tab.allPaneIDs() {
		if p := ws.Panes[id]; p != nil {
			info, _ := m.paneInfoLocked(ws, p)
			if strings.EqualFold(info.Title, panePart) || strings.Contains(strings.ToLower(info.Title), low) {
				return ws, p, nil
			}
		}
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in tab")
}

func (m *WorkspaceManager) resolvePaneInWorkspaceLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace has no active pane")
		}
		return ws, p, nil
	}

	// Canonical opaque UID inside workspace.
	if strings.HasPrefix(panePart, UIDPrefixPane) {
		for _, p := range ws.Panes {
			if p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in workspace %s", panePart, ws.ScopeRef()))
	}
	if strings.HasPrefix(panePart, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, panePart) {
				p, pErr := tabActivePaneLocked(ws, tab)
				return ws, p, pErr
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("tab %s not found in workspace %s", panePart, ws.ScopeRef()))
	}

	// Canonical scoped tab:pane inside workspace (e.g. "fix-auth:t2:p5" or "fix-auth:t2:term").
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		tabPart := strings.TrimSpace(panePart[:colon])
		rest := strings.TrimSpace(panePart[colon+1:])
		if tb, err := m.findTabInWorkspaceStrictLocked(ws, tabPart); err == nil && tb != nil {
			return m.resolvePaneInTabLocked(ws, tb, rest)
		}
	}

	// Canonical local p<N> or t<N> inside workspace (e.g. "w1:p3", "fix-auth:t2").
	if id, ok := parsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane p%d not found in workspace %s", id, ws.ScopeRef()))
	}
	if id, ok := parsePrefixedPositiveInt(panePart, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				p, pErr := tabActivePaneLocked(ws, tab)
				return ws, p, pErr
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("tab %s not found in workspace %s", TabRef(ws.ID, id), ws.ScopeRef()))
	}

	// Support tab.pane syntax (e.g. "t1.term", "1.term", "tests.agent"),
	// while still falling back to dotted pane titles (e.g. "README.md", "v1.2")
	// when the prefix before '.' is not an explicit tab locator and no tab matches.
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		tb, err := m.findTabInWorkspaceStrictLocked(ws, tabPart)
		if err != nil {
			if !isExplicitTabLocator(tabPart) && !strings.Contains(err.Error(), "ambiguous") {
				if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
					return ws, p, nil
				}
			}
			return nil, nil, err
		}
		return m.resolvePaneInTabLocked(ws, tb, rest)
	}

	// [DEPRECATED LEGACY] Explicit @ID tab selector inside workspace (e.g. "1:@2", "main:@2").
	if strings.HasPrefix(panePart, "@") {
		tb, err := m.findTabInWorkspaceStrictLocked(ws, panePart)
		if err != nil {
			return nil, nil, err
		}
		if IsStrictTargetMode() {
			return nil, nil, legacyTargetError(panePart, tb.ScopeRef(ws.ID))
		}
		p, pErr := tabActivePaneLocked(ws, tb)
		return ws, p, pErr
	}

	// [DEPRECATED LEGACY] Alphanumeric pane tag inside workspace (e.g. "2:1a", "main:2b", "2:b").
	if tabIdx, paneIdx, ok := parseTabPaneTag(panePart); ok {
		if p := m.findPaneByTagInWorkspaceLocked(ws, tabIdx, paneIdx); p != nil {
			if IsStrictTargetMode() {
				return nil, nil, legacyTargetError(panePart, p.ScopeRef(ws.ID))
			}
			return ws, p, nil
		}
	}

	// [DEPRECATED LEGACY] Explicit %N pane ID inside workspace (e.g. "1:%3", "main:%2").
	if strings.HasPrefix(panePart, "%") {
		id, err := strconv.Atoi(strings.TrimPrefix(panePart, "%"))
		if err != nil {
			return nil, nil, invalidControl("invalid pane id " + panePart)
		}
		if p := ws.Panes[id]; p != nil {
			if IsStrictTargetMode() {
				return nil, nil, legacyTargetError(panePart, p.ScopeRef(ws.ID))
			}
			return ws, p, nil
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %%%d not found in workspace %s", id, ws.DisplayTitle()))
	}

	// [DEPRECATED LEGACY] Bare numeric tab index inside workspace (e.g. "1:2" -> tab 2's active pane).
	// Never silently reinterpret an out-of-range bare number as a pane ID.
	if n, err := strconv.Atoi(panePart); err == nil {
		if n >= 1 && n <= len(ws.tabs) {
			if IsStrictTargetMode() {
				return nil, nil, legacyTargetError(panePart, ws.tabs[n-1].ScopeRef(ws.ID))
			}
			p, pErr := tabActivePaneLocked(ws, ws.tabs[n-1])
			return ws, p, pErr
		}
		return nil, nil, notFoundControl(fmt.Sprintf("tab %d not found in workspace %s (use %s:t<N>:p<M> for stable ref)", n, ws.DisplayTitle(), ws.ScopeRef()))
	}

	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in workspace " + ws.DisplayTitle())
	}

	// Pane title match.
	if p := m.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
		return ws, p, nil
	}

	// Fallback: unique tab title match inside workspace (e.g. "1:logs").
	if tb, err := m.findTabInWorkspaceStrictLocked(ws, panePart); err == nil && tb != nil {
		p, pErr := tabActivePaneLocked(ws, tb)
		return ws, p, pErr
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in workspace " + ws.DisplayTitle())
}

func findPaneAtIndexInTabLocked(ws *Workspace, tab *WorkspaceTab, paneIdx int) *Pane {
	if ws == nil || tab == nil || paneIdx < 0 {
		return nil
	}
	ordered := tab.Layout.LeafIDs()
	seen := make(map[int]bool, len(ordered))
	for i, pid := range ordered {
		seen[pid] = true
		if i == paneIdx {
			return ws.Panes[pid]
		}
	}
	idx := len(ordered)
	for _, hp := range tab.Hidden {
		if hp == nil || seen[hp.PaneID] {
			continue
		}
		if idx == paneIdx {
			return ws.Panes[hp.PaneID]
		}
		idx++
	}
	return nil
}

func (m *WorkspaceManager) findPaneByTagInWorkspaceLocked(ws *Workspace, tabIndex, paneIdx int) *Pane {
	if ws == nil || paneIdx < 0 {
		return nil
	}
	var tab *WorkspaceTab
	if tabIndex == 0 {
		tab = ws.WorkspaceTab
	} else if tabIndex >= 1 && tabIndex <= len(ws.tabs) {
		tab = ws.tabs[tabIndex-1]
	}
	return findPaneAtIndexInTabLocked(ws, tab, paneIdx)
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

func isExplicitTabLocator(spec string) bool {
	s := strings.TrimSpace(spec)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "@") || strings.HasPrefix(s, UIDPrefixTab) {
		return true
	}
	if _, ok := parsePrefixedPositiveInt(s, 't'); ok {
		return true
	}
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		return true
	}
	switch strings.ToLower(s) {
	case "active", "next", "prev", "previous":
		return true
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

func (m *WorkspaceManager) findTabInWorkspaceLocked(ws *Workspace, spec string) *WorkspaceTab {
	tab, _ := m.findTabInWorkspaceStrictLocked(ws, spec)
	return tab
}

func (m *WorkspaceManager) findTabInWorkspaceStrictLocked(ws *Workspace, spec string) (*WorkspaceTab, error) {
	if ws == nil {
		return nil, notFoundControl("workspace not found")
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		if ws.WorkspaceTab == nil {
			return nil, notFoundControl("no active tab")
		}
		return ws.WorkspaceTab, nil
	}
	// Canonical opaque tab UID (tb_<hex>).
	if strings.HasPrefix(s, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, s) {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical scoped tab ref (w<N>:t<M>).
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		if ref.WorkspaceID != ws.ID {
			return nil, notFoundControl("tab " + s + " not found in workspace " + ws.ScopeRef())
		}
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Canonical local tab ref (t<M>).
	if id, ok := parsePrefixedPositiveInt(s, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + TabRef(ws.ID, id) + " not found")
	}
	// [DEPRECATED LEGACY] @ID matches exact tab.ID.
	if strings.HasPrefix(s, "@") {
		if id, err := strconv.Atoi(strings.TrimPrefix(s, "@")); err == nil {
			for _, tab := range ws.tabs {
				if tab.ID == id {
					if IsStrictTargetMode() {
						return nil, legacyTargetError(s, tab.ScopeRef(ws.ID))
					}
					return tab, nil
				}
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" {
		if len(ws.tabs) == 0 {
			return nil, notFoundControl("workspace has no tabs")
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
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)], nil
	}
	// Numeric: a bare number is the 1-based index shown by `list-tabs`, which is
	// also what `ws:tab.pane` means. Exact IDs stay reachable via `@ID`.
	if n, err := strconv.Atoi(s); err == nil {
		if n >= 1 && n <= len(ws.tabs) {
			return ws.tabs[n-1], nil
		}
		for _, tab := range ws.tabs {
			if tab.ID == n {
				return tab, nil
			}
		}
		return nil, notFoundControl("tab " + s + " not found")
	}
	// Title match — reject ambiguous duplicate titles so destructive commands
	// like `kill-tab Term` never silently destroy the wrong tab.
	var matches []*WorkspaceTab
	var matchDescs []string
	for i, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			matches = append(matches, tab)
			matchDescs = append(matchDescs, fmt.Sprintf("%d/@%d", i+1, tab.ID))
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, invalidControl(fmt.Sprintf("ambiguous tab title %q matches %d tabs (%s); specify tab index or @id", s, len(matches), strings.Join(matchDescs, ", ")))
	}
	return nil, notFoundControl("tab " + s + " not found")
}

func (m *WorkspaceManager) findWorkspaceByIDLocked(id int) *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

func (m *WorkspaceManager) resolveWorkspaceTargetLocked(target string) (*Workspace, error) {
	t := strings.TrimSpace(target)
	if IsStrictTargetMode() && t != "" {
		if id, err := strconv.Atoi(t); err == nil {
			canonical := ""
			if ws := m.findWorkspaceByIDLocked(id); ws != nil {
				canonical = ws.ScopeRef()
			}
			return nil, legacyTargetError(t, canonical)
		}
	}
	ws := m.findWorkspaceByTargetLocked(t)
	if ws == nil {
		if t == "" {
			return nil, notFoundControl("no active workspace")
		}
		return nil, notFoundControl("workspace " + t + " not found")
	}
	return ws, nil
}

func (m *WorkspaceManager) findWorkspaceByTargetLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		return m.activeWorkspaceLocked()
	}
	// Canonical opaque workspace UID (ws_<hex>).
	if strings.HasPrefix(t, UIDPrefixWorkspace) {
		for _, ws := range m.workspaces {
			if strings.EqualFold(ws.UID, t) {
				return ws
			}
		}
		return nil
	}
	// Canonical workspace ref (w<N>).
	if id, ok := parsePrefixedPositiveInt(t, 'w'); ok {
		return m.findWorkspaceByIDLocked(id)
	}
	// [DEPRECATED LEGACY] Bare numeric workspace ID (disabled in DODO_STRICT_TARGETS=1).
	if id, err := strconv.Atoi(t); err == nil {
		if IsStrictTargetMode() {
			return nil
		}
		if ws := m.findWorkspaceByIDLocked(id); ws != nil {
			return ws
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
		paneRef string
		paneID  int
		snap    terminal.MetadataSnapshot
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
				cands = append(cands, termCand{paneRef: PaneRef(ws.ID, tab.ID, p.ID), paneID: p.ID, snap: snap})
			}
		}
	}
	m.mu.RUnlock()

	valLow := strings.ToLower(val)
	for _, c := range cands {
		insp := terminal.InspectSnapshot(c.snap)
		if insp.Agent != "" && (strings.EqualFold(insp.Agent, val) || strings.Contains(strings.ToLower(insp.AgentName), valLow)) {
			if c.paneRef != "" {
				return c.paneRef
			}
			return fmt.Sprintf("%%%d", c.paneID)
		}
	}
	return target
}
