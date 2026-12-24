package core

import (
	"context"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

// SessionService is the cohesive application service owning workbench snapshot
// persistence, restoration, and startup resume orchestration.
type SessionService struct {
	mgr *WorkspaceManager
}

// Sessions returns the SessionService bound to this WorkspaceManager.
func (m *WorkspaceManager) Sessions() *SessionService {
	return &SessionService{mgr: m}
}

func (s *SessionService) Repo() session.Repository {
	if s == nil || s.mgr == nil {
		return session.FileRepository{}
	}
	return s.mgr.SessionRepo()
}

func (s *SessionService) Path() string {
	if s == nil || s.mgr == nil {
		return ""
	}
	return s.mgr.SessionSnapshotPath()
}

func (s *SessionService) SetPath(path string) {
	if s == nil || s.mgr == nil {
		return
	}
	s.mgr.SetSessionSnapshotPath(path)
}

func (s *SessionService) Clear() error {
	if s == nil || s.mgr == nil {
		return nil
	}
	return s.mgr.ClearSessionSnapshot()
}

func (s *SessionService) Dump(ui *WorkbenchUIState) daemon.WorkbenchSnapshot {
	if s == nil || s.mgr == nil {
		return daemon.WorkbenchSnapshot{}
	}
	return s.mgr.DumpWorkbenchSnapshot(ui)
}

func (s *SessionService) Save(path string, ui *WorkbenchUIState) (string, daemon.WorkbenchSnapshot, error) {
	if s == nil || s.mgr == nil {
		return path, daemon.WorkbenchSnapshot{}, nil
	}
	return s.mgr.SaveWorkbenchSnapshot(path, ui)
}

func (s *SessionService) Restore(ctx context.Context, snap daemon.WorkbenchSnapshot) (*WorkbenchRestoreResult, error) {
	return s.mgr.RestoreWorkbenchSnapshot(ctx, snap)
}

func (s *SessionService) RestoreWithOptions(ctx context.Context, snap daemon.WorkbenchSnapshot, opts RestoreOptions) (*WorkbenchRestoreResult, error) {
	return s.mgr.RestoreWorkbenchSnapshotWithOptions(ctx, snap, opts)
}

func (s *SessionService) RestoreStartup(ctx context.Context, cfg config.Config, opts StartupRestoreOptions) StartupRestoreResult {
	return RestoreStartupSession(ctx, s.mgr, cfg, opts)
}

func (s *SessionService) ApplyStartupResume(resumeID string) string {
	return ApplyStartupResume(s.mgr, resumeID)
}

func (s *SessionService) DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	return s.mgr.muxDumpLayout(req)
}

func (s *SessionService) ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	return s.mgr.muxApplyLayout(ctx, req)
}

func (s *SessionService) SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	return s.mgr.muxSaveSession(req)
}

func (s *SessionService) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	return s.mgr.muxRestoreSession(ctx, req)
}
