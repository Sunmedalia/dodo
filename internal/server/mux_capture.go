package server

import (
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// CapturePaneDomain captures screen text, diff, or pane metadata in transport-free form.
func (d *ControlDispatcher) CapturePaneDomain(req muxrpc.CaptureRequest) (muxrpc.CaptureResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.CaptureResult{}, err
	}
	cap, err := d.k.CapturePaneEnriched(core.KernelCaptureRequest{
		Target:          req.Target,
		ScrollbackLines: req.ScrollbackLines,
		ANSI:            req.ANSI,
		Raw:             req.Raw,
		JoinWrapped:     req.JoinWrapped,
		LastCommand:     req.LastCommand,
		FullDiff:        req.Full,
		SinceSeq:        req.SinceSeq,
	}, req.LastLines, req.SinceHash)
	if err != nil {
		return muxrpc.CaptureResult{}, err
	}
	return kernelCapturedToMuxRPC(cap), nil
}

func kernelCapturedToMuxRPC(cap core.KernelCapturedPane) muxrpc.CaptureResult {
	info := cap.Info
	var cursor *muxrpc.CursorInfo
	if cap.Cursor != nil {
		cursor = &muxrpc.CursorInfo{
			X:       cap.Cursor.X,
			Y:       cap.Cursor.Y,
			Visible: cap.Cursor.Visible,
		}
	}
	return muxrpc.CaptureResult{
		DaemonID:               cap.DaemonID,
		WorkspaceRef:           info.WorkspaceRef,
		TabRef:                 info.TabRef,
		PaneRef:                info.Ref,
		PaneUID:                info.UID,
		WorkspaceID:            info.WorkspaceID,
		WorkspaceTitle:         info.WorkspaceTitle,
		TabID:                  info.TabID,
		PaneID:                 info.PaneID,
		Kind:                   string(info.Kind),
		Focused:                info.Focused,
		Width:                  info.Width,
		Height:                 info.Height,
		Cursor:                 cursor,
		AltScreen:              cap.AltScreen,
		BracketedPaste:         cap.BracketedPaste,
		CWD:                    info.CWD,
		Title:                  info.Title,
		Foreground:             cap.Foreground,
		DetectedAgent:          kernelBadgeToMuxRPC(cap.DetectedAgent),
		Idle:                   info.Idle,
		Exited:                 info.Exited,
		ExitCode:               info.ExitCode,
		ScrollbackLen:          cap.ScrollbackLen,
		FeedSeq:                cap.FeedSeq,
		ShellState:             cap.ShellState,
		CmdSeq:                 cap.CmdSeq,
		LastExitCode:           cap.LastExitCode,
		PendingPermissions:     info.PendingPermissions,
		Blocked:                info.Blocked,
		BlockSource:            info.BlockSource,
		BlockKind:              info.BlockKind,
		BlockSummary:           info.BlockSummary,
		ExternalAgent:          info.ExternalAgent,
		ExternalAgentState:     info.ExternalAgentState,
		ExternalAgentUpdatedMs: info.ExternalAgentUpdatedMs,
		State:                  info.State,
		Hash:                   cap.Hash,
		Changed:                cap.Changed,
		Text:                   cap.Text,
		Lines:                  cap.Lines,
	}
}
