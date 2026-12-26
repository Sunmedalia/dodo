package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
)

var _ appport.WorktreeSafetyPort = (*localAppClient)(nil)

func worktreeSnapshotToAppPort(root string, snap gitservice.WorktreeSnapshot) appport.WorktreeSnapshotResult {
	changes := make([]appport.WorktreeChangeEntry, 0, len(snap.Changes))
	for _, c := range snap.Changes {
		changes = append(changes, appport.WorktreeChangeEntry{
			Status: c.Status,
			Path:   c.Path,
			Orig:   c.Orig,
			Digest: c.Digest,
			Index:  c.Index,
		})
	}
	return appport.WorktreeSnapshotResult{
		Root:    filepath.Clean(root),
		Clean:   len(changes) == 0,
		Summary: snap.Summary(3),
		Changes: changes,
	}
}

func worktreeSnapshotFromAppPort(snap appport.WorktreeSnapshotResult) gitservice.WorktreeSnapshot {
	changes := make([]gitservice.WorktreeChange, 0, len(snap.Changes))
	for _, c := range snap.Changes {
		changes = append(changes, gitservice.WorktreeChange{
			Status: c.Status,
			Path:   c.Path,
			Orig:   c.Orig,
			Digest: c.Digest,
			Index:  c.Index,
		})
	}
	return gitservice.WorktreeSnapshot{Changes: changes}
}

func mapBranchSwitchErr(err error, reviewIssueCount int) error {
	if err == nil {
		return nil
	}
	var parts []string
	if errors.Is(err, core.ErrSwitchIncomplete) {
		parts = append(parts, "checkout incomplete (check git status)")
	}
	if errors.Is(err, core.ErrCheckoutUnconfirmed) {
		parts = append(parts, "checkout state unconfirmed")
	}
	if errors.Is(err, core.ErrReviewRebuild) {
		parts = append(parts, "review baseline rebuild failed")
	}
	if reviewIssueCount > 0 {
		parts = append(parts, fmt.Sprintf("%d review file(s) had warnings", reviewIssueCount))
	}
	if len(parts) > 0 {
		msg := strings.Join(parts, "; ") + ": " + err.Error()
		if errors.Is(err, core.ErrSwitchInProgress) {
			return appport.WrapError(appport.CodeBusy, msg, err)
		}
		return appport.WrapError(appport.CodeConflict, msg, err)
	}
	return mapWorkbenchBackendErr(err)
}

func mapWorktreeRemovalErr(err error, wtPath string) error {
	if err == nil {
		return nil
	}
	var wce *core.WorktreeChangedError
	if errors.As(err, &wce) && wce != nil {
		return &appport.WorktreeChangedError{
			Message: err.Error(),
			Current: worktreeSnapshotToAppPort(wtPath, wce.Current),
		}
	}
	return mapWorkbenchBackendErr(err)
}

func (s *WorkbenchDomainService) WorkbenchSnapshotWorktreeChanges(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeSnapshotResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.WorktreeSnapshotResult{}, ctx.Err()
	}
	var root string
	if req.WorkspaceID == 0 && strings.TrimSpace(req.Workspace) != "" {
		if rw, err := s.k.ResolveWorkspaceTarget(req.Workspace); err == nil {
			root = rw.Root
		} else {
			clean := filepath.Clean(req.Workspace)
			wts, wErr := gitservice.ListWorktrees(ctx, s.k.Root())
			if wErr == nil {
				for _, wt := range wts {
					if filepath.Clean(wt.Path) == clean {
						root = clean
						break
					}
				}
			}
			if root == "" {
				return appport.WorktreeSnapshotResult{}, appport.NewError(appport.CodeNotFound, "worktree not found")
			}
		}
	} else {
		var err error
		_, _, root, err = s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
		if err != nil {
			return appport.WorktreeSnapshotResult{}, err
		}
	}
	snap, err := s.m.Git().SnapshotWorktreeChanges(ctx, root)
	if err != nil {
		return appport.WorktreeSnapshotResult{}, mapWorkbenchBackendErr(err)
	}
	return worktreeSnapshotToAppPort(root, snap), nil
}

