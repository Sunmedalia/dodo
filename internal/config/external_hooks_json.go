package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

func buildStandardJSONHooksMap(agent, binary string, events []string) map[string]any {
	cmd := DodoHookCommand(binary, agent)
	hooks := make(map[string]any, len(events))
	for _, ev := range events {
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
		// Gemini CLI explicitly recommends matcher "*" on BeforeTool/AfterTool.
		// Codex CLI uses regex matchers on PreToolUse/PostToolUse (".*").
		// Claude Code compiles matcher as a JavaScript regex where bare "*" is
		// invalid; omitting matcher matches all tools cleanly.
		if agent == "gemini" && (ev == "BeforeTool" || ev == "AfterTool") {
			entry["matcher"] = "*"
		} else if agent == "codex" && (ev == "SessionStart" || ev == "PreToolUse" || ev == "PostToolUse") {
			entry["matcher"] = ".*"
		}
		hooks[ev] = []any{entry}
	}
	return map[string]any{"hooks": hooks}
}

func cursorHookSpecs(binary string) [][2]string {
	base := DodoHookCommand(binary, "cursor")
	return [][2]string{
		{"beforeShellExecution", base + " --event PreToolUse --tool Bash"},
		{"afterFileEdit", base + " --event PostEdit --tool Edit"},
		{"stop", base + " --event Stop"},
	}
}

func buildCursorHooksMap(binary string) map[string]any {
	hooks := map[string]any{}
	for _, spec := range cursorHookSpecs(binary) {
		hooks[spec[0]] = []any{
			map[string]any{"command": spec[1]},
		}
	}
	return map[string]any{
		"version": 1,
		"hooks":   hooks,
	}
}

