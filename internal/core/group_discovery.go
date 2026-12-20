package core

import (
	"context"
	"errors"
	"fmt"
	"os"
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

// GroupSummary returns display label and aggregate badge status for a PaneGroup.
func (m *WorkspaceManager) GroupSummary(groupID string) (name string, memberCount int, status string) {
	m.groups.mu.Lock()
	eng := m.groups.engine
	m.groups.mu.Unlock()
	if eng == nil {
		return "Group", 0, ""
	}
	var g group.Group
	var err error
	if strings.TrimSpace(groupID) != "" {
		g, err = eng.Store().GetGroup(groupID)
	} else {
		g, err = eng.Store().EnsureDefaultGroup(0)
	}
	if err != nil {
		return "Group", 0, ""
	}
	members, _ := eng.Store().ListMembers(g.ID)
	active, _ := eng.Store().ActiveDispatches(g.ID)
	for _, d := range active {
		if d.Status == group.DispatchPermission {
			return "#" + g.Name, len(members), "permission"
		}
	}
	for _, d := range active {
		if d.Status == group.DispatchWorking || d.Status == group.DispatchDelivering || d.Status == group.DispatchQueued {
			return "#" + g.Name, len(members), "running"
		}
	}
	if g.LoopGuard.Paused {
		return "#" + g.Name, len(members), "paused"
	}
	return "#" + g.Name, len(members), "idle"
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
	if source != group.SourceSpawned && (req.ProviderOverride != "" || req.ModelOverride != "" || req.ReasoningEffort != "") {
		return group.Member{}, errors.New("only new agents accept launch settings")
	}
	args, err := groupLaunchArgs(agentID, req.ModelOverride, req.ReasoningEffort)
	if err != nil {
		return group.Member{}, err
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
		}, req.AutoSuffixAlias)
		if err != nil {
			return group.Member{}, err
		}
		if bound.session != nil {
			disp.bindTerminal(mem.ID, bound)
		}
		m.publishGroupEvent("group.member", g.ID, mem.Alias, "attached", mem.AgentID)
		return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
	}

	// Spawn mode.
	if agentID == "" {
		return group.Member{}, errors.New("agentId is required to spawn a group member")
	}
	alias := strings.TrimSpace(req.Alias)
	if alias == "" {
		alias = group.SanitizeAlias(agentID)
	}
	memberID := group.NewMemberID()
	paneUID := NewEntityUID(UIDPrefixPane)
	displayName := terminal.AgentDisplayName(agentID)
	if agentID == config.NativeAgentID {
		displayName = "Dodo"
	}

	var binPath string
	if agentID != config.NativeAgentID {
		m.mu.RLock()
		resolver := m.backend.ToolResolver()
		m.mu.RUnlock()
		if resolver == nil {
			return group.Member{}, errors.New("tool resolver unavailable")
		}
		launch := toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: agentID}, DisallowBatch: true}
		if names := config.HarnessBinaries(agentID); len(names) > 0 {
			launch.Primary.Command = names[0]
			for _, name := range names[1:] {
				launch.Fallbacks = append(launch.Fallbacks, toolpath.Candidate{Command: name})
			}
		}
		res, err := resolver.Resolve(launch)
		if err != nil || !filepath.IsAbs(res.Path) {
			if err != nil {
				return group.Member{}, fmt.Errorf("%s executable not found: %w", agentID, err)
			}
			return group.Member{}, fmt.Errorf("%s executable not found", agentID)
		}
		binPath = res.Path
		if m.backend.Target().OS == "windows" && !windowsAgentExecutable(binPath, agentID) {
			return group.Member{}, errors.New(windowsGroupRequirement)
		}
	}

	// Determine target workspace (optionally creating an isolated worktree).
	var ws *Workspace
	m.mu.RLock()
	root := m.root
	if g.WorkspaceID > 0 {
		ws = m.workspaceByIDLocked(g.WorkspaceID)
	}
	if ws == nil {
		ws = m.activeWorkspaceLocked()
	}
	if ws != nil {
		root = ws.Root
	}
	m.mu.RUnlock()

	if worktreeMode == group.WorktreeIsolated {
		head, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", "HEAD").Output()
		if err != nil {
			return group.Member{}, fmt.Errorf("cannot resolve git HEAD for worktree isolation: %w", err)
		}
		wtName := "grp-" + g.Name + "-" + alias
		wtWS, _, err := m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        wtName,
			BaseRef:     strings.TrimSpace(string(head)),
			InitialKind: PaneDiff,
			WaitSetup:   true,
		})
		if err != nil {
			return group.Member{}, err
		}
		ws = wtWS
	}
	if ws == nil {
		return group.Member{}, errors.New("workspace unavailable")
	}

	env := []string{
		"DODO_GROUP_ID=" + g.ID,
		"DODO_GROUP_NAME=" + g.Name,
		"DODO_GROUP_MEMBER=" + memberID,
		"DODO_GROUP_ALIAS=" + alias,
	}
	opts := terminalSpawnOpts{
		Title:     alias,
		ExtraEnv:  env,
		PresetUID: paneUID,
	}
	kind := PaneAgent
	var starts []terminalStart
	if agentID != config.NativeAgentID {
		kind = PaneTerminal
		opts.program = binPath
		opts.programArgs = args
		opts.startQueue = &starts
		if req.ModelOverride != "" && agentID == "opencode" {
			opts.programArgs = openCodeInteractiveArgs(ctx, binPath, args)
		}
		if req.ModelOverride != "" && agentID == "goose" {
			opts.ExtraEnv = append(opts.ExtraEnv, "GOOSE_MODEL="+req.ModelOverride)
		}
		if agentID == "droid" && (req.ModelOverride != "" || req.ReasoningEffort != "") {
			path, err := droidGroupSettings(req.ModelOverride, req.ReasoningEffort)
			if err != nil {
				return group.Member{}, err
			}
			opts.programArgs = []string{"--settings", path}
			opts.cleanupProgram = func() { _ = os.Remove(path) }
			defer func() {
				if len(starts) == 0 {
					opts.cleanupProgram()
				}
			}()
		}
	}

	m.mu.Lock()
	targetWS := m.workspaceByIDLocked(ws.ID)
	if targetWS == nil {
		m.mu.Unlock()
		return group.Member{}, errors.New("workspace closed during member spawn")
	}
	wsUID := targetWS.UID
	var targetPane *Pane
	if managedHidden && targetWS.WorkspaceTab != nil {
		targetPane = m.newPaneWithOptsLocked(targetWS, targetWS.WorkspaceTab, kind, opts)
		targetWS.WorkspaceTab.Hidden = append(targetWS.WorkspaceTab.Hidden, &HiddenPane{
			PaneID: targetPane.ID, Kind: targetPane.Kind, GroupManaged: true,
			Axis:  SplitHorizontal,
			Ratio: 0.5,
		})
	} else {
		m.mu.Unlock()
		targetPane, _ = m.newTabIn(targetWS.ID, kind, false, opts)
		m.mu.Lock()
	}
	m.mu.Unlock()

	if targetPane == nil {
		return group.Member{}, errors.New("failed to create member pane")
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
				return group.Member{}, errors.Join(fmt.Errorf("start %s: %w", agentID, startErr), m.ClosePane(targetPane.ID))
			}
		}
	} else if req.ModelOverride != "" || req.ReasoningEffort != "" {
		if targetPane.Agent == nil {
			err = errors.New("native agent unavailable")
		} else {
			if req.ModelOverride != "" {
				err = targetPane.Agent.SetNativeProviderModel(req.ProviderOverride, req.ModelOverride)
			}
			if err == nil && req.ReasoningEffort != "" {
				err = targetPane.Agent.SetReasoningEffort(req.ReasoningEffort)
			}
		}
		if err != nil {
			return group.Member{}, errors.Join(fmt.Errorf("set group member model: %w", err), m.ClosePane(targetPane.ID))
		}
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
	}, req.AutoSuffixAlias)
	if err != nil {
		if kind == PaneTerminal || kind == PaneAgent {
			_ = m.ClosePane(targetPane.ID)
		}
		return group.Member{}, err
	}
	if kind == PaneTerminal {
		m.mu.RLock()
		sess := targetPane.ActiveTerminal().ActiveSession()
		m.mu.RUnlock()
		disp.bindTerminal(mem.ID, groupTerminalBinding{uid: mem.PaneUID, session: sess})
	}
	if mem.Alias != alias {
		m.mu.Lock()
		targetPane.CustomTitle = mem.Alias
		m.mu.Unlock()
	}
	m.publishGroupEvent("group.member", g.ID, mem.Alias, "spawned", mem.AgentID)
	return m.enrichMembers(g.ID, []group.Member{mem})[0], nil
}

