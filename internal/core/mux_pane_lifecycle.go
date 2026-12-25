package core

import (
	"context"
	"strings"

	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
)

// --- Kill Pane (with Busy Safety Guard) ---

func (mx *muxService) KillPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return muxrpc.OKResult{}, busyControl(reason)
		}
	}
	wsID, paneID := ws.ID, p.ID
	err = m.closePaneLocked(ws, paneID)
	m.mu.Unlock()
	if err != nil {
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

// --- Hide / Show / Toggle (Dodo Keep-Alive Companion Feature) ---

func (mx *muxService) HidePaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if err := m.Layouts().hidePaneLocked(p); err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (mx *muxService) ShowPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	m.focusPaneLocked(ws, p)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (mx *muxService) TogglePaneDomain(req muxrpc.ToggleRequest) (muxrpc.OKResult, error) {
	m := mx.m
	kind, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	if !ok {
		return muxrpc.OKResult{}, invalidControl("unknown pane kind " + req.Kind)
	}
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, notFoundControl("workspace not found")
	}
	var msg string
	var paneID, tabID int
	var paneUID string
	if p := ws.FindPaneByKind(kind); p != nil && len(ws.Layout.LeafIDs()) > 1 {
		paneID = p.ID
		paneUID = p.UID
		if p.tab != nil {
			tabID = p.tab.ID
		}
		if err := m.Layouts().hidePaneLocked(p); err != nil {
			m.mu.Unlock()
			return muxrpc.OKResult{}, invalidControl(err.Error())
		}
		msg = "hidden"
	} else {
		p := m.Layouts().openKindLocked(ws, kind)
		paneID = p.ID
		paneUID = p.UID
		if p.tab != nil {
			tabID = p.tab.ID
		}
		msg = "shown"
	}
	wsID := ws.ID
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
		Message:      msg,
	}, nil
}

func (mx *muxService) RenamePaneDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	title := strings.TrimSpace(req.Title)
	m.applyPaneRenameLocked(p, title)
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (mx *muxService) RespawnPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if p.Kind != PaneTerminal {
		m.mu.Unlock()
		return muxrpc.OKResult{}, invalidControl("respawn-pane only supports terminal panes")
	}
	if !req.Force {
		if busy, reason := paneBusyForMuxLocked(p); busy {
			m.mu.Unlock()
			return muxrpc.OKResult{}, busyControl(reason)
		}
	}
	var dir, title string
	var oldSess *terminal.Session
	if old := p.ActiveTerminal(); old != nil {
		dir = old.Dir
		if tTitle, tCustom := old.TitleSnapshot(); tCustom {
			title = tTitle
		}
		for i, tab := range p.Terms {
			if tab == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				oldSess = old.Session
				break
			}
		}
	}
	m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Dir: dir, Title: title})
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()
	if oldSess != nil {
		go oldSess.Close()
	}
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

func (mx *muxService) SwapPaneDomain(req muxrpc.SwapPaneRequest) (muxrpc.OKResult, error) {
	m := mx.m
	if strings.TrimSpace(req.Target) == "" {
		return muxrpc.OKResult{}, invalidControl("swap-pane requires a target pane")
	}
	req.Source = mx.preResolveAgentPredicate(req.Source)
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.mu.Lock()
	wsA, pA, err := mx.resolveTargetLocked(req.Source)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	wsB, pB, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if wsA != wsB {
		m.mu.Unlock()
		return muxrpc.OKResult{}, invalidControl("cannot swap panes across different workspaces")
	}
	if pA.ID == pB.ID {
		m.mu.Unlock()
		return muxrpc.OKResult{OK: true, WorkspaceID: wsA.ID, PaneID: pA.ID}, nil
	}
	m.Layouts().ensureVisibleLocked(pA)
	m.Layouts().ensureVisibleLocked(pB)
	leafA := pA.tab.Layout.FindLeaf(pA.ID)
	leafB := pB.tab.Layout.FindLeaf(pB.ID)
	if leafA == nil || leafB == nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, invalidControl("cannot locate panes in layout")
	}
	tabA, tabB := pA.tab, pB.tab
	leafA.PaneID, leafB.PaneID = pB.ID, pA.ID
	pA.tab, pB.tab = tabB, tabA
	if tabA != tabB {
		if tabA.ActivePaneID == pA.ID {
			tabA.ActivePaneID = pB.ID
		}
		if tabB.ActivePaneID == pB.ID {
			tabB.ActivePaneID = pA.ID
		}
		if tabA.ZoomedPaneID == pA.ID {
			tabA.ZoomedPaneID = 0
		}
		if tabB.ZoomedPaneID == pB.ID {
			tabB.ZoomedPaneID = 0
		}
	}
	wsID, paneID := wsA.ID, pA.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID, PaneID: paneID}, nil
}

