package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"dodo/internal/config"
)

func (m *MCPManager) syncResourceToolLocked() {
	if m.registry == nil {
		return
	}
	hasResources := false
	for _, srv := range m.servers {
		if srv.client != nil && srv.status.State == MCPStateConnected && (srv.status.Capabilities.Resources || len(srv.status.Resources) > 0) {
			hasResources = true
			break
		}
	}
	if hasResources {
		// The resource adapter is shared by all servers. A refresh after
		// prefix lock must not demote an adapter already visible to the model.
		if _, ok := m.registry.Get("mcp_read_resource"); ok {
			return
		}
		if m.shouldDeferToolsLocked("", 0) {
			m.registry.RegisterDeferred(MCPReadResourceTool{})
		} else {
			m.registry.Register(MCPReadResourceTool{})
		}
	} else {
		m.registry.Unregister("mcp_read_resource")
	}
}

func (m *MCPManager) hasEnabledServerLocked() bool {
	for _, srv := range m.servers {
		if srv != nil && !srv.entry.Config.Disabled && srv.entry.Error == "" {
			return true
		}
	}
	return false
}

func (m *MCPManager) syncMCPCallToolLocked() {
	if m.closed || m.prefixLocked || m.registry == nil {
		return
	}
	if m.deferredMode != "auto" && m.deferredMode != "always" {
		return
	}
	if !m.hasEnabledServerLocked() {
		return
	}
	m.registry.ActivateDeferred("mcp_call")
}

// SearchAndActivateTools queries managed MCP servers; non-empty queries search
// and activate matching tools while empty queries browse connected servers,
// tool summaries, and resource URIs without activating schemas.
func (m *MCPManager) SearchAndActivateTools(query, serverFilter string, limit int) string {
	return m.SearchTools(query, serverFilter, limit, nil)
}

