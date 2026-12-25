package grouporch

import (
	"context"
	"time"

	"dodo/internal/core/agentctrl"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
)

// HookGraceWindow is the grace window before PTY capture after idle/stop events.
const HookGraceWindow = groupHookGraceWindow

// HasMarkedGroupOutcome reports whether text contains a completed BEGIN/END reply
// or a valid PASS marker for dispatch id.
func HasMarkedGroupOutcome(id, before, text string) bool {
	return hasMarkedGroupOutcome(id, before, text)
}

// GroupLaunchPrivilege resolves the effective default privilege mode for agent.
func GroupLaunchPrivilege(agent, mode string) string {
	return groupLaunchPrivilege(agent, mode)
}

// ValidateGroupPrivilege validates whether mode is supported for agent.
func ValidateGroupPrivilege(agent, mode string) error {
	return validateGroupPrivilege(agent, mode)
}

// GroupLaunchArgs builds external CLI launch arguments for agent, model, and effort.
func GroupLaunchArgs(agent, model, effort string) ([]string, error) {
	return groupLaunchArgs(agent, model, effort)
}

// DroidGroupSettings writes a temporary Droid session settings overlay file.
func DroidGroupSettings(model, effort string) (string, error) {
	return droidGroupSettings(model, effort)
}

// DispatchJob carries parameters for direct test invocation of dispatcher execution paths.
type DispatchJob struct {
	Ctx      context.Context
	Group    group.Group
	Trigger  group.Message
	Dispatch group.Dispatch
	Done     chan struct{}
}

func (j DispatchJob) toInternal() groupDispatchJob {
	return groupDispatchJob{
		ctx:      j.Ctx,
		g:        j.Group,
		trigger:  j.Trigger,
		dispatch: j.Dispatch,
		done:     j.Done,
	}
}

// RunJobForTest synchronously runs a single dispatch job on d.
func (d *Dispatcher) RunJobForTest(job DispatchJob) {
	d.runJob(job.toInternal())
}

// EnqueueJobForTest enqueues a single dispatch job onto its per-pane worker queue.
func (d *Dispatcher) EnqueueJobForTest(job DispatchJob) {
	d.enqueueOne(job.toInternal())
}

// RunNativeForTest invokes native turn dispatch directly for integration tests.
func (d *Dispatcher) RunNativeForTest(ctx context.Context, a *agentctrl.AgentController, job DispatchJob, envelope string, remaining time.Duration) {
	d.runNative(ctx, a, job.toInternal(), envelope, remaining)
}

// AcquireSlotForTest acquires a group concurrency slot.
func (d *Dispatcher) AcquireSlotForTest(ctx context.Context, g group.Group, triggerIntent string) bool {
	return d.acquire(ctx, g, triggerIntent)
}

// ReleaseSlotForTest releases a group concurrency slot.
func (d *Dispatcher) ReleaseSlotForTest(groupID string) {
	d.release(groupID)
}

// RunningSlotsForTest reports how many dispatch slots are currently held for groupID.
func (d *Dispatcher) RunningSlotsForTest(groupID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.running[groupID]
}

// SetActiveCancelForTest registers a cancellable active turn entry for testing.
func (d *Dispatcher) SetActiveCancelForTest(dispatchID, groupID, memberID string, root int64, cancel context.CancelFunc) {
	d.mu.Lock()
	if cancel == nil {
		delete(d.activeCancels, dispatchID)
	} else {
		d.activeCancels[dispatchID] = ownedGroupTurn{
			cancel:   cancel,
			groupID:  groupID,
			memberID: memberID,
			root:     root,
		}
	}
	d.mu.Unlock()
}

// SetReopeningForTest toggles the per-member reopening guard for concurrency tests.
func (d *Dispatcher) SetReopeningForTest(memberID string, active bool) {
	d.mu.Lock()
	if active {
		d.reopening[memberID] = true
	} else {
		delete(d.reopening, memberID)
	}
	d.mu.Unlock()
}

// UpdateGroupPreviewForTest sets the live streaming reply preview for a pending dispatch.
func (d *Dispatcher) UpdateGroupPreviewForTest(uid, id, body string) {
	d.updateGroupPreview(uid, id, body)
}

// UpdateGroupActivityForTest sets the live external activity line for a pending dispatch.
func (d *Dispatcher) UpdateGroupActivityForTest(uid, id, activity string) {
	d.updateGroupActivity(uid, id, activity)
}

