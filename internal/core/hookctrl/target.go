package hookctrl

import (
	"path/filepath"
	"strings"
	"time"
)

// PaneSnapshot captures the read-only pane attributes needed for WorkspaceManager-free
// external hook target resolution and telemetry eligibility checks.
type PaneSnapshot struct {
	WorkspaceID           int
	WorkspaceRoot         string
	PaneID                int
	IsTerminal            bool
	IsActiveWS            bool
	IsActivePane          bool
	OwnerBotID            string
	TermCWD               string
	TermDir               string
	Exited                bool
	ShellIdle             bool
	CommandRunning        bool
	HasRecentActivity     bool
	External              *ExternalAgentStatus
	HasDetected           bool
	DetectedAgent         string
	DetectedCommandActive bool
	DetectedRunning       bool
}

// WorkspaceSnapshot captures a workspace's pane list for target matching.
type WorkspaceSnapshot struct {
	ID         int
	Root       string
	IsActive   bool
	ActivePane *PaneSnapshot
	Panes      []PaneSnapshot
}

type targetCandidate struct {
	sameSession       bool
	noSessionConflict bool
	sameAgent         bool
	stateAffinity     int // higher is better (2=active running match, 1=recent submit/autonomous, 0=neutral)
	busyTerm          bool
	exact             bool
	dirLen            int
	isTerm            bool
	isActiveWS        bool
	isActivePane      bool
	paneID            int
	wsID              int
	valid             bool
}

func (c targetCandidate) betterThan(other targetCandidate) bool {
	if !other.valid {
		return c.valid
	}
	if c.sameSession != other.sameSession {
		return c.sameSession
	}
	if c.noSessionConflict != other.noSessionConflict {
		return c.noSessionConflict
	}
	if c.sameAgent != other.sameAgent {
		return c.sameAgent
	}
	if c.stateAffinity != other.stateAffinity {
		return c.stateAffinity > other.stateAffinity
	}
	if c.busyTerm != other.busyTerm {
		return c.busyTerm
	}
	if c.exact != other.exact {
		return c.exact
	}
	if c.dirLen != other.dirLen {
		return c.dirLen > other.dirLen
	}
	if c.isTerm != other.isTerm {
		return c.isTerm
	}
	if c.isActiveWS != other.isActiveWS {
		return c.isActiveWS
	}
	if c.isActivePane != other.isActivePane {
		return c.isActivePane
	}
	if c.paneID != other.paneID {
		return c.paneID < other.paneID
	}
	return false
}

// PaneIncompatibleWithAgent reports whether a terminal pane is definitively
// NOT running agentName (exited terminal, idle shell prompt, or a different
// foreground agent detected by process inspection).
func PaneIncompatibleWithAgent(p PaneSnapshot, agentName string) bool {
	if !p.IsTerminal {
		return false
	}
	if p.Exited {
		return true
	}
	if p.ShellIdle && !p.CommandRunning {
		return true
	}
	if p.HasDetected {
		if !p.DetectedCommandActive {
			return true
		}
		if p.DetectedAgent != "" && agentName != "" && !SameNormalizedAgent(p.DetectedAgent, agentName) {
			return true
		}
	}
	return false
}

// PaneMatchesAgent scores a pane's session/agent affinity for hook routing.
func PaneMatchesAgent(p PaneSnapshot, agentName, sessionID string, cls ExternalHookClassification) (sameSession, noSessionConflict, sameAgent bool, stateAffinity int, busyTerm bool) {
	noSessionConflict = true
	if !p.IsTerminal {
		return false, true, false, 0, false
	}
	sessID := strings.TrimSpace(sessionID)
	ext := p.External

	if ext != nil {
		if SameNormalizedAgent(ext.Agent, agentName) {
			sameAgent = true
		}
		if sessID != "" && ext.SessionID != "" {
			if ext.SessionID == sessID {
				sameSession = sameAgent
			} else {
				noSessionConflict = false
			}
		}
	}
	if p.HasDetected {
		if p.DetectedCommandActive {
			busyTerm = true
		}
		if SameNormalizedAgent(p.DetectedAgent, agentName) {
			sameAgent = true
		}
	}
	if !p.Exited && !busyTerm && p.CommandRunning {
		busyTerm = true
	}

	// Score state affinity so Stop/PostToolUse hooks land on the pane that is
	// actually running, and start/running hooks prefer a pane with recent submit
	// or autonomous activity over a completely idle sibling pane. Never award
	// affinity when the pane owns a different active SessionID.
	isSettling := cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" || cls.State == "permission" || cls.DodoEvent == "PostToolUse" || cls.IsToolFailure
	isExtRunning := ext != nil && ext.State == "running"
	isDetRunning := p.HasDetected && p.DetectedRunning
	if noSessionConflict {
		if isSettling {
			if isExtRunning {
				stateAffinity = 2
			} else if isDetRunning || p.HasRecentActivity {
				stateAffinity = 1
			}
		} else if cls.State == "running" {
			if isExtRunning {
				stateAffinity = 2
			} else if isDetRunning || p.HasRecentActivity {
				stateAffinity = 1
			}
		}
	}
	return sameSession, noSessionConflict, sameAgent, stateAffinity, busyTerm
}