func installStandardJSONHookFile(path, agent, binary string, events []string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}

		var hooksObj map[string]any
		if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
			m, ok := rawHooks.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
			}
			hooksObj = m
		} else {
			hooksObj = map[string]any{}
		}
		cmd := DodoHookCommand(bin, agent)
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, ev := range events {
			var existing []any
			if rawEv, exists := hooksObj[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected hooks.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, agent) {
				if upgraded, changed := upgradeStandardDodoHookListForEvent(existing, agent, ev, bin); changed {
					hooksObj[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			entry := map[string]any{
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": cmd,
					},
				},
			}
			if agent == "gemini" && (ev == "BeforeTool" || ev == "AfterTool") {
				entry["matcher"] = "*"
			} else if agent == "codex" && (ev == "SessionStart" || ev == "PreToolUse" || ev == "PostToolUse") {
				entry["matcher"] = ".*"
			}
			hooksObj[ev] = append(existing, entry)
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["hooks"] = hooksObj

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "hooks")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            agent,
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

// upgradeStandardDodoHookList repairs outdated standalone Dodo hook entries
// (e.g. legacy invalid Claude matcher "*" or stale "dodo" binary path) while
// preserving any user-added CLI flags (such as --no-inbox or --strict) as well
// as user-defined hooks and combined shell commands.
func upgradeStandardDodoHookList(list []any, agent, wantBinary string) ([]any, bool) {
	return upgradeStandardDodoHookListForEvent(list, agent, "", wantBinary)
}

func upgradeStandardDodoHookListForEvent(list []any, agent, eventName, wantBinary string) ([]any, bool) {
	changed := false
	out := make([]any, len(list))
	for i, item := range list {
		out[i] = item
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if sub, hasSub := m["hooks"].([]any); hasSub {
			allStandaloneDodo := len(sub) > 0
			subChanged := false
			newSub := make([]any, len(sub))
			for j, h := range sub {
				newSub[j] = h
				hm, ok := h.(map[string]any)
				if !ok {
					allStandaloneDodo = false
					continue
				}
				cmd, _ := hm["command"].(string)
				if isStandaloneDodoHookCmd(cmd, agent) {
					nextCmd := replaceShellCommandBinary(cmd, wantBinary)
					if nextCmd != cmd {
						cpH := cloneMap(hm)
						cpH["command"] = nextCmd
						newSub[j] = cpH
						subChanged = true
					}
				} else {
					allStandaloneDodo = false
				}
			}
			removeBadMatcher := false
			if agent == "claude" && allStandaloneDodo {
				if matcher, ok := m["matcher"].(string); ok && strings.TrimSpace(matcher) == "*" {
					removeBadMatcher = true
				}
			}
			addCodexSessionMatcher := false
			if agent == "codex" && eventName == "SessionStart" && allStandaloneDodo {
				if matcher, _ := m["matcher"].(string); strings.TrimSpace(matcher) == "" {
					addCodexSessionMatcher = true
				}
			}
			if subChanged || removeBadMatcher || addCodexSessionMatcher {
				cpM := cloneMap(m)
				if subChanged {
					cpM["hooks"] = newSub
				}
				if removeBadMatcher {
					delete(cpM, "matcher")
				}
				if addCodexSessionMatcher {
					cpM["matcher"] = ".*"
				}
				out[i] = cpM
				changed = true
			}
			continue
		}
		if cmd, ok := m["command"].(string); ok && isStandaloneDodoHookCmd(cmd, agent) {
			nextCmd := replaceShellCommandBinary(cmd, wantBinary)
			if nextCmd != cmd {
				cpM := cloneMap(m)
				cpM["command"] = nextCmd
				out[i] = cpM
				changed = true
			}
		}
	}
	return out, changed
}

func cloneMap(src map[string]any) map[string]any {
	cp := make(map[string]any, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func installCursorHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, ok := root["version"]; !ok {
			root["version"] = 1
		}
		var hooksObj map[string]any
		if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
			m, ok := rawHooks.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"hooks\" to be a JSON object", path)
			}
			hooksObj = m
		} else {
			hooksObj = map[string]any{}
		}
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, spec := range cursorHookSpecs(bin) {
			ev, cmd := spec[0], spec[1]
			var existing []any
			if rawEv, exists := hooksObj[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected hooks.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, "cursor") {
				if upgraded, changed := upgradeStandardDodoHookList(existing, "cursor", bin); changed {
					hooksObj[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			hooksObj[ev] = append(existing, map[string]any{"command": cmd})
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["hooks"] = hooksObj

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "version", "hooks")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            "cursor",
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

func uninstallJSONHookFile(path, agent string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallJSONHookFileLocked(path, agent, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallJSONHookFileLocked(path, agent string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: agent, Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		return UninstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
	}
	hooksObj, _ := root["hooks"].(map[string]any)
	if hooksObj == nil {
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, nil
	}
	removed := 0
	skippedCombined := 0
	var entries []RemovedHookEntry
	var removedEvents []string
	for _, ev := range orderedHookEventKeys(hooksObj, agent) {
		rawList := hooksObj[ev]
		list, ok := rawList.([]any)
		if !ok {
			continue
		}
		var kept []any
		evRemoved := 0
		for _, item := range list {
			pruned, keep, removedCmds, combined := pruneDodoFromHookEntry(item, agent)
			for _, cmd := range removedCmds {
				entries = append(entries, RemovedHookEntry{Event: ev, Command: cmd})
				removedEvents = appendUniqueStr(removedEvents, ev)
			}
			evRemoved += len(removedCmds)
			removed += len(removedCmds)
			skippedCombined += combined
			if keep {
				kept = append(kept, pruned)
			}
		}
		if evRemoved == 0 {
			continue
		}
		if len(kept) == 0 {
			delete(hooksObj, ev)
		} else {
			hooksObj[ev] = kept
		}
	}
	if removed == 0 {
		if skippedCombined > 0 {
			return UninstallHookResult{Agent: agent, Path: path, SkippedCombined: skippedCombined, DryRun: dryRun}, fmt.Errorf("%s uses a combined shell command containing Dodo hooks; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, nil
	}
	if len(hooksObj) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooksObj
	}
	preservedUser := len(root) > 0
	res := UninstallHookResult{
		Agent:           agent,
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   removedEvents,
		SkippedCombined: skippedCombined,
		PreservedUser:   preservedUser,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	encoded, err := marshalHookRootPreservingJSONC(data, root, "hooks")
	if err != nil {
		return UninstallHookResult{}, err
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}

// pruneDodoFromHookEntry filters out only standalone Dodo-managed commands from
// a single hook entry. Combined shell commands (e.g. "my-cmd && dodo hook emit
// --agent claude") and non-Dodo sibling commands/outer fields are preserved;
// the outer entry is dropped only when its hooks slice becomes empty.
func pruneDodoFromHookEntry(item any, agent string) (any, bool, []string, int) {
	m, ok := item.(map[string]any)
	if !ok {
		return item, true, nil, 0
	}
	if sub, hasSub := m["hooks"].([]any); hasSub {
		keptSub := make([]any, 0, len(sub))
		var removedCmds []string
		combined := 0
		for _, h := range sub {
			if hm, ok := h.(map[string]any); ok {
				if cmd, ok := hm["command"].(string); ok {
					if isStandaloneDodoHookCmd(cmd, agent) {
						removedCmds = append(removedCmds, cmd)
						continue
					}
					if isDodoHookCmd(cmd, agent) {
						combined++
					}
				}
			}
			keptSub = append(keptSub, h)
		}
		if len(removedCmds) == 0 {
			return item, true, nil, combined
		}
		if len(keptSub) == 0 {
			return nil, false, removedCmds, combined
		}
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		cp["hooks"] = keptSub
		return cp, true, removedCmds, combined
	}
	if cmd, ok := m["command"].(string); ok {
		if isStandaloneDodoHookCmd(cmd, agent) {
			return nil, false, []string{cmd}, 0
		}
		if isDodoHookCmd(cmd, agent) {
			return item, true, nil, 1
		}
	}
	return item, true, nil, 0
}

func hookListHasDodo(list []any, agent string) bool {
	for _, item := range list {
		if hookEntryHasDodo(item, agent) {
			return true
		}
	}
	return false
}

func hookEntryHasDodo(item any, agent string) bool {
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if cmd, ok := m["command"].(string); ok && isDodoHookCmd(cmd, agent) {
		return true
	}
	sub, _ := m["hooks"].([]any)
	for _, h := range sub {
		if hm, ok := h.(map[string]any); ok {
			if cmd, ok := hm["command"].(string); ok && isDodoHookCmd(cmd, agent) {
				return true
			}
		}
	}
	return false
}

func isDodoHookCmd(cmd, agent string) bool {
	idx := strings.Index(cmd, dodoHookCmdMarker)
	if idx < 0 {
		return false
	}
	if agent == "" {
		return true
	}
	rest := strings.TrimSpace(cmd[idx+len(dodoHookCmdMarker):])
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimSpace(rest[1:])
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return false
	}
	token := strings.Trim(fields[0], `"'`)
	return strings.EqualFold(token, agent)
}

// isStandaloneDodoHookCmd reports whether cmd is a standalone Dodo hook
// invocation (with no shell chaining, piping, redirection, or subshell
// operators outside quotes), safe to auto-remove during uninstall.
func isStandaloneDodoHookCmd(cmd, agent string) bool {
	if !isDodoHookCmd(cmd, agent) {
		return false
	}
	s := strings.TrimSpace(cmd)
	if s == "" {
		return false
	}
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			} else if c == '`' || (c == '$' && i+1 < len(s) && s[i+1] == '(') {
				return false
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '&', '|', ';', '\n', '\r', '`', '>', '<', '(', ')':
			return false
		case '$':
			if i+1 < len(s) && s[i+1] == '(' {
				return false
			}
		}
	}
	rest := strings.TrimSpace(skipShellWord(s))
	if strings.HasPrefix(rest, "mux ") || strings.HasPrefix(rest, "mux\t") {
		rest = strings.TrimSpace(rest[3:])
	}
	return strings.HasPrefix(rest, dodoHookCmdMarker) && isDodoHookCmd(rest, agent)
}

func skipShellWord(s string) string {
	i := 0
	inDouble := false
	inSingle := false
	escaped := false
	for i < len(s) {
		c := s[i]
		if escaped {
			escaped = false
			i++
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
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
			return s[i:]
		default:
			i++
		}
	}
	return ""
}
