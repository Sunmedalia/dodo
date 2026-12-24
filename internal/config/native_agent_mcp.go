package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ValidateMCPServerConfig checks one MCP server entry for structural and URL safety.
func ValidateMCPServerConfig(id string, m MCPServerConfig) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("nativeAgent.mcpServers: empty server key")
	}
	tr := m.EffectiveTransport()
	if !m.Disabled {
		if tr == "http" {
			if strings.TrimSpace(m.URL) == "" {
				return fmt.Errorf("nativeAgent.mcpServers.%s: url is required for http transport", id)
			}
			if err := validateEndpointURL(m.URL, fmt.Sprintf("nativeAgent.mcpServers.%s.url", id)); err != nil {
				return err
			}
		} else if strings.TrimSpace(m.Command) == "" {
			return fmt.Errorf("nativeAgent.mcpServers.%s: command is required for stdio transport", id)
		}
	}
	if m.TimeoutSec < 0 || m.TimeoutSec > 300 {
		return fmt.Errorf("nativeAgent.mcpServers.%s: timeoutSec must be between 0 and 300", id)
	}
	for k, v := range m.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, 0) {
			return fmt.Errorf("nativeAgent.mcpServers.%s: invalid env key %q", id, k)
		}
	}
	for hk, hv := range m.Headers {
		if strings.TrimSpace(hk) == "" || strings.ContainsAny(hk, "\r\n\x00:") || strings.ContainsAny(hv, "\r\n\x00") {
			return fmt.Errorf("nativeAgent.mcpServers.%s: invalid header %q", id, hk)
		}
	}
	return nil
}

// DiscoveredMCPServer represents an MCP server declaration together with its config source.
type DiscoveredMCPServer struct {
	ID           string
	Source       string // "global" | "workspace:.dodo/mcp.json" | "workspace:.dodo/mcp.json" | "workspace:.mcp.json"
	BindingScope string // canonical workspace identity for non-global entries (empty for global)
	Config       MCPServerConfig
	Error        string
}

// EffectiveSource returns the normalized config source ("global" when empty).
func (d DiscoveredMCPServer) EffectiveSource() string {
	s := strings.TrimSpace(d.Source)
	if s == "" {
		return "global"
	}
	return s
}

// EffectiveBindingScope returns the scope binding key (always empty for global entries).
func (d DiscoveredMCPServer) EffectiveBindingScope() string {
	if d.EffectiveSource() == "global" {
		return ""
	}
	return strings.TrimSpace(d.BindingScope)
}

// MCPTargetIdentity returns a deterministic canonical description of an MCP server's
// connection target: normalized HTTP(S) URL for http transport, or command + args + workDir
// for stdio transport.
func MCPTargetIdentity(cfg MCPServerConfig) string {
	if cfg.EffectiveTransport() == "http" {
		raw := strings.TrimSpace(cfg.URL)
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			scheme := strings.ToLower(u.Scheme)
			host := strings.ToLower(u.Hostname())
			port := u.Port()
			if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
				port = ""
			}
			hostPort := host
			if strings.Contains(host, ":") {
				hostPort = "[" + host + "]"
			}
			if port != "" {
				hostPort += ":" + port
			}
			out := "http:" + scheme + "://" + hostPort + u.EscapedPath()
			if u.RawQuery != "" {
				out += "?" + u.RawQuery
			}
			return out
		}
		return "http:" + raw
	}
	args := cfg.Args
	if args == nil {
		args = []string{}
	}
	b, _ := json.Marshal(struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{
		Command: strings.TrimSpace(cfg.Command),
		Args:    args,
	})
	return "stdio:" + string(b)
}

// MCPSecretBindingKey returns the deterministic binding key tying saved MCP credentials
// to a specific server ID, config source, workspace scope (for non-global entries), and
// connection target (URL or stdio command/args/workDir).
func MCPSecretBindingKey(entry DiscoveredMCPServer) string {
	b, _ := json.Marshal(struct {
		ID     string `json:"id"`
		Source string `json:"source"`
		Scope  string `json:"scope,omitempty"`
		Target string `json:"target"`
	}{
		ID:     strings.TrimSpace(entry.ID),
		Source: entry.EffectiveSource(),
		Scope:  entry.EffectiveBindingScope(),
		Target: MCPTargetIdentity(entry.Config),
	})
	sum := sha256.Sum256(b)
	return "v1:" + hex.EncodeToString(sum[:16])
}

