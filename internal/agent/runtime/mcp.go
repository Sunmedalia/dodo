package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// SlashCommandInfo describes one discoverable slash command, skill, or MCP prompt.
type SlashCommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SetMCPHTTPTransport overrides the HTTP transport for managed HTTP MCP servers.
func (s *Session) SetMCPHTTPTransport(rt http.RoundTripper) {
	if s != nil && s.sess != nil {
		s.sess.SetMCPHTTPTransport(rt)
	}
}

// ConnectMCPServers connects all configured MCP servers synchronously using a
// monotonic revision and returns diagnostic notes.
func (s *Session) ConnectMCPServers(ctx context.Context) ([]string, error) {
	if s == nil || s.sess == nil {
		return nil, errors.New("session is closed")
	}
	rev := s.sess.AllocateMCPRevision()
	notes, _ := s.sess.ConnectMCPServersWithRevision(ctx, rev)
	return notes, nil
}

// ConnectMCPServersAsync starts connecting configured MCP servers in the background.
func (s *Session) ConnectMCPServersAsync() {
	if s == nil || s.sess == nil {
		return
	}
	rev := s.sess.AllocateMCPRevision()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_, _ = s.sess.ConnectMCPServersWithRevision(ctx, rev)
	}()
}

// AllocateMCPRevision synchronously reserves a monotonic MCP reconciliation
// revision before launching asynchronous reconciliation so older goroutines
// cannot overwrite newer trust or config changes.
func (s *Session) AllocateMCPRevision() uint64 {
	if s == nil || s.sess == nil {
		return 0
	}
	return s.sess.AllocateMCPRevision()
}

// ReconcileMCPServersWithRevision reconciles MCP server connections using a
// pre-allocated revision and reports whether the revision was still current.
func (s *Session) ReconcileMCPServersWithRevision(ctx context.Context, rev uint64, na config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, trusted bool) ([]string, bool, error) {
	if s == nil || s.sess == nil {
		return nil, false, errors.New("session is closed")
	}
	if rev == 0 {
		rev = s.sess.AllocateMCPRevision()
	}
	notes, applied := s.sess.ReconcileMCPServersWithTrustRevision(ctx, rev, na, mcpSecrets, trusted)
	return notes, applied, nil
}

// ReconcileMCPServers reconciles MCP server connections after config or trust changes.
func (s *Session) ReconcileMCPServers(ctx context.Context, na config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, trusted bool) ([]string, error) {
	notes, _, err := s.ReconcileMCPServersWithRevision(ctx, 0, na, mcpSecrets, trusted)
	return notes, err
}

// ReconnectMCPServer reconnects one managed MCP server by ID.
func (s *Session) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	if s == nil || s.sess == nil {
		return "", errors.New("session is closed")
	}
	return s.sess.ReconnectMCPServer(ctx, serverID)
}

// MCPStatus returns current connection statuses for all configured MCP servers.
func (s *Session) MCPStatus() []tools.MCPServerStatus {
	if s == nil || s.sess == nil {
		return nil
	}
	return s.sess.MCPStatus()
}

// MCPPrompts returns prompt templates exposed by connected MCP servers.
func (s *Session) MCPPrompts() []tools.MCPPromptDescriptor {
	if s == nil || s.sess == nil {
		return nil
	}
	return s.sess.MCPPrompts()
}

// Skills returns discovered skills for this session.
func (s *Session) Skills(ctx context.Context) []skills.Skill {
	if s == nil || s.sess == nil {
		return nil
	}
	return s.sess.Skills(ctx)
}

// AvailableSlashCommands returns built-in harness commands, skills, and MCP prompts.
func (s *Session) AvailableSlashCommands(ctx context.Context) []SlashCommandInfo {
	var out []SlashCommandInfo
	for _, c := range harness.AvailableCommands() {
		out = append(out, SlashCommandInfo{Name: "/" + c.Name, Description: c.Description})
	}
	if s == nil || s.sess == nil {
		return out
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
	}
	for _, sk := range s.sess.Skills(ctx) {
		if sk.Disabled {
			continue
		}
		desc := sk.Description
		if desc == "" {
			desc = "Invoke skill " + sk.ID
		}
		out = append(out, SlashCommandInfo{Name: "/" + sk.ID, Description: "[skill] " + desc})
	}
	for _, pr := range s.sess.MCPPrompts() {
		desc := pr.Description
		if desc == "" {
			desc = "MCP prompt from " + pr.ServerID
		}
		out = append(out, SlashCommandInfo{Name: fmt.Sprintf("/mcp:%s:%s", pr.ServerID, pr.Name), Description: "[mcp] " + desc})
	}
	return out
}

// WarmupAsync preloads project memory, skills catalog, and repo map in the background.
func (s *Session) WarmupAsync() {
	if s == nil || s.sess == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.sess.Warmup(ctx)
	}()
}
