package grouporch

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

// GroupResetCommand returns the interactive slash command to clear conversation
// context for an external CLI agent, or "" if unsupported.
func GroupResetCommand(agentID string) string {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "codex", "pi", "opencode", "agy", "cursor":
		return "/new"
	case "claude", "gemini", "aider", "copilot", "cline", "amp", "kimi", "droid":
		return "/clear"
	default:
		return ""
	}
}

// GroupCompactCommand returns the interactive slash command to compact
// conversation context for an external CLI agent, or "" if unsupported.
func GroupCompactCommand(agentID string) string {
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
func (s *Service) ClearGroup(ctx context.Context, groupRef string) (int, error) {
	eng, disp, err := s.Engine()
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
	if _, err := s.StopGroupDispatches(g.ID, ""); err != nil {
		return 0, err
	}
	if err := eng.Store().ClearMessages(g.ID); err != nil {
		return 0, err
	}
	disp.ClearGroupSessions(g.ID)
	disp.clearGroupAutoCompact(g.ID)

	members, err := eng.Store().ListMembers(g.ID)
	var resetCount atomic.Int32
	if err == nil && s.panes != nil {
		var wg sync.WaitGroup
		for _, mem := range members {
			if mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
				continue
			}
			info, ok := s.panes.ResolvePane(mem.PaneUID)
			if !ok {
				continue
			}
			var sess *terminal.Session
			if info.Kind == PaneKindTerminal && !info.TerminalExited {
				sess = info.TerminalSession
			}
			mem := mem
			wg.Add(1)
			go func() {
				defer wg.Done()
				switch info.Kind {
				case PaneKindAgent:
					ag := info.Agent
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
				case PaneKindTerminal:
					cmd := GroupResetCommand(mem.AgentID)
					if cmd == "" || sess == nil {
						return
					}
					ready := false
					for deadline := time.Now().Add(3 * time.Second); ctx.Err() == nil; {
						if disp.TerminalMatches(mem, sess, true) {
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
					var prevExt *ExternalAgentInfo
					if curInfo, curOK := s.panes.ResolvePane(mem.PaneUID); curOK {
						prevExt = curInfo.External
					}
					if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
						disp.ackGroupSubmit(mem.ID, sess, sess.LastSubmitAt())
						if prevExt != nil && prevExt.SessionID != "" && s.termIO != nil {
							s.termIO.ClearExternalSessionID(mem.PaneUID, prevExt.UpdatedAt, prevExt.SessionID)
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

// CompactMemberIfIdle safely compacts a single online, idle, group-spawned
// member and invalidates its cached static-context digest.
func (s *Service) CompactMemberIfIdle(ctx context.Context, mem group.Member) bool {
	if s == nil {
		return false
	}
	_, disp, err := s.Engine()
	if err != nil {
		return false
	}
	return s.compactGroupMemberIfIdle(ctx, disp, mem)
}

// compactGroupMemberIfIdle safely compacts a single online, idle, group-spawned
// member and invalidates its cached static-context digest. Attached user panes
// are never compacted.
func (s *Service) compactGroupMemberIfIdle(ctx context.Context, disp *Dispatcher, mem group.Member) bool {
	if disp == nil || s.panes == nil || mem.Source != group.SourceSpawned || strings.TrimSpace(mem.PaneUID) == "" {
		return false
	}
	info, ok := s.panes.ResolvePane(mem.PaneUID)
	if !ok {
		return false
	}
	var sess *terminal.Session
	if info.Kind == PaneKindTerminal && !info.TerminalExited {
		sess = info.TerminalSession
	}
	switch info.Kind {
	case PaneKindAgent:
		ag := info.Agent
		if ag == nil {
			return false
		}
		snap := ag.Summary()
		if snap.TurnActive || len(snap.Permissions) > 0 {
			return false
		}
		if _, err := ag.Compact(ctx); err == nil {
			disp.ClearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	case PaneKindTerminal:
		cmd := GroupCompactCommand(mem.AgentID)
		if cmd == "" || sess == nil || !disp.TerminalMatches(mem, sess, true) {
			return false
		}
		if err := disp.submitGroupCommand(ctx, mem, sess, cmd); err == nil {
			submitted := sess.LastSubmitAt()
			disp.recordGroupSubmit(mem.ID, sess, submitted)
			disp.deferAckGroupSubmit(mem.ID, sess, submitted, 1500*time.Millisecond)
			disp.ClearMemberSession(mem.ID)
			disp.noteMemberCompacted(mem.ID)
			return true
		}
	}
	return false
}

// CompactGroupMembers triggers compaction on online group-spawned members (or a
// single named alias) and invalidates their cached static-context digests.
func (s *Service) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	eng, disp, err := s.Engine()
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
