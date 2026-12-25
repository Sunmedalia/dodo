package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
)

// --- Split ---

func (mx *muxService) SplitPaneDomain(req muxrpc.SplitRequest) (muxrpc.PaneInfo, error) {
	m := mx.m
	axis := SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") {
		axis = SplitVertical
	}
	kind := PaneTerminal
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.PaneInfo{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.50
	}

	req.Target = mx.preResolveAgentPredicate(req.Target)
	opts := terminalSpawnOpts{
		Title: strings.TrimSpace(req.Title),
		Cmd:   strings.TrimSpace(req.Cmd),
	}
	if req.Agent != "" {
		m.mu.RLock()
		ws, _, err := mx.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return muxrpc.PaneInfo{}, err
		}
		root := ws.Root
		extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
		m.mu.RUnlock()
		if err := mx.resolveHookedProgram(root, extraPaths, req.Agent, kind, &opts); err != nil {
			return muxrpc.PaneInfo{}, err
		}
	}
	m.mu.Lock()
	ws, target, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.PaneInfo{}, err
	}
	spawnDir := strings.TrimSpace(req.Dir)
	if spawnDir != "" {
		if !filepath.IsAbs(spawnDir) {
			spawnDir = filepath.Join(ws.Root, spawnDir)
		}
		spawnDir = filepath.Clean(spawnDir)
		st, statErr := os.Stat(spawnDir)
		if statErr != nil || !st.IsDir() {
			m.mu.Unlock()
			return muxrpc.PaneInfo{}, invalidControl(fmt.Sprintf("invalid directory %q", req.Dir))
		}
	}
	opts.Dir = spawnDir
	tab := target.tab
	prevActive := tab.ActivePaneID
	p := m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, req.Before, opts)
	if req.Focus != nil && !*req.Focus {
		tab.ActivePaneID = prevActive
	}
	info, meta := mx.paneInfoLocked(ws, p)
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		info.Foreground = insp.Foreground
		if insp.Agent != "" {
			info.DetectedAgent = &muxrpc.AgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return info, nil
}

// --- Focus / Zoom / Resize / Layout ---

func (mx *muxService) FocusTargetDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if p != nil {
		m.focusPaneLocked(ws, p)
	}
	paneID := ws.ActivePaneID
	wsID := ws.ID
	tabID := 0
	if ws.WorkspaceTab != nil {
		tabID = ws.WorkspaceTab.ID
	}
	paneUID := ""
	if ap := ws.Panes[paneID]; ap != nil {
		paneUID = ap.UID
	}
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (mx *muxService) ZoomPaneDomain(req muxrpc.ZoomRequest) (muxrpc.ZoomResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.ZoomResult{}, err
	}
	m.Layouts().ensureVisibleLocked(p)
	tab := p.tab
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "on":
		tab.ZoomedPaneID = p.ID
	case "off":
		tab.ZoomedPaneID = 0
	default:
		if tab.ZoomedPaneID == p.ID {
			tab.ZoomedPaneID = 0
		} else {
			tab.ZoomedPaneID = p.ID
		}
	}
	if tab.ZoomedPaneID > 0 {
		tab.ActivePaneID = tab.ZoomedPaneID
	}
	resp := muxrpc.ZoomResult{
		WorkspaceID:  ws.ID,
		PaneID:       p.ID,
		Zoomed:       tab.ZoomedPaneID != 0,
		ZoomedPaneID: tab.ZoomedPaneID,
	}
	m.mu.Unlock()
	m.emitChange()
	return resp, nil
}

