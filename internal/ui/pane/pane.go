package pane

import (
	"dodo/internal/appport"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
)

// Hint represents a short keybinding hint shown in the workbench StatusBar
// when the pane is focused.
type Hint struct {
	Key   string
	Label string
}

// StatusIndicator describes a compact status light and optional short state
// label surfaced in the workbench multi-pane header bar. When Label is empty
// (e.g. idle/ready), only the colored indicator glyph is shown.
type StatusIndicator struct {
	Glyph string
	Label string
	Tone  string // "success" | "info" | "warning" | "error" | ""
}

// StatusIndicatorProvider is an optional interface implemented by panes that
// expose a live status indicator light for the workbench pane header bar.
type StatusIndicatorProvider interface {
	StatusIndicator() StatusIndicator
}

// WorkspaceChoice describes a lightweight workspace entry surfaced in pane-local
// launchers such as Agent Welcome recent workspaces.
type WorkspaceChoice struct {
	ID    int
	Ref   string
	Title string
}

// HostAction requests a workbench shell action from inside a pane (launching a
// new tab or hooked external CLI, creating/switching workspaces, opening modals).
type HostAction struct {
	Kind        string // "new_tab" | "launch_cli" | "new_workspace" | "switch_workspace" | "open_palette" | "open_worktrees" | "open_settings" | "open_group"
	Target      string // pane kind, external CLI agent ID, or settings section
	Title       string // optional display title
	WorkspaceID int    // optional numeric workspace ID
}

// Context carries immutable frame-scoped pane metadata and host callbacks
// passed into every Update/View call on a pane.Model.
type Context struct {
	PaneID      int
	PaneUID     string
	PaneRef     string
	WorkspaceID int
	Title       string
	Focused     bool
	Zoomed      bool
	MultiPane   bool // true when rendered inside a multi-pane split with a shell pane header bar
	Width       int
	Height      int
	HoverX      int
	HoverY      int
	HasHover    bool
	ASCII       bool
	UserName    string
	Theme       theme.Theme
	// CopyText copies text to the host clipboard (OSC 52 + OS clipboard) and
	// surfaces a short toast notice via the workbench shell.
	CopyText func(text string)
	// Notify surfaces a transient toast notice via the workbench shell.
	Notify func(kind, text string)
	// OpenFile optionally asks the workbench shell to open or focus a file path
	// in the Files pane (e.g. from Agent tool cards or Terminal Quick Hints).
	OpenFile func(path string, line int)
	// OpenURL optionally asks the workbench shell to open an external HTTP(S)
	// URL in the host browser, falling back to clipboard copy on failure.
	OpenURL func(url string)
	// SendToAgent optionally asks the workbench shell to insert a text snippet
	// or @file:L1-L2 reference into the active workspace's Agent composer.
	SendToAgent func(text string)
	// ClosePane optionally asks the workbench shell to close this pane (e.g.
	// when dismissing an exited terminal pane with Esc/q).
	ClosePane func()
	// FocusPane optionally asks the workbench shell to focus another pane by
	// UID or ref (e.g. from Inbox sender jump or Group member jump).
	FocusPane func(target string)
	// HasPane optionally reports whether a target pane UID, ref, or p<id>
	// currently exists in the workbench snapshot.
	HasPane func(target string) bool
	// ApplyTheme optionally asks the workbench shell to apply a named theme
	// live across the workbench (e.g. from Settings or Agent /theme <name>).
	ApplyTheme func(name string)
	// PreviewTheme optionally asks the workbench shell to preview a named
	// theme without persisting it to disk.
	PreviewTheme func(name string)
	// RestoreThemePreview cancels any active live theme preview and restores
	// the persisted workbench theme.
	RestoreThemePreview func()
	// OpenThemePicker asks the workbench shell to open the interactive Theme
	// Picker modal (e.g. from Agent /theme).
	OpenThemePicker func()
	// OpenInbox asks the workbench shell to open Inbox (or quick-send when
	// body is non-empty, e.g. from Agent /inbox [@target] <msg>).
	OpenInbox func(to, body string)
	// RecentWorkspaces lists MRU workspaces for lightweight pane launchers.
	RecentWorkspaces []WorkspaceChoice
	// HostAction asks the workbench shell to perform a shell-level action.
	HostAction func(HostAction)
}

// InsertTextMsg asks a pane (such as an Agent composer) to insert text into
// its input buffer and focus the composer.
type InsertTextMsg struct {
	PaneUID string
	Text    string
}

// FocusActionMsg is a pane-level control message dispatched by the workbench
// shell in response to Ctrl+B prefix actions (e.g., enter Copy Mode, open
// in-pane search, trigger Quick Hints, or toggle diff mode).
type FocusActionMsg struct {
	PaneUID string
	Action  string // "copy_mode" | "search" | "quick_hints" | "new_term_tab" | "next_term_tab" | "prev_term_tab" | "close_term_tab" | "restart_term_tab" | "toggle_diff_mode" | "focus_composer" | "literal_ctrl_b"
}

// Model is the uniform MVU contract implemented by every vertical pane package
// under internal/ui/panes/*. Sibling panes never import one another; the
// workbench shell composes them strictly through this interface.
type Model interface {
	Kind() string
	PaneUID() string
	Title() string
	Badge() string
	Update(msg runtime.Msg, ctx Context) runtime.Cmd
	View(canvas *render.Canvas, hits *render.HitMap, ctx Context)
	// AcceptsRawKeys reports whether the pane wants raw keystrokes (such as
	// Ctrl+C, Esc, vim keys, or typing in a terminal/composer) passed directly
	// through while focused. Only the workbench Ctrl+B prefix intercepts keys
	// when AcceptsRawKeys returns true.
	AcceptsRawKeys() bool
	// FooterHints returns concise contextual key hints for the StatusBar.
	FooterHints() []Hint
}

// Factory constructs a pane.Model for a given pane kind and UID backed by
// the narrow sub-ports inside client.
type Factory func(kind, paneUID string, workspaceID int, client appport.WorkbenchClient) Model
