package server

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
)

func (s *WorkbenchDomainService) mutateMCP(ctx context.Context, op string, req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) error {
	root := s.k.Root()
	switch op {
	case "upsert_mcp":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		transport := strings.ToLower(strings.TrimSpace(req.Secondary))
		if transport != "http" {
			transport = "stdio"
		}
		srv := next.NativeAgent.MCPServers[id]
		srv.Transport = transport
		if transport == "http" {
			srv.URL = strings.TrimSpace(req.Value)
			srv.Command = ""
			srv.Args = nil
		} else {
			srv.Command = strings.TrimSpace(req.Value)
			srv.Args = append([]string(nil), req.Args...)
			srv.URL = ""
		}
		if strings.TrimSpace(req.Value) == "" {
			return appport.NewError(appport.CodeInvalidArgument, "command or URL is required")
		}
		if req.EnvSet {
			srv.Env = mergeRedactedMapUpdate(srv.Env, req.Env)
		}
		if req.HeadersSet {
			srv.Headers = mergeRedactedMapUpdate(srv.Headers, req.Headers)
		}
		if req.IntVal >= 0 && req.IntVal <= 300 && (req.IntVal > 0 || req.EnvSet || req.HeadersSet) {
			srv.TimeoutSec = req.IntVal
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				cp := make(map[string]config.MCPServerConfig, len(na.MCPServers)+1)
				maps.Copy(cp, na.MCPServers)
				cp[id] = srv
				na.MCPServers = cp
				return nil
			}); err != nil {
				return err
			}
		}
		cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers)+1)
		maps.Copy(cp, next.NativeAgent.MCPServers)
		cp[id] = srv
		next.NativeAgent.MCPServers = cp
		return nil

	case "delete_mcp":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		prevSrv := next.NativeAgent.MCPServers[id]
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				if _, ok := na.MCPServers[id]; !ok {
					return appport.NewError(appport.CodeNotFound, "global MCP server not found: "+id)
				}
				cp := make(map[string]config.MCPServerConfig, len(na.MCPServers))
				maps.Copy(cp, na.MCPServers)
				delete(cp, id)
				na.MCPServers = cp
				return nil
			}); err != nil {
				return err
			}
		}
		cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers))
		maps.Copy(cp, next.NativeAgent.MCPServers)
		delete(cp, id)
		next.NativeAgent.MCPServers = cp
		globalEntry := config.DiscoveredMCPServer{ID: id, Source: "global", Config: prevSrv}
		_ = persistAgentMCPSecrets(cfg, next, func(store map[string]config.BoundMCPSecret) error {
			for bk, rec := range store {
				if config.BoundMCPSecretMatchesEntryIdentity(rec, globalEntry) {
					delete(store, bk)
				}
			}
			return nil
		})
		return nil

	case "set_mcp_secret":
		id := strings.TrimSpace(req.Key)
		secKey := strings.TrimSpace(req.Secondary)
		secVal := strings.TrimSpace(req.Value)
		if id == "" || secKey == "" || secVal == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id, secret key, and secret value are required")
		}
		entry, ok := s.resolveMCPEntryForSecrets(ctx, cfg, root, id, req.Tertiary)
		if !ok {
			return appport.NewError(appport.CodeNotFound, "MCP server not found: "+id)
		}
		err := persistAgentMCPSecrets(cfg, next, func(store map[string]config.BoundMCPSecret) error {
			config.SetBoundMCPSecret(store, entry, secKey, secVal)
			return nil
		})
		return err

	case "delete_mcp_secret":
		id := strings.TrimSpace(req.Key)
		secKey := strings.TrimSpace(req.Secondary)
		if id == "" || secKey == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id and secret key are required")
		}
		entry, ok := s.resolveMCPEntryForSecrets(ctx, cfg, root, id, req.Tertiary)
		if !ok {
			return appport.NewError(appport.CodeNotFound, "MCP server not found: "+id)
		}
		err := persistAgentMCPSecrets(cfg, next, func(store map[string]config.BoundMCPSecret) error {
			bk := config.MCPSecretBindingKey(entry)
			if rec, exists := store[bk]; exists {
				cpSec := make(map[string]string, len(rec.Secrets))
				maps.Copy(cpSec, rec.Secrets)
				delete(cpSec, secKey)
				if len(cpSec) == 0 {
					delete(store, bk)
				} else {
					rec.Secrets = cpSec
					store[bk] = rec
				}
			}
			return nil
		})
		return err

	case "rebind_mcp_secrets":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		entry, ok := s.resolveMCPEntryForSecrets(ctx, cfg, root, id, req.Tertiary)
		if !ok {
			return appport.NewError(appport.CodeNotFound, "MCP server not found: "+id)
		}
		err := persistAgentMCPSecrets(cfg, next, func(store map[string]config.BoundMCPSecret) error {
			// Never combine credentials from different historical targets.
			current := config.MCPSecretBindingKey(entry)
			var previous string
			for key, rec := range store {
				if !config.BoundMCPSecretMatchesEntryIdentity(rec, entry) || len(rec.Secrets) == 0 {
					continue
				}
				if key == current || previous != "" {
					return appport.NewError(appport.CodeConflict, "ambiguous MCP credentials: add secrets directly to the current target instead")
				}
				previous = key
			}
			if previous == "" {
				return appport.NewError(appport.CodeNotFound, fmt.Sprintf("no prior bound secrets in %s scope (add a new bound secret instead)", entry.EffectiveSource()))
			}
			for key, value := range store[previous].Secrets {
				config.SetBoundMCPSecret(store, entry, key, value)
			}
			delete(store, previous)
			return nil
		})
		return err

	case "clear_mcp_secrets":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		entry, ok := s.resolveMCPEntryForSecrets(ctx, cfg, root, id, req.Tertiary)
		if !ok {
			return appport.NewError(appport.CodeNotFound, "MCP server not found: "+id)
		}
		err := persistAgentMCPSecrets(cfg, next, func(store map[string]config.BoundMCPSecret) error {
			for bk, rec := range store {
				if config.BoundMCPSecretMatchesEntryIdentity(rec, entry) {
					delete(store, bk)
				}
			}
			return nil
		})
		return err

	}
	return appport.NewError(appport.CodeInvalidArgument, "unsupported MCP operation")
}

