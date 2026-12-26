package grouporch

import (
	"context"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

func (s *Service) groupRPCRetry(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if strings.TrimSpace(req.DispatchID) == "" {
		return group.Response{}, invalidControl("dispatchId is required")
	}
	res, err := eng.Retry(strings.TrimSpace(req.DispatchID))
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	pauseReason := ""
	if res.LoopPaused {
		pauseReason = res.Group.LoopGuard.PauseReason
	}
	return group.Response{
		OK:              true,
		Group:           &res.Group,
		Message:         &res.Message,
		NoticeMessage:   res.NoticeMessage,
		Dispatches:      res.Dispatches,
		LoopPaused:      res.LoopPaused,
		PauseReason:     pauseReason,
		UnknownMentions: res.UnknownMentions,
		BatchID:         res.BatchID,
		Wave:            res.Wave,
	}, nil
}

func (s *Service) groupRPCDispatches(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if req.FirstSeq < 0 || req.LastSeq < 0 {
		return group.Response{}, invalidControl("firstSeq and lastSeq must be non-negative")
	}
	_, callerUID, operator, err := s.GroupCallerInfo(eng.Store(), req)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	var dispatches []group.Dispatch
	if req.ActiveOnly || (req.FirstSeq == 0 && req.LastSeq == 0) {
		dispatches, err = eng.Store().ActiveDispatches(req.Group)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
	} else {
		if strings.TrimSpace(req.Group) == "" {
			return group.Response{}, invalidControl("group is required for sequence range dispatch lookup")
		}
		g, gerr := eng.Store().GetGroup(req.Group)
		if gerr != nil {
			return group.Response{}, mapGroupErr(gerr)
		}
		first, last := req.FirstSeq, req.LastSeq
		if last < first {
			last = first
		}
		dispatches, err = eng.Store().DispatchesForMessages(g.ID, first, last)
		if err != nil {
			return group.Response{}, mapGroupErr(err)
		}
	}
	if !operator {
		filtered := make([]group.Dispatch, 0, len(dispatches))
		for _, d := range dispatches {
			if d.PaneUID == callerUID {
				d.MemberID = ""
				d.PaneUID = ""
				filtered = append(filtered, d)
			}
		}
		dispatches = filtered
	}
	return group.Response{OK: true, Dispatches: dispatches}, nil
}

func (s *Service) groupRPCLiveState(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	_, callerUID, operator, err := s.GroupCallerInfo(eng.Store(), req)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	active, err := eng.Store().ActiveDispatches(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	wantID := strings.TrimSpace(req.DispatchID)
	wantTargets := make(map[string]bool, len(req.Targets))
	for _, t := range req.Targets {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			wantTargets[trimmed] = true
		}
	}
	liveStates := make([]group.DispatchLive, 0, len(active))
	for _, d := range active {
		if !operator && d.PaneUID != callerUID {
			continue
		}
		if wantID != "" && d.ID != wantID {
			continue
		}
		if len(wantTargets) > 0 && !wantTargets[d.ID] && !wantTargets[d.MemberAlias] {
			continue
		}
		live := s.GroupDispatchLiveState(d)
		if !operator {
			live.MemberID = ""
			live.PaneUID = ""
		}
		liveStates = append(liveStates, live)
	}
	return group.Response{OK: true, LiveStates: liveStates}, nil
}

func (s *Service) groupRPCRecentRounds(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if req.Limit < 0 {
		return group.Response{}, invalidControl("limit must be non-negative")
	}
	rounds, err := eng.Store().ListRecentRounds(req.Group, req.Limit)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{OK: true, RecentRounds: rounds}, nil
}

func (s *Service) groupRPCStartTask(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	agentID := strings.TrimSpace(req.AgentID)
	spec := strings.TrimSpace(req.Body)
	if agentID == "" {
		return group.Response{}, invalidControl("agentId is required")
	}
	if spec == "" {
		return group.Response{}, invalidControl("task spec (body) is required")
	}
	g, err := eng.Store().GetGroup(req.Group)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	rootRef := strings.TrimSpace(req.ReplyTo)
	if rootRef == "" {
		rootRef = strings.TrimSpace(req.RoundRef)
	}
	if rootRef == "" {
		r, rerr := eng.Store().Round(g.ID, "")
		if rerr != nil {
			return group.Response{}, mapGroupErr(rerr)
		}
		if len(r.Messages) > 0 {
			rootRef = r.Messages[0].Code
		}
	}
	out, err := s.StartGroupTask(ctx, g.ID, rootRef, o.Request{
		Op:        "worker.start",
		RequestID: strings.TrimSpace(req.RequestID),
		Agent:     agentID,
		Worktree:  "new",
		Title:     strings.TrimSpace(req.Title),
		Spec:      spec,
	})
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	return group.Response{
		OK:     true,
		Group:  &g,
		RunID:  out.RunID,
		TaskID: out.TaskID,
	}, nil
}

func (s *Service) groupRPCMemberModels(ctx context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		return group.Response{}, invalidControl("agentId is required")
	}
	recent, err := eng.Store().MemberModels(agentID)
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	if !req.IncludeCatalog || agentID == config.NativeAgentID {
		return group.Response{OK: true, Models: recent}, nil
	}
	binaryPath := strings.TrimSpace(req.BinaryPath)
	displayName := agentID
	if cands, cerr := s.ListGroupCandidates(req.Group); cerr == nil {
		for _, c := range cands {
			if c.AgentID == agentID {
				displayName = c.DisplayName
				if binaryPath == "" && filepath.IsAbs(c.BinaryPath) {
					binaryPath = c.BinaryPath
				}
				break
			}
		}
	}
	root := ""
	if s.ws != nil {
		root = s.ws.Root()
	}
	cat := DiscoverMemberCatalog(ctx, agentID, displayName, binaryPath, root)
	for _, id := range recent {
		cat.add(id)
	}
	var filteredLevels map[string][]string
	if len(cat.Levels) > 0 {
		filteredLevels = make(map[string][]string, len(cat.Levels))
		for modelID, levels := range cat.Levels {
			var supported []string
			for _, lvl := range levels {
				if GroupEffortSupported(agentID, lvl) {
					supported = append(supported, lvl)
				}
			}
			if len(supported) > 0 {
				filteredLevels[modelID] = supported
			}
		}
	}
	return group.Response{
		OK:          true,
		Models:      cat.IDs,
		ModelLevels: filteredLevels,
		Warning:     cat.Warning,
	}, nil
}

