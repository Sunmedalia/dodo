package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/config"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/toolpath"
)

type groupSpawnSpec struct {
	group            group.Group
	memberID         string
	alias            string
	agentID          string
	providerOverride string
	modelOverride    string
	reasoningEffort  string
	privilegeMode    string
	worktreeMode     string
	workspaceUID     string
	managedHidden    bool
	admin            bool
}

func (s *GroupService) spawnGroupMemberPane(ctx context.Context, spec groupSpawnSpec) (*Pane, string, *groupTerminalBinding, error) {
	m := s.mgr
	agentID := strings.ToLower(strings.TrimSpace(spec.agentID))
	if agentID == "" {
		return nil, "", nil, errors.New("agentId is required to spawn a group member")
	}
	providerOverride := strings.TrimSpace(spec.providerOverride)
	modelOverride := strings.TrimSpace(spec.modelOverride)
	reasoningEffort := strings.TrimSpace(spec.reasoningEffort)
	args, err := groupLaunchArgs(agentID, modelOverride, reasoningEffort)
	if err != nil {
		return nil, "", nil, err
	}
	if err := validateGroupPrivilege(agentID, spec.privilegeMode); err != nil {
		return nil, "", nil, err
	}

	if providerOverride != "" || (agentID == config.NativeAgentID && modelOverride != "") {
		if agentID != config.NativeAgentID || providerOverride == "" || modelOverride == "" {
			return nil, "", nil, errors.New("a model override requires a new Dodo agent and provider/model")
		}
		m.mu.RLock()
		provider, available := m.cfg.NativeAgent.EffectiveProviderConfig(providerOverride)
		model, found := m.cfg.NativeAgent.FindModel(providerOverride, modelOverride)
		m.mu.RUnlock()
		if !available || provider.Disabled || !found || model.Disabled {
			return nil, "", nil, fmt.Errorf("unavailable provider or model %s/%s", providerOverride, modelOverride)
		}
		modelOverride = model.ID
	}

	var binPath string
	var extEnv []string
	if agentID != config.NativeAgentID {
		m.mu.RLock()
		resolver := m.backend.ToolResolver()
		m.mu.RUnlock()
		if resolver == nil {
			return nil, "", nil, errors.New("tool resolver unavailable")
		}
		if ext, ok := m.AgentBackendFor(agentID).(ExternalLaunchBackend); ok {
			spec, lErr := ext.ResolveLaunch(ctx, toolResolverAdapter{r: resolver}, "", modelOverride, reasoningEffort, nil)
			if lErr != nil {
				return nil, "", nil, lErr
			}
			if !filepath.IsAbs(spec.Binary) {
				return nil, "", nil, fmt.Errorf("%s executable not found", agentID)
			}
			binPath = spec.Binary
			if len(spec.Args) > 0 {
				args = spec.Args
			}
			if len(spec.Env) > 0 {
				extEnv = append(extEnv, spec.Env...)
			}
		} else {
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
					return nil, "", nil, fmt.Errorf("%s executable not found: %w", agentID, err)
				}
				return nil, "", nil, fmt.Errorf("%s executable not found", agentID)
			}
			binPath = res.Path
		}
		if m.backend.Target().OS == "windows" && !windowsAgentExecutable(binPath, agentID) {
			return nil, "", nil, errors.New(windowsGroupRequirement)
		}
	}

	g := spec.group
	alias := spec.alias
	var ws *Workspace
	// An alias can be renamed or auto-suffixed after spawn. Only the member
	// ID is stable and unique across new members and daemon restarts.
	wtName := "grp-" + spec.memberID
	m.mu.RLock()
	root := m.root
	if spec.workspaceUID != "" {
		for _, cand := range m.workspaces {
			if cand != nil && cand.UID == spec.workspaceUID {
				ws = cand
				break
			}
		}
	}
	if ws == nil && spec.worktreeMode != group.WorktreeIsolated {
		if g.WorkspaceID > 0 {
			ws = m.workspaceByIDLocked(g.WorkspaceID)
		}
		if ws == nil {
			ws = m.activeWorkspaceLocked()
		}
	}
	if ws != nil {
		root = ws.Root
	}
	m.mu.RUnlock()

	if ws == nil && spec.worktreeMode == group.WorktreeIsolated {
		// Only reopen a registered checkout of this repository. A directory
		// with a matching name alone does not establish worktree ownership.
		// Checking even when spec.workspaceUID is empty allows switching a
		// member worktree -> shared -> worktree without hitting ErrWorktreeExists.
		trees, err := gitservice.ListWorktrees(ctx, root)
		if err != nil {
			return nil, "", nil, err
		}
		slug := gitservice.SanitizeWorktreeSlug(wtName)
		// Git reports physical paths even when the project was opened via a symlink.
		physicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, "", nil, err
		}
		path := filepath.Join(physicalRoot, ".worktrees", slug)
		for _, tree := range trees {
			if tree.IsMain || tree.Prunable || !sameLocalPath(tree.Path, path) {
				continue
			}
			m.mu.Lock()
			for _, cand := range m.workspaces {
				if cand != nil && cand.IsWorktree && sameLocalPath(cand.Root, path) {
					ws = cand
					break
				}
			}
			if ws == nil {
				ws, _ = m.newWorkspaceLocked(slug, path, true, tree.Branch, "", PaneDiff)
				m.workspaces = append(m.workspaces, ws)
			}
			m.mu.Unlock()
			break
		}
	}

	if ws == nil && spec.worktreeMode == group.WorktreeIsolated {
		head, err := m.cmdRunner.Output(ctx, "", "git", "-C", root, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return nil, "", nil, fmt.Errorf("cannot resolve git HEAD for worktree isolation: %w", err)
		}
		wtWS, _, err := m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        wtName,
			BaseRef:     strings.TrimSpace(string(head)),
			InitialKind: PaneDiff,
			WaitSetup:   true,
		})
		if err != nil {
			return nil, "", nil, err
		}
		ws = wtWS
	}
	if ws == nil {
		return nil, "", nil, errors.New("workspace unavailable")
	}

	paneUID := NewEntityUID(UIDPrefixPane)
	env := []string{
		"DODO_GROUP_ID=" + g.ID,
		"DODO_GROUP_NAME=" + g.Name,
		"DODO_GROUP_MEMBER=" + spec.memberID,
		"DODO_GROUP_ALIAS=" + alias,
	}
	if len(extEnv) > 0 {
		env = append(env, extEnv...)
	}
	opts := terminalSpawnOpts{
		Title:     alias,
		ExtraEnv:  env,
		PresetUID: paneUID,
	}
	kind := PaneAgent
	var starts []terminalStart
	var binding *groupTerminalBinding
	if agentID != config.NativeAgentID {
		kind = PaneTerminal
		opts.program = binPath
		opts.programArgs = args
		opts.startQueue = &starts
		warning := configureGroupLaunch(ctx, &opts, agentID, spec.privilegeMode, ws.Root, modelOverride)
		if err := ctx.Err(); err != nil {
			return nil, "", nil, err
		}
		binding = &groupTerminalBinding{uid: paneUID, launchWarning: warning}
		if spec.privilegeMode == "full" {
			binding.approvalTimeout = groupApprovalTimeout
		}
		if modelOverride != "" && agentID == "goose" {
			opts.ExtraEnv = append(opts.ExtraEnv, "GOOSE_MODEL="+modelOverride)
		}
		if agentID == "droid" && (modelOverride != "" || reasoningEffort != "") {
			path, err := droidGroupSettings(modelOverride, reasoningEffort)
			if err != nil {
				return nil, "", nil, err
			}
			opts.programArgs = append(opts.programArgs, "--settings", path)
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
		return nil, "", nil, errors.New("workspace closed during member spawn")
	}
	wsUID := targetWS.UID
	var targetPane *Pane
	if spec.managedHidden && targetWS.WorkspaceTab != nil {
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
		return nil, "", nil, errors.New("failed to create member pane")
	}
	m.mu.Lock()
	targetPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	if kind == PaneAgent && targetPane.Agent != nil {
		_, _, isW := targetPane.Agent.ToolScope()
		targetPane.Agent.ConfigureToolScope(true, spec.admin, isW)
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
				return nil, "", nil, errors.Join(fmt.Errorf("start %s: %w", agentID, startErr), m.ClosePane(targetPane.ID))
			}
		}
		m.mu.RLock()
		if tab := targetPane.ActiveTerminal(); tab != nil {
			binding.session = tab.ActiveSession()
		}
		m.mu.RUnlock()
	} else if modelOverride != "" || reasoningEffort != "" || spec.privilegeMode == "full" {
		if targetPane.Agent == nil {
			err = errors.New("native agent unavailable")
		} else {
			if modelOverride != "" {
				err = targetPane.Agent.SetNativeProviderModel(providerOverride, modelOverride)
			}
			if err == nil && reasoningEffort != "" {
				err = targetPane.Agent.SetReasoningEffort(reasoningEffort)
			}
			if err == nil && spec.privilegeMode == "full" {
				err = targetPane.Agent.SetMode("bypass")
			}
		}
		if err != nil {
			return nil, "", nil, errors.Join(fmt.Errorf("set group member model: %w", err), m.ClosePane(targetPane.ID))
		}
	}
	return targetPane, wsUID, binding, nil
}

