package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/grouporch"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// --- PaneHost adapter ---

type managerGroupPaneHost struct {
	m *WorkspaceManager
}

func (h *managerGroupPaneHost) ResolvePane(ref string) (grouporch.PaneInfo, bool) {
	if h.m == nil || strings.TrimSpace(ref) == "" {
		return grouporch.PaneInfo{}, false
	}
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	ws, p, err := h.m.Kernel().resolveTargetRLocked(ref)
	if err != nil || p == nil || ws == nil {
		return grouporch.PaneInfo{}, false
	}
	return paneInfoLocked(ws, p), true
}

func (h *managerGroupPaneHost) ListCandidatePanes() []grouporch.CandidatePaneInfo {
	m := h.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []grouporch.CandidatePaneInfo
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				switch p.Kind {
				case PaneAgent:
					state := "idle"
					name := "Dodo"
					agentID := config.NativeAgentID
					if p.Agent != nil {
						snap := p.Agent.Summary()
						if snap.TurnActive {
							state = "running"
						}
						if len(snap.Permissions) > 0 {
							state = "permission"
						}
					}
					alias := group.SanitizeAlias(p.CustomTitle)
					if strings.TrimSpace(p.CustomTitle) == "" {
						alias = config.NativeAgentID
					}
					out = append(out, grouporch.CandidatePaneInfo{
						Kind:           grouporch.PaneKindAgent,
						AgentID:        agentID,
						DisplayName:    name,
						SuggestedAlias: alias,
						PaneUID:        p.UID,
						PaneRef:        p.ScopeRef(ws.ID),
						WorkspaceRef:   ws.ScopeRef(),
						WorkspaceTitle: ws.DisplayTitle(),
						Branch:         ws.Branch,
						State:          state,
						SupportsHook:   true,
						Hooked:         true,
					})
				case PaneTerminal:
					t := p.ActiveTerminal()
					if t == nil || t.IsExited() {
						continue
					}
					ext := p.ExternalAgentStatus()
					det := p.DetectedAgentStatus()
					agentID := ""
					displayName := ""
					state := "open"
					hooked := false
					if ext != nil && ext.Agent != "" {
						agentID = ext.Agent
						displayName = terminal.AgentDisplayName(ext.Agent)
						state = ext.State
						hooked = true
					} else if det != nil && det.Agent != "" && det.CommandActive {
						agentID = det.Agent
						displayName = det.AgentName
						if det.Running {
							state = "running"
						}
					} else {
						continue
					}
					title, custom := t.TitleSnapshot()
					alias := group.SanitizeAlias(agentID)
					if custom && group.ValidAlias(title) {
						alias = group.NormalizeAlias(title)
					}
					out = append(out, grouporch.CandidatePaneInfo{
						Kind:            grouporch.PaneKindTerminal,
						AgentID:         agentID,
						DisplayName:     displayName,
						SuggestedAlias:  alias,
						PaneUID:         p.UID,
						PaneRef:         p.ScopeRef(ws.ID),
						WorkspaceRef:    ws.ScopeRef(),
						WorkspaceTitle:  ws.DisplayTitle(),
						Branch:          ws.Branch,
						State:           state,
						SupportsHook:    hooked,
						Hooked:          hooked,
						TerminalSession: t.ActiveSession(),
					})
				}
			}
		}
	}
	return out
}

