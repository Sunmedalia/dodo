package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/config"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// ListGroupsWithOptions returns groups, optionally including archived groups.
func (s *GroupService) ListGroupsWithOptions(includeArchived bool) ([]group.Group, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroupsWithOptions(includeArchived)
}

// ListLoadedGroups lists groups only if the group engine is already initialized,
// avoiding lazy SQLite creation when groups have not been used in this session.
func (s *GroupService) ListLoadedGroups(includeArchived bool) ([]group.Group, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	s.state.mu.Lock()
	eng := s.state.engine
	s.state.mu.Unlock()
	if eng == nil {
		return nil, false, nil
	}
	groups, err := eng.Store().ListGroupsWithOptions(includeArchived)
	return groups, true, err
}

// ArchiveGroup marks groupRef archived first (blocking new dispatches) and then
// cancels any active dispatches for that group.
func (s *GroupService) ArchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, true)
	if err != nil {
		return group.Group{}, err
	}
	_, stopErr := s.StopGroupDispatches(g.ID, "")
	s.publishGroupEvent("group.updated", g.ID, "", "archived", g.Name)
	return g, stopErr
}

// UnarchiveGroup restores an archived group to the active list.
func (s *GroupService) UnarchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := s.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, false)
	if err != nil {
		return group.Group{}, err
	}
	s.publishGroupEvent("group.updated", g.ID, "", "unarchived", g.Name)
	return g, nil
}

func normalizeWorktreeMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", group.WorktreeShared:
		return group.WorktreeShared, nil
	case group.WorktreeIsolated, "new":
		return group.WorktreeIsolated, nil
	default:
		return "", fmt.Errorf("invalid worktree mode %q (use shared or worktree)", raw)
	}
}

func (s *GroupService) validateSpawnLaunchConfig(agentID, providerOverride, modelOverride, effort string) (string, string, string, error) {
	m := s.mgr
	agentID = strings.ToLower(strings.TrimSpace(agentID))
	prov := strings.TrimSpace(providerOverride)
	model := strings.TrimSpace(modelOverride)
	eff := strings.TrimSpace(effort)

	if agentID == config.NativeAgentID && prov == "" && strings.Contains(model, "/") {
		p, mdl, _ := strings.Cut(model, "/")
		prov, model = strings.TrimSpace(p), strings.TrimSpace(mdl)
	}
	if _, err := groupLaunchArgs(agentID, model, eff); err != nil {
		return "", "", "", err
	}
	if prov != "" || (agentID == config.NativeAgentID && model != "") {
		if agentID != config.NativeAgentID || prov == "" || model == "" {
			return "", "", "", errors.New("a model override requires a Dodo agent and provider/model")
		}
		m.mu.RLock()
		provider, available := m.cfg.NativeAgent.EffectiveProviderConfig(prov)
		foundModel, found := m.cfg.NativeAgent.FindModel(prov, model)
		m.mu.RUnlock()
		if !available || provider.Disabled || !found || foundModel.Disabled {
			return "", "", "", fmt.Errorf("unavailable provider or model %s/%s", prov, model)
		}
		model = foundModel.ID
	}
	return prov, model, eff, nil
}

