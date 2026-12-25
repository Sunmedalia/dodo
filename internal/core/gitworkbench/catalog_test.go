package gitworkbench

import (
	"context"
	"testing"

	"dodo/internal/agent/skills"
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

type fakeCatalogBackend struct {
	agentport.Backend
	mcps   []config.DiscoveredMCPServer
	models []agentport.RemoteModel
	info   agentport.ModelInfo
}

func (f *fakeCatalogBackend) FetchModels(context.Context, string, config.LLMProviderConfig, string, string) ([]agentport.RemoteModel, error) {
	return f.models, nil
}
func (f *fakeCatalogBackend) ResolveModelInfo(string, config.LLMProviderConfig) agentport.ModelInfo {
	return f.info
}
func (f *fakeCatalogBackend) ResolveModelInfoWithOverrides(string, config.LLMProviderConfig, int, int) agentport.ModelInfo {
	return f.info
}
func (f *fakeCatalogBackend) KnownContextWindow(string, config.LLMProviderConfig, int) int {
	return f.info.ContextWindow
}
func (f *fakeCatalogBackend) DiscoverWorkspaceMCP(context.Context, workspace.Backend, string, bool) []config.DiscoveredMCPServer {
	return f.mcps
}
func (f *fakeCatalogBackend) ValidateProvider(string, config.LLMProviderConfig, string, string) error {
	return nil
}

func TestCatalogServiceInjectableDiscovery(t *testing.T) {
	t.Parallel()
	svc := NewCatalogService(CatalogOptions{
		DiscoverMCP: func(context.Context, workspace.Backend, string, bool) []config.DiscoveredMCPServer {
			return []config.DiscoveredMCPServer{{ID: "srv1"}}
		},
		DiscoverSkills: func(context.Context, skills.DiscoverOptions) *skills.Catalog {
			return &skills.Catalog{}
		},
		FetchModels: func(context.Context, string, config.LLMProviderConfig, string, string) ([]agentport.RemoteModel, error) {
			return []agentport.RemoteModel{{ID: "m1"}}, nil
		},
		ResolveModelInfo: func(string, config.LLMProviderConfig) agentport.ModelInfo {
			return agentport.ModelInfo{ContextWindow: 128000}
		},
	})

	if mcp := svc.DiscoverWorkspaceMCP(context.Background(), "/repo", false); len(mcp) != 1 || mcp[0].ID != "srv1" {
		t.Fatalf("unexpected MCP discovery: %+v", mcp)
	}
	if sk := svc.DiscoverSkills(context.Background(), skills.DiscoverOptions{}); sk == nil {
		t.Fatal("expected non-nil skills catalog")
	}
	models, err := svc.FetchModels(context.Background(), "p", config.LLMProviderConfig{}, "", "")
	if err != nil || len(models) != 1 || models[0].ID != "m1" {
		t.Fatalf("FetchModels = (%+v, %v)", models, err)
	}
	if info := svc.ResolveModelInfo("m", config.LLMProviderConfig{}); info.ContextWindow != 128000 {
		t.Fatalf("unexpected ModelInfo: %+v", info)
	}
}

func TestCatalogServiceDelegatesToCatalogBackend(t *testing.T) {
	t.Parallel()
	cb := &fakeCatalogBackend{
		mcps:   []config.DiscoveredMCPServer{{ID: "ws-mcp"}},
		models: []agentport.RemoteModel{{ID: "remote-1"}},
		info:   agentport.ModelInfo{ID: "remote-1", ContextWindow: 256000},
	}
	svc := NewCatalogService(CatalogOptions{Catalog: cb})
	if mcp := svc.DiscoverWorkspaceMCP(context.Background(), "/repo", false); len(mcp) != 1 || mcp[0].ID != "ws-mcp" {
		t.Fatalf("DiscoverWorkspaceMCP = %+v", mcp)
	}
	if models, err := svc.FetchModels(context.Background(), "p", config.LLMProviderConfig{}, "", ""); err != nil || len(models) != 1 || models[0].ID != "remote-1" {
		t.Fatalf("FetchModels = (%+v, %v)", models, err)
	}
	if info := svc.ResolveModelInfo("remote-1", config.LLMProviderConfig{}); info.ContextWindow != 256000 {
		t.Fatalf("ResolveModelInfo = %+v", info)
	}
}
