package core

import (
	"context"
	"strings"

	"dodo/internal/group"
)

func (m *WorkspaceManager) groupRPCCandidates(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	cands, err := m.ListGroupCandidates(req.Group)
	if err != nil {
		return group.Response{}, invalidControl(err.Error())
	}
	return group.Response{OK: true, Candidates: cands}, nil
}

func (m *WorkspaceManager) groupRPCAddMember(ctx context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	mem, err := m.AddGroupMember(ctx, group.AddMemberRequest{
		Group:            req.Group,
		AgentID:          req.AgentID,
		Pane:             req.Pane,
		Alias:            req.Alias,
		Role:             req.Role,
		Source:           req.Source,
		WorktreeMode:     req.WorktreeMode,
		ManagedHidden:    req.ManagedHidden,
		ProviderOverride: req.ProviderOverride,
		ModelOverride:    req.ModelOverride,
		ReasoningEffort:  req.ReasoningEffort,
		PrivilegeMode:    req.PrivilegeMode,
		Admin:            req.Admin != nil && *req.Admin,
		SkipHistory:      req.SkipHistory != nil && *req.SkipHistory,
		AutoSuffixAlias:  req.AutoSuffixAlias,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (m *WorkspaceManager) groupRPCUpdateMember(ctx context.Context, eng *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	upd := group.UpdateMemberRequest{
		Group:    req.Group,
		Member:   req.Alias,
		NewAlias: req.NewAlias,
		Restart:  req.Restart,
	}
	if req.ClearRole {
		empty := ""
		upd.Role = &empty
	} else if req.Role != "" {
		r := req.Role
		upd.Role = &r
	}
	if req.ClearModel {
		empty := ""
		upd.ProviderOverride = &empty
		upd.ModelOverride = &empty
	} else if req.ProviderOverride != "" || req.ModelOverride != "" {
		if req.ProviderOverride != "" {
			p := req.ProviderOverride
			upd.ProviderOverride = &p
		}
		if req.ModelOverride != "" {
			mdl := req.ModelOverride
			upd.ModelOverride = &mdl
		}
	}
	if req.PrivilegeMode != "" {
		upd.PrivilegeMode = &req.PrivilegeMode
	}
	if req.ClearEffort {
		empty := ""
		upd.ReasoningEffort = &empty
	} else if req.ReasoningEffort != "" {
		eff := req.ReasoningEffort
		upd.ReasoningEffort = &eff
	}
	if req.WorktreeMode != "" {
		wt := req.WorktreeMode
		upd.WorktreeMode = &wt
	}
	upd.SkipHistory = req.SkipHistory
	if req.Admin != nil {
		adm := *req.Admin
		upd.Admin = &adm
	}
	_, uid, operator, err := m.groupCallerInfo(eng.Store(), req)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if !operator {
		historyOnly := group.UpdateMemberRequest{Group: req.Group, Member: req.Alias, SkipHistory: req.SkipHistory}
		if upd != historyOnly || upd.SkipHistory == nil || req.CallerIsMCP {
			return group.Response{}, invalidControl("only the operator may edit other member settings")
		}
		mem, err := m.setHistoryByAdmin(eng.Store(), uid, upd.Group, upd.Member, !*upd.SkipHistory)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil
	}
	mem, err := m.UpdateGroupMember(ctx, upd)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (m *WorkspaceManager) groupRPCRemoveMember(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	mem, err := m.RemoveGroupMember(req.Group, req.Alias, req.ClosePane)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (m *WorkspaceManager) groupRPCReopenMember(ctx context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	mem, err := m.ReopenGroupMember(ctx, req.Group, req.Alias, req.ManagedHidden)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (m *WorkspaceManager) groupRPCWake(ctx context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	targets := append([]string(nil), req.Targets...)
	if strings.TrimSpace(req.Alias) != "" {
		targets = append(targets, strings.TrimSpace(req.Alias))
	}
	res, err := m.WakeGroupMembers(ctx, req.Group, targets, req.ManagedHidden)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:         len(res.Failed) == 0,
		Members:    res.Woken,
		WakeResult: &res,
	}, nil
}

func (m *WorkspaceManager) groupRPCHide(_ context.Context, _ *group.Engine, _ *groupDispatcher, req group.Request) (group.Response, error) {
	targets := append([]string(nil), req.Targets...)
	if strings.TrimSpace(req.Alias) != "" {
		targets = append(targets, strings.TrimSpace(req.Alias))
	}
	res, err := m.HideGroupSessions(req.Group, targets)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:         len(res.Failed) == 0,
		HideResult: &res,
	}, nil
}