// UpdateGroupMember updates a member's metadata and (for spawned members) launch configuration
// while preserving the member's ID and group_member_memory entry.
// When req.Restart is true on a spawned member, its pane is restarted to apply the new configuration.
func (s *GroupService) UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	m := s.mgr
	g, err := eng.Store().GetGroup(req.Group)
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
	ref := strings.TrimSpace(req.Member)
	normRef := group.NormalizeAlias(ref)
	var memberID string
	for _, cand := range members {
		if cand.ID == ref || group.NormalizeAlias(cand.Alias) == normRef {
			memberID = cand.ID
			break
		}
	}
	if memberID == "" {
		return group.Member{}, group.ErrMemberNotFound
	}

	// Acquire the per-member reopening guard BEFORE reading authoritative state
	// so concurrent edits/reopens cannot operate on stale member snapshots.
	disp.mu.Lock()
	if disp.reopening[memberID] {
		disp.mu.Unlock()
		return group.Member{}, errors.New("member is already reopening")
	}
	disp.reopening[memberID] = true
	disp.mu.Unlock()
	defer func() {
		disp.mu.Lock()
		delete(disp.reopening, memberID)
		disp.mu.Unlock()
	}()

	g, err = eng.Store().GetGroup(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	if g.Archived {
		return group.Member{}, group.ErrGroupArchived
	}
	members, err = eng.Store().ListMembers(g.ID)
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

	// Reject launch overrides or restart on attached members.
	if mem.Source == group.SourceAttached {
		launchOverride := req.PrivilegeMode != nil
		if req.ProviderOverride != nil && strings.TrimSpace(*req.ProviderOverride) != "" {
			launchOverride = true
		}
		if req.ModelOverride != nil && strings.TrimSpace(*req.ModelOverride) != "" {
			launchOverride = true
		}
		if req.ReasoningEffort != nil && strings.TrimSpace(*req.ReasoningEffort) != "" {
			launchOverride = true
		}
		if req.WorktreeMode != nil {
			wt, werr := normalizeWorktreeMode(*req.WorktreeMode)
			if werr != nil {
				return group.Member{}, werr
			}
			if wt != mem.WorktreeMode {
				launchOverride = true
			}
		}
		if launchOverride {
			return group.Member{}, errors.New("attached members cannot override launch settings")
		}
		if req.Restart {
			return group.Member{}, errors.New("attached members cannot be restarted")
		}
	}

	newProv := mem.ProviderOverride
	newModel := mem.ModelOverride
	newEffort := mem.ReasoningEffort
	newPrivilege := mem.PrivilegeMode
	if req.Restart && mem.Source == group.SourceSpawned {
		newPrivilege = groupLaunchPrivilege(mem.AgentID, newPrivilege)
	}
	if req.PrivilegeMode != nil {
		newPrivilege = strings.TrimSpace(*req.PrivilegeMode)
		if newPrivilege == "" {
			return group.Member{}, fmt.Errorf("unsupported privilege mode %q for %s", *req.PrivilegeMode, mem.AgentID)
		}
		if err := validateGroupPrivilege(mem.AgentID, newPrivilege); err != nil {
			return group.Member{}, err
		}
	}
	newWorktree := mem.WorktreeMode

	if req.ProviderOverride != nil {
		newProv = strings.TrimSpace(*req.ProviderOverride)
	}
	if req.ModelOverride != nil {
		newModel = strings.TrimSpace(*req.ModelOverride)
	}
	if req.ReasoningEffort != nil {
		newEffort = strings.TrimSpace(*req.ReasoningEffort)
	}
	if req.WorktreeMode != nil {
		wt, werr := normalizeWorktreeMode(*req.WorktreeMode)
		if werr != nil {
			return group.Member{}, werr
		}
		newWorktree = wt
	}

	if mem.Source == group.SourceSpawned {
		if mem.AgentID == config.NativeAgentID && req.ProviderOverride == nil && req.ModelOverride != nil && strings.Contains(newModel, "/") {
			p, mdl, _ := strings.Cut(newModel, "/")
			p, mdl = strings.TrimSpace(p), strings.TrimSpace(mdl)
			if p == "" || mdl == "" {
				return group.Member{}, fmt.Errorf("invalid model override %q (expected provider/model)", newModel)
			}
			newProv, newModel = p, mdl
		}
		if newModel == "" && req.ModelOverride != nil && req.ProviderOverride == nil {
			newProv = ""
		}
		launchChanged := newProv != mem.ProviderOverride || newModel != mem.ModelOverride || newEffort != mem.ReasoningEffort
		if launchChanged || req.Restart {
			newProv, newModel, newEffort, err = s.validateSpawnLaunchConfig(mem.AgentID, newProv, newModel, newEffort)
			if err != nil {
				return group.Member{}, err
			}
		}
	}

	// Validate new alias uniqueness up front before spawning or mutating.
	newAlias := mem.Alias
	if strings.TrimSpace(req.NewAlias) != "" {
		normNew := group.NormalizeAlias(req.NewAlias)
		if !group.ValidAlias(normNew) {
			return group.Member{}, fmt.Errorf("invalid alias %q", req.NewAlias)
		}
		for _, cand := range members {
			if cand.ID != mem.ID && group.NormalizeAlias(cand.Alias) == normNew {
				return group.Member{}, group.ErrAliasTaken
			}
		}
		newAlias = normNew
	}
	newRole := mem.Role
	if req.Role != nil {
		newRole = strings.TrimSpace(*req.Role)
	}
	newSkipHistory := mem.SkipHistory
	if req.SkipHistory != nil {
		newSkipHistory = *req.SkipHistory
	}
	skipHistoryChanged := newSkipHistory != mem.SkipHistory
	newAdmin := mem.Admin
	if req.Admin != nil {
		newAdmin = *req.Admin
	}
	adminChanged := newAdmin != mem.Admin
	worktreeChanged := mem.Source == group.SourceSpawned && newWorktree != mem.WorktreeMode

	commitMetadata := func(clearWS bool) (group.Member, error) {
		return eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
			if target.ID != mem.ID {
				return group.ErrMemberNotFound
			}
			if strings.TrimSpace(req.NewAlias) != "" {
				target.Alias = newAlias
			}
			if req.Role != nil {
				target.Role = newRole
			}
			if req.SkipHistory != nil {
				target.SkipHistory = *req.SkipHistory
			}
			if req.Admin != nil {
				target.Admin = newAdmin
			}
			if target.Source == group.SourceSpawned {
				target.ProviderOverride = newProv
				target.ModelOverride = newModel
				target.ReasoningEffort = newEffort
				target.PrivilegeMode = newPrivilege
				target.WorktreeMode = newWorktree
				if clearWS {
					target.WorkspaceUID = ""
				}
			}
			return nil
		})
	}

	preEnriched := s.enrichMembers(g.ID, []group.Member{mem})[0]
	if !req.Restart || mem.Source != group.SourceSpawned {
		updated, err := commitMetadata(worktreeChanged)
		if err != nil {
			return group.Member{}, err
		}
		if adminChanged {
			disp.clearGroupSessions(g.ID)
			if updated.PaneUID != "" {
				m.mu.RLock()
				_, p, rerr := m.mux().resolveTargetLocked(updated.PaneUID)
				m.mu.RUnlock()
				if rerr == nil && p != nil {
					syncNativeGroupToolScope(eng.Store(), p)
				}
			}
		} else if skipHistoryChanged {
			disp.clearMemberSession(mem.ID)
		}
		if updated.Source == group.SourceSpawned && updated.Alias != mem.Alias && updated.PaneUID != "" {
			m.mu.Lock()
			if _, p, rerr := m.mux().resolveTargetLocked(updated.PaneUID); rerr == nil && p != nil {
				p.CustomTitle = updated.Alias
			}
			m.mu.Unlock()
		}
		s.publishGroupEvent("group.member", g.ID, updated.Alias, "updated", updated.Role)
		return s.enrichMembers(g.ID, []group.Member{updated})[0], nil
	}

	// Offline spawned member with Restart requested: commit edits (clearing stale
	// WorkspaceUID when worktreeMode changed) and reopen while holding disp.reopening.
	if preEnriched.Status == "offline" || preEnriched.PaneRef == "" {
		updated, err := commitMetadata(worktreeChanged)
		if err != nil {
			return group.Member{}, err
		}
		if adminChanged {
			disp.clearGroupSessions(g.ID)
			if updated.PaneUID != "" {
				m.mu.RLock()
				_, p, rerr := m.mux().resolveTargetLocked(updated.PaneUID)
				m.mu.RUnlock()
				if rerr == nil && p != nil {
					syncNativeGroupToolScope(eng.Store(), p)
				}
			}
		} else if skipHistoryChanged {
			disp.clearMemberSession(mem.ID)
		}
		return s.reopenGroupMemberHeld(ctx, eng, disp, g.ID, updated.ID, nil)
	}

	// Online spawned member: stop dispatches and spawn the replacement pane BEFORE
	// committing DB changes so a spawn failure leaves DB and old pane intact.
	stopped, err := eng.Stop(g.ID, "", mem.ID, false)
	if err != nil {
		return group.Member{}, err
	}
	disp.stopOwned(stopped)

	oldPaneID := 0
	if mem.PaneUID != "" {
		m.mu.RLock()
		if _, p, rerr := m.mux().resolveTargetLocked(mem.PaneUID); rerr == nil && p != nil {
			oldPaneID = p.ID
		}
		m.mu.RUnlock()
	}

	memory, err := eng.Store().MemberMemory(mem.ID)
	if err != nil {
		return group.Member{}, err
	}
	wsUIDHint := mem.WorkspaceUID
	if worktreeChanged {
		wsUIDHint = ""
	}
	targetPane, wsUID, binding, err := s.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         mem.ID,
		alias:            newAlias,
		agentID:          mem.AgentID,
		providerOverride: newProv,
		modelOverride:    newModel,
		reasoningEffort:  newEffort,
		privilegeMode:    newPrivilege,
		worktreeMode:     newWorktree,
		workspaceUID:     wsUIDHint,
		managedHidden:    mem.ManagedHidden,
		admin:            newAdmin,
	})
	if err != nil {
		return group.Member{}, err
	}

	resumed := false
	if targetPane.Agent != nil && memory.NativeSession != "" {
		resumed = targetPane.Agent.ResumeSession(memory.NativeSession) == nil
	}
	if resumed && newEffort != "" {
		_ = targetPane.Agent.SetReasoningEffort(newEffort)
	}
	if resumed && newPrivilege == "full" {
		_ = targetPane.Agent.SetMode("bypass")
	}
	rebound, err := eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
		if target.ID != mem.ID {
			return group.ErrMemberNotFound
		}
		if target.PaneUID != "" && target.PaneUID != mem.PaneUID {
			return errors.New("member pane changed while restarting")
		}
		if strings.TrimSpace(req.NewAlias) != "" {
			target.Alias = newAlias
		}
		if req.Role != nil {
			target.Role = newRole
		}
		if req.SkipHistory != nil {
			target.SkipHistory = *req.SkipHistory
		}
		if req.Admin != nil {
			target.Admin = newAdmin
		}
		if !resumed {
			target.LastSeenSeq = min(target.LastSeenSeq, memory.JoinedSeq)
		}
		target.ProviderOverride = newProv
		target.ModelOverride = newModel
		target.ReasoningEffort = newEffort
		target.PrivilegeMode = newPrivilege
		target.WorktreeMode = newWorktree
		target.PaneUID = targetPane.UID
		target.WorkspaceUID = wsUID
		target.Source = group.SourceSpawned
		return nil
	})
	if err != nil {
		_ = m.ClosePane(targetPane.ID)
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), disp, rebound, targetPane)
	if binding != nil {
		disp.bindTerminal(rebound.ID, *binding)
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID && m.Queries().CanClosePane(oldPaneID) {
		_ = m.ClosePane(oldPaneID)
	}
	if adminChanged {
		disp.clearGroupSessions(g.ID)
	} else if skipHistoryChanged {
		disp.clearMemberSession(mem.ID)
	}
	s.publishGroupEvent("group.member", g.ID, rebound.Alias, "restarted", rebound.AgentID)
	result := s.enrichMembers(g.ID, []group.Member{rebound})[0]
	result.SessionResumed = resumed
	return result, nil
}

