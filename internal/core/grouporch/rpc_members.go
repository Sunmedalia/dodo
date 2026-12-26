package grouporch

import (
	"context"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/group"
)

func (s *Service) groupRPCCandidates(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	cands, err := s.ListGroupCandidates(req.Group)
	if err != nil {
		return group.Response{}, invalidControl(err.Error())
	}
	return group.Response{OK: true, Candidates: cands}, nil
}

func (s *Service) groupRPCAddMember(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	mem, err := s.AddGroupMember(ctx, group.AddMemberRequest{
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

func (s *Service) groupRPCUpdateMember(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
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
	_, uid, operator, err := s.GroupCallerInfo(eng.Store(), req)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if !operator {
		historyOnly := group.UpdateMemberRequest{Group: req.Group, Member: req.Alias, SkipHistory: req.SkipHistory}
		if upd != historyOnly || upd.SkipHistory == nil || req.CallerIsMCP {
			return group.Response{}, invalidControl("only the operator may edit other member settings")
		}
		mem, err := s.setHistoryByAdmin(eng.Store(), uid, upd.Group, upd.Member, !*upd.SkipHistory)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{OK: true, Member: &mem}, nil
	}
	mem, err := s.UpdateGroupMember(ctx, upd)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (s *Service) groupRPCRemoveMember(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	mem, err := s.RemoveGroupMember(req.Group, req.Alias, req.ClosePane)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (s *Service) groupRPCReopenMember(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	mem, err := s.ReopenGroupMember(ctx, req.Group, req.Alias, req.ManagedHidden)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, Member: &mem}, nil
}

func (s *Service) groupRPCWake(ctx context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	targets := append([]string(nil), req.Targets...)
	if strings.TrimSpace(req.Alias) != "" {
		targets = append(targets, strings.TrimSpace(req.Alias))
	}
	res, err := s.WakeGroupMembers(ctx, req.Group, targets, req.ManagedHidden)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:         len(res.Failed) == 0,
		Members:    res.Woken,
		WakeResult: &res,
	}, nil
}

func (s *Service) groupRPCHide(_ context.Context, _ *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if paneRef := strings.TrimSpace(req.Pane); paneRef != "" && s != nil && s.panes != nil {
		info, ok := s.panes.ResolvePane(paneRef)
		if !ok || info.ID <= 0 {
			return group.Response{}, appport.NewError(appport.CodeNotFound, "pane not found")
		}
		gid := strings.TrimSpace(req.Group)
		if gid == "" {
			gid = s.GroupSessionOwnerID(info.ID)
		}
		if gid == "" {
			return group.Response{}, invalidControl("pane is not owned by a group")
		}
		if err := s.HideGroupSession(info.ID, gid); err != nil {
			return group.Response{}, mapGroupErr(err)
		}
		return group.Response{
			OK:      true,
			PaneID:  info.ID,
			PaneUID: info.UID,
			HideResult: &group.HideResult{
				GroupID: gid,
				Hidden:  []string{paneRef},
			},
		}, nil
	}
	targets := append([]string(nil), req.Targets...)
	if strings.TrimSpace(req.Alias) != "" {
		targets = append(targets, strings.TrimSpace(req.Alias))
	}
	res, err := s.HideGroupSessions(req.Group, targets)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:         len(res.Failed) == 0,
		HideResult: &res,
	}, nil
}
