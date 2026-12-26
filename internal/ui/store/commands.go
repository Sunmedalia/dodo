package store

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

func ensureContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func unavailableLayoutResult(action string) ActionResultMsg {
	return ActionResultMsg{
		Action: action,
		Err:    appport.NewError(appport.CodeUnavailable, "layout command port unavailable"),
	}
}

func unavailableSurfaceResult(action string) ActionResultMsg {
	return ActionResultMsg{
		Action: action,
		Err:    appport.NewError(appport.CodeUnavailable, "workbench surface port unavailable"),
	}
}

// --- Pane & Layout Commands ---

// SplitPaneCmd splits an existing pane asynchronously via LayoutCommandPort.SplitPane.
func SplitPaneCmd(client appport.WorkbenchClient, req appport.SplitRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("split_pane")
		}
		pane, err := client.Layout.SplitPane(ensureContext(ctx), req)
		if err != nil {
			return ActionResultMsg{Action: "split_pane", Err: err}
		}
		notice := "Split pane"
		if pane.Kind != "" {
			notice = fmt.Sprintf("Split pane (%s)", pane.Kind)
		}
		return ActionResultMsg{
			Action:      "split_pane",
			Notice:      notice,
			WorkspaceID: pane.WorkspaceID,
			TabID:       pane.TabID,
			PaneUID:     pane.UID,
		}
	}
}

// ClosePaneCmd closes the targeted pane asynchronously via LayoutCommandPort.ClosePane.
func ClosePaneCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("close_pane")
		}
		if err := client.Layout.ClosePane(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "close_pane", Err: err}
		}
		return ActionResultMsg{Action: "close_pane", Notice: "Closed pane"}
	}
}

// FocusPaneCmd focuses the targeted pane on the server asynchronously via LayoutCommandPort.FocusPane.
func FocusPaneCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("focus_pane")
		}
		if err := client.Layout.FocusPane(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "focus_pane", Err: err}
		}
		return ActionResultMsg{Action: "focus_pane", PaneUID: target}
	}
}

// ResizePaneCmd resizes a split pane along a cardinal direction asynchronously.
func ResizePaneCmd(client appport.WorkbenchClient, req appport.ResizePaneRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("resize_pane")
		}
		if err := client.Layout.ResizePane(ensureContext(ctx), req); err != nil {
			return ActionResultMsg{Action: "resize_pane", Err: err}
		}
		return ActionResultMsg{Action: "resize_pane"}
	}
}

// SetSplitRatioCmd sets an exact BSP split divider ratio asynchronously via WorkbenchSurfacePort.
func SetSplitRatioCmd(client appport.WorkbenchClient, req appport.SetSplitRatioRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Surface == nil {
			return unavailableSurfaceResult("set_split_ratio")
		}
		if err := client.Surface.SetSplitRatio(ensureContext(ctx), req); err != nil {
			return ActionResultMsg{Action: "set_split_ratio", Err: err}
		}
		return ActionResultMsg{Action: "set_split_ratio"}
	}
}

// MoveTabCmd reorders a workspace tab to a new 0-based index via WorkbenchSurfacePort.
func MoveTabCmd(client appport.WorkbenchClient, req appport.MoveTabRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Surface == nil {
			return unavailableSurfaceResult("move_tab")
		}
		if err := client.Surface.MoveTab(ensureContext(ctx), req); err != nil {
			return ActionResultMsg{Action: "move_tab", Err: err}
		}
		return ActionResultMsg{Action: "move_tab"}
	}
}

// ZoomPaneCmd zooms, unzooms, or toggles zoom on target asynchronously.
// When mode is empty, "toggle" is used.
func ZoomPaneCmd(client appport.WorkbenchClient, target, mode string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("zoom_pane")
		}
		if strings.TrimSpace(mode) == "" {
			mode = "toggle"
		}
		res, err := client.Layout.ZoomPane(ensureContext(ctx), target, mode)
		if err != nil {
			return ActionResultMsg{Action: "zoom_pane", Err: err}
		}
		zoomed := res.Zoomed
		notice := "Pane unzoomed"
		if zoomed {
			notice = "Pane zoomed"
		}
		return ActionResultMsg{
			Action:      "zoom_pane",
			Notice:      notice,
			WorkspaceID: res.WorkspaceID,
			PaneUID:     target,
			Zoomed:      &zoomed,
		}
	}
}

// SwapPaneCmd swaps two panes in the active layout tree asynchronously.
func SwapPaneCmd(client appport.WorkbenchClient, source, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("swap_pane")
		}
		if err := client.Layout.SwapPane(ensureContext(ctx), source, target); err != nil {
			return ActionResultMsg{Action: "swap_pane", Err: err}
		}
		return ActionResultMsg{Action: "swap_pane", Notice: "Swapped panes"}
	}
}

