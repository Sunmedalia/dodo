package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// MCPCallTool invokes an MCP tool discovered via mcp_tool_search by server and
// tool name without adding per-tool schemas to the prompt prefix.
type MCPCallTool struct {
	registry *Registry
}

func (MCPCallTool) Name() string { return "mcp_call" }
func (MCPCallTool) Kind() string { return "other" }

// ReadOnly MUST be false so parallel read-only batching never executes
// mutating MCP tools concurrently.
func (MCPCallTool) ReadOnly() bool { return false }

func (MCPCallTool) Description() string {
	return "Invoke an MCP tool discovered via mcp_tool_search by server and tool name without adding its schema to the tool prefix."
}

func (MCPCallTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"server":{"type":"string","description":"MCP server ID"},"tool":{"type":"string","description":"MCP tool name on that server"},"arguments":{"type":"object","description":"Tool input arguments object"}},"required":["server","tool"],"additionalProperties":false}`)
}

func (t MCPCallTool) Execute(ctx context.Context, ec *ExecContext, rawInput json.RawMessage) ToolOutput {
	var in struct {
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(bytes.TrimSpace(rawInput)) > 0 {
		if err := json.Unmarshal(rawInput, &in); err != nil {
			return ToolOutput{IsError: true, Title: "mcp_call", Text: "invalid mcp_call arguments: " + err.Error()}
		}
	}
	server := strings.TrimSpace(in.Server)
	toolName := strings.TrimSpace(in.Tool)
	if server == "" || toolName == "" {
		return ToolOutput{IsError: true, Title: "mcp_call", Text: "both server and tool are required"}
	}
	title := fmt.Sprintf("MCP %s/%s", server, toolName)
	if t.registry == nil {
		return ToolOutput{
			IsError:  true,
			Title:    title,
			Metadata: map[string]any{"mcpServer": server},
			Text:     "MCP tool registry is unavailable",
		}
	}

	targetName := MCPToolName(server, toolName)
	target, ok := t.registry.Get(targetName)
	if !ok {
		return ToolOutput{
			IsError:  true,
			Title:    title,
			Metadata: map[string]any{"mcpServer": server},
			Text:     fmt.Sprintf("unknown MCP tool %s/%s; call mcp_tool_search to discover available tools", server, toolName),
		}
	}
	switch adapter := target.(type) {
	case MCPToolAdapter:
		if adapter.Desc.ServerID != server || adapter.Desc.Name != toolName {
			return ToolOutput{
				IsError:  true,
				Title:    title,
				Metadata: map[string]any{"mcpServer": server},
				Text:     fmt.Sprintf("unknown MCP tool %s/%s; call mcp_tool_search to discover available tools", server, toolName),
			}
		}
	case *MCPToolAdapter:
		if adapter == nil || adapter.Desc.ServerID != server || adapter.Desc.Name != toolName {
			return ToolOutput{
				IsError:  true,
				Title:    title,
				Metadata: map[string]any{"mcpServer": server},
				Text:     fmt.Sprintf("unknown MCP tool %s/%s; call mcp_tool_search to discover available tools", server, toolName),
			}
		}
	default:
		return ToolOutput{
			IsError:  true,
			Title:    title,
			Metadata: map[string]any{"mcpServer": server},
			Text:     fmt.Sprintf("tool %s is not an MCP tool", targetName),
		}
	}

	mode := ""
	allowSubagent := false
	if ec != nil {
		mode = ec.Mode
		allowSubagent = ec.AllowSubagent
	}
	if !AllowedInMode(target, mode, allowSubagent) {
		return ToolOutput{
			IsError:  true,
			Title:    title,
			Metadata: map[string]any{"permissionDenied": true, "mcpServer": server},
			Text:     fmt.Sprintf("MCP tool %s/%s is disabled in %s mode (read-only).", server, toolName, mode),
		}
	}
	if ec != nil && ec.Host != nil && ec.Host.ReadOnly() && !target.ReadOnly() {
		return ToolOutput{
			IsError:  true,
			Title:    title,
			Metadata: map[string]any{"permissionDenied": true, "mcpServer": server},
			Text:     fmt.Sprintf("MCP tool %s/%s is disabled on a read-only host.", server, toolName),
		}
	}

	args := bytes.TrimSpace(in.Arguments)
	if len(args) == 0 || bytes.Equal(args, []byte("null")) {
		args = json.RawMessage(`{}`)
	} else {
		var obj map[string]any
		if err := json.Unmarshal(args, &obj); err != nil || obj == nil {
			return ToolOutput{
				IsError:  true,
				Title:    title,
				Metadata: map[string]any{"mcpServer": server},
				Text:     "invalid mcp_call arguments: arguments must be a JSON object",
			}
		}
	}

	out := target.Execute(ctx, ec, args)
	if out.Metadata == nil {
		out.Metadata = make(map[string]any, 1)
	}
	out.Metadata["mcpServer"] = server
	return out
}
