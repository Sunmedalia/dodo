package core

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
)

// Pure read-only target lookup helpers called under WorkspaceManager.mu.RLock
// (or Lock). These helpers NEVER mutate manager, workspace, tab, or pane fields.

func (k *Kernel) findWorkspaceByTargetRLocked(target string) *Workspace {
	t := strings.TrimSpace(target)
	if t == "" || strings.EqualFold(t, "active") {
		return k.activeWorkspaceRLocked()
	}
	if ValidEntityUID(t, UIDPrefixWorkspace) {
		for _, ws := range k.m.workspaces {
			if strings.EqualFold(ws.UID, t) {
				return ws
			}
		}
		return nil
	}
	if id, ok := kernelParsePrefixedPositiveInt(t, 'w'); ok {
		return k.findWorkspaceByIDRLocked(id)
	}
	low := strings.ToLower(t)
	for _, ws := range k.m.workspaces {
		if strings.ToLower(ws.DisplayTitle()) == low || strings.ToLower(ws.Branch) == low {
			return ws
		}
	}
	return nil
}

func (k *Kernel) resolveWorkspaceTargetRLocked(target string) (*Workspace, error) {
	t := strings.TrimSpace(target)
	ws := k.findWorkspaceByTargetRLocked(t)
	if ws == nil {
		if t == "" {
			return nil, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
		return nil, appport.NewError(appport.CodeNotFound, "workspace "+t+" not found")
	}
	return ws, nil
}

func (k *Kernel) resolveTargetRLocked(target string) (*Workspace, *Pane, error) {
	t := strings.TrimSpace(target)
	low := strings.ToLower(t)

	if t == "" || low == "active" || t == "." {
		ws := k.activeWorkspaceRLocked()
		if ws == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
		p := activePaneRLocked(ws)
		if p == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "no active pane")
		}
		return ws, p, nil
	}

	if ws, p, matched, err := k.resolveOpaqueUIDRLocked(t); matched {
		return ws, p, err
	}
	if ref, ok := ParseScopedRef(t); ok {
		return k.resolveScopedRefRLocked(ref)
	}

	switch low {
	case "last", "{last}":
		if k.m.lastPaneID > 0 {
			if ws, p, err := k.findPaneByIDRLocked(k.m.lastPaneID); err == nil {
				return ws, p, nil
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, "no previous pane")
	case "next", "{next}", "prev", "{prev}":
		ws := k.activeWorkspaceRLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "no active workspace")
		}
		ids := ws.Layout.LeafIDs()
		if len(ids) == 0 {
			return nil, nil, appport.NewError(appport.CodeNotFound, "no visible panes")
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
		ws := k.activeWorkspaceRLocked()
		if ws == nil || ws.WorkspaceTab == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "no active workspace")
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
		return nil, nil, appport.NewError(appport.CodeNotFound, "no pane in direction "+low)
	}

	if ws, p, matched, err := k.resolvePredicateTargetRLocked(t); matched {
		return ws, p, err
	}

	if colon := strings.IndexByte(t, ':'); colon >= 0 {
		wsPart := strings.TrimSpace(t[:colon])
		panePart := strings.TrimSpace(t[colon+1:])
		ws := k.findWorkspaceByTargetRLocked(wsPart)
		if ws == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "workspace "+wsPart+" not found")
		}
		return k.resolvePaneInWorkspaceRLocked(ws, panePart)
	}

	if kind, ok := NormalizePaneKind(low); ok {
		if ws := k.activeWorkspaceRLocked(); ws != nil {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		for _, ws := range k.m.workspaces {
			if p := ws.FindPaneByKindAny(kind); p != nil {
				return ws, p, nil
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, "no pane of kind "+string(kind))
	}

	if ws := k.findWorkspaceByTargetRLocked(t); ws != nil {
		if p := activePaneRLocked(ws); p != nil {
			return ws, p, nil
		}
	}

	if kernelIsAllDigits(t) {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bare numeric target %q is not supported; use w<N>, w<N>:t<M>:p<K>, or pn_<hex>", t))
	}
	if _, ok := kernelParsePrefixedPositiveInt(t, 'p'); ok {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unscoped pane ref %q requires a workspace scope (e.g. w1:%s or w1:t1:%s)", t, t, t))
	}
	if _, ok := kernelParsePrefixedPositiveInt(t, 't'); ok {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unscoped tab ref %q requires a workspace scope (e.g. w1:%s)", t, t))
	}
	if ws := k.activeWorkspaceRLocked(); ws != nil {
		if p := k.findPaneByTitleInWorkspaceRLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	for _, ws := range k.m.workspaces {
		if p := k.findPaneByTitleInWorkspaceRLocked(ws, t); p != nil {
			return ws, p, nil
		}
	}
	return nil, nil, appport.NewError(appport.CodeNotFound, "target "+t+" not found")
}

func (k *Kernel) resolveOpaqueUIDRLocked(raw string) (*Workspace, *Pane, bool, error) {
	s := strings.TrimSpace(raw)
	if ValidEntityUID(s, UIDPrefixPane) {
		for _, ws := range k.m.workspaces {
			for _, p := range ws.Panes {
				if p != nil && strings.EqualFold(p.UID, s) {
					return ws, p, true, nil
				}
			}
			if ws.Floating != nil && ws.Floating.Pane != nil && strings.EqualFold(ws.Floating.Pane.UID, s) {
				return ws, ws.Floating.Pane, true, nil
			}
		}
		return nil, nil, true, appport.NewError(appport.CodeNotFound, "pane uid "+s+" not found")
	}
	tabUID := s
	panePart := ""
	if idx := strings.IndexAny(s, ":."); idx > 0 {
		tabUID = strings.TrimSpace(s[:idx])
		panePart = strings.TrimSpace(s[idx+1:])
	}
	if ValidEntityUID(tabUID, UIDPrefixTab) {
		for _, ws := range k.m.workspaces {
			for _, tab := range ws.tabs {
				if tab != nil && strings.EqualFold(tab.UID, tabUID) {
					if panePart == "" {
						p, err := tabActivePaneRLocked(ws, tab)
						return ws, p, true, err
					}
					rws, p, err := k.resolvePaneInTabRLocked(ws, tab, panePart)
					return rws, p, true, err
				}
			}
		}
		return nil, nil, true, appport.NewError(appport.CodeNotFound, "tab uid "+tabUID+" not found")
	}
	if ValidEntityUID(s, UIDPrefixWorkspace) {
		for _, ws := range k.m.workspaces {
			if strings.EqualFold(ws.UID, s) {
				p := activePaneRLocked(ws)
				if p == nil {
					return nil, nil, true, appport.NewError(appport.CodeNotFound, "workspace "+ws.ScopeRef()+" has no active pane")
				}
				return ws, p, true, nil
			}
		}
		return nil, nil, true, appport.NewError(appport.CodeNotFound, "workspace uid "+s+" not found")
	}
	return nil, nil, false, nil
}

func (k *Kernel) resolveScopedRefRLocked(ref ScopedRef) (*Workspace, *Pane, error) {
	ws := k.findWorkspaceByIDRLocked(ref.WorkspaceID)
	if ws == nil {
		return nil, nil, appport.NewError(appport.CodeNotFound, "workspace "+WorkspaceRef(ref.WorkspaceID)+" not found")
	}
	switch ref.Kind {
	case ScopedRefWorkspace:
		p := activePaneRLocked(ws)
		if p == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "workspace "+ws.ScopeRef()+" has no active pane")
		}
		return ws, p, nil
	case ScopedRefTab:
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				p, err := tabActivePaneRLocked(ws, tab)
				return ws, p, err
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, "tab "+TabRef(ref.WorkspaceID, ref.TabID)+" not found")
	case ScopedRefPane:
		p := ws.Panes[ref.PaneID]
		if p == nil || p.tab == nil || p.tab.ID != ref.TabID {
			return nil, nil, appport.NewError(appport.CodeNotFound, "pane "+PaneRef(ref.WorkspaceID, ref.TabID, ref.PaneID)+" not found")
		}
		return ws, p, nil
	default:
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, "invalid scoped ref")
	}
}

