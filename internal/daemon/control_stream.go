package daemon

import "dodo/internal/appport"

// Streaming subscribe kinds extending MuxSubscribeRequest.Kind beyond "events" and "follow".
const (
	SubscribeKindEvents   = "events"
	SubscribeKindFollow   = "follow"
	SubscribeKindTerminal = "terminal"
	SubscribeKindAgent    = "agent"
)

// Control actions backing TerminalStreamPort and WorkbenchSurfacePort over the daemon RPC channel.
const (
	ActionMuxTermScrollback = "mux.term_scrollback"
	ActionMuxTermMouse      = "mux.term_mouse"
	ActionMuxTermFocus      = "mux.term_focus"
	ActionMuxTermTabs       = "mux.term_tabs"
	ActionMuxTermNewTab     = "mux.term_new_tab"
	ActionMuxTermSwitchTab  = "mux.term_switch_tab"
	ActionMuxTermCloseTab   = "mux.term_close_tab"
	ActionMuxTermRestartTab = "mux.term_restart_tab"
	ActionMuxSetSplitRatio  = "mux.set_split_ratio"
	ActionMuxMoveTab        = "mux.move_tab"
	ActionMuxMovePaneRoot   = "mux.move_pane_root"
	ActionMuxMergeTab       = "mux.merge_tab"
)

// Wire DTO aliases backed directly by pure-stdlib internal/appport types (zero duplication).
type (
	MuxTerminalFrame             = appport.TerminalFrame
	MuxTerminalScrollbackRequest = appport.TerminalScrollbackRequest
	MuxTerminalScrollbackPage    = appport.TerminalScrollbackPage
	MuxTerminalMouseRequest      = appport.TerminalMouseRequest
	MuxTerminalTabInfo           = appport.TerminalTabInfo
	MuxAgentStreamEvent          = appport.AgentStreamEvent
	MuxSetSplitRatioRequest      = appport.SetSplitRatioRequest
	MuxMoveTabRequest            = appport.MoveTabRequest
	MuxRootSplitMoveRequest      = appport.RootSplitMoveRequest
	MuxMergeTabRequest           = appport.MergeTabRequest
	MuxFloatingPaneInfo          = appport.FloatingPaneInfo
	MuxPopupResult               = appport.PopupResult
)

// MuxTerminalFocusRequest delivers DEC ?1004 focus/blur notifications to a terminal pane.
type MuxTerminalFocusRequest struct {
	Target  string `json:"target"`
	Focused bool   `json:"focused"`
}

// MuxTerminalTabsRequest queries or mutates terminal sub-tabs inside a terminal pane.
type MuxTerminalTabsRequest struct {
	Target   string `json:"target"`
	Title    string `json:"title,omitempty"`
	TabIndex int    `json:"tabIndex,omitempty"`
}

// MuxTerminalTabsResponse returns the list of terminal sub-tabs for a pane.
type MuxTerminalTabsResponse struct {
	Tabs []appport.TerminalTabInfo `json:"tabs"`
}

// MuxTerminalNewTabResponse returns the newly created terminal sub-tab.
type MuxTerminalNewTabResponse struct {
	Tab appport.TerminalTabInfo `json:"tab"`
}
