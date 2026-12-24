// Package proto defines the pure-stdlib wire protocol, policy, and data models
// for Dodo multi-agent groups so CLI, MCP bridges, and clients can speak the
// group protocol without importing SQLite or internal/group storage.
package proto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

const (
	Action                        = "mux.group"
	MaxMessageBytes               = 32768
	MaxTopicBytes                 = 240
	DefaultMaxHops                = 3
	MaxAllowedHops                = 10
	DefaultReplyTimeoutSec        = 300
	MinReplyTimeoutSec            = 10
	MaxReplyTimeoutSec            = 3600
	DefaultContextMsgs            = 20
	DefaultContextBytes           = 12288
	DefaultGroupName              = "general"
	DefaultMemberCompactThreshold = 0.70
	MinMemberCompactThreshold     = 0.30
	MaxMemberCompactThreshold     = 0.95
	DefaultMemberCompactRounds    = 8
	MinMemberCompactRounds        = 2
	MaxMemberCompactRounds        = 100
	DefaultSearchLimit            = 30
	DefaultDecisionsLimit         = 20
)

// Dispatch statuses.
const (
	DispatchQueued     = "queued"
	DispatchDelivering = "delivering"
	DispatchWorking    = "working"
	DispatchPermission = "permission"
	DispatchReplied    = "replied"
	DispatchSkipped    = "skipped"
	DispatchTimeout    = "timeout"
	DispatchCancelled  = "cancelled"
	DispatchFailed     = "failed"
)

// Message intents and council pipeline constants.
const (
	IntentAny             = "any"
	IntentGoal            = "goal"
	IntentCallback        = "callback"
	IntentCritique        = "critique"
	IntentCouncil         = "council"
	MinCritiqueResponses  = 2
	CouncilStageInitial   = "stage1_independent"
	CouncilStageCritique  = "stage2_critique"
	CouncilStageSummary   = "stage3_summary"
	CouncilStageDone      = "completed"
	CouncilStageAborted   = "aborted"
	CouncilStageCancelled = "cancelled"
)

// Delegation batch & group goal defaults and statuses.
const (
	DefaultReportBackWaves     = 3
	MaxAllowedReportBackWaves  = 20
	DefaultGoalMaxWaves        = 6
	DefaultGoalMaxDispatches   = 32
	DefaultGoalRoundTimeoutSec = 1800

	BatchStatusWaiting    = "waiting"
	BatchStatusReviewing  = "reviewing"
	BatchStatusCompleted  = "completed"
	BatchStatusSuperseded = "superseded"
	BatchStatusCancelled  = "cancelled"
	BatchStatusPaused     = "paused"

	GroupGoalActive    = "active"
	GroupGoalPaused    = "paused"
	GroupGoalCompleted = "completed"
	GroupGoalCancelled = "cancelled"
)

// Sender types.
const (
	SenderHuman  = "human"
	SenderAgent  = "agent"
	SenderSystem = "system"
)

// Member sources.
const (
	SourceSpawned  = "spawned"
	SourceAttached = "attached"
)

// Worktree modes.
const (
	WorktreeShared   = "shared"
	WorktreeIsolated = "worktree"
)

// Dispatch modes.
const (
	DispatchModeParallel    = "parallel"
	DispatchModeSequential  = "sequential"
	DispatchModeIndependent = "independent"
)

// Capture sources.
const (
	CaptureHuman      = "human"
	CaptureNativeTool = "native_tool"
	CaptureNativeTurn = "native_turn"
	CaptureCLIReply   = "cli_reply"
	CaptureHookStop   = "hook_stop"
	CapturePTYCapture = "pty_capture"
	CaptureSystem     = "system"
)

var (
	ErrGroupNotFound    = errors.New("group not found")
	ErrMemberNotFound   = errors.New("group member not found")
	ErrMessageNotFound  = errors.New("group message not found")
	ErrDispatchNotFound = errors.New("group dispatch not found")
	ErrAliasTaken       = errors.New("group alias already taken")
	ErrGroupNameTaken   = errors.New("group name already exists")
	ErrGroupArchived    = errors.New("group is archived")
	ErrUnauthorized     = errors.New("caller is not authorized for this group action")

	aliasRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	groupNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

	reservedAliases = map[string]bool{
		"all":      true,
		"everyone": true,
		"human":    true,
		"system":   true,
		"here":     true,
	}
)