func (k *Kernel) resolvePredicateTargetRLocked(t string) (*Workspace, *Pane, bool, error) {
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
		return nil, nil, true, appport.NewError(appport.CodeInvalidArgument, "empty predicate value in "+t)
	}
	if prefix == "uid" {
		if strings.ContainsAny(val, ":.") {
			return nil, nil, true, appport.NewError(appport.CodeInvalidArgument, "invalid uid "+val)
		}
		ws, p, matched, err := k.resolveOpaqueUIDRLocked(val)
		if matched {
			return ws, p, true, err
		}
		return nil, nil, true, appport.NewError(appport.CodeNotFound, "uid "+val+" not found")
	}
	if prefix == "ref" {
		ref, ok := ParseScopedRef(val)
		if !ok {
			return nil, nil, true, appport.NewError(appport.CodeInvalidArgument, "invalid scoped ref "+val)
		}
		ws, p, err := k.resolveScopedRefRLocked(ref)
		return ws, p, true, err
	}
	valLow := strings.ToLower(val)
	for _, ws := range k.workspaceSearchOrderRLocked() {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				info := k.paneInfoRLocked(ws, p, false)
				switch prefix {
				case "kind":
					if want, ok := NormalizePaneKind(valLow); ok && p.Kind == want {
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
					if strings.EqualFold(info.ExternalAgent, val) ||
						strings.EqualFold(info.AgentID, val) ||
						(info.DetectedAgent != nil && (strings.EqualFold(info.DetectedAgent.Agent, val) || strings.EqualFold(info.DetectedAgent.AgentName, val))) ||
						strings.Contains(strings.ToLower(info.Title), valLow) {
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
	return nil, nil, true, appport.NewError(appport.CodeNotFound, "no pane matching "+t)
}

func (k *Kernel) findPaneByTitleInWorkspaceRLocked(ws *Workspace, title string) *Pane {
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
			info := k.paneInfoRLocked(ws, p, false)
			tLow := strings.ToLower(info.Title)
			if tLow == low {
				return p
			}
			if partial == nil && len(low) >= 2 && strings.Contains(tLow, low) {
				partial = p
			}
		}
	}
	return partial
}

func (k *Kernel) resolvePaneInTabRLocked(ws *Workspace, tab *WorkspaceTab, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p, err := tabActivePaneRLocked(ws, tab)
		return ws, p, err
	}
	if ValidEntityUID(panePart, UIDPrefixPane) {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("pane %s not found in tab %s", panePart, tab.ScopeRef(ws.ID)))
	}
	if id, ok := kernelParsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil && p.tab == tab {
			return ws, p, nil
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("pane %s not found in tab %s", PaneRef(ws.ID, tab.ID, id), tab.ScopeRef(ws.ID)))
	}
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return ws, p, nil
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, "no pane of kind "+string(kind)+" in tab")
	}
	if kernelIsAllDigits(panePart) {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bare numeric pane target %q is not supported; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID)))
	}
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		head := strings.TrimSpace(panePart[:colon])
		if kernelIsAllDigits(head) || kernelIsExplicitTabLocator(head) {
			return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid pane target %q inside tab %s; use %s:p<N> or pn_<hex>", panePart, tab.ScopeRef(ws.ID), tab.ScopeRef(ws.ID)))
		}
	}
	low := strings.ToLower(panePart)
	for _, id := range tab.allPaneIDs() {
		if p := ws.Panes[id]; p != nil {
			info := k.paneInfoRLocked(ws, p, false)
			if strings.EqualFold(info.Title, panePart) || (len(low) >= 2 && strings.Contains(strings.ToLower(info.Title), low)) {
				return ws, p, nil
			}
		}
	}
	return nil, nil, appport.NewError(appport.CodeNotFound, "pane "+panePart+" not found in tab")
}

