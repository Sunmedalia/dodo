package core

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

func groupResetCommand(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "pi", "opencode", "agy", "cursor":
		return "/new"
	case "claude", "gemini", "aider", "copilot", "cline", "amp", "kimi", "droid":
		return "/clear"
	default:
		return ""
	}
}

func groupCompactCommand(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "claude", "pi", "opencode", "agy":
		return "/compact"
	case "gemini":
		return "/compress"
	default:
		return ""
	}
}

// ClearGroup stops active turns, clears group history and session digests, and
// resets online group-spawned member panes (never touching attached user panes).
func (s *GroupService) ClearGroup(ctx context.Context, groupRef string) (int, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return 0, err
	}
	m := s.mgr
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return 0, err
	}
	if g.Archived {
		return 0, group.ErrGroupArchived
	}
	if _, err := s.StopGroupDispatches(g.ID, ""); err != nil {
		return 0, err
	}
	if err := eng.Store().ClearMessages(g.ID); err != nil {
		return 0, err
	}
	disp.clearGroupSessions(g.ID)
	disp.clearGroupAutoCompact(g.ID)

	members, err := eng.Store().ListMembers(g.ID)
	var resetCount atomic.Int32
	if err == nil {
		var wg sync.WaitGroup
		for _, mem := range members {
			if mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
				continue
			}
			m.mu.RLock()
			_, p, rerr := m.mux().resolveTargetLocked(mem.PaneUID)
			var kind PaneKind
			var ag *AgentController
			var sess *terminal.Session
			if rerr == nil && p != nil {
				kind = p.Kind
				ag = p.Agent
				if kind == PaneTerminal {
					if t := p.ActiveTerminal(); t != nil && !t.IsExited() {
						sess = t.ActiveSession()
					}
				}
			}
			m.mu.RUnlock()
			if rerr != nil || p == nil {
				continue
			}
			mem := mem
			wg.Add(1)
			go func() {
				defer wg.Done()
				switch kind {
				case PaneAgent:
					if ag == nil {
						return
					}
					if ag.Summary().TurnActive {
						ag.Cancel()
						for deadline := time.Now().Add(2 * time.Second); ag.Summary().TurnActive && time.Now().Before(deadline) && ctx.Err() == nil; {
							select {
							case <-ctx.Done():
							case <-time.After(50 * time.Millisecond):
							}
						}
					}
					if !ag.Summary().TurnActive && ag.Clear() == nil {
						resetCount.Add(1)
					}
				case PaneTerminal:
					cmd := groupResetCommand(mem.AgentID)
					if cmd == "" || sess == nil {
						return
					}
					ready := false
					for deadline := time.Now().Add(3 * time.Second); ctx.Err() == nil; {
						if disp.terminalMatches(mem, sess, true) {
							ready = true
							break
						}
						if !time.Now().Before(deadline) {
							break
						}
						select {
						case <-ctx.Done():
						case <-time.After(50 * time.Millisecond):
						}
					}
					if !ready {
						return
					}
					prevExt := p.ExternalAgentStatus()
					if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
						disp.ackGroupSubmit(mem.ID, sess, sess.LastSubmitAt())
						if prevExt != nil && prevExt.SessionID != "" {
							cleared := *prevExt
							cleared.SessionID = ""
							p.CompareAndSetExternalAgent(prevExt, &cleared)
						}
						resetCount.Add(1)
					}
				}
			}()
		}
		wg.Wait()
	}
	s.publishGroupEvent("group.updated", g.ID, "", "cleared", "")
	return int(resetCount.Load()), nil
}

// compactGroupMemberIfIdle safely compacts a single online, idle, group-spawned
// member and invalidates its cached static-context digest. Attached user panes
// are never compacted.
func (s *GroupService) compactGroupMemberIfIdle(ctx context.Context, disp *groupDispatcher, mem group.Member) bool {
	if disp == nil || mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
		return false
	}
	m := s.mgr
	m.mu.RLock()
	_, p, rerr := m.mux().resolveTargetLocked(mem.PaneUID)
	var kind PaneKind
	var ag *AgentController
	var sess *terminal.Session
	if rerr == nil && p != nil {
		kind = p.Kind
		ag = p.Agent
		if kind == PaneTerminal {
			if t := p.ActiveTerminal(); t != nil && !t.IsExited() {
				sess = t.ActiveSession()
			}
		}
	}
	m.mu.RUnlock()
	if rerr != nil || p == nil {
		return false
	}
	switch kind {
	case PaneAgent:
		if ag == nil {
			return false
		}
		snap := ag.Summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return false
		}
		if _, err := ag.Compact(ctx); err == nil {
			disp.clearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	case PaneTerminal:
		cmd := groupCompactCommand(mem.AgentID)
		if cmd == "" || sess == nil || !disp.terminalMatches(mem, sess, true) {
			return false
		}
		if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
			submitted := sess.LastSubmitAt()
			disp.recordGroupSubmit(mem.ID, sess, submitted)
			disp.deferAckGroupSubmit(mem.ID, sess, submitted, 1500*time.Millisecond)
			disp.clearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	}
	return false
}

// CompactGroupMembers triggers compaction on online group-spawned members (or a
// single named alias) and invalidates their cached static-context digests.
func (s *GroupService) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	eng, disp, err := s.groupEngine()
	if err != nil {
		return 0, err
	}
	g, err := eng.Store().GetGroup(groupRef)
	if err != nil {
		return 0, err
	}
	if g.Archived {
		return 0, group.ErrGroupArchived
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		return 0, err
	}
	targetAlias := group.NormalizeAlias(alias)
	var selected []group.Member
	if targetAlias != "" {
		for _, mem := range members {
			if group.NormalizeAlias(mem.Alias) == targetAlias {
				selected = append(selected, mem)
				break
			}
		}
		if len(selected) == 0 {
			return 0, group.ErrMemberNotFound
		}
	} else {
		selected = members
	}

	compacted := 0
	for _, mem := range selected {
		if s.compactGroupMemberIfIdle(ctx, disp, mem) {
			compacted++
		}
	}
	return compacted, nil
}
