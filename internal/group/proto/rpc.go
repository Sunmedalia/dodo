package proto

import (
	"fmt"
	"time"
)

// RoundSummary is a lightweight overview of a round for pickers and listings.
type RoundSummary struct {
	RootSeq       int64     `json:"rootSeq"`
	RootCode      string    `json:"rootCode"`
	Intent        string    `json:"intent,omitempty"`
	SenderType    string    `json:"senderType"`
	SenderAlias   string    `json:"senderAlias"`
	Body          string    `json:"body"`
	CreatedAt     time.Time `json:"createdAt"`
	MessageCount  int       `json:"messageCount"`
	DecisionCount int       `json:"decisionCount"`
	Replied       int       `json:"replied"`
	Active        int       `json:"active"`
	Failed        int       `json:"failed"`
}

// DispatchLive is a transient, read-only snapshot of an in-flight group
// dispatch (native agent or external CLI) for rendering live thinking, tool,
// streaming reply, and permission cards in the group chat timeline.
type DispatchLive struct {
	DispatchID      string    `json:"dispatchId"`
	MemberID        string    `json:"memberId,omitempty"`
	MemberAlias     string    `json:"memberAlias"`
	AgentID         string    `json:"agentId,omitempty"`
	PaneUID         string    `json:"paneUid,omitempty"`
	TriggerMsgCode  string    `json:"triggerMsgCode"`
	Status          string    `json:"status"`
	Phase           string    `json:"phase"`
	PhaseLabel      string    `json:"phaseLabel"`
	ThinkingPreview string    `json:"thinkingPreview,omitempty"`
	ToolSummary     string    `json:"toolSummary,omitempty"`
	ReplyPreview    string    `json:"replyPreview,omitempty"`
	PermissionText  string    `json:"permissionText,omitempty"`
	StartedAt       time.Time `json:"startedAt,omitempty"`
}

// CouncilStatus summarizes a 3-stage council pipeline round.
type CouncilStatus struct {
	RoundSeq    int64    `json:"roundSeq"`
	RootCode    string   `json:"rootCode"`
	Stage       string   `json:"stage"`
	Anonymous   bool     `json:"anonymous"`
	Reviewers   []string `json:"reviewers,omitempty"`
	Chair       string   `json:"chair,omitempty"`
	Aborted     bool     `json:"aborted,omitempty"`
	AbortReason string   `json:"abortReason,omitempty"`
}

