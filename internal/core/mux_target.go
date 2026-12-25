package core

import (
	"fmt"
	"strings"
)

func (mx *muxService) resolveTargetLocked(target string) (*Workspace, *Pane, error) {
	m := mx.m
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
	if ws, p, matched, err := mx.resolveOpaqueUIDLocked(t); matched {
		return ws, p, err
	}

	// 1.2 Canonical scoped stable handles: w<N>:t<N>:p<N>, w<N>:t<N>, w<N>.
	if ref, ok := ParseScopedRef(t); ok {
		return mx.resolveScopedRefLocked(ref)
	}

	// 2. Relative / directional targets (tmux & WezTerm style).
	switch low {
	case "last", "{last}":
		if m.lastPaneID > 0 {
			if ws, p, err := mx.findPaneByIDLocked(m.lastPaneID); err == nil {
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

	// 3. Predicate selectors (Kitty-inspired): uid:<id>, ref:<ref>, agent:<id>, title:<substr>, cwd:<substr>, state:<busy|idle|perm|hidden|exited>, kind:<k>.
	if ws, p, matched, err := mx.resolvePredicateTargetLocked(t); matched {
		return ws, p, err
	}

	// 4. Scoped target: ws:pane or ws:tab:pane (e.g. "w1:term", "fix-auth:term", "fix-auth:t2:p3").
	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		ws := mx.findWorkspaceByTargetLocked(wsPart)
		if ws == nil {
			return nil, nil, notFoundControl("workspace " + wsPart + " not found")
		}
		return mx.resolvePaneInWorkspaceLocked(ws, panePart)
	}

	// 5. Pane kind alias (searches active tab visible -> active tab hidden -> other tabs -> other workspaces).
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

	// 6. Workspace target (canonical wN, ws_<hex>, title, or branch).
	if ws := mx.findWorkspaceByTargetLocked(t); ws != nil {
		if p := ws.ActivePane(); p != nil {
			return ws, p, nil
		}
	}

	// 7. Pane title match (active workspace first, then all workspaces).
	// Reject bare numeric strings and unscoped p<N>/t<N> refs loudly rather than
	// letting them accidentally substring-match titles like "Term w1:t1:p2".
	if isAllDigits(t) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric target %q is not supported; use w<N>, w<N>:t<M>:p<K>, or pn_<hex>", t))
	}
	if _, ok := parsePrefixedPositiveInt(t, 'p'); ok {
		return nil, nil, invalidControl(fmt.Sprintf("unscoped pane ref %q requires a workspace scope (e.g. w1:%s or w1:t1:%s)", t, t, t))
	}
	if _, ok := parsePrefixedPositiveInt(t, 't'); ok {
		return nil, nil, invalidControl(fmt.Sprintf("unscoped tab ref %q requires a workspace scope (e.g. w1:%s)", t, t))
	}
	if ws := m.activeWorkspaceLocked(); ws != nil {
		if p := mx.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	for _, ws := range m.workspaces {
		if p := mx.findPaneByTitleInWorkspaceLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}

	return nil, nil, notFoundControl("target " + t + " not found")
}

func (mx *muxService) resolveOpaqueUIDLocked(raw string) (*Workspace, *Pane, bool, error) {
	m := mx.m
	s := strings.TrimSpace(raw)
	if ValidEntityUID(s, UIDPrefixPane) {
		for _, ws := range m.workspaces {
			for _, p := range ws.Panes {
				if p != nil && strings.EqualFold(p.UID, s) {
					return ws, p, true, nil
				}
			}
		}
		return nil, nil, true, notFoundControl("pane uid " + s + " not found")
	}
	tabUID := s
	panePart := ""
	if idx := strings.IndexAny(s, ":."); idx > 0 {
		tabUID = strings.TrimSpace(s[:idx])
		panePart = strings.TrimSpace(s[idx+1:])
	}
	if ValidEntityUID(tabUID, UIDPrefixTab) {
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				if tab != nil && strings.EqualFold(tab.UID, tabUID) {
					if panePart == "" {
						p, err := tabActivePaneLocked(ws, tab)
						return ws, p, true, err
					}
					rws, p, err := mx.resolvePaneInTabLocked(ws, tab, panePart)
					return rws, p, true, err
				}
			}
		}
		return nil, nil, true, notFoundControl("tab uid " + tabUID + " not found")
	}
	if ValidEntityUID(s, UIDPrefixWorkspace) {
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
	}
	return nil, nil, false, nil
}