func (s *Service) groupRPCBindPane(_ context.Context, eng *group.Engine, _ *Dispatcher, req group.Request) (group.Response, error) {
	if s == nil || s.panes == nil {
		return group.Response{}, invalidControl("pane host is unavailable")
	}
	paneID := req.PaneID
	paneUID := ""
	if paneRef := strings.TrimSpace(req.Pane); paneRef != "" {
		if info, ok := s.panes.ResolvePane(paneRef); ok {
			if paneID <= 0 {
				paneID = info.ID
			}
			paneUID = info.UID
		}
	}
	if paneID <= 0 {
		return group.Response{}, appport.NewError(appport.CodeNotFound, "pane not found")
	}
	targetRef := strings.TrimSpace(req.Group)
	var g group.Group
	var err error
	if targetRef == "" {
		existing := s.GroupPaneID(paneID)
		if existing != "" {
			g, err = eng.Store().GetGroup(existing)
		}
		if err != nil || existing == "" {
			g, err = s.EnsureDefaultGroup()
		}
	} else {
		g, err = eng.Store().GetGroup(targetRef)
	}
	if err != nil {
		return group.Response{}, mapGroupErr(err)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "#" + g.Name
	}
	if !s.BindGroupPane(paneID, g.ID, title) {
		return group.Response{}, invalidControl("pane is not a bindable group pane")
	}
	if s.rt != nil {
		s.rt.EmitChange()
	}
	return group.Response{
		OK:      true,
		Group:   &g,
		PaneID:  paneID,
		PaneUID: paneUID,
	}, nil
}
