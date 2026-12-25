package core

import (
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/core/gitworkbench"
	"dodo/internal/workspace"
)

// CatalogService aliases gitworkbench.CatalogService for API compatibility.
type CatalogService = gitworkbench.CatalogService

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
	return gitworkbench.NewCatalogService(gitworkbench.CatalogOptions{
		Backend: b,
		Catalog: cb,
	})
}
