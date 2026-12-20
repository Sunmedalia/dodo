package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/group"
)

// ListGroupsWithOptions returns groups, optionally including archived groups.
func (m *WorkspaceManager) ListGroupsWithOptions(includeArchived bool) ([]group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return nil, err
	}
	return eng.Store().ListGroupsWithOptions(includeArchived)
}

// ArchiveGroup cancels active dispatches for groupRef and marks it archived.
func (m *WorkspaceManager) ArchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	if _, err := m.StopGroupDispatches(groupRef, ""); err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, true)
	if err != nil {
		return group.Group{}, err
	}
	m.publishGroupEvent("group.updated", g.ID, "", "archived", g.Name)
	return g, nil
}

// UnarchiveGroup restores an archived group to the active list.
func (m *WorkspaceManager) UnarchiveGroup(groupRef string) (group.Group, error) {
	eng, _, err := m.groupEngine()
	if err != nil {
		return group.Group{}, err
	}
	g, err := eng.Store().SetGroupArchived(groupRef, false)
	if err != nil {
		return group.Group{}, err
	}
	m.publishGroupEvent("group.updated", g.ID, "", "unarchived", g.Name)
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

func (m *WorkspaceManager) validateSpawnLaunchConfig(agentID, providerOverride, modelOverride, effort string) (string, string, string, error) {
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
func (m *WorkspaceManager) UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error) {
	eng, disp, err := m.groupEngine()
	if err != nil {
		return group.Member{}, err
	}
	g, err := eng.Store().GetGroup(req.Group)
	if err != nil {
		return group.Member{}, err
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return group.Member{}, err
	}
	ref := strings.TrimSpace(req.Member)
	normRef := group.NormalizeAlias(ref)
	var mem group.Member
	found := false
	for _, cand := range members {
		if cand.ID == ref || group.NormalizeAlias(cand.Alias) == normRef {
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
		launchOverride := false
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
			newProv, newModel = strings.TrimSpace(p), strings.TrimSpace(mdl)
		}
		if newModel == "" && req.ModelOverride != nil && req.ProviderOverride == nil {
			newProv = ""
		}
		newProv, newModel, newEffort, err = m.validateSpawnLaunchConfig(mem.AgentID, newProv, newModel, newEffort)
		if err != nil {
			return group.Member{}, err
		}
	}

	worktreeChanged := mem.Source == group.SourceSpawned && newWorktree != mem.WorktreeMode
	updated, err := eng.Store().UpdateMember(g.ID, mem.ID, func(target *group.Member) error {
		if target.ID != mem.ID {
			return group.ErrMemberNotFound
		}
		if strings.TrimSpace(req.NewAlias) != "" {
			target.Alias = req.NewAlias
		}
		if req.Role != nil {
			target.Role = strings.TrimSpace(*req.Role)
		}
		if target.Source == group.SourceSpawned {
			target.ProviderOverride = newProv
			target.ModelOverride = newModel
			target.ReasoningEffort = newEffort
			target.WorktreeMode = newWorktree
			if worktreeChanged && !req.Restart {
				// Clear bound workspace so next Reopen spawns in the new worktree mode.
				target.WorkspaceUID = ""
			}
		}
		return nil
	})
	if err != nil {
		return group.Member{}, err
	}

	enriched := m.enrichMembers(g.ID, []group.Member{updated})[0]
	if !req.Restart || updated.Source != group.SourceSpawned {
		m.publishGroupEvent("group.member", g.ID, updated.Alias, "updated", updated.Role)
		return enriched, nil
	}

	// If offline and restart requested, reopen with new config.
	if enriched.Status == "offline" || enriched.PaneRef == "" {
		return m.ReopenGroupMember(ctx, g.ID, updated.ID, nil)
	}

	// Online spawned member: restart pane with new launch configuration while preserving memory.
	disp.mu.Lock()
	if disp.reopening[updated.ID] {
		disp.mu.Unlock()
		return group.Member{}, errors.New("member is already reopening")
	}
	disp.reopening[updated.ID] = true
	disp.mu.Unlock()
	defer func() {
		disp.mu.Lock()
		delete(disp.reopening, updated.ID)
		disp.mu.Unlock()
	}()

	stopped, err := eng.Stop(g.ID, "", updated.ID, false)
	if err != nil {
		return group.Member{}, err
	}
	disp.stopOwned(stopped)

	oldPaneID := 0
	if updated.PaneUID != "" {
		m.mu.RLock()
		if _, p, rerr := m.resolveTargetLocked(updated.PaneUID); rerr == nil && p != nil {
			oldPaneID = p.ID
		}
		m.mu.RUnlock()
	}

	memory, err := eng.Store().MemberMemory(updated.ID)
	if err != nil {
		return group.Member{}, err
	}
	wsUIDHint := updated.WorkspaceUID
	if worktreeChanged {
		wsUIDHint = ""
	}
	targetPane, wsUID, sess, err := m.spawnGroupMemberPane(ctx, groupSpawnSpec{
		group:            g,
		memberID:         updated.ID,
		alias:            updated.Alias,
		agentID:          updated.AgentID,
		providerOverride: updated.ProviderOverride,
		modelOverride:    updated.ModelOverride,
		reasoningEffort:  updated.ReasoningEffort,
		worktreeMode:     updated.WorktreeMode,
		workspaceUID:     wsUIDHint,
		managedHidden:    updated.ManagedHidden,
	})
	if err != nil {
		return group.Member{}, err
	}

	resumed := false
	if targetPane.Agent != nil && memory.NativeSession != "" {
		resumed = targetPane.Agent.ResumeSession(memory.NativeSession) == nil
	}
	if resumed && updated.ReasoningEffort != "" {
		_ = targetPane.Agent.SetReasoningEffort(updated.ReasoningEffort)
	}
	rebound, err := eng.Store().UpdateMember(g.ID, updated.ID, func(target *group.Member) error {
		if target.ID != updated.ID {
			return group.ErrMemberNotFound
		}
		if !resumed {
			target.LastSeenSeq = min(target.LastSeenSeq, memory.JoinedSeq)
		}
		target.PaneUID = targetPane.UID
		target.WorkspaceUID = wsUID
		target.Source = group.SourceSpawned
		return nil
	})
	if err != nil {
		_ = m.ClosePane(targetPane.ID)
		return group.Member{}, err
	}
	bindGroupSession(eng.Store(), rebound, targetPane)
	if targetPane.Kind == PaneTerminal && sess != nil {
		disp.bindTerminal(rebound.ID, groupTerminalBinding{uid: rebound.PaneUID, session: sess})
	}
	if oldPaneID > 0 && oldPaneID != targetPane.ID && m.CanClosePane(oldPaneID) {
		_ = m.ClosePane(oldPaneID)
	}
	m.publishGroupEvent("group.member", g.ID, rebound.Alias, "restarted", rebound.AgentID)
	result := m.enrichMembers(g.ID, []group.Member{rebound})[0]
	result.SessionResumed = resumed
	return result, nil
}
