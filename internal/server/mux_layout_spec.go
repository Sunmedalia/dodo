package server

import (
	"context"

	"dodo/internal/core"
	"dodo/internal/core/session"
	"dodo/internal/server/muxrpc"
)

// DumpLayoutSpec captures the live layout specification of the target workspace.
func (d *ControlDispatcher) DumpLayoutSpec(target string) (session.LayoutSpec, error) {
	if err := d.requireReady(); err != nil {
		return session.LayoutSpec{}, err
	}
	return d.k.DumpWorkspaceLayoutSpec(target)
}

// ApplyLayoutSpec replaces or creates a workspace matching req.Spec.
func (d *ControlDispatcher) ApplyLayoutSpec(ctx context.Context, req muxrpc.ApplyLayoutInput) (muxrpc.WorkspaceInfo, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.WorkspaceInfo{}, err
	}
	wi, err := d.k.ApplyWorkspaceLayoutSpec(ctx, core.KernelApplyLayoutOptions{
		Workspace:    req.Workspace,
		NewWorkspace: req.NewWorkspace,
		Force:        req.Force,
		Spec:         req.Spec,
	})
	if err != nil {
		return muxrpc.WorkspaceInfo{}, err
	}
	return kernelWorkspaceToMuxRPC(wi, true), nil
}