// BoundMCPSecret stores owner-only MCP credentials bound to a specific server ID,
// config source, workspace scope, and connection target. If the server is overridden
// by another config source or its connection target changes, the binding no longer
// matches and saved credentials are withheld until re-bound.
type BoundMCPSecret struct {
	ServerID string            `json:"serverId"`
	Source   string            `json:"source"`
	Scope    string            `json:"scope,omitempty"`
	Target   string            `json:"target"`
	Secrets  map[string]string `json:"secrets,omitempty"`
}

// BoundMCPSecretMatchesEntryIdentity reports whether rec belongs to the same
// logical MCP server declaration (ServerID, Source, and canonical Scope),
// ignoring Target so Rebind/Clear only affect the intended server and never
// clobber a same-named server in global config or another workspace.
func BoundMCPSecretMatchesEntryIdentity(rec BoundMCPSecret, entry DiscoveredMCPServer) bool {
	return strings.TrimSpace(rec.ServerID) == strings.TrimSpace(entry.ID) &&
		strings.TrimSpace(rec.Source) == entry.EffectiveSource() &&
		strings.TrimSpace(rec.Scope) == entry.EffectiveBindingScope()
}

// ResolveBoundMCPSecrets returns a cloned copy of credentials bound to entry's exact
// (ID, source, workspace scope, connection target). When no exact match exists but
// another bound credential record exists for the same ServerID, rebindRequired is true.
func ResolveBoundMCPSecrets(entry DiscoveredMCPServer, store map[string]BoundMCPSecret) (secrets map[string]string, rebindRequired bool) {
	wantID := strings.TrimSpace(entry.ID)
	if len(store) == 0 || wantID == "" {
		return nil, false
	}
	key := MCPSecretBindingKey(entry)
	wantSource := entry.EffectiveSource()
	wantScope := entry.EffectiveBindingScope()
	wantTarget := MCPTargetIdentity(entry.Config)
	if rec, ok := store[key]; ok {
		if strings.TrimSpace(rec.ServerID) == wantID &&
			rec.Source == wantSource &&
			rec.Scope == wantScope &&
			rec.Target == wantTarget &&
			len(rec.Secrets) > 0 {
			out := make(map[string]string, len(rec.Secrets))
			for k, v := range rec.Secrets {
				out[k] = v
			}
			return out, false
		}
	}
	for _, rec := range store {
		if strings.TrimSpace(rec.ServerID) == wantID && len(rec.Secrets) > 0 {
			return nil, true
		}
	}
	return nil, false
}

// SetBoundMCPSecret stores secretKey=secretVal bound to entry's current source and target.
func SetBoundMCPSecret(store map[string]BoundMCPSecret, entry DiscoveredMCPServer, secretKey, secretVal string) map[string]BoundMCPSecret {
	if store == nil {
		store = make(map[string]BoundMCPSecret)
	}
	key := MCPSecretBindingKey(entry)
	rec := store[key]
	rec.ServerID = strings.TrimSpace(entry.ID)
	rec.Source = entry.EffectiveSource()
	rec.Scope = entry.EffectiveBindingScope()
	rec.Target = MCPTargetIdentity(entry.Config)
	nextSecrets := make(map[string]string, len(rec.Secrets)+1)
	for k, v := range rec.Secrets {
		nextSecrets[k] = v
	}
	nextSecrets[strings.TrimSpace(secretKey)] = strings.TrimSpace(secretVal)
	rec.Secrets = nextSecrets
	store[key] = rec
	return store
}

// CloneMCPServerConfig returns a deep copy of m with independent slices and maps.
func CloneMCPServerConfig(m MCPServerConfig) MCPServerConfig {
	out := m
	if len(m.Args) > 0 {
		out.Args = append([]string(nil), m.Args...)
	} else {
		out.Args = nil
	}
	if len(m.Env) > 0 {
		out.Env = make(map[string]string, len(m.Env))
		for k, v := range m.Env {
			out.Env[k] = v
		}
	} else {
		out.Env = nil
	}
	if len(m.Headers) > 0 {
		out.Headers = make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			out.Headers[k] = v
		}
	} else {
		out.Headers = nil
	}
	return out
}

