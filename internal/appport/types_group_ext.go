package appport

import (
	"context"
	"time"
)

// --- Extended Group Domain Models (pure stdlib DTOs aligned with group/proto) ---

// GroupPolicy configures routing, Loop Guard, and context windowing for a group.
type GroupPolicy struct {
	RoundTimeoutSec           int     `json:"roundTimeoutSec"`
	MaxParallelAgents         int     `json:"maxParallelAgents"`
	MaxDispatchesPerRound     int     `json:"maxDispatchesPerRound"`
	AutoAgentMentions         bool    `json:"autoAgentMentions"`
	AllowAgentBroadcast       bool    `json:"allowAgentBroadcast"`
	AllowAgentPass            bool    `json:"allowAgentPass"`
	ReportBackOnHandoff       bool    `json:"reportBackOnHandoff"`
	MaxReportBackWaves        int     `json:"maxReportBackWaves"`
	RequireMention            bool    `json:"requireMention"`
	AllowAgentMentions        bool    `json:"allowAgentMentions"`
	MaxAgentHops              int     `json:"maxAgentHops"`
	DispatchMode              string  `json:"dispatchMode"`
	ReplyTimeoutSec           int     `json:"replyTimeoutSec"`
	ContextWindowMsgs         int     `json:"contextWindowMsgs"`
	ContextMaxBytes           int     `json:"contextMaxBytes"`
	AutoRoundSummary          bool    `json:"autoRoundSummary,omitempty"`
	RoundSummaryKeepRawRounds int     `json:"roundSummaryKeepRawRounds,omitempty"`
	AutoCompactMembers        bool    `json:"autoCompactMembers,omitempty"`
	MemberCompactThreshold    float64 `json:"memberCompactThreshold,omitempty"`
	MemberCompactEveryRounds  int     `json:"memberCompactEveryRounds,omitempty"`
}

// GroupPolicyPatch performs partial updates onto a GroupPolicy.
type GroupPolicyPatch struct {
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

// GroupPendingTarget identifies one deferred member/pane target inside Loop Guard state.
type GroupPendingTarget struct {
	MemberID string `json:"memberId"`
	PaneUID  string `json:"paneUid"`
}

// GroupPendingTrigger describes a paused agent-to-agent handoff pending operator continue.
type GroupPendingTrigger struct {
	RoundSeq       int64                `json:"roundSeq"`
	Reason         string               `json:"reason"`
	HopDepth       int                  `json:"hopDepth"`
	Targets        []GroupPendingTarget `json:"targets"`
	TriggerMsgSeq  int64                `json:"triggerMsgSeq"`
	TriggerMsgCode string               `json:"triggerMsgCode"`
	SenderAlias    string               `json:"senderAlias"`
	TargetAliases  []string             `json:"targetAliases"`
}

// GroupLoopGuardState summarizes Loop Guard hops and pause triggers on a group or round.
type GroupLoopGuardState struct {
	ConsecutiveHops int                   `json:"consecutiveHops"`
	Paused          bool                  `json:"paused"`
	PauseReason     string                `json:"pauseReason,omitempty"`
	Pending         []GroupPendingTrigger `json:"pending,omitempty"`
}

// GroupFileRef represents a parsed @path[:L1[-L2]] attachment reference inside a group message.
type GroupFileRef struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine,omitempty"`
	EndLine   int    `json:"endLine,omitempty"`
}

