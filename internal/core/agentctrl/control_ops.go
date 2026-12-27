package agentctrl

import (
	"context"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/appport"
)

// ItemKindString returns the canonical wire/appport string label for k.
func ItemKindString(k ItemKind) string {
	switch k {
	case ItemUser:
		return "user"
	case ItemAssistant:
		return "assistant"
	case ItemThinking:
		return "thinking"
	case ItemToolCall:
		return "tool"
	case ItemSystem:
		return "system"
	case ItemError:
		return "error"
	default:
		return "system"
	}
}

// PermissionToAppPort projects a PendingPermission into an immutable appport.PermissionItem.
func PermissionToAppPort(wsID, paneID int, p *PendingPermission) appport.PermissionItem {
	opts := make([]appport.PermissionOption, 0, len(p.Options))
	for _, o := range p.Options {
		opts = append(opts, appport.PermissionOption{
			ID:   o.OptionID,
			Kind: o.Kind,
			Name: o.Name,
		})
	}
	return appport.PermissionItem{
		ID:          p.ID,
		InstanceID:  p.InstanceID,
		WorkspaceID: wsID,
		PaneID:      paneID,
		AgentName:   p.AgentName,
		ToolName:    p.ToolName,
		Title:       p.Title,
		Detail:      p.Detail,
		FullDetail:  p.FullDetail,
		Risk:        p.Risk,
		CanAlways:   p.CanAlways(),
		Options:     opts,
		CreatedAt:   p.CreatedAt,
	}
}

// CapabilitiesToAppPort projects backend capability flags into appport.AgentCapabilities.
func CapabilitiesToAppPort(caps AgentBackendCapabilities) *appport.AgentCapabilities {
	return &appport.AgentCapabilities{
		Name:                    caps.Name,
		Kind:                    caps.Kind,
		SupportsResume:          caps.SupportsResume,
		SupportsApproval:        caps.SupportsApproval,
		SupportsRewind:          caps.SupportsRewind,
		SupportsCompact:         caps.SupportsCompact,
		SupportsGoal:            caps.SupportsGoal,
		SupportsLoop:            caps.SupportsLoop,
		SupportsStreamingEvents: caps.SupportsStreamingEvents,
		HostInbox:               caps.HostInbox,
		HostGroup:               caps.HostGroup,
		HostOrchestration:       caps.HostOrchestration,
	}
}

// NormalizeApprovalDecision maps user/RPC approval aliases to canonical controller decisions.
func NormalizeApprovalDecision(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "allow_once", "once", "yes", "y":
		return "allow_once", true
	case "always", "allow_always":
		return "allow_always", true
	case "deny", "reject", "reject_once", "reject_always", "no", "n":
		return "reject", true
	case "cancel":
		return "cancel", true
	default:
		return "", false
	}
}

