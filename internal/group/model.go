package group

import (
	groupproto "dodo/internal/group/proto"
)

const (
	Action                        = groupproto.Action
	MaxMessageBytes               = groupproto.MaxMessageBytes
	MaxTopicBytes                 = groupproto.MaxTopicBytes
	DefaultMaxHops                = groupproto.DefaultMaxHops
	MaxAllowedHops                = groupproto.MaxAllowedHops
	DefaultReplyTimeoutSec        = groupproto.DefaultReplyTimeoutSec
	MinReplyTimeoutSec            = groupproto.MinReplyTimeoutSec
	MaxReplyTimeoutSec            = groupproto.MaxReplyTimeoutSec
	DefaultContextMsgs            = groupproto.DefaultContextMsgs
	DefaultContextBytes           = groupproto.DefaultContextBytes
	DefaultGroupName              = groupproto.DefaultGroupName
	DefaultMemberCompactThreshold = groupproto.DefaultMemberCompactThreshold
	MinMemberCompactThreshold     = groupproto.MinMemberCompactThreshold
	MaxMemberCompactThreshold     = groupproto.MaxMemberCompactThreshold
	DefaultMemberCompactRounds    = groupproto.DefaultMemberCompactRounds
	MinMemberCompactRounds        = groupproto.MinMemberCompactRounds
	MaxMemberCompactRounds        = groupproto.MaxMemberCompactRounds

	DispatchQueued     = groupproto.DispatchQueued
	DispatchDelivering = groupproto.DispatchDelivering
	DispatchWorking    = groupproto.DispatchWorking
	DispatchPermission = groupproto.DispatchPermission
	DispatchReplied    = groupproto.DispatchReplied
	DispatchSkipped    = groupproto.DispatchSkipped
	DispatchTimeout    = groupproto.DispatchTimeout
	DispatchCancelled  = groupproto.DispatchCancelled
	DispatchFailed     = groupproto.DispatchFailed

	IntentAny      = groupproto.IntentAny
	IntentGoal     = groupproto.IntentGoal
	IntentCallback = groupproto.IntentCallback

	DefaultReportBackWaves     = groupproto.DefaultReportBackWaves
	MaxAllowedReportBackWaves  = groupproto.MaxAllowedReportBackWaves
	DefaultGoalMaxWaves        = groupproto.DefaultGoalMaxWaves
	DefaultGoalMaxDispatches   = groupproto.DefaultGoalMaxDispatches
	DefaultGoalRoundTimeoutSec = groupproto.DefaultGoalRoundTimeoutSec

	BatchStatusWaiting    = groupproto.BatchStatusWaiting
	BatchStatusReviewing  = groupproto.BatchStatusReviewing
	BatchStatusCompleted  = groupproto.BatchStatusCompleted
	BatchStatusSuperseded = groupproto.BatchStatusSuperseded
	BatchStatusCancelled  = groupproto.BatchStatusCancelled
	BatchStatusPaused     = groupproto.BatchStatusPaused

	GroupGoalActive    = groupproto.GroupGoalActive
	GroupGoalPaused    = groupproto.GroupGoalPaused
	GroupGoalCompleted = groupproto.GroupGoalCompleted
	GroupGoalCancelled = groupproto.GroupGoalCancelled

	SenderHuman  = groupproto.SenderHuman
	SenderAgent  = groupproto.SenderAgent
	SenderSystem = groupproto.SenderSystem

	SourceSpawned  = groupproto.SourceSpawned
	SourceAttached = groupproto.SourceAttached

	WorktreeShared   = groupproto.WorktreeShared
	WorktreeIsolated = groupproto.WorktreeIsolated

	DispatchModeParallel    = groupproto.DispatchModeParallel
	DispatchModeSequential  = groupproto.DispatchModeSequential
	DispatchModeIndependent = groupproto.DispatchModeIndependent

	CaptureHuman      = groupproto.CaptureHuman
	CaptureNativeTool = groupproto.CaptureNativeTool
	CaptureNativeTurn = groupproto.CaptureNativeTurn
	CaptureCLIReply   = groupproto.CaptureCLIReply
	CaptureHookStop   = groupproto.CaptureHookStop
	CapturePTYCapture = groupproto.CapturePTYCapture
	CaptureSystem     = groupproto.CaptureSystem
)

var (
	ErrGroupNotFound    = groupproto.ErrGroupNotFound
	ErrMemberNotFound   = groupproto.ErrMemberNotFound
	ErrMessageNotFound  = groupproto.ErrMessageNotFound
	ErrDispatchNotFound = groupproto.ErrDispatchNotFound
	ErrAliasTaken       = groupproto.ErrAliasTaken
	ErrGroupNameTaken   = groupproto.ErrGroupNameTaken
	ErrGroupArchived    = groupproto.ErrGroupArchived
	ErrUnauthorized     = groupproto.ErrUnauthorized
)

type (
	GroupPolicy    = groupproto.GroupPolicy
	PendingTarget  = groupproto.PendingTarget
	PendingTrigger = groupproto.PendingTrigger
	LoopGuardState = groupproto.LoopGuardState
	Group          = groupproto.Group
	Member         = groupproto.Member
	FileRef        = groupproto.FileRef
	Message        = groupproto.Message
	Dispatch       = groupproto.Dispatch
	AgentCandidate = groupproto.AgentCandidate
)

func genHexID(prefix string) string               { return groupproto.GenHexID(prefix) }
func NewGroupID() string                          { return groupproto.NewGroupID() }
func NewMemberID() string                         { return groupproto.NewMemberID() }
func NewMessageCode() string                      { return groupproto.NewMessageCode() }
func NewDispatchID() string                       { return groupproto.NewDispatchID() }
func NormalizeAlias(raw string) string            { return groupproto.NormalizeAlias(raw) }
func ValidAlias(raw string) bool                  { return groupproto.ValidAlias(raw) }
func SanitizeAlias(raw string) string             { return groupproto.SanitizeAlias(raw) }
func NormalizeGroupName(raw string) string        { return groupproto.NormalizeGroupName(raw) }
func ValidGroupName(raw string) bool              { return groupproto.ValidGroupName(raw) }
func IsTerminalDispatchStatus(status string) bool { return groupproto.IsTerminalDispatchStatus(status) }
func DefaultPolicy() GroupPolicy                  { return groupproto.DefaultPolicy() }
func CanPassDispatch(pol GroupPolicy, trig Message) bool {
	return groupproto.CanPassDispatch(pol, trig)
}
