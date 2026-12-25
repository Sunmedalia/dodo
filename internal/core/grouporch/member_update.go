package grouporch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/group"
)

// UpdateGroupMember updates a member's metadata and (for spawned members) launch configuration
// while preserving the member's ID and group_member_memory entry.
// When req.Restart is true on a spawned member, its pane is restarted to apply the new configuration.
func (s *Service) UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error) {
	eng, disp, err := s.Engine()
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
			disp.ClearGroupSessions(g.ID)
			if updated.PaneUID != "" && s.panes != nil {
				if info, ok := s.panes.ResolvePane(updated.PaneUID); ok {
					syncNativeGroupToolScope(eng.Store(), info.UID, info.Kind, info.Agent)
				}
			}
		} else if skipHistoryChanged {
			disp.ClearMemberSession(mem.ID)
		}
		if updated.Source == group.SourceSpawned && updated.Alias != mem.Alias && updated.PaneUID != "" && s.panes != nil {
			s.panes.SetPaneCustomTitle(updated.PaneUID, updated.Alias)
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
			disp.ClearGroupSessions(g.ID)
			if updated.PaneUID != "" && s.panes != nil {
				if info, ok := s.panes.ResolvePane(updated.PaneUID); ok {
					syncNativeGroupToolScope(eng.Store(), info.UID, info.Kind, info.Agent)
				}
			}
		} else if skipHistoryChanged {
			disp.ClearMemberSession(mem.ID)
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
	if mem.PaneUID != "" && s.panes != nil {
		if info, ok := s.panes.ResolvePane(mem.PaneUID); ok {
			oldPaneID = info.ID
		}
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
		_ = s.panes.ClosePane(targetPane.ID, false)
		return group.Member{}, err
	}
	BindGroupSession(eng.Store(), disp, rebound, targetPane.UID, targetPane.Kind, targetPane.Agent)
	if binding != nil {
		disp.BindTerminal(rebound.ID, *binding)
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID {
		_ = s.panes.ClosePane(oldPaneID, true)
	}
	if adminChanged {
		disp.ClearGroupSessions(g.ID)
	} else if skipHistoryChanged {
		disp.ClearMemberSession(mem.ID)
	}
	s.publishGroupEvent("group.member", g.ID, rebound.Alias, "restarted", rebound.AgentID)
	result := s.enrichMembers(g.ID, []group.Member{rebound})[0]
	result.SessionResumed = resumed
	return result, nil
}