func (s *WorkbenchDomainService) resolveMCPEntryForSecrets(ctx context.Context, cfg config.Config, root, id, preferredSource string) (config.DiscoveredMCPServer, bool) {
	wantSrc := strings.TrimSpace(preferredSource)
	if srv, ok := cfg.NativeAgent.MCPServers[id]; ok && (wantSrc == "" || wantSrc == "global") {
		return config.DiscoveredMCPServer{ID: id, Source: "global", Config: srv}, true
	}
	if s.m != nil && s.m.Catalog() != nil && root != "" {
		for _, dm := range s.m.Catalog().DiscoverWorkspaceMCP(ctx, root, false) {
			if dm.ID == id && (wantSrc == "" || dm.Source == wantSrc || dm.EffectiveSource() == wantSrc) {
				return dm, true
			}
		}
	}
	return config.DiscoveredMCPServer{}, false
}

func persistAgentMCPSecrets(cfg config.Config, next *config.Config, mutate func(map[string]config.BoundMCPSecret) error) error {
	var cur map[string]config.BoundMCPSecret
	if cfg.FilePath != "" {
		store, _ := config.OpenSecretStore(cfg.FilePath, cfg.SecretBackend)
		bundle, _, err := store.Load()
		if err != nil {
			return appport.NewError(appport.CodeUnavailable, "could not load MCP credentials: "+err.Error())
		}
		cur = config.CloneAgentMCPSecrets(bundle.MCPSecrets)
		if cur == nil {
			cur = map[string]config.BoundMCPSecret{}
		}
		if err := mutate(cur); err != nil {
			return err
		}
		if err := store.SaveMCPSecrets(cur); err != nil {
			return appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		next.AgentMCPSecrets = cur
		return nil
	}
	cur = config.CloneAgentMCPSecrets(next.AgentMCPSecrets)
	if cur == nil {
		cur = map[string]config.BoundMCPSecret{}
	}
	if err := mutate(cur); err != nil {
		return err
	}
	next.AgentMCPSecrets = cur
	return nil
}
