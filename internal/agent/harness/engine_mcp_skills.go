package harness

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// AllocateMCPRevision allocates the next monotonic MCP config revision for this session.
// Callers submitting async MCP startup or reconcile tasks should allocate a revision on
// the submitting thread before spawning a goroutine so slower workspace discovery can
// never overwrite a newer configuration snapshot.
func (s *Session) AllocateMCPRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcpAllocRev++
	return s.mcpAllocRev
}

type combinedSessionContext struct {
	context.Context
	caller context.Context
}

func (c combinedSessionContext) Err() error {
	if c.caller != nil {
		if err := c.caller.Err(); err != nil {
			return err
		}
	}
	return c.Context.Err()
}

func (s *Session) deriveSessionContext(ctx context.Context) (context.Context, func()) {
	s.mu.Lock()
	base := s.sessionCtx
	s.mu.Unlock()
	if base == nil {
		if ctx == nil {
			return context.Background(), func() {}
		}
		return ctx, func() {}
	}
	runCtx, cancel := context.WithCancel(base)
	if ctx == nil {
		return runCtx, cancel
	}
	stopAfter := context.AfterFunc(ctx, cancel)
	if ctx.Err() != nil {
		cancel()
	}
	return combinedSessionContext{Context: runCtx, caller: ctx}, func() {
		stopAfter()
		cancel()
	}
}

// ConnectMCPServers attaches configured global MCP servers and, only when the
// workspace is explicitly trusted for project MCP execution, workspace-declared
// .dodo/mcp.json / .mcp.json servers.
func (s *Session) ConnectMCPServers(ctx context.Context) []string {
	rev := s.AllocateMCPRevision()
	notes, _ := s.ConnectMCPServersWithRevision(ctx, rev)
	return notes
}

// ConnectMCPServersWithRevision connects MCP servers using a caller-allocated monotonic
// revision. Stale revisions and closed/cancelled sessions are rejected before updating
// MCPManager state.
func (s *Session) ConnectMCPServersWithRevision(ctx context.Context, rev uint64) ([]string, bool) {
	if s.host.ReadOnly() {
		return nil, false
	}
	s.mu.Lock()
	if s.closed || (rev > 0 && rev < s.mcpAllocRev) {
		s.mu.Unlock()
		return nil, false
	}
	if rev == 0 {
		s.mcpAllocRev++
		rev = s.mcpAllocRev
	}
	globalMCP := config.CloneMCPServersMap(s.cfg.MCPServers)
	secrets := config.CloneAgentMCPSecrets(s.mcpSecrets)
	trustWS := s.workspaceMCPTrusted
	s.mu.Unlock()

	runCtx, stop := s.deriveSessionContext(ctx)
	defer stop()
	if runCtx.Err() != nil {
		return nil, false
	}
	var wsMCP []config.DiscoveredMCPServer
	if trustWS {
		wsMCP = tools.DiscoverWorkspaceMCP(runCtx, s.host.Backend(), s.host.WorkspaceRoot(), s.host.IsRemote())
	}
	s.mu.Lock()
	stale := s.closed || runCtx.Err() != nil || (rev > 0 && rev < s.mcpAllocRev)
	s.mu.Unlock()
	if stale || s.host.ReadOnly() {
		return nil, false
	}
	merged := config.MergeMCPServers(globalMCP, wsMCP)
	if len(merged) > 0 && s.registry != nil {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	return s.mcpMgr.ReconcileWithRevision(runCtx, rev, merged, secrets)
}

// ReconcileMCPServersWithRevision hot-reloads MCP server connections using a monotonic
// revision so out-of-order background reloads or post-Close discoveries are discarded.
func (s *Session) ReconcileMCPServersWithRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret) ([]string, bool) {
	return s.reconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets, false, false)
}

// ReconcileMCPServersWithTrustRevision hot-reloads MCP server connections and updates
// workspace MCP trust atomically under the same monotonic revision gate so out-of-order
// reloads can never resurrect a revoked workspace trust decision.
func (s *Session) ReconcileMCPServersWithTrustRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, workspaceTrusted bool) ([]string, bool) {
	return s.reconcileMCPServersWithRevision(ctx, rev, cfg, mcpSecrets, true, workspaceTrusted)
}