// CanBindSharedHook reports whether a shared backend pane (such as agy) has
// recent local activity and no conflicting active session so it may accept a hook.
func CanBindSharedHook(p PaneSnapshot) bool {
	if ext := p.External; ext != nil && ext.SessionID != "" && (ext.State == "running" || ext.State == "permission") {
		return false
	}
	return p.HasRecentActivity
}

// ShouldUpdatePaneTelemetry determines whether a resolved pane should have its
// external agent telemetry updated by req.
func ShouldUpdatePaneTelemetry(req Request, agentName string, cls ExternalHookClassification, p PaneSnapshot) bool {
	if !p.IsTerminal {
		return false
	}
	if strings.TrimSpace(req.Target) != "" || req.RequireAgentMatch || req.TargetFromEnv || IsSharedDaemonAgent(agentName) {
		return true
	}
	if !PaneIncompatibleWithAgent(p, agentName) {
		sameSess, noConf, sameAg, _, _ := PaneMatchesAgent(p, agentName, strings.TrimSpace(req.SessionID), cls)
		return sameSess || (sameAg && noConf)
	}
	return false
}

// NextExternalAgentStatus computes the next ExternalAgentStatus (nil on clear)
// and updated consecutive tool failure streak for a pane receiving req.
func NextExternalAgentStatus(prev *ExternalAgentStatus, prevFailureStreak int, req Request, agentName string, cls ExternalHookClassification, now time.Time) (*ExternalAgentStatus, int) {
	streak := prevFailureStreak
	if cls.IsToolFailure {
		streak++
	} else if cls.DodoEvent == "PostToolUse" || cls.DodoEvent == "PostEdit" ||
		cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" ||
		cls.InjectContext {
		// Reset the consecutive tool-failure streak only on a successful tool
		// completion, turn/session boundary, or fatal error — never on PreToolUse
		// or intermediate model hooks that fire between consecutive tool retries.
		streak = 0
	}

	if cls.State == "clear" {
		return nil, streak
	}

	msg := strings.TrimSpace(req.Message)
	if cls.IsToolFailure && strings.TrimSpace(req.Tool) != "" {
		if msg != "" {
			msg = strings.TrimSpace(req.Tool) + " failed: " + msg
		} else {
			msg = strings.TrimSpace(req.Tool) + " failed"
		}
	} else if msg == "" && strings.TrimSpace(req.Tool) != "" {
		msg = strings.TrimSpace(req.Tool)
		if req.FilePath != "" {
			msg += " " + filepath.Base(req.FilePath)
		}
	}
	if len(msg) > 120 {
		msg = strings.ToValidUTF8(msg[:120], "") + "…"
	}
	sessionID := strings.TrimSpace(req.SessionID)
	model := HookField(req.Payload, "model", "model_id", "modelId", "model_name", "modelName")
	effort := HookField(req.Payload, "reasoning_effort", "reasoningEffort", "thinking_level", "thinkingLevel", "effort")
	if prev != nil && SameNormalizedAgent(prev.Agent, agentName) {
		if sessionID == "" {
			sessionID = prev.SessionID
		}
		if sessionID == "" || prev.SessionID == "" || prev.SessionID == sessionID {
			if model == "" {
				model = prev.Model
			}
			if effort == "" {
				effort = prev.ReasoningEffort
			}
		}
	}
	return &ExternalAgentStatus{
		Agent:           agentName,
		State:           cls.State,
		Tool:            strings.TrimSpace(req.Tool),
		Message:         msg,
		SessionID:       sessionID,
		Model:           model,
		ReasoningEffort: effort,
		UpdatedAt:       now,
	}, streak
}