func (k *Kernel) resolvePaneInWorkspaceRLocked(ws *Workspace, panePart string) (*Workspace, *Pane, error) {
	if panePart == "" || strings.EqualFold(panePart, "active") {
		p := activePaneRLocked(ws)
		if p == nil {
			return nil, nil, appport.NewError(appport.CodeNotFound, "workspace has no active pane")
		}
		return ws, p, nil
	}
	if ValidEntityUID(panePart, UIDPrefixPane) {
		for _, p := range ws.Panes {
			if p != nil && strings.EqualFold(p.UID, panePart) {
				return ws, p, nil
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("pane %s not found in workspace %s", panePart, ws.ScopeRef()))
	}
	if ValidEntityUID(panePart, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, panePart) {
				p, err := tabActivePaneRLocked(ws, tab)
				return ws, p, err
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("tab %s not found in workspace %s", panePart, ws.ScopeRef()))
	}
	if colon := strings.IndexByte(panePart, ':'); colon > 0 {
		tabPart := strings.TrimSpace(panePart[:colon])
		rest := strings.TrimSpace(panePart[colon+1:])
		if kernelIsAllDigits(tabPart) {
			return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := k.findTabInWorkspaceStrictRLocked(ws, tabPart)
		if err == nil && tb != nil {
			return k.resolvePaneInTabRLocked(ws, tb, rest)
		}
		if kernelIsExplicitTabLocator(tabPart) || (err != nil && strings.Contains(err.Error(), "ambiguous")) {
			return nil, nil, err
		}
	}
	if id, ok := kernelParsePrefixedPositiveInt(panePart, 'p'); ok {
		if p := ws.Panes[id]; p != nil {
			return ws, p, nil
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("pane p%d not found in workspace %s", id, ws.ScopeRef()))
	}
	if id, ok := kernelParsePrefixedPositiveInt(panePart, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				p, err := tabActivePaneRLocked(ws, tab)
				return ws, p, err
			}
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("tab %s not found in workspace %s", TabRef(ws.ID, id), ws.ScopeRef()))
	}
	if dot := strings.IndexByte(panePart, '.'); dot > 0 {
		tabPart := strings.TrimSpace(panePart[:dot])
		rest := strings.TrimSpace(panePart[dot+1:])
		if kernelIsAllDigits(tabPart) {
			if p := k.findPaneByTitleInWorkspaceRLocked(ws, panePart); p != nil {
				return ws, p, nil
			}
			return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bare numeric tab target %q is not supported; use %s:t<N>", tabPart, ws.ScopeRef()))
		}
		tb, err := k.findTabInWorkspaceStrictRLocked(ws, tabPart)
		if err != nil {
			if !kernelIsExplicitTabLocator(tabPart) && !strings.Contains(err.Error(), "ambiguous") {
				if p := k.findPaneByTitleInWorkspaceRLocked(ws, panePart); p != nil {
					return ws, p, nil
				}
			}
			return nil, nil, err
		}
		return k.resolvePaneInTabRLocked(ws, tb, rest)
	}
	if kind, ok := NormalizePaneKind(strings.ToLower(panePart)); ok {
		if p := ws.FindPaneByKindAny(kind); p != nil {
			return ws, p, nil
		}
		return nil, nil, appport.NewError(appport.CodeNotFound, "no pane of kind "+string(kind)+" in workspace "+ws.DisplayTitle())
	}
	if kernelIsAllDigits(panePart) {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bare numeric target %q is not supported; use %s:t<N>:p<M> or pn_<hex>", panePart, ws.ScopeRef()))
	}
	if p := k.findPaneByTitleInWorkspaceRLocked(ws, panePart); p != nil {
		return ws, p, nil
	}
	if tb, err := k.findTabInWorkspaceStrictRLocked(ws, panePart); err == nil && tb != nil {
		p, err := tabActivePaneRLocked(ws, tb)
		return ws, p, err
	}
	return nil, nil, appport.NewError(appport.CodeNotFound, "pane "+panePart+" not found in workspace "+ws.DisplayTitle())
}

