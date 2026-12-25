package contract

import (
	"encoding/json"
	"time"

	"dodo/internal/config"
)

const (
	MCPStateDisabled     = "disabled"
	MCPStateDisconnected = "disconnected"
	MCPStateConnecting   = "connecting"
	MCPStateConnected    = "connected"
	MCPStateError        = "error"
)

// MCPServerCapabilities captures feature groups advertised during initialize.
type MCPServerCapabilities struct {
	Tools     bool
	Resources bool
	Prompts   bool
}

// MCPToolDescriptor represents one tool discovered from an MCP server.
type MCPToolDescriptor struct {
	ServerID        string
	Name            string
	Title           string
	Description     string
	InputSchema     json.RawMessage
	ReadOnlyHint    bool
	DestructiveHint bool
}

// MCPResourceDescriptor represents one readable resource advertised by an MCP server.
type MCPResourceDescriptor struct {
	ServerID    string
	URI         string
	Name        string
	Description string
	MimeType    string
}

// MCPPromptArgument describes one parameter of an MCP prompt template.
type MCPPromptArgument struct {
	Name        string
	Description string
	Required    bool
}

// MCPPromptDescriptor represents one prompt template advertised by an MCP server.
type MCPPromptDescriptor struct {
	ServerID    string
	Name        string
	Description string
	Arguments   []MCPPromptArgument
}

// MCPServerStatus captures the live connection state and capabilities of one MCP server.
type MCPServerStatus struct {
	ID                   string
	Source               string // "global" | "workspace:.dodo/mcp.json" | "workspace:.mcp.json"
	BindingScope         string // canonical workspace identity for workspace-declared servers
	Config               config.MCPServerConfig
	State                string
	ServerName           string
	ServerVersion        string
	Capabilities         MCPServerCapabilities
	Tools                []MCPToolDescriptor
	Resources            []MCPResourceDescriptor
	Prompts              []MCPPromptDescriptor
	LastError            string
	StderrTail           string
	SecretRebindRequired bool
	ConnectedAt          time.Time
}