// ApplyPresetCmd applies a named layout preset to a workspace tab asynchronously.
func ApplyPresetCmd(client appport.WorkbenchClient, workspace, tab, preset string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("apply_preset")
		}
		if err := client.Layout.ApplyLayoutPreset(ensureContext(ctx), workspace, tab, preset); err != nil {
			return ActionResultMsg{Action: "apply_preset", Err: err}
		}
		notice := "Applied layout preset"
		if preset != "" {
			notice = "Applied layout: " + preset
		}
		return ActionResultMsg{Action: "apply_preset", Notice: notice}
	}
}

// BalanceLayoutCmd equalizes split ratios across the targeted workspace/tab layout asynchronously.
func BalanceLayoutCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("balance_layout")
		}
		if err := client.Layout.BalanceLayout(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "balance_layout", Err: err}
		}
		return ActionResultMsg{Action: "balance_layout", Notice: "Layout balanced"}
	}
}

// HidePaneCmd collapses/hides a pane while keeping its process alive.
func HidePaneCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("hide_pane")
		}
		if err := client.Layout.HidePane(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "hide_pane", Err: err}
		}
		return ActionResultMsg{Action: "hide_pane", Notice: "Pane hidden (still running)"}
	}
}

// ShowPaneCmd restores a previously hidden/collapsed pane.
func ShowPaneCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("show_pane")
		}
		if err := client.Layout.ShowPane(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "show_pane", Err: err}
		}
		return ActionResultMsg{Action: "show_pane", PaneUID: target, Notice: "Restored hidden pane"}
	}
}

// RenamePaneCmd renames the targeted pane asynchronously.
func RenamePaneCmd(client appport.WorkbenchClient, target, title string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("rename_pane")
		}
		if err := client.Layout.RenamePane(ensureContext(ctx), target, title); err != nil {
			return ActionResultMsg{Action: "rename_pane", Err: err}
		}
		return ActionResultMsg{Action: "rename_pane", PaneUID: target, Notice: "Renamed pane"}
	}
}

// RespawnPaneCmd restarts an exited pane asynchronously.
func RespawnPaneCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("respawn_pane")
		}
		if err := client.Layout.RespawnPane(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "respawn_pane", Err: err}
		}
		return ActionResultMsg{Action: "respawn_pane", PaneUID: target, Notice: "Respawned pane"}
	}
}

// --- Workspace Commands ---

// NewWorkspaceCmd creates a new workspace asynchronously.
func NewWorkspaceCmd(client appport.WorkbenchClient, title string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("new_workspace")
		}
		ws, err := client.Layout.NewWorkspace(ensureContext(ctx), title)
		if err != nil {
			return ActionResultMsg{Action: "new_workspace", Err: err}
		}
		notice := "Created workspace"
		if ws.Title != "" {
			notice = "Created workspace " + ws.Title
		}
		return ActionResultMsg{
			Action:      "new_workspace",
			Notice:      notice,
			WorkspaceID: ws.ID,
			TabID:       ws.ActiveTabID,
			PaneUID:     ws.ActivePaneUID,
		}
	}
}

// SwitchWorkspaceCmd switches the server's active workspace asynchronously.
func SwitchWorkspaceCmd(client appport.WorkbenchClient, target string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("switch_workspace")
		}
		if err := client.Layout.SwitchWorkspace(ensureContext(ctx), target); err != nil {
			return ActionResultMsg{Action: "switch_workspace", Err: err}
		}
		return ActionResultMsg{Action: "switch_workspace", Notice: "Switched workspace"}
	}
}

// KillWorkspaceCmd terminates the targeted workspace asynchronously.
func KillWorkspaceCmd(client appport.WorkbenchClient, target string, removeWorktree bool) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("kill_workspace")
		}
		if err := client.Layout.KillWorkspace(ensureContext(ctx), target, removeWorktree); err != nil {
			return ActionResultMsg{Action: "kill_workspace", Err: err}
		}
		return ActionResultMsg{Action: "kill_workspace", Notice: "Closed workspace"}
	}
}

// RenameWorkspaceCmd renames the targeted workspace asynchronously.
func RenameWorkspaceCmd(client appport.WorkbenchClient, target, title string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("rename_workspace")
		}
		if err := client.Layout.RenameWorkspace(ensureContext(ctx), target, title); err != nil {
			return ActionResultMsg{Action: "rename_workspace", Err: err}
		}
		return ActionResultMsg{Action: "rename_workspace", Notice: "Renamed workspace"}
	}
}

// --- Tab Commands ---

