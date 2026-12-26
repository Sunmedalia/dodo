package appport

import (
	"context"
	"time"
)

// Terminal cell style attribute bitmask shared across local and remote TerminalFrame streams.
const (
	TermAttrBold uint16 = 1 << iota
	TermAttrDim
	TermAttrItalic
	TermAttrUnderline
	TermAttrBlink
	TermAttrReverse
	TermAttrStrike
	TermAttrCurlyUnderline
	TermAttrDoubleUnderline
	TermAttrDottedUnderline
	TermAttrDashedUnderline
	TermAttrConceal
)

// Terminal color encoding tags for uint32 FG/BG fields on TerminalRun.
// 0 means terminal default color.
const (
	TermColorDefault   uint32 = 0
	TermColorIndexed   uint32 = 0x01000000 // low 8 bits = palette index 0..255
	TermColorTrueColor uint32 = 0x02000000 // low 24 bits = 0xRRGGBB
	TermColorTagMask   uint32 = 0xFF000000
	TermColorValueMask uint32 = 0x00FFFFFF
)

// TerminalRun represents a contiguous run of cells sharing identical visual style.
type TerminalRun struct {
	Text   string `json:"t"`
	FG     uint32 `json:"fg,omitempty"`
	BG     uint32 `json:"bg,omitempty"`
	Attrs  uint16 `json:"a,omitempty"`
	URL    string `json:"u,omitempty"`
	LinkID string `json:"lid,omitempty"`
}

// TerminalDirtyRow encodes one 0-based viewport row in a TerminalFrame.
type TerminalDirtyRow struct {
	Y    int           `json:"y"`
	Runs []TerminalRun `json:"r,omitempty"`
}

// TerminalModes reports interactive terminal mode flags required for faithful client input routing.
type TerminalModes struct {
	AltScreen      bool   `json:"alt,omitempty"`
	BracketedPaste bool   `json:"bp,omitempty"`
	MouseMode      uint8  `json:"mm,omitempty"` // 0=none, 1=click, 2=drag, 3=any
	MouseSGR       bool   `json:"ms,omitempty"`
	FocusEvents    bool   `json:"fe,omitempty"`
	CursorHidden   bool   `json:"ch,omitempty"`
	CursorShape    uint8  `json:"cs,omitempty"` // 0=block, 1=underline, 2=bar
	CursorBlink    bool   `json:"cb,omitempty"`
	CursorColor    uint32 `json:"cc,omitempty"`
}

// TerminalFrame is a 60fps coalesced terminal viewport frame (Full=true on initial/resync,
// incremental DirtyRows thereafter).
type TerminalFrame struct {
	PaneUID        string             `json:"paneUid"`
	TabID          int                `json:"tabId,omitempty"`
	FeedSeq        uint64             `json:"seq"`
	Width          int                `json:"w"`
	Height         int                `json:"h"`
	Full           bool               `json:"full,omitempty"`
	Rows           []TerminalDirtyRow `json:"rows,omitempty"`
	CursorX        int                `json:"cx"`
	CursorY        int                `json:"cy"`
	ScrollbackLen  int                `json:"sb,omitempty"`
	Title          string             `json:"title,omitempty"`
	Exited         bool               `json:"exited,omitempty"`
	ExitCode       int                `json:"exitCode,omitempty"`
	ExitErr        string             `json:"exitErr,omitempty"`
	Modes          TerminalModes      `json:"modes,omitempty"`
	ClipboardOSC52 string             `json:"osc52,omitempty"`
	NotifyTitle    string             `json:"nt,omitempty"`
	NotifyBody     string             `json:"nb,omitempty"`
	ProgressState  uint8              `json:"ps,omitempty"`
	ProgressValue  int                `json:"pv,omitempty"`
	ResyncRequired bool               `json:"resyncRequired,omitempty"`
	ResyncReason   string             `json:"resyncReason,omitempty"`
}

// TerminalStreamRequest configures a live 60fps TerminalFrame subscription.
type TerminalStreamRequest struct {
	Target   string `json:"target"`
	ClientID string `json:"clientId,omitempty"`
	Width    int    `json:"w,omitempty"`
	Height   int    `json:"h,omitempty"`
	MaxFPS   int    `json:"maxFps,omitempty"` // defaults to 60 when <= 0
}

