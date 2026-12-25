package core

import (
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
)

// ExternalAgentStatus tracks live lifecycle telemetry reported by an external
// CLI agent (e.g. Claude Code, Codex, Gemini CLI, OpenCode) running inside a
// terminal pane via `dodo hook` / `dodo mux hook`.
type ExternalAgentStatus struct {
	Agent           string    `json:"agent"`
	State           string    `json:"state"` // "running" | "permission" | "completed" | "idle" | "error"
	Tool            string    `json:"tool,omitempty"`
	Message         string    `json:"message,omitempty"`
	SessionID       string    `json:"sessionId,omitempty"`
	Model           string    `json:"model,omitempty"`
	ReasoningEffort string    `json:"reasoningEffort,omitempty"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// ExternalHookClassification maps a raw external agent event name + optional
// payload into dodo's canonical state, internal hook event, and side effects.
type ExternalHookClassification struct {
	State         string // "running" | "permission" | "completed" | "idle" | "error" | "clear"
	DodoEvent     string // optional "PreToolUse" | "PostToolUse" | "PostEdit" | "Stop"
	IsEdit        bool   // true ONLY for explicit PostEdit or PostToolUse of an edit/write tool
	IsToolFailure bool   // true for per-tool failures (PostToolUseFailure / tool_error / PostToolUse error)
	RefreshDiff   bool
	PostInbox     bool
	InboxKind     string // "permission" | "done" | "error" | "hook"
	InjectContext bool   // true on turn-start hooks (UserPromptSubmit / BeforeAgent) to deliver direct unread inbox context
}

// ClassifyExternalHookEvent normalizes event names from Claude Code, Codex,
// Gemini CLI, OpenCode, and generic scripts into dodo's unified state model.
func ClassifyExternalHookEvent(event, tool, message string, payload map[string]any) ExternalHookClassification {
	ev := strings.ToLower(strings.TrimSpace(event))
	ev = strings.ReplaceAll(ev, "-", "_")
	lowTool := strings.ToLower(strings.TrimSpace(tool))
	lowMsg := strings.ToLower(strings.TrimSpace(message))

	isEditTool := lowTool == "edit" || lowTool == "write" || lowTool == "multiedit" ||
		lowTool == "notebookedit" || lowTool == "write_file" || lowTool == "replace" ||
		lowTool == "patch" || lowTool == "apply_patch" || lowTool == "edit_file" ||
		lowTool == "write_to_file" || lowTool == "replace_file_content" || lowTool == "multi_replace_file_content"

	switch ev {
	case "clear", "reset", "session_end", "sessionend":
		return ExternalHookClassification{State: "clear"}

	case "pretooluse", "pre_tool_use", "pre_tool", "beforetool", "before_tool":
		return ExternalHookClassification{State: "running", DodoEvent: "PreToolUse"}

	case "postedit", "post_edit":
		return ExternalHookClassification{State: "running", DodoEvent: "PostEdit", IsEdit: true, RefreshDiff: true}

	case "posttooluse", "post_tool_use", "post_tool", "aftertool", "after_tool":
		if payload != nil {
			if errStr, ok := payload["error"].(string); ok && strings.TrimSpace(errStr) != "" {
				return ExternalHookClassification{State: "running", IsToolFailure: true, InboxKind: "error"}
			}
		}
		c := ExternalHookClassification{State: "running", DodoEvent: "PostToolUse"}
		if isEditTool {
			c.IsEdit = true
			c.RefreshDiff = true
		}
		return c

	case "posttoolusefailure", "post_tool_use_failure", "tool_error":
		return ExternalHookClassification{State: "running", IsToolFailure: true, InboxKind: "error"}

	case "error", "failed", "failure":
		return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}

	case "permissionrequest", "permission_request", "permission", "ask", "waiting_permission", "approval":
		return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}

	case "notification", "notify":
		nt := ""
		if payload != nil {
			if s, ok := payload["notification_type"].(string); ok {
				nt = strings.ToLower(strings.TrimSpace(s))
			}
			if nt == "" {
				if s, ok := payload["type"].(string); ok {
					nt = strings.ToLower(strings.TrimSpace(s))
				}
			}
		}
		switch {
		case strings.Contains(nt, "permission") || strings.Contains(nt, "approval") ||
			strings.Contains(lowMsg, "permission") || strings.Contains(lowMsg, "approval"):
			return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}
		case isTurnCompleteNotification(nt):
			return ExternalHookClassification{State: "completed", DodoEvent: "Stop", RefreshDiff: true, PostInbox: true, InboxKind: "done"}
		case strings.Contains(nt, "idle"):
			return ExternalHookClassification{State: "idle", PostInbox: true, InboxKind: "hook"}
		case strings.Contains(nt, "error") || strings.Contains(nt, "fail"):
			return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}
		default:
			return ExternalHookClassification{State: "completed", PostInbox: true, InboxKind: "hook"}
		}

	case "stop", "subagentstop", "subagent_stop", "afteragent", "after_agent",
		"agent_turn_complete", "turn_complete", "complete", "completed", "done":
		return ExternalHookClassification{State: "completed", DodoEvent: "Stop", RefreshDiff: true, PostInbox: true, InboxKind: "done"}

	case "idle", "ready", "waiting_input", "sessionstart", "session_start":
		return ExternalHookClassification{State: "idle"}

	case "userpromptsubmit", "user_prompt_submit", "beforeagent", "before_agent":
		return ExternalHookClassification{State: "running", InjectContext: true}

	case "preinvocation", "pre_invocation":
		// AGY fires PreInvocation before every model call in a turn; only inject
		// unread inbox context on invocationNum == 0 (start of turn).
		inject := true
		if payload != nil {
			if n, ok := payload["invocationNum"].(float64); ok && n > 0 {
				inject = false
			}
		}
		return ExternalHookClassification{State: "running", InjectContext: inject}

	case "beforemodel", "before_model", "aftermodel", "after_model", "postinvocation", "post_invocation",
		"subagentstart", "subagent_start",
		"start", "running", "thinking", "turn_start", "exec", "working":
		return ExternalHookClassification{State: "running"}

	default:
		if strings.Contains(ev, "perm") || strings.Contains(ev, "approv") {
			return ExternalHookClassification{State: "permission", PostInbox: true, InboxKind: "permission"}
		}
		if strings.Contains(ev, "err") || strings.Contains(ev, "fail") {
			return ExternalHookClassification{State: "error", PostInbox: true, InboxKind: "error"}
		}
		if strings.Contains(ev, "stop") || strings.Contains(ev, "done") || strings.Contains(ev, "complete") {
			return ExternalHookClassification{State: "completed", DodoEvent: "Stop", PostInbox: true, InboxKind: "done"}
		}
		return ExternalHookClassification{State: "running"}
	}
}

func isTurnCompleteNotification(nt string) bool {
	nt = strings.ToLower(strings.TrimSpace(nt))
	switch nt {
	case "complete", "completed",
		"turn_complete", "turn-complete",
		"agent_turn_complete", "agent-turn-complete",
		"agent_complete", "agent-complete":
		return true
	}
	return strings.HasSuffix(nt, "-turn-complete") || strings.HasSuffix(nt, "_turn_complete")
}

func canonicalHookPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

type hookTargetCandidate struct {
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
	ws                *Workspace
	pane              *Pane
}

func (c hookTargetCandidate) betterThan(other hookTargetCandidate) bool {
	if other.ws == nil || other.pane == nil {
		return c.ws != nil && c.pane != nil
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

func matchHookPath(cwd, dir string) (matched bool, exact bool, dirLen int) {
	if cwd == "" || dir == "" {
		return false, false, 0
	}
	if cwd == dir {
		return true, true, len(dir)
	}
	prefix := dir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if strings.HasPrefix(cwd, prefix) {
		return true, false, len(dir)
	}
	return false, false, 0
}

func normalizeHookAgentKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	if id, err := config.NormalizeHookAgentID(s); err == nil {
		return id
	}
	return s
}

func sameNormalizedHookAgent(a, b string) bool {
	na, nb := normalizeHookAgentKey(a), normalizeHookAgentKey(b)
	return na != "" && na == nb
}

func isSharedDaemonHookAgent(name string) bool {
	return normalizeHookAgentKey(name) == "agy"
}

func paneHasRecentTerminalActivity(p *Pane, now time.Time) bool {
	if p == nil || p.Kind != PaneTerminal {
		return false
	}
	t := p.ActiveTerminal()
	if t == nil || t.Session == nil || t.IsExited() {
		return false
	}
	if autoAt := t.Session.LastAutonomousOutputAt(); !autoAt.IsZero() && now.Sub(autoAt) < 10*time.Second {
		return true
	}
	if subAt := t.Session.LastSubmitAt(); !subAt.IsZero() && now.Sub(subAt) < 15*time.Second {
		return true
	}
	if prog := t.Session.ProgressState(); prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
		return true
	}
	return false
}

// paneIncompatibleWithHookAgent reports whether a terminal pane is definitively
// NOT running agentName (exited terminal, idle shell prompt, or a different
// foreground agent detected by process inspection).
func paneIncompatibleWithHookAgent(p *Pane, agentName string) bool {
	if p == nil || p.Kind != PaneTerminal {
		return false
	}
	if t := p.ActiveTerminal(); t != nil {
		if t.IsExited() {
			return true
		}
		if t.Session != nil && t.Session.IsShellIdle() && !t.Session.IsCommandRunning() {
			return true
		}
	}
	if det := p.DetectedAgentStatus(); det != nil {
		if !det.CommandActive {
			return true
		}
		if det.Agent != "" && agentName != "" && !sameNormalizedHookAgent(det.Agent, agentName) {
			return true
		}
	}
	return false
}

func paneMatchesHookAgent(p *Pane, agentName, sessionID string, cls ExternalHookClassification, now time.Time) (sameSession, noSessionConflict, sameAgent bool, stateAffinity int, busyTerm bool) {
	noSessionConflict = true
	if p == nil || p.Kind != PaneTerminal {
		return false, true, false, 0, false
	}
	sessID := strings.TrimSpace(sessionID)

	ext := p.ExternalAgentStatus()
	det := p.DetectedAgentStatus()

	if ext != nil {
		if sameNormalizedHookAgent(ext.Agent, agentName) {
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
	if det != nil {
		if det.CommandActive {
			busyTerm = true
		}
		if sameNormalizedHookAgent(det.Agent, agentName) {
			sameAgent = true
		}
	}

	recentActivity := paneHasRecentTerminalActivity(p, now)
	if t := p.ActiveTerminal(); t != nil && t.Session != nil && !t.IsExited() {
		if !busyTerm && t.Session.IsCommandRunning() {
			busyTerm = true
		}
	}

	// Score state affinity so Stop/PostToolUse hooks land on the pane that is
	// actually running, and start/running hooks prefer a pane with recent submit
	// or autonomous activity over a completely idle sibling pane. Never award
	// affinity when the pane owns a different active SessionID.
	isSettling := cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" || cls.State == "permission" || cls.DodoEvent == "PostToolUse" || cls.IsToolFailure
	isExtRunning := ext != nil && ext.State == "running"
	isDetRunning := det != nil && det.Running
	if noSessionConflict {
		if isSettling {
			if isExtRunning {
				stateAffinity = 2
			} else if isDetRunning || recentActivity {
				stateAffinity = 1
			}
		} else if cls.State == "running" {
			if isExtRunning {
				stateAffinity = 2
			} else if isDetRunning || recentActivity {
				stateAffinity = 1
			}
		}
	}
	return sameSession, noSessionConflict, sameAgent, stateAffinity, busyTerm
}

// A shared backend can inherit another client's environment. Only a bound
// session or recent local activity can establish a route for its hooks.
func canBindSharedHook(p *Pane, now time.Time) bool {
	if ext := p.ExternalAgentStatus(); ext != nil && ext.SessionID != "" && (ext.State == "running" || ext.State == "permission") {
		return false
	}
	return paneHasRecentTerminalActivity(p, now)
}

func (mx *muxService) resolveHookTargetLocked(req muxrpc.HookRequest, agentName string, cls ExternalHookClassification) (*Workspace, *Pane) {
	m := mx.m
	now := time.Now()
	target := strings.TrimSpace(req.Target)
	sessID := strings.TrimSpace(req.SessionID)

	if target != "" {
		if ws, p, err := mx.resolveTargetLocked(target); err == nil && ws != nil && p != nil {
			// Explicit -t/--target always wins unconditionally.
			if !req.TargetFromEnv {
				return ws, p
			}
			shared := isSharedDaemonHookAgent(agentName)
			if p.Kind != PaneTerminal {
				if shared {
					return nil, nil
				}
				return ws, p
			}
			// Env-derived DODO_PANE_REF can be inherited by a shared agent daemon
			// (e.g. agy language server started from Pane A while Pane B or
			// another workspace or an external tool runs a different conversation).
			envExt := p.ExternalAgentStatus()
			envIncompatible := paneIncompatibleWithHookAgent(p, agentName)
			ownsSession := sessID != "" && envExt != nil && envExt.SessionID == sessID && sameNormalizedHookAgent(envExt.Agent, agentName)
			if cls.State == "clear" && envExt != nil && sameNormalizedHookAgent(envExt.Agent, agentName) &&
				(sessID == "" || envExt.SessionID == "" || envExt.SessionID == sessID) {
				return ws, p
			}
			if ownsSession && !envIncompatible {
				return ws, p
			}

			// 1. If SessionID is already owned by another live terminal pane in
			// any workspace, route directly to that owner.
			if sessID != "" {
				var ownerWS *Workspace
				var ownerPane *Pane
				for _, candWS := range m.workspaces {
					for _, candPane := range candWS.Panes {
						if candPane == nil || candPane.ID == p.ID || candPane.Kind != PaneTerminal {
							continue
						}
						if cls.State != "clear" && paneIncompatibleWithHookAgent(candPane, agentName) {
							continue
						}
						if ext := candPane.ExternalAgentStatus(); ext != nil && ext.SessionID == sessID && sameNormalizedHookAgent(ext.Agent, agentName) {
							if ownerPane == nil || candPane.ID < ownerPane.ID {
								ownerWS = candWS
								ownerPane = candPane
							}
						}
					}
				}
				if ownerWS != nil && ownerPane != nil {
					return ownerWS, ownerPane
				}
			}

			// 2. If req.CWD clearly points into a different workspace (or a more
			// specific nested worktree workspace than ws), fall through to
			// cross-workspace CWD resolution instead of pinning onto the stale
			// env workspace.
			if cleanCWD := canonicalHookPath(req.CWD); cleanCWD != "" {
				wsRoot := canonicalHookPath(ws.Root)
				inEnvWS, envExact, envDirLen := matchHookPath(cleanCWD, wsRoot)
				if !inEnvWS {
					if t := p.ActiveTerminal(); t != nil {
						if pcwd := t.Session.CWDString(); pcwd != "" {
							inEnvWS, envExact, envDirLen = matchHookPath(cleanCWD, canonicalHookPath(pcwd))
						}
					}
				}
				for _, otherWS := range m.workspaces {
					if otherWS == nil || otherWS.ID == ws.ID {
						continue
					}
					if ok, otherExact, otherDirLen := matchHookPath(cleanCWD, canonicalHookPath(otherWS.Root)); ok {
						if !inEnvWS || (otherExact && !envExact) || otherDirLen > envDirLen {
							ws, p = nil, nil
							break
						}
					}
				}
			}

			if ws != nil && p != nil {
				// 3. Within ws, check if a sibling pane of the same agent is a
				// strictly better match (e.g. shared daemon inherited Pane A's
				// DODO_PANE_REF while Pane B is actively running or focused).
				var altBest hookTargetCandidate
				activePane := ws.ActivePane()
				isSettling := cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" || cls.State == "permission" || cls.DodoEvent == "PostToolUse" || cls.IsToolFailure
				envHasConflict := sessID != "" && envExt != nil && envExt.SessionID != "" && envExt.SessionID != sessID
				envIsEmpty := envExt == nil
				envIsIdleForSettle := isSettling && (envExt == nil || envExt.State != "running")

				if envHasConflict || envIsEmpty || envIsIdleForSettle || envIncompatible {
					for _, candPane := range ws.Panes {
						if candPane == nil || candPane.ID == p.ID || candPane.Kind != PaneTerminal {
							continue
						}
						if paneIncompatibleWithHookAgent(candPane, agentName) {
							continue
						}
						_, noConf, sameAg, aff, busy := paneMatchesHookAgent(candPane, agentName, sessID, cls, now)
						if !sameAg || (shared && !canBindSharedHook(candPane, now)) || (!shared && !noConf) {
							continue
						}
						cand := hookTargetCandidate{
							sameSession:       false,
							noSessionConflict: noConf,
							sameAgent:         true,
							stateAffinity:     aff,
							busyTerm:          busy,
							exact:             true,
							isTerm:            true,
							isActiveWS:        true,
							isActivePane:      activePane != nil && candPane.ID == activePane.ID,
							paneID:            candPane.ID,
							ws:                ws,
							pane:              candPane,
						}
						if cand.betterThan(altBest) {
							altBest = cand
						}
					}
				}
				if altBest.pane != nil {
					_, _, _, envAff, _ := paneMatchesHookAgent(p, agentName, sessID, cls, now)
					envIsActive := activePane != nil && p.ID == activePane.ID
					// Redirect when the env pane is incompatible or belongs to a
					// different session, or when the sibling has strictly stronger
					// activity, or equal activity AND is focused while envPane is not.
					if envIncompatible || envHasConflict || altBest.stateAffinity > envAff || (altBest.stateAffinity == envAff && altBest.isActivePane && !envIsActive) {
						return ws, altBest.pane
					}
				}
				// Never contaminate an idle shell or a pane running a different agent
				// with a stale env-inherited hook from an external tool.
				if envIncompatible {
					return nil, nil
				}
				// An inherited pane reference may belong to a different client of
				// the shared daemon. A matching session already returned above.
				if envHasConflict && envExt.State == "running" {
					return nil, nil
				}
				if shared {
					_, _, sameAgent, _, _ := paneMatchesHookAgent(p, agentName, sessID, cls, now)
					if !sameAgent || !canBindSharedHook(p, now) {
						return nil, nil
					}
				}
				return ws, p
			}
		}
	}

	shared := isSharedDaemonHookAgent(agentName)
	requireAgentMatch := req.RequireAgentMatch || req.TargetFromEnv || shared
	if cleanCWD := canonicalHookPath(req.CWD); cleanCWD != "" {
		var best hookTargetCandidate
		for _, ws := range m.workspaces {
			wsRoot := canonicalHookPath(ws.Root)
			isActiveWS := ws.ID == m.activeWSID
			activePane := ws.ActivePane()
			if !requireAgentMatch {
				if ok, exact, dirLen := matchHookPath(cleanCWD, wsRoot); ok {
					if p := activePane; p != nil && p.Kind != PaneTerminal {
						cand := hookTargetCandidate{
							noSessionConflict: true,
							exact:             exact,
							dirLen:            dirLen,
							isTerm:            false,
							isActiveWS:        isActiveWS,
							isActivePane:      true,
							paneID:            p.ID,
							ws:                ws,
							pane:              p,
						}
						if cand.betterThan(best) {
							best = cand
						}
					}
				}
			}
			for _, p := range ws.Panes {
				if p == nil || p.Kind != PaneTerminal {
					continue
				}
				if paneIncompatibleWithHookAgent(p, agentName) {
					continue
				}
				paneDir := wsRoot
				if t := p.ActiveTerminal(); t != nil {
					if cwd := t.Session.CWDString(); cwd != "" {
						paneDir = canonicalHookPath(cwd)
					} else if t.Dir != "" {
						paneDir = canonicalHookPath(t.Dir)
					}
				}
				ok, exact, dirLen := matchHookPath(cleanCWD, paneDir)
				if !ok {
					ok, exact, dirLen = matchHookPath(cleanCWD, wsRoot)
				}
				if ok {
					sameSess, noConf, sameAg, aff, busy := paneMatchesHookAgent(p, agentName, sessID, cls, now)
					if requireAgentMatch {
						if !sameSess && !sameAg {
							continue
						}
						if shared {
							if !sameSess && !canBindSharedHook(p, now) {
								continue
							}
						} else if !noConf {
							if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "running" {
								continue
							}
							if !paneHasRecentTerminalActivity(p, now) {
								continue
							}
						}
					}
					cand := hookTargetCandidate{
						sameSession:       sameSess,
						noSessionConflict: noConf,
						sameAgent:         sameAg,
						stateAffinity:     aff,
						busyTerm:          busy,
						exact:             exact,
						dirLen:            dirLen,
						isTerm:            true,
						isActiveWS:        isActiveWS,
						isActivePane:      activePane != nil && p.ID == activePane.ID,
						paneID:            p.ID,
						ws:                ws,
						pane:              p,
					}
					if cand.betterThan(best) {
						best = cand
					}
				}
			}
		}
		if best.ws != nil && best.pane != nil {
			return best.ws, best.pane
		}
	}
	if requireAgentMatch {
		return nil, nil
	}
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return nil, nil
	}
	if p := ws.ActivePane(); p != nil && p.Kind == PaneTerminal && !paneIncompatibleWithHookAgent(p, agentName) {
		return ws, p
	}
	for _, p := range ws.Panes {
		if p != nil && p.Kind == PaneTerminal && !paneIncompatibleWithHookAgent(p, agentName) {
			return ws, p
		}
	}
	return ws, ws.ActivePane()
}
