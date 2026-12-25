package grouporch

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

// AutoCompactCooldown controls the minimum time between automatic member compactions.
var AutoCompactCooldown = 3 * time.Minute

type memberAutoCompactState struct {
	groupID             string
	paneUID             string
	roundsSinceCompact  int
	lastCompactedAt     time.Time
	inFlight            bool
	lastEvaluatedRound  int64
	lastEvaluatedMsgSeq int64
}

// AutoCompactSnapshot is a read-only copy of a member's auto-compact tracker state.
type AutoCompactSnapshot struct {
	GroupID             string
	PaneUID             string
	RoundsSinceCompact  int
	LastCompactedAt     time.Time
	InFlight            bool
	LastEvaluatedRound  int64
	LastEvaluatedMsgSeq int64
}

// AutoCompactStateSnapshot returns a thread-safe copy of memberID's auto-compact state.
func (d *Dispatcher) AutoCompactStateSnapshot(memberID string) (AutoCompactSnapshot, bool) {
	if d == nil {
		return AutoCompactSnapshot{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.autoCompact[memberID]
	if st == nil {
		return AutoCompactSnapshot{}, false
	}
	return AutoCompactSnapshot{
		GroupID:             st.groupID,
		PaneUID:             st.paneUID,
		RoundsSinceCompact:  st.roundsSinceCompact,
		LastCompactedAt:     st.lastCompactedAt,
		InFlight:            st.inFlight,
		LastEvaluatedRound:  st.lastEvaluatedRound,
		LastEvaluatedMsgSeq: st.lastEvaluatedMsgSeq,
	}, true
}

func (d *Dispatcher) noteMemberCompacted(memberID string) {
	if d == nil || memberID == "" {
		return
	}
	d.mu.Lock()
	if st := d.autoCompact[memberID]; st != nil {
		st.roundsSinceCompact = 0
		st.lastCompactedAt = time.Now()
	}
	d.mu.Unlock()
}

func (d *Dispatcher) onDispatchEventForAutoCompact(groupID, detail string) {
	if d == nil || groupID == "" || !group.IsTerminalDispatchStatus(detail) {
		return
	}
	d.mu.Lock()
	if d.stopped || d.ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		d.evaluateRoundBoundaryAutoCompact(groupID)
	}()
}

func (d *Dispatcher) hasActiveCouncil(groupID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.councils {
		if c.groupID == groupID {
			return true
		}
	}
	return false
}

// waitGroupSlotsIdle waits until any finishing runJob defers (ackGroupSubmit,
// recordSettledSession, release) for groupID have completed so session digests
// and submit acks settle before round-boundary auto-compact runs.
func (d *Dispatcher) waitGroupSlotsIdle(groupID string, timeout time.Duration) (idle bool, waited bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		d.mu.Lock()
		if d.stopped || d.ctx.Err() != nil {
			d.mu.Unlock()
			return false, waited
		}
		if d.running[groupID] == 0 {
			d.mu.Unlock()
			return true, waited
		}
		wake := d.slotsChanged
		d.mu.Unlock()
		waited = true
		select {
		case <-d.ctx.Done():
			return false, waited
		case <-deadline.C:
			return false, waited
		case <-wake:
		}
	}
}