// PresetMemberInfo describes a member template inside a group preset.
type PresetMemberInfo struct {
	Agent         string `json:"agent"`
	Alias         string `json:"alias,omitempty"`
	Role          string `json:"role,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Model         string `json:"model,omitempty"`
	PrivilegeMode string `json:"privilegeMode,omitempty"`
	Effort        string `json:"effort,omitempty"`
	Worktree      string `json:"worktree,omitempty"`
	Hidden        *bool  `json:"hidden,omitempty"`
	Admin         bool   `json:"admin,omitempty"`
}

// PresetInfo describes an available group preset returned by group.presets.
type PresetInfo struct {
	ID          string             `json:"id"`
	Description string             `json:"description,omitempty"`
	Topic       string             `json:"topic,omitempty"`
	Policy      *PolicyPatch       `json:"policy,omitempty"`
	Members     []PresetMemberInfo `json:"members,omitempty"`
	Source      string             `json:"source,omitempty"`
}

// PresetMemberResult summarizes the outcome for one preset member during creation.
type PresetMemberResult struct {
	Alias   string `json:"alias"`
	AgentID string `json:"agentId"`
	Status  string `json:"status"`
	PaneRef string `json:"paneRef,omitempty"`
	Error   string `json:"error,omitempty"`
}

// PresetCreateResult is returned when creating a group from a preset.
type PresetCreateResult struct {
	PresetID string               `json:"presetId"`
	Group    Group                `json:"group"`
	Added    []Member             `json:"added,omitempty"`
	Results  []PresetMemberResult `json:"results,omitempty"`
	Skipped  []PresetMemberResult `json:"skipped,omitempty"`
}

// Round captures one discussion round in a group.
type Round struct {
	Mode       string         `json:"mode"`
	LoopGuard  LoopGuardState `json:"loopGuard"`
	Root       int64          `json:"root"`
	Goal       *GroupGoal     `json:"goal,omitempty"`
	Messages   []Message      `json:"messages"`
	Dispatches []Dispatch     `json:"dispatches"`
	Budget     int            `json:"budget"`
	Replied    int            `json:"replied"`
	Skipped    int            `json:"skipped,omitempty"`
	Active     int            `json:"active"`
	Failed     int            `json:"failed"`
	Deadline   time.Time      `json:"deadline"`
}

// Status formats a concise human-readable summary of the round's progress.
func (r Round) Status() string {
	if r.Skipped > 0 {
		return fmt.Sprintf("Round #%d · %d/%d replied · %d passed · %d active · %d unsuccessful · budget %d/%d", r.Root, r.Replied, len(r.Dispatches), r.Skipped, r.Active, r.Failed, len(r.Dispatches), r.Budget)
	}
	return fmt.Sprintf("Round #%d · %d/%d replied · %d active · %d unsuccessful · budget %d/%d", r.Root, r.Replied, len(r.Dispatches), r.Active, r.Failed, len(r.Dispatches), r.Budget)
}

// AddMemberRequest specifies adding an agent via Attach or Spawn.
type AddMemberRequest struct {
	PrivilegeMode    string `json:"privilegeMode,omitempty"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	Group            string `json:"group"`
	AgentID          string `json:"agentId,omitempty"`
	Pane             string `json:"pane,omitempty"`
	Alias            string `json:"alias,omitempty"`
	Role             string `json:"role,omitempty"`
	Source           string `json:"source,omitempty"`
	WorktreeMode     string `json:"worktreeMode,omitempty"`
	ManagedHidden    *bool  `json:"managedHidden,omitempty"`
	ProviderOverride string `json:"providerOverride,omitempty"`
	ModelOverride    string `json:"modelOverride,omitempty"`
	Admin            bool   `json:"admin,omitempty"`
	SkipHistory      bool   `json:"skipHistory,omitempty"`
	AutoSuffixAlias  bool   `json:"autoSuffixAlias,omitempty"`
}

// PostResult returns the appended message, any created dispatches, and loop state.
type PostResult struct {
	Group           Group      `json:"group"`
	Message         Message    `json:"message"`
	Dispatches      []Dispatch `json:"dispatches,omitempty"`
	LoopPaused      bool       `json:"loopPaused,omitempty"`
	NoticeMessage   *Message   `json:"noticeMessage,omitempty"`
	UnknownMentions []string   `json:"unknownMentions,omitempty"`
	BatchID         string     `json:"batchId,omitempty"`
	Wave            int        `json:"wave,omitempty"`
}

// SettleResult returns the posted message, settled dispatch, and any downstream dispatches.
type SettleResult struct {
	Message       Message    `json:"message"`
	Dispatch      Dispatch   `json:"dispatch"`
	Settled       bool       `json:"settled"`
	Dispatches    []Dispatch `json:"dispatches,omitempty"`
	LoopPaused    bool       `json:"loopPaused,omitempty"`
	PauseReason   string     `json:"pauseReason,omitempty"`
	NoticeMessage *Message   `json:"noticeMessage,omitempty"`
	Warning       string     `json:"warning,omitempty"`
	BatchID       string     `json:"batchId,omitempty"`
	Wave          int        `json:"wave,omitempty"`
}

// DelegationBatch tracks one wave of delegated sub-tasks.
type DelegationBatch struct {
	ID                    string    `json:"id"`
	GroupID               string    `json:"groupId"`
	RoundSeq              int64     `json:"roundSeq"`
	ParentBatchID         string    `json:"parentBatchId,omitempty"`
	CoordinatorMemberID   string    `json:"coordinatorMemberId"`
	CoordinatorAlias      string    `json:"coordinatorAlias"`
	CoordinatorPaneUID    string    `json:"coordinatorPaneUid,omitempty"`
	CoordinatorDispatchID string    `json:"coordinatorDispatchId,omitempty"`
	TriggerMsgCode        string    `json:"triggerMsgCode"`
	Wave                  int       `json:"wave"`
	MaxWaves              int       `json:"maxWaves"`
	Status                string    `json:"status"`
	CallbackMsgCode       string    `json:"callbackMsgCode,omitempty"`
	CallbackDispatchID    string    `json:"callbackDispatchId,omitempty"`
	CreatedAt             time.Time `json:"createdAt"`
	UpdatedAt             time.Time `json:"updatedAt"`
}