// GenHexID generates a short cryptographically random hex ID with prefix.
func GenHexID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", prefix, time.Now().UnixNano())))
		copy(b[:], sum[:6])
	}
	return prefix + hex.EncodeToString(b[:])
}

func NewGroupID() string     { return GenHexID("grp_") }
func NewMemberID() string    { return GenHexID("mbr_") }
func NewMessageCode() string { return GenHexID("gmsg_") }
func NewDispatchID() string  { return GenHexID("gdsp_") }

// NormalizeAlias trims whitespace, strips leading '@', and lowercases the alias.
func NormalizeAlias(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidAlias reports whether raw normalizes to a valid non-reserved member alias.
func ValidAlias(raw string) bool {
	a := NormalizeAlias(raw)
	if !aliasRe.MatchString(a) {
		return false
	}
	return !reservedAliases[a]
}

// SanitizeAlias converts an arbitrary label into a valid member alias slug.
func SanitizeAlias(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "@")
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == ' ' || r == '.' || r == ':':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 32 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" || reservedAliases[out] {
		return "agent"
	}
	return out
}

// NormalizeGroupName trims whitespace, strips leading '#', and lowercases.
func NormalizeGroupName(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "#")
	return strings.ToLower(strings.TrimSpace(s))
}

// ValidGroupName reports whether raw normalizes to a valid group slug.
func ValidGroupName(raw string) bool {
	return groupNameRe.MatchString(NormalizeGroupName(raw))
}

// IsTerminalDispatchStatus reports whether a dispatch status is final.
func IsTerminalDispatchStatus(status string) bool {
	switch status {
	case DispatchReplied, DispatchSkipped, DispatchTimeout, DispatchCancelled, DispatchFailed:
		return true
	default:
		return false
	}
}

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

// DefaultPolicy returns the recommended defaults.
func DefaultPolicy() GroupPolicy {
	return GroupPolicy{
		RequireMention:            true,
		MaxDispatchesPerRound:     12,
		MaxParallelAgents:         3,
		RoundTimeoutSec:           600,
		AllowAgentMentions:        true,
		AllowAgentPass:            true,
		ReportBackOnHandoff:       true,
		MaxReportBackWaves:        DefaultReportBackWaves,
		MaxAgentHops:              DefaultMaxHops,
		DispatchMode:              DispatchModeParallel,
		ReplyTimeoutSec:           DefaultReplyTimeoutSec,
		ContextWindowMsgs:         DefaultContextMsgs,
		ContextMaxBytes:           DefaultContextBytes,
		AutoRoundSummary:          false,
		RoundSummaryKeepRawRounds: 2,
		AutoCompactMembers:        false,
		MemberCompactThreshold:    DefaultMemberCompactThreshold,
		MemberCompactEveryRounds:  DefaultMemberCompactRounds,
	}
}

