package tools

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

const (
	MCPStateDisabled     = "disabled"
	MCPStateDisconnected = "disconnected"
	MCPStateConnecting   = "connecting"
	MCPStateConnected    = "connected"
	MCPStateError        = "error"
)

// MCPServerStatus captures the live connection state and capabilities of one MCP server.
type MCPServerStatus struct {
	ID                   string
	Source               string // "global" | "workspace:.dodo/mcp.json" | "workspace:.dodo/mcp.json" | "workspace:.mcp.json"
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

// MCPTestResult reports the outcome of a standalone MCP server smoke test.
type MCPTestResult struct {
	ServerID     string
	ServerInfo   MCPServerInfo
	Capabilities MCPServerCapabilities
	Tools        []MCPToolDescriptor
	Resources    []MCPResourceDescriptor
	Prompts      []MCPPromptDescriptor
	StderrTail   string
	Elapsed      time.Duration
	Err          error
}

type managedMCPServer struct {
	entry                config.DiscoveredMCPServer
	secrets              map[string]string
	secretRebindRequired bool
	fingerprint          string
	attemptGen           uint64
	cancel               context.CancelFunc
	client               *MCPClient
	status               MCPServerStatus
}

const mcpAutoEagerThreshold = 6

// MCPManager manages the lifecycle, dynamic tool registration, resources, and prompts
// of all configured global and trusted-workspace MCP servers for one session.
type MCPManager struct {
	mu             sync.Mutex
	notifyMu       sync.Mutex // serializes onChange notifications so newer snapshots are never overtaken
	genSeq         uint64
	appliedRev     uint64
	closed         bool
	deferredMode   string // ""/"never" | "auto" | "always"
	prefixLocked   bool   // true once the first LLM turn starts; "auto" defers later arrivals for KV stability
	registry       *Registry
	secretEnvNames []string
	toolResolver   *toolpath.Resolver
	httpTransport  http.RoundTripper
	onChange       func([]MCPServerStatus)
	servers        map[string]*managedMCPServer
}

// LockToolPrefix signals that the primary prompt tool prefix is active so
// "auto" deferred loading keeps late-arriving MCP tools deferred instead of
// mutating req.Tools mid-session and invalidating provider KV caches.
func (m *MCPManager) LockToolPrefix() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.prefixLocked = true
	m.mu.Unlock()
}

// SetDeferredLoading controls whether dynamically discovered MCP tools and
// mcp_read_resource are registered as deferred ("always") vs eager ("never").
// Switching from deferred to eager immediately promotes any already-connected
// deferred MCP tools into StableSpecs.
func (m *MCPManager) SetDeferredLoading(enabled bool) {
	if enabled {
		m.SetDeferredLoadingMode("always")
	} else {
		m.SetDeferredLoadingMode("never")
	}
}

// SetDeferredLoadingMode configures MCP deferred loading policy:
//   - "never":  always register MCP tools eagerly into StableSpecs
//   - "always": always register MCP tools deferred until mcp_tool_search activates them
//   - "auto":   register small toolsets (<= 6 total tools) eagerly before Turn 1
//     and defer larger toolsets or async arrivals after LockToolPrefix()
func (m *MCPManager) SetDeferredLoadingMode(mode string) {
	if m == nil {
		return
	}
	norm := strings.ToLower(strings.TrimSpace(mode))
	switch norm {
	case "auto", "always", "never":
	default:
		norm = "never"
	}
	m.mu.Lock()
	m.deferredMode = norm
	m.syncMCPCallToolLocked()
	reg := m.registry
	var candidates []string
	if norm == "never" && reg != nil {
		seen := make(map[string]struct{})
		addCandidate := func(name string) {
			if _, dup := seen[name]; dup {
				return
			}
			seen[name] = struct{}{}
			candidates = append(candidates, name)
		}
		for _, srv := range m.servers {
			if srv.client != nil && srv.status.State == MCPStateConnected {
				for _, d := range srv.status.Tools {
					addCandidate(MCPToolName(d.ServerID, d.Name))
				}
				if srv.status.Capabilities.Resources || len(srv.status.Resources) > 0 {
					addCandidate("mcp_read_resource")
				}
			}
		}
	}
	m.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	var toPromote []string
	for _, name := range candidates {
		if reg.IsDeferred(name) {
			toPromote = append(toPromote, name)
		}
	}
	sort.Strings(toPromote)
	for _, name := range toPromote {
		reg.ActivateDeferred(name)
	}
}