// GroupDispatch tracks one targeted invocation of a group member.
type GroupDispatch struct {
	ID             string    `json:"id"`
	GroupID        string    `json:"groupId"`
	TriggerMsgSeq  int64     `json:"triggerMsgSeq"`
	TriggerMsgCode string    `json:"triggerMsgCode"`
	MemberID       string    `json:"memberId"`
	MemberAlias    string    `json:"memberAlias"`
	PaneUID        string    `json:"paneUid"`
	Status         string    `json:"status"`
	HopDepth       int       `json:"hopDepth"`
	ReplyMsgSeq    int64     `json:"replyMsgSeq,omitempty"`
	CaptureSource  string    `json:"captureSource,omitempty"`
	ErrorText      string    `json:"errorText,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	StartedAt      time.Time `json:"startedAt,omitempty"`
	FinishedAt     time.Time `json:"finishedAt,omitempty"`
}

// GroupDispatchLive is a transient snapshot of an in-flight group dispatch for timeline rendering.
type GroupDispatchLive struct {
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

// GroupRound captures one discussion round in a group.
type GroupRound struct {
	Mode       string                `json:"mode"`
	LoopGuard  GroupLoopGuardState   `json:"loopGuard"`
	Root       int64                 `json:"root"`
	Goal       *GroupGoal            `json:"goal,omitempty"`
	Messages   []GroupMessageSummary `json:"messages"`
	Dispatches []GroupDispatch       `json:"dispatches"`
	Budget     int                   `json:"budget"`
	Replied    int                   `json:"replied"`
	Skipped    int                   `json:"skipped,omitempty"`
	Active     int                   `json:"active"`
	Failed     int                   `json:"failed"`
	Deadline   time.Time             `json:"deadline"`
}

// GroupRoundSummary is a lightweight overview of a round for pickers.
type GroupRoundSummary struct {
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

// GroupCouncilStatus summarizes a 3-stage council pipeline round.
type GroupCouncilStatus struct {
	RoundSeq    int64    `json:"roundSeq"`
	RootCode    string   `json:"rootCode"`
	Stage       string   `json:"stage"`
	Anonymous   bool     `json:"anonymous"`
	Reviewers   []string `json:"reviewers,omitempty"`
	Chair       string   `json:"chair,omitempty"`
	Aborted     bool     `json:"aborted,omitempty"`
	AbortReason string   `json:"abortReason,omitempty"`
}

// GroupPresetMemberInfo describes one member template inside a group preset.
type GroupPresetMemberInfo struct {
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

// GroupPresetInfo describes an available group preset template.
type GroupPresetInfo struct {
	ID          string                  `json:"id"`
	Description string                  `json:"description,omitempty"`
	Topic       string                  `json:"topic,omitempty"`
	Policy      *GroupPolicyPatch       `json:"policy,omitempty"`
	Members     []GroupPresetMemberInfo `json:"members,omitempty"`
	Source      string                  `json:"source,omitempty"`
}

// GroupPresetMemberResult summarizes the launch outcome of one preset member.
type GroupPresetMemberResult struct {
	Alias   string `json:"alias"`
	AgentID string `json:"agentId"`
	Status  string `json:"status"`
	PaneRef string `json:"paneRef,omitempty"`
	Error   string `json:"error,omitempty"`
}

// GroupPresetCreateResult summarizes creating a group from a preset.
type GroupPresetCreateResult struct {
	PresetID string                    `json:"presetId"`
	Group    GroupSummary              `json:"group"`
	Added    []GroupMemberSummary      `json:"added,omitempty"`
	Results  []GroupPresetMemberResult `json:"results,omitempty"`
	Skipped  []GroupPresetMemberResult `json:"skipped,omitempty"`
}

// --- Extended Group Operation Requests & Results ---

// GroupHistoryRequest pages forward or backward through a group's messages.
type GroupHistoryRequest struct {
	Group     string `json:"group"`
	BeforeSeq int64  `json:"beforeSeq,omitempty"`
	SinceSeq  int64  `json:"sinceSeq,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// GroupHistoryResult returns paged group messages.
type GroupHistoryResult struct {
	Messages []GroupMessageSummary `json:"messages"`
	HasMore  bool                  `json:"hasMore,omitempty"`
}

// GroupDecisionRequest records a confirmed operator decision in a group.
type GroupDecisionRequest struct {
	Group         string   `json:"group"`
	RoundRef      string   `json:"round,omitempty"`
	Body          string   `json:"body"`
	SupersedeRefs []string `json:"supersedeRefs,omitempty"`
}

// GroupDecisionResult returns the recorded decision message and superseded references.
type GroupDecisionResult struct {
	Group           GroupSummary         `json:"group"`
	Message         *GroupMessageSummary `json:"message,omitempty"`
	SupersededCodes []string             `json:"supersededCodes,omitempty"`
}

// GroupDispatchesRequest fetches active dispatches or historical dispatches over a sequence range.
type GroupDispatchesRequest struct {
	Group      string `json:"group,omitempty"`
	FirstSeq   int64  `json:"firstSeq,omitempty"`
	LastSeq    int64  `json:"lastSeq,omitempty"`
	ActiveOnly bool   `json:"activeOnly,omitempty"`
}

// GroupLiveStateRequest fetches live transient telemetry for active group dispatches.
type GroupLiveStateRequest struct {
	Group      string   `json:"group,omitempty"`
	DispatchID string   `json:"dispatchId,omitempty"`
	Targets    []string `json:"targets,omitempty"`
}

// GroupUpdateMemberRequest updates an existing group member's configuration.
type GroupUpdateMemberRequest struct {
	Group            string `json:"group"`
	Member           string `json:"alias"`
	NewAlias         string `json:"newAlias,omitempty"`
	Role             string `json:"role,omitempty"`
	ClearRole        bool   `json:"clearRole,omitempty"`
	ProviderOverride string `json:"providerOverride,omitempty"`
	ModelOverride    string `json:"modelOverride,omitempty"`
	ClearModel       bool   `json:"clearModel,omitempty"`
	PrivilegeMode    string `json:"privilegeMode,omitempty"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	ClearEffort      bool   `json:"clearEffort,omitempty"`
	WorktreeMode     string `json:"worktreeMode,omitempty"`
	Admin            *bool  `json:"admin,omitempty"`
	SkipHistory      *bool  `json:"skipHistory,omitempty"`
	Restart          bool   `json:"restart,omitempty"`
}

// GroupCritiqueRequest starts a structured critique round.
type GroupCritiqueRequest struct {
	Group     string   `json:"group"`
	RoundRef  string   `json:"round,omitempty"`
	Targets   []string `json:"targets,omitempty"`
	Anonymous *bool    `json:"anonymous,omitempty"`
}

// GroupCouncilRequest starts a 3-stage council pipeline.
type GroupCouncilRequest struct {
	Group     string   `json:"group"`
	Reviewers []string `json:"reviewers"`
	Chair     string   `json:"chair"`
	Body      string   `json:"body"`
	Anonymous *bool    `json:"anonymous,omitempty"`
}

// GroupCouncilResult returns the created council pipeline status and initial dispatches.
type GroupCouncilResult struct {
	Group      *GroupSummary        `json:"group,omitempty"`
	Message    *GroupMessageSummary `json:"message,omitempty"`
	Dispatches []GroupDispatch      `json:"dispatches,omitempty"`
	Council    *GroupCouncilStatus  `json:"council,omitempty"`
}

// GroupGoalRequest starts an explicit /goal @coordinator round.
type GroupGoalRequest struct {
	Group       string            `json:"group"`
	Coordinator string            `json:"goalCoordinator"`
	Objective   string            `json:"body"`
	MaxWaves    int               `json:"maxWaves,omitempty"`
	PolicyPatch *GroupPolicyPatch `json:"policyPatch,omitempty"`
}

// GroupGoalResult returns the created goal and initial dispatch.
type GroupGoalResult struct {
	Group      *GroupSummary        `json:"group,omitempty"`
	Goal       *GroupGoal           `json:"goal,omitempty"`
	Message    *GroupMessageSummary `json:"message,omitempty"`
	Dispatches []GroupDispatch      `json:"dispatches,omitempty"`
}

// GroupStartTaskRequest starts an orchestrated worktree worker linked to a group round/message.
type GroupStartTaskRequest struct {
	Group     string `json:"group"`
	ReplyTo   string `json:"replyTo,omitempty"`
	RoundRef  string `json:"round,omitempty"`
	AgentID   string `json:"agentId"`
	Title     string `json:"title,omitempty"`
	Spec      string `json:"body"`
	RequestID string `json:"requestId,omitempty"`
}

// GroupStartTaskResult returns the started run/task IDs.
type GroupStartTaskResult struct {
	RunID  string `json:"runId"`
	TaskID string `json:"taskId"`
}

// GroupMemberModelsResult returns cached/discovered model IDs and supported reasoning effort levels.
type GroupMemberModelsResult struct {
	Models      []string            `json:"models,omitempty"`
	ModelLevels map[string][]string `json:"modelLevels,omitempty"`
	Warning     string              `json:"warning,omitempty"`
}

// GroupBindResult reports the group bound to a PaneGroup.
type GroupBindResult struct {
	Group   GroupSummary `json:"group"`
	PaneID  int          `json:"paneId,omitempty"`
	PaneUID string       `json:"paneUid,omitempty"`
}

// GroupAdvancedPort is an optional segregated extension of GroupPort for history paging,
// rounds, search, dispatches, live telemetry, presets, policy, decisions, export, and pane binding.
type GroupAdvancedPort interface {
	ListGroupsFiltered(ctx context.Context, includeArchived, archivedOnly bool) (GroupListResult, error)
	ListGroupPresets(ctx context.Context) ([]GroupPresetInfo, error)
	CreateGroupFromPreset(ctx context.Context, req GroupCreateRequest) (GroupPresetCreateResult, error)
	UpdateGroupPolicy(ctx context.Context, groupRef string, patch GroupPolicyPatch) (GroupSummary, error)
	GetGroupHistory(ctx context.Context, req GroupHistoryRequest) (GroupHistoryResult, error)
	GetGroupRound(ctx context.Context, groupRef, roundRef string) (GroupRound, error)
	ListRecentRounds(ctx context.Context, groupRef string, limit int) ([]GroupRoundSummary, error)
	SearchGroupMessages(ctx context.Context, groupRef, query string, limit int) ([]GroupMessageSummary, error)
	ListGroupDecisions(ctx context.Context, groupRef, roundRef string, limit int, includeSuperseded bool) ([]GroupMessageSummary, error)
	PostGroupDecision(ctx context.Context, req GroupDecisionRequest) (GroupDecisionResult, error)
	ListGroupDispatches(ctx context.Context, req GroupDispatchesRequest) ([]GroupDispatch, error)
	GetGroupLiveState(ctx context.Context, req GroupLiveStateRequest) ([]GroupDispatchLive, error)
	ExportGroupMarkdown(ctx context.Context, groupRef string) (string, error)
	BindGroupPane(ctx context.Context, paneID int, paneRef, groupID, title string) (GroupBindResult, error)
}

// GroupCollabPort is an optional segregated extension of GroupPort/GroupMemberPort for
// orchestration workflows, dispatch control, and full member lifecycle management.
type GroupCollabPort interface {
	SummarizeGroupRound(ctx context.Context, groupRef, roundRef, alias string) (GroupPostResult, error)
	CritiqueGroupRound(ctx context.Context, req GroupCritiqueRequest) (GroupPostResult, error)
	StartGroupCouncil(ctx context.Context, req GroupCouncilRequest) (GroupCouncilResult, error)
	StartGroupGoal(ctx context.Context, req GroupGoalRequest) (GroupGoalResult, error)
	StartGroupTask(ctx context.Context, req GroupStartTaskRequest) (GroupStartTaskResult, error)
	ContinueGroupRound(ctx context.Context, groupRef, roundRef string, extraHops int) (GroupPostResult, error)
	StopGroupDispatches(ctx context.Context, groupRef, roundRef, alias string) ([]GroupDispatch, error)
	RetryGroupDispatch(ctx context.Context, dispatchID string) (GroupPostResult, error)
	UpdateGroupMember(ctx context.Context, req GroupUpdateMemberRequest) (GroupMemberSummary, error)
	ReopenGroupMember(ctx context.Context, groupRef, alias string, hidden *bool) (GroupMemberSummary, error)
	WakeGroupMembersWithOpts(ctx context.Context, groupRef string, aliases []string, hidden *bool) (GroupWakeResult, error)
	HideGroupPane(ctx context.Context, groupRef, paneRef string) (GroupHideResult, error)
	CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error)
	GetGroupMemberModels(ctx context.Context, groupRef, agentID, binaryPath string) (GroupMemberModelsResult, error)
}
