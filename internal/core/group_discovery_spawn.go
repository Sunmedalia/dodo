package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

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

func (m *WorkspaceManager) spawnGroupMemberPane(ctx context.Context, spec groupSpawnSpec) (*Pane, string, *groupTerminalBinding, error) {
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
		targetPane, _ = m.newTabIn(targetWS.ID, kind, false, opts)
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

func (m *WorkspaceManager) bindRestoredGroupSessions(panes []*Pane) error {
	if len(panes) == 0 {
		return nil
	}
	// Workbench restore also runs for projects that have never used groups.
	if _, err := os.Stat(m.groupDBPath()); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	eng, disp, err := m.groupEngine()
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

// ReopenGroupMember launches a fresh pane for an offline group member using its
// saved configuration (agent, provider/model, reasoning effort, worktree mode).
func (m *WorkspaceManager) ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	norm := group.NormalizeAlias(memberRef)
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == strings.TrimSpace(memberRef) || group.NormalizeAlias(cand.Alias) == norm {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	disp.mu.Lock()
	if disp.reopening[mem.ID] {
		disp.mu.Unlock()
		return group.Member{}, errors.New("member is already reopening")
	}
	disp.reopening[mem.ID] = true
	disp.mu.Unlock()
	defer func() {
		disp.mu.Lock()
		delete(disp.reopening, mem.ID)
		disp.mu.Unlock()
	}()
	return m.reopenGroupMemberHeld(ctx, eng, disp, g.ID, mem.ID, forceHidden)
}

func sameLocalPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// reopenGroupMemberHeld reopens memberID while caller already holds disp.reopening[memberID].
func (m *WorkspaceManager) reopenGroupMemberHeld(ctx context.Context, eng *group.Engine, disp *groupDispatcher, groupID, memberID string, forceHidden *bool) (group.Member, error) {
	g, err := eng.Store().GetGroup(groupID)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == memberID {
			mem = cand
			found = true
			break
		}
	}
	if !found {
		return group.Member{}, group.ErrMemberNotFound
	}

	enriched := m.enrichMembers(g.ID, []group.Member{mem})[0]
	if enriched.Status != "offline" && enriched.PaneRef != "" {
		return enriched, nil
	}

	oldPaneID := 0
	if mem.PaneUID != "" {
		m.mu.RLock()
		if _, p, rerr := m.resolveTargetLocked(mem.PaneUID); rerr == nil && p != nil && p.Kind == PaneTerminal && mem.Source == group.SourceSpawned {
			t := p.ActiveTerminal()
			if t == nil || t.IsExited() || t.ActiveSession() == nil {
				oldPaneID = p.ID
			}
		}
		m.mu.RUnlock()
	}

	memory, err := eng.Store().MemberMemory(mem.ID)
	if err != nil {
		return group.Member{}, err
	}
	// Adopt the new default on the next managed launch, never on attach.
	if mem.Source == group.SourceSpawned {
		mem.PrivilegeMode = groupLaunchPrivilege(mem.AgentID, mem.PrivilegeMode)
	} else if len(config.GroupPrivilegeModes(mem.AgentID)) > 0 {
		mem.PrivilegeMode = "default"
	}
	managedHidden := mem.ManagedHidden
	if forceHidden != nil {
		managedHidden = *forceHidden
	}
	targetPane, wsUID, binding, err := m.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         mem.ID,
		alias:            mem.Alias,
		agentID:          mem.AgentID,
		providerOverride: mem.ProviderOverride,
		modelOverride:    mem.ModelOverride,
		reasoningEffort:  mem.ReasoningEffort,
		privilegeMode:    mem.PrivilegeMode,
		worktreeMode:     mem.WorktreeMode,
		workspaceUID:     mem.WorkspaceUID,
		managedHidden:    managedHidden,
		admin:            mem.Admin,
	})
	if err != nil {
		return group.Member{}, err
	}

	// Resume only this member's exact session in the target workspace. A
	// missing session or unavailable provider falls back to group context.
	resumed := false
	if mem.Source == group.SourceSpawned && targetPane.Agent != nil && memory.NativeSession != "" {
		resumed = targetPane.Agent.ResumeSession(memory.NativeSession) == nil
	}
	if resumed && mem.ReasoningEffort != "" {
		_ = targetPane.Agent.SetReasoningEffort(mem.ReasoningEffort)
	}
	if resumed && mem.PrivilegeMode == "full" {
		_ = targetPane.Agent.SetMode("bypass")
	}
	updated, err := eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
		if target.ID != mem.ID {
			return group.ErrMemberNotFound
		}
		// A close may have cleared the old UID. Never overwrite a newer binding.
		if target.PaneUID != "" && target.PaneUID != mem.PaneUID {
			return errors.New("member pane changed while reopening")
		}
		if !resumed {
			// Reuse normal policy-aware context selection on the next dispatch.
			// Never submit a synthetic turn or replay old commands on reopen.
			target.LastSeenSeq = min(target.LastSeenSeq, memory.JoinedSeq)
		}
		target.PaneUID = targetPane.UID
		target.WorkspaceUID = wsUID
		target.Source = group.SourceSpawned
		target.ManagedHidden = managedHidden
		target.PrivilegeMode = mem.PrivilegeMode
		return nil
	})
	if err != nil {
		_ = m.ClosePane(targetPane.ID)
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), disp, updated, targetPane)
	if binding != nil {
		disp.bindTerminal(updated.ID, *binding)
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID && m.CanClosePane(oldPaneID) {
		_ = m.ClosePane(oldPaneID)
	}
	m.publishGroupEvent("group.member", g.ID, updated.Alias, "reopened", updated.AgentID)
	result := m.enrichMembers(g.ID, []group.Member{updated})[0]
	result.SessionResumed = resumed
	return result, nil
}