// CloneMCPServersMap returns a deep copy of an MCP server configuration map.
func CloneMCPServersMap(m map[string]MCPServerConfig) map[string]MCPServerConfig {
	if m == nil {
		return nil
	}
	out := make(map[string]MCPServerConfig, len(m))
	for id, cfg := range m {
		out[id] = CloneMCPServerConfig(cfg)
	}
	return out
}

// CloneNativeAgentConfig returns a deep copy of na safe to pass across goroutines.
func CloneNativeAgentConfig(na NativeAgentConfig) NativeAgentConfig {
	out := na
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	out.Enabled = cloneBool(na.Enabled)
	out.AutoCompact = cloneBool(na.AutoCompact)
	out.EnableRepoMap = cloneBool(na.EnableRepoMap)
	out.Web.Enabled = cloneBool(na.Web.Enabled)
	out.RequireCommandPermission = cloneBool(na.RequireCommandPermission)
	out.UI.ShowToolArgs = cloneBool(na.UI.ShowToolArgs)
	out.UI.ShowTimestamps = cloneBool(na.UI.ShowTimestamps)
	out.UI.ShowTokenSpeed = cloneBool(na.UI.ShowTokenSpeed)
	if len(na.FallbackModels) > 0 {
		out.FallbackModels = append([]FallbackTarget(nil), na.FallbackModels...)
	} else {
		out.FallbackModels = nil
	}
	if na.Providers != nil {
		out.Providers = make(map[string]LLMProviderConfig, len(na.Providers))
		for id, p := range na.Providers {
			out.Providers[id] = CloneLLMProviderConfig(p)
		}
	}
	if len(na.Models) > 0 {
		out.Models = make([]ModelConfig, len(na.Models))
		for i, m := range na.Models {
			out.Models[i] = cloneModelConfig(m)
		}
	} else {
		out.Models = nil
	}
	if len(na.Hooks) > 0 {
		out.Hooks = make([]AgentHookConfig, len(na.Hooks))
		for i, h := range na.Hooks {
			cp := h
			if len(h.Args) > 0 {
				cp.Args = append([]string(nil), h.Args...)
			} else {
				cp.Args = nil
			}
			out.Hooks[i] = cp
		}
	} else {
		out.Hooks = nil
	}
	out.MCPServers = CloneMCPServersMap(na.MCPServers)
	if len(na.Skills.ExtraDirs) > 0 {
		out.Skills.ExtraDirs = append([]string(nil), na.Skills.ExtraDirs...)
	} else {
		out.Skills.ExtraDirs = nil
	}
	if len(na.Skills.Disabled) > 0 {
		out.Skills.Disabled = append([]string(nil), na.Skills.Disabled...)
	} else {
		out.Skills.Disabled = nil
	}
	return out
}

// CloneAgentMCPSecrets returns a deep copy of bound MCP secrets safe to pass across goroutines.
func CloneAgentMCPSecrets(m map[string]BoundMCPSecret) map[string]BoundMCPSecret {
	if m == nil {
		return nil
	}
	out := make(map[string]BoundMCPSecret, len(m))
	for k, rec := range m {
		cp := rec
		if len(rec.Secrets) > 0 {
			cp.Secrets = make(map[string]string, len(rec.Secrets))
			for sk, sv := range rec.Secrets {
				cp.Secrets[sk] = sv
			}
		} else {
			cp.Secrets = nil
		}
		out[k] = cp
	}
	return out
}

// IsLocalFolderTrusted reports whether local directory dir matches or lies inside
// any local folder recorded in trustedFolders (matching TUI workspace trust semantics).
func IsLocalFolderTrusted(trustedFolders []string, dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" || strings.HasPrefix(dir, "ssh://") || len(trustedFolders) == 0 {
		return false
	}
	canon := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = filepath.Clean(real)
		}
		return p
	}
	target := canon(dir)
	for _, tf := range trustedFolders {
		tf = strings.TrimSpace(tf)
		if tf == "" || strings.HasPrefix(tf, "ssh://") {
			continue
		}
		base := canon(tf)
		rel, err := filepath.Rel(base, target)
		if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
			return true
		}
	}
	return false
}

