package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

func TestRPCClientStreamAndSurfacePortsPopulated(t *testing.T) {
	t.Parallel()
	wb := client.NewRPCClient("inmem", client.Options{})
	if !wb.Complete() {
		t.Fatalf("NewRPCClient must be Complete(), missing: %v", wb.MissingPorts())
	}
	if wb.TerminalStream == nil {
		t.Fatal("NewRPCClient must populate TerminalStream")
	}
	if wb.AgentStream == nil {
		t.Fatal("NewRPCClient must populate AgentStream")
	}
	if wb.Surface == nil {
		t.Fatal("NewRPCClient must populate Surface")
	}
	v := reflect.ValueOf(wb)
	vt := v.Type()
	for i := 0; i < vt.NumField(); i++ {
		if v.Field(i).IsNil() {
			t.Fatalf("NewRPCClient left WorkbenchClient.%s nil", vt.Field(i).Name)
		}
	}
}

func TestRPCClientTerminalStreamControlMethodsWireFidelity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	returnNilSlices := false
	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, _ json.RawMessage) (any, error) {
			switch action {
			case daemon.ActionMuxTermScrollback:
				if returnNilSlices {
					return daemon.MuxTerminalScrollbackPage{
						PaneUID: "pn_1", Width: 80, Height: 24, ScrollbackLen: 0, TotalRows: 24, StartRow: 0, Rows: nil,
					}, nil
				}
				return daemon.MuxTerminalScrollbackPage{
					PaneUID:       "pn_1",
					Width:         120,
					Height:        40,
					ScrollbackLen: 500,
					TotalRows:     540,
					StartRow:      100,
					CWD:           "/repo/work",
					Rows: []appport.TerminalDirtyRow{
						{
							Y: 0,
							Runs: []appport.TerminalRun{
								{
									Text:  "PASS",
									FG:    appport.TermColorTrueColor | 0x00FF00,
									BG:    appport.TermColorIndexed | 235,
									Attrs: appport.TermAttrBold | appport.TermAttrUnderline,
									URL:   "https://example.test/log",
								},
							},
						},
					},
				}, nil
			case daemon.ActionMuxTermTabs:
				if returnNilSlices {
					return daemon.MuxTerminalTabsResponse{Tabs: nil}, nil
				}
				return daemon.MuxTerminalTabsResponse{
					Tabs: []appport.TerminalTabInfo{
						{ID: 1, Index: 0, Title: "zsh", Active: true},
						{ID: 2, Index: 1, Title: "logs", CustomTitle: true, Exited: true, ExitCode: 130, UnreadAlert: true},
					},
				}, nil
			case daemon.ActionMuxTermNewTab:
				return daemon.MuxTerminalNewTabResponse{
					Tab: appport.TerminalTabInfo{ID: 3, Index: 2, Title: "build", CustomTitle: true, Active: true},
				}, nil
			case daemon.ActionMuxTermMouse,
				daemon.ActionMuxTermFocus,
				daemon.ActionMuxTermSwitchTab,
				daemon.ActionMuxTermCloseTab,
				daemon.ActionMuxTermRestartTab:
				return daemon.MuxOKResponse{OK: true}, nil
			default:
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected action " + action}
			}
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{ClientID: "stream-test", Control: ft.control})

	// 1. FetchTerminalScrollback
	page, err := wb.TerminalStream.FetchTerminalScrollback(ctx, appport.TerminalScrollbackRequest{
		Target: "pn_1",
		Offset: -50,
		Limit:  40,
	})
	if err != nil {
		t.Fatalf("FetchTerminalScrollback: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermScrollback {
		t.Fatalf("FetchTerminalScrollback action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermScrollback)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["offset"] != float64(-50) || m["limit"] != float64(40) {
		t.Fatalf("FetchTerminalScrollback req payload = %v", m)
	}
	if page.PaneUID != "pn_1" || page.Width != 120 || page.Height != 40 || page.ScrollbackLen != 500 ||
		page.TotalRows != 540 || page.StartRow != 100 || page.CWD != "/repo/work" ||
		len(page.Rows) != 1 || len(page.Rows[0].Runs) != 1 ||
		page.Rows[0].Runs[0].Text != "PASS" ||
		page.Rows[0].Runs[0].FG != (appport.TermColorTrueColor|0x00FF00) ||
		page.Rows[0].Runs[0].BG != (appport.TermColorIndexed|235) ||
		page.Rows[0].Runs[0].Attrs != (appport.TermAttrBold|appport.TermAttrUnderline) ||
		page.Rows[0].Runs[0].URL != "https://example.test/log" {
		t.Fatalf("FetchTerminalScrollback decoded mismatch: %+v", page)
	}

	returnNilSlices = true
	emptyPage, err := wb.TerminalStream.FetchTerminalScrollback(ctx, appport.TerminalScrollbackRequest{Target: "pn_1"})
	if err != nil || emptyPage.Rows == nil || len(emptyPage.Rows) != 0 {
		t.Fatalf("FetchTerminalScrollback nil-slice normalization: page=%+v err=%v", emptyPage, err)
	}
	returnNilSlices = false

	// 2. SendTerminalMouse
	if err := wb.TerminalStream.SendTerminalMouse(ctx, appport.TerminalMouseRequest{
		Target: "pn_1",
		Kind:   "press",
		Button: 1,
		X:      14,
		Y:      7,
		Shift:  true,
		Alt:    false,
		Ctrl:   true,
	}); err != nil {
		t.Fatalf("SendTerminalMouse: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermMouse {
		t.Fatalf("SendTerminalMouse action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermMouse)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["kind"] != "press" ||
		m["button"] != float64(1) || m["x"] != float64(14) || m["y"] != float64(7) ||
		m["shift"] != true || m["ctrl"] != true || m["alt"] != nil {
		t.Fatalf("SendTerminalMouse req payload = %v", m)
	}

	// 3. SendTerminalFocus (focused=true & focused=false)
	if err := wb.TerminalStream.SendTerminalFocus(ctx, "pn_1", true); err != nil {
		t.Fatalf("SendTerminalFocus(true): %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermFocus {
		t.Fatalf("SendTerminalFocus action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermFocus)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["focused"] != true {
		t.Fatalf("SendTerminalFocus(true) req payload = %v", m)
	}
	if err := wb.TerminalStream.SendTerminalFocus(ctx, "pn_1", false); err != nil {
		t.Fatalf("SendTerminalFocus(false): %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["focused"] != false {
		t.Fatalf("SendTerminalFocus(false) req payload = %v", m)
	}

	// 4. ListTerminalTabs
	tabs, err := wb.TerminalStream.ListTerminalTabs(ctx, "pn_1")
	if err != nil {
		t.Fatalf("ListTerminalTabs: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermTabs {
		t.Fatalf("ListTerminalTabs action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermTabs)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" {
		t.Fatalf("ListTerminalTabs req payload = %v", m)
	}
	if len(tabs) != 2 || tabs[0].Title != "zsh" || !tabs[0].Active ||
		tabs[1].ID != 2 || !tabs[1].CustomTitle || !tabs[1].Exited || tabs[1].ExitCode != 130 || !tabs[1].UnreadAlert {
		t.Fatalf("ListTerminalTabs decoded mismatch: %+v", tabs)
	}

	returnNilSlices = true
	emptyTabs, err := wb.TerminalStream.ListTerminalTabs(ctx, "pn_1")
	if err != nil || emptyTabs == nil || len(emptyTabs) != 0 {
		t.Fatalf("ListTerminalTabs nil-slice normalization: tabs=%v err=%v", emptyTabs, err)
	}
	returnNilSlices = false

	// 5. NewTerminalTab
	newTab, err := wb.TerminalStream.NewTerminalTab(ctx, "pn_1", "build")
	if err != nil {
		t.Fatalf("NewTerminalTab: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermNewTab {
		t.Fatalf("NewTerminalTab action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermNewTab)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["title"] != "build" {
		t.Fatalf("NewTerminalTab req payload = %v", m)
	}
	if newTab.ID != 3 || newTab.Index != 2 || newTab.Title != "build" || !newTab.CustomTitle || !newTab.Active {
		t.Fatalf("NewTerminalTab decoded mismatch: %+v", newTab)
	}

	// 6. SwitchTerminalTab
	if err := wb.TerminalStream.SwitchTerminalTab(ctx, "pn_1", 2); err != nil {
		t.Fatalf("SwitchTerminalTab: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermSwitchTab {
		t.Fatalf("SwitchTerminalTab action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermSwitchTab)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["tabIndex"] != float64(2) {
		t.Fatalf("SwitchTerminalTab req payload = %v", m)
	}

	// 7. CloseTerminalTab
	if err := wb.TerminalStream.CloseTerminalTab(ctx, "pn_1", 1); err != nil {
		t.Fatalf("CloseTerminalTab: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermCloseTab {
		t.Fatalf("CloseTerminalTab action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermCloseTab)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" || m["tabIndex"] != float64(1) {
		t.Fatalf("CloseTerminalTab req payload = %v", m)
	}

	// 8. RestartTerminalTab
	if err := wb.TerminalStream.RestartTerminalTab(ctx, "pn_1"); err != nil {
		t.Fatalf("RestartTerminalTab: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxTermRestartTab {
		t.Fatalf("RestartTerminalTab action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxTermRestartTab)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "pn_1" {
		t.Fatalf("RestartTerminalTab req payload = %v", m)
	}
}

func TestRPCClientWorkbenchSurfacePortWireFidelity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	popupMode := "mux_popup_result"
	syncState := true

	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, reqRaw json.RawMessage) (any, error) {
			switch action {
			case daemon.ActionMuxSetSplitRatio:
				return daemon.MuxOKResponse{OK: true}, nil
			case daemon.ActionMuxPopup:
				var req daemon.MuxPopupRequest
				_ = json.Unmarshal(reqRaw, &req)
				if req.Close {
					return daemon.MuxPopupResult{OK: true, Visible: false}, nil
				}
				switch popupMode {
				case "mux_popup_result":
					return daemon.MuxPopupResult{
						OK:      true,
						Visible: true,
						Floating: &daemon.MuxFloatingPaneInfo{
							PaneID:  19,
							PaneUID: "pn_float",
							Kind:    "terminal",
							Title:   "scratchpad",
							Visible: true,
							Width:   96,
							Height:  28,
						},
					}, nil
				case "legacy_popup_response":
					return daemon.MuxPopupResponse{
						OK:          true,
						WorkspaceID: 2,
						Visible:     true,
						Pane: &daemon.MuxPaneInfo{
							PaneID: 21,
							UID:    "pn_legacy",
							Kind:   "terminal",
							Title:  "lazygit",
							Width:  100,
							Height: 30,
						},
					}, nil
				default:
					return daemon.MuxPopupResult{OK: true, Visible: false}, nil
				}
			case daemon.ActionMuxSyncInput:
				return daemon.MuxSyncInputResponse{
					OK:          true,
					WorkspaceID: 1,
					TabID:       2,
					SyncInput:   syncState,
				}, nil
			default:
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected action " + action}
			}
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{ClientID: "surface-test", Control: ft.control})

	// 1. SetSplitRatio
	if err := wb.Surface.SetSplitRatio(ctx, appport.SetSplitRatioRequest{
		Workspace:   "w1",
		Tab:         "t2",
		Target:      "pn_5",
		Axis:        "horizontal",
		Ratio:       0.62,
		LeftPaneID:  5,
		RightPaneID: 6,
	}); err != nil {
		t.Fatalf("SetSplitRatio: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxSetSplitRatio {
		t.Fatalf("SetSplitRatio action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxSetSplitRatio)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["workspace"] != "w1" || m["tab"] != "t2" ||
		m["target"] != "pn_5" || m["axis"] != "horizontal" || m["ratio"] != float64(0.62) ||
		m["leftPaneId"] != float64(5) || m["rightPaneId"] != float64(6) {
		t.Fatalf("SetSplitRatio req payload = %v", m)
	}

	// 2a. TogglePopup decoding daemon.MuxPopupResult
	popRes, err := wb.Surface.TogglePopup(ctx, appport.PopupRequest{
		Workspace: "w2",
		Cmd:       "htop",
		Dir:       "/repo",
		Title:     "scratchpad",
		WidthPct:  80,
		HeightPct: 70,
		Toggle:    true,
	})
	if err != nil {
		t.Fatalf("TogglePopup(MuxPopupResult): %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxPopup {
		t.Fatalf("TogglePopup action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxPopup)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "w2" || m["cmd"] != "htop" ||
		m["dir"] != "/repo" || m["title"] != "scratchpad" || m["widthPct"] != float64(80) ||
		m["heightPct"] != float64(70) || m["toggle"] != true || m["close"] != nil {
		t.Fatalf("TogglePopup req payload = %v", m)
	}
	if !popRes.OK || !popRes.Visible || popRes.Floating == nil ||
		popRes.Floating.PaneID != 19 || popRes.Floating.PaneUID != "pn_float" ||
		popRes.Floating.Kind != "terminal" || popRes.Floating.Title != "scratchpad" ||
		!popRes.Floating.Visible || popRes.Floating.Width != 96 || popRes.Floating.Height != 28 {
		t.Fatalf("TogglePopup(MuxPopupResult) decoded mismatch: %+v", popRes)
	}

	// 2b. TogglePopup decoding legacy daemon.MuxPopupResponse ("pane")
	popupMode = "legacy_popup_response"
	legacyRes, err := wb.Surface.TogglePopup(ctx, appport.PopupRequest{Workspace: "w2", Cmd: "lazygit"})
	if err != nil {
		t.Fatalf("TogglePopup(legacy): %v", err)
	}
	if !legacyRes.OK || !legacyRes.Visible || legacyRes.Floating == nil ||
		legacyRes.Floating.PaneID != 21 || legacyRes.Floating.PaneUID != "pn_legacy" ||
		legacyRes.Floating.Kind != "terminal" || legacyRes.Floating.Title != "lazygit" ||
		!legacyRes.Floating.Visible || legacyRes.Floating.Width != 100 || legacyRes.Floating.Height != 30 {
		t.Fatalf("TogglePopup(legacy) decoded mismatch: %+v", legacyRes)
	}

	// 2c. TogglePopup hidden response
	popupMode = "hidden"
	hiddenRes, err := wb.Surface.TogglePopup(ctx, appport.PopupRequest{Workspace: "w2", Toggle: true})
	if err != nil || !hiddenRes.OK || hiddenRes.Visible || hiddenRes.Floating != nil {
		t.Fatalf("TogglePopup(hidden): res=%+v err=%v", hiddenRes, err)
	}

	// 3. ClosePopup
	if err := wb.Surface.ClosePopup(ctx, "w2"); err != nil {
		t.Fatalf("ClosePopup: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxPopup {
		t.Fatalf("ClosePopup action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxPopup)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "w2" || m["close"] != true {
		t.Fatalf("ClosePopup req payload = %v", m)
	}

	// 4. ToggleSyncInput target/tab forwarding & bool decoding
	syncCases := []struct {
		ws, tab    string
		wantTarget any
		wantTab    any
		syncResp   bool
	}{
		{"w1", "t2", "w1", "t2", true},
		{"w1", "", "w1", nil, false},
		{"", "w1:t2", nil, "w1:t2", true},
		{"w1", "tb_3d7e10a4", "w1", "tb_3d7e10a4", false},
		{"1", "2", "1", "2", true},
		{"", "", nil, nil, false},
	}
	for _, tc := range syncCases {
		syncState = tc.syncResp
		got, err := wb.Surface.ToggleSyncInput(ctx, tc.ws, tc.tab)
		if err != nil {
			t.Fatalf("ToggleSyncInput(%q, %q): %v", tc.ws, tc.tab, err)
		}
		if got != tc.syncResp {
			t.Fatalf("ToggleSyncInput(%q, %q) = %v, want %v", tc.ws, tc.tab, got, tc.syncResp)
		}
		if ft.lastCall(t).action != daemon.ActionMuxSyncInput {
			t.Fatalf("ToggleSyncInput action = %q, want %q", ft.lastCall(t).action, daemon.ActionMuxSyncInput)
		}
		m := decodeJSONMap(t, ft.lastCall(t).reqRaw)
		if m["target"] != tc.wantTarget || m["tab"] != tc.wantTab || m["mode"] != "toggle" {
			t.Fatalf("ToggleSyncInput(%q, %q) req payload = %v, want target=%v tab=%v mode=toggle", tc.ws, tc.tab, m, tc.wantTarget, tc.wantTab)
		}
	}
}

func TestRPCClientStreamAndSurfaceErrorMapping(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	type methodCase struct {
		name string
		call func(wb appport.WorkbenchClient, callCtx context.Context) error
	}
	methods := []methodCase{
		{"FetchTerminalScrollback", func(wb appport.WorkbenchClient, c context.Context) error {
			_, err := wb.TerminalStream.FetchTerminalScrollback(c, appport.TerminalScrollbackRequest{Target: "pn_1"})
			return err
		}},
		{"SendTerminalMouse", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.TerminalStream.SendTerminalMouse(c, appport.TerminalMouseRequest{Target: "pn_1", Kind: "press"})
		}},
		{"SendTerminalFocus", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.TerminalStream.SendTerminalFocus(c, "pn_1", true)
		}},
		{"ListTerminalTabs", func(wb appport.WorkbenchClient, c context.Context) error {
			_, err := wb.TerminalStream.ListTerminalTabs(c, "pn_1")
			return err
		}},
		{"NewTerminalTab", func(wb appport.WorkbenchClient, c context.Context) error {
			_, err := wb.TerminalStream.NewTerminalTab(c, "pn_1", "shell")
			return err
		}},
		{"SwitchTerminalTab", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.TerminalStream.SwitchTerminalTab(c, "pn_1", 1)
		}},
		{"CloseTerminalTab", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.TerminalStream.CloseTerminalTab(c, "pn_1", 1)
		}},
		{"RestartTerminalTab", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.TerminalStream.RestartTerminalTab(c, "pn_1")
		}},
		{"SetSplitRatio", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.Surface.SetSplitRatio(c, appport.SetSplitRatioRequest{Target: "pn_1", Ratio: 0.5})
		}},
		{"TogglePopup", func(wb appport.WorkbenchClient, c context.Context) error {
			_, err := wb.Surface.TogglePopup(c, appport.PopupRequest{Workspace: "w1", Toggle: true})
			return err
		}},
		{"ClosePopup", func(wb appport.WorkbenchClient, c context.Context) error {
			return wb.Surface.ClosePopup(c, "w1")
		}},
		{"ToggleSyncInput", func(wb appport.WorkbenchClient, c context.Context) error {
			_, err := wb.Surface.ToggleSyncInput(c, "w1", "t1")
			return err
		}},
	}

	errCases := []struct {
		wireErr  error
		wantCode appport.ErrorCode
	}{
		{&daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "missing"}, appport.CodeNotFound},
		{&daemon.ControlError{Code: daemon.CodeControlInvalid, Message: "invalid"}, appport.CodeInvalidArgument},
		{&daemon.ControlError{Code: daemon.CodeControlBusy, Message: "busy"}, appport.CodeBusy},
		{&daemon.ControlError{Code: daemon.CodeControlTimeout, Message: "timeout"}, appport.CodeTimeout},
		{&daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unsupported"}, appport.CodeUnsupported},
		{errors.New("socket closed"), appport.CodeUnavailable},
	}

	for _, mc := range methods {
		t.Run(mc.name, func(t *testing.T) {
			for _, ec := range errCases {
				wb := client.NewRPCClient("inmem", client.Options{
					Control: func(context.Context, string, string, any, any) error {
						return ec.wireErr
					},
				})
				err := mc.call(wb, ctx)
				if !appport.IsCode(err, ec.wantCode) {
					t.Fatalf("%s(%v): got code=%q err=%v, want %q", mc.name, ec.wireErr, appport.CodeOf(err), err, ec.wantCode)
				}
			}

			// Pre-canceled context must short-circuit without invoking transport.
			called := false
			wb := client.NewRPCClient("inmem", client.Options{
				Control: func(context.Context, string, string, any, any) error {
					called = true
					return nil
				},
			})
			canceledCtx, cancel := context.WithCancel(ctx)
			cancel()
			if err := mc.call(wb, canceledCtx); !appport.IsCode(err, appport.CodeCancelled) {
				t.Fatalf("%s(canceled): got code=%q err=%v, want CodeCancelled", mc.name, appport.CodeOf(err), err)
			}
			if called {
				t.Fatalf("%s invoked Control transport despite canceled context", mc.name)
			}
		})
	}
}

func TestRPCClientListWorkspacesExtendedStreamFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, _ json.RawMessage) (any, error) {
			if action != daemon.ActionMuxList {
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: action}
			}
			return map[string]any{
				"daemonId":           "dmn-ext",
				"activeWorkspaceId":  1,
				"structuralRevision": 99,
				"workspaces": []map[string]any{
					{
						"id":           1,
						"ref":          "w1",
						"uid":          "ws_1",
						"title":        "main",
						"active":       true,
						"workRoot":     "/repo",
						"activeTabId":  1,
						"activePaneId": 2,
						"floating": map[string]any{
							"paneId":  88,
							"paneUid": "pn_88",
							"kind":    "terminal",
							"title":   "popup",
							"visible": true,
							"width":   90,
							"height":  26,
						},
						"tabs": []map[string]any{
							{
								"id":           1,
								"workspaceId":  1,
								"index":        0,
								"ref":          "w1:t1",
								"uid":          "tb_1",
								"title":        "shell",
								"active":       true,
								"activePaneId": 2,
								"paneCount":    1,
								"syncInput":    true,
							},
						},
						"panes": []map[string]any{
							{
								"paneId":        2,
								"workspaceId":   1,
								"tabId":         1,
								"ref":           "w1:t1:p2",
								"uid":           "pn_2",
								"kind":          "terminal",
								"title":         "zsh",
								"focused":       true,
								"activeTermTab": 1,
								"termTabs": []map[string]any{
									{"id": 10, "index": 0, "title": "zsh"},
									{"id": 11, "index": 1, "title": "tests", "active": true, "customTitle": true},
								},
							},
						},
					},
				},
			}, nil
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{Control: ft.control})
	snap, err := wb.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if snap.ActivePaneUID != "pn_2" || len(snap.Workspaces) != 1 || len(snap.Panes) != 1 {
		t.Fatalf("unexpected snapshot shape: %+v", snap)
	}
	ws := snap.Workspaces[0]
	if ws.ActivePaneUID != "pn_2" || ws.Floating == nil || ws.Floating.PaneUID != "pn_88" || !ws.Floating.Visible || ws.Floating.Width != 90 {
		t.Fatalf("workspace floating/activePaneUID mismatch: %+v", ws)
	}
	if len(ws.Tabs) != 1 || !ws.Tabs[0].SyncInput {
		t.Fatalf("tab syncInput mismatch: %+v", ws.Tabs)
	}
	pane := snap.Panes[0]
	if pane.ActiveTermTab != 1 || len(pane.TermTabs) != 2 || pane.TermTabs[1].Title != "tests" || !pane.TermTabs[1].Active {
		t.Fatalf("pane terminal tabs mismatch: %+v", pane)
	}
}

func TestRPCClientStreamTerminalLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("onReady_multiframe_and_malformed_skip", func(t *testing.T) {
		var gotReq daemon.MuxSubscribeRequest
		subDone := make(chan struct{})
		release := make(chan struct{})

		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(subCtx context.Context, _ string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				defer close(subDone)
				gotReq = req
				onReady()

				frames := []appport.TerminalFrame{
					{
						PaneUID:        "pn_term",
						TabID:          1,
						FeedSeq:        10,
						Width:          120,
						Height:         40,
						Full:           true,
						CursorX:        5,
						CursorY:        2,
						ScrollbackLen:  200,
						Title:          "vim",
						Modes:          appport.TerminalModes{AltScreen: true, BracketedPaste: true, MouseMode: 2, MouseSGR: true, FocusEvents: true, CursorShape: 2},
						ClipboardOSC52: "aGVsbG8=",
						NotifyTitle:    "Done",
						NotifyBody:     "Build ok",
						ProgressState:  1,
						ProgressValue:  80,
						Rows: []appport.TerminalDirtyRow{
							{Y: 0, Runs: []appport.TerminalRun{{Text: "hello", FG: appport.TermColorIndexed | 2, Attrs: appport.TermAttrBold}}},
						},
					},
					{
						PaneUID: "pn_term",
						FeedSeq: 11,
						Width:   120,
						Height:  40,
						CursorX: 6,
						CursorY: 2,
						Rows: []appport.TerminalDirtyRow{
							{Y: 2, Runs: []appport.TerminalRun{{Text: "world"}}},
						},
					},
				}
				for _, f := range frames {
					raw, _ := json.Marshal(f)
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				// Malformed JSON frame must be safely ignored.
				if err := onEvent(json.RawMessage(`{corrupt-frame`)); err != nil {
					return err
				}
				raw, _ := json.Marshal(appport.TerminalFrame{PaneUID: "pn_term", FeedSeq: 12, Width: 120, Height: 40, Exited: true, ExitCode: 0})
				if err := onEvent(raw); err != nil {
					return err
				}
				select {
				case <-release:
				case <-subCtx.Done():
				}
				return subCtx.Err()
			},
		})

		ch, unsub, err := wb.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{
			Target: "pn_term",
			Width:  120,
			Height: 40,
			MaxFPS: 60,
		})
		if err != nil {
			t.Fatalf("StreamTerminal: %v", err)
		}
		if gotReq.Kind != daemon.SubscribeKindTerminal || gotReq.Target != "pn_term" ||
			gotReq.Width != 120 || gotReq.Height != 40 || gotReq.MaxFPS != 60 {
			t.Fatalf("unexpected StreamTerminal wire request: %+v", gotReq)
		}

		var got []appport.TerminalFrame
		for len(got) < 3 {
			select {
			case f, ok := <-ch:
				if !ok {
					t.Fatalf("channel closed early after %d frames", len(got))
				}
				got = append(got, f)
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for frames, got %d", len(got))
			}
		}
		if !got[0].Full || got[0].FeedSeq != 10 || !got[0].Modes.AltScreen || got[0].Modes.MouseMode != 2 ||
			got[0].ClipboardOSC52 != "aGVsbG8=" || got[0].NotifyTitle != "Done" || got[0].ProgressValue != 80 ||
			len(got[0].Rows) != 1 || got[0].Rows[0].Runs[0].Text != "hello" {
			t.Fatalf("frame[0] mismatch: %+v", got[0])
		}
		if got[1].Full || got[1].FeedSeq != 11 || got[1].CursorX != 6 {
			t.Fatalf("frame[1] mismatch: %+v", got[1])
		}
		if got[2].FeedSeq != 12 || !got[2].Exited {
			t.Fatalf("frame[2] mismatch: %+v", got[2])
		}

		unsub()
		close(release)
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("StreamTerminal goroutine did not exit after unsub()")
		}
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("expected StreamTerminal channel to close after unsub()")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("StreamTerminal channel did not close after unsub()")
		}
	})

	t.Run("handshake_error_and_precanceled_ctx", func(t *testing.T) {
		subDone := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), _ func(json.RawMessage) error) error {
				defer close(subDone)
				return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "terminal pane missing"}
			},
		})
		ch, unsub, err := wb.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{Target: "pn_missing"})
		if !appport.IsCode(err, appport.CodeNotFound) || ch != nil {
			t.Fatalf("expected CodeNotFound and nil ch, got ch=%v err=%v (%q)", ch, err, appport.CodeOf(err))
		}
		unsub()
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("failed StreamTerminal goroutine leaked")
		}

		called := false
		wbCancel := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(context.Context, string, daemon.MuxSubscribeRequest, func(), func(json.RawMessage) error) error {
				called = true
				return nil
			},
		})
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := wbCancel.TerminalStream.StreamTerminal(canceledCtx, appport.TerminalStreamRequest{Target: "pn_1"}); !appport.IsCode(err, appport.CodeCancelled) {
			t.Fatalf("pre-canceled StreamTerminal: got %v (%q)", err, appport.CodeOf(err))
		}
		if called {
			t.Fatal("pre-canceled StreamTerminal must not call Subscribe")
		}
	})

	t.Run("frame_without_onReady_does_not_deadlock", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), onEvent func(json.RawMessage) error) error {
				raw, _ := json.Marshal(appport.TerminalFrame{PaneUID: "pn_direct", FeedSeq: 1, Full: true})
				return onEvent(raw)
			},
		})
		ch, unsub, err := wb.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{Target: "pn_direct"})
		if err != nil {
			t.Fatalf("StreamTerminal: %v", err)
		}
		defer unsub()
		var got []appport.TerminalFrame
		for f := range ch {
			got = append(got, f)
		}
		if len(got) != 1 || got[0].PaneUID != "pn_direct" || !got[0].Full {
			t.Fatalf("unexpected direct frames: %+v", got)
		}
	})

	t.Run("midstream_error_emits_resync_required", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), _ func(json.RawMessage) error) error {
				onReady()
				return errors.New("connection reset")
			},
		})
		ch, unsub, err := wb.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{Target: "pn_1"})
		if err != nil {
			t.Fatalf("StreamTerminal: %v", err)
		}
		defer unsub()

		var got []appport.TerminalFrame
		for f := range ch {
			got = append(got, f)
		}
		if len(got) != 1 || !got[0].ResyncRequired || !strings.Contains(got[0].ResyncReason, "connection reset") {
			t.Fatalf("expected synthetic stream_error resync frame, got %+v", got)
		}
	})

	t.Run("buffer_overflow_emits_resync_required", func(t *testing.T) {
		pushedAll := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				onReady()
				for seq := uint64(1); seq <= 160; seq++ {
					raw, _ := json.Marshal(appport.TerminalFrame{PaneUID: "pn_1", FeedSeq: seq, Width: 80, Height: 24})
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				close(pushedAll)
				return nil
			},
		})
		ch, unsub, err := wb.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{Target: "pn_1"})
		if err != nil {
			t.Fatalf("StreamTerminal: %v", err)
		}
		defer unsub()

		select {
		case <-pushedAll:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for overflow frame burst")
		}

		sawOverflow := false
		var lastSeq uint64
		for f := range ch {
			if f.ResyncRequired && f.ResyncReason == appport.ResyncReasonBufferOverflow {
				sawOverflow = true
			}
			if f.FeedSeq <= lastSeq {
				t.Fatalf("non-monotonic FeedSeq after overflow: %d <= %d", f.FeedSeq, lastSeq)
			}
			lastSeq = f.FeedSeq
		}
		if !sawOverflow || lastSeq != 160 {
			t.Fatalf("expected buffer overflow resync and tail FeedSeq=160, sawOverflow=%v lastSeq=%d", sawOverflow, lastSeq)
		}
	})

	t.Run("cancel_and_ctx_cancel_clean_shutdown", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			iterCtx, iterCancel := context.WithCancel(ctx)
			wb := client.NewRPCClient("inmem", client.Options{
				Subscribe: func(subCtx context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
					wg.Add(1)
					defer wg.Done()
					onReady()
					raw, _ := json.Marshal(appport.TerminalFrame{PaneUID: "pn_1", FeedSeq: 1, Full: true})
					if err := onEvent(raw); err != nil {
						return err
					}
					<-subCtx.Done()
					return subCtx.Err()
				},
			})

			ch, unsub, err := wb.TerminalStream.StreamTerminal(iterCtx, appport.TerminalStreamRequest{Target: "pn_1"})
			if err != nil {
				iterCancel()
				t.Fatalf("iter %d StreamTerminal: %v", i, err)
			}
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				iterCancel()
				t.Fatalf("iter %d timed out waiting for initial frame", i)
			}
			if i%2 == 0 {
				unsub()
				iterCancel()
			} else {
				iterCancel()
				defer unsub()
			}
			for range ch {
			}
		}
		wg.Wait()
	})
}

func TestRPCClientStreamAgentLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("onReady_multievent_normalization_and_malformed_skip", func(t *testing.T) {
		var gotReq daemon.MuxSubscribeRequest
		subDone := make(chan struct{})
		release := make(chan struct{})

		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(subCtx context.Context, _ string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				defer close(subDone)
				gotReq = req
				onReady()

				events := []appport.AgentStreamEvent{
					{
						PaneUID:  "pn_agent",
						Revision: 5,
						Kind:     "snapshot",
						Snapshot: &appport.AgentTranscriptSnapshot{
							PaneUID:     "pn_agent",
							Model:       "gpt-5",
							Revision:    5,
							Items:       nil,
							Permissions: []appport.PermissionItem{{ID: "perm_1", Title: "Allow edit", Options: nil}},
						},
					},
					{
						PaneUID:    "pn_agent",
						Revision:   6,
						Kind:       "delta",
						ItemID:     "msg_1",
						ItemKind:   "assistant",
						AppendText: "Hello ",
					},
					{
						PaneUID:  "pn_agent",
						Revision: 7,
						Kind:     "item",
						Item:     &appport.TranscriptItem{ID: "tool_1", Kind: "tool", ToolName: "bash", ToolStatus: "ok", Finished: true},
					},
					{
						PaneUID:     "pn_agent",
						Revision:    8,
						Kind:        "permissions",
						Permissions: []appport.PermissionItem{{ID: "perm_2", Title: "Run test", Options: nil}},
					},
				}
				for _, ev := range events {
					raw, _ := json.Marshal(ev)
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				// Malformed JSON frame must be skipped without interrupting the stream.
				if err := onEvent(json.RawMessage(`not-json`)); err != nil {
					return err
				}
				raw, _ := json.Marshal(appport.AgentStreamEvent{
					PaneUID:  "pn_agent",
					Revision: 9,
					Kind:     "meta",
					Meta:     &appport.AgentMetaDelta{State: "idle", TurnActive: false, InputTokens: 1200, OutputTokens: 350, CostUSD: 0.04},
				})
				if err := onEvent(raw); err != nil {
					return err
				}
				select {
				case <-release:
				case <-subCtx.Done():
				}
				return subCtx.Err()
			},
		})

		ch, unsub, err := wb.AgentStream.StreamAgent(ctx, "pn_agent", 4)
		if err != nil {
			t.Fatalf("StreamAgent: %v", err)
		}
		if gotReq.Kind != daemon.SubscribeKindAgent || gotReq.Target != "pn_agent" || gotReq.SinceRevision != 4 {
			t.Fatalf("unexpected StreamAgent wire request: %+v", gotReq)
		}

		var got []appport.AgentStreamEvent
		for len(got) < 5 {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("channel closed early after %d events", len(got))
				}
				got = append(got, ev)
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for agent events, got %d", len(got))
			}
		}

		if got[0].Kind != "snapshot" || got[0].Snapshot == nil || got[0].Snapshot.Items == nil ||
			len(got[0].Snapshot.Permissions) != 1 || got[0].Snapshot.Permissions[0].Options == nil {
			t.Fatalf("event[0] snapshot mismatch: %+v", got[0])
		}
		if got[1].Kind != "delta" || got[1].ItemID != "msg_1" || got[1].AppendText != "Hello " {
			t.Fatalf("event[1] delta mismatch: %+v", got[1])
		}
		if got[2].Kind != "item" || got[2].Item == nil || got[2].Item.ToolName != "bash" {
			t.Fatalf("event[2] item mismatch: %+v", got[2])
		}
		if got[3].Kind != "permissions" || len(got[3].Permissions) != 1 || got[3].Permissions[0].Options == nil {
			t.Fatalf("event[3] permissions mismatch: %+v", got[3])
		}
		if got[4].Kind != "meta" || got[4].Revision != 9 || got[4].Meta == nil || got[4].Meta.OutputTokens != 350 {
			t.Fatalf("event[4] meta mismatch: %+v", got[4])
		}

		unsub()
		close(release)
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("StreamAgent goroutine did not exit after unsub()")
		}
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("expected StreamAgent channel to close after unsub()")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("StreamAgent channel did not close after unsub()")
		}
	})

	t.Run("handshake_error_and_precanceled_ctx", func(t *testing.T) {
		subDone := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), _ func(json.RawMessage) error) error {
				defer close(subDone)
				return &daemon.ControlError{Code: daemon.CodeControlUnauthorized, Message: "forbidden"}
			},
		})
		ch, unsub, err := wb.AgentStream.StreamAgent(ctx, "pn_agent", 0)
		if !appport.IsCode(err, appport.CodeUnauthorized) || ch != nil {
			t.Fatalf("expected CodeUnauthorized and nil ch, got ch=%v err=%v (%q)", ch, err, appport.CodeOf(err))
		}
		unsub()
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("failed StreamAgent goroutine leaked")
		}

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := wb.AgentStream.StreamAgent(canceledCtx, "pn_agent", 0); !appport.IsCode(err, appport.CodeCancelled) {
			t.Fatalf("pre-canceled StreamAgent: got %v (%q)", err, appport.CodeOf(err))
		}
	})

	t.Run("event_without_onReady_does_not_deadlock", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), onEvent func(json.RawMessage) error) error {
				raw, _ := json.Marshal(appport.AgentStreamEvent{PaneUID: "pn_agent", Revision: 1, Kind: "delta", AppendText: "hi"})
				return onEvent(raw)
			},
		})
		ch, unsub, err := wb.AgentStream.StreamAgent(ctx, "pn_agent", 0)
		if err != nil {
			t.Fatalf("StreamAgent: %v", err)
		}
		defer unsub()
		var got []appport.AgentStreamEvent
		for ev := range ch {
			got = append(got, ev)
		}
		if len(got) != 1 || got[0].Revision != 1 || got[0].AppendText != "hi" {
			t.Fatalf("unexpected direct agent events: %+v", got)
		}
	})

	t.Run("midstream_error_emits_resync_required", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), _ func(json.RawMessage) error) error {
				onReady()
				return errors.New("unexpected EOF")
			},
		})
		ch, unsub, err := wb.AgentStream.StreamAgent(ctx, "pn_agent", 0)
		if err != nil {
			t.Fatalf("StreamAgent: %v", err)
		}
		defer unsub()

		var got []appport.AgentStreamEvent
		for ev := range ch {
			got = append(got, ev)
		}
		if len(got) != 1 || got[0].Kind != "resync_required" || !got[0].ResyncRequired || !strings.Contains(got[0].ResyncReason, "unexpected EOF") {
			t.Fatalf("expected synthetic stream_error resync agent event, got %+v", got)
		}
	})

	t.Run("buffer_overflow_emits_resync_required", func(t *testing.T) {
		pushedAll := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				onReady()
				for rev := uint64(1); rev <= 160; rev++ {
					raw, _ := json.Marshal(appport.AgentStreamEvent{PaneUID: "pn_agent", Revision: rev, Kind: "delta", AppendText: "x"})
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				close(pushedAll)
				return nil
			},
		})
		ch, unsub, err := wb.AgentStream.StreamAgent(ctx, "pn_agent", 0)
		if err != nil {
			t.Fatalf("StreamAgent: %v", err)
		}
		defer unsub()

		select {
		case <-pushedAll:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for overflow agent burst")
		}

		sawOverflow := false
		var lastRev uint64
		for ev := range ch {
			if ev.ResyncRequired && ev.ResyncReason == appport.ResyncReasonBufferOverflow {
				sawOverflow = true
			}
			if ev.Revision <= lastRev {
				t.Fatalf("non-monotonic Revision after overflow: %d <= %d", ev.Revision, lastRev)
			}
			lastRev = ev.Revision
		}
		if !sawOverflow || lastRev != 160 {
			t.Fatalf("expected buffer overflow resync and tail Revision=160, sawOverflow=%v lastRev=%d", sawOverflow, lastRev)
		}
	})

	t.Run("cancel_and_ctx_cancel_clean_shutdown", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 10; i++ {
			iterCtx, iterCancel := context.WithCancel(ctx)
			wb := client.NewRPCClient("inmem", client.Options{
				Subscribe: func(subCtx context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
					wg.Add(1)
					defer wg.Done()
					onReady()
					raw, _ := json.Marshal(appport.AgentStreamEvent{PaneUID: "pn_agent", Revision: 1, Kind: "delta", AppendText: "ok"})
					if err := onEvent(raw); err != nil {
						return err
					}
					<-subCtx.Done()
					return subCtx.Err()
				},
			})

			ch, unsub, err := wb.AgentStream.StreamAgent(iterCtx, "pn_agent", 0)
			if err != nil {
				iterCancel()
				t.Fatalf("iter %d StreamAgent: %v", i, err)
			}
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				iterCancel()
				t.Fatalf("iter %d timed out waiting for agent event", i)
			}
			if i%2 == 0 {
				unsub()
				iterCancel()
			} else {
				iterCancel()
				defer unsub()
			}
			for range ch {
			}
		}
		wg.Wait()
	})
}