func (s *WorkbenchDomainService) WorkbenchTreeFingerprint(ctx context.Context, target string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if s == nil || s.m == nil || s.k == nil {
		return "", appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	t := strings.TrimSpace(target)
	if t == "" {
		return "", appport.NewError(appport.CodeInvalidArgument, "target is required")
	}
	var root string
	if runID, ok := strings.CutPrefix(t, "run:"); ok && strings.TrimSpace(runID) != "" {
		resp, err := s.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.show", ID: strings.TrimSpace(runID)})
		if err != nil {
			return "", mapOrchLocalErr(err)
		}
		if len(resp.Runs) == 0 || strings.TrimSpace(resp.Runs[0].Integration) == "" {
			return "", appport.NewError(appport.CodeInvalidArgument, "no integration worktree for run "+runID)
		}
		root = resp.Runs[0].Integration
	} else if rw, err := s.k.ResolveWorkspaceTarget(t); err == nil {
		root = rw.Root
	} else {
		return "", err
	}
	hash, err := core.WorktreeTreeFingerprint(ctx, root)
	if err != nil {
		return "", mapWorkbenchBackendErr(err)
	}
	return hash, nil
}

func (c *localAppClient) SnapshotWorktreeChanges(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeSnapshotResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.WorktreeSnapshotResult{}, err
	}
	res, err := c.disp.wb.WorkbenchSnapshotWorktreeChanges(ctx, req)
	if err != nil {
		return appport.WorktreeSnapshotResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) WorkspacePS(ctx context.Context, includePorts, noCache bool) (appport.WorkspacePSResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.WorkspacePSResult{}, err
	}
	ip := includePorts
	res, err := c.disp.WorkspacePSDomain(ctx, muxrpc.PSRequest{
		IncludePorts: &ip,
		NoCache:      noCache,
	})
	if err != nil {
		return appport.WorkspacePSResult{}, mapControlErr(err)
	}
	out := make([]appport.WorkspacePSInfo, 0, len(res.Workspaces))
	for _, ws := range res.Workspaces {
		out = append(out, appport.WorkspacePSInfo{
			DaemonID:           ws.DaemonID,
			Ref:                ws.Ref,
			UID:                ws.UID,
			ID:                 ws.ID,
			Title:              ws.Title,
			Active:             ws.Active,
			Worktree:           ws.Worktree,
			Root:               ws.Root,
			Branch:             ws.Branch,
			BaseBranch:         ws.BaseBranch,
			Dirty:              ws.Dirty,
			DirtyFiles:         ws.DirtyFiles,
			Ahead:              ws.Ahead,
			Behind:             ws.Behind,
			MergeConflicts:     ws.MergeConflicts,
			PendingReviews:     ws.PendingReviews,
			AgentState:         ws.AgentState,
			ActiveAgents:       ws.ActiveAgents,
			RunningAgents:      ws.RunningAgents,
			PendingPermissions: ws.PendingPermissions,
			BlockedPaneRef:     ws.BlockedPaneRef,
			BlockSource:        ws.BlockSource,
			BlockSummary:       ws.BlockSummary,
			SetupState:         ws.SetupState,
			TabCount:           ws.TabCount,
			PaneCount:          ws.PaneCount,
			Ports:              append([]appport.PortInfo(nil), ws.Ports...),
			LastActivityMs:     ws.LastActivityMs,
		})
	}
	return appport.WorkspacePSResult{
		DaemonID:   res.DaemonID,
		Root:       res.Root,
		Workspaces: out,
	}, nil
}

func (c *localAppClient) VerifyTreeFingerprint(ctx context.Context, target string) (string, error) {
	if err := c.requireReady(ctx); err != nil {
		return "", err
	}
	hash, err := c.disp.wb.WorkbenchTreeFingerprint(ctx, target)
	if err != nil {
		return "", mapControlErr(err)
	}
	return hash, nil
}
