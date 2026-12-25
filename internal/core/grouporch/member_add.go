package grouporch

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
func (s *Service) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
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
		cfg := s.ws.Config()
		provider, available := cfg.NativeAgent.EffectiveProviderConfig(req.ProviderOverride)
		model, found := cfg.NativeAgent.FindModel(req.ProviderOverride, req.ModelOverride)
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
		if s.panes == nil {
			return group.Member{}, errServiceUnavailable
		}
		info, ok := s.panes.ResolvePane(req.Pane)
		if !ok {
			return group.Member{}, errors.New("pane not found")
		}
		attachAgentID := config.NativeAgentID
		displayName := "Dodo"
		var bound TerminalBinding
		switch info.Kind {
		case PaneKindAgent:
		case PaneKindTerminal:
			if info.TerminalExited || info.TerminalSession == nil {
				return group.Member{}, errors.New("cannot attach an unidentified or exited terminal")
			}
			bound.Session = info.TerminalSession
			bound.UID = info.UID
			if info.External != nil {
				bound.SessionID = info.External.SessionID
			}
		default:
			return group.Member{}, fmt.Errorf("cannot attach pane of kind %s to group", info.Kind)
		}
		paneUID := info.UID
		wsUID := info.WorkspaceUID
		if bound.Session != nil {
			insp := bound.Session.InspectForeground()
			if insp.Agent == "" || insp.InputProcessID() <= 0 {
				if s.ws.TargetOS() == "windows" {
					return group.Member{}, errors.New(windowsGroupRequirement)
				}
				return group.Member{}, errors.New("no verified foreground agent in terminal")
			}
			attachAgentID, displayName = insp.Agent, insp.AgentName
			bound.ProcessID = insp.InputProcessID()
		}

		alias := strings.TrimSpace(req.Alias)
		if alias == "" {
			alias = group.SanitizeAlias(attachAgentID)
		}
		mem, err := eng.Store().AddMember(group.Member{
			GroupID:       g.ID,
			Alias:         alias,
			AgentID:       attachAgentID,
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
		if bound.Session != nil {
			disp.BindTerminal(mem.ID, bound)
		}
		if attachedInfo, aok := s.panes.ResolvePane(paneUID); aok {
			syncNativeGroupToolScope(eng.Store(), attachedInfo.UID, attachedInfo.Kind, attachedInfo.Agent)
		}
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
		if targetPane.Kind == PaneKindTerminal || targetPane.Kind == PaneKindAgent {
			_ = s.panes.ClosePane(targetPane.ID, false)
		}
		return group.Member{}, err
	}
	BindGroupSession(eng.Store(), disp, mem, targetPane.UID, targetPane.Kind, targetPane.Agent)
	if binding != nil {
		disp.BindTerminal(mem.ID, *binding)
	}
	if mem.Alias != alias {
		s.panes.SetPaneCustomTitle(targetPane.UID, mem.Alias)
	}
	s.publishGroupEvent("group.member", g.ID, mem.Alias, "spawned", mem.AgentID)
	return s.enrichMembers(g.ID, []group.Member{mem})[0], nil
}
