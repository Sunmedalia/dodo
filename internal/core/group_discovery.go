package core

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

type groupState struct {
	mu         sync.Mutex
	engine     *group.Engine
	dispatcher *groupDispatcher
	closed     bool
}

func (m *WorkspaceManager) groupDBPath() string {
	path := m.InboxPath()
	if path == "" {
		path = inbox.DefaultPath("", m.root)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "groups", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

func (m *WorkspaceManager) groupEngine() (*group.Engine, *groupDispatcher, error) {
	m.groups.mu.Lock()
	defer m.groups.mu.Unlock()
	if m.closed.Load() || m.groups.closed {
		return nil, nil, errors.New("workspace closed")
	}
	if m.groups.engine != nil {
		return m.groups.engine, m.groups.dispatcher, nil
	}
	store, err := group.Open(m.groupDBPath())
	if err != nil {
		return nil, nil, err
	}
	if err := store.RecoverWithLiveness(daemon.ProcessAlive); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	disp := newGroupDispatcher(m)
	eng := group.NewEngine(store, disp)
	disp.engine = eng
	disp.start()
	m.groups.engine = eng
	m.groups.dispatcher = disp
	return eng, disp, nil
}

func (m *WorkspaceManager) closeGroups() {
	m.groups.mu.Lock()
	m.groups.closed = true
	disp := m.groups.dispatcher
	eng := m.groups.engine
	m.groups.dispatcher = nil
	m.groups.engine = nil
	m.groups.mu.Unlock()
	if disp != nil {
		disp.stop()
	}
	if eng != nil {
		_ = eng.Store().Close()
	}
}

// GroupEngine exposes the lazily initialized group engine (primarily for TUI/tests).
func (m *WorkspaceManager) GroupEngine() (*group.Engine, error) {
	eng, _, err := m.groupEngine()
	return eng, err
}

// BindGroupPane safely updates a PaneGroup's bound group ID and display title under m.mu.
func (m *WorkspaceManager) BindGroupPane(paneID int, groupID, title string) bool {
	if m == nil || paneID <= 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ws := range m.workspaces {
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

// GroupPaneID safely reads a PaneGroup's bound group ID under m.mu.
func (m *WorkspaceManager) GroupPaneID(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.Kind == PaneGroup {
			return strings.TrimSpace(p.GroupID)
		}
	}
	return ""
}

// GroupSessionOwnerID safely reads the owning group ID of a spawned group
// member pane (terminal or native agent) under m.mu.
func (m *WorkspaceManager) GroupSessionOwnerID(paneID int) string {
	if m == nil || paneID <= 0 {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && (p.Kind == PaneTerminal || p.Kind == PaneAgent) {
			return strings.TrimSpace(p.OwnerGroupID)
		}
	}
	return ""
}

// EnsureDefaultGroup ensures at least one group exists (creating #general) and returns it.
func (m *WorkspaceManager) EnsureDefaultGroup() (group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	wsID := 0
	m.mu.RLock()
	if ws := m.activeWorkspaceLocked(); ws != nil {
		wsID = ws.ID
	}
	m.mu.RUnlock()
	return eng.Store().EnsureDefaultGroup(wsID)
}

// ListGroups returns all non-archived groups.
func (m *WorkspaceManager) ListGroups() ([]group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroups()
}

// GroupMembers resolves live member state for all clients.
func (m *WorkspaceManager) GroupMembers(ref string) ([]group.Member, error) {
	eng, err := m.GroupEngine()
	if err != nil {
		return nil, err
	}
	members, err := eng.Store().ListMembers(ref)
	if err != nil {
		return nil, err
	}
	return m.enrichMembers(ref, members), nil
}

// enrichMembers populates live runtime telemetry fields on each member.
// Must NOT be called while holding WorkspaceManager.mu.
func (m *WorkspaceManager) enrichMembers(groupID string, members []group.Member) []group.Member {
	if len(members) == 0 {
		return members
	}
	m.groups.mu.Lock()
	eng, dispatcher := m.groups.engine, m.groups.dispatcher
	m.groups.mu.Unlock()
	bindings := make(map[string]groupTerminalBinding)
	if dispatcher != nil {
		dispatcher.mu.Lock()
		for _, mem := range members {
			bindings[mem.ID] = dispatcher.terminals[mem.ID]
		}
		dispatcher.mu.Unlock()
	}
	var activeDispatches []group.Dispatch
	if eng != nil {
		activeDispatches, _ = eng.Store().ActiveDispatches(groupID)
	}
	dispByMember := make(map[string]group.Dispatch, len(activeDispatches))
	for _, d := range activeDispatches {
		if prev, ok := dispByMember[d.MemberID]; !ok || prev.Status == group.DispatchQueued {
			dispByMember[d.MemberID] = d
		}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]group.Member, len(members))
	for i, mem := range members {
		mem.EffectiveModel = mem.ModelOverride
		if b := bindings[mem.ID]; b.uid == mem.PaneUID {
			mem.LaunchWarning = b.launchWarning
		}
		mem.EffectiveEffort = mem.ReasoningEffort
		if d, ok := dispByMember[mem.ID]; ok {
			switch d.Status {
			case group.DispatchPermission:
				mem.Status = "permission"
			case group.DispatchWorking, group.DispatchDelivering:
				mem.Status = "working"
			case group.DispatchQueued:
				mem.Status = "queued"
			}
		}
		if strings.TrimSpace(mem.PaneUID) == "" {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		ws, p, err := m.resolveTargetLocked(mem.PaneUID)
		if err != nil || p == nil {
			if mem.Status == "" {
				mem.Status = "offline"
			}
			out[i] = mem
			continue
		}
		mem.PaneRef = p.ScopeRef(ws.ID)
		mem.Hidden = p.tab != nil && p.tab.hiddenIndex(p.ID) >= 0
		if p.Kind == PaneAgent && p.Agent != nil {
			as := p.Agent.summary()
			mem.Hooked = true
			if as.ActiveTool != "" {
				mem.Tool = as.ActiveTool
			}
			mem.InputTokens = as.InputTokens
			mem.OutputTokens = as.OutputTokens
			if as.Model != "" {
				mem.EffectiveModel = as.Model
			}
			if as.ReasoningEffort != "" {
				mem.EffectiveEffort = as.ReasoningEffort
			}
			if mem.Status == "" {
				switch {
				case len(as.Permissions) > 0:
					mem.Status = "permission"
				case as.TurnActive:
					mem.Status = "working"
				case as.State == "error":
					mem.Status = "error"
				default:
					mem.Status = "idle"
				}
			}
		} else if p.Kind == PaneTerminal {
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || bindings[mem.ID].session == nil || bindings[mem.ID].session != t.ActiveSession() {
				if mem.Status == "" {
					mem.Status = "offline"
				}
			} else if ext := p.ExternalAgentStatus(); ext != nil {
				mem.Hooked = true
				mem.Tool = ext.Tool
				if ext.Model != "" {
					mem.EffectiveModel = ext.Model
				}
				if ext.ReasoningEffort != "" {
					mem.EffectiveEffort = ext.ReasoningEffort
				}
				if mem.Status == "" {
					switch ext.State {
					case "permission":
						mem.Status = "permission"
					case "running":
						mem.Status = "working"
					case "error":
						mem.Status = "error"
					default:
						mem.Status = "idle"
					}
				}
			} else if mem.Status == "" {
				mem.Status = "idle"
			}
		}
		out[i] = mem
	}
	return out
}

// ListGroupCandidates returns all agents discoverable for joining groupRef:
// running agent panes (Attach), built-in dodo native agent (Spawn), and
// installed external CLIs detected on the host (Spawn).
func (m *WorkspaceManager) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	boundByPane := map[string]string{}
	if strings.TrimSpace(groupRef) != "" {
		if members, merr := eng.Store().ListMembers(groupRef); merr == nil {
			for _, mem := range members {
				if mem.PaneUID != "" {
					boundByPane[mem.PaneUID] = mem.Alias
				}
			}
		}
	}

	var out []group.AgentCandidate
	m.mu.RLock()
	root := m.root
	extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
	nativeEnabled := m.cfg.NativeAgent.Enabled == nil || *m.cfg.NativeAgent.Enabled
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
						snap := p.Agent.summary()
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
					out = append(out, group.AgentCandidate{
						Kind:           "running_pane",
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
						AlreadyInGroup: boundByPane[p.UID],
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
					out = append(out, group.AgentCandidate{
						Kind:           "running_pane",
						AgentID:        agentID,
						DisplayName:    displayName,
						SuggestedAlias: alias,
						PaneUID:        p.UID,
						PaneRef:        p.ScopeRef(ws.ID),
						WorkspaceRef:   ws.ScopeRef(),
						WorkspaceTitle: ws.DisplayTitle(),
						Branch:         ws.Branch,
						State:          state,
						SupportsHook:   hooked,
						Hooked:         hooked,
						AlreadyInGroup: boundByPane[p.UID],
					})
				}
			}
		}
	}
	resolver := m.backend.ToolResolver()
	targetOS := m.backend.Target().OS
	m.mu.RUnlock()

	if nativeEnabled {
		out = append(out, group.AgentCandidate{
			Kind:           "native",
			AgentID:        config.NativeAgentID,
			DisplayName:    "Dodo (Built-in)",
			SuggestedAlias: config.NativeAgentID,
			SupportsHook:   true,
			Hooked:         true,
		})
	}

	lookPath := func(name string) (string, error) {
		if resolver == nil {
			return exec.LookPath(name)
		}
		res, err := resolver.Resolve(toolpath.ResolveRequest{
			Primary:       toolpath.Candidate{Command: name},
			DisallowBatch: true,
		})
		if err != nil {
			return "", err
		}
		return res.Path, nil
	}
	detected := config.DetectExternalHarnesses(config.HarnessDetectOptions{
		ProjectDir: root,
		ExtraPaths: extraPaths,
		LookPath:   lookPath,
	})
	seenCLI := map[string]bool{}
	for _, h := range detected {
		if !h.Detected || h.BinaryPath == "" {
			continue
		}
		seenCLI[h.ID] = true
		out = append(out, group.AgentCandidate{
			Kind:           "installed_cli",
			AgentID:        h.ID,
			DisplayName:    h.Name,
			SuggestedAlias: group.SanitizeAlias(h.ID),
			BinaryPath:     h.BinaryPath,
			SupportsHook:   h.SupportsHook,
			Hooked:         h.Hooked,
		})
	}
	// Supplement additional CLIs known to terminal detection but not in DetectExternalHarnesses.
	for _, extraID := range []string{"omp", "kilo", "grok"} {
		if seenCLI[extraID] {
			continue
		}
		if bin, err := lookPath(extraID); err == nil && filepath.IsAbs(bin) {
			out = append(out, group.AgentCandidate{
				Kind:           "installed_cli",
				AgentID:        extraID,
				DisplayName:    terminal.AgentDisplayName(extraID),
				SuggestedAlias: group.SanitizeAlias(extraID),
				BinaryPath:     bin,
			})
		}
	}
	if targetOS == "windows" {
		for i := range out {
			c := &out[i]
			switch c.Kind {
			case "running_pane":
				if c.AgentID != config.NativeAgentID {
					m.mu.RLock()
					_, p, err := m.resolveTargetLocked(c.PaneUID)
					var s *terminal.Session
					if err == nil && p != nil && p.ActiveTerminal() != nil {
						s = p.ActiveTerminal().ActiveSession()
					}
					m.mu.RUnlock()
					if s == nil || s.InspectForeground().InputProcessID() <= 0 {
						c.Unavailable = windowsGroupRequirement
					}
				}
			case "installed_cli":
				if !windowsAgentExecutable(c.BinaryPath, c.AgentID) {
					c.Unavailable = windowsGroupRequirement
				}
			}
		}
	}
	return out, nil
}

