package groupmcp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// SupportedClients lists all external CLI clients supported by FormatClientConfig.
var SupportedClients = []string{"generic", "claude", "codex", "gemini", "opencode", "cursor"}

// PrintConfigOptions controls how dodo mcp print-config formats its snippet.
type PrintConfigOptions struct {
	Client     string
	BinaryPath string
	Dir        string
	JSON       bool
}

// FormatClientConfig generates a ready-to-use MCP configuration snippet pointing
// at opts.BinaryPath (normalized to an absolute path when possible).
func FormatClientConfig(opts PrintConfigOptions) (string, error) {
	client := strings.ToLower(strings.TrimSpace(opts.Client))
	if client == "" {
		client = "generic"
	}
	switch client {
	case "generic", "claude", "codex", "gemini", "opencode", "cursor":
	default:
		return "", fmt.Errorf("unsupported client %q (supported: %s)", opts.Client, strings.Join(SupportedClients, ", "))
	}

	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = "dodo"
	} else if abs, err := filepath.Abs(bin); err == nil {
		bin = abs
	}

	args := []string{"mcp", "group"}
	if dir := strings.TrimSpace(opts.Dir); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		args = append(args, "--dir", dir)
	}

	switch client {
	case "opencode":
		cmd := append([]string{bin}, args...)
		payload := map[string]any{
			"mcp": map[string]any{
				ServerName: map[string]any{
					"type":    "local",
					"command": cmd,
					"enabled": true,
				},
			},
		}
		return marshalPrettyJSON(payload)

	case "claude":
		if opts.JSON {
			return marshalStandardMCPServersJSON(bin, args)
		}
		var parts []string
		parts = append(parts, "claude", "mcp", "add", ServerName, "--", shellQuote(bin))
		for _, a := range args {
			parts = append(parts, shellQuote(a))
		}
		return strings.Join(parts, " ") + "\n", nil

	case "codex":
		if opts.JSON {
			return marshalStandardMCPServersJSON(bin, args)
		}
		quotedArgs := make([]string, len(args))
		for i, a := range args {
			quotedArgs[i] = strconv.Quote(a)
		}
		return fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [%s]\n", ServerName, strconv.Quote(bin), strings.Join(quotedArgs, ", ")), nil

	default:
		// generic, gemini, cursor all share the standard mcpServers schema.
		return marshalStandardMCPServersJSON(bin, args)
	}
}

func marshalStandardMCPServersJSON(bin string, args []string) (string, error) {
	payload := map[string]any{
		"mcpServers": map[string]any{
			ServerName: map[string]any{
				"command": bin,
				"args":    args,
			},
		},
	}
	return marshalPrettyJSON(payload)
}

func marshalPrettyJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || strings.ContainsRune("/_.-:@=+", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