// ResolveTarget selects the destination (workspaceID, paneID) for an external
// CLI hook across explicit/env target hints, session ownership, sibling affinity,
// and cross-workspace CWD matching.
func ResolveTarget(
	req Request,
	agentName string,
	cls ExternalHookClassification,
	explicit *PaneSnapshot,
	workspaces []WorkspaceSnapshot,
	activeWS *WorkspaceSnapshot,
) (wsID, paneID int, ok bool) {
	sessID := strings.TrimSpace(req.SessionID)

	if explicit != nil {
		// Explicit -t/--target always wins unconditionally.
		if !req.TargetFromEnv {
			return explicit.WorkspaceID, explicit.PaneID, true
		}
		shared := IsSharedDaemonAgent(agentName)
		if !explicit.IsTerminal {
			if shared {
				return 0, 0, false
			}
			return explicit.WorkspaceID, explicit.PaneID, true
		}

		// Env-derived DODO_PANE_REF can be inherited by a shared agent daemon
		// (e.g. agy language server started from Pane A while Pane B or
		// another workspace or an external tool runs a different conversation).
		envExt := explicit.External
		envIncompatible := PaneIncompatibleWithAgent(*explicit, agentName)
		ownsSession := sessID != "" && envExt != nil && envExt.SessionID == sessID && SameNormalizedAgent(envExt.Agent, agentName)
		if cls.State == "clear" && envExt != nil && SameNormalizedAgent(envExt.Agent, agentName) &&
			(sessID == "" || envExt.SessionID == "" || envExt.SessionID == sessID) {
			return explicit.WorkspaceID, explicit.PaneID, true
		}
		if ownsSession && !envIncompatible {
			return explicit.WorkspaceID, explicit.PaneID, true
		}

		// Bot backing PTYs must never leak across to user panes or inherit wrong-agent hooks.
		if explicit.OwnerBotID != "" {
			if !envIncompatible && (!shared || CanBindSharedHook(*explicit)) {
				return explicit.WorkspaceID, explicit.PaneID, true
			}
			return 0, 0, false
		}

		// 1. If SessionID is already owned by another live terminal pane in
		// any workspace, route directly to that owner.
		if sessID != "" {
			var ownerWSID, ownerPaneID int
			for _, candWS := range workspaces {
				for _, candPane := range candWS.Panes {
					if candPane.PaneID == explicit.PaneID || !candPane.IsTerminal || candPane.OwnerBotID != "" {
						continue
					}
					if cls.State != "clear" && PaneIncompatibleWithAgent(candPane, agentName) {
						continue
					}
					if ext := candPane.External; ext != nil && ext.SessionID == sessID && SameNormalizedAgent(ext.Agent, agentName) {
						if ownerPaneID == 0 || candPane.PaneID < ownerPaneID {
							ownerWSID = candWS.ID
							ownerPaneID = candPane.PaneID
						}
					}
				}
			}
			if ownerWSID > 0 && ownerPaneID > 0 {
				return ownerWSID, ownerPaneID, true
			}
		}

		// 2. If req.CWD clearly points into a different workspace (or a more
		// specific nested worktree workspace than explicit's workspace), fall
		// through to cross-workspace CWD resolution instead of pinning onto the
		// stale env workspace.
		keepEnvWS := true
		if cleanCWD := CanonicalPath(req.CWD); cleanCWD != "" {
			wsRoot := CanonicalPath(explicit.WorkspaceRoot)
			inEnvWS, envExact, envDirLen := MatchPath(cleanCWD, wsRoot)
			if !inEnvWS && explicit.TermCWD != "" {
				inEnvWS, envExact, envDirLen = MatchPath(cleanCWD, CanonicalPath(explicit.TermCWD))
			}
			for _, otherWS := range workspaces {
				if otherWS.ID == explicit.WorkspaceID {
					continue
				}
				if matched, otherExact, otherDirLen := MatchPath(cleanCWD, CanonicalPath(otherWS.Root)); matched {
					if !inEnvWS || (otherExact && !envExact) || otherDirLen > envDirLen {
						keepEnvWS = false
						break
					}
				}
			}
		}

		if keepEnvWS {
			// 3. Within explicit's workspace, check if a sibling pane of the same
			// agent is a strictly better match.
			var envWS *WorkspaceSnapshot
			for i := range workspaces {
				if workspaces[i].ID == explicit.WorkspaceID {
					envWS = &workspaces[i]
					break
				}
			}
			var altBest targetCandidate
			isSettling := cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" || cls.State == "permission" || cls.DodoEvent == "PostToolUse" || cls.IsToolFailure
			envHasConflict := sessID != "" && envExt != nil && envExt.SessionID != "" && envExt.SessionID != sessID
			envIsEmpty := envExt == nil
			envIsIdleForSettle := isSettling && (envExt == nil || envExt.State != "running")

			if envWS != nil && (envHasConflict || envIsEmpty || envIsIdleForSettle || envIncompatible) {
				for _, candPane := range envWS.Panes {
					if candPane.PaneID == explicit.PaneID || !candPane.IsTerminal || candPane.OwnerBotID != "" {
						continue
					}
					if PaneIncompatibleWithAgent(candPane, agentName) {
						continue
					}
					_, noConf, sameAg, aff, busy := PaneMatchesAgent(candPane, agentName, sessID, cls)
					if !sameAg || (shared && !CanBindSharedHook(candPane)) || (!shared && !noConf) {
						continue
					}
					cand := targetCandidate{
						sameSession:       false,
						noSessionConflict: noConf,
						sameAgent:         true,
						stateAffinity:     aff,
						busyTerm:          busy,
						exact:             true,
						isTerm:            true,
						isActiveWS:        true,
						isActivePane:      candPane.IsActivePane,
						paneID:            candPane.PaneID,
						wsID:              envWS.ID,
						valid:             true,
					}
					if cand.betterThan(altBest) {
						altBest = cand
					}
				}
			}
			if altBest.valid {
				_, _, _, envAff, _ := PaneMatchesAgent(*explicit, agentName, sessID, cls)
				if envIncompatible || envHasConflict || altBest.stateAffinity > envAff || (altBest.stateAffinity == envAff && altBest.isActivePane && !explicit.IsActivePane) {
					return altBest.wsID, altBest.paneID, true
				}
			}
			if envIncompatible {
				return 0, 0, false
			}
			if envHasConflict && envExt.State == "running" {
				return 0, 0, false
			}
			if shared {
				_, _, sameAgent, _, _ := PaneMatchesAgent(*explicit, agentName, sessID, cls)
				if !sameAgent || !CanBindSharedHook(*explicit) {
					return 0, 0, false
				}
			}
			return explicit.WorkspaceID, explicit.PaneID, true
		}
	}

	shared := IsSharedDaemonAgent(agentName)
	requireAgentMatch := req.RequireAgentMatch || req.TargetFromEnv || shared
	if cleanCWD := CanonicalPath(req.CWD); cleanCWD != "" {
		var best targetCandidate
		for _, ws := range workspaces {
			wsRoot := CanonicalPath(ws.Root)
			if !requireAgentMatch && ws.ActivePane != nil && !ws.ActivePane.IsTerminal {
				if matched, exact, dirLen := MatchPath(cleanCWD, wsRoot); matched {
					cand := targetCandidate{
						noSessionConflict: true,
						exact:             exact,
						dirLen:            dirLen,
						isTerm:            false,
						isActiveWS:        ws.IsActive,
						isActivePane:      true,
						paneID:            ws.ActivePane.PaneID,
						wsID:              ws.ID,
						valid:             true,
					}
					if cand.betterThan(best) {
						best = cand
					}
				}
			}
			for _, p := range ws.Panes {
				if !p.IsTerminal || p.OwnerBotID != "" || PaneIncompatibleWithAgent(p, agentName) {
					continue
				}
				paneDir := wsRoot
				if p.TermCWD != "" {
					paneDir = CanonicalPath(p.TermCWD)
				} else if p.TermDir != "" {
					paneDir = CanonicalPath(p.TermDir)
				}
				matched, exact, dirLen := MatchPath(cleanCWD, paneDir)
				if !matched {
					matched, exact, dirLen = MatchPath(cleanCWD, wsRoot)
				}
				if !matched {
					continue
				}
				sameSess, noConf, sameAg, aff, busy := PaneMatchesAgent(p, agentName, sessID, cls)
				if requireAgentMatch {
					if !sameSess && !sameAg {
						continue
					}
					if shared {
						if !sameSess && !CanBindSharedHook(p) {
							continue
						}
					} else if !noConf {
						if p.External != nil && p.External.State == "running" {
							continue
						}
						if !p.HasRecentActivity {
							continue
						}
					}
				}
				cand := targetCandidate{
					sameSession:       sameSess,
					noSessionConflict: noConf,
					sameAgent:         sameAg,
					stateAffinity:     aff,
					busyTerm:          busy,
					exact:             exact,
					dirLen:            dirLen,
					isTerm:            true,
					isActiveWS:        ws.IsActive,
					isActivePane:      p.IsActivePane,
					paneID:            p.PaneID,
					wsID:              ws.ID,
					valid:             true,
				}
				if cand.betterThan(best) {
					best = cand
				}
			}
		}
		if best.valid {
			return best.wsID, best.paneID, true
		}
	}
	if requireAgentMatch {
		return 0, 0, false
	}
	if activeWS == nil {
		return 0, 0, false
	}
	if activeWS.ActivePane != nil && activeWS.ActivePane.IsTerminal && activeWS.ActivePane.OwnerBotID == "" && !PaneIncompatibleWithAgent(*activeWS.ActivePane, agentName) {
		return activeWS.ID, activeWS.ActivePane.PaneID, true
	}
	for _, p := range activeWS.Panes {
		if p.IsTerminal && p.OwnerBotID == "" && !PaneIncompatibleWithAgent(p, agentName) {
			return activeWS.ID, p.PaneID, true
		}
	}
	if activeWS.ActivePane != nil && activeWS.ActivePane.OwnerBotID == "" {
		return activeWS.ID, activeWS.ActivePane.PaneID, true
	}
	return 0, 0, false
}