const windowsGroupRequirement = "Windows requires a directly launched agent .exe with a verifiable single-process console"

func windowsAgentExecutable(path, id string) bool {
	agent, _ := terminal.WindowsAgentExecutable(path)
	return agent != "" && strings.EqualFold(agent, id)
}

// AddGroupMember adds an agent to a group either by attaching an existing live
// pane or by spawning a managed native/external-CLI pane (optionally in a new worktree).
func (m *WorkspaceManager) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(req.Group)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}

	source := strings.ToLower(strings.TrimSpace(req.Source))
	if source == "" {
		if strings.TrimSpace(req.Pane) != "" {
			source = group.SourceAttached
		} else {
			source = group.SourceSpawned
		}
	}
	req.ProviderOverride = strings.TrimSpace(req.ProviderOverride)
	req.ModelOverride = strings.TrimSpace(req.ModelOverride)
	agentID := strings.ToLower(strings.TrimSpace(req.AgentID))
	req.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	req.PrivilegeMode = strings.TrimSpace(req.PrivilegeMode)
	if source != group.SourceSpawned && (req.ProviderOverride != "" || req.ModelOverride != "" || req.ReasoningEffort != "" || req.PrivilegeMode != "") {
		return group.Member{}, errors.New("only new agents accept launch settings")
	}
	if _, err := groupLaunchArgs(agentID, req.ModelOverride, req.ReasoningEffort); err != nil {
		return group.Member{}, err
	}
	if source == group.SourceSpawned {
		if err := validateGroupPrivilege(agentID, req.PrivilegeMode); err != nil {
			return group.Member{}, err
		}
	}
	if req.ProviderOverride != "" || (agentID == config.NativeAgentID && req.ModelOverride != "") {
		if source != group.SourceSpawned || !strings.EqualFold(strings.TrimSpace(req.AgentID), config.NativeAgentID) || req.ProviderOverride == "" || req.ModelOverride == "" {
			return group.Member{}, errors.New("a model override requires a new Dodo agent and provider/model")
		}
		m.mu.RLock()
		provider, available := m.cfg.NativeAgent.EffectiveProviderConfig(req.ProviderOverride)
		model, found := m.cfg.NativeAgent.FindModel(req.ProviderOverride, req.ModelOverride)
		m.mu.RUnlock()
		if !available || provider.Disabled || !found || model.Disabled {
			return group.Member{}, fmt.Errorf("unavailable provider or model %s/%s", req.ProviderOverride, req.ModelOverride)
		}
		req.ModelOverride = model.ID
	}
	managedHidden := true
	if req.ManagedHidden != nil {
		managedHidden = *req.ManagedHidden
	}
	worktreeMode := group.WorktreeShared
	if strings.EqualFold(strings.TrimSpace(req.WorktreeMode), group.WorktreeIsolated) || strings.EqualFold(strings.TrimSpace(req.WorktreeMode), "new") {
		worktreeMode = group.WorktreeIsolated
	}

	if source == group.SourceAttached {
		if strings.TrimSpace(req.Pane) == "" {
			return group.Member{}, errors.New("pane target is required when attaching an existing agent")
		}
		m.mu.RLock()
		ws, p, rerr := m.resolveTargetLocked(req.Pane)
		if rerr != nil || p == nil {
			m.mu.RUnlock()
			if rerr == nil {
				rerr = errors.New("pane not found")
			}
			return group.Member{}, rerr
		}
		agentID := config.NativeAgentID
		displayName := "Dodo"
		var bound groupTerminalBinding
		switch p.Kind {
		case PaneAgent:
		case PaneTerminal:
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || t.ActiveSession() == nil {
				m.mu.RUnlock()
				return group.Member{}, errors.New("cannot attach an unidentified or exited terminal")
			}
			bound.session = t.ActiveSession()
			bound.uid = p.UID
			if ext := p.ExternalAgentStatus(); ext != nil {
				bound.sessionID = ext.SessionID
			}
		default:
			m.mu.RUnlock()
			return group.Member{}, fmt.Errorf("cannot attach pane of kind %s to group", p.Kind)
		}
		paneUID := p.UID
		wsUID := ws.UID
		m.mu.RUnlock()
		if bound.session != nil {
			insp := bound.session.InspectForeground()
			if insp.Agent == "" || insp.InputProcessID() <= 0 {
				if m.backend.Target().OS == "windows" {
					return group.Member{}, errors.New(windowsGroupRequirement)
				}
				return group.Member{}, errors.New("no verified foreground agent in terminal")
			}
			agentID, displayName = insp.Agent, insp.AgentName
			bound.processID = insp.InputProcessID()
		}

		alias := strings.TrimSpace(req.Alias)
		if alias == "" {
			alias = group.SanitizeAlias(agentID)
		}
		mem, err := eng.Store().AddMember(group.Member{
			GroupID:       g.ID,
			Alias:         alias,
			AgentID:       agentID,
			DisplayName:   displayName,
			Role:          strings.TrimSpace(req.Role),
			Source:        group.SourceAttached,
			PaneUID:       paneUID,
			WorkspaceUID:  wsUID,
			WorktreeMode:  group.WorktreeShared,
			ManagedHidden: false,
			Admin:         req.Admin,
			SkipHistory:   req.SkipHistory,
		}, req.AutoSuffixAlias)
		if err != nil {
			return group.Member{}, err
		}
		if bound.session != nil {
			disp.bindTerminal(mem.ID, bound)
		}
		m.mu.RLock()
		_, attachedPane, _ := m.resolveTargetLocked(paneUID)
		m.mu.RUnlock()
		syncNativeGroupToolScope(eng.Store(), attachedPane)
		m.publishGroupEvent("group.member", g.ID, mem.Alias, "attached", mem.AgentID)
		return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
	}

	// Spawn mode.
	req.PrivilegeMode = groupLaunchPrivilege(agentID, req.PrivilegeMode)
	if agentID == "" {
		return group.Member{}, errors.New("agentId is required to spawn a group member")
	}
	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		alias = group.SanitizeAlias(agentID)
	}
	memberID := group.NewMemberID()
	displayName := terminal.AgentDisplayName(agentID)
	if agentID == config.NativeAgentID {
		displayName = "Dodo"
	}

	targetPane, wsUID, binding, err := m.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         memberID,
		alias:            alias,
		agentID:          agentID,
		providerOverride: req.ProviderOverride,
		modelOverride:    req.ModelOverride,
		reasoningEffort:  req.ReasoningEffort,
		privilegeMode:    req.PrivilegeMode,
		worktreeMode:     worktreeMode,
		managedHidden:    managedHidden,
		admin:            req.Admin,
	})
	if err != nil {
		return group.Member{}, err
	}

	mem, err := eng.Store().AddMember(group.Member{
		ID:               memberID,
		GroupID:          g.ID,
		Alias:            alias,
		AgentID:          agentID,
		DisplayName:      displayName,
		Role:             strings.TrimSpace(req.Role),
		Source:           group.SourceSpawned,
		PaneUID:          targetPane.UID,
		WorkspaceUID:     wsUID,
		WorktreeMode:     worktreeMode,
		ManagedHidden:    managedHidden,
		ProviderOverride: strings.TrimSpace(req.ProviderOverride),
		ModelOverride:    strings.TrimSpace(req.ModelOverride),
		ReasoningEffort:  req.ReasoningEffort,
		PrivilegeMode:    req.PrivilegeMode,
		Admin:            req.Admin,
		SkipHistory:      req.SkipHistory,
	}, req.AutoSuffixAlias)
	if err != nil {
		if targetPane.Kind == PaneTerminal || targetPane.Kind == PaneAgent {
			_ = m.ClosePane(targetPane.ID)
		}
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), disp, mem, targetPane)
	if binding != nil {
		disp.bindTerminal(mem.ID, *binding)
	}
	if mem.Alias != alias {
		m.mu.Lock()
		targetPane.CustomTitle = mem.Alias
		m.mu.Unlock()
	}
	m.publishGroupEvent("group.member", g.ID, mem.Alias, "spawned", mem.AgentID)
	return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
}
