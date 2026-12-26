package server

import (
	"context"
	"math"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/core/agentctrl"
)

const (
	agentStreamMinInterval = 16 * time.Millisecond
	agentStreamHeartbeat   = 50 * time.Millisecond
)

// SubscribeAgentStream implements muxrpc.AgentStreamBackend, streaming an
// initial AgentStreamEvent{Kind: "snapshot"} (when sinceRevision == 0 or state
// diverged) followed by incremental "delta", "item", "permissions", and "meta"
// updates driven by AgentController change notifications.
func (d *ControlDispatcher) SubscribeAgentStream(
	ctx context.Context,
	target string,
	sinceRevision uint64,
	onReady func() error,
	emit func(appport.AgentStreamEvent) error,
) error {
	if err := d.requireReady(); err != nil {
		return err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		target = "agent"
	}
	ioPane, err := d.k.ResolvePaneForIO(target)
	if err != nil {
		return err
	}
	if ioPane.Pane.Kind != core.PaneAgent || ioPane.Agent == nil {
		return invalidControl("target pane is not an agent pane")
	}

	wsID := ioPane.Pane.WorkspaceID
	paneID := ioPane.Pane.PaneID
	paneUID := ioPane.Pane.PaneUID
	daemonID := d.k.DaemonID()
	ag := ioPane.Agent

	changeCh, unsubAgent := agentctrl.SubscribeChanges(ag)
	defer unsubAgent()

	evCh, unsubBus := d.k.Events().Subscribe(paneID, 64)
	defer unsubBus()

	prev := agentctrl.BuildTranscriptSnapshot(ag, daemonID, wsID, paneID, paneUID)
	if onReady != nil {
		if err := onReady(); err != nil {
			return err
		}
	}

	if sinceRevision == 0 || prev.Revision != sinceRevision {
		snapCopy := cloneAgentTranscriptSnapshot(prev)
		sanitizeAgentSnapshotFloats(&snapCopy)
		if err := emit(appport.AgentStreamEvent{
			PaneUID:  paneUID,
			Revision: prev.Revision,
			Kind:     "snapshot",
			Snapshot: &snapCopy,
		}); err != nil {
			return err
		}
	}

	lastEmit := time.Now()

	flush := func() (done bool, err error) {
		if _, alive := d.k.AgentRevision(paneID); !alive {
			return true, nil
		}
		cur := agentctrl.BuildTranscriptSnapshot(ag, daemonID, wsID, paneID, paneUID)
		eventsToEmit := diffAgentSnapshots(paneUID, prev, cur)
		prev = cur
		for _, ev := range eventsToEmit {
			if err := emit(ev); err != nil {
				return true, err
			}
			lastEmit = time.Now()
		}
		return false, nil
	}

	coalesceTimer := time.NewTimer(time.Hour)
	if !coalesceTimer.Stop() {
		select {
		case <-coalesceTimer.C:
		default:
		}
	}
	defer coalesceTimer.Stop()
	timerArmed := false

	heartbeat := time.NewTicker(agentStreamHeartbeat)
	defer heartbeat.Stop()

	scheduleFlush := func() (done bool, err error) {
		elapsed := time.Since(lastEmit)
		if elapsed >= agentStreamMinInterval {
			if timerArmed {
				if !coalesceTimer.Stop() {
					select {
					case <-coalesceTimer.C:
					default:
					}
				}
				timerArmed = false
			}
			return flush()
		}
		if !timerArmed {
			coalesceTimer.Reset(agentStreamMinInterval - elapsed)
			timerArmed = true
		}
		return false, nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-changeCh:
			if !ok {
				return nil
			}
			if done, err := scheduleFlush(); done || err != nil {
				return err
			}
		case ev, ok := <-evCh:
			if !ok {
				return nil
			}
			if ev.PaneID != paneID {
				continue
			}
			if ev.Type == "pane.closed" {
				return nil
			}
			if done, err := scheduleFlush(); done || err != nil {
				return err
			}
		case <-coalesceTimer.C:
			timerArmed = false
			if done, err := flush(); done || err != nil {
				return err
			}
		case <-heartbeat.C:
			if done, err := flush(); done || err != nil {
				return err
			}
		}
	}
}

func sanitizeFiniteFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func sanitizeAgentSnapshotFloats(s *appport.AgentTranscriptSnapshot) {
	if s == nil {
		return
	}
	s.CostUSD = sanitizeFiniteFloat(s.CostUSD)
	s.OutputTokensPerSecond = sanitizeFiniteFloat(s.OutputTokensPerSecond)
}

func diffAgentSnapshots(
	paneUID string,
	prev, cur appport.AgentTranscriptSnapshot,
) []appport.AgentStreamEvent {
	// Structural reset (clear, rewind, session switch, or rewritten item identity)
	// emits a fresh full snapshot so clients never drift.
	structuralReset := cur.SessionID != prev.SessionID || len(cur.Items) < len(prev.Items)
	if !structuralReset {
		for i := range prev.Items {
			if cur.Items[i].ID != prev.Items[i].ID || cur.Items[i].Kind != prev.Items[i].Kind {
				structuralReset = true
				break
			}
		}
	}
	rev := cur.Revision
	if structuralReset {
		snapCopy := cloneAgentTranscriptSnapshot(cur)
		sanitizeAgentSnapshotFloats(&snapCopy)
		return []appport.AgentStreamEvent{{
			PaneUID:  paneUID,
			Revision: rev,
			Kind:     "snapshot",
			Snapshot: &snapCopy,
		}}
	}

	var out []appport.AgentStreamEvent

	// Incremental updates to existing items.
	for i := range prev.Items {
		oldIt := prev.Items[i]
		newIt := cur.Items[i]
		if transcriptItemsEqual(oldIt, newIt) {
			continue
		}
		if (newIt.Kind == "assistant" || newIt.Kind == "thinking") &&
			transcriptItemNonTextEqual(oldIt, newIt) &&
			len(newIt.Text) > len(oldIt.Text) &&
			strings.HasPrefix(newIt.Text, oldIt.Text) {
			out = append(out, appport.AgentStreamEvent{
				PaneUID:    paneUID,
				Revision:   rev,
				Kind:       "delta",
				ItemID:     newIt.ID,
				ItemKind:   newIt.Kind,
				AppendText: newIt.Text[len(oldIt.Text):],
			})
			if newIt.Finished != oldIt.Finished {
				itCopy := newIt
				out = append(out, appport.AgentStreamEvent{
					PaneUID:  paneUID,
					Revision: rev,
					Kind:     "item",
					ItemID:   newIt.ID,
					ItemKind: newIt.Kind,
					Item:     &itCopy,
				})
			}
			continue
		}
		itCopy := newIt
		out = append(out, appport.AgentStreamEvent{
			PaneUID:  paneUID,
			Revision: rev,
			Kind:     "item",
			ItemID:   newIt.ID,
			ItemKind: newIt.Kind,
			Item:     &itCopy,
		})
	}

	// Newly appended items.
	for i := len(prev.Items); i < len(cur.Items); i++ {
		itCopy := cur.Items[i]
		out = append(out, appport.AgentStreamEvent{
			PaneUID:  paneUID,
			Revision: rev,
			Kind:     "item",
			ItemID:   itCopy.ID,
			ItemKind: itCopy.Kind,
			Item:     &itCopy,
		})
	}

	// Pending permissions diff.
	if !permissionsEqual(prev.Permissions, cur.Permissions) {
		out = append(out, appport.AgentStreamEvent{
			PaneUID:     paneUID,
			Revision:    rev,
			Kind:        "permissions",
			Permissions: clonePermissionItems(cur.Permissions),
		})
	}

	// Lightweight turn/token/model/state metadata diff.
	if agentMetaChanged(prev, cur) {
		eff := cur.ReasoningEffort
		ver := cur.Verification
		dr := cur.Draft
		ts := cur.TurnStartedAt
		meta := &appport.AgentMetaDelta{
			State:                 cur.State,
			TurnActive:            cur.TurnActive,
			LastError:             cur.LastError,
			IsNative:              cur.IsNative,
			ProviderID:            cur.ProviderID,
			Model:                 cur.Model,
			Mode:                  cur.Mode,
			ReasoningEffort:       &eff,
			InputTokens:           cur.InputTokens,
			OutputTokens:          cur.OutputTokens,
			LastPromptTokens:      cur.LastPromptTokens,
			ContextWindow:         cur.ContextWindow,
			FallbackWindow:        cur.FallbackWindow,
			PromptEstimated:       cur.PromptEstimated,
			LastCacheRead:         cur.LastCacheRead,
			HasPricing:            cur.HasPricing,
			CostUSD:               sanitizeFiniteFloat(cur.CostUSD),
			OutputTokensPerSecond: sanitizeFiniteFloat(cur.OutputTokensPerSecond),
			SpeedEstimated:        cur.SpeedEstimated,
			TurnStartedAt:         &ts,
			ThinkingDisplay:       cur.ThinkingDisplay,
			Verification:          &ver,
			Draft:                 &dr,
			Queued:                append([]string(nil), cur.Queued...),
			HasQueued:             true,
			Plan:                  append([]appport.PlanEntryInfo(nil), cur.Plan...),
			HasPlan:               true,
			Goal:                  cloneGoalMode(cur.Goal),
			HasGoal:               true,
			Loop:                  cloneLoopMode(cur.Loop),
			HasLoop:               true,
		}
		out = append(out, appport.AgentStreamEvent{
			PaneUID:  paneUID,
			Revision: rev,
			Kind:     "meta",
			Meta:     meta,
		})
	}

	return out
}

