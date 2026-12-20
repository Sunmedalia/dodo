package core

import (
	"context"
	"errors"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

// Deliberately process-local. Restoring a terminal pane UID restores a shell,
// not the original agent process. It must be explicitly reattached.
type groupTerminalBinding struct {
	uid       string
	session   *terminal.Session
	processID int
	sessionID string
}

func (d *groupDispatcher) bindTerminal(id string, b groupTerminalBinding) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.session == nil {
		delete(d.terminals, id)
		return
	}
	d.terminals[id] = b
}

func (d *groupDispatcher) terminalMatches(member group.Member, s *terminal.Session, ready bool) bool {
	d.mu.Lock()
	b := d.terminals[member.ID]
	d.mu.Unlock()
	if s == nil || b.session != s || !s.BracketedPasteEnabled() {
		return false
	}
	insp := s.InspectForeground()
	if !sameNormalizedHookAgent(insp.Agent, member.AgentID) || insp.Agent == "" || insp.InputProcessID() <= 0 || b.processID != 0 && b.processID != insp.InputProcessID() {
		return false
	}

	m := d.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	if member.PaneUID == "" {
		return false
	}
	_, p, err := m.resolveTargetLocked(member.PaneUID)
	if err != nil || p == nil || p.ActiveTerminal().IsExited() || p.ActiveTerminal().ActiveSession() != s {
		return false
	}
	ext := p.ExternalAgentStatus()
	if ext != nil && (!sameNormalizedHookAgent(ext.Agent, member.AgentID) || ext.State == "permission" || ext.State == "error") {
		return false
	}
	if b.sessionID != "" && (ext == nil || ext.SessionID != b.sessionID) {
		return false
	}
	if det := p.DetectedAgentStatus(); det != nil && (det.IsScreenBlocked() || ready && ext == nil && det.Running) {
		return false
	}
	if ready {
		if ext != nil {
			return (ext.State == "idle" || ext.State == "completed") && !s.LastSubmitAt().After(ext.UpdatedAt)
		}
		return !s.LastOutputAt().IsZero() && time.Since(s.LastOutputAt()) >= 400*time.Millisecond
	}
	return true
}

func (d *groupDispatcher) waitForTerminalReady(ctx context.Context, member group.Member, s *terminal.Session, timeout time.Duration) bool {
	d.mu.Lock()
	bound := d.terminals[member.ID].session == s
	d.mu.Unlock()
	if !bound {
		return false
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		if d.terminalMatches(member, s, true) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-ticker.C:
		}
	}
}

func (d *groupDispatcher) sendGroupInput(ctx context.Context, member group.Member, s *terminal.Session, id, text string) error {
	if !d.terminalMatches(member, s, true) || s.LastInteractionAt().After(s.LastSubmitAt()) {
		return errors.New("agent busy, changed, or has pending input")
	}
	last := s.LastInteractionAt()
	return s.SubmitGuarded(text, func() bool {
		if ctx.Err() != nil || !d.terminalMatches(member, s, false) || s.LastInteractionAt() != last {
			return false
		}
		cur, err := d.engine.Store().GetDispatch(id)
		return ctx.Err() == nil && err == nil && !group.IsTerminalDispatchStatus(cur.Status)
	})
}
