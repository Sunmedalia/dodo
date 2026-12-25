package agentctrl

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"dodo/internal/textutil"
)

var (
	rawDiffStatParenRe = regexp.MustCompile(`^(.*?)\s+\(\+(\d+)\s+[−-](\d+)\)\s*$`)
	rawDiffStatBareRe  = regexp.MustCompile(`^(.*?)\s+\+(\d+)\s+[−-](\d+)\s*$`)
)

// FormatToolTitleFromInput extracts a concise human-readable "<Verb> <Target>"
// title from a tool's raw JSON input. Workspace-internal paths are normalized
// to forward-slash relative paths.
func FormatToolTitleFromInput(toolName string, rawInput json.RawMessage, workspaceRoot string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "Tool"
	}
	trimmed := strings.TrimSpace(string(rawInput))
	var obj map[string]any
	if trimmed != "" && strings.HasPrefix(trimmed, "{") {
		_ = json.Unmarshal([]byte(trimmed), &obj)
	}

	relPath := func(p string) string {
		return displayToolPath(p, workspaceRoot)
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := obj[k].(string); ok {
				if s := strings.TrimSpace(v); s != "" {
					return s
				}
			}
		}
		return ""
	}
	intField := func(keys ...string) int {
		for _, k := range keys {
			switch v := obj[k].(type) {
			case float64:
				return int(v)
			case int:
				return v
			case json.Number:
				if n, err := v.Int64(); err == nil {
					return int(n)
				}
			}
		}
		return 0
	}

	switch name {
	case "Read":
		p := strField("file_path", "path")
		if p == "" {
			return "Read"
		}
		title := "Read " + relPath(p)
		offset := intField("offset")
		limit := intField("limit")
		if offset > 0 && limit > 0 {
			title += fmt.Sprintf(" L%d-L%d", offset, offset+limit-1)
		} else if offset > 0 {
			title += fmt.Sprintf(" L%d+", offset)
		}
		return title

	case "ReadMany":
		var list []string
		if files, ok := obj["files"].([]any); ok && len(files) > 0 {
			for _, it := range files {
				if m, ok := it.(map[string]any); ok {
					for _, k := range []string{"file_path", "path"} {
						if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
							list = append(list, relPath(strings.TrimSpace(s)))
							break
						}
					}
				}
			}
		}
		if len(list) == 0 {
			if paths, ok := obj["paths"].([]any); ok && len(paths) > 0 {
				for _, it := range paths {
					if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
						list = append(list, relPath(strings.TrimSpace(s)))
					}
				}
			}
		}
		if len(list) == 1 {
			return "Read " + list[0]
		}
		if len(list) > 1 {
			return fmt.Sprintf("Read %s (+%d)", list[0], len(list)-1)
		}
		return "Read files"

	case "Edit", "MultiEdit":
		if p := strField("file_path", "path"); p != "" {
			return "Edit " + relPath(p)
		}
		return "Edit"

	case "Write":
		if p := strField("file_path", "path"); p != "" {
			return "Write " + relPath(p)
		}
		return "Write"

	case "FileInfo":
		if p := strField("file_path", "path"); p != "" {
			return "FileInfo " + relPath(p)
		}
		return "FileInfo"

	case "Outline":
		if p := strField("file_path", "path"); p != "" {
			return "Outline " + relPath(p)
		}
		return "Outline"

	case "ListDir":
		p := strField("path", "dir", "directory")
		if p == "" {
			p = "."
		} else {
			p = relPath(p)
		}
		return "ListDir " + p

	case "Glob":
		if pat := strField("pattern"); pat != "" {
			return "Glob " + singleLineCompact(pat, 96)
		}
		return "Glob"

	case "Grep":
		pat := strField("pattern")
		if pat == "" {
			return "Grep"
		}
		title := "Grep " + singleLineCompact(pat, 72)
		if p := strField("path"); p != "" {
			title += " in " + relPath(p)
		}
		return title

	case "Bash":
		if cmd := strField("command"); cmd != "" {
			return "Bash " + singleLineCompact(cmd, 120)
		}
		return "Bash"

	case "Exec":
		prog := strField("program")
		var args []string
		if rawArgs, ok := obj["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					args = append(args, s)
				}
			}
		}
		full := strings.TrimSpace(prog + " " + strings.Join(args, " "))
		if full != "" {
			return "Exec " + singleLineCompact(full, 120)
		}
		return "Exec"

	case "PowerShell":
		if script := strField("script", "command"); script != "" {
			return "PowerShell " + singleLineCompact(script, 120)
		}
		return "PowerShell"

	case "Git":
		sub := strField("subcommand", "command", "action", "op")
		if sub == "" {
			return "Git"
		}
		title := "Git " + sub
		if p := strField("path", "file_path"); p != "" {
			title += " " + relPath(p)
		} else if rawArgs, ok := obj["args"].([]any); ok && len(rawArgs) > 0 {
			var args []string
			for _, a := range rawArgs {
				if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
					args = append(args, strings.TrimSpace(s))
				}
			}
			if len(args) > 0 {
				title += " " + singleLineCompact(strings.Join(args, " "), 72)
			}
		}
		return title

	case "web_search":
		if q := strField("query"); q != "" {
			return "WebSearch " + singleLineCompact(q, 80)
		}
		return "WebSearch"

	case "web_fetch":
		if rawURL := strField("url"); rawURL != "" {
			return "WebFetch " + compactURLTarget(rawURL)
		}
		return "WebFetch"

	case "load_skill":
		if s := strField("name"); s != "" {
			return "Skill " + s
		}
		return "Skill"

	case "mcp_tool_search":
		if q := strField("query"); q != "" {
			return "MCP Search " + singleLineCompact(q, 72)
		}
		return "MCP Search"

	case "spawn_subagent":
		role := strField("role")
		task := singleLineCompact(strField("prompt", "task", "instruction"), 72)
		switch {
		case role != "" && task != "":
			return "Agent " + role + " · " + task
		case role != "" && task == "":
			return "Agent " + role
		case task != "":
			return "Agent " + task
		default:
			return "Agent"
		}

	case "update_plan":
		return "Plan"

	case "Inbox":
		if act := strField("action"); act != "" {
			return "Inbox " + act
		}
		return "Inbox"
	}

	if strings.HasPrefix(name, "mcp__") {
		rest := strings.TrimPrefix(name, "mcp__")
		if srv, tool, ok := strings.Cut(rest, "__"); ok && srv != "" && tool != "" {
			return "MCP " + srv + "/" + tool
		}
	}

	return name
}