// DelegationItem is one child dispatch or /task worker tracked by a DelegationBatch.
type DelegationItem struct {
	BatchID       string `json:"batchId"`
	DispatchID    string `json:"dispatchId,omitempty"`
	TaskID        string `json:"taskId,omitempty"`
	MemberID      string `json:"memberId,omitempty"`
	MemberAlias   string `json:"memberAlias,omitempty"`
	ItemStatus    string `json:"itemStatus,omitempty"`
	ResultMsgCode string `json:"resultMsgCode,omitempty"`
}

// GroupGoal tracks an explicit /goal @lead orchestration round.
type GroupGoal struct {
	RootCode            string    `json:"rootCode"`
	GroupID             string    `json:"groupId"`
	RoundSeq            int64     `json:"roundSeq"`
	CoordinatorMemberID string    `json:"coordinatorMemberId"`
	CoordinatorAlias    string    `json:"coordinatorAlias"`
	Objective           string    `json:"objective"`
	MaxWaves            int       `json:"maxWaves"`
	CurrentWave         int       `json:"currentWave"`
	Status              string    `json:"status"`
	Summary             string    `json:"summary,omitempty"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

// GroupGoalInput configures a new /goal @coordinator group round.
type GroupGoalInput struct {
	GroupRef              string
	SenderAlias           string
	Coordinator           string
	Objective             string
	MaxWaves              int
	MaxDispatchesPerRound int
	RoundTimeoutSec       int
}

// GroupGoalResult returns the created goal, root message, and initial dispatch.
type GroupGoalResult struct {
	Group      Group      `json:"group"`
	Goal       GroupGoal  `json:"goal"`
	Message    Message    `json:"message"`
	Dispatches []Dispatch `json:"dispatches,omitempty"`
}

// PassInput marks an active dispatch as skipped.
type PassInput struct {
	GroupRef      string
	DispatchID    string
	MemberID      string
	MemberAlias   string
	PaneUID       string
	Reason        string
	CaptureSource string
}

// PassResult reports the outcome of a SettlePass call.
type PassResult struct {
	Dispatch      Dispatch `json:"dispatch"`
	Settled       bool     `json:"settled"`
	AllPassed     bool     `json:"allPassed,omitempty"`
	NoticeMessage *Message `json:"noticeMessage,omitempty"`
}

// ClaimInput attempts to atomically claim an /any single-responder dispatch.
type ClaimInput struct {
	GroupRef    string
	DispatchID  string
	MemberID    string
	MemberAlias string
	PaneUID     string
}

// ClaimResult reports whether the caller won the /any claim lock.
type ClaimResult struct {
	Claimed          bool       `json:"claimed"`
	WinnerAlias      string     `json:"winnerAlias,omitempty"`
	Dispatch         Dispatch   `json:"dispatch"`
	Cancelled        []Dispatch `json:"cancelled,omitempty"`
	CancelledAliases []string   `json:"cancelledAliases,omitempty"`
}

// Request is the unified RPC payload for daemon.ActionMuxGroup.
type Request struct {
	HandoffTo         []string     `json:"handoffTo,omitempty"`
	HandoffExplicit   bool         `json:"handoffExplicit,omitempty"`
	RoundRef          string       `json:"round,omitempty"`
	Op                string       `json:"op"`
	Group             string       `json:"group,omitempty"`
	Name              string       `json:"name,omitempty"`
	Topic             string       `json:"topic,omitempty"`
	Preset            string       `json:"preset,omitempty"`
	IncludeArchived   bool         `json:"includeArchived,omitempty"`
	ArchivedOnly      bool         `json:"archivedOnly,omitempty"`
	WorkspaceID       int          `json:"workspaceId,omitempty"`
	Policy            *GroupPolicy `json:"policy,omitempty"`
	PolicyPatch       *PolicyPatch `json:"policyPatch,omitempty"`
	AgentID           string       `json:"agentId,omitempty"`
	Pane              string       `json:"pane,omitempty"`
	Alias             string       `json:"alias,omitempty"`
	NewAlias          string       `json:"newAlias,omitempty"`
	Role              string       `json:"role,omitempty"`
	ClearRole         bool         `json:"clearRole,omitempty"`
	Source            string       `json:"source,omitempty"`
	WorktreeMode      string       `json:"worktreeMode,omitempty"`
	ManagedHidden     *bool        `json:"managedHidden,omitempty"`
	ProviderOverride  string       `json:"providerOverride,omitempty"`
	ModelOverride     string       `json:"modelOverride,omitempty"`
	ClearModel        bool         `json:"clearModel,omitempty"`
	PrivilegeMode     string       `json:"privilegeMode,omitempty"`
	ReasoningEffort   string       `json:"reasoningEffort,omitempty"`
	ClearEffort       bool         `json:"clearEffort,omitempty"`
	Admin             *bool        `json:"admin,omitempty"`
	SkipHistory       *bool        `json:"skipHistory,omitempty"`
	Restart           bool         `json:"restart,omitempty"`
	AutoSuffixAlias   bool         `json:"autoSuffixAlias,omitempty"`
	ClosePane         bool         `json:"closePane,omitempty"`
	CallerPaneUID     string       `json:"callerPaneUid,omitempty"`
	CallerPaneRef     string       `json:"callerPaneRef,omitempty"`
	CallerIsMCP       bool         `json:"callerIsMcp,omitempty"`
	DispatchID        string       `json:"dispatchId,omitempty"`
	ReplyTo           string       `json:"replyTo,omitempty"`
	Discuss           bool         `json:"discuss,omitempty"`
	Any               bool         `json:"any,omitempty"`
	Reason            string       `json:"reason,omitempty"`
	Body              string       `json:"body,omitempty"`
	SinceSeq          int64        `json:"sinceSeq,omitempty"`
	BeforeSeq         int64        `json:"beforeSeq,omitempty"`
	Query             string       `json:"query,omitempty"`
	Limit             int          `json:"limit,omitempty"`
	ExtraHops         int          `json:"extraHops,omitempty"`
	Wait              bool         `json:"wait,omitempty"`
	TimeoutMs         int          `json:"timeoutMs,omitempty"`
	Targets           []string     `json:"targets,omitempty"`
	Reviewers         []string     `json:"reviewers,omitempty"`
	Chair             string       `json:"chair,omitempty"`
	Anonymous         *bool        `json:"anonymous,omitempty"`
	ReportBack        *bool        `json:"reportBack,omitempty"`
	GoalCoordinator   string       `json:"goalCoordinator,omitempty"`
	MaxWaves          int          `json:"maxWaves,omitempty"`
	SupersedeRefs     []string     `json:"supersedeRefs,omitempty"`
	IncludeSuperseded bool         `json:"includeSuperseded,omitempty"`
	FirstSeq          int64        `json:"firstSeq,omitempty"`
	LastSeq           int64        `json:"lastSeq,omitempty"`
	ActiveOnly        bool         `json:"activeOnly,omitempty"`
	PaneID            int          `json:"paneId,omitempty"`
	Title             string       `json:"title,omitempty"`
	RequestID         string       `json:"requestId,omitempty"`
	IncludeCatalog    bool         `json:"includeCatalog,omitempty"`
	BinaryPath        string       `json:"binaryPath,omitempty"`
}

// PolicyPatch supports partial updates to a GroupPolicy.
type PolicyPatch struct {
	RoundTimeoutSec           *int     `json:"roundTimeoutSec,omitempty"`
	MaxParallelAgents         *int     `json:"maxParallelAgents,omitempty"`
	MaxDispatchesPerRound     *int     `json:"maxDispatchesPerRound,omitempty"`
	AutoAgentMentions         *bool    `json:"autoAgentMentions,omitempty"`
	AllowAgentBroadcast       *bool    `json:"allowAgentBroadcast,omitempty"`
	AllowAgentPass            *bool    `json:"allowAgentPass,omitempty"`
	ReportBackOnHandoff       *bool    `json:"reportBackOnHandoff,omitempty"`
	MaxReportBackWaves        *int     `json:"maxReportBackWaves,omitempty"`
	RequireMention            *bool    `json:"requireMention,omitempty"`
	AllowAgentMentions        *bool    `json:"allowAgentMentions,omitempty"`
	MaxAgentHops              *int     `json:"maxAgentHops,omitempty"`
	DispatchMode              *string  `json:"dispatchMode,omitempty"`
	ReplyTimeoutSec           *int     `json:"replyTimeoutSec,omitempty"`
	ContextWindowMsgs         *int     `json:"contextWindowMsgs,omitempty"`
	ContextMaxBytes           *int     `json:"contextMaxBytes,omitempty"`
	AutoRoundSummary          *bool    `json:"autoRoundSummary,omitempty"`
	RoundSummaryKeepRawRounds *int     `json:"roundSummaryKeepRawRounds,omitempty"`
	AutoCompactMembers        *bool    `json:"autoCompactMembers,omitempty"`
	MemberCompactThreshold    *float64 `json:"memberCompactThreshold,omitempty"`
	MemberCompactEveryRounds  *int     `json:"memberCompactEveryRounds,omitempty"`
}

// Apply merges non-nil patch fields onto base and normalizes.
func (pp PolicyPatch) Apply(base GroupPolicy) GroupPolicy {
	if pp.RequireMention != nil {
		base.RequireMention = *pp.RequireMention
	}
	if pp.AllowAgentMentions != nil {
		base.AllowAgentMentions = *pp.AllowAgentMentions
	}
	if pp.MaxAgentHops != nil {
		base.MaxAgentHops = *pp.MaxAgentHops
	}
	if pp.DispatchMode != nil {
		base.DispatchMode = *pp.DispatchMode
	}
	if pp.ReplyTimeoutSec != nil {
		base.ReplyTimeoutSec = *pp.ReplyTimeoutSec
	}
	if pp.ContextWindowMsgs != nil {
		base.ContextWindowMsgs = *pp.ContextWindowMsgs
	}
	if pp.ContextMaxBytes != nil {
		base.ContextMaxBytes = *pp.ContextMaxBytes
	}
	if pp.AllowAgentBroadcast != nil {
		base.AllowAgentBroadcast = *pp.AllowAgentBroadcast
	}
	if pp.AllowAgentPass != nil {
		base.AllowAgentPass = *pp.AllowAgentPass
	}
	if pp.ReportBackOnHandoff != nil {
		base.ReportBackOnHandoff = *pp.ReportBackOnHandoff
	}
	if pp.MaxReportBackWaves != nil {
		base.MaxReportBackWaves = *pp.MaxReportBackWaves
	}
	if pp.AutoAgentMentions != nil {
		base.AutoAgentMentions = *pp.AutoAgentMentions
	}
	if pp.MaxDispatchesPerRound != nil {
		base.MaxDispatchesPerRound = *pp.MaxDispatchesPerRound
	}
	if pp.MaxParallelAgents != nil {
		base.MaxParallelAgents = *pp.MaxParallelAgents
	}
	if pp.RoundTimeoutSec != nil {
		base.RoundTimeoutSec = *pp.RoundTimeoutSec
	}
	if pp.AutoRoundSummary != nil {
		base.AutoRoundSummary = *pp.AutoRoundSummary
	}
	if pp.RoundSummaryKeepRawRounds != nil {
		base.RoundSummaryKeepRawRounds = *pp.RoundSummaryKeepRawRounds
	}
	if pp.AutoCompactMembers != nil {
		base.AutoCompactMembers = *pp.AutoCompactMembers
	}
	if pp.MemberCompactThreshold != nil {
		base.MemberCompactThreshold = *pp.MemberCompactThreshold
	}
	if pp.MemberCompactEveryRounds != nil {
		base.MemberCompactEveryRounds = *pp.MemberCompactEveryRounds
	}
	return base.Normalize()
}

// StoredRoundSummary represents a persisted L1 summary for one discussion round.
type StoredRoundSummary struct {
	GroupID     string    `json:"groupId"`
	RoundSeq    int64     `json:"roundSeq"`
	Source      string    `json:"source"`
	SummaryText string    `json:"summaryText"`
	SourceCode  string    `json:"sourceCode,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// WakeMemberFailure reports a single member that failed to reopen during group wake.
type WakeMemberFailure struct {
	MemberID string `json:"memberId"`
	Alias    string `json:"alias"`
	Error    string `json:"error"`
}

// WakeResult summarizes a batch WakeGroupMembers operation.
type WakeResult struct {
	GroupID       string              `json:"groupId"`
	Woken         []Member            `json:"woken,omitempty"`
	ResumedCount  int                 `json:"resumedCount,omitempty"`
	AlreadyOnline int                 `json:"alreadyOnline,omitempty"`
	AlreadyWaking int                 `json:"alreadyWaking,omitempty"`
	Failed        []WakeMemberFailure `json:"failed,omitempty"`
}

// HideResult summarizes a batch HideGroupSessions operation.
type HideResult struct {
	GroupID       string              `json:"groupId"`
	Hidden        []string            `json:"hidden,omitempty"`
	AlreadyHidden int                 `json:"alreadyHidden,omitempty"`
	Offline       int                 `json:"offline,omitempty"`
	Failed        []WakeMemberFailure `json:"failed,omitempty"`
}

// Response is the unified RPC response for daemon.ActionMuxGroup.
type Response struct {
	Round            *Round               `json:"round,omitempty"`
	OK               bool                 `json:"ok"`
	Group            *Group               `json:"group,omitempty"`
	Groups           []Group              `json:"groups,omitempty"`
	Member           *Member              `json:"member,omitempty"`
	Members          []Member             `json:"members,omitempty"`
	Candidates       []AgentCandidate     `json:"candidates,omitempty"`
	Message          *Message             `json:"message,omitempty"`
	NoticeMessage    *Message             `json:"noticeMessage,omitempty"`
	Messages         []Message            `json:"messages,omitempty"`
	HasMore          bool                 `json:"hasMore,omitempty"`
	Dispatch         *Dispatch            `json:"dispatch,omitempty"`
	Dispatches       []Dispatch           `json:"dispatches,omitempty"`
	TimedOut         bool                 `json:"timedOut,omitempty"`
	Settled          bool                 `json:"settled,omitempty"`
	Claimed          bool                 `json:"claimed,omitempty"`
	WinnerAlias      string               `json:"winnerAlias,omitempty"`
	AllPassed        bool                 `json:"allPassed,omitempty"`
	LoopPaused       bool                 `json:"loopPaused,omitempty"`
	PauseReason      string               `json:"pauseReason,omitempty"`
	Warning          string               `json:"warning,omitempty"`
	UnknownMentions  []string             `json:"unknownMentions,omitempty"`
	Cancelled        int                  `json:"cancelled,omitempty"`
	ResetMembers     int                  `json:"resetMembers,omitempty"`
	CompactedMembers int                  `json:"compactedMembers,omitempty"`
	Markdown         string               `json:"markdown,omitempty"`
	Presets          []PresetInfo         `json:"presets,omitempty"`
	PresetResult     *PresetCreateResult  `json:"presetResult,omitempty"`
	Council          *CouncilStatus       `json:"council,omitempty"`
	Goal             *GroupGoal           `json:"goal,omitempty"`
	BatchID          string               `json:"batchId,omitempty"`
	Wave             int                  `json:"wave,omitempty"`
	WakeResult       *WakeResult          `json:"wakeResult,omitempty"`
	HideResult       *HideResult          `json:"hideResult,omitempty"`
	SupersededCodes  []string             `json:"supersededCodes,omitempty"`
	RoundSummaries   []StoredRoundSummary `json:"roundSummaries,omitempty"`
	LiveStates       []DispatchLive       `json:"liveStates,omitempty"`
	RecentRounds     []RoundSummary       `json:"recentRounds,omitempty"`
	Models           []string             `json:"models,omitempty"`
	ModelLevels      map[string][]string  `json:"modelLevels,omitempty"`
	RunID            string               `json:"runId,omitempty"`
	TaskID           string               `json:"taskId,omitempty"`
	PaneID           int                  `json:"paneId,omitempty"`
	PaneUID          string               `json:"paneUid,omitempty"`
}
