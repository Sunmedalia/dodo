package appport

// LayoutNodeSpec describes one node in a tab's pure BSP split layout tree.
// Leaf nodes carry PaneID > 0 (and PaneUID); internal nodes carry Axis, Ratio, Left, Right.
type LayoutNodeSpec struct {
	Axis    string          `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio   float64         `json:"ratio,omitempty"`
	PaneID  int             `json:"paneId,omitempty"`
	PaneUID string          `json:"paneUid,omitempty"`
	Left    *LayoutNodeSpec `json:"left,omitempty"`
	Right   *LayoutNodeSpec `json:"right,omitempty"`
}

// TabInfo describes one workspace tab and its live BSP split layout tree.
type TabInfo struct {
	ID           int             `json:"id"`
	WorkspaceID  int             `json:"workspaceId"`
	Index        int             `json:"index"`
	Ref          string          `json:"ref,omitempty"`
	UID          string          `json:"uid,omitempty"`
	Title        string          `json:"title"`
	Active       bool            `json:"active,omitempty"`
	ActivePaneID int             `json:"activePaneId,omitempty"`
	ZoomedPaneID int             `json:"zoomedPaneId,omitempty"`
	PaneCount    int             `json:"paneCount,omitempty"`
	HiddenCount  int             `json:"hiddenCount,omitempty"`
	SyncInput    bool            `json:"syncInput,omitempty"`
	Layout       *LayoutNodeSpec `json:"layout,omitempty"`
}

// NewTabRequest creates a new tab inside a workspace.
type NewTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"` // "agent" | "terminal" | "files" | "diff"
	Title     string `json:"title,omitempty"`
	Agent     string `json:"agent,omitempty"`
	Focus     *bool  `json:"focus,omitempty"`
}

// NewTabResult returns the newly created tab and its initial pane.
type NewTabResult struct {
	Tab  TabInfo  `json:"tab"`
	Pane PaneInfo `json:"pane"`
}

// ResizePaneRequest resizes a split pane along a cardinal direction.
type ResizePaneRequest struct {
	Target    string  `json:"target,omitempty"`
	Direction string  `json:"direction"` // "left" | "right" | "up" | "down"
	Step      float64 `json:"step,omitempty"`
}

// ZoomPaneResult reports the resulting zoom state of a pane.
type ZoomPaneResult struct {
	WorkspaceID  int  `json:"workspaceId"`
	PaneID       int  `json:"paneId"`
	Zoomed       bool `json:"zoomed"`
	ZoomedPaneID int  `json:"zoomedPaneId,omitempty"`
}

// TerminalSendRequest sends structured keys, literal text, or bracketed paste to a terminal pane.
type TerminalSendRequest struct {
	Target  string   `json:"target,omitempty"`
	Args    []string `json:"args,omitempty"`
	Literal bool     `json:"literal,omitempty"`
	Paste   bool     `json:"paste,omitempty"`
	Enter   bool     `json:"enter,omitempty"`
}

// TerminalFollowRequest subscribes to live terminal screen updates for a pane.
type TerminalFollowRequest struct {
	Target          string `json:"target"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	ANSI            bool   `json:"ansi,omitempty"`
	IncludeSnapshot bool   `json:"includeSnapshot,omitempty"`
}

// AgentCapabilities describes honest backend capabilities for a target agent pane.
type AgentCapabilities struct {
	Name                    string `json:"name"`
	Kind                    string `json:"kind"` // "native" | "external_cli" | "mock"
	SupportsResume          bool   `json:"supportsResume"`
	SupportsApproval        bool   `json:"supportsApproval"`
	SupportsRewind          bool   `json:"supportsRewind"`
	SupportsCompact         bool   `json:"supportsCompact"`
	SupportsGoal            bool   `json:"supportsGoal"`
	SupportsLoop            bool   `json:"supportsLoop"`
	SupportsStreamingEvents bool   `json:"supportsStreamingEvents"`
	HostInbox               bool   `json:"hostInbox"`
	HostGroup               bool   `json:"hostGroup"`
	HostOrchestration       bool   `json:"hostOrchestration"`
}

// AgentSessionSummary describes a persisted Agent conversation that can be resumed.
type AgentSessionSummary struct {
	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	ProviderID   string `json:"providerId,omitempty"`
	Model        string `json:"model,omitempty"`
	MessageCount int    `json:"messageCount,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

// RewindPointInfo describes one rewindable turn/checkpoint in an Agent session.
type RewindPointInfo struct {
	ID           string   `json:"id"`
	CheckpointID string   `json:"checkpointId,omitempty"`
	BeforeNodeID string   `json:"beforeNodeId,omitempty"`
	Prompt       string   `json:"prompt,omitempty"`
	CreatedAt    string   `json:"createdAt,omitempty"`
	FilesCount   int      `json:"filesCount,omitempty"`
	Files        []string `json:"files,omitempty"`
}