// NewTabCmd creates a new tab in a workspace asynchronously.
func NewTabCmd(client appport.WorkbenchClient, req appport.NewTabRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("new_tab")
		}
		res, err := client.Layout.NewTab(ensureContext(ctx), req)
		if err != nil {
			return ActionResultMsg{Action: "new_tab", Err: err}
		}
		notice := "Opened tab"
		if res.Tab.Title != "" {
			notice = "Opened tab " + res.Tab.Title
		}
		return ActionResultMsg{
			Action:      "new_tab",
			Notice:      notice,
			WorkspaceID: res.Tab.WorkspaceID,
			TabID:       res.Tab.ID,
			PaneUID:     res.Pane.UID,
		}
	}
}

// SwitchTabCmd switches the active tab inside a workspace asynchronously.
func SwitchTabCmd(client appport.WorkbenchClient, workspace, tab string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("switch_tab")
		}
		res, err := client.Layout.SwitchTab(ensureContext(ctx), workspace, tab)
		if err != nil {
			return ActionResultMsg{Action: "switch_tab", Err: err}
		}
		return ActionResultMsg{
			Action:      "switch_tab",
			Notice:      "Switched tab",
			WorkspaceID: res.WorkspaceID,
			TabID:       res.TabID,
			PaneUID:     res.PaneUID,
		}
	}
}

// CloseTabCmd closes a tab inside a workspace asynchronously.
func CloseTabCmd(client appport.WorkbenchClient, workspace, tab string, force bool) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("close_tab")
		}
		res, err := client.Layout.CloseTab(ensureContext(ctx), workspace, tab, force)
		if err != nil {
			return ActionResultMsg{Action: "close_tab", Err: err}
		}
		return ActionResultMsg{
			Action:      "close_tab",
			Notice:      "Closed tab",
			WorkspaceID: res.WorkspaceID,
			TabID:       res.TabID,
			PaneUID:     res.PaneUID,
		}
	}
}

// RenameTabCmd renames a tab inside a workspace asynchronously.
func RenameTabCmd(client appport.WorkbenchClient, workspace, tab, title string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Layout == nil {
			return unavailableLayoutResult("rename_tab")
		}
		res, err := client.Layout.RenameTab(ensureContext(ctx), workspace, tab, title)
		if err != nil {
			return ActionResultMsg{Action: "rename_tab", Err: err}
		}
		return ActionResultMsg{
			Action:      "rename_tab",
			Notice:      "Renamed tab",
			WorkspaceID: res.WorkspaceID,
			TabID:       res.TabID,
		}
	}
}

// --- Surface Popup & SyncInput Commands ---

// TogglePopupCmd opens or toggles a floating popup pane via WorkbenchSurfacePort.
func TogglePopupCmd(client appport.WorkbenchClient, req appport.PopupRequest) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Surface == nil {
			return unavailableSurfaceResult("toggle_popup")
		}
		res, err := client.Surface.TogglePopup(ensureContext(ctx), req)
		if err != nil {
			return ActionResultMsg{Action: "toggle_popup", Err: err}
		}
		notice := "Popup hidden"
		if res.Visible {
			notice = "Popup opened"
		}
		paneUID := ""
		if res.Floating != nil {
			paneUID = res.Floating.PaneUID
		}
		resCopy := res
		return ActionResultMsg{
			Action:  "toggle_popup",
			Notice:  notice,
			PaneUID: paneUID,
			Popup:   &resCopy,
		}
	}
}

// ClosePopupCmd closes a workspace's floating popup pane via WorkbenchSurfacePort.
func ClosePopupCmd(client appport.WorkbenchClient, workspace string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Surface == nil {
			return unavailableSurfaceResult("close_popup")
		}
		if err := client.Surface.ClosePopup(ensureContext(ctx), workspace); err != nil {
			return ActionResultMsg{Action: "close_popup", Err: err}
		}
		return ActionResultMsg{Action: "close_popup", Notice: "Closed popup"}
	}
}

// ToggleSyncInputCmd toggles terminal input broadcasting across a tab's panes via WorkbenchSurfacePort.
func ToggleSyncInputCmd(client appport.WorkbenchClient, workspace, tab string) runtime.Cmd {
	return func(ctx context.Context) runtime.Msg {
		if client.Surface == nil {
			return unavailableSurfaceResult("toggle_sync_input")
		}
		enabled, err := client.Surface.ToggleSyncInput(ensureContext(ctx), workspace, tab)
		if err != nil {
			return ActionResultMsg{Action: "toggle_sync_input", Err: err}
		}
		notice := "Sync input disabled"
		if enabled {
			notice = "Sync input enabled"
		}
		return ActionResultMsg{
			Action:    "toggle_sync_input",
			Notice:    notice,
			SyncInput: &enabled,
		}
	}
}
