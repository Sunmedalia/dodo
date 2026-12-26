package client

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.WorktreeSafetyPort = (*RPCClient)(nil)

func decodeWorktreeChangedErr(err error) (*appport.WorktreeChangedError, bool) {
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce == nil || ce.Code != daemon.CodeControlConflict || len(ce.Payload) == 0 {
		return nil, false
	}
	var snap appport.WorktreeSnapshotResult
	if json.Unmarshal(ce.Payload, &snap) != nil {
		return nil, false
	}
	if snap.Root == "" && len(snap.Changes) == 0 && snap.Summary == "" {
		return nil, false
	}
	return &appport.WorktreeChangedError{
		Message: ce.Message,
		Current: snap,
	}, true
}

func (c *RPCClient) SnapshotWorktreeChanges(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeSnapshotResult, error) {
	var resp daemon.MuxWorktreeSnapshotResult
	if err := c.control(ctx, daemon.ActionMuxWorktreeSnapshot, req, &resp); err != nil {
		return appport.WorktreeSnapshotResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) WorkspacePS(ctx context.Context, includePorts, noCache bool) (appport.WorkspacePSResult, error) {
	ip := includePorts
	var resp daemon.MuxPSResponse
	if err := c.control(ctx, daemon.ActionMuxPS, daemon.MuxPSRequest{
		IncludePorts: &ip,
		NoCache:      noCache,
	}, &resp); err != nil {
		return appport.WorkspacePSResult{}, mapRPCErr(err)
	}
	out := make([]appport.WorkspacePSInfo, 0, len(resp.Workspaces))
	for _, ws := range resp.Workspaces {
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
		DaemonID:   resp.DaemonID,
		Root:       resp.Root,
		Workspaces: out,
	}, nil
}

func (c *RPCClient) VerifyTreeFingerprint(ctx context.Context, target string) (string, error) {
	var resp daemon.MuxTasksFingerprintResponse
	if err := c.control(ctx, daemon.ActionMuxTasksFingerprint, daemon.MuxTasksFingerprintRequest{Target: target}, &resp); err != nil {
		return "", mapRPCErr(err)
	}
	return resp.TreeHash, nil
}
