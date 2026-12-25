package agentctrl

import (
	"context"
	"strings"
	"time"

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
		Risk:        p.Risk,
		CanAlways:   p.CanAlways(),
		Options:     opts,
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
	case "deny", "reject", "no", "n":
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
			Summary:    it.Summary,
			Detail:     it.Detail,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]appport.PermissionItem, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, PermissionToAppPort(wsID, paneID, perm))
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
		Items:                 items,
		Permissions:           perms,
	}
}

// OpRequest carries a transport-free agent control command targeting a single AgentController.
type OpRequest struct {
	Op         string
	Value      string
	ProviderID string
	FollowUp   bool
}

// OpResult carries the structured outcome of ExecuteOp.
type OpResult struct {
	OK           bool
	WorkspaceID  int
	PaneID       int
	Op           string
	Message      string
	Mode         string
	Model        string
	AgentID      string
	Capabilities *appport.AgentCapabilities
	Sessions     []appport.AgentSessionSummary
	RewindPoints []appport.RewindPointInfo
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
		if err := ag.Queue(req.Value, nil, req.FollowUp); err != nil {
			return OpResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		resp.Message = "queued"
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
	default:
		return OpResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown agent op "+req.Op+" (use cancel|mode|model|switch|queue|clear|compact|rewind|resume|capabilities|list_sessions|list_rewinds|effort|verify)")
	}
	return resp, nil
}