// BuildTranscriptSnapshot builds an immutable appport.AgentTranscriptSnapshot from ag.
func BuildTranscriptSnapshot(ag *AgentController, daemonID string, wsID, paneID int, paneUID string) appport.AgentTranscriptSnapshot {
	snap := ag.Snapshot()
	items := make([]appport.TranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, appport.TranscriptItem{
			ID:         it.ID,
			Kind:       ItemKindString(it.Kind),
			Text:       it.Text,
			Title:      it.Title,
			ToolName:   it.ToolName,
			ToolStatus: it.ToolStatus,
			Args:       it.Args,
			Summary:    it.Summary,
			Detail:     it.Detail,
			IsDiff:     it.IsDiff,
			DurationMs: it.DurationMs,
			Collapsed:  it.Collapsed,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]appport.PermissionItem, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, PermissionToAppPort(wsID, paneID, perm))
	}
	var plan []appport.PlanEntryInfo
	if len(snap.Plan) > 0 {
		plan = make([]appport.PlanEntryInfo, 0, len(snap.Plan))
		for _, pe := range snap.Plan {
			plan = append(plan, appport.PlanEntryInfo{
				Content:  pe.Content,
				Priority: pe.Priority,
				Status:   pe.Status,
			})
		}
	}
	var goalInfo *appport.GoalModeInfo
	if snap.Goal != nil {
		var criteria []appport.GoalCriterionInfo
		if len(snap.Goal.Criteria) > 0 {
			criteria = make([]appport.GoalCriterionInfo, len(snap.Goal.Criteria))
			for i, c := range snap.Goal.Criteria {
				criteria[i] = appport.GoalCriterionInfo{
					ID:       c.ID,
					Text:     c.Text,
					Status:   c.Status,
					Evidence: c.Evidence,
				}
			}
		}
		goalInfo = &appport.GoalModeInfo{
			Objective:       snap.Goal.Config.Objective,
			VerifyCmd:       snap.Goal.Config.VerifyCmd,
			Status:          string(snap.Goal.Status),
			Summary:         snap.Goal.Summary,
			BlockerReason:   snap.Goal.BlockerReason,
			BlockerQuestion: snap.Goal.BlockerQuestion,
			Iteration:       snap.Goal.Iteration,
			MaxIterations:   snap.Goal.Config.MaxIterations,
			Active:          snap.Goal.IsActive(),
			Resumable:       snap.Goal.IsResumable(),
			Criteria:        criteria,
		}
	}
	var loopInfo *appport.LoopModeInfo
	if snap.Loop != nil {
		nextAt := ""
		if !snap.Loop.NextRunAt.IsZero() {
			nextAt = snap.Loop.NextRunAt.UTC().Format(time.RFC3339)
		}
		interval := ""
		if snap.Loop.Config.Interval > 0 {
			interval = snap.Loop.Config.Interval.String()
		}
		loopInfo = &appport.LoopModeInfo{
			Prompt:        snap.Loop.Config.Prompt,
			Kind:          string(snap.Loop.Config.Kind),
			Interval:      interval,
			UntilCmd:      snap.Loop.Config.UntilCmd,
			UntilMatch:    snap.Loop.Config.UntilMatch,
			Status:        string(snap.Loop.Status),
			LastOutcome:   snap.Loop.LastOutcome,
			LastError:     snap.Loop.LastError,
			Iteration:     snap.Loop.Iteration,
			MaxIterations: snap.Loop.Config.MaxIterations,
			Active:        snap.Loop.IsActive(),
			Paused:        snap.Loop.Status == contract.LoopPaused,
			NextRunAt:     nextAt,
		}
	}
	var queued []string
	if len(snap.Queued) > 0 {
		queued = append([]string(nil), snap.Queued...)
	}
	return appport.AgentTranscriptSnapshot{
		DaemonID:              daemonID,
		WorkspaceID:           wsID,
		PaneID:                paneID,
		PaneUID:               paneUID,
		SessionID:             snap.SessionID,
		InstanceID:            ag.InstanceID(),
		AgentID:               snap.AgentID,
		IsNative:              snap.IsNative,
		ProviderID:            snap.ProviderID,
		Model:                 snap.Model,
		Mode:                  snap.Mode,
		ReasoningEffort:       snap.ReasoningEffort,
		State:                 snap.State,
		TurnActive:            snap.TurnActive,
		LastError:             snap.LastError,
		InputTokens:           snap.InputTokens,
		OutputTokens:          snap.OutputTokens,
		LastPromptTokens:      snap.LastPrompt,
		ContextWindow:         snap.ContextWindow,
		FallbackWindow:        snap.FallbackWindow,
		PromptEstimated:       snap.PromptEstimated,
		LastCacheRead:         snap.LastCacheRead,
		HasPricing:            snap.HasPricing,
		CostUSD:               snap.CostUSD,
		OutputTokensPerSecond: snap.OutputTokensPerSecond,
		SpeedEstimated:        snap.SpeedEstimated,
		Revision:              ag.Revision(),
		TurnStartedAt:         snap.TurnStartedAt,
		ThinkingDisplay:       snap.ThinkingDisplay,
		Verification:          snap.Verification,
		Draft:                 snap.Draft,
		Queued:                queued,
		Plan:                  plan,
		Goal:                  goalInfo,
		Loop:                  loopInfo,
		Items:                 items,
		Permissions:           perms,
	}
}