func (s *Session) reconcileMCPServersWithRevision(ctx context.Context, rev uint64, cfg config.NativeAgentConfig, mcpSecrets map[string]config.BoundMCPSecret, setTrust bool, workspaceTrusted bool) ([]string, bool) {
	clonedMCP := config.CloneMCPServersMap(cfg.MCPServers)
	clonedSecrets := config.CloneAgentMCPSecrets(mcpSecrets)
	s.mu.Lock()
	if s.closed || (rev > 0 && rev < s.mcpAllocRev) {
		s.mu.Unlock()
		return nil, false
	}
	if rev == 0 {
		s.mcpAllocRev++
		rev = s.mcpAllocRev
	}
	if rev >= s.mcpAppliedConfigRev {
		s.mcpAppliedConfigRev = rev
		s.cfg.MCPServers = clonedMCP
		s.publishConfigLocked()
		s.mcpSecrets = clonedSecrets
		if setTrust {
			s.workspaceMCPTrusted = workspaceTrusted
		}
	}
	trustWS := s.workspaceMCPTrusted
	s.mu.Unlock()

	if s.mcpMgr != nil {
		s.mcpMgr.SetSecretEnvNames(agent.ProviderSecretEnvNames(cfg))
	}

	runCtx, stop := s.deriveSessionContext(ctx)
	defer stop()
	if runCtx.Err() != nil {
		return nil, false
	}
	if s.host.ReadOnly() {
		return s.mcpMgr.ReconcileWithRevision(runCtx, rev, nil, nil)
	}
	var wsMCP []config.DiscoveredMCPServer
	if trustWS {
		wsMCP = tools.DiscoverWorkspaceMCP(runCtx, s.host.Backend(), s.host.WorkspaceRoot(), s.host.IsRemote())
	}
	s.mu.Lock()
	stale := s.closed || runCtx.Err() != nil || (rev > 0 && rev < s.mcpAllocRev)
	s.mu.Unlock()
	if stale {
		return nil, false
	}
	if s.host.ReadOnly() {
		return s.mcpMgr.ReconcileWithRevision(runCtx, rev, nil, nil)
	}
	merged := config.MergeMCPServers(clonedMCP, wsMCP)
	if len(merged) > 0 && s.registry != nil {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	return s.mcpMgr.ReconcileWithRevision(runCtx, rev, merged, clonedSecrets)
}

// SetMCPHTTPTransport overrides the HTTP transport used by managed HTTP MCP servers (primarily for tests).
func (s *Session) SetMCPHTTPTransport(rt http.RoundTripper) {
	if s.mcpMgr != nil {
		s.mcpMgr.SetHTTPTransport(rt)
	}
}

// ReconnectMCPServer reconnects one managed MCP server by ID.
func (s *Session) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	if s.host.ReadOnly() {
		return "", errors.New("workspace is read-only")
	}
	return s.mcpMgr.ReconnectOne(ctx, serverID)
}

// MCPStatus returns live status snapshots for all configured MCP servers.
func (s *Session) MCPStatus() []tools.MCPServerStatus {
	if s.mcpMgr == nil {
		return nil
	}
	return s.mcpMgr.Snapshot()
}

// MCPPrompts returns all prompt templates exposed by connected MCP servers.
func (s *Session) MCPPrompts() []tools.MCPPromptDescriptor {
	if s.mcpMgr == nil {
		return nil
	}
	return s.mcpMgr.AllPrompts()
}

// ReadMCPResource reads a resource URI from a connected MCP server.
func (s *Session) ReadMCPResource(ctx context.Context, serverID, uri string) (string, string, error) {
	if s.mcpMgr == nil {
		return "", "", tools.ErrMCPNotConnected
	}
	return s.mcpMgr.ReadResource(ctx, serverID, uri)
}

// GetMCPPrompt retrieves an expanded prompt from a connected MCP server.
func (s *Session) GetMCPPrompt(ctx context.Context, serverID, name string, args map[string]string) (string, error) {
	if s.mcpMgr == nil {
		return "", tools.ErrMCPNotConnected
	}
	return s.mcpMgr.GetPrompt(ctx, serverID, name, args)
}

// Skills returns discovered skills for this session, lazily scanning on first access.
func (s *Session) Skills(ctx context.Context) []skills.Skill {
	return s.ensureSkillsCatalog(ctx).All()
}

// ReloadSkills rescans all skill directories and refreshes cached project memory.
func (s *Session) ReloadSkills(ctx context.Context, skillsCfg config.NativeSkillsConfig) []skills.Skill {
	s.mu.Lock()
	s.cfg.Skills = skillsCfg
	s.publishConfigLocked()
	s.skillsCatalog = nil
	s.projectMemLoaded = false
	s.loadedSkills = nil
	if s.store != nil {
		msgs, _, _ := s.store.ActiveMessagesView()
		s.skillsReloadedAt = len(msgs)
	} else {
		s.skillsReloadedAt = 0
	}
	s.mu.Unlock()
	return s.ensureSkillsCatalog(ctx).All()
}

func hasActiveSkillInMessages(msgs []llm.Message, startIdx int, skillID string) bool {
	if skillID == "" || len(msgs) == 0 {
		return false
	}
	if startIdx < 0 {
		startIdx = 0
	}
	marker := `<active_skill name="` + skillID + `" scope=`
	for i := len(msgs) - 1; i >= startIdx; i-- {
		for _, p := range msgs[i].Parts {
			if (p.Type == "tool_result" || p.Type == "text") && strings.Contains(p.Text, marker) && !strings.Contains(p.Text, "[pruned load_skill output:") {
				return true
			}
		}
	}
	return false
}

