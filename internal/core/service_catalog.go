package core

import (
	"context"

	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// CatalogService encapsulates workspace MCP discovery, skill discovery, remote
// model catalog fetching, and toolchain resolution behind an injectable service.
type CatalogService struct {
	backend          workspace.Backend
	discoverMCP      func(ctx context.Context, backend workspace.Backend, wsRoot string, trusted bool) []config.DiscoveredMCPServer
	discoverSkills   func(ctx context.Context, opts skills.DiscoverOptions) *skills.Catalog
	fetchModels      func(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]llm.RemoteModel, error)
	resolveModelInfo func(modelID string, providerCfg config.LLMProviderConfig) llm.ModelInfo
}

// Catalog returns the CatalogService bound to this WorkspaceManager.
func (m *WorkspaceManager) Catalog() *CatalogService {
	var b workspace.Backend
	if m != nil {
		b = m.backend
	}
	return &CatalogService{
		backend:          b,
		discoverMCP:      tools.DiscoverWorkspaceMCP,
		discoverSkills:   skills.Discover,
		fetchModels:      llm.FetchModels,
		resolveModelInfo: llm.ResolveModelInfo,
	}
}

func (s *CatalogService) DiscoverWorkspaceMCP(ctx context.Context, wsRoot string, trusted bool) []config.DiscoveredMCPServer {
	if s == nil || s.discoverMCP == nil {
		return nil
	}
	return s.discoverMCP(ctx, s.backend, wsRoot, trusted)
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

func (s *CatalogService) FetchModels(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]llm.RemoteModel, error) {
	if s == nil || s.fetchModels == nil {
		return nil, nil
	}
	return s.fetchModels(ctx, providerID, cfg, apiKey, proxyURL)
}

func (s *CatalogService) ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) llm.ModelInfo {
	if s == nil || s.resolveModelInfo == nil {
		return llm.ModelInfo{}
	}
	return s.resolveModelInfo(modelID, providerCfg)
}

func (s *CatalogService) ToolResolver() *toolpath.Resolver {
	if s == nil || s.backend == nil {
		return nil
	}
	return s.backend.ToolResolver()
}