func (m *MCPManager) shouldDeferToolsLocked(serverID string, incomingCount int) bool {
	switch m.deferredMode {
	case "always":
		return true
	case "auto":
		if m.prefixLocked {
			return true
		}
		total := incomingCount
		for id, srv := range m.servers {
			if id == serverID {
				continue
			}
			if srv.client != nil && srv.status.State == MCPStateConnected {
				total += len(srv.status.Tools)
			}
		}
		return total > mcpAutoEagerThreshold
	default: // "" or "never"
		return false
	}
}

// SetSecretEnvNames updates the LLM provider secret env var names scrubbed from
// stdio MCP child processes and blocked from workspace ${env:...} expansion.
func (m *MCPManager) SetSecretEnvNames(names []string) {
	if m == nil {
		return
	}
	copied := append([]string(nil), names...)
	m.mu.Lock()
	m.secretEnvNames = copied
	m.mu.Unlock()
}

// SetToolResolver sets the toolpath.Resolver used to locate stdio MCP binaries
// and inject ExtraPaths into stdio child PATH.
func (m *MCPManager) SetToolResolver(r *toolpath.Resolver) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.toolResolver = r
	m.mu.Unlock()
}

// SetHTTPTransport overrides the HTTP RoundTripper used for Streamable HTTP MCP servers (primarily for tests).
func (m *MCPManager) SetHTTPTransport(rt http.RoundTripper) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.httpTransport = rt
	m.mu.Unlock()
}

func (m *MCPManager) nextGenLocked() uint64 {
	m.genSeq++
	return m.genSeq
}

func canonicalWorkspaceMCPScope(backend workspace.Backend, root string, isRemote bool) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if backend != nil {
		if k := strings.TrimSpace(backend.TrustKey(root)); k != "" {
			return k
		}
	}
	if isRemote {
		return "remote:" + strings.TrimRight(root, "/")
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = filepath.Clean(real)
	}
	return root
}

// NewMCPManager creates an MCPManager bound to reg.
func NewMCPManager(reg *Registry, secretEnvNames []string, onChange func([]MCPServerStatus)) *MCPManager {
	if reg != nil {
		reg.RegisterDeferred(MCPCallTool{registry: reg})
	}
	return &MCPManager{
		registry:       reg,
		secretEnvNames: append([]string(nil), secretEnvNames...),
		onChange:       onChange,
		servers:        make(map[string]*managedMCPServer),
	}
}

// DiscoverWorkspaceMCP reads project-level .mcp.json, .dodo/mcp.json, and .dodo/mcp.json (in order,
// with .dodo/mcp.json taking highest precedence). Callers must ONLY invoke this for trusted workspaces.
func DiscoverWorkspaceMCP(ctx context.Context, backend workspace.Backend, root string, isRemote bool) []config.DiscoveredMCPServer {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	readRel := func(rel string) ([]byte, bool) {
		var abs string
		if isRemote {
			abs = strings.TrimRight(root, "/") + "/" + strings.TrimLeft(rel, "/")
		} else {
			abs = filepath.Join(root, filepath.FromSlash(rel))
		}
		if backend != nil {
			prev, err := backend.ReadPreview(ctx, abs, 128*1024)
			if err != nil || len(prev.Data) == 0 {
				return nil, false
			}
			return prev.Data, true
		}
		data, err := os.ReadFile(abs)
		if err != nil || len(data) == 0 {
			return nil, false
		}
		return data, true
	}

	scope := canonicalWorkspaceMCPScope(backend, root, isRemote)
	var batches [][]config.DiscoveredMCPServer
	// 1. Project config (.dodo/config.jsonc preferred over .dodo/config.json)
	//    nativeAgent.mcpServers stay workspace-scoped (never promoted to global).
	for _, rel := range []string{".dodo/config.jsonc", ".dodo/config.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := config.ParseProjectConfigMCPServers(data, source)
		if err != nil {
			batches = append(batches, []config.DiscoveredMCPServer{{
				ID:           rel,
				Source:       source,
				BindingScope: scope,
				Error:        err.Error(),
			}})
		} else if len(parsed) > 0 {
			for i := range parsed {
				parsed[i].BindingScope = scope
			}
			batches = append(batches, parsed)
		}
		break
	}
	// 2. Dedicated workspace MCP manifests (.mcp.json, .dodo/mcp.json).
	for _, rel := range []string{".mcp.json", ".dodo/mcp.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := config.ParseMCPConfigFile(data, source)
		if err != nil {
			batches = append(batches, []config.DiscoveredMCPServer{{
				ID:           rel,
				Source:       source,
				BindingScope: scope,
				Error:        err.Error(),
			}})
			continue
		}
		if len(parsed) > 0 {
			for i := range parsed {
				parsed[i].BindingScope = scope
			}
			batches = append(batches, parsed)
		}
	}
	if len(batches) == 0 {
		return nil
	}
	return config.MergeMCPServers(nil, batches...)
}