func (s *Session) isSkillActiveInContext(skillID string) bool {
	if skillID == "" {
		return false
	}
	s.mu.Lock()
	inMem := s.loadedSkills[skillID]
	reloadedAt := s.skillsReloadedAt
	cutoff := s.microCompactCutoff
	store := s.store
	s.mu.Unlock()

	if store != nil {
		msgs, _, _ := store.ActiveMessagesView()
		if cutoff > 0 {
			msgs, _ = MicroCompactUpTo(msgs, cutoff)
		}
		return hasActiveSkillInMessages(msgs, reloadedAt, skillID)
	}
	return inMem
}

func (s *Session) markSkillLoaded(skillID string) {
	if skillID == "" {
		return
	}
	s.mu.Lock()
	if s.loadedSkills == nil {
		s.loadedSkills = make(map[string]bool)
	}
	s.loadedSkills[skillID] = true
	s.mu.Unlock()
}

func (s *Session) resetLoadedSkillsLocked() {
	s.loadedSkills = nil
	s.skillsReloadedAt = 0
}

func (s *Session) resolveSkillForModel(ctx context.Context, name string) (skills.Skill, error) {
	cat := s.ensureSkillsCatalog(ctx)
	sk, ok := cat.Find(name)
	if !ok {
		if dis, exists := cat.FindAny(name); exists && dis.Disabled {
			return skills.Skill{}, fmt.Errorf("skill %q is disabled in configuration", dis.ID)
		}
		return skills.Skill{}, fmt.Errorf("unknown skill %q", name)
	}
	if sk.DisableModelInvocation {
		return skills.Skill{}, fmt.Errorf("skill %q disables model invocation and must be invoked explicitly by the user (/skill %s)", sk.ID, sk.ID)
	}
	return sk, nil
}

// LoadSkillBody loads the full body of an enabled skill by ID or name for explicit
// user invocations (/skill, /<skill-name>, @skill:).
func (s *Session) LoadSkillBody(ctx context.Context, name string) (skills.LoadedSkill, error) {
	return s.loadSkillBody(ctx, name, false)
}

func (s *Session) loadSkillBody(ctx context.Context, name string, forModel bool) (skills.LoadedSkill, error) {
	cat := s.ensureSkillsCatalog(ctx)
	sk, ok := cat.Find(name)
	if !ok {
		if dis, exists := cat.FindAny(name); exists && dis.Disabled {
			return skills.LoadedSkill{}, fmt.Errorf("skill %q is disabled in configuration", dis.ID)
		}
		return skills.LoadedSkill{}, fmt.Errorf("unknown skill %q", name)
	}
	if forModel && sk.DisableModelInvocation {
		return skills.LoadedSkill{}, fmt.Errorf("skill %q disables model invocation and must be invoked explicitly by the user (/skill %s)", sk.ID, sk.ID)
	}
	return skills.LoadBody(ctx, s.host.Backend(), sk)
}

func (s *Session) skillAllowedReadRoots(ctx context.Context) []string {
	if s.host == nil || s.host.IsRemote() {
		return nil
	}
	cat := s.ensureSkillsCatalog(ctx)
	if cat == nil {
		return nil
	}
	seen := map[string]struct{}{}
	var roots []string
	for _, sk := range cat.All() {
		if sk.Disabled || strings.TrimSpace(sk.DirPath) == "" {
			continue
		}
		// Only user- and admin-configured external skill scopes may be read
		// outside WorkspaceRoot. Workspace-scoped skills remain strictly bounded
		// by PathGuard so an untrusted repo cannot escape via .dodo/skills symlinks.
		switch sk.Scope {
		case skills.ScopeUser, skills.ScopeCompatUser, skills.ScopeExtra:
		default:
			continue
		}
		dir := filepath.Clean(sk.DirPath)
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		roots = append(roots, dir)
	}
	return roots
}

func (s *Session) ensureSkillsCatalog(ctx context.Context) *skills.Catalog {
	s.mu.Lock()
	if s.skillsCatalog != nil {
		cat := s.skillsCatalog
		s.mu.Unlock()
		return cat
	}
	cfg := config.CloneNativeAgentConfig(s.cfg).Skills
	cfgDir := s.configDir
	homeDir := s.homeDir
	s.mu.Unlock()

	cat := skills.Discover(ctx, skills.DiscoverOptions{
		WorkspaceRoot: s.host.WorkspaceRoot(),
		IsRemote:      s.host.IsRemote(),
		Backend:       s.host.Backend(),
		ConfigDir:     cfgDir,
		HomeDir:       homeDir,
		Config:        cfg,
	})
	if ctx.Err() != nil {
		return cat
	}
	s.mu.Lock()
	s.skillsCatalog = cat
	s.mu.Unlock()
	if s.registry != nil && cat != nil && len(cat.ModelVisible()) > 0 {
		s.registry.ActivateDeferred("load_skill")
	}
	return cat
}