// OpRequest carries a transport-free agent control command targeting a single AgentController.
type OpRequest struct {
	Op            string
	Value         string
	ProviderID    string
	FollowUp      bool
	RestoreFiles  *bool
	RunMode       *appport.AgentRunModeRequest
	AllWorkspaces bool
	Limit         int
}

// OpResult carries the structured outcome of ExecuteOp.
type OpResult struct {
	OK            bool
	WorkspaceID   int
	PaneID        int
	Op            string
	Message       string
	Mode          string
	Model         string
	AgentID       string
	Capabilities  *appport.AgentCapabilities
	Sessions      []appport.AgentSessionSummary
	RewindPoints  []appport.RewindPointInfo
	SearchHits    []appport.AgentSessionSearchHit
	SlashCommands []appport.SlashCommandInfo
	MCPServers    []appport.MCPServerStatusInfo
}

// ExecuteOp executes a control operation against ag and returns appport-coded errors on invalid inputs.
func ExecuteOp(ctx context.Context, ag *AgentController, wsID, paneID int, req OpRequest) (OpResult, error) {
	op := strings.ToLower(strings.TrimSpace(req.Op))
	resp := OpResult{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Op:          op,
	}
	switch op {
	case "capabilities":
		resp.AgentID = ag.Snapshot().AgentID
		resp.Capabilities = CapabilitiesToAppPort(ag.BackendCapabilities())
	case "cancel":
		ag.Cancel()
		resp.Message = "cancelled"
	case "mode":
		if strings.TrimSpace(req.Value) == "" {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "mode value is required (auto|plan|ask|review|bypass)")
		}
		if err := ag.SetMode(strings.TrimSpace(req.Value)); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Mode = ag.Snapshot().Mode
	case "model":
		provID := strings.TrimSpace(req.ProviderID)
		model := strings.TrimSpace(req.Value)
		if provID == "" && strings.Contains(model, "/") {
			if p0, m0, ok := strings.Cut(model, "/"); ok {
				provID, model = strings.TrimSpace(p0), strings.TrimSpace(m0)
			}
		}
		if model == "" {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "model value is required (e.g. provider/model or model-id)")
		}
		if provID == "" {
			provID = ag.Snapshot().ProviderID
		}
		if err := ag.SetNativeProviderModel(provID, model); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Model = ag.Snapshot().Model
	case "switch":
		if strings.TrimSpace(req.Value) == "" {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "agent id is required")
		}
		if err := ag.SwitchAgent(strings.TrimSpace(req.Value)); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.AgentID = ag.Snapshot().AgentID
	case "queue":
		if strings.TrimSpace(req.Value) == "" {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "queue prompt is required")
		}
		var refs []string
		if req.RunMode != nil && len(req.RunMode.FocusPaths) > 0 {
			refs = append([]string(nil), req.RunMode.FocusPaths...)
		}
		if err := ag.Queue(req.Value, refs, req.FollowUp); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = "queued"
	case "take_draft":
		resp.Message = ag.TakeDraft()
	case "thinking_display":
		if err := ag.SetThinkingDisplay(strings.TrimSpace(req.Value)); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = ag.Snapshot().ThinkingDisplay
	case "toggle_latest_thinking":
		if ag.ToggleLatestThinking() {
			resp.Message = "toggled"
		}
	case "clear":
		if err := ag.Clear(); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = "cleared"
	case "compact":
		msg, err := ag.CompactWithFocus(ctx, req.Value)
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = msg
	case "rewind":
		if req.RestoreFiles != nil {
			pts := ag.ListRewindPoints()
			var target *RewindPoint
			val := strings.TrimSpace(req.Value)
			for i := range pts {
				if val == "" || pts[i].ID == val || pts[i].CheckpointID == val || pts[i].BeforeNodeID == val {
					target = &pts[i]
					break
				}
			}
			if target != nil {
				msg, err := ag.RewindToPoint(ctx, *target, *req.RestoreFiles)
				if err != nil {
					return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
				}
				resp.Message = msg
				break
			}
		}
		msg, err := ag.RewindTo(ctx, req.Value)
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = msg
	case "resume":
		sid := strings.TrimSpace(req.Value)
		if sid == "" {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "session id is required for resume")
		}
		if strings.EqualFold(sid, "latest") {
			sessions, err := ag.ListSessions(1)
			if err != nil || len(sessions) == 0 {
				return OpResult{}, appport.NewError(appport.CodeNotFound, "no saved sessions to resume")
			}
			sid = sessions[0].SessionID
		}
		if err := ag.ResumeSession(sid); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = "resumed " + sid
	case "list_sessions":
		sessions, err := ag.ListSessions(30)
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		out := make([]appport.AgentSessionSummary, 0, len(sessions))
		for _, s := range sessions {
			updated := ""
			if !s.UpdatedAt.IsZero() {
				updated = s.UpdatedAt.UTC().Format(time.RFC3339)
			}
			out = append(out, appport.AgentSessionSummary{
				ID:           s.SessionID,
				Title:        s.Title,
				ProviderID:   s.Provider,
				Model:        s.Model,
				MessageCount: s.MessageCount,
				UpdatedAt:    updated,
			})
		}
		resp.Sessions = out
	case "list_rewinds":
		pts := ag.ListRewindPoints()
		out := make([]appport.RewindPointInfo, 0, len(pts))
		for _, pt := range pts {
			created := ""
			if !pt.CreatedAt.IsZero() {
				created = pt.CreatedAt.UTC().Format(time.RFC3339)
			}
			out = append(out, appport.RewindPointInfo{
				ID:           pt.ID,
				CheckpointID: pt.CheckpointID,
				BeforeNodeID: pt.BeforeNodeID,
				Prompt:       pt.Prompt,
				CreatedAt:    created,
				FilesCount:   pt.FilesCount,
				Files:        append([]string(nil), pt.Files...),
			})
		}
		resp.RewindPoints = out
	case "effort":
		if err := ag.SetReasoningEffort(strings.TrimSpace(req.Value)); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = ag.Snapshot().ReasoningEffort
	case "verify":
		if err := ag.SetAutoVerify(strings.TrimSpace(req.Value)); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = strings.TrimSpace(req.Value)
	case "run_mode":
		msg, err := executeRunModeOp(ag, req.RunMode)
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = msg
	case "search_sessions":
		limit := req.Limit
		if limit <= 0 {
			limit = 20
		}
		hits, err := ag.SearchSessions(contract.SessionSearchOptions{
			Query:         strings.TrimSpace(req.Value),
			AllWorkspaces: req.AllWorkspaces,
			Limit:         limit,
		})
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		out := make([]appport.AgentSessionSearchHit, 0, len(hits))
		for _, h := range hits {
			upd := ""
			if !h.UpdatedAt.IsZero() {
				upd = h.UpdatedAt.UTC().Format(time.RFC3339)
			}
			out = append(out, appport.AgentSessionSearchHit{
				SessionID:    h.SessionID,
				Title:        h.Title,
				Snippet:      h.Snippet,
				UpdatedAt:    upd,
				WorkspaceKey: h.WorkspaceHash,
			})
		}
		resp.SearchHits = out
	case "slash_commands":
		cmds := ag.AvailableSlashCommands()
		out := make([]appport.SlashCommandInfo, 0, len(cmds))
		for _, c := range cmds {
			out = append(out, appport.SlashCommandInfo{
				Name:        c.Name,
				Description: c.Description,
			})
		}
		resp.SlashCommands = out
	case "mcp_status":
		statuses := ag.MCPStatus()
		out := make([]appport.MCPServerStatusInfo, 0, len(statuses))
		for _, s := range statuses {
			name := s.ID
			if name == "" {
				name = s.ServerName
			}
			out = append(out, appport.MCPServerStatusInfo{
				Name:      name,
				Transport: s.Config.Transport,
				Status:    s.State,
				Error:     s.LastError,
				ToolCount: len(s.Tools),
			})
		}
		resp.MCPServers = out
	case "mcp_reconnect":
		msg, err := ag.ReconnectMCPServer(ctx, strings.TrimSpace(req.Value))
		if err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = msg
	default:
		return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown agent op "+req.Op)
	}
	return resp, nil
}

