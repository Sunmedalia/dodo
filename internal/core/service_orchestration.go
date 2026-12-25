package core

import (
	"context"
	"errors"

	"dodo/internal/config"
	o "dodo/internal/orchestration"
)

// OrchestrationService owns workflow orchestration state, trust checks,
// git verification/integration, worker tools, and scheduling behind a single
// cohesive application service.
type OrchestrationService struct {
	mgr         *WorkspaceManager
	state       orchestrationState
	root        string
	resume      func()
	trustCheck  func(root string) bool
	executeFunc func(ctx context.Context, req o.Request) (o.Response, error)
}

func newOrchestrationService(m *WorkspaceManager) *OrchestrationService {
	svc := &OrchestrationService{
		mgr:  m,
		root: m.root,
		trustCheck: func(root string) bool {
			m.mu.RLock()
			defer m.mu.RUnlock()
			return config.IsLocalFolderTrusted(m.cfg.TrustedFolders, root)
		},
	}
	svc.resume = svc.resumeEngine
	svc.executeFunc = svc.executeOrchestration
	return svc
}

// Orchestration returns the OrchestrationService owned by this WorkspaceManager.
func (m *WorkspaceManager) Orchestration() *OrchestrationService {
	if m == nil {
		return nil
	}
	if m.orchSvc == nil {
		return newOrchestrationService(m)
	}
	return m.orchSvc
}

// ResumeOrchestration triggers lazy orchestration engine recovery if an orchestration DB exists.
func (m *WorkspaceManager) ResumeOrchestration() {
	m.Orchestration().Resume()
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