func transcriptItemsEqual(a, b appport.TranscriptItem) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Text == b.Text &&
		a.Title == b.Title &&
		a.ToolName == b.ToolName &&
		a.ToolStatus == b.ToolStatus &&
		a.Args == b.Args &&
		a.Summary == b.Summary &&
		a.Detail == b.Detail &&
		a.IsDiff == b.IsDiff &&
		a.DurationMs == b.DurationMs &&
		a.Collapsed == b.Collapsed &&
		a.Finished == b.Finished &&
		a.CreatedAt.Equal(b.CreatedAt)
}

func transcriptItemNonTextEqual(a, b appport.TranscriptItem) bool {
	return a.ID == b.ID &&
		a.Kind == b.Kind &&
		a.Title == b.Title &&
		a.ToolName == b.ToolName &&
		a.ToolStatus == b.ToolStatus &&
		a.Args == b.Args &&
		a.Summary == b.Summary &&
		a.Detail == b.Detail &&
		a.IsDiff == b.IsDiff &&
		a.DurationMs == b.DurationMs &&
		a.Collapsed == b.Collapsed
}

func permissionsEqual(a, b []appport.PermissionItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		pa, pb := a[i], b[i]
		if pa.ID != pb.ID ||
			pa.InstanceID != pb.InstanceID ||
			pa.WorkspaceID != pb.WorkspaceID ||
			pa.PaneID != pb.PaneID ||
			pa.AgentName != pb.AgentName ||
			pa.ToolName != pb.ToolName ||
			pa.Title != pb.Title ||
			pa.Detail != pb.Detail ||
			pa.FullDetail != pb.FullDetail ||
			pa.Risk != pb.Risk ||
			pa.CanAlways != pb.CanAlways ||
			!pa.CreatedAt.Equal(pb.CreatedAt) ||
			len(pa.Options) != len(pb.Options) {
			return false
		}
		for j := range pa.Options {
			if pa.Options[j] != pb.Options[j] {
				return false
			}
		}
	}
	return true
}