func (h *managerGroupPaneHost) SpawnMemberPane(ctx context.Context, req grouporch.MemberPaneSpawnRequest) (grouporch.PaneInfo, error) {
	m := h.m
	kind := paneKindFromGroupOrch(req.Kind)
	var starts []terminalStart
	opts := terminalSpawnOpts{
		Title:          req.Title,
		ExtraEnv:       append([]string(nil), req.ExtraEnv...),
		PresetUID:      req.PaneUID,
		program:        req.Program,
		programArgs:    append([]string(nil), req.ProgramArgs...),
		cleanupProgram: req.CleanupProgram,
	}
	if kind == PaneTerminal {
		opts.startQueue = &starts
		if opts.cleanupProgram != nil {
			defer func() {
				if len(starts) == 0 {
					opts.cleanupProgram()
				}
			}()
		}
	}

	m.mu.Lock()
	targetWS := m.workspaceByIDLocked(req.WorkspaceID)
	if targetWS == nil {
		m.mu.Unlock()
		return grouporch.PaneInfo{}, errors.New("workspace closed during member spawn")
	}
	var targetPane *Pane
	if req.ManagedHidden && targetWS.WorkspaceTab != nil {
		targetPane = m.newPaneWithOptsLocked(targetWS, targetWS.WorkspaceTab, kind, opts)
		targetWS.WorkspaceTab.Hidden = append(targetWS.WorkspaceTab.Hidden, &HiddenPane{
			PaneID: targetPane.ID, Kind: targetPane.Kind, GroupManaged: true,
			Axis:  SplitHorizontal,
			Ratio: 0.5,
		})
	} else {
		m.mu.Unlock()
		targetPane, _ = m.Layouts().newTabIn(targetWS.ID, kind, false, opts)
		m.mu.Lock()
	}
	m.mu.Unlock()

	if targetPane == nil {
		return grouporch.PaneInfo{}, errors.New("failed to create member pane")
	}
	m.mu.Lock()
	targetPane.OwnerGroupID = req.GroupID
	m.mu.Unlock()
	if kind == PaneAgent && targetPane.Agent != nil {
		_, _, isW := targetPane.Agent.ToolScope()
		targetPane.Agent.ConfigureToolScope(true, req.Admin, isW)
	}
	if kind == PaneTerminal {
		for _, st := range starts {
			st.run(ctx)
			if st.tab.ActiveSession() == nil {
				if opts.cleanupProgram != nil {
					opts.cleanupProgram()
				}
				_, _, startErr := st.tab.ExitStatus()
				if startErr == nil {
					startErr = ctx.Err()
				}
				if startErr == nil {
					startErr = errors.New("terminal did not start")
				}
				return grouporch.PaneInfo{}, errors.Join(fmt.Errorf("start %s: %w", req.AgentID, startErr), m.ClosePane(targetPane.ID))
			}
		}
	} else if req.ModelOverride != "" || req.ReasoningEffort != "" || req.PrivilegeMode == "full" {
		var err error
		if targetPane.Agent == nil {
			err = errors.New("native agent unavailable")
		} else {
			if req.ModelOverride != "" {
				err = targetPane.Agent.SetNativeProviderModel(req.ProviderOverride, req.ModelOverride)
			}
			if err == nil && req.ReasoningEffort != "" {
				err = targetPane.Agent.SetReasoningEffort(req.ReasoningEffort)
			}
			if err == nil && req.PrivilegeMode == "full" {
				err = targetPane.Agent.SetMode("bypass")
			}
		}
		if err != nil {
			return grouporch.PaneInfo{}, errors.Join(fmt.Errorf("set group member model: %w", err), m.ClosePane(targetPane.ID))
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.workspaceByIDLocked(req.WorkspaceID)
	if ws == nil {
		return grouporch.PaneInfo{ID: targetPane.ID, UID: targetPane.UID, Kind: req.Kind, Agent: targetPane.Agent}, nil
	}
	return paneInfoLocked(ws, targetPane), nil
}

func (h *managerGroupPaneHost) ClosePane(paneID int, onlyIfClosable bool) error {
	if onlyIfClosable && !h.m.Queries().CanClosePane(paneID) {
		return nil
	}
	return h.m.ClosePane(paneID)
}

func (h *managerGroupPaneHost) CloseGroupOwnedPanes(groupID string) {
	m := h.m
	m.mu.Lock()
	for _, ws := range m.workspaces {
		var hiddenIDs, visibleIDs []int
		for _, p := range ws.Panes {
			if p == nil || p.OwnerGroupID != groupID {
				continue
			}
			if p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0 {
				hiddenIDs = append(hiddenIDs, p.ID)
			} else {
				visibleIDs = append(visibleIDs, p.ID)
			}
		}
		for _, id := range hiddenIDs {
			if p := ws.Panes[id]; p != nil && m.closePaneLocked(ws, id) != nil {
				p.OwnerGroupID = ""
			}
		}
		for _, id := range visibleIDs {
			p := ws.Panes[id]
			if p == nil {
				continue
			}
			// Keep the workspace usable even if its only remaining pane belongs to this group.
			if len(ws.Panes) == 1 {
				m.newWorkspaceTabLocked(ws, PaneTerminal)
			}
			if m.closePaneLocked(ws, id) != nil {
				p.OwnerGroupID = ""
			}
		}
	}
	m.mu.Unlock()
}

func (h *managerGroupPaneHost) SetPaneCustomTitle(paneUID, title string) {
	h.m.mu.Lock()
	if _, p, err := h.m.Kernel().resolveTargetRLocked(paneUID); err == nil && p != nil {
		p.CustomTitle = title
	}
	h.m.mu.Unlock()
}

func (h *managerGroupPaneHost) ClearPaneOwnerGroup(paneUID, groupID string) {
	h.m.mu.Lock()
	if _, p, err := h.m.Kernel().resolveTargetRLocked(paneUID); err == nil && p != nil && p.OwnerGroupID == groupID {
		p.OwnerGroupID = ""
	}
	h.m.mu.Unlock()
}

func (h *managerGroupPaneHost) BindGroupPane(paneID int, groupID, title string) bool {
	if h.m == nil || paneID <= 0 {
		return false
	}
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	for _, ws := range h.m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneGroup {
			p.GroupID = strings.TrimSpace(groupID)
			if strings.TrimSpace(title) != "" {
				p.CustomTitle = strings.TrimSpace(title)
			}
			return true
		}
	}
	return false
}

func (h *managerGroupPaneHost) GroupPaneID(paneID int) string {
	if h.m == nil || paneID <= 0 {
		return ""
	}
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	for _, ws := range h.m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneGroup {
			return strings.TrimSpace(p.GroupID)
		}
	}
	return ""
}