func groupResetCommand(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "pi", "opencode", "agy", "cursor":
		return "/new"
	case "claude", "gemini", "aider", "copilot", "cline", "amp", "kimi", "droid":
		return "/clear"
	default:
		return ""
	}
}

func groupCompactCommand(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "claude", "pi", "opencode", "agy":
		return "/compact"
	case "gemini":
		return "/compress"
	default:
		return ""
	}
}

// ClearGroup stops active turns, clears group history and session digests, and
// resets online group-spawned member panes (never touching attached user panes).
func (s *GroupService) ClearGroup(ctx context.Context, groupRef string) (int, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return 0, err
	}
	m := s.mgr
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return 0, err
	}
	if g.Archived {
		return 0, group.ErrGroupArchived
	}
	if _, err := s.StopGroupDispatches(g.ID, ""); err != nil {
		return 0, err
	}
	if err := eng.Store().ClearMessages(g.ID); err != nil {
		return 0, err
	}
	disp.clearGroupSessions(g.ID)
	disp.clearGroupAutoCompact(g.ID)

	members, err := eng.Store().ListMembers(g.ID)
	var resetCount atomic.Int32
	if err == nil {
		var wg sync.WaitGroup
		for _, mem := range members {
			if mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
				continue
			}
			m.mu.RLock()
			_, p, rerr := m.mux().resolveTargetLocked(mem.PaneUID)
			var kind PaneKind
			var ag *AgentController
			var sess *terminal.Session
			if rerr == nil && p != nil {
				kind = p.Kind
				ag = p.Agent
				if kind == PaneTerminal {
					if t := p.ActiveTerminal(); t != nil && !t.IsExited() {
						sess = t.ActiveSession()
					}
				}
			}
			m.mu.RUnlock()
			if rerr != nil || p == nil {
				continue
			}
			mem := mem
			wg.Add(1)
			go func() {
				defer wg.Done()
				switch kind {
				case PaneAgent:
					if ag == nil {
						return
					}
					if ag.summary().TurnActive {
						ag.Cancel()
						for deadline := time.Now().Add(2 * time.Second); ag.summary().TurnActive && time.Now().Before(deadline) && ctx.Err() == nil; {
							select {
							case <-ctx.Done():
							case <-time.After(50 * time.Millisecond):
							}
						}
					}
					if !ag.summary().TurnActive && ag.Clear() == nil {
						resetCount.Add(1)
					}
				case PaneTerminal:
					cmd := groupResetCommand(mem.AgentID)
					if cmd == "" || sess == nil {
						return
					}
					ready := false
					for deadline := time.Now().Add(3 * time.Second); ctx.Err() == nil; {
						if disp.terminalMatches(mem, sess, true) {
							ready = true
							break
						}
						if !time.Now().Before(deadline) {
							break
						}
						select {
						case <-ctx.Done():
						case <-time.After(50 * time.Millisecond):
						}
					}
					if !ready {
						return
					}
					prevExt := p.ExternalAgentStatus()
					if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
						disp.ackGroupSubmit(mem.ID, sess, sess.LastSubmitAt())
						if prevExt != nil && prevExt.SessionID != "" {
							cleared := *prevExt
							cleared.SessionID = ""
							p.CompareAndSetExternalAgent(prevExt, &cleared)
						}
						resetCount.Add(1)
					}
				}
			}()
		}
		wg.Wait()
	}
	s.publishGroupEvent("group.updated", g.ID, "", "cleared", "")
	return int(resetCount.Load()), nil
}