// SetAutoCompactStateForTest injects a synthetic auto-compact tracker snapshot for testing.
func (d *Dispatcher) SetAutoCompactStateForTest(memberID string, st AutoCompactSnapshot) {
	d.mu.Lock()
	d.autoCompact[memberID] = &memberAutoCompactState{
		groupID:             st.GroupID,
		paneUID:             st.PaneUID,
		roundsSinceCompact:  st.RoundsSinceCompact,
		lastCompactedAt:     st.LastCompactedAt,
		inFlight:            st.InFlight,
		lastEvaluatedRound:  st.LastEvaluatedRound,
		lastEvaluatedMsgSeq: st.LastEvaluatedMsgSeq,
	}
	d.mu.Unlock()
}

// EnrichMembers populates live runtime telemetry fields on members.
func (s *Service) EnrichMembers(groupID string, members []group.Member) []group.Member {
	return s.enrichMembers(groupID, members)
}

// FlushGroupFeedbackForTest immediately flushes pending orchestration task feedback.
func (s *Service) FlushGroupFeedbackForTest(ctx context.Context, e *o.Engine) {
	s.flushGroupFeedback(ctx, e)
}

// PostGroupTaskFeedbackForTest posts durable feedback for one orchestration task snapshot.
func (s *Service) PostGroupTaskFeedbackForTest(ctx context.Context, e *o.Engine, runID string, snapshot *o.Task) {
	s.postGroupTaskFeedback(ctx, e, runID, snapshot)
}

// BuildGroupTaskFeedbackBody formats the structured worker feedback message body.
func (s *Service) BuildGroupTaskFeedbackBody(runID string, t *o.Task, diffStat string) string {
	return s.buildGroupTaskFeedbackBody(runID, t, diffStat)
}

// SettleFromPTYCaptureForTest settles a dispatch directly from captured PTY text in tests.
func (d *Dispatcher) SettleFromPTYCaptureForTest(dispID, beforeText, afterText, triggerLine string, marked bool) {
	d.settleFromPTYCapture(dispID, beforeText, afterText, triggerLine, marked)
}

// SettleMarkedOrHookForTest settles a dispatch directly from a hook message in tests.
func (d *Dispatcher) SettleMarkedOrHookForTest(ctx context.Context, id, hookMsg string, marked bool) bool {
	return d.settleMarkedOrHook(ctx, id, hookMsg, marked)
}

// TerminalBindingForTest returns a copy of memberID's current terminal binding.
func (d *Dispatcher) TerminalBindingForTest(memberID string) TerminalBinding {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.terminals[memberID]
}

// MaybeGenerateAutoRoundSummaryForTest triggers auto round summary evaluation synchronously.
func (d *Dispatcher) MaybeGenerateAutoRoundSummaryForTest(groupID, roundRef string) {
	d.maybeGenerateAutoRoundSummary(groupID, roundRef)
}

// EvaluateRoundBoundaryAutoCompactForTest runs round-boundary auto-compact evaluation synchronously.
func (d *Dispatcher) EvaluateRoundBoundaryAutoCompactForTest(groupID string) {
	d.evaluateRoundBoundaryAutoCompact(groupID)
}

// NoteMemberCompactedForTest records a manual compaction on memberID's auto-compact tracker.
func (d *Dispatcher) NoteMemberCompactedForTest(memberID string) {
	d.noteMemberCompacted(memberID)
}

// ClearGroupAutoCompactForTest clears auto-compact tracking state for groupID.
func (d *Dispatcher) ClearGroupAutoCompactForTest(groupID string) {
	d.clearGroupAutoCompact(groupID)
}

// HandlePaneClosedForTest processes a pane-closed notification synchronously.
func (d *Dispatcher) HandlePaneClosedForTest(paneUID string) {
	d.handlePaneClosed(paneUID)
}

// SendGroupInputForTest submits guarded terminal input for member in tests.
func (d *Dispatcher) SendGroupInputForTest(ctx context.Context, member group.Member, s *terminal.Session, id, text string) error {
	return d.sendGroupInput(ctx, member, s, id, text)
}

// RecordGroupSubmitForTest records a group submit timestamp for memberID in tests.
func (d *Dispatcher) RecordGroupSubmitForTest(memberID string, s *terminal.Session, submitted time.Time) {
	d.recordGroupSubmit(memberID, s, submitted)
}
