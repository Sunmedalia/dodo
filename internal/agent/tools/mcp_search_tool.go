package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// MCPToolSearchTool provides on-demand progressive discovery and activation of
// connected MCP tools without bloating the primary prompt's req.Tools prefix or
// invalidating KV prompt caches when MCP servers connect asynchronously.
type MCPToolSearchTool struct{}

func (MCPToolSearchTool) Name() string   { return "mcp_tool_search" }
func (MCPToolSearchTool) Kind() string   { return "search" }
func (MCPToolSearchTool) ReadOnly() bool { return true }
func (MCPToolSearchTool) Description() string {
	return "Search and activate external MCP tools on demand. Call this with a short query (or empty query to list connected servers/tools) to inspect MCP tool schemas and make matching tools callable."
}
func (MCPToolSearchTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "Keywords matching the MCP tool name, capability, or server (omit or leave empty to list available MCP servers and top tools)."
    },
    "server": {
      "type": "string",
      "description": "Optional MCP server ID filter."
    },
    "limit": {
      "type": "integer",
      "description": "Maximum tools to return and activate (default 8, max 20)."
    }
  }
}`)
}

func (MCPToolSearchTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Query  string `json:"query"`
		Server string `json:"server"`
		Limit  int    `json:"limit"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return ToolOutput{IsError: true, Title: "mcp_tool_search", Text: "invalid mcp_tool_search arguments: " + err.Error()}
		}
	}
	if ec == nil || ec.SearchMCPTools == nil {
		return ToolOutput{Title: "mcp_tool_search", Text: "No MCP servers are configured for this session."}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 8
	}
	if limit > 20 {
		limit = 20
	}
	res, err := ec.SearchMCPTools(ctx, strings.TrimSpace(in.Query), strings.TrimSpace(in.Server), limit)
	if err != nil {
		return ToolOutput{IsError: true, Title: "mcp_tool_search", Text: fmt.Sprintf("MCP tool search failed: %v", err)}
	}
	shaped, spill := ShapeOutput(res, ec.ScratchDir, "mcp-search", 16*1024)
	title := "mcp_tool_search"
	if q := strings.TrimSpace(in.Query); q != "" {
		title += ": " + q
	}
	return ToolOutput{Title: title, Text: shaped, SpillPath: spill}
}