// compactGroupMemberIfIdle safely compacts a single online, idle, group-spawned
// member and invalidates its cached static-context digest. Attached user panes
// are never compacted.
func (s *GroupService) compactGroupMemberIfIdle(ctx context.Context, disp *groupDispatcher, mem group.Member) bool {
	if disp == nil || mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
		return false
	}
	m := s.mgr
	m.mu.RLock()
	_, p, rerr := m.mux().resolveTargetLocked(mem.PaneUID)
	var kind PaneKind
	var ag *AgentController
	var sess *terminal.Session
	if rerr == nil && p != nil {
		kind = p.Kind
		ag = p.Agent
		if kind == PaneTerminal {
			if t := p.ActiveTerminal(); t != nil && !t.IsExited() {
				sess = t.ActiveSession()
			}
		}
	}
	m.mu.RUnlock()
	if rerr != nil || p == nil {
		return false
	}
	switch kind {
	case PaneAgent:
		if ag == nil {
			return false
		}
		snap := ag.summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return false
		}
		if _, err := ag.Compact(ctx); err == nil {
			disp.clearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	case PaneTerminal:
		cmd := groupCompactCommand(mem.AgentID)
		if cmd == "" || sess == nil || !disp.terminalMatches(mem, sess, true) {
			return false
		}
		if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
			submitted := sess.LastSubmitAt()
			disp.recordGroupSubmit(mem.ID, sess, submitted)
			disp.deferAckGroupSubmit(mem.ID, sess, submitted, 1500*time.Millisecond)
			disp.clearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	}
	return false
}

// CompactGroupMembers triggers compaction on online group-spawned members (or a
// single named alias) and invalidates their cached static-context digests.
func (s *GroupService) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return 0, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return 0, err
	}
	if g.Archived {
		return 0, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return 0, err
	}
	targetAlias := group.NormalizeAlias(alias)
	var selected []group.Member
	if targetAlias != "" {
		for _, mem := range members {
			if group.NormalizeAlias(mem.Alias) == targetAlias {
				selected = append(selected, mem)
				break
			}
		}
		if len(selected) == 0 {
			return 0, group.ErrMemberNotFound
		}
	} else {
		selected = members
	}

	compacted := 0
	for _, mem := range selected {
		if s.compactGroupMemberIfIdle(ctx, disp, mem) {
			compacted++
		}
	}
	return compacted, nil
}
