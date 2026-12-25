package server

import (
	"context"
	"errors"

	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// WaitPaneDomain waits until a target pane satisfies any requested condition in req.
func (d *ControlDispatcher) WaitPaneDomain(ctx context.Context, req muxrpc.WaitRequest) (muxrpc.WaitResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.WaitResult{}, err
	}
	res, err := d.k.WaitPane(ctx, core.KernelWaitRequest{
		Target:               req.Target,
		Match:                req.Match,
		Idle:                 req.Idle,
		Permission:           req.Permission,
		Blocked:              req.Blocked,
		Error:                req.Error,
		ExternalState:        req.ExternalState,
		ExternalAgentReady:   req.ExternalAgentReady,
		StableMs:             req.StableMs,
		StallMs:              req.StallMs,
		Exit:                 req.Exit,
		TimeoutMs:            req.TimeoutMs,
		IntervalMs:           req.IntervalMs,
		Capture:              req.Capture,
		ScrollbackLines:      req.ScrollbackLines,
		LastLines:            req.LastLines,
		JoinWrapped:          req.JoinWrapped,
		LastCommand:          req.LastCommand,
		AfterSend:            req.AfterSend,
		WaitForCommand:       req.WaitForCommand,
		PreFeedSeq:           req.PreFeedSeq,
		PreCmdSeq:            req.PreCmdSeq,
		PreExternalUpdatedMs: req.PreExternalUpdatedMs,
		PreEventSeq:          req.PreEventSeq,
		HasPreEventSeq:       req.HasPreEventSeq,
	}, nil)
	out := kernelWaitResultToMuxRPC(res)
	if err != nil {
		var wte *core.KernelWaitTimeoutError
		if errors.As(err, &wte) && wte != nil {
			tout := kernelWaitResultToMuxRPC(wte.Result)
			return tout, &muxrpc.WaitTimeoutError{
				Message: wte.Error(),
				Result:  tout,
			}
		}
		return out, err
	}
	return out, nil
}

func kernelWaitResultToMuxRPC(res core.KernelWaitResult) muxrpc.WaitResult {
	out := muxrpc.WaitResult{
		PaneRef:            res.PaneRef,
		PaneUID:            res.PaneUID,
		WorkspaceRef:       res.WorkspaceRef,
		PaneID:             res.PaneID,
		WorkspaceID:        res.WorkspaceID,
		Matched:            res.Matched,
		State:              res.State,
		Reason:             res.Reason,
		ExternalAgent:      res.ExternalAgent,
		ExternalAgentState: res.ExternalAgentState,
		MatchedLine:        res.MatchedLine,
		ErrorMessage:       res.ErrorMessage,
		ElapsedMs:          res.ElapsedMs,
	}
	if res.BlockInfo != nil {
		out.BlockInfo = &muxrpc.BlockInfo{
			Source:       res.BlockInfo.Source,
			Kind:         res.BlockInfo.Kind,
			Summary:      res.BlockInfo.Summary,
			PermissionID: res.BlockInfo.PermissionID,
		}
	}
	if res.StallInfo != nil {
		out.StallInfo = &muxrpc.StallInfo{
			SilentMs:    res.StallInfo.SilentMs,
			LastFeedSeq: res.StallInfo.LastFeedSeq,
			Foreground:  res.StallInfo.Foreground,
		}
	}
	if res.Capture != nil {
		cap := kernelCapturedToMuxRPC(*res.Capture)
		out.Capture = &cap
	}
	return out
}