// NormalizeToolTitle cleans up raw tool titles for human-facing transcript display,
// falling back to FormatToolTitleFromInput when the title is empty or just the bare tool name.
func NormalizeToolTitle(toolName, rawTitle string, rawInput json.RawMessage, workspaceRoot string, isError bool) string {
	title := strings.TrimSpace(rawTitle)
	name := strings.TrimSpace(toolName)
	if title == "" || strings.EqualFold(title, name) || (name == "Bash" && title == "Run") {
		fromInput := FormatToolTitleFromInput(name, rawInput, workspaceRoot)
		if fromInput != "" {
			title = fromInput
		} else if title == "" {
			title = name
		}
	}

	switch {
	case strings.HasPrefix(title, "Run (bg): "):
		title = "Bash (bg) " + strings.TrimSpace(strings.TrimPrefix(title, "Run (bg): "))
	case strings.HasPrefix(title, "Run: "):
		title = "Bash " + strings.TrimSpace(strings.TrimPrefix(title, "Run: "))
	case strings.HasPrefix(title, "load_skill "):
		title = "Skill " + strings.TrimSpace(strings.TrimPrefix(title, "load_skill "))
	case title == "load_skill":
		title = "Skill"
	case strings.HasPrefix(title, "mcp_tool_search "):
		title = "MCP Search " + strings.TrimSpace(strings.TrimPrefix(title, "mcp_tool_search "))
	case title == "mcp_tool_search":
		title = "MCP Search"
	case strings.HasPrefix(title, "Subagent["):
		if end := strings.IndexByte(title, ']'); end > len("Subagent[") {
			role := title[len("Subagent["):end]
			rest := strings.TrimSpace(title[end+1:])
			if rest != "" {
				title = "Agent " + role + " · " + rest
			} else {
				title = "Agent " + role
			}
		}
	}

	if !isError && (name == "Bash" || name == "Exec" || name == "PowerShell" || strings.HasPrefix(title, "Bash ") || strings.HasPrefix(title, "Exec ") || strings.HasPrefix(title, "PowerShell ")) {
		title = strings.TrimSuffix(title, " (exit 0)")
	}

	// Normalize diff stat suffix "(+A -R)" or "+A -R" -> "  +A −R" (unicode minus)
	// only for file-editing tools so commands like `Bash echo +1 -2` stay untouched.
	isFileEdit := name == "Edit" || name == "MultiEdit" || name == "Write" ||
		strings.HasPrefix(title, "Edit ") || strings.HasPrefix(title, "MultiEdit ") || strings.HasPrefix(title, "Write ")
	if isFileEdit {
		if m := rawDiffStatParenRe.FindStringSubmatch(title); len(m) == 4 {
			title = fmt.Sprintf("%s  +%s −%s", strings.TrimSpace(m[1]), m[2], m[3])
		} else if m := rawDiffStatBareRe.FindStringSubmatch(title); len(m) == 4 {
			title = fmt.Sprintf("%s  +%s −%s", strings.TrimSpace(m[1]), m[2], m[3])
		}
	}

	return title
}

func displayToolPath(p, workspaceRoot string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	// Handle POSIX absolute paths directly so Windows hosts and Remote-SSH Linux
	// workspaces normalize identically.
	if workspaceRoot != "" && strings.HasPrefix(workspaceRoot, "/") && strings.HasPrefix(s, "/") {
		rootClean := path.Clean(workspaceRoot)
		sClean := path.Clean(s)
		if sClean == rootClean {
			return "."
		}
		if rootClean == "/" {
			return strings.TrimPrefix(sClean, "/")
		}
		if strings.HasPrefix(sClean, rootClean+"/") {
			return strings.TrimPrefix(sClean, rootClean+"/")
		}
	}
	if workspaceRoot != "" && filepath.IsAbs(s) {
		if rel, err := filepath.Rel(workspaceRoot, s); err == nil && rel != "" {
			relSlash := filepath.ToSlash(rel)
			if relSlash != ".." && !strings.HasPrefix(relSlash, "../") {
				return relSlash
			}
		}
	}
	s = filepath.ToSlash(s)
	s = strings.TrimPrefix(s, "./")
	if s == "" {
		return "."
	}
	return s
}

func compactURLTarget(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return singleLineCompact(rawURL, 72)
	}
	out := u.Host + u.Path
	return singleLineCompact(strings.TrimSuffix(out, "/"), 72)
}

func singleLineCompact(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	return textutil.TruncateRunesEllipsis(s, maxRunes, "…")
}
