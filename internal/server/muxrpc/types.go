package muxrpc

import (
	"dodo/internal/appport"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

// AgentBadge describes a detected external CLI agent running inside a terminal pane.
type AgentBadge struct {
	Completed bool
	ID        string
	Name      string
	Running   bool
}

// CursorInfo reports terminal cursor coordinates and visibility.
type CursorInfo struct {
	X       int
	Y       int
	Visible bool
}

// PaneInfo carries transport-free pane metadata shared across list, capture, and layout ops.
type PaneInfo struct {
	Ref                string
	UID                string
	WorkspaceRef       string
	TabRef             string
	PaneID             int
	WorkspaceID        int
	WorkspaceTitle     string
	TabID              int
	TabIndex           int
	TabTitle           string
	Kind               string
	GroupID            string
	OwnerGroupID       string
	BotID              string
	OwnerBotID         string
	Title              string
	Focused            bool
	Zoomed             bool
	Collapsed          bool
	Width              int
	Height             int
	CWD                string
	Branch             string
	Worktree           bool
	Foreground         string
	DetectedAgent      *AgentBadge
	Idle               *bool
	AltScreen          bool
	Exited             bool
	ExitCode           int
	ExitErr            string
	FeedSeq            uint64
	ShellState         string
	LastExitCode       *int
	AgentID            string
	AgentState         string
	AgentTurnActive    bool
	PendingPermissions int
	ExternalAgent      string
	ExternalAgentState string
	ExternalAgentTool  string
	ExternalAgentMsg   string
	ExternalAgentStale bool
	State              string
	Blocked            bool
	BlockSource        string
	BlockKind          string
	BlockSummary       string
	ActiveTermTab      int
	TermTabs           []appport.TerminalTabInfo
}

// TabInfo carries transport-free tab metadata and live split layout.
type TabInfo struct {
	Ref           string
	UID           string
	WorkspaceRef  string
	ActivePaneRef string
	ID            int
	WorkspaceID   int
	Index         int
	Title         string
	Active        bool
	SyncInput     bool
	ActivePaneID  int
	ZoomedPaneID  int
	PaneCount     int
	HiddenCount   int
	Layout        *session.LayoutNodeSpec
}

// WorkspaceInfo carries transport-free workspace metadata, tabs, and panes.
type WorkspaceInfo struct {
	Ref            string
	UID            string
	ID             int
	Title          string
	Active         bool
	Worktree       bool
	WorkRoot       string
	Branch         string
	SetupState     string
	SetupMessage   string
	CopiedFiles    []string
	ActiveTabID    int
	ActivePaneID   int
	ZoomedPaneID   int
	PendingReviews int
	Floating       *appport.FloatingPaneInfo
	Tabs           []TabInfo
	Panes          []PaneInfo
}

// OKResult carries standard control acknowledgement fields in transport-free form.
type OKResult struct {
	OK           bool
	Message      string
	WorkspaceRef string
	TabRef       string
	PaneRef      string
	PaneUID      string
	WorkspaceID  int
	PaneID       int
	TabID        int
}

func agentBadgeToDTO(b *AgentBadge) *daemon.MuxAgentBadge {
	if b == nil {
		return nil
	}
	return &daemon.MuxAgentBadge{
		Completed: b.Completed,
		ID:        b.ID,
		Name:      b.Name,
		Running:   b.Running,
	}
}

func cursorInfoToDTO(c *CursorInfo) *daemon.MuxCursorInfo {
	if c == nil {
		return nil
	}
	return &daemon.MuxCursorInfo{
		X:       c.X,
		Y:       c.Y,
		Visible: c.Visible,
	}
}

func paneInfoToDTO(p PaneInfo) daemon.MuxPaneInfo {
	var idle *bool
	if p.Idle != nil {
		v := *p.Idle
		idle = &v
	}
	var lastEC *int
	if p.LastExitCode != nil {
		v := *p.LastExitCode
		lastEC = &v
	}
	var termTabs []appport.TerminalTabInfo
	if len(p.TermTabs) > 0 {
		termTabs = append([]appport.TerminalTabInfo(nil), p.TermTabs...)
	}
	return daemon.MuxPaneInfo{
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
		Kind:               p.Kind,
		GroupID:            p.GroupID,
		OwnerGroupID:       p.OwnerGroupID,
		BotID:              p.BotID,
		OwnerBotID:         p.OwnerBotID,
		Title:              p.Title,
		Focused:            p.Focused,
		Zoomed:             p.Zoomed,
		Collapsed:          p.Collapsed,
		Width:              p.Width,
		Height:             p.Height,
		CWD:                p.CWD,
		Branch:             p.Branch,
		Worktree:           p.Worktree,
		Foreground:         p.Foreground,
		DetectedAgent:      agentBadgeToDTO(p.DetectedAgent),
		Idle:               idle,
		AltScreen:          p.AltScreen,
		Exited:             p.Exited,
		ExitCode:           p.ExitCode,
		ExitErr:            p.ExitErr,
		FeedSeq:            p.FeedSeq,
		ShellState:         p.ShellState,
		LastExitCode:       lastEC,
		AgentID:            p.AgentID,
		AgentState:         p.AgentState,
		AgentTurnActive:    p.AgentTurnActive,
		PendingPermissions: p.PendingPermissions,
		ExternalAgent:      p.ExternalAgent,
		ExternalAgentState: p.ExternalAgentState,
		ExternalAgentTool:  p.ExternalAgentTool,
		ExternalAgentMsg:   p.ExternalAgentMsg,
		ExternalAgentStale: p.ExternalAgentStale,
		State:              p.State,
		Blocked:            p.Blocked,
		BlockSource:        p.BlockSource,
		BlockKind:          p.BlockKind,
		BlockSummary:       p.BlockSummary,
		ActiveTermTab:      p.ActiveTermTab,
		TermTabs:           termTabs,
	}
}

func tabInfoToDTO(t TabInfo) daemon.MuxTabInfo {
	return daemon.MuxTabInfo{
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

func workspaceInfoToDTO(ws WorkspaceInfo) daemon.MuxWorkspaceInfo {
	var tabs []daemon.MuxTabInfo
	if len(ws.Tabs) > 0 {
		tabs = make([]daemon.MuxTabInfo, 0, len(ws.Tabs))
		for _, t := range ws.Tabs {
			tabs = append(tabs, tabInfoToDTO(t))
		}
	}
	panes := make([]daemon.MuxPaneInfo, 0, len(ws.Panes))
	for _, p := range ws.Panes {
		panes = append(panes, paneInfoToDTO(p))
	}
	var copied []string
	if len(ws.CopiedFiles) > 0 {
		copied = append([]string(nil), ws.CopiedFiles...)
	}
	var floating *daemon.MuxFloatingPaneInfo
	if ws.Floating != nil {
		cp := *ws.Floating
		floating = &cp
	}
	return daemon.MuxWorkspaceInfo{
		Ref:            ws.Ref,
		UID:            ws.UID,
		ID:             ws.ID,
		Title:          ws.Title,
		Active:         ws.Active,
		Worktree:       ws.Worktree,
		WorkRoot:       ws.WorkRoot,
		Branch:         ws.Branch,
		SetupState:     ws.SetupState,
		SetupMessage:   ws.SetupMessage,
		CopiedFiles:    copied,
		ActiveTabID:    ws.ActiveTabID,
		ActivePaneID:   ws.ActivePaneID,
		ZoomedPaneID:   ws.ZoomedPaneID,
		PendingReviews: ws.PendingReviews,
		Floating:       floating,
		Tabs:           tabs,
		Panes:          panes,
	}
}

func okResultToDTO(r OKResult) daemon.MuxOKResponse {
	return daemon.MuxOKResponse{
		OK:           r.OK,
		Message:      r.Message,
		WorkspaceRef: r.WorkspaceRef,
		TabRef:       r.TabRef,
		PaneRef:      r.PaneRef,
		PaneUID:      r.PaneUID,
		WorkspaceID:  r.WorkspaceID,
		PaneID:       r.PaneID,
		TabID:        r.TabID,
	}
}