func (h *managerGroupPaneHost) GroupSessionOwnerID(paneID int) string {
	if h.m == nil || paneID <= 0 {
		return ""
	}
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	for _, ws := range h.m.workspaces {
		if p := ws.Panes[paneID]; p != nil && (p.Kind == PaneTerminal || p.Kind == PaneAgent) {
			return strings.TrimSpace(p.OwnerGroupID)
		}
	}
	return ""
}

func (h *managerGroupPaneHost) HideGroupSession(id int, groupID, groupTitle string) error {
	m := h.m
	m.mu.Lock()
	ws, p, err := m.Kernel().findPaneByIDRLocked(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	tab := p.tab
	if groupID == "" || tab == nil || (p.Kind != PaneTerminal && p.Kind != PaneAgent) {
		m.mu.Unlock()
		return fmt.Errorf("not a group session")
	}
	if tab.hiddenIndex(id) >= 0 {
		m.mu.Unlock()
		return nil
	}
	if tab.Layout.FindLeaf(id) == nil {
		m.mu.Unlock()
		return fmt.Errorf("session is not in the layout")
	}
	if len(tab.Layout.LeafIDs()) > 1 {
		err = m.Layouts().hidePaneLocked(p)
		if err == nil {
			if idx := tab.hiddenIndex(id); idx >= 0 {
				tab.Hidden[idx].GroupManaged = true
			}
		}
	} else {
		// Fold an otherwise empty tab into the group's tab. Keep unrelated
		// background panes in their original tab if there are any.
		dest := tab
		if len(tab.Hidden) == 0 {
			for _, other := range ws.tabs {
				if other == tab {
					continue
				}
				for _, pid := range other.allPaneIDs() {
					if g := ws.Panes[pid]; g != nil && g.Kind == PaneGroup && g.GroupID == groupID {
						dest = other
						break
					}
				}
				if dest != tab {
					break
				}
			}
		}
		if dest != tab {
			for i, t := range ws.tabs {
				if t == tab {
					ws.tabs = append(ws.tabs[:i], ws.tabs[i+1:]...)
					break
				}
			}
			if ws.WorkspaceTab == tab {
				ws.WorkspaceTab = dest
			}
			p.tab = dest
		} else {
			// An isolated worktree may have no other tab to return to.
			g := m.newPaneWithOptsLocked(ws, tab, PaneGroup, terminalSpawnOpts{})
			g.GroupID = groupID
			g.CustomTitle = groupTitle
			tab.Layout = &LayoutNode{PaneID: g.ID}
			tab.ActivePaneID = g.ID
			tab.ZoomedPaneID = 0
		}
		p.Rect = Rect{}
		dest.Hidden = append(dest.Hidden, &HiddenPane{PaneID: id, Kind: p.Kind, GroupManaged: true, Axis: SplitHorizontal, Ratio: 0.5})
	}
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

func (h *managerGroupPaneHost) MarkRestoredMemberPane(paneUID, groupID string, managedHidden bool) {
	h.m.mu.Lock()
	if _, p, err := h.m.Kernel().resolveTargetRLocked(paneUID); err == nil && p != nil {
		p.OwnerGroupID = groupID
		if managedHidden && p.tab != nil {
			if i := p.tab.hiddenIndex(p.ID); i >= 0 {
				p.tab.Hidden[i].GroupManaged = true
			}
		}
	}
	h.m.mu.Unlock()
}

// --- TerminalIOHost adapter ---

type managerGroupTerminalIOHost struct {
	m *WorkspaceManager
}

func (h *managerGroupTerminalIOHost) CapturePane(req grouporch.PaneCaptureRequest) (grouporch.PaneCaptureResult, error) {
	capRes, err := h.m.Kernel().CapturePaneEnriched(KernelCaptureRequest{
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		JoinWrapped:     req.JoinWrapped,
	}, 0, "")
	if err != nil {
		return grouporch.PaneCaptureResult{}, err
	}
	detID := ""
	if capRes.DetectedAgent != nil {
		detID = capRes.DetectedAgent.ID
	}
	return grouporch.PaneCaptureResult{
		Text:               capRes.Text,
		Lines:              capRes.Lines,
		Kind:               paneKindToGroupOrch(capRes.Info.Kind),
		Exited:             capRes.Info.Exited,
		Blocked:            capRes.Info.Blocked,
		Idle:               capRes.Info.Idle,
		ExternalAgent:      capRes.Info.ExternalAgent,
		ExternalAgentState: capRes.Info.ExternalAgentState,
		DetectedAgentID:    detID,
	}, nil
}

func (h *managerGroupTerminalIOHost) WaitPaneWithOutput(ctx context.Context, req grouporch.PaneWaitRequest, onOutput func(string) bool) (grouporch.PaneWaitResult, error) {
	wr, err := h.m.Kernel().WaitPane(ctx, KernelWaitRequest{
		Target:               req.Target,
		Idle:                 req.Idle,
		Blocked:              req.Blocked,
		Error:                req.Error,
		Exit:                 req.Exit,
		TimeoutMs:            req.TimeoutMs,
		Capture:              req.Capture,
		ScrollbackLines:      req.ScrollbackLines,
		JoinWrapped:          req.JoinWrapped,
		AfterSend:            req.AfterSend,
		PreFeedSeq:           req.PreFeedSeq,
		PreCmdSeq:            req.PreCmdSeq,
		PreExternalUpdatedMs: req.PreExternalUpdatedMs,
		PreEventSeq:          req.PreEventSeq,
		HasPreEventSeq:       req.HasPreEventSeq,
	}, onOutput)
	if err != nil {
		var wte *KernelWaitTimeoutError
		if errors.As(err, &wte) && wte != nil {
			return grouporch.PaneWaitResult{}, appport.WrapError(appport.CodeTimeout, wte.Error(), err)
		}
		return grouporch.PaneWaitResult{}, err
	}
	out := grouporch.PaneWaitResult{
		State:        wr.State,
		ErrorMessage: wr.ErrorMessage,
	}
	if wr.BlockInfo != nil {
		out.BlockSummary = wr.BlockInfo.Summary
	}
	if wr.Capture != nil {
		out.CaptureText = wr.Capture.Text
	}
	return out, nil
}

func (h *managerGroupTerminalIOHost) CaptureTerminalScreen(paneUID string, session *terminal.Session) ([]string, bool) {
	if h.m == nil || session == nil || strings.TrimSpace(paneUID) == "" {
		return nil, false
	}
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	_, p, err := h.m.Kernel().resolveTargetRLocked(paneUID)
	if err != nil || p == nil {
		return nil, false
	}
	tab := p.ActiveTerminal()
	if tab == nil || tab.IsExited() || tab.ActiveSession() != session {
		return nil, false
	}
	tab.VTMu.Lock()
	lines := session.CaptureBottomLines(0)
	tab.VTMu.Unlock()
	return lines, true
}

func (h *managerGroupTerminalIOHost) ClearExternalSessionID(paneUID string, prevUpdatedAt time.Time, prevSessionID string) {
	if h.m == nil || strings.TrimSpace(paneUID) == "" || prevSessionID == "" {
		return
	}
	h.m.mu.RLock()
	_, p, err := h.m.Kernel().resolveTargetRLocked(paneUID)
	h.m.mu.RUnlock()
	if err != nil || p == nil {
		return
	}
	cur := p.ExternalAgentStatus()
	if cur != nil && cur.SessionID == prevSessionID && cur.UpdatedAt.Equal(prevUpdatedAt) {
		cleared := *cur
		cleared.SessionID = ""
		p.CompareAndSetExternalAgent(cur, &cleared)
	}
}

func (h *managerGroupTerminalIOHost) TerminalShellPIDs() map[int]string {
	termShellPIDs := make(map[int]string)
	addPaneTerms := func(p *Pane) {
		if p == nil || p.Kind != PaneTerminal || p.UID == "" {
			return
		}
		for _, t := range p.Terms {
			if t == nil || t.IsExited() {
				continue
			}
			if sess := t.ActiveSession(); sess != nil {
				if sp := sess.ShellPID(); sp > 0 {
					termShellPIDs[sp] = p.UID
				}
			}
		}
	}
	h.m.mu.RLock()
	for _, ws := range h.m.workspaces {
		for _, p := range ws.Panes {
			addPaneTerms(p)
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			addPaneTerms(ws.Floating.Pane)
		}
	}
	h.m.mu.RUnlock()
	return termShellPIDs
}
