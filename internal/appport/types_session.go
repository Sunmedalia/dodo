package appport

import "time"

// MuxTerminalTabSpec captures one terminal sub-tab inside a persisted terminal pane.
type MuxTerminalTabSpec struct {
	Title       string `json:"title,omitempty"`
	CustomTitle bool   `json:"customTitle,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Active      bool   `json:"active,omitempty"`
}

// MuxLayoutNodeSpec describes one node in a persisted or apply-layout BSP tree.
type MuxLayoutNodeSpec struct {
	NodeID int                `json:"nodeId,omitempty"`
	PaneID int                `json:"paneId,omitempty"` // preserved stable numeric ID for session resurrection
	UID    string             `json:"uid,omitempty"`    // preserved opaque pane UID
	Axis   string             `json:"axis,omitempty"`   // "horizontal" | "vertical"
	Ratio  float64            `json:"ratio,omitempty"`
	Left   *MuxLayoutNodeSpec `json:"left,omitempty"`
	Right  *MuxLayoutNodeSpec `json:"right,omitempty"`
	// Leaf fields:
	Kind           string               `json:"kind,omitempty"` // "agent" | "terminal" | "files" | "diff" | "config" | "inbox" | "group" | "bot"
	GroupID        string               `json:"groupId,omitempty"`
	BotID          string               `json:"botId,omitempty"`
	Title          string               `json:"title,omitempty"`
	Dir            string               `json:"dir,omitempty"`
	TerminalCWD    string               `json:"terminalCWD,omitempty"`
	Terms          []MuxTerminalTabSpec `json:"terms,omitempty"`
	Cmd            string               `json:"cmd,omitempty"`
	AgentID        string               `json:"agentId,omitempty"`
	AgentSessionID string               `json:"agentSessionId,omitempty"`
	ProviderID     string               `json:"providerId,omitempty"`
	Model          string               `json:"model,omitempty"`
	Mode           string               `json:"mode,omitempty"`
	File           string               `json:"file,omitempty"`
	Focused        bool                 `json:"focused,omitempty"`
	Hidden         bool                 `json:"hidden,omitempty"`
}

// MuxHiddenPaneSpec captures one hidden keep-alive pane and its sibling restoration target.
type MuxHiddenPaneSpec struct {
	GroupManaged bool              `json:"groupManaged,omitempty"`
	Pane         MuxLayoutNodeSpec `json:"pane"`
	Siblings     []int             `json:"siblings,omitempty"` // references visible leaf NodeIDs
	Axis         string            `json:"axis,omitempty"`
	Ratio        float64           `json:"ratio,omitempty"`
	First        bool              `json:"first,omitempty"`
}

// MuxTabLayoutSpec captures one workspace tab's persisted BSP tree and hidden panes.
type MuxTabLayoutSpec struct {
	TabID       int                 `json:"tabId,omitempty"`
	UID         string              `json:"uid,omitempty"`
	Title       string              `json:"title,omitempty"`
	Active      bool                `json:"active,omitempty"`
	ZoomedNode  int                 `json:"zoomedNode,omitempty"`
	SyncInput   bool                `json:"syncInput,omitempty"`
	Layout      *MuxLayoutNodeSpec  `json:"layout"`
	HiddenPanes []MuxHiddenPaneSpec `json:"hiddenPanes,omitempty"`
}

// MuxLayoutSpec captures one workspace's tabs, worktree metadata, and layout schema.
type MuxLayoutSpec struct {
	Version     int                `json:"version"`
	WorkspaceID int                `json:"workspaceId,omitempty"`
	UID         string             `json:"uid,omitempty"`
	NextTabID   int                `json:"nextTabId,omitempty"`
	Workspace   string             `json:"workspace,omitempty"`
	Root        string             `json:"root,omitempty"`
	IsWorktree  bool               `json:"isWorktree,omitempty"`
	Worktree    string             `json:"worktree,omitempty"`
	BaseRef     string             `json:"baseRef,omitempty"`
	Tabs        []MuxTabLayoutSpec `json:"tabs"`
}

// WorkbenchSnapshot is the persisted multi-workspace session snapshot schema.
type WorkbenchSnapshot struct {
	Version         int             `json:"version"`
	SavedAt         time.Time       `json:"savedAt"`
	ProjectRoot     string          `json:"projectRoot"`
	ActiveWorkspace int             `json:"activeWorkspace"`
	NextWSID        int             `json:"nextWorkspaceId,omitempty"`
	NextPaneID      int             `json:"nextPaneId,omitempty"`
	SidebarOpen     *bool           `json:"sidebarOpen,omitempty"`
	SidebarWidth    int             `json:"sidebarWidth,omitempty"`
	Workspaces      []MuxLayoutSpec `json:"workspaces"`
}
