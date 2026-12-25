package hookctrl

import (
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/config"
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

// PiPolicyPayload carries withheld Pi tool policy fields reconstructed only
// after telemetry and inbox delivery.
type PiPolicyPayload struct {
	Fields     map[string]any
	Incomplete bool
}

// Request is the transport-free external CLI hook payload ingested by hookctrl.
type Request struct {
	Target            string
	TargetFromEnv     bool
	RequireAgentMatch bool
	Agent             string
	Event             string
	Tool              string
	Message           string
	FilePath          string
	SessionID         string
	CWD               string
	FromHook          bool
	DeliverInbox      *bool
	AcceptContext     *bool
	Payload           map[string]any
	PiPolicy          *PiPolicyPayload
}

// Result is the transport-free outcome returned by Process.
type Result struct {
	OK                bool
	WorkspaceID       int
	PaneID            int
	Agent             string
	State             string
	InboxID           uint64
	Decision          string
	Reason            string
	Feedback          string
	AdditionalContext string
	PiPolicyChecked   bool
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

// CanonicalPath cleans and symlink-resolves a filesystem path for hook CWD matching.
func CanonicalPath(p string) string {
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

// MatchPath reports whether cwd equals dir or sits beneath dir.
func MatchPath(cwd, dir string) (matched bool, exact bool, dirLen int) {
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

// NormalizeAgentKey maps external agent aliases to canonical hook IDs.
func NormalizeAgentKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	if id, err := config.NormalizeHookAgentID(s); err == nil {
		return id
	}
	return s
}

// SameNormalizedAgent reports whether a and b normalize to the same non-empty hook agent ID.
func SameNormalizedAgent(a, b string) bool {
	na, nb := NormalizeAgentKey(a), NormalizeAgentKey(b)
	return na != "" && na == nb
}

// IsSharedDaemonAgent reports whether name uses a shared background language server
// whose environment may be inherited across panes or workspaces.
func IsSharedDaemonAgent(name string) bool {
	return NormalizeAgentKey(name) == "agy"
}

// IsReadOnlyTool reports whether tool is a pure read/search tool that should not
// trigger a git diff refresh even when FilePath is set.
func IsReadOnlyTool(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "read", "read_file", "view_file", "glob", "list_dir", "find_by_name", "grep", "search", "grep_search", "outline":
		return true
	default:
		return false
	}
}

// SupportsContextInjection reports whether agentName accepts additionalContext
// injection on turn-start hooks by default.
func SupportsContextInjection(agentName string) bool {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

// HooksForExternalAgent collects configured and inherited hooks for agentName.
func HooksForExternalAgent(cfg config.Config, agentName string) []config.AgentHookConfig {
	low := strings.ToLower(strings.TrimSpace(agentName))
	agCfg, ok := cfg.Agents[low]
	if !ok {
		return nil
	}
	var out []config.AgentHookConfig
	if agCfg.InheritHooks && len(cfg.NativeAgent.Hooks) > 0 {
		out = append(out, cfg.NativeAgent.Hooks...)
	}
	if len(agCfg.Hooks) > 0 {
		out = append(out, agCfg.Hooks...)
	}
	return out
}

// NormalizeExternalTool maps external CLI tool names into dodo's canonical matcher names.
func NormalizeExternalTool(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "bash", "shell", "run_shell_command", "run_command", "terminal", "command":
		return "Command"
	case "read", "read_file", "view_file":
		return "Read"
	case "write", "write_file", "write_to_file":
		return "Write"
	case "edit", "edit_file", "replace", "replace_file_content", "apply_patch":
		return "Edit"
	case "multiedit", "multi_replace_file_content":
		return "MultiEdit"
	case "glob", "list_dir", "find_by_name":
		return "Glob"
	case "grep", "search", "grep_search":
		return "Grep"
	default:
		return strings.TrimSpace(tool)
	}
}

// BuildInboxTitle constructs a concise human-readable inbox title for a hook notice.
func BuildInboxTitle(agent, kind, event, tool, message, filePath string) string {
	msg := strings.TrimSpace(message)
	if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
		msg = strings.TrimSpace(msg[:nl])
	}
	if len(msg) > 96 {
		msg = strings.ToValidUTF8(msg[:96], "") + "…"
	}
	switch kind {
	case "permission":
		if msg != "" {
			return "Permission: " + msg
		}
		if tool != "" {
			return "Permission requested for " + tool
		}
		return "Waiting for approval"
	case "done":
		if msg != "" {
			return "Done: " + msg
		}
		return "Turn completed"
	case "error":
		if msg != "" {
			return "Error: " + msg
		}
		if tool != "" {
			return tool + " failed"
		}
		return "Hook reported an error"
	default:
		if msg != "" {
			return msg
		}
		if filePath != "" {
			return event + ": " + filepath.Base(filePath)
		}
		if tool != "" {
			return event + " (" + tool + ")"
		}
		return event
	}
}

// HookField returns the first trimmed non-empty string value from payload matching keys.
func HookField(payload map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := payload[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
