package group

import (
	"encoding/json"

	groupproto "dodo/internal/group/proto"
)

type (
	AddMemberRequest   = groupproto.AddMemberRequest
	PostResult         = groupproto.PostResult
	SettleResult       = groupproto.SettleResult
	DelegationBatch    = groupproto.DelegationBatch
	DelegationItem     = groupproto.DelegationItem
	GroupGoal          = groupproto.GroupGoal
	GroupGoalInput     = groupproto.GroupGoalInput
	GroupGoalResult    = groupproto.GroupGoalResult
	PassInput          = groupproto.PassInput
	PassResult         = groupproto.PassResult
	ClaimInput         = groupproto.ClaimInput
	ClaimResult        = groupproto.ClaimResult
	Request            = groupproto.Request
	PolicyPatch        = groupproto.PolicyPatch
	StoredRoundSummary = groupproto.StoredRoundSummary
	DispatchLive       = groupproto.DispatchLive
	WakeMemberFailure  = groupproto.WakeMemberFailure
	WakeResult         = groupproto.WakeResult
	HideResult         = groupproto.HideResult
	Response           = groupproto.Response
)

// PostInput is the engine input for appending a message and evaluating routing.
type PostInput struct {
	retryID          string
	Intent           string
	Target           string
	Targets          []string
	Discuss          bool
	Any              bool
	ForceIndependent bool
	GroupRef         string
	SenderType       string // "human" | "agent" | "system"
	SenderAlias      string
	SenderAgentID    string
	SenderPaneUID    string
	ReplyToRef       string
	Body             string
	CaptureSource    string
	HopDepth         int
	HandoffTo        []string
	HandoffExplicit  bool
	ReportBack       *bool
	// BypassRequireMention overrides Policy.RequireMention when explicitly set by caller.
	BypassRequireMention bool
}

// SettleInput settles an active dispatch with an agent's reply.
type SettleInput struct {
	HandoffTo       []string
	HandoffExplicit bool
	MarkedEnvelope  bool
	ReportBack      *bool
	GroupRef        string
	DispatchID      string
	MemberID        string
	MemberAlias     string
	PaneUID         string
	ReplyToRef      string
	Body            string
	CaptureSource   string
}

func marshalJSONOr(v any, fallback string) []byte {
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return []byte(fallback)
	}
	return b
}
