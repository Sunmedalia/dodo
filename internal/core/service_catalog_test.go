package core

import (
	"context"
	"testing"

	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

func TestCatalogServiceInjectableDiscovery(t *testing.T) {
	t.Parallel()
	svc := &CatalogService{
		discoverMCP: func(context.Context, workspace.Backend, string, bool) []config.DiscoveredMCPServer {
			return []config.DiscoveredMCPServer{{ID: "srv1"}}
		},
		discoverSkills: func(context.Context, skills.DiscoverOptions) *skills.Catalog {
			return &skills.Catalog{}
		},
		fetchModels: func(context.Context, string, config.LLMProviderConfig, string, string) ([]llm.RemoteModel, error) {
			return []llm.RemoteModel{{ID: "m1"}}, nil
		},
		resolveModelInfo: func(string, config.LLMProviderConfig) llm.ModelInfo {
			return llm.ModelInfo{ContextWindow: 128000}
		},
	}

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
