package gitworkbench

import (
	"context"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/skills"
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// CatalogOptions configures a CatalogService with injectable discovery backends.
type CatalogOptions struct {
	Backend          workspace.Backend
	Catalog          agentport.CatalogBackend
	DiscoverMCP      func(ctx context.Context, backend workspace.Backend, wsRoot string, isRemote bool) []config.DiscoveredMCPServer
	DiscoverSkills   func(ctx context.Context, opts skills.DiscoverOptions) *skills.Catalog
	FetchModels      func(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]agentport.RemoteModel, error)
	ResolveModelInfo func(modelID string, providerCfg config.LLMProviderConfig) agentport.ModelInfo
}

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

// NewCatalogService constructs a CatalogService wired with opts.
func NewCatalogService(opts CatalogOptions) *CatalogService {
	discoverSkills := opts.DiscoverSkills
	if discoverSkills == nil {
		discoverSkills = skills.Discover
	}
	svc := &CatalogService{
		backend:          opts.Backend,
		catalog:          opts.Catalog,
		discoverMCP:      opts.DiscoverMCP,
		discoverSkills:   discoverSkills,
		fetchModels:      opts.FetchModels,
		resolveModelInfo: opts.ResolveModelInfo,
	}
	if opts.Catalog != nil {
		if svc.discoverMCP == nil {
			svc.discoverMCP = opts.Catalog.DiscoverWorkspaceMCP
		}
		if svc.fetchModels == nil {
			svc.fetchModels = opts.Catalog.FetchModels
		}
		if svc.resolveModelInfo == nil {
			svc.resolveModelInfo = opts.Catalog.ResolveModelInfo
		}
	} else if svc.resolveModelInfo == nil {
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