// --- Open File in Files Pane ---

func (mx *muxService) OpenFileDomain(ctx context.Context, req muxrpc.OpenFileRequest) (muxrpc.OpenFileResult, error) {
	m := mx.m
	if strings.TrimSpace(req.Path) == "" {
		return muxrpc.OpenFileResult{}, invalidControl("file path is required")
	}
	m.mu.Lock()
	var ws *Workspace
	var p *Pane
	if strings.TrimSpace(req.Target) != "" {
		var err error
		ws, p, err = mx.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.Unlock()
			return muxrpc.OpenFileResult{}, err
		}
	} else {
		ws = m.activeWorkspaceLocked()
		if ws == nil {
			m.mu.Unlock()
			return muxrpc.OpenFileResult{}, notFoundControl("no active workspace")
		}
	}
	if p == nil || p.Kind != PaneFiles {
		p = m.Layouts().openKindLocked(ws, PaneFiles)
	} else {
		m.focusPaneLocked(ws, p)
	}
	fc := p.Files
	if fc == nil {
		fc = ws.Files
	}
	wsID, paneID := ws.ID, p.ID
	m.mu.Unlock()

	if err := fc.OpenFile(ctx, req.Path); err != nil {
		return muxrpc.OpenFileResult{}, invalidControl(err.Error())
	}
	m.emitChange()
	return muxrpc.OpenFileResult{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Path:        fc.Snapshot().RelPath,
		Line:        req.Line,
	}, nil
}

// --- Sync Input / Floating Popup ---

func (mx *muxService) SyncInputDomain(req muxrpc.SyncInputRequest) (muxrpc.SyncInputResult, error) {
	m := mx.m
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(req.Target)
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.Unlock()
		return muxrpc.SyncInputResult{}, notFoundControl("workspace not found")
	}
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "on", "true", "1", "enable":
		ws.WorkspaceTab.SyncInput = true
	case "off", "false", "0", "disable":
		ws.WorkspaceTab.SyncInput = false
	default:
		ws.WorkspaceTab.SyncInput = !ws.WorkspaceTab.SyncInput
	}
	resp := muxrpc.SyncInputResult{
		OK:          true,
		WorkspaceID: ws.ID,
		TabID:       ws.WorkspaceTab.ID,
		SyncInput:   ws.WorkspaceTab.SyncInput,
	}
	m.mu.Unlock()
	m.emitChange()
	return resp, nil
}

func (mx *muxService) PopupDomain(req muxrpc.PopupRequest) (muxrpc.PopupResult, error) {
	m := mx.m
	m.mu.RLock()
	ws := mx.findWorkspaceByTargetLocked(req.Target)
	wsID := 0
	if ws != nil {
		wsID = ws.ID
	}
	m.mu.RUnlock()
	if wsID == 0 {
		return muxrpc.PopupResult{}, notFoundControl("workspace not found")
	}
	if req.Close {
		m.ClosePopup(wsID)
		return muxrpc.PopupResult{OK: true, WorkspaceID: wsID, Visible: false}, nil
	}
	fp, err := m.OpenOrTogglePopup(PopupOptions{
		WorkspaceID: wsID,
		Cmd:         req.Cmd,
		Dir:         req.Dir,
		Title:       req.Title,
		WidthPct:    req.WidthPct,
		HeightPct:   req.HeightPct,
		CloseOnExit: req.CloseOnExit,
		Toggle:      req.Toggle,
	})
	if err != nil {
		return muxrpc.PopupResult{}, invalidControl(err.Error())
	}
	resp := muxrpc.PopupResult{
		OK:          true,
		WorkspaceID: wsID,
		Visible:     fp != nil && fp.Visible,
	}
	if fp != nil && fp.Pane != nil {
		resp.Pane = &muxrpc.PaneInfo{
			PaneID:      fp.Pane.ID,
			WorkspaceID: wsID,
			Kind:        string(PaneTerminal),
			Title:       fp.Title,
		}
	}
	return resp, nil
}
