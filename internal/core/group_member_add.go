package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/config"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// AddGroupMember adds an agent to a group either by attaching an existing live
// pane or by spawning a managed native/external-CLI pane (optionally in a new worktree).
func (s *GroupService) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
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
		ws, p, rerr := m.mux().resolveTargetLocked(req.Pane)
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
		_, attachedPane, _ := m.mux().resolveTargetLocked(paneUID)
		m.mu.RUnlock()
		syncNativeGroupToolScope(eng.Store(), attachedPane)
		s.publishGroupEvent("group.member", g.ID, mem.Alias, "attached", mem.AgentID)
		return s.enrichMembers(g.ID, []group.Member{mem})[0], nil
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

	targetPane, wsUID, binding, err := s.spawnGroupMemberPane(ctx, groupSpawnSpec{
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
	s.publishGroupEvent("group.member", g.ID, mem.Alias, "spawned", mem.AgentID)
	return s.enrichMembers(g.ID, []group.Member{mem})[0], nil
}
