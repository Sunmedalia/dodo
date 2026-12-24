package core

import (
	"context"
	"errors"

	"dodo/internal/config"
	o "dodo/internal/orchestration"
)

// OrchestrationService encapsulates workflow orchestration, trust checks, and
// scheduling behind a cohesive application service interface.
type OrchestrationService struct {
	root        string
	resume      func()
	trustCheck  func(root string) bool
	executeFunc func(ctx context.Context, req o.Request) (o.Response, error)
}

// Orchestration returns the OrchestrationService bound to this WorkspaceManager.
func (m *WorkspaceManager) Orchestration() *OrchestrationService {
	return &OrchestrationService{
		root:   m.root,
		resume: m.ResumeOrchestration,
		trustCheck: func(root string) bool {
			m.mu.RLock()
			defer m.mu.RUnlock()
			return config.IsLocalFolderTrusted(m.cfg.TrustedFolders, root)
		},
		executeFunc: m.executeOrchestration,
	}
}

// Orchestrate executes an orchestration request and enforces trust/worker policy.
func (s *OrchestrationService) Orchestrate(ctx context.Context, req o.Request) (o.Response, error) {
	if s == nil {
		return o.Response{}, errors.New("orchestration service unavailable")
	}
	if req.Op == "workflow.run" || req.Op == "workflow.schedule" {
		if s.trustCheck == nil || !s.trustCheck(s.root) {
			return o.Response{}, errors.New("trust project in Settings before running workflows")
		}
	}
	if (req.Op == "workflow.schedule" || req.Op == "workflow.unschedule" || req.Op == "workflow.list") && req.Dispatch != "" {
		return o.Response{}, errors.New("worker scheduling disabled")
	}
	if s.executeFunc == nil {
		return o.Response{}, errors.New("orchestration engine unavailable")
	}
	return s.executeFunc(ctx, req)
}

// Resume triggers lazy orchestration engine recovery if an orchestration DB exists.
func (s *OrchestrationService) Resume() {
	if s != nil && s.resume != nil {
		s.resume()
	}
}