func syncNativeGroupToolScope(store *group.Store, pane *Pane) {
	if store == nil || pane == nil || pane.Kind != PaneAgent || pane.Agent == nil {
		return
	}
	members, err := store.FindMembersByPaneUID(pane.UID)
	if err != nil {
		return
	}
	isMember := len(members) > 0
	isAdmin := false
	for _, mem := range members {
		if mem.Admin {
			isAdmin = true
			break
		}
	}
	_, _, isWorker := pane.Agent.ToolScope()
	pane.Agent.ConfigureToolScope(isMember, isAdmin, isWorker)
}

// A group-created native agent owns its session. Attached agents may have
// private conversations outside the group, so their sessions are never copied.
func bindGroupSession(store *group.Store, disp *groupDispatcher, mem group.Member, pane *Pane) {
	if pane.Kind != PaneAgent || pane.Agent == nil || mem.Source != group.SourceSpawned {
		return
	}
	syncNativeGroupToolScope(store, pane)
	id, uid := mem.ID, mem.PaneUID
	a := pane.Agent
	a.mu.Lock()
	a.onNewGroupSession = func(sessionID string) {
		_ = store.SaveNativeSession(id, uid, sessionID)
		if sessionID == "" && disp != nil {
			disp.clearMemberSession(id)
		}
	}
	a.onGroupCompact = func() {
		if disp != nil {
			disp.clearMemberSession(id)
		}
	}
	a.mu.Unlock()
}

func (s *GroupService) bindRestoredGroupSessions(panes []*Pane) error {
	if len(panes) == 0 || s == nil || s.mgr == nil {
		return nil
	}
	m := s.mgr
	// Workbench restore also runs for projects that have never used groups.
	if _, err := os.Stat(s.groupDBPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	eng, disp, err := s.groupEngine()
	if err != nil {
		return err
	}
	store := eng.Store()
	for _, p := range panes {
		members, err := store.FindMembersByPaneUID(p.UID)
		if err != nil {
			return err
		}
		for _, mem := range members {
			if mem.Source == group.SourceSpawned && (p.Kind == PaneTerminal || p.Kind == PaneAgent) {
				m.mu.Lock()
				p.OwnerGroupID = mem.GroupID
				// Older snapshots omitted the group marker. Recover it only
				// for hidden panes spawned in the background by this group.
				if mem.ManagedHidden {
					if i := p.tab.hiddenIndex(p.ID); i >= 0 {
						p.tab.Hidden[i].GroupManaged = true
					}
				}
				m.mu.Unlock()
			}
			bindGroupSession(store, disp, mem, p)
		}
		if len(members) > 0 {
			syncNativeGroupToolScope(store, p)
		}
	}
	return nil
}