func (d *Dispatcher) evaluateRoundBoundaryAutoCompact(groupID string) {
	if d == nil || d.engine == nil || d.svc == nil || d.svc.panes == nil || groupID == "" {
		return
	}
	g, err := d.engine.Store().GetGroup(groupID)
	if err != nil || g.Archived {
		return
	}
	pol := g.Policy.Normalize()
	if !pol.AutoCompactMembers {
		return
	}
	active, err := d.engine.Store().ActiveDispatches(g.ID)
	if err != nil || len(active) > 0 || g.LoopGuard.Paused || d.hasActiveCouncil(g.ID) {
		return
	}
	if idle, waited := d.waitGroupSlotsIdle(g.ID, 10*time.Second); !idle {
		return
	} else if waited {
		g, err = d.engine.Store().GetGroup(g.ID)
		if err != nil || g.Archived {
			return
		}
		pol = g.Policy.Normalize()
		if !pol.AutoCompactMembers || g.LoopGuard.Paused || d.hasActiveCouncil(g.ID) {
			return
		}
		active, err = d.engine.Store().ActiveDispatches(g.ID)
		if err != nil || len(active) > 0 {
			return
		}
	}
	r, err := d.engine.Store().Round(g.ID, "")
	if err != nil || r.Active > 0 || r.Replied == 0 || len(r.Messages) == 0 {
		return
	}
	if goal, gerr := d.engine.Store().ActiveGroupGoal(g.ID, r.Root); gerr != nil || goal != nil {
		return
	}
	lastMsgSeq := r.Messages[len(r.Messages)-1].GroupSeq

	repliedMembers := make(map[string]bool)
	for _, disp := range r.Dispatches {
		if disp.Status == group.DispatchReplied && disp.MemberID != "" {
			repliedMembers[disp.MemberID] = true
		}
	}
	if len(repliedMembers) == 0 {
		return
	}
	members, err := d.engine.Store().ListMembers(g.ID)
	if err != nil {
		return
	}
	var candidates []group.Member
	for _, mem := range members {
		if !repliedMembers[mem.ID] || mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
			continue
		}
		if _, ok := d.svc.panes.ResolvePane(mem.PaneUID); !ok {
			continue
		}
		candidates = append(candidates, mem)
	}
	if len(candidates) == 0 {
		return
	}

	for _, mem := range candidates {
		d.mu.Lock()
		if d.stopped || d.ctx.Err() != nil {
			d.mu.Unlock()
			return
		}
		st := d.autoCompact[mem.ID]
		if st == nil || (!st.inFlight && st.paneUID != mem.PaneUID) {
			st = &memberAutoCompactState{
				groupID: g.ID,
				paneUID: mem.PaneUID,
			}
			d.autoCompact[mem.ID] = st
		} else {
			st.groupID = g.ID
		}
		if st.inFlight || st.lastEvaluatedMsgSeq >= lastMsgSeq {
			d.mu.Unlock()
			continue
		}
		if r.Root > st.lastEvaluatedRound {
			st.roundsSinceCompact++
			st.lastEvaluatedRound = r.Root
		}
		st.lastEvaluatedMsgSeq = lastMsgSeq
		inCooldown := AutoCompactCooldown > 0 && !st.lastCompactedAt.IsZero() && time.Since(st.lastCompactedAt) < AutoCompactCooldown
		rounds := st.roundsSinceCompact
		d.mu.Unlock()

		if inCooldown {
			continue
		}

		info, ok := d.svc.panes.ResolvePane(mem.PaneUID)
		if !ok {
			continue
		}
		var sess *terminal.Session
		if info.Kind == PaneKindTerminal && !info.TerminalExited {
			sess = info.TerminalSession
		}
		ext := info.External

		var reason string
		switch info.Kind {
		case PaneKindAgent:
			if info.Agent == nil {
				continue
			}
			prompt, _, window, _ := info.Agent.PromptTelemetry()
			if window > 0 && prompt > 0 && float64(prompt)/float64(window) >= pol.MemberCompactThreshold {
				pct := int(math.Round(float64(prompt) * 100 / float64(window)))
				threshPct := int(math.Round(pol.MemberCompactThreshold * 100))
				reason = fmt.Sprintf("context %d%% >= %d%%", pct, threshPct)
			} else if rounds >= pol.MemberCompactEveryRounds {
				reason = fmt.Sprintf("%d rounds", rounds)
			}
		case PaneKindTerminal:
			if sess != nil && GroupCompactCommand(mem.AgentID) != "" && rounds >= pol.MemberCompactEveryRounds {
				reason = fmt.Sprintf("%d rounds", rounds)
			}
		}
		if reason == "" {
			continue
		}

		// A freshly settled PTY reply may still be within TerminalMatches' 400ms output quiet window.
		if info.Kind == PaneKindTerminal && sess != nil && (ext == nil || sess.LastSubmitAt().After(ext.UpdatedAt)) {
			if lastOut := sess.LastOutputAt(); !lastOut.IsZero() {
				if rem := 420*time.Millisecond - time.Since(lastOut); rem > 0 {
					timer := time.NewTimer(rem)
					select {
					case <-d.ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}
		}

		d.mu.Lock()
		if d.stopped || d.ctx.Err() != nil || st.inFlight {
			d.mu.Unlock()
			continue
		}
		st.inFlight = true
		d.mu.Unlock()

		compacted := func() bool {
			defer func() {
				d.mu.Lock()
				st.inFlight = false
				d.mu.Unlock()
			}()
			if curActive, aerr := d.engine.Store().ActiveDispatches(g.ID); aerr != nil || len(curActive) > 0 {
				return false
			}
			if curGroup, gerr := d.engine.Store().GetGroup(g.ID); gerr != nil || curGroup.Archived || curGroup.LoopGuard.Paused || d.hasActiveCouncil(g.ID) {
				return false
			}
			compactCtx, cancel := context.WithTimeout(d.ctx, 45*time.Second)
			defer cancel()
			ok := d.svc.compactGroupMemberIfIdle(compactCtx, d, mem)
			if ok {
				d.mu.Lock()
				st.roundsSinceCompact = 0
				st.lastCompactedAt = time.Now()
				d.mu.Unlock()
			}
			return ok
		}()

		if compacted {
			d.svc.publishGroupEvent("group.member", g.ID, mem.Alias, "auto_compacted", reason)
		}
	}
}