func agentMetaChanged(a, b appport.AgentTranscriptSnapshot) bool {
	return a.State != b.State ||
		a.TurnActive != b.TurnActive ||
		a.LastError != b.LastError ||
		a.IsNative != b.IsNative ||
		a.ProviderID != b.ProviderID ||
		a.Model != b.Model ||
		a.Mode != b.Mode ||
		a.ReasoningEffort != b.ReasoningEffort ||
		a.InputTokens != b.InputTokens ||
		a.OutputTokens != b.OutputTokens ||
		a.LastPromptTokens != b.LastPromptTokens ||
		a.ContextWindow != b.ContextWindow ||
		a.FallbackWindow != b.FallbackWindow ||
		a.PromptEstimated != b.PromptEstimated ||
		a.LastCacheRead != b.LastCacheRead ||
		a.HasPricing != b.HasPricing ||
		sanitizeFiniteFloat(a.CostUSD) != sanitizeFiniteFloat(b.CostUSD) ||
		sanitizeFiniteFloat(a.OutputTokensPerSecond) != sanitizeFiniteFloat(b.OutputTokensPerSecond) ||
		a.SpeedEstimated != b.SpeedEstimated ||
		!a.TurnStartedAt.Equal(b.TurnStartedAt) ||
		a.ThinkingDisplay != b.ThinkingDisplay ||
		a.Verification != b.Verification ||
		a.Draft != b.Draft ||
		!stringSlicesEqual(a.Queued, b.Queued) ||
		!planEntriesEqual(a.Plan, b.Plan) ||
		!goalModeEqual(a.Goal, b.Goal) ||
		!loopModeEqual(a.Loop, b.Loop)
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func planEntriesEqual(a, b []appport.PlanEntryInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func goalModeEqual(a, b *appport.GoalModeInfo) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Objective != b.Objective ||
		a.Status != b.Status ||
		a.Summary != b.Summary ||
		a.BlockerReason != b.BlockerReason ||
		a.BlockerQuestion != b.BlockerQuestion ||
		a.Iteration != b.Iteration ||
		a.MaxIterations != b.MaxIterations ||
		a.Active != b.Active ||
		a.Resumable != b.Resumable ||
		len(a.Criteria) != len(b.Criteria) {
		return false
	}
	for i := range a.Criteria {
		if a.Criteria[i] != b.Criteria[i] {
			return false
		}
	}
	return true
}

func loopModeEqual(a, b *appport.LoopModeInfo) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func cloneGoalMode(g *appport.GoalModeInfo) *appport.GoalModeInfo {
	if g == nil {
		return nil
	}
	cp := *g
	if len(g.Criteria) > 0 {
		cp.Criteria = append([]appport.GoalCriterionInfo(nil), g.Criteria...)
	}
	return &cp
}

func cloneLoopMode(l *appport.LoopModeInfo) *appport.LoopModeInfo {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

func clonePermissionItems(in []appport.PermissionItem) []appport.PermissionItem {
	out := make([]appport.PermissionItem, len(in))
	for i, p := range in {
		cp := p
		if len(p.Options) > 0 {
			cp.Options = append([]appport.PermissionOption(nil), p.Options...)
		}
		out[i] = cp
	}
	return out
}

func cloneAgentTranscriptSnapshot(s appport.AgentTranscriptSnapshot) appport.AgentTranscriptSnapshot {
	cp := s
	if len(s.Items) > 0 {
		cp.Items = append([]appport.TranscriptItem(nil), s.Items...)
	}
	if len(s.Permissions) > 0 {
		cp.Permissions = clonePermissionItems(s.Permissions)
	}
	if len(s.Queued) > 0 {
		cp.Queued = append([]string(nil), s.Queued...)
	}
	if len(s.Plan) > 0 {
		cp.Plan = append([]appport.PlanEntryInfo(nil), s.Plan...)
	}
	cp.Goal = cloneGoalMode(s.Goal)
	cp.Loop = cloneLoopMode(s.Loop)
	return cp
}