// RemoveGroupMember removes alias from groupRef, cancels active dispatches,
// and closes the backing pane ONLY when source=="spawned" and closePane==true.
func (m *WorkspaceManager) RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error) {
	return m.removeGroupMember(groupRef, alias, "", closePane)
}

func (m *WorkspaceManager) RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error) {
	if id == "" {
		return group.Member{}, group.ErrMemberNotFound
	}
	return m.removeGroupMember(groupRef, "", id, closePane)
}

func (m *WorkspaceManager) removeGroupMember(groupRef, alias, id string, closePane bool) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	var stopped group.StopResult
	if id != "" {
		stopped, err = eng.RemoveMemberByID(groupRef, id)
	} else {
		stopped, err = eng.Stop(groupRef, "", alias, true)
	}
	if err != nil {
		return group.Member{}, err
	}
	disp.stopOwned(stopped)
	mem := stopped.Member
	disp.bindTerminal(mem.ID, groupTerminalBinding{})
	if mem.Source == group.SourceSpawned && closePane && mem.PaneUID != "" {
		m.mu.RLock()
		_, p, rerr := m.resolveTargetLocked(mem.PaneUID)
		paneID := 0
		if rerr == nil && p != nil {
			paneID = p.ID
		}
		m.mu.RUnlock()
		if paneID > 0 {
			_ = m.ClosePane(paneID)
		}
	}
	m.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "removed", mem.AgentID)
	return mem, nil
}