func (k *Kernel) findTabInWorkspaceStrictRLocked(ws *Workspace, spec string) (*WorkspaceTab, error) {
	if ws == nil {
		return nil, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	s := strings.TrimSpace(spec)
	if s == "" || strings.EqualFold(s, "active") {
		if ws.WorkspaceTab == nil {
			return nil, appport.NewError(appport.CodeNotFound, "no active tab")
		}
		return ws.WorkspaceTab, nil
	}
	if ValidEntityUID(s, UIDPrefixTab) {
		for _, tab := range ws.tabs {
			if tab != nil && strings.EqualFold(tab.UID, s) {
				return tab, nil
			}
		}
		return nil, appport.NewError(appport.CodeNotFound, "tab "+s+" not found")
	}
	if ref, ok := ParseScopedRef(s); ok && ref.Kind == ScopedRefTab {
		if ref.WorkspaceID != ws.ID {
			return nil, appport.NewError(appport.CodeNotFound, "tab "+s+" not found in workspace "+ws.ScopeRef())
		}
		for _, tab := range ws.tabs {
			if tab.ID == ref.TabID {
				return tab, nil
			}
		}
		return nil, appport.NewError(appport.CodeNotFound, "tab "+s+" not found")
	}
	if id, ok := kernelParsePrefixedPositiveInt(s, 't'); ok {
		for _, tab := range ws.tabs {
			if tab.ID == id {
				return tab, nil
			}
		}
		return nil, appport.NewError(appport.CodeNotFound, "tab "+TabRef(ws.ID, id)+" not found")
	}
	low := strings.ToLower(s)
	if low == "next" || low == "prev" || low == "previous" {
		if len(ws.tabs) == 0 {
			return nil, appport.NewError(appport.CodeNotFound, "workspace has no tabs")
		}
		cur := 0
		for i, tab := range ws.tabs {
			if tab == ws.WorkspaceTab {
				cur = i
				break
			}
		}
		delta := 1
		if low == "prev" || low == "previous" {
			delta = -1
		}
		return ws.tabs[(cur+delta+len(ws.tabs))%len(ws.tabs)], nil
	}
	var matches []*WorkspaceTab
	var matchDescs []string
	for _, tab := range ws.tabs {
		if strings.EqualFold(tabTitleLocked(ws, tab), s) || strings.EqualFold(tab.Title, s) {
			matches = append(matches, tab)
			matchDescs = append(matchDescs, tab.ScopeRef(ws.ID))
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("ambiguous tab title %q matches %d tabs (%s); specify tab ref (e.g. %s)", s, len(matches), strings.Join(matchDescs, ", "), matchDescs[0]))
	}
	return nil, appport.NewError(appport.CodeNotFound, "tab "+s+" not found")
}

func (k *Kernel) resolveWorkspaceAndTabRLocked(wsSpec, tabSpec string) (*Workspace, *WorkspaceTab, error) {
	wsTrim := strings.TrimSpace(wsSpec)
	tabTrim := strings.TrimSpace(tabSpec)
	if wsTrim == "" && tabTrim != "" {
		if ValidEntityUID(tabTrim, UIDPrefixTab) {
			for _, ws := range k.m.workspaces {
				for _, tab := range ws.tabs {
					if tab != nil && strings.EqualFold(tab.UID, tabTrim) {
						return ws, tab, nil
					}
				}
			}
			return nil, nil, appport.NewError(appport.CodeNotFound, "tab "+tabTrim+" not found")
		}
		if ref, ok := ParseScopedRef(tabTrim); ok && ref.Kind == ScopedRefTab {
			ws := k.findWorkspaceByIDRLocked(ref.WorkspaceID)
			if ws == nil {
				return nil, nil, appport.NewError(appport.CodeNotFound, "workspace "+WorkspaceRef(ref.WorkspaceID)+" not found")
			}
			for _, tab := range ws.tabs {
				if tab.ID == ref.TabID {
					return ws, tab, nil
				}
			}
			return nil, nil, appport.NewError(appport.CodeNotFound, "tab "+tabTrim+" not found")
		}
	}
	ws := k.findWorkspaceByTargetRLocked(wsTrim)
	if ws == nil {
		return nil, nil, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	tab, err := k.findTabInWorkspaceStrictRLocked(ws, tabTrim)
	if err != nil {
		return nil, nil, err
	}
	return ws, tab, nil
}