// SearchTools queries managed MCP servers with explicit browse vs activate control.
// When activate is nil, non-empty queries activate matching tools and empty queries
// browse without mutating the active req.Tools prefix.
func (m *MCPManager) SearchTools(query, serverFilter string, limit int, activate *bool) string {
	if m == nil {
		return "No MCP servers are configured."
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 20 {
		limit = 20
	}
	snaps := m.Snapshot()
	if len(snaps) == 0 {
		return "No MCP servers are configured for this session."
	}

	query = strings.TrimSpace(query)
	shouldActivate := query != ""
	if activate != nil {
		shouldActivate = *activate
	}

	var statusParts []string
	var visibleResources []MCPResourceDescriptor
	hasResources := false
	for _, st := range snaps {
		if serverFilter != "" && !strings.EqualFold(st.ID, serverFilter) {
			continue
		}
		if st.State == MCPStateConnected {
			statusParts = append(statusParts, fmt.Sprintf("%s (connected: %d tools, %d resources)", st.ID, len(st.Tools), len(st.Resources)))
			if st.Capabilities.Resources || len(st.Resources) > 0 {
				hasResources = true
				visibleResources = append(visibleResources, st.Resources...)
			}
		} else {
			statusParts = append(statusParts, fmt.Sprintf("%s (%s)", st.ID, st.State))
		}
	}
	if len(statusParts) == 0 {
		return fmt.Sprintf("No MCP server matching %q.", serverFilter)
	}

	tokens := strings.Fields(strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(query, "_", " "), "-", " ")))
	type matchItem struct {
		toolName   string
		serverID   string
		rawName    string
		desc       string
		readOnly   bool
		schema     json.RawMessage
		score      int
		isResource bool
	}
	var matches []matchItem
	scoreText := func(name, server, desc string, schema json.RawMessage) int {
		if len(tokens) == 0 {
			return 1
		}
		hayName := strings.ToLower(name + " " + server)
		hayDesc := strings.ToLower(desc)
		haySchema := extractSchemaSearchTerms(schema)
		score := 0
		for _, tok := range tokens {
			if strings.Contains(hayName, tok) {
				score += 10
			} else if strings.Contains(hayDesc, tok) {
				score += 5
			} else if haySchema != "" && strings.Contains(haySchema, tok) {
				score += 2
			}
		}
		return score
	}
	for _, st := range snaps {
		if st.State != MCPStateConnected {
			continue
		}
		if serverFilter != "" && !strings.EqualFold(st.ID, serverFilter) {
			continue
		}
		for _, d := range st.Tools {
			tName := MCPToolName(d.ServerID, d.Name)
			sc := scoreText(tName+" "+d.Name, d.ServerID, d.Description, d.InputSchema)
			if sc > 0 {
				matches = append(matches, matchItem{
					toolName: tName,
					serverID: d.ServerID,
					rawName:  d.Name,
					desc:     d.Description,
					readOnly: d.ReadOnlyHint,
					schema:   d.InputSchema,
					score:    sc,
				})
			}
		}
	}
	if hasResources {
		resTool := MCPReadResourceTool{}
		resHay := resTool.Description()
		includeResourceURIsInScore := len(matches) == 0 || strings.Contains(query, "://")
		if !includeResourceURIsInScore {
			for _, tok := range tokens {
				if tok == "resource" || tok == "resources" || tok == "uri" {
					includeResourceURIsInScore = true
					break
				}
			}
		}
		if includeResourceURIsInScore {
			for _, r := range visibleResources {
				resHay += " " + r.URI + " " + r.Name + " " + r.Description
			}
		}
		if sc := scoreText(resTool.Name(), "mcp resource", resHay, resTool.Schema()); sc > 0 {
			matches = append(matches, matchItem{
				toolName:   resTool.Name(),
				serverID:   "mcp",
				rawName:    resTool.Name(),
				desc:       resTool.Description(),
				readOnly:   true,
				schema:     resTool.Schema(),
				score:      sc,
				isResource: true,
			})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].toolName < matches[j].toolName
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "MCP Servers: %s\n", strings.Join(statusParts, "; "))
	if len(matches) == 0 && (shouldActivate || len(visibleResources) == 0) {
		if query != "" {
			fmt.Fprintf(&sb, "No connected MCP tools matched %q. Call mcp_tool_search with an empty query to browse available tools and resources.", query)
		} else {
			sb.WriteString("No connected MCP tools are currently available.")
		}
		return sb.String()
	}
	totalMatches := len(matches)
	if len(matches) > limit {
		matches = matches[:limit]
	}

	// Browse-only mode: concise index + resource URIs without activating schemas
	// (keeps req.Tools lean and preserves provider KV prompt caches).
	if !shouldActivate {
		if len(matches) > 0 {
			fmt.Fprintf(&sb, "Available MCP tools (%d of %d shown; call mcp_tool_search(query=...) to activate):\n", len(matches), totalMatches)
			for _, it := range matches {
				modeTag := "mutating"
				if it.readOnly {
					modeTag = "read-only"
				}
				desc := singleLineMCPDesc(it.desc, 120)
				if desc != "" {
					fmt.Fprintf(&sb, "- %s [%s] — %s\n", it.toolName, modeTag, desc)
				} else {
					fmt.Fprintf(&sb, "- %s [%s]\n", it.toolName, modeTag)
				}
			}
		}
		appendMCPResourceListing(&sb, visibleResources, nil)
		return strings.TrimRight(sb.String(), "\n")
	}

	m.mu.Lock()
	prefixLocked := m.prefixLocked
	reg := m.registry
	m.mu.Unlock()

	proxyActive := false
	if activate == nil && shouldActivate && prefixLocked && reg != nil {
		if _, ok := reg.Get("mcp_call"); ok && !reg.IsDeferred("mcp_call") {
			proxyActive = true
		}
	}

	if proxyActive {
		fmt.Fprintf(&sb, "Found %d of %d matching MCP tool(s) (invoke via mcp_call without modifying active tool schemas):\n", len(matches), totalMatches)
	} else {
		fmt.Fprintf(&sb, "Activated %d of %d matching MCP tool(s):\n", len(matches), totalMatches)
	}
	matchedResourceTool := false
	for _, it := range matches {
		if it.isResource {
			matchedResourceTool = true
		}
		if !proxyActive && m.registry != nil {
			m.registry.ActivateDeferred(it.toolName)
		}
		modeTag := "mutating"
		if it.readOnly {
			modeTag = "read-only"
		}
		fmt.Fprintf(&sb, "\n- %s [%s]", it.toolName, modeTag)
		if !it.isResource {
			fmt.Fprintf(&sb, " (server=%s, tool=%s)", it.serverID, it.rawName)
		}
		if strings.TrimSpace(it.desc) != "" {
			fmt.Fprintf(&sb, "\n  Description: %s", strings.TrimSpace(it.desc))
		}
		if proxyActive {
			schemaBytes := bytes.TrimSpace(it.schema)
			if len(schemaBytes) == 0 {
				schemaBytes = []byte(`{"type":"object","properties":{}}`)
			}
			var compact bytes.Buffer
			if json.Compact(&compact, schemaBytes) == nil {
				fmt.Fprintf(&sb, "\n  Schema: %s", compact.String())
			} else {
				fmt.Fprintf(&sb, "\n  Schema: %s", string(schemaBytes))
			}
			if !it.isResource {
				if !reg.IsDeferred(it.toolName) {
					fmt.Fprintf(&sb, "\n  Invoke directly via %s(...) or via mcp_call(server=%q, tool=%q, arguments={...}).", it.toolName, it.serverID, it.rawName)
				} else {
					fmt.Fprintf(&sb, "\n  Invoke via mcp_call(server=%q, tool=%q, arguments={...}).", it.serverID, it.rawName)
				}
			} else if reg.IsDeferred("mcp_read_resource") {
				sb.WriteString("\n  Activate via mcp_tool_search(query=\"resource\", activate=true) to call mcp_read_resource.")
			} else {
				sb.WriteString("\n  Invoke via mcp_read_resource(server=..., uri=...).")
			}
		} else if len(it.schema) > 0 {
			fmt.Fprintf(&sb, "\n  Schema: %s", strings.TrimSpace(string(it.schema)))
		}
	}
	if matchedResourceTool && len(visibleResources) > 0 {
		sb.WriteByte('\n')
		appendMCPResourceListing(&sb, visibleResources, tokens)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func appendMCPResourceListing(sb *strings.Builder, resources []MCPResourceDescriptor, filterTokens []string) {
	if len(resources) == 0 {
		return
	}
	var shown []MCPResourceDescriptor
	if len(filterTokens) > 0 {
		for _, r := range resources {
			hay := strings.ToLower(r.ServerID + " " + r.URI + " " + r.Name + " " + r.Description)
			for _, tok := range filterTokens {
				if tok == "resource" || tok == "resources" || tok == "uri" || strings.Contains(hay, tok) {
					shown = append(shown, r)
					break
				}
			}
		}
	}
	if len(shown) == 0 {
		shown = resources
	}
	const maxResourcesShown = 25
	total := len(shown)
	if len(shown) > maxResourcesShown {
		shown = shown[:maxResourcesShown]
	}
	fmt.Fprintf(sb, "\nAvailable MCP Resources (%d of %d; use mcp_read_resource with server and uri):\n", len(shown), total)
	for _, r := range shown {
		fmt.Fprintf(sb, "- server=%s uri=%s", r.ServerID, r.URI)
		if r.Name != "" {
			fmt.Fprintf(sb, " (%s", r.Name)
			if r.MimeType != "" {
				fmt.Fprintf(sb, ", %s", r.MimeType)
			}
			sb.WriteByte(')')
		} else if r.MimeType != "" {
			fmt.Fprintf(sb, " (%s)", r.MimeType)
		}
		if desc := singleLineMCPDesc(r.Description, 100); desc != "" {
			fmt.Fprintf(sb, " — %s", desc)
		}
		sb.WriteByte('\n')
	}
}

func singleLineMCPDesc(s string, maxBytes int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if maxBytes > 0 && len(line) > maxBytes {
		return validUTF8Prefix(line, maxBytes) + "…"
	}
	return line
}

// extractSchemaSearchTerms collects only parameter property names and property
// descriptions from a JSON Schema so search queries never falsely match JSON
// Schema meta-keywords like "type", "string", "object", "properties", "required".
func extractSchemaSearchTerms(schema json.RawMessage) string {
	if len(bytes.TrimSpace(schema)) == 0 {
		return ""
	}
	var doc struct {
		Properties map[string]struct {
			Description string `json:"description"`
			Title       string `json:"title"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &doc) != nil || len(doc.Properties) == 0 {
		return ""
	}
	var parts []string
	for k, prop := range doc.Properties {
		parts = append(parts, k)
		if prop.Title != "" {
			parts = append(parts, prop.Title)
		}
		if prop.Description != "" {
			parts = append(parts, prop.Description)
		}
	}
	return strings.ToLower(strings.Join(parts, " "))
}

// Snapshot returns a sorted copy of every managed MCP server status.
func (m *MCPManager) Snapshot() []MCPServerStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MCPServerStatus, 0, len(m.servers))
	for _, srv := range m.servers {
		st := srv.status
		st.Config = config.CloneMCPServerConfig(st.Config)
		if srv.client != nil {
			if tail := srv.client.RecentStderr(); tail != "" {
				st.StderrTail = tail
			}
		}
		st.Tools = append([]MCPToolDescriptor(nil), st.Tools...)
		st.Resources = append([]MCPResourceDescriptor(nil), st.Resources...)
		st.Prompts = append([]MCPPromptDescriptor(nil), st.Prompts...)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
}

// AllPrompts returns all prompts advertised by currently connected MCP servers.
func (m *MCPManager) AllPrompts() []MCPPromptDescriptor {
	snaps := m.Snapshot()
	var out []MCPPromptDescriptor
	for _, s := range snaps {
		if s.State == MCPStateConnected {
			out = append(out, s.Prompts...)
		}
	}
	return out
}

// ReadResource reads uri from connected serverID.
func (m *MCPManager) ReadResource(ctx context.Context, serverID, uri string) (string, string, error) {
	m.mu.Lock()
	srv := m.servers[serverID]
	var cl *MCPClient
	if srv != nil {
		cl = srv.client
	}
	m.mu.Unlock()
	if cl == nil {
		return "", "", fmt.Errorf("MCP server %q is not connected", serverID)
	}
	return cl.ReadResource(ctx, uri)
}

// GetPrompt fetches prompt name from connected serverID.
func (m *MCPManager) GetPrompt(ctx context.Context, serverID, name string, args map[string]string) (string, error) {
	m.mu.Lock()
	srv := m.servers[serverID]
	var cl *MCPClient
	if srv != nil {
		cl = srv.client
	}
	m.mu.Unlock()
	if cl == nil {
		return "", fmt.Errorf("MCP server %q is not connected", serverID)
	}
	return cl.GetPrompt(ctx, name, args)
}

// CloseAll permanently closes the manager, closes all managed MCP clients,
// cancels in-flight handshakes, and unregisters their tools so subsequent stale
// reconciles can never repopulate state after shutdown.
func (m *MCPManager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	var (
		toClose  []*MCPClient
		toCancel []context.CancelFunc
	)
	for id, srv := range m.servers {
		if srv.cancel != nil {
			toCancel = append(toCancel, srv.cancel)
			srv.cancel = nil
		}
		srv.attemptGen = m.nextGenLocked()
		if srv.client != nil {
			toClose = append(toClose, srv.client)
			srv.client = nil
		}
		m.unregisterServerToolsLocked(id)
	}
	clear(m.servers)
	m.syncResourceToolLocked()
	m.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
	for _, cl := range toClose {
		_ = cl.Close()
	}
}

func (m *MCPManager) notifyChanged() {
	if m == nil || m.onChange == nil {
		return
	}
	m.notifyMu.Lock()
	defer m.notifyMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	m.onChange(m.Snapshot())
}

// TestMCPServerWithOptions performs a standalone connect + discovery check with explicit ConnectMCPOptions.
func TestMCPServerWithOptions(ctx context.Context, id string, cfg config.MCPServerConfig, opts ConnectMCPOptions) MCPTestResult {
	start := time.Now()
	res := MCPTestResult{ServerID: id}
	if err := config.ValidateMCPServerConfig(id, cfg); err != nil {
		res.Err = err
		res.Elapsed = time.Since(start)
		return res
	}
	cfg.Disabled = false
	cl, err := ConnectMCPWithOptions(ctx, id, cfg, opts)
	if err != nil {
		res.Err = err
		res.Elapsed = time.Since(start)
		return res
	}
	defer cl.Close()
	res.ServerInfo = cl.ServerInfo()
	res.Capabilities = cl.Capabilities()
	if list, lerr := cl.ListTools(ctx); lerr == nil {
		res.Tools = list
	} else if res.Capabilities.Tools || (!res.Capabilities.Resources && !res.Capabilities.Prompts) {
		res.Err = fmt.Errorf("tools/list failed: %w", lerr)
	}
	if res.Capabilities.Resources {
		if list, rerr := cl.ListResources(ctx); rerr == nil {
			res.Resources = list
		}
	}
	if res.Capabilities.Prompts {
		if list, perr := cl.ListPrompts(ctx); perr == nil {
			res.Prompts = list
		}
	}
	res.StderrTail = cl.RecentStderr()
	res.Elapsed = time.Since(start)
	return res
}

// MCPReadResourceTool lets the agent read a resource exposed by a connected MCP server.
type MCPReadResourceTool struct{}

func (MCPReadResourceTool) Name() string { return "mcp_read_resource" }

func (MCPReadResourceTool) Kind() string { return "read" }

func (MCPReadResourceTool) ReadOnly() bool { return true }

func (MCPReadResourceTool) Description() string {
	return "Read a resource URI exposed by a connected MCP server."
}

func (MCPReadResourceTool) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "server": {"type": "string", "description": "Connected MCP server ID"},
    "uri": {"type": "string", "description": "Resource URI advertised by the MCP server"}
  },
  "required": ["server", "uri"],
  "additionalProperties": false
}`)
}

func (MCPReadResourceTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var args struct {
		Server string `json:"server"`
		URI    string `json:"uri"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: fmt.Sprintf("invalid arguments: %v", err)}
	}
	args.Server = strings.TrimSpace(args.Server)
	args.URI = strings.TrimSpace(args.URI)
	if args.Server == "" || args.URI == "" {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: "both server and uri are required"}
	}
	if ec == nil || ec.ReadMCPResource == nil {
		return ToolOutput{IsError: true, Title: "mcp_read_resource", Text: "MCP resource reader is unavailable"}
	}
	content, mime, err := ec.ReadMCPResource(ctx, args.Server, args.URI)
	if err != nil {
		return ToolOutput{IsError: true, Title: fmt.Sprintf("MCP %s read %s", args.Server, args.URI), Text: err.Error()}
	}
	shaped, spill := ShapeOutput(content, ec.ScratchDir, "mcp-res-"+args.Server, 16*1024)
	header := ""
	if mime != "" {
		header = fmt.Sprintf("[MIME: %s]\n", mime)
	}
	return ToolOutput{
		Title:     fmt.Sprintf("MCP %s: %s", args.Server, args.URI),
		Text:      header + shaped,
		SpillPath: spill,
		Metadata:  map[string]any{"mcpServer": args.Server, "uri": args.URI},
	}
}

func mcpEntryFingerprint(entry config.DiscoveredMCPServer, secrets map[string]string) string {
	b, _ := json.Marshal(entry.Config)
	h := sha256.New()
	_, _ = h.Write([]byte(entry.ID + "\x00" + entry.EffectiveSource() + "\x00" + entry.EffectiveBindingScope() + "\x00" + entry.Error + "\x00"))
	_, _ = h.Write(b)
	if len(secrets) > 0 {
		keys := sortedKeys(secrets)
		for _, k := range keys {
			_, _ = h.Write([]byte("\x00" + k + "=" + secrets[k]))
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ErrMCPNotConnected indicates an operation targeted an unconnected MCP server.
var ErrMCPNotConnected = errors.New("mcp server not connected")
