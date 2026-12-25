package core

import (
	"context"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/skills"
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// CatalogService encapsulates workspace MCP discovery, skill discovery, remote
// model catalog fetching, and toolchain resolution behind an injectable service.
type CatalogService struct {
	backend          workspace.Backend
	catalog          agentport.CatalogBackend
	discoverMCP      func(ctx context.Context, backend workspace.Backend, wsRoot string, isRemote bool) []config.DiscoveredMCPServer
	discoverSkills   func(ctx context.Context, opts skills.DiscoverOptions) *skills.Catalog
	fetchModels      func(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]agentport.RemoteModel, error)
	resolveModelInfo func(modelID string, providerCfg config.LLMProviderConfig) agentport.ModelInfo
}

// Catalog returns the CatalogService bound to this WorkspaceManager.
func (m *WorkspaceManager) Catalog() *CatalogService {
	var b workspace.Backend
	var cb agentport.CatalogBackend
	if m != nil {
		b = m.backend
		if ab := m.AgentBackendFor(config.NativeAgentID); ab != nil {
			cb, _ = ab.(agentport.CatalogBackend)
		}
	}
	svc := &CatalogService{
		backend:        b,
		catalog:        cb,
		discoverSkills: skills.Discover,
	}
	if cb != nil {
		svc.discoverMCP = cb.DiscoverWorkspaceMCP
		svc.fetchModels = cb.FetchModels
		svc.resolveModelInfo = cb.ResolveModelInfo
	} else {
		svc.resolveModelInfo = contract.ResolveModelInfo
	}
	return svc
}

func (s *CatalogService) DiscoverWorkspaceMCP(ctx context.Context, wsRoot string, trusted bool) []config.DiscoveredMCPServer {
	if s == nil {
		return nil
	}
	if s.discoverMCP != nil {
		return s.discoverMCP(ctx, s.backend, wsRoot, trusted)
	}
	if s.catalog != nil {
		return s.catalog.DiscoverWorkspaceMCP(ctx, s.backend, wsRoot, trusted)
	}
	return nil
}

func (s *CatalogService) DiscoverSkills(ctx context.Context, opts skills.DiscoverOptions) *skills.Catalog {
	if s == nil || s.discoverSkills == nil {
		return nil
	}
	if opts.Backend == nil {
		opts.Backend = s.backend
	}
	return s.discoverSkills(ctx, opts)
}

func (s *CatalogService) FetchModels(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]agentport.RemoteModel, error) {
	if s == nil {
		return nil, nil
	}
	if s.fetchModels != nil {
		return s.fetchModels(ctx, providerID, cfg, apiKey, proxyURL)
	}
	if s.catalog != nil {
		return s.catalog.FetchModels(ctx, providerID, cfg, apiKey, proxyURL)
	}
	return nil, nil
}

func (s *CatalogService) ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) agentport.ModelInfo {
	if s == nil {
		return agentport.ModelInfo{}
	}
	if s.resolveModelInfo != nil {
		return s.resolveModelInfo(modelID, providerCfg)
	}
	if s.catalog != nil {
		return s.catalog.ResolveModelInfo(modelID, providerCfg)
	}
	return contract.ResolveModelInfo(modelID, providerCfg)
}

func (s *CatalogService) ToolResolver() *toolpath.Resolver {
	if s == nil || s.backend == nil {
		return nil
	}
	return s.backend.ToolResolver()
}
