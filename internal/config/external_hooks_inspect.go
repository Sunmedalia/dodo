package config

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// ExtractShellCommandBinary extracts and unquotes the leading executable word
// from a shell command string.
func ExtractShellCommandBinary(cmd string) string {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return ""
	}
	i := 0
	inDouble := false
	inSingle := false
	escaped := false
	var sb strings.Builder
	for i < len(s) {
		c := s[i]
		if escaped {
			sb.WriteByte(c)
			escaped = false
			i++
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				sb.WriteByte(c)
			}
			i++
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else {
				sb.WriteByte(c)
			}
			i++
			continue
		}
		switch c {
		case '\\':
			escaped = true
			i++
		case '"':
			inDouble = true
			i++
		case '\'':
			inSingle = true
			i++
		case ' ', '\t':
			return sb.String()
		default:
			sb.WriteByte(c)
			i++
		}
	}
	return sb.String()
}

// InspectExternalHook inspects the settings file for agentID and reports
// whether Dodo hooks are installed, which events/commands were found, and any
// configuration issues (such as invalid Claude matchers or an unresolvable
// dodo binary path).
func InspectExternalHook(agentID, path string) ExternalHookInspection {
	return inspectExternalHookWithLookPath(agentID, path, exec.LookPath)
}

func inspectExternalHookWithLookPath(agentID, path string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent: agentID,
		Path:  path,
	}
	if strings.TrimSpace(path) == "" {
		return insp
	}
	id, err := NormalizeHookAgentID(agentID)
	if err == nil {
		insp.Agent = id
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return insp
	}
	insp.Exists = true
	content := string(data)
	if id == "" {
		insp.Installed = strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, agentID)
		return insp
	}

	if id == "codex" && isCodexTOMLPath(path) {
		ranges := findTopLevelCodexNotify(content)
		lines := strings.Split(content, "\n")
		for _, r := range ranges {
			if r.kind != codexNotifyStandaloneDodo && r.kind != codexNotifyCompositeDodo {
				continue
			}
			insp.Installed = true
			insp.Events = appendUniqueStr(insp.Events, "notify")
			if args, ok := extractCodexNotifyArgs(lines, r); ok && len(args) > 0 {
				insp.Commands = appendUniqueStr(insp.Commands, strings.Join(args, " "))
				if r.kind == codexNotifyStandaloneDodo && !isBinaryResolvable(args[0], lookPathFn) {
					insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", args[0]))
					insp.NeedsRepair = true
				}
			}
		}
		return insp
	}

	if id == "pi" || id == "opencode" {
		return inspectManagedJSHookFile(id, path, content, lookPathFn)
	}

	if id == "agy" {
		return inspectAGYHookFile(path, data, content, lookPathFn)
	}

	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		if isDodoHookCmd(content, id) {
			insp.Installed = true
			insp.Issues = appendUniqueStr(insp.Issues, "settings file is not valid JSON")
			insp.NeedsRepair = true
		}
		return insp
	}
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		return insp
	}

	eventOrder := orderedHookEventKeys(hooksObj, id)
	hasInvalidClaudeMatcher := false
	missingCodexSessionMatcher := false
	for _, ev := range eventOrder {
		list, ok := hooksObj[ev].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			cmds, badMatcher := inspectHookEntryDodo(item, id)
			if len(cmds) > 0 {
				insp.Installed = true
				insp.Events = appendUniqueStr(insp.Events, ev)
				if id == "codex" && ev == "SessionStart" {
					if m, ok := item.(map[string]any); ok && isStandaloneDodoHookEntry(m, id) {
						if matcher, _ := m["matcher"].(string); strings.TrimSpace(matcher) == "" {
							missingCodexSessionMatcher = true
						}
					}
				}
				for _, c := range cmds {
					insp.Commands = appendUniqueStr(insp.Commands, c)
					if isStandaloneDodoHookCmd(c, id) {
						bin := ExtractShellCommandBinary(c)
						if !isBinaryResolvable(bin, lookPathFn) {
							insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
							insp.NeedsRepair = true
						}
					}
				}
			}
			if badMatcher {
				hasInvalidClaudeMatcher = true
			}
		}
	}
	if !insp.Installed {
		return insp
	}
	if hasInvalidClaudeMatcher {
		insp.Issues = appendUniqueStr(insp.Issues, `invalid Claude matcher "*" (breaks regex matching; repair removes matcher)`)
		insp.NeedsRepair = true
	}
	if missingCodexSessionMatcher {
		insp.Issues = appendUniqueStr(insp.Issues, `Codex SessionStart hook missing matcher ".*" (repair adds matcher so startup/resume triggers fire)`)
		insp.NeedsRepair = true
	}
	expected := expectedHookEvents(id)
	foundSet := make(map[string]bool, len(insp.Events))
	for _, ev := range insp.Events {
		foundSet[ev] = true
	}
	for _, ev := range expected {
		if !foundSet[ev] {
			insp.MissingEvents = append(insp.MissingEvents, ev)
		}
	}
	if len(insp.MissingEvents) > 0 {
		insp.Issues = appendUniqueStr(insp.Issues, "missing hook event(s): "+strings.Join(insp.MissingEvents, ", "))
		insp.NeedsRepair = true
	}
	return insp
}