func (mx *muxService) ResizePaneDomain(req muxrpc.ResizeRequest) (muxrpc.OKResult, error) {
	m := mx.m
	if req.Cols != 0 || req.Rows != 0 {
		if req.Cols <= 0 || req.Rows <= 0 || req.Cols > 65535 || req.Rows > 65535 {
			return muxrpc.OKResult{}, invalidControl(fmt.Sprintf("invalid terminal dimensions %dx%d (expected 1..65535)", req.Cols, req.Rows))
		}
		req.Target = mx.preResolveAgentPredicate(req.Target)
		m.mu.RLock()
		ws, p, err := mx.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return muxrpc.OKResult{}, err
		}
		tabID := 0
		if p.tab != nil {
			tabID = p.tab.ID
		}
		wsID, paneID, paneUID := ws.ID, p.ID, p.UID
		var termTab *TerminalTab
		if p.Kind == PaneTerminal {
			termTab = p.ActiveTerminal()
		}
		m.mu.RUnlock()
		if termTab == nil {
			return muxrpc.OKResult{}, invalidControl("target pane has no resizable terminal")
		}
		termTab.VTMu.Lock()
		termSess := termTab.Session
		var resizeErr error
		if termSess != nil {
			resizeErr = termSess.Resize(req.Cols, req.Rows)
		}
		termTab.VTMu.Unlock()
		if termSess == nil {
			return muxrpc.OKResult{}, invalidControl("target pane has no resizable terminal")
		}
		if resizeErr != nil {
			return muxrpc.OKResult{}, invalidControl(resizeErr.Error())
		}
		return muxrpc.OKResult{
			OK:           true,
			WorkspaceRef: WorkspaceRef(wsID),
			TabRef:       TabRef(wsID, tabID),
			PaneRef:      PaneRef(wsID, tabID, paneID),
			PaneUID:      paneUID,
			WorkspaceID:  wsID,
			TabID:        tabID,
			PaneID:       paneID,
		}, nil
	}
	var dir NavDir
	switch strings.ToLower(strings.TrimSpace(req.Dir)) {
	case "left", "l":
		dir = DirLeft
	case "right", "r":
		dir = DirRight
	case "up", "u":
		dir = DirUp
	case "down", "d":
		dir = DirDown
	default:
		return muxrpc.OKResult{}, invalidControl("invalid resize direction " + req.Dir)
	}
	step := req.Step
	if step <= 0 {
		step = 0.05
	}
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	ok := ResizePane(p.tab.Layout, p.ID, dir, step)
	wsID, tabID, paneID, paneUID := ws.ID, p.tab.ID, p.ID, p.UID
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return muxrpc.OKResult{
		OK:           ok,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (mx *muxService) ApplyLayoutPresetDomain(req muxrpc.LayoutPresetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	preset := LayoutPreset(strings.ToLower(strings.TrimSpace(req.Preset)))
	switch preset {
	case "columns":
		preset = PresetEvenH
	case "rows":
		preset = PresetEvenV
	}
	m.mu.Lock()
	ws, tab, err := mx.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	node, err := BuildPresetLayout(tab.Layout.LeafIDs(), preset)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	tab.Layout = node
	tab.ZoomedPaneID = 0
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

// --- Balance / Break / Join ---

func (mx *muxService) BalanceLayoutDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(req.Target)
	if ws == nil || ws.WorkspaceTab == nil || ws.Layout == nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, notFoundControl("workspace not found")
	}
	ws.Layout.BalanceRatios()
	ws.ZoomedPaneID = 0
	wsID, tabID, paneID := ws.ID, ws.WorkspaceTab.ID, ws.ActivePaneID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (mx *muxService) BreakPaneDomain(req muxrpc.BreakPaneRequest) (muxrpc.BreakPaneResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.BreakPaneResult{}, err
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.RUnlock()

	newTab, err := m.Layouts().BreakPane(paneID, req.Title)
	if err != nil {
		return muxrpc.BreakPaneResult{}, invalidControl(err.Error())
	}

	m.mu.RLock()
	var tabInfo muxrpc.TabInfo
	var paneInfo muxrpc.PaneInfo
	for _, w := range m.workspaces {
		if w.ID == wsID {
			for i, t := range w.tabs {
				if t.ID == newTab.ID {
					tabInfo = muxrpc.TabInfo{
						Ref:           TabRef(w.ID, t.ID),
						UID:           t.UID,
						WorkspaceRef:  WorkspaceRef(w.ID),
						ActivePaneRef: PaneRef(w.ID, t.ID, t.ActivePaneID),
						ID:            t.ID,
						WorkspaceID:   w.ID,
						Index:         i + 1,
						Title:         tabTitleLocked(w, t),
						Active:        t == w.WorkspaceTab,
						ActivePaneID:  t.ActivePaneID,
						ZoomedPaneID:  t.ZoomedPaneID,
						PaneCount:     len(t.allPaneIDs()),
						HiddenCount:   len(t.Hidden),
					}
					break
				}
			}
			if pp := w.Panes[paneID]; pp != nil {
				paneInfo, _ = mx.paneInfoLocked(w, pp)
			}
			break
		}
	}
	m.mu.RUnlock()
	return muxrpc.BreakPaneResult{
		OK:          true,
		WorkspaceID: wsID,
		Tab:         tabInfo,
		Pane:        paneInfo,
	}, nil
}

func (mx *muxService) JoinPaneDomain(req muxrpc.JoinPaneRequest) (muxrpc.OKResult, error) {
	m := mx.m
	if strings.TrimSpace(req.Source) == "" {
		return muxrpc.OKResult{}, invalidControl("source pane target is required")
	}
	req.Source = mx.preResolveAgentPredicate(req.Source)
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.RLock()
	wsSrc, pSrc, err := mx.resolveTargetLocked(req.Source)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.OKResult{}, err
	}
	_, pDst, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.OKResult{}, err
	}
	wsID, srcID, dstID, srcUID := wsSrc.ID, pSrc.ID, pDst.ID, pSrc.UID
	m.mu.RUnlock()

	axis := SplitHorizontal
	switch strings.ToLower(strings.TrimSpace(req.Axis)) {
	case "vertical", "v", "down", "up", "rows":
		axis = SplitVertical
	}
	if err := m.Layouts().JoinPane(srcID, dstID, axis, req.Ratio, req.Before); err != nil {
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	paneRef := m.PaneRefByID(srcID)
	tabID := 0
	m.mu.RLock()
	if _, sp, err := mx.findPaneByIDLocked(srcID); err == nil && sp != nil && sp.tab != nil {
		tabID = sp.tab.ID
	}
	m.mu.RUnlock()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      paneRef,
		PaneUID:      srcUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       srcID,
	}, nil
}