// selectGroupMembers resolves all targets before any pane changes. Only an
// omitted target list means everyone, never an explicitly empty selection.
func selectGroupMembers(members []group.Member, targets []string) ([]group.Member, error) {
	if len(targets) == 0 {
		return members, nil
	}
	byAlias := make(map[string]int, len(members))
	byID := make(map[string]int, len(members))
	for i, mem := range members {
		byAlias[group.NormalizeAlias(mem.Alias)] = i
		byID[mem.ID] = i
	}
	var selected []group.Member
	seen := make(map[int]bool)
	for _, target := range targets {
		for _, raw := range strings.Split(target, ",") {
			ref := strings.TrimSpace(raw)
			if ref == "" {
				continue
			}
			idx, ok := byID[ref]
			if !ok {
				idx, ok = byAlias[group.NormalizeAlias(ref)]
			}
			if !ok {
				return nil, fmt.Errorf("%w: %s", group.ErrMemberNotFound, ref)
			}
			if !seen[idx] {
				selected = append(selected, members[idx])
				seen[idx] = true
			}
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("%w: empty member list", group.ErrMemberNotFound)
	}
	return selected, nil
}

// WakeGroupMembers reopens offline group members concurrently (bounded worker pool).
// When aliases is empty, all offline members are targeted.
func (m *WorkspaceManager) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error) {
	if err := ctx.Err(); err != nil {
		return group.WakeResult{}, err
	}
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.WakeResult{}, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return group.WakeResult{}, err
	}
	if g.Archived {
		return group.WakeResult{}, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.WakeResult{}, err
	}
	selected, err := selectGroupMembers(members, aliases)
	if err != nil {
		return group.WakeResult{}, err
	}
	selected = m.enrichMembers(g.ID, selected)

	res := group.WakeResult{GroupID: g.ID}
	var offline []group.Member
	for _, mem := range selected {
		if mem.Status != "offline" && mem.PaneRef != "" {
			res.AlreadyOnline++
			continue
		}
		offline = append(offline, mem)
	}
	if len(offline) == 0 {
		return res, nil
	}

	type wakeOutcome struct {
		woken         bool
		alreadyWaking bool
		member        group.Member
		err           error
	}
	outcomes := make([]wakeOutcome, len(offline))
	workers := max(1, min(4, len(offline)))
	jobs := make(chan int, len(offline))
	for i := range offline {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					outcomes[idx] = wakeOutcome{err: err}
					continue
				}
				mem := offline[idx]
				disp.mu.Lock()
				if disp.reopening[mem.ID] {
					disp.mu.Unlock()
					outcomes[idx] = wakeOutcome{alreadyWaking: true}
					continue
				}
				disp.reopening[mem.ID] = true
				disp.mu.Unlock()

				reopened, rerr := func() (group.Member, error) {
					defer func() {
						disp.mu.Lock()
						delete(disp.reopening, mem.ID)
						disp.mu.Unlock()
					}()
					return m.reopenGroupMemberHeld(ctx, eng, disp, g.ID, mem.ID, forceHidden)
				}()
				if rerr != nil {
					outcomes[idx] = wakeOutcome{err: rerr}
				} else {
					outcomes[idx] = wakeOutcome{woken: true, member: reopened}
				}
			}
		}()
	}
	wg.Wait()

	for i, out := range outcomes {
		switch {
		case out.alreadyWaking:
			res.AlreadyWaking++
		case out.woken:
			res.Woken = append(res.Woken, out.member)
			if out.member.SessionResumed {
				res.ResumedCount++
			}
		case out.err != nil:
			res.Failed = append(res.Failed, group.WakeMemberFailure{
				MemberID: offline[i].ID,
				Alias:    offline[i].Alias,
				Error:    out.err.Error(),
			})
		}
	}
	if len(res.Woken) > 0 {
		m.publishGroupEvent("group.updated", g.ID, "", "woke", fmt.Sprintf("%d", len(res.Woken)))
	}
	return res, nil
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
	if mem.Source == group.SourceSpawned && mem.PaneUID != "" {
		if closePane {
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
		} else {
			m.mu.Lock()
			if _, p, rerr := m.resolveTargetLocked(mem.PaneUID); rerr == nil && p != nil && p.OwnerGroupID == mem.GroupID {
				p.OwnerGroupID = ""
			}
			m.mu.Unlock()
		}
	}
	if !closePane && mem.PaneUID != "" {
		m.mu.RLock()
		_, p, rerr := m.resolveTargetLocked(mem.PaneUID)
		m.mu.RUnlock()
		if rerr == nil && p != nil {
			syncNativeGroupToolScope(eng.Store(), p)
		}
	}
	disp.clearMemberSession(mem.ID)
	m.publishGroupEvent("group.member", mem.GroupID, mem.Alias, "removed", mem.AgentID)
	return mem, nil
}