// Normalize clamps out-of-range fields on GroupPolicy to safe bounds.
func (p GroupPolicy) Normalize() GroupPolicy {
	def := DefaultPolicy()
	if p.MaxDispatchesPerRound <= 0 {
		p.MaxDispatchesPerRound = def.MaxDispatchesPerRound
	}
	if p.MaxParallelAgents <= 0 {
		p.MaxParallelAgents = def.MaxParallelAgents
	}
	if p.RoundTimeoutSec <= 0 {
		p.RoundTimeoutSec = def.RoundTimeoutSec
	}
	p.MaxDispatchesPerRound = min(p.MaxDispatchesPerRound, 128)
	p.MaxParallelAgents = min(p.MaxParallelAgents, 16)
	p.RoundTimeoutSec = min(p.RoundTimeoutSec, 86400)
	if p.MaxAgentHops < 0 {
		p.MaxAgentHops = 0
	}
	if p.MaxAgentHops > MaxAllowedHops {
		p.MaxAgentHops = MaxAllowedHops
	}
	if p.MaxReportBackWaves < 0 {
		p.MaxReportBackWaves = 0
	}
	if p.MaxReportBackWaves > MaxAllowedReportBackWaves {
		p.MaxReportBackWaves = MaxAllowedReportBackWaves
	}
	switch strings.ToLower(strings.TrimSpace(p.DispatchMode)) {
	case DispatchModeIndependent:
		p.DispatchMode = DispatchModeIndependent
	case DispatchModeSequential:
		p.DispatchMode = DispatchModeSequential
	default:
		p.DispatchMode = DispatchModeParallel
	}
	if p.ReplyTimeoutSec <= 0 {
		p.ReplyTimeoutSec = DefaultReplyTimeoutSec
	} else if p.ReplyTimeoutSec < MinReplyTimeoutSec {
		p.ReplyTimeoutSec = MinReplyTimeoutSec
	} else if p.ReplyTimeoutSec > MaxReplyTimeoutSec {
		p.ReplyTimeoutSec = MaxReplyTimeoutSec
	}
	if p.ContextWindowMsgs <= 0 {
		p.ContextWindowMsgs = DefaultContextMsgs
	} else if p.ContextWindowMsgs > 100 {
		p.ContextWindowMsgs = 100
	}
	if p.ContextMaxBytes <= 0 {
		p.ContextMaxBytes = DefaultContextBytes
	} else if p.ContextMaxBytes > 64*1024 {
		p.ContextMaxBytes = 64 * 1024
	}
	if p.RoundSummaryKeepRawRounds <= 0 {
		p.RoundSummaryKeepRawRounds = 2
	} else if p.RoundSummaryKeepRawRounds > 20 {
		p.RoundSummaryKeepRawRounds = 20
	}
	if math.IsNaN(p.MemberCompactThreshold) || math.IsInf(p.MemberCompactThreshold, 0) || p.MemberCompactThreshold <= 0 {
		p.MemberCompactThreshold = DefaultMemberCompactThreshold
	} else if p.MemberCompactThreshold < MinMemberCompactThreshold {
		p.MemberCompactThreshold = MinMemberCompactThreshold
	} else if p.MemberCompactThreshold > MaxMemberCompactThreshold {
		p.MemberCompactThreshold = MaxMemberCompactThreshold
	}
	if p.MemberCompactEveryRounds <= 0 {
		p.MemberCompactEveryRounds = DefaultMemberCompactRounds
	} else if p.MemberCompactEveryRounds < MinMemberCompactRounds {
		p.MemberCompactEveryRounds = MinMemberCompactRounds
	} else if p.MemberCompactEveryRounds > MaxMemberCompactRounds {
		p.MemberCompactEveryRounds = MaxMemberCompactRounds
	}
	return p
}

// CanPassDispatch reports whether an agent is permitted to opt out on trigger.
func CanPassDispatch(pol GroupPolicy, trigger Message) bool {
	if !pol.AllowAgentPass || pol.DispatchMode == DispatchModeIndependent {
		return false
	}
	switch trigger.Intent {
	case "summary", IntentCritique, IntentCouncil, IntentCallback, IntentGoal:
		return false
	}
	return true
}

// PendingTarget pins a deferred handoff to its original membership and pane.
type PendingTarget struct {
	MemberID string `json:"memberId"`
	PaneUID  string `json:"paneUid"`
}

// PendingTrigger records one deferred handoff.
type PendingTrigger struct {
	RoundSeq       int64           `json:"roundSeq"`
	Reason         string          `json:"reason"`
	HopDepth       int             `json:"hopDepth"`
	Targets        []PendingTarget `json:"targets"`
	TriggerMsgSeq  int64           `json:"triggerMsgSeq"`
	TriggerMsgCode string          `json:"triggerMsgCode"`
	SenderAlias    string          `json:"senderAlias"`
	TargetAliases  []string        `json:"targetAliases"`
}

// LoopGuardState tracks consecutive agent-to-agent hops and pause status.
type LoopGuardState struct {
	ConsecutiveHops int              `json:"consecutiveHops"`
	Paused          bool             `json:"paused"`
	PauseReason     string           `json:"pauseReason,omitempty"`
	Pending         []PendingTrigger `json:"pending,omitempty"`
}

// ForRound returns the subset of pending loop-guard triggers belonging to root.
func (l LoopGuardState) ForRound(root int64) LoopGuardState {
	var r LoopGuardState
	for _, p := range l.Pending {
		if p.RoundSeq == root {
			r.Paused = true
			r.PauseReason = p.Reason
			r.ConsecutiveHops = max(r.ConsecutiveHops, p.HopDepth)
			r.Pending = append(r.Pending, p)
		}
	}
	return r
}

