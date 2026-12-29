package server

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

func kernelBadgeToMuxRPC(b *core.KernelAgentBadge) *muxrpc.AgentBadge {
	if b == nil {
		return nil
	}
	return &muxrpc.AgentBadge{
		ID:        b.ID,
		Name:      b.Name,
		Running:   b.Running,
		Completed: b.Completed,
	}
}

func kernelTabToMuxRPC(t core.KernelTabInfo) muxrpc.TabInfo {
	return muxrpc.TabInfo{
		Ref:           t.Ref,
		UID:           t.UID,
		WorkspaceRef:  t.WorkspaceRef,
		ActivePaneRef: t.ActivePaneRef,
		ID:            t.ID,
		WorkspaceID:   t.WorkspaceID,
		Index:         t.Index,
		Title:         t.Title,
		Active:        t.Active,
		SyncInput:     t.SyncInput,
		ActivePaneID:  t.ActivePaneID,
		ZoomedPaneID:  t.ZoomedPaneID,
		PaneCount:     t.PaneCount,
		HiddenCount:   t.HiddenCount,
		Layout:        t.Layout,
	}
}

func kernelPaneToMuxRPC(p core.KernelPaneInfo, inspect bool) muxrpc.PaneInfo {
	var badge *core.KernelAgentBadge
	if p.DetectedAgent != nil && p.DetectedAgent.Agent != "" {
		badge = core.KernelDetectedAgentBadge(p.DetectedAgent.Agent, p.DetectedAgent.AgentName, p.DetectedAgent)
	}
	if inspect && p.MetaSnapshot != nil {
		insp := terminal.InspectSnapshot(*p.MetaSnapshot)
		core.ApplyKernelExternalAgentStaleness(&p, p.ShellIdle, insp, p.DetectedAgent)
		p.Foreground = insp.Foreground
		if insp.Agent != "" {
			badge = core.KernelDetectedAgentBadge(insp.Agent, insp.AgentName, p.DetectedAgent)
			if !p.HasCustomTitle && p.OwnerBotID == "" {
				p.Title = insp.AgentName
			}
		} else if insp.ShellPID > 0 || insp.ForegroundPGID > 0 {
			badge = nil
		}
		p.State = core.KernelComputeUnifiedPaneState(p, badge)
	}
	return muxrpc.PaneInfo{
		Ref:                p.Ref,
		UID:                p.UID,
		WorkspaceRef:       p.WorkspaceRef,
		TabRef:             p.TabRef,
		PaneID:             p.PaneID,
		WorkspaceID:        p.WorkspaceID,
		WorkspaceTitle:     p.WorkspaceTitle,
		TabID:              p.TabID,
		TabIndex:           p.TabIndex,
		TabTitle:           p.TabTitle,
		Kind:               string(p.Kind),
		Title:              p.Title,
		Focused:            p.Focused,
		Zoomed:             p.Zoomed,
		Collapsed:          p.Collapsed,
		Width:              p.Width,
		Height:             p.Height,
		AltScreen:          p.AltScreen,
		CWD:                p.CWD,
		Branch:             p.Branch,
		Worktree:           p.Worktree,
		Foreground:         p.Foreground,
		Idle:               p.Idle,
		Exited:             p.Exited,
		ExitCode:           p.ExitCode,
		ExitErr:            p.ExitErr,
		FeedSeq:            p.FeedSeq,
		ShellState:         p.ShellState,
		LastExitCode:       p.LastExitCode,
		AgentID:            p.AgentID,
		AgentState:         p.AgentState,
		AgentTurnActive:    p.AgentTurnActive,
		PendingPermissions: p.PendingPermissions,
		ExternalAgent:      p.ExternalAgent,
		ExternalAgentState: p.ExternalAgentState,
		ExternalAgentTool:  p.ExternalAgentTool,
		ExternalAgentMsg:   p.ExternalAgentMsg,
		ExternalAgentStale: p.ExternalAgentStale,
		DetectedAgent:      kernelBadgeToMuxRPC(badge),
		Blocked:            p.Blocked,
		BlockSource:        p.BlockSource,
		BlockKind:          p.BlockKind,
		BlockSummary:       p.BlockSummary,
		GroupID:            p.GroupID,
		OwnerGroupID:       p.OwnerGroupID,
		BotID:              p.BotID,
		OwnerBotID:         p.OwnerBotID,
		State:              p.State,
		ActiveTermTab:      p.ActiveTermTab,
		TermTabs:           append([]appport.TerminalTabInfo(nil), p.TermTabs...),
	}
}

func kernelWorkspaceToMuxRPC(ws core.KernelWorkspaceInfo, inspect bool) muxrpc.WorkspaceInfo {
	tabs := make([]muxrpc.TabInfo, 0, len(ws.Tabs))
	for _, t := range ws.Tabs {
		tabs = append(tabs, kernelTabToMuxRPC(t))
	}
	panes := make([]muxrpc.PaneInfo, 0, len(ws.Panes))
	for _, p := range ws.Panes {
		panes = append(panes, kernelPaneToMuxRPC(p, inspect))
	}
	var floating *appport.FloatingPaneInfo
	if ws.Floating != nil {
		cp := *ws.Floating
		floating = &cp
	}
	return muxrpc.WorkspaceInfo{
		Ref:            ws.Ref,
		UID:            ws.UID,
		ID:             ws.ID,
		Title:          ws.Title,
		Active:         ws.Active,
		Worktree:       ws.Worktree,
		WorkRoot:       ws.Root,
		Branch:         ws.Branch,
		ActiveTabID:    ws.ActiveTabID,
		ActivePaneID:   ws.ActivePaneID,
		ZoomedPaneID:   ws.ZoomedPaneID,
		PendingReviews: ws.PendingReviews,
		SetupState:     ws.SetupState,
		SetupMessage:   ws.SetupMessage,
		CopiedFiles:    append([]string(nil), ws.CopiedFiles...),
		Floating:       floating,
		Tabs:           tabs,
		Panes:          panes,
	}
}

// ListWorkspacesDomain returns transport-free workspace, tab, and pane metadata.
func (d *ControlDispatcher) ListWorkspacesDomain(req muxrpc.ListRequest) muxrpc.ListResult {
	if err := d.requireReady(); err != nil {
		return muxrpc.ListResult{}
	}
	var kindFilter core.PaneKind
	if rawKind := strings.ToLower(strings.TrimSpace(req.Kind)); rawKind != "" {
		if k, ok := core.NormalizePaneKind(rawKind); ok {
			kindFilter = k
		}
	}
	snap := d.k.SnapshotWorkspaces(req.Workspace, kindFilter)
	res := muxrpc.ListResult{
		DaemonID:           snap.DaemonID,
		Root:               snap.Root,
		AttachedClients:    d.AttachedClients(),
		ActiveWSID:         snap.ActiveWSID,
		ActivePaneID:       snap.ActivePaneID,
		EventSeq:           snap.EventSeq,
		StructuralRevision: snap.StructuralRevision,
		Workspaces:         make([]muxrpc.WorkspaceInfo, 0, len(snap.Workspaces)),
	}
	for _, ws := range snap.Workspaces {
		wi := kernelWorkspaceToMuxRPC(ws, true)
		for _, pi := range wi.Panes {
			res.TotalPanes++
			if pi.Kind == string(core.PaneTerminal) {
				res.TotalTerminals++
			}
			if pi.OwnerBotID == "" && (pi.ExternalAgent != "" || pi.DetectedAgent != nil) {
				res.TotalAgents++
			}
		}
		res.Workspaces = append(res.Workspaces, wi)
	}
	return res
}