func expectedHookEvents(agent string) []string {
	switch agent {
	case "claude":
		return claudeHookEvents
	case "gemini":
		return geminiHookEvents
	case "cursor":
		return []string{"beforeShellExecution", "afterFileEdit", "stop"}
	case "codex":
		return codexHookEvents
	case "agy":
		return agyHookEvents
	case "pi":
		return piHookEvents
	case "opencode":
		return opencodeHookEvents
	default:
		return nil
	}
}

func orderedHookEventKeys(hooksObj map[string]any, agent string) []string {
	seen := map[string]bool{}
	var out []string
	for _, ev := range expectedHookEvents(agent) {
		if _, ok := hooksObj[ev]; ok {
			out = append(out, ev)
			seen[ev] = true
		}
	}
	var extra []string
	for ev := range hooksObj {
		if !seen[ev] {
			extra = append(extra, ev)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func isStandaloneDodoHookEntry(m map[string]any, agent string) bool {
	if sub, hasSub := m["hooks"].([]any); hasSub {
		if len(sub) == 0 {
			return false
		}
		for _, h := range sub {
			hm, ok := h.(map[string]any)
			if !ok {
				return false
			}
			cmd, _ := hm["command"].(string)
			if !isStandaloneDodoHookCmd(cmd, agent) {
				return false
			}
		}
		return true
	}
	cmd, _ := m["command"].(string)
	return isStandaloneDodoHookCmd(cmd, agent)
}

func inspectHookEntryDodo(item any, agent string) (cmds []string, invalidClaudeMatcher bool) {
	m, ok := item.(map[string]any)
	if !ok {
		return nil, false
	}
	if cmd, ok := m["command"].(string); ok && isDodoHookCmd(cmd, agent) {
		cmds = append(cmds, cmd)
	}
	if sub, ok := m["hooks"].([]any); ok {
		for _, h := range sub {
			if hm, ok := h.(map[string]any); ok {
				if cmd, ok := hm["command"].(string); ok && isDodoHookCmd(cmd, agent) {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	if agent == "claude" && len(cmds) > 0 {
		if matcher, ok := m["matcher"].(string); ok && strings.TrimSpace(matcher) == "*" {
			invalidClaudeMatcher = true
		}
	}
	return cmds, invalidClaudeMatcher
}

func appendUniqueStr(slice []string, s string) []string {
	for _, existing := range slice {
		if existing == s {
			return slice
		}
	}
	return append(slice, s)
}

// IsExternalHookInstalled reports whether path already contains Dodo-managed
// hook entries for agentID.
func IsExternalHookInstalled(agentID, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := string(data)
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return strings.Contains(content, dodoHookCmdMarker) && strings.Contains(content, agentID)
	}
	if id == "codex" && isCodexTOMLPath(path) {
		return codexHasDodoNotify(content)
	}
	if id == "pi" || id == "opencode" {
		return isManagedJSHookContent(id, content)
	}
	if id == "agy" {
		return inspectAGYHookFile(path, data, content, exec.LookPath).Installed
	}
	if root, err := unmarshalHookJSONObject(path, data); err == nil {
		hooksObj, _ := root["hooks"].(map[string]any)
		for _, rawList := range hooksObj {
			if list, ok := rawList.([]any); ok && hookListHasDodo(list, id) {
				return true
			}
		}
		return false
	}
	return isDodoHookCmd(content, id)
}

// ExternalHookConfigSnippet returns a ready-to-paste hook configuration snippet
// for the given external agent (claude|gemini|codex|cursor|generic).
func ExternalHookConfigSnippet(agent, binary string) (string, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "claude-code":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("claude", bin, claudeHookEvents), "", "  ")
		return string(b) + "\n", err
	case "gemini", "gemini-cli":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("gemini", bin, geminiHookEvents), "", "  ")
		return string(b) + "\n", err
	case "cursor", "cursor-agent":
		b, err := json.MarshalIndent(buildCursorHooksMap(bin), "", "  ")
		return string(b) + "\n", err
	case "agy", "antigravity":
		b, err := json.MarshalIndent(buildAGYHooksMap(bin), "", "  ")
		return string(b) + "\n", err
	case "pi", "pi-coding-agent":
		return buildPiHookExtension(bin), nil
	case "opencode":
		return buildOpenCodeHookPlugin(bin), nil
	case "codex", "openai-codex":
		b, err := json.MarshalIndent(buildStandardJSONHooksMap("codex", bin, codexHookEvents), "", "  ")
		return string(b) + "\n", err
	case "generic":
		cmd := DodoHookCommand(bin, "my-agent")
		var sb strings.Builder
		sb.WriteString("# Forward any external agent lifecycle event into Dodo:\n")
		fmt.Fprintf(&sb, "%s --event PreToolUse --tool Bash --message \"go test\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PermissionRequest --message \"Approve command\"\n", cmd)
		fmt.Fprintf(&sb, "%s --event PostEdit --file main.go\n", cmd)
		fmt.Fprintf(&sb, "%s --event Stop\n", cmd)
		return sb.String(), nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, cursor, agy, pi, opencode, or generic)", agent)
	}
}
