package core

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/config"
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

func (s *GroupService) groupDBPath() string {
	m := s.mgr
	path := m.Inbox().Path()
	if path == "" {
		path = inbox.DefaultPath("", m.root)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "groups", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

func (s *GroupService) groupEngine() (*group.Engine, *groupDispatcher, error) {
	if s == nil || s.mgr == nil {
		return nil, nil, errGroupServiceUnavailable
	}
	m := s.mgr
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if m.closed.Load() || s.state.closed {
		return nil, nil, errors.New("workspace closed")
	}
	if s.state.engine != nil {
		return s.state.engine, s.state.dispatcher, nil
	}
	store, err := group.Open(s.groupDBPath())
	if err != nil {
		return nil, nil, err
	}
	procInsp := s.procInspector
	if procInsp == nil {
		procInsp = m.procInspector
	}
	if err := store.RecoverWithLiveness(procInsp.Alive); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	disp := newGroupDispatcher(s)
	eng := group.NewEngine(store, disp)
	disp.engine = eng
	disp.start()
	s.state.engine = eng
	s.state.dispatcher = disp
	return eng, disp, nil
}

func (s *GroupService) closeGroups() {
	if s == nil {
		return
	}
	s.state.mu.Lock()
	s.state.closed = true
	disp := s.state.dispatcher
	eng := s.state.engine
	s.state.dispatcher = nil
	s.state.engine = nil
	s.state.mu.Unlock()
	if disp != nil {
		disp.stop()
	}
	if eng != nil {
		_ = eng.Store().Close()
	}
}

// BindGroupPane safely updates a PaneGroup's bound group ID and display title under m.mu.
func (s *GroupService) BindGroupPane(paneID int, groupID, title string) bool {
	if s == nil || s.mgr == nil || paneID <= 0 {
		return false
	}
	m := s.mgr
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
func (s *GroupService) GroupPaneID(paneID int) string {
	if s == nil || s.mgr == nil || paneID <= 0 {
		return ""
	}
	m := s.mgr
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
func (s *GroupService) GroupSessionOwnerID(paneID int) string {
	if s == nil || s.mgr == nil || paneID <= 0 {
		return ""
	}
	m := s.mgr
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
func (s *GroupService) EnsureDefaultGroup() (group.Group, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	m := s.mgr
	wsID := 0
	m.mu.RLock()
	if ws := m.activeWorkspaceLocked(); ws != nil {
		wsID = ws.ID
	}
	m.mu.RUnlock()
	return eng.Store().EnsureDefaultGroup(wsID)
}

// ListGroups returns all non-archived groups.
func (s *GroupService) ListGroups() ([]group.Group, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroups()
}

// GroupMembers resolves live member state for all clients.
func (s *GroupService) GroupMembers(ref string) ([]group.Member, error) {
	eng, err := s.engine()
	if err != nil {
		return nil, err
	}
	members, err := eng.Store().ListMembers(ref)
	if err != nil {
		return nil, err
	}
	return s.enrichMembers(ref, members), nil
}

// enrichMembers populates live runtime telemetry fields on each member.
// Must NOT be called while holding WorkspaceManager.mu.
func (s *GroupService) enrichMembers(groupID string, members []group.Member) []group.Member {
	if len(members) == 0 || s == nil || s.mgr == nil {
		return members
	}
	m := s.mgr
	s.state.mu.Lock()
	eng, dispatcher := s.state.engine, s.state.dispatcher
	s.state.mu.Unlock()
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
		ws, p, err := m.mux().resolveTargetLocked(mem.PaneUID)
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
			as := p.Agent.Summary()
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
func (s *GroupService) ListGroupCandidates(groupRef string) ([]group.AgentCandidate, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return nil, err
	}
	m := s.mgr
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
			return m.cmdRunner.LookPath(name)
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
					_, p, err := m.mux().resolveTargetLocked(c.PaneUID)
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