// ParseMCPConfigFile parses a project-level .mcp.json or .dodo/mcp.json file.
// It accepts standard {"mcpServers": {...}} (and falls back to {"servers": {...}}).
func ParseMCPConfigFile(data []byte, source string) ([]DiscoveredMCPServer, error) {
	var raw struct {
		MCPServers map[string]MCPServerConfig `json:"mcpServers"`
		Servers    map[string]MCPServerConfig `json:"servers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	entries := raw.MCPServers
	if len(entries) == 0 && len(raw.Servers) > 0 {
		entries = raw.Servers
	}
	if len(entries) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		cfg := entries[id]
		item := DiscoveredMCPServer{
			ID:     id,
			Source: source,
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			item.Error = err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

// ParseProjectConfigMCPServers extracts workspace-scoped nativeAgent.mcpServers
// declarations from a project .dodo/config.json(c) file without promoting them
// into global scope.
func ParseProjectConfigMCPServers(data []byte, source string) ([]DiscoveredMCPServer, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var root map[string]json.RawMessage
	if err := UnmarshalJSONC(source, data, &root); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	var naRaw json.RawMessage
	naMatches := 0
	for k, v := range root {
		if strings.EqualFold(k, "nativeAgent") {
			naMatches++
			naRaw = v
		}
	}
	if naMatches > 1 {
		return nil, fmt.Errorf("parse %s: duplicate case-colliding nativeAgent key", source)
	}
	if len(naRaw) == 0 {
		return nil, nil
	}
	var naObj map[string]json.RawMessage
	if err := json.Unmarshal(naRaw, &naObj); err != nil {
		return nil, fmt.Errorf("parse %s nativeAgent: %w", source, err)
	}
	var mcpRaw json.RawMessage
	mcpMatches := 0
	for k, v := range naObj {
		if strings.EqualFold(k, "mcpServers") {
			mcpMatches++
			mcpRaw = v
		}
	}
	if mcpMatches > 1 {
		return nil, fmt.Errorf("parse %s: duplicate case-colliding nativeAgent.mcpServers key", source)
	}
	if len(mcpRaw) == 0 {
		return nil, nil
	}
	var entries map[string]MCPServerConfig
	if err := json.Unmarshal(mcpRaw, &entries); err != nil {
		return nil, fmt.Errorf("parse %s nativeAgent.mcpServers: %w", source, err)
	}
	if len(entries) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		cfg := entries[id]
		item := DiscoveredMCPServer{
			ID:     id,
			Source: source,
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			item.Error = err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

// MergeMCPServers merges global config.json MCP servers with workspace-discovered
// entries in deterministic order. Later entries override earlier ones by server ID.
func MergeMCPServers(global map[string]MCPServerConfig, workspace ...[]DiscoveredMCPServer) []DiscoveredMCPServer {
	byID := make(map[string]DiscoveredMCPServer, len(global))
	for id, cfg := range global {
		entry := DiscoveredMCPServer{
			ID:     id,
			Source: "global",
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			entry.Error = err.Error()
		}
		byID[id] = entry
	}
	for _, list := range workspace {
		for _, item := range list {
			if strings.TrimSpace(item.ID) == "" {
				continue
			}
			byID[item.ID] = item
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

// DiscoverLocalWorkspaceMCP scans local workspace MCP config files
// (.dodo/config.jsonc, .dodo/config.json, .mcp.json, .dodo/mcp.json) without
// requiring internal/workspace or internal/agent/tools.
func DiscoverLocalWorkspaceMCP(root string) []DiscoveredMCPServer {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	scope := filepath.Clean(root)
	if abs, err := filepath.Abs(scope); err == nil {
		scope = filepath.Clean(abs)
	}
	if real, err := filepath.EvalSymlinks(scope); err == nil && real != "" {
		scope = filepath.Clean(real)
	}
	readRel := func(rel string) ([]byte, bool) {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		f, err := os.Open(abs)
		if err != nil {
			return nil, false
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 128*1024))
		if err != nil || len(data) == 0 {
			return nil, false
		}
		return data, true
	}
	var batches [][]DiscoveredMCPServer
	for _, rel := range []string{".dodo/config.jsonc", ".dodo/config.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := ParseProjectConfigMCPServers(data, source)
		if err != nil {
			batches = append(batches, []DiscoveredMCPServer{{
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
	for _, rel := range []string{".mcp.json", ".dodo/mcp.json"} {
		data, ok := readRel(rel)
		if !ok {
			continue
		}
		source := "workspace:" + rel
		parsed, err := ParseMCPConfigFile(data, source)
		if err != nil {
			batches = append(batches, []DiscoveredMCPServer{{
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
	return MergeMCPServers(nil, batches...)
}