func (mx *muxService) resolveScopedRefLocked(ref ScopedRef) (*Workspace, *Pane, error) {
	m := mx.m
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

func (mx *muxService) findPaneByIDLocked(id int) (*Workspace, *Pane, error) {
	m := mx.m
	for _, ws := range m.workspaces {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, notFoundControl(fmt.Sprintf("pane p%d not found", id))
}

func (mx *muxService) resolvePredicateTargetLocked(t string) (*Workspace, *Pane, bool, error) {
	m := mx.m
	colon := strings.IndexByte(t, ':')
	if colon <= 0 {
		return nil, nil, false, nil
	}
	prefix := strings.ToLower(strings.TrimSpace(t[:colon]))
	val := strings.TrimSpace(t[colon+1:])
	switch prefix {
	case "uid", "ref", "kind", "title", "cwd", "agent", "state":
	default:
		return nil, nil, false, nil
	}
	if val == "" {
		return nil, nil, true, invalidControl("empty predicate value in " + t)
	}
	if prefix == "uid" {
		if strings.ContainsAny(val, ":.") {
			return nil, nil, true, invalidControl("invalid uid " + val)
		}
		ws, p, matched, err := mx.resolveOpaqueUIDLocked(val)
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
		ws, p, err := mx.resolveScopedRefLocked(ref)
		return ws, p, true, err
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
				info, _ := mx.paneInfoLocked(ws, p)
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
						if !info.Exited && (info.State == "busy" || info.State == "running" || info.AgentTurnActive) {
							return ws, p, true, nil
						}
					case "idle":
						if !info.Exited && (info.State == "idle" || info.State == "completed" || (info.ExternalAgent == "" && info.Idle != nil && *info.Idle)) {
							return ws, p, true, nil
						}
					case "completed":
						if !info.Exited && info.State == "completed" {
							return ws, p, true, nil
						}
					case "error":
						if !info.Exited && info.State == "error" {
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

func (mx *muxService) resolvePaneInTabLocked(ws *Workspace, tab *WorkspaceTab, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p, err := tabActivePaneLocked(ws, tab)
		return ws, p, err
	}
	// Canonical opaque pane UID inside this tab.
	if ValidEntityUID(panePart, UIDPrefixPane) {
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
	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in tab")
	}
	if isAllDigits(panePart) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric pane target %q is not supported; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID)))
	}
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		head := strings.TrimSpace(panePart[:colon])
		if isAllDigits(head) || isExplicitTabLocator(head) {
			return nil, nil, invalidControl(fmt.Sprintf("invalid pane target %q inside tab %s; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID), tab.ScopeRef(ws.ID)))
		}
	}
	// Title match within tab.
	low := strings.ToLower(panePart)
	for _, id := range tab.allPaneIDs() {
		if p := ws.Panes[id]; p != nil {
			info, _ := mx.paneInfoLocked(ws, p)
			if strings.EqualFold(info.Title, panePart) || (len(low) >= 2 && strings.Contains(strings.ToLower(info.Title), low)) {
				return ws, p, nil
			}
		}
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in tab")
}

func (mx *muxService) resolvePaneInWorkspaceLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := ws.ActivePane()
		if p == nil {
			return nil, nil, notFoundControl("workspace has no active pane")
		}
		return ws, p, nil
	}

	// Canonical opaque UID inside workspace.
	if ValidEntityUID(panePart, UIDPrefixPane) {
		for _, p := range ws.Panes {
			if p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, notFoundControl(fmt.Sprintf("pane %s not found in workspace %s", panePart, ws.ScopeRef()))
	}
	if ValidEntityUID(panePart, UIDPrefixTab) {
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
		if isAllDigits(tabPart) {
			return nil, nil, invalidControl(fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := mx.findTabInWorkspaceStrictLocked(ws, tabPart)
		if err == nil && tb != nil {
			return mx.resolvePaneInTabLocked(ws, tb, rest)
		}
		if isExplicitTabLocator(tabPart) || (err != nil && strings.Contains(err.Error(), "ambiguous")) {
			return nil, nil, err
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

	// Support tab.pane syntax (e.g. "t1.term", "tests.agent"),
	// while still falling back to dotted pane titles (e.g. "README.md", "v1.2")
	// when the prefix before '.' is not an explicit tab locator and no tab matches.
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		if isAllDigits(tabPart) {
			if p := mx.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
				return ws, p, nil
			}
			return nil, nil, invalidControl(fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := mx.findTabInWorkspaceStrictLocked(ws, tabPart)
		if err != nil {
			if !isExplicitTabLocator(tabPart) && !strings.Contains(err.Error(), "ambiguous") {
				if p := mx.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
					return ws, p, nil
				}
			}
			return nil, nil, err
		}
		return mx.resolvePaneInTabLocked(ws, tb, rest)
	}

	// Kind alias.
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, notFoundControl("no pane of kind " + string(kind) + " in workspace " + ws.DisplayTitle())
	}

	if isAllDigits(panePart) {
		return nil, nil, invalidControl(fmt.Sprintf("bare numeric target %q is not supported; use %s:t<N>:p<M> or pn_<hex>", panePart, ws.ScopeRef()))
	}

	// Pane title match.
	if p := mx.findPaneByTitleInWorkspaceLocked(ws, panePart); p != nil {
		return ws, p, nil
	}

	// Fallback: unique tab title match inside workspace (e.g. "w1:logs").
	if tb, err := mx.findTabInWorkspaceStrictLocked(ws, panePart); err == nil && tb != nil {
		p, pErr := tabActivePaneLocked(ws, tb)
		return ws, p, pErr
	}
	return nil, nil, notFoundControl("pane " + panePart + " not found in workspace " + ws.DisplayTitle())
}