// TerminalScrollbackRequest fetches a styled range of scrollback/viewport rows for Copy Mode & Quick Hints.
type TerminalScrollbackRequest struct {
	Target string `json:"target"`
	Offset int    `json:"offset"` // 0 = top of scrollback buffer; negative counts from bottom
	Limit  int    `json:"limit"`  // max rows to return
}

// TerminalScrollbackPage returns styled rows and geometry metadata for client Copy Mode & scrolling.
type TerminalScrollbackPage struct {
	PaneUID       string             `json:"paneUid"`
	Width         int                `json:"w"`
	Height        int                `json:"h"`
	ScrollbackLen int                `json:"sb"`
	TotalRows     int                `json:"totalRows"`
	StartRow      int                `json:"startRow"`
	CWD           string             `json:"cwd,omitempty"`
	Rows          []TerminalDirtyRow `json:"rows,omitempty"`
	PromptRows    []int              `json:"promptRows,omitempty"`
}

// TerminalMouseRequest forwards a structured mouse action into a DEC-mouse-enabled terminal pane.
type TerminalMouseRequest struct {
	Target string `json:"target"`
	Kind   string `json:"kind"` // "press" | "release" | "move" | "wheel_up" | "wheel_down"
	Button int    `json:"button,omitempty"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Shift  bool   `json:"shift,omitempty"`
	Alt    bool   `json:"alt,omitempty"`
	Ctrl   bool   `json:"ctrl,omitempty"`
}

// TerminalTabInfo describes one live terminal sub-tab inside a terminal pane.
type TerminalTabInfo struct {
	ID          int    `json:"id"`
	Index       int    `json:"index"`
	Title       string `json:"title"`
	CustomTitle bool   `json:"customTitle,omitempty"`
	Active      bool   `json:"active,omitempty"`
	Exited      bool   `json:"exited,omitempty"`
	ExitCode    int    `json:"exitCode,omitempty"`
	UnreadAlert bool   `json:"unreadAlert,omitempty"`
}

// TerminalStreamPort provides 60fps dirty-row terminal streaming, on-demand scrollback,
// mouse/focus forwarding, and terminal sub-tab lifecycle control.
type TerminalStreamPort interface {
	StreamTerminal(ctx context.Context, req TerminalStreamRequest) (<-chan TerminalFrame, func(), error)
	FetchTerminalScrollback(ctx context.Context, req TerminalScrollbackRequest) (TerminalScrollbackPage, error)
	SendTerminalMouse(ctx context.Context, req TerminalMouseRequest) error
	SendTerminalFocus(ctx context.Context, target string, focused bool) error
	ListTerminalTabs(ctx context.Context, target string) ([]TerminalTabInfo, error)
	NewTerminalTab(ctx context.Context, target, title string) (TerminalTabInfo, error)
	SwitchTerminalTab(ctx context.Context, target string, tabIndex int) error
	CloseTerminalTab(ctx context.Context, target string, tabIndex int) error
	RestartTerminalTab(ctx context.Context, target string) error
}

// AgentMetaDelta updates lightweight Agent header/turn telemetry without resending transcript items.
type AgentMetaDelta struct {
	State                 string          `json:"state,omitempty"`
	TurnActive            bool            `json:"turnActive,omitempty"`
	LastError             string          `json:"lastError,omitempty"`
	IsNative              bool            `json:"isNative,omitempty"`
	ProviderID            string          `json:"providerId,omitempty"`
	Model                 string          `json:"model,omitempty"`
	Mode                  string          `json:"mode,omitempty"`
	ReasoningEffort       *string         `json:"reasoningEffort,omitempty"`
	InputTokens           int             `json:"inputTokens,omitempty"`
	OutputTokens          int             `json:"outputTokens,omitempty"`
	LastPromptTokens      int             `json:"lastPromptTokens,omitempty"`
	ContextWindow         int             `json:"contextWindow,omitempty"`
	FallbackWindow        int             `json:"fallbackWindow,omitempty"`
	PromptEstimated       bool            `json:"promptEstimated,omitempty"`
	LastCacheRead         int             `json:"lastCacheRead,omitempty"`
	HasPricing            bool            `json:"hasPricing,omitempty"`
	CostUSD               float64         `json:"costUsd,omitempty"`
	OutputTokensPerSecond float64         `json:"outputTokensPerSecond,omitempty"`
	SpeedEstimated        bool            `json:"speedEstimated,omitempty"`
	TurnStartedAt         *time.Time      `json:"turnStartedAt,omitempty"`
	ThinkingDisplay       string          `json:"thinkingDisplay,omitempty"`
	Verification          *string         `json:"verification,omitempty"`
	Draft                 *string         `json:"draft,omitempty"`
	Queued                []string        `json:"queued,omitempty"`
	HasQueued             bool            `json:"hasQueued,omitempty"`
	Plan                  []PlanEntryInfo `json:"plan,omitempty"`
	HasPlan               bool            `json:"hasPlan,omitempty"`
	Goal                  *GoalModeInfo   `json:"goal,omitempty"`
	HasGoal               bool            `json:"hasGoal,omitempty"`
	Loop                  *LoopModeInfo   `json:"loop,omitempty"`
	HasLoop               bool            `json:"hasLoop,omitempty"`
}

// AgentStreamEvent carries either a full initial/resync Agent snapshot or an incremental delta.
type AgentStreamEvent struct {
	PaneUID        string                   `json:"paneUid"`
	Revision       uint64                   `json:"rev"`
	Kind           string                   `json:"kind"` // "snapshot" | "delta" | "item" | "permissions" | "meta" | "resync_required"
	Snapshot       *AgentTranscriptSnapshot `json:"snapshot,omitempty"`
	ItemID         string                   `json:"itemId,omitempty"`
	ItemKind       string                   `json:"itemKind,omitempty"`
	AppendText     string                   `json:"appendText,omitempty"`
	Item           *TranscriptItem          `json:"item,omitempty"`
	Permissions    []PermissionItem         `json:"permissions,omitempty"`
	Meta           *AgentMetaDelta          `json:"meta,omitempty"`
	ResyncRequired bool                     `json:"resyncRequired,omitempty"`
	ResyncReason   string                   `json:"resyncReason,omitempty"`
}

// AgentStreamPort subscribes to real-time incremental Agent transcript and status updates.
type AgentStreamPort interface {
	StreamAgent(ctx context.Context, target string, sinceRevision uint64) (<-chan AgentStreamEvent, func(), error)
}

// FloatingPaneInfo summarizes an active floating popup pane attached to a workspace.
type FloatingPaneInfo struct {
	PaneID  int    `json:"paneId"`
	PaneUID string `json:"paneUid,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	Visible bool   `json:"visible"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
}