func executeRunModeOp(ag *AgentController, rm *appport.AgentRunModeRequest) (string, error) {
	if rm == nil {
		return "", appport.NewError(appport.CodeInvalidArgument, "runMode payload is required")
	}
	kind := strings.ToLower(strings.TrimSpace(rm.Kind))
	act := strings.ToLower(strings.TrimSpace(rm.Action))
	switch kind {
	case "goal":
		switch act {
		case "start":
			cfg := contract.GoalConfig{
				Objective:      strings.TrimSpace(rm.Prompt),
				VerifyCmd:      strings.TrimSpace(rm.VerifyCmd),
				MaxIterations:  rm.MaxIterations,
				MaxCostUSD:     rm.MaxCostUSD,
				VerifySubagent: rm.VerifySubagent,
			}
			if rawTO := strings.TrimSpace(rm.Timeout); rawTO != "" {
				d, err := time.ParseDuration(rawTO)
				if err != nil || d <= 0 {
					return "", appport.NewError(appport.CodeInvalidArgument, "invalid goal timeout "+rm.Timeout)
				}
				cfg.Timeout = d
			}
			if err := ag.StartGoal(cfg, rm.FocusPaths); err != nil {
				return "", err
			}
			return "goal started", nil
		case "pause":
			return "goal pausing", ag.PauseGoal()
		case "resume":
			return "goal resumed", ag.ResumeGoal(rm.ExtraIters)
		case "stop":
			return "goal stopped", ag.StopGoal()
		default:
			return "", appport.NewError(appport.CodeInvalidArgument, "unknown goal action "+act)
		}
	case "loop":
		switch act {
		case "start":
			lk := contract.LoopKindContinuous
			var interval time.Duration
			if strings.EqualFold(rm.LoopKind, "periodic") || strings.TrimSpace(rm.Interval) != "" {
				lk = contract.LoopKindPeriodic
				if strings.TrimSpace(rm.Interval) != "" {
					d, err := time.ParseDuration(strings.TrimSpace(rm.Interval))
					if err != nil || d <= 0 {
						return "", appport.NewError(appport.CodeInvalidArgument, "invalid loop interval "+rm.Interval)
					}
					interval = d
				} else {
					interval = 5 * time.Minute
				}
			}
			cfg := contract.LoopConfig{
				Prompt:        strings.TrimSpace(rm.Prompt),
				Kind:          lk,
				Interval:      interval,
				MaxIterations: rm.MaxIterations,
				UntilCmd:      strings.TrimSpace(rm.UntilCmd),
				UntilMatch:    strings.TrimSpace(rm.UntilMatch),
				FreshContext:  rm.FreshContext,
			}
			if err := ag.StartLoop(cfg); err != nil {
				return "", err
			}
			return "loop started", nil
		case "pause":
			return "loop paused", ag.PauseLoop()
		case "resume":
			return "loop resumed", ag.ResumeLoop()
		case "trigger":
			return "loop triggered", ag.TriggerLoopNow()
		case "stop":
			return "loop stopped", ag.StopLoop()
		default:
			return "", appport.NewError(appport.CodeInvalidArgument, "unknown loop action "+act)
		}
	default:
		return "", appport.NewError(appport.CodeInvalidArgument, "unknown run_mode kind "+kind+" (use goal|loop)")
	}
}