// Group is a multi-agent chat channel scoped to a project.
type Group struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Topic       string         `json:"topic,omitempty"`
	WorkspaceID int            `json:"workspaceId,omitempty"`
	Policy      GroupPolicy    `json:"policy"`
	LoopGuard   LoopGuardState `json:"loopGuard"`
	Archived    bool           `json:"archived,omitempty"`
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
	MemberCount int            `json:"memberCount,omitempty"`
	MsgCount    int            `json:"msgCount,omitempty"`
}

// Member represents an agent belonging to a group.
type Member struct {
	ID               string    `json:"id"`
	GroupID          string    `json:"groupId"`
	Alias            string    `json:"alias"`
	AgentID          string    `json:"agentId"`
	DisplayName      string    `json:"displayName"`
	Role             string    `json:"role,omitempty"`
	Source           string    `json:"source"`
	PaneUID          string    `json:"paneUid,omitempty"`
	WorkspaceUID     string    `json:"workspaceUid,omitempty"`
	WorktreeMode     string    `json:"worktreeMode"`
	ManagedHidden    bool      `json:"managedHidden"`
	ProviderOverride string    `json:"providerOverride,omitempty"`
	ModelOverride    string    `json:"modelOverride,omitempty"`
	PrivilegeMode    string    `json:"privilegeMode,omitempty"`
	ReasoningEffort  string    `json:"reasoningEffort,omitempty"`
	Admin            bool      `json:"admin,omitempty"`
	SkipHistory      bool      `json:"skipHistory,omitempty"`
	LastSeenSeq      int64     `json:"lastSeenSeq"`
	JoinedAt         time.Time `json:"joinedAt"`

	LaunchWarning   string `json:"launchWarning,omitempty"`
	SessionResumed  bool   `json:"sessionResumed,omitempty"`
	EffectiveModel  string `json:"effectiveModel,omitempty"`
	EffectiveEffort string `json:"effectiveEffort,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
	Status          string `json:"status,omitempty"`
	Tool            string `json:"tool,omitempty"`
	InputTokens     int    `json:"inputTokens,omitempty"`
	OutputTokens    int    `json:"outputTokens,omitempty"`
	Hooked          bool   `json:"hooked,omitempty"`
	PaneRef         string `json:"paneRef,omitempty"`
}

// FileRef represents a parsed @path[:L1[-L2]] code reference inside a message.
type FileRef struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine,omitempty"`
	EndLine   int    `json:"endLine,omitempty"`
}

// Message is one chronological entry in a group's conversation log.
type Message struct {
	RoundSeq      int64     `json:"roundSeq"`
	Intent        string    `json:"intent,omitempty"`
	Seq           int64     `json:"seq"`
	GroupSeq      int64     `json:"groupSeq"`
	Code          string    `json:"code"`
	GroupID       string    `json:"groupId"`
	SenderType    string    `json:"senderType"`
	SenderAlias   string    `json:"senderAlias"`
	SenderAgentID string    `json:"senderAgentId,omitempty"`
	SenderPaneUID string    `json:"senderPaneUid,omitempty"`
	ReplyToSeq    int64     `json:"replyToSeq,omitempty"`
	ReplyToCode   string    `json:"replyToCode,omitempty"`
	Mentions      []string  `json:"mentions,omitempty"`
	Attachments   []FileRef `json:"attachments,omitempty"`
	Body          string    `json:"body"`
	CaptureSource string    `json:"captureSource"`
	HopDepth      int       `json:"hopDepth,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
}

// Dispatch tracks one targeted invocation of a group member triggered by a message.
type Dispatch struct {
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

// AgentCandidate describes an agent discoverable for joining a group.
type AgentCandidate struct {
	Unavailable    string `json:"unavailable,omitempty"`
	Kind           string `json:"kind"`
	AgentID        string `json:"agentId"`
	DisplayName    string `json:"displayName"`
	SuggestedAlias string `json:"suggestedAlias"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	Branch         string `json:"branch,omitempty"`
	State          string `json:"state,omitempty"`
	BinaryPath     string `json:"binaryPath,omitempty"`
	SupportsHook   bool   `json:"supportsHook"`
	Hooked         bool   `json:"hooked"`
	AlreadyInGroup string `json:"alreadyInGroup,omitempty"`
}