// TestRPCClientStreamZeroGoroutineLeaks intentionally runs serially (no t.Parallel)
// so runtime.NumGoroutine() measurements are deterministic and free of sibling test noise.
func TestRPCClientStreamZeroGoroutineLeaks(t *testing.T) {
	ctx := context.Background()
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		termCtx, termCancel := context.WithCancel(ctx)
		wbTerm := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(subCtx context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				wg.Add(1)
				defer wg.Done()
				onReady()
				raw, _ := json.Marshal(appport.TerminalFrame{PaneUID: "pn_1", FeedSeq: 1, Full: true})
				if err := onEvent(raw); err != nil {
					return err
				}
				if i%3 == 2 {
					return nil
				}
				<-subCtx.Done()
				return subCtx.Err()
			},
		})
		chT, unsubT, err := wbTerm.TerminalStream.StreamTerminal(termCtx, appport.TerminalStreamRequest{Target: "pn_1"})
		if err != nil {
			termCancel()
			t.Fatalf("iter %d StreamTerminal: %v", i, err)
		}
		<-chT
		switch i % 3 {
		case 0:
			unsubT()
			termCancel()
		case 1:
			termCancel()
			unsubT()
		default:
			termCancel()
			unsubT()
		}
		for range chT {
		}

		agentCtx, agentCancel := context.WithCancel(ctx)
		wbAgent := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(subCtx context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				wg.Add(1)
				defer wg.Done()
				onReady()
				raw, _ := json.Marshal(appport.AgentStreamEvent{PaneUID: "pn_agent", Revision: 1, Kind: "delta", AppendText: "ok"})
				if err := onEvent(raw); err != nil {
					return err
				}
				if i%3 == 2 {
					return nil
				}
				<-subCtx.Done()
				return subCtx.Err()
			},
		})
		chA, unsubA, err := wbAgent.AgentStream.StreamAgent(agentCtx, "pn_agent", 0)
		if err != nil {
			agentCancel()
			t.Fatalf("iter %d StreamAgent: %v", i, err)
		}
		<-chA
		unsubA()
		agentCancel()
		for range chA {
		}
	}

	wg.Wait()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseline+1 {
		t.Fatalf("suspected goroutine leak after StreamTerminal/StreamAgent cancellations: baseline=%d after=%d", baseline, after)
	}
}