// SetSplitRatioRequest sets an exact split ratio (clamped to [0.15, 0.85]) for the BSP
// divider separating LeftPaneUID/RightPaneUID (or Target pane along Axis).
type SetSplitRatioRequest struct {
	Workspace   string  `json:"workspace,omitempty"`
	Tab         string  `json:"tab,omitempty"`
	Target      string  `json:"target,omitempty"` // leaf pane UID/ref whose ancestor split on Axis is adjusted
	Axis        string  `json:"axis,omitempty"`   // "horizontal" | "vertical"
	Ratio       float64 `json:"ratio"`
	LeftPaneID  int     `json:"leftPaneId,omitempty"`
	RightPaneID int     `json:"rightPaneId,omitempty"`
}

// PopupRequest opens or toggles a floating popup pane inside a workspace.
type PopupRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	Cmd         string `json:"cmd,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Title       string `json:"title,omitempty"`
	WidthPct    int    `json:"widthPct,omitempty"`
	HeightPct   int    `json:"heightPct,omitempty"`
	Toggle      bool   `json:"toggle,omitempty"`
	CloseOnExit *bool  `json:"closeOnExit,omitempty"`
}

// PopupResult reports the resulting floating popup pane state.
type PopupResult struct {
	OK       bool              `json:"ok"`
	Visible  bool              `json:"visible"`
	Floating *FloatingPaneInfo `json:"floating,omitempty"`
}

// MoveTabRequest reorders TabID inside Workspace/WorkspaceID to 0-based NewIndex.
type MoveTabRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	TabID       int    `json:"tabId"`
	NewIndex    int    `json:"newIndex"`
}

// WorkbenchSurfacePort controls interactive workbench surface elements beyond standard BSP pane commands:
// smooth divider ratio dragging, tab reordering, floating popup panes, and tab terminal input broadcasting.
type WorkbenchSurfacePort interface {
	SetSplitRatio(ctx context.Context, req SetSplitRatioRequest) error
	MoveTab(ctx context.Context, req MoveTabRequest) error
	TogglePopup(ctx context.Context, req PopupRequest) (PopupResult, error)
	ClosePopup(ctx context.Context, workspace string) error
	ToggleSyncInput(ctx context.Context, workspace, tab string) (bool, error)
}
