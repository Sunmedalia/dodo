package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agentport"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type pipeTermRecord struct {
	sess *terminal.Session
	buf  *syncBuffer
}

type pipeTerminalStarter struct {
	mu       sync.Mutex
	sessions []pipeTermRecord
}

func (s *pipeTerminalStarter) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	w := opts.Width
	if w <= 0 {
		w = 80
	}
	h := opts.Height
	if h <= 0 {
		h = 24
	}
	buf := &syncBuffer{}
	sess := terminal.NewPipeSession(buf, w, h, opts.OnClipboard)
	s.mu.Lock()
	s.sessions = append(s.sessions, pipeTermRecord{sess: sess, buf: buf})
	s.mu.Unlock()
	return sess, nil
}

func (s *pipeTerminalStarter) latest() pipeTermRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[len(s.sessions)-1]
}

func newPipeTestManager(t *testing.T) (*core.WorkspaceManager, *pipeTerminalStarter) {
	t.Helper()
	starter := &pipeTerminalStarter{}
	root := t.TempDir()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:            root,
		Config:          config.Default(),
		DaemonID:        "test-daemon-stream",
		TerminalStarter: starter,
	})
	t.Cleanup(func() { mgr.Close() })
	return mgr, starter
}

func joinRowText(row appport.TerminalDirtyRow) string {
	var sb strings.Builder
	for _, r := range row.Runs {
		sb.WriteString(r.Text)
	}
	return sb.String()
}

func findRow(rows []appport.TerminalDirtyRow, y int) (appport.TerminalDirtyRow, bool) {
	for _, r := range rows {
		if r.Y == y {
			return r, true
		}
	}
	return appport.TerminalDirtyRow{}, false
}

func waitTermFrame(t *testing.T, ch <-chan appport.TerminalFrame, pred func(appport.TerminalFrame) bool, desc string) appport.TerminalFrame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var last appport.TerminalFrame
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatalf("terminal stream closed before %s (last=%+v)", desc, last)
			}
			last = f
			if pred(f) {
				return f
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s (last=%+v)", desc, last)
		}
	}
}

func waitAgentEvent(t *testing.T, ch <-chan appport.AgentStreamEvent, pred func(appport.AgentStreamEvent) bool, desc string) appport.AgentStreamEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	var last appport.AgentStreamEvent
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("agent stream closed before %s (last=%+v)", desc, last)
			}
			last = ev
			if pred(ev) {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s (last=%+v)", desc, last)
		}
	}
}

func waitBufContains(t *testing.T, buf *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(buf.String(), want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PTY buffer to contain %q; got %q", want, buf.String())
}

func TestStreamTerminal_FullDirtyResizeAltScreenAndCancel(t *testing.T) {
	mgr, starter := newPipeTestManager(t)
	client := server.NewLocalAppClient(mgr)
	if client.TerminalStream == nil || client.AgentStream == nil || client.Surface == nil {
		t.Fatalf("expected TerminalStream, AgentStream, and Surface ports wired on NewLocalAppClient")
	}

	ctx := context.Background()
	pane, err := client.Layout.SplitPane(ctx, appport.SplitRequest{Kind: "terminal", Direction: "right"})
	if err != nil {
		t.Fatalf("SplitPane terminal: %v", err)
	}
	rec := starter.latest()

	// Seed rich styled cells, OSC 8 hyperlink, title, OSC 9;4 progress, cursor shape, and DEC modes.
	seed := strings.Join([]string{
		"\x1b]0;Build Runner\x07",
		"\x1b]9;4;1;72\x07",
		"\x1b[?2004h\x1b[?1003h\x1b[?1006h\x1b[?1004h",
		"\x1b[6 q",
		"\x1b[1;38;5;196;48;2;16;32;48mBOLD\x1b[0m ",
		"\x1b[4:3mCURLY\x1b[0m ",
		"\x1b]8;;https://example.com/docs\x07LINK\x1b]8;;\x07",
		"\r\nrow-1-initial\r\nrow-2-initial",
	}, "")
	rec.sess.Feed([]byte(seed))

	streamCtx, streamCancel := context.WithCancel(ctx)
	frames, cancel, err := client.TerminalStream.StreamTerminal(streamCtx, appport.TerminalStreamRequest{
		Target: pane.UID,
		Width:  40,
		Height: 6,
		MaxFPS: 60,
	})
	if err != nil {
		t.Fatalf("StreamTerminal: %v", err)
	}
	defer func() {
		cancel()
		streamCancel()
	}()

	// 1. Initial full frame with styles, hyperlink, modes, title, and progress.
	initFrame := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool { return f.Full }, "initial full frame")
	if initFrame.PaneUID != pane.UID || initFrame.Width != 40 || initFrame.Height != 6 {
		t.Fatalf("unexpected initial frame header: %+v", initFrame)
	}
	if initFrame.Title != "Build Runner" {
		t.Fatalf("Title = %q, want %q", initFrame.Title, "Build Runner")
	}
	if initFrame.ProgressState != 1 || initFrame.ProgressValue != 72 {
		t.Fatalf("Progress = (%d,%d), want (1,72)", initFrame.ProgressState, initFrame.ProgressValue)
	}
	if !initFrame.Modes.BracketedPaste || initFrame.Modes.MouseMode != 3 || !initFrame.Modes.MouseSGR || !initFrame.Modes.FocusEvents || initFrame.Modes.CursorShape != 2 {
		t.Fatalf("unexpected modes: %+v", initFrame.Modes)
	}
	row0, ok := findRow(initFrame.Rows, 0)
	if !ok {
		t.Fatalf("missing row 0 in initial frame: %+v", initFrame.Rows)
	}
	var sawBold, sawCurly, sawLink bool
	for _, run := range row0.Runs {
		if run.Text == "BOLD" {
			sawBold = true
			wantFG := appport.TermColorIndexed | 196
			wantBG := appport.TermColorTrueColor | (16 << 16) | (32 << 8) | 48
			if run.FG != wantFG || run.BG != wantBG || run.Attrs&appport.TermAttrBold == 0 {
				t.Fatalf("unexpected BOLD run style: %+v", run)
			}
		}
		if run.Text == "CURLY" && run.Attrs&appport.TermAttrCurlyUnderline != 0 {
			sawCurly = true
		}
		if run.Text == "LINK" && run.URL == "https://example.com/docs" {
			sawLink = true
		}
	}
	if !sawBold || !sawCurly || !sawLink {
		t.Fatalf("missing styled runs in row 0 (bold=%v curly=%v link=%v): %+v", sawBold, sawCurly, sawLink, row0.Runs)
	}

	// 2. Mutate ONLY row 2 and verify incremental dirty-row frame (Full=false, only row 2).
	rec.sess.Feed([]byte("\x1b[3;1H\x1b[2Krow-2-dirty"))
	mgr.PublishPaneOutput(pane.WorkspaceID, pane.TabID, pane.PaneID)

	dirtyFrame := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool {
		if f.Full {
			return false
		}
		r, ok := findRow(f.Rows, 2)
		return ok && strings.Contains(joinRowText(r), "row-2-dirty")
	}, "dirty row 2 frame")
	if len(dirtyFrame.Rows) != 1 || dirtyFrame.Rows[0].Y != 2 {
		t.Fatalf("expected only row 2 dirty, got %+v", dirtyFrame.Rows)
	}

	// 3. Emit OSC 52 clipboard and OSC 9 notification and verify single delivery.
	clipB64 := base64.StdEncoding.EncodeToString([]byte("copied-secret"))
	rec.sess.Feed([]byte("\x1b]52;c;" + clipB64 + "\x07\x1b]9;build finished\x07"))
	mgr.PublishPaneOutput(pane.WorkspaceID, pane.TabID, pane.PaneID)

	sidebandFrame := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool {
		return f.ClipboardOSC52 == "copied-secret" && f.NotifyBody == "build finished"
	}, "OSC52 + OSC9 sideband frame")
	if sidebandFrame.Full {
		t.Fatalf("expected incremental frame for sideband update, got Full=true")
	}

	// Follow-up output must NOT duplicate prior OSC 52 / notification.
	rec.sess.Feed([]byte("\x1b[2;1Hrow-1-next"))
	mgr.PublishPaneOutput(pane.WorkspaceID, pane.TabID, pane.PaneID)
	nextDirty := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool {
		r, ok := findRow(f.Rows, 1)
		return ok && strings.Contains(joinRowText(r), "row-1-next")
	}, "follow-up dirty row 1")
	if nextDirty.ClipboardOSC52 != "" || nextDirty.NotifyBody != "" {
		t.Fatalf("sideband payload should not repeat: %+v", nextDirty)
	}

	// 4. Resize triggers automatic Full=true frame with new dimensions.
	if err := client.Terminal.ResizeTerminal(ctx, pane.UID, 52, 9); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	resizeFrame := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool {
		return f.Full && f.Width == 52 && f.Height == 9
	}, "resize full frame")
	if len(resizeFrame.Rows) != 9 {
		t.Fatalf("expected 9 rows after resize, got %d", len(resizeFrame.Rows))
	}

	// 5. Alt-screen toggle triggers Full=true frame with Modes.AltScreen=true.
	rec.sess.Feed([]byte("\x1b[?1049hALT-SCREEN-VIEW"))
	mgr.PublishPaneOutput(pane.WorkspaceID, pane.TabID, pane.PaneID)
	altFrame := waitTermFrame(t, frames, func(f appport.TerminalFrame) bool {
		return f.Full && f.Modes.AltScreen
	}, "alt-screen full frame")
	if r0, ok := findRow(altFrame.Rows, 0); !ok || !strings.Contains(joinRowText(r0), "ALT-SCREEN-VIEW") {
		t.Fatalf("expected alt-screen content on row 0, got %+v", altFrame.Rows)
	}

	// 6. Clean cancel closes channel promptly without leaking goroutines.
	cancel()
	select {
	case _, open := <-frames:
		for open {
			_, open = <-frames
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for StreamTerminal channel close after cancel")
	}
}

func TestTerminalScrollbackMouseFocusAndSubTabs(t *testing.T) {
	mgr, starter := newPipeTestManager(t)
	client := server.NewLocalAppClient(mgr)
	ctx := context.Background()

	pane, err := client.Layout.SplitPane(ctx, appport.SplitRequest{Kind: "terminal", Direction: "right"})
	if err != nil {
		t.Fatalf("SplitPane: %v", err)
	}
	if err := client.Terminal.ResizeTerminal(ctx, pane.UID, 40, 5); err != nil {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	rec := starter.latest()

	// Write 20 lines into a 5-row viewport so scrollback accumulates.
	var sb strings.Builder
	for i := 1; i <= 20; i++ {
		if i > 1 {
			sb.WriteString("\r\n")
		}
		fmt.Fprintf(&sb, "\x1b[32mline-%03d\x1b[0m", i)
	}
	rec.sess.Feed([]byte(sb.String()))

	topPage, err := client.TerminalStream.FetchTerminalScrollback(ctx, appport.TerminalScrollbackRequest{
		Target: pane.UID,
		Offset: 0,
		Limit:  4,
	})
	if err != nil {
		t.Fatalf("FetchTerminalScrollback(top): %v", err)
	}
	if topPage.PaneUID != pane.UID || topPage.ScrollbackLen <= 0 || topPage.TotalRows != topPage.ScrollbackLen+topPage.Height {
		t.Fatalf("unexpected scrollback geometry: %+v", topPage)
	}
	if topPage.StartRow != 0 || len(topPage.Rows) != 4 {
		t.Fatalf("unexpected top page range: start=%d len=%d", topPage.StartRow, len(topPage.Rows))
	}
	if topPage.CWD == "" {
		t.Fatalf("expected non-empty CWD in scrollback page")
	}
	if !strings.Contains(joinRowText(topPage.Rows[0]), "line-001") {
		t.Fatalf("expected top scrollback row to contain line-001, got %q", joinRowText(topPage.Rows[0]))
	}

	tailPage, err := client.TerminalStream.FetchTerminalScrollback(ctx, appport.TerminalScrollbackRequest{
		Target: pane.UID,
		Offset: -5,
		Limit:  5,
	})
	if err != nil {
		t.Fatalf("FetchTerminalScrollback(tail): %v", err)
	}
	if tailPage.StartRow != tailPage.TotalRows-5 || len(tailPage.Rows) != 5 {
		t.Fatalf("unexpected tail page: start=%d total=%d len=%d", tailPage.StartRow, tailPage.TotalRows, len(tailPage.Rows))
	}
	if !strings.Contains(joinRowText(tailPage.Rows[len(tailPage.Rows)-1]), "line-020") {
		t.Fatalf("expected last row to contain line-020, got %q", joinRowText(tailPage.Rows[len(tailPage.Rows)-1]))
	}

	// Mouse & Focus forwarding.
	rec.sess.Feed([]byte("\x1b[?1000h\x1b[?1006h\x1b[?1004h"))
	rec.buf.Reset()

	if err := client.TerminalStream.SendTerminalMouse(ctx, appport.TerminalMouseRequest{
		Target: pane.UID,
		Kind:   "press",
		Button: 1,
		X:      4,
		Y:      2,
	}); err != nil {
		t.Fatalf("SendTerminalMouse(press): %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[<0;5;3M")

	if err := client.TerminalStream.SendTerminalMouse(ctx, appport.TerminalMouseRequest{
		Target: pane.UID,
		Kind:   "release",
		Button: 1,
		X:      4,
		Y:      2,
	}); err != nil {
		t.Fatalf("SendTerminalMouse(release): %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[<0;5;3m")

	if err := client.TerminalStream.SendTerminalMouse(ctx, appport.TerminalMouseRequest{
		Target: pane.UID,
		Kind:   "wheel_up",
		X:      3,
		Y:      1,
	}); err != nil {
		t.Fatalf("SendTerminalMouse(wheel_up): %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[<64;4;2M")

	if err := client.TerminalStream.SendTerminalMouse(ctx, appport.TerminalMouseRequest{
		Target: pane.UID,
		Kind:   "bogus",
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for bogus mouse kind, got %v", err)
	}

	rec.buf.Reset()
	if err := client.TerminalStream.SendTerminalFocus(ctx, pane.UID, true); err != nil {
		t.Fatalf("SendTerminalFocus(true): %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[I")
	if err := client.TerminalStream.SendTerminalFocus(ctx, pane.UID, false); err != nil {
		t.Fatalf("SendTerminalFocus(false): %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[O")

	// Terminal sub-tab CRUD + ListWorkspaces TermTabs visibility.
	tabs, err := client.TerminalStream.ListTerminalTabs(ctx, pane.UID)
	if err != nil || len(tabs) != 1 || !tabs[0].Active || tabs[0].Index != 0 {
		t.Fatalf("initial ListTerminalTabs: tabs=%+v err=%v", tabs, err)
	}
	createdTab, err := client.TerminalStream.NewTerminalTab(ctx, pane.UID, "logs")
	if err != nil {
		t.Fatalf("NewTerminalTab: %v", err)
	}
	if createdTab.Index != 1 || createdTab.Title != "logs" || !createdTab.CustomTitle || !createdTab.Active {
		t.Fatalf("unexpected createdTab: %+v", createdTab)
	}

	snap, err := client.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	var foundTermPane *appport.PaneInfo
	for i := range snap.Panes {
		if snap.Panes[i].UID == pane.UID {
			foundTermPane = &snap.Panes[i]
			break
		}
	}
	if foundTermPane == nil || foundTermPane.ActiveTermTab != 1 || len(foundTermPane.TermTabs) != 2 {
		t.Fatalf("expected ActiveTermTab=1 and 2 TermTabs in ListWorkspaces, got %+v", foundTermPane)
	}

	if err := client.TerminalStream.SwitchTerminalTab(ctx, pane.UID, 0); err != nil {
		t.Fatalf("SwitchTerminalTab(0): %v", err)
	}
	if err := client.TerminalStream.SwitchTerminalTab(ctx, pane.UID, 99); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for out-of-range tab index, got %v", err)
	}
	tabsAfterSwitch, err := client.TerminalStream.ListTerminalTabs(ctx, pane.UID)
	if err != nil || len(tabsAfterSwitch) != 2 || !tabsAfterSwitch[0].Active || tabsAfterSwitch[1].Active {
		t.Fatalf("unexpected tabs after switch: %+v err=%v", tabsAfterSwitch, err)
	}
	oldTab0ID := tabsAfterSwitch[0].ID
	if err := client.TerminalStream.RestartTerminalTab(ctx, pane.UID); err != nil {
		t.Fatalf("RestartTerminalTab: %v", err)
	}
	tabsAfterRestart, err := client.TerminalStream.ListTerminalTabs(ctx, pane.UID)
	if err != nil || len(tabsAfterRestart) != 2 || !tabsAfterRestart[0].Active || tabsAfterRestart[0].ID == oldTab0ID {
		t.Fatalf("unexpected tabs after restart: %+v (oldID=%d) err=%v", tabsAfterRestart, oldTab0ID, err)
	}
	if err := client.TerminalStream.CloseTerminalTab(ctx, pane.UID, 1); err != nil {
		t.Fatalf("CloseTerminalTab(1): %v", err)
	}
	tabsAfterClose, err := client.TerminalStream.ListTerminalTabs(ctx, pane.UID)
	if err != nil || len(tabsAfterClose) != 1 || !tabsAfterClose[0].Active {
		t.Fatalf("unexpected tabs after close: %+v err=%v", tabsAfterClose, err)
	}
}

func TestStreamAgent_SnapshotDeltaItemPermissionsMetaAndCancel(t *testing.T) {
	mgr, _ := newPipeTestManager(t)
	client := server.NewLocalAppClient(mgr)
	ctx := context.Background()

	snap, err := client.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	var agentPane appport.PaneInfo
	for _, p := range snap.Panes {
		if p.Kind == "agent" {
			agentPane = p
			break
		}
	}
	if agentPane.UID == "" {
		t.Fatal("expected initial agent pane")
	}
	ag, ok := mgr.Kernel().PaneAgent(agentPane.PaneID)
	if !ok || ag == nil {
		t.Fatal("expected live AgentController")
	}

	evCh, cancel, err := client.AgentStream.StreamAgent(ctx, agentPane.UID, 0)
	if err != nil {
		t.Fatalf("StreamAgent: %v", err)
	}
	defer cancel()

	// 1. Initial full snapshot.
	initEv := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool { return e.Kind == "snapshot" }, "initial snapshot")
	if initEv.PaneUID != agentPane.UID || initEv.Snapshot == nil {
		t.Fatalf("unexpected initial snapshot event: %+v", initEv)
	}

	// 2. Thinking start -> item, thinking delta -> delta.
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "thinking_start", MessageID: "step-1"})
	thinkItem := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "item" && e.ItemKind == "thinking" && e.Item != nil
	}, "thinking item")

	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "thinking_delta", MessageID: "step-1", Text: "analyzing"})
	thinkDelta := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "delta" && e.ItemID == thinkItem.ItemID && e.AppendText == "analyzing"
	}, "thinking delta")
	if thinkDelta.Revision <= thinkItem.Revision {
		t.Fatalf("expected strictly increasing revision: delta=%d <= item=%d", thinkDelta.Revision, thinkItem.Revision)
	}

	// 3. Assistant text streaming: first chunk -> item, second chunk -> delta.
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "step-1", Text: "Hello"})
	asstItem := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "item" && e.ItemKind == "assistant" && e.Item != nil && e.Item.Text == "Hello"
	}, "assistant first item")

	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "step-1", Text: " world!"})
	asstDelta := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "delta" && e.ItemID == asstItem.ItemID && e.ItemKind == "assistant" && e.AppendText == " world!"
	}, "assistant append delta")
	if asstDelta.Revision <= asstItem.Revision {
		t.Fatalf("expected revision advance on text delta")
	}

	// 4. Tool start & done -> item updates.
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "tool_start", ToolCallID: "tc-1", ToolName: "Read", Title: "Read main.go"})
	toolStartEv := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "item" && e.ItemKind == "tool" && e.Item != nil && e.Item.ToolStatus == "running"
	}, "tool start item")
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "tool_done", ToolCallID: "tc-1", ToolName: "Read", Title: "Read main.go", Text: "ok"})
	waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "item" && e.ItemID == toolStartEv.ItemID && e.Item != nil && e.Item.ToolStatus == "done"
	}, "tool done item")

	// 5. Permission requested & resolved -> permissions updates.
	ag.HandleBackendEvent(core.AgentBackendEvent{
		Kind: "permission_requested",
		Permission: &agentport.PermissionPrompt{
			ID:        "perm-1",
			AgentName: "dodo",
			ToolName:  "Bash",
			Title:     "Run tests",
			Options:   []acp.PermissionOption{{OptionID: "allow_once", Name: "Allow", Kind: acp.PermissionAllowOnce}},
		},
	})
	permEv := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "permissions" && len(e.Permissions) == 1 && e.Permissions[0].ID == "perm-1"
	}, "permission requested")
	if permEv.Permissions[0].Title != "Run tests" {
		t.Fatalf("unexpected permission item: %+v", permEv.Permissions[0])
	}

	ag.HandleBackendEvent(core.AgentBackendEvent{
		Kind:                 "permission_resolved",
		PermissionResolution: &agentport.PermissionResolveResult{PermissionID: "perm-1", Decision: "allow_once", Applied: true},
	})
	waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "permissions" && len(e.Permissions) == 0
	}, "permission cleared")

	// 6. Usage & mode change -> meta delta.
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "usage", InputTokens: 320, OutputTokens: 128})
	metaEv := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "meta" && e.Meta != nil && e.Meta.InputTokens == 320 && e.Meta.OutputTokens == 128
	}, "usage meta delta")
	if metaEv.Meta.OutputTokens != 128 {
		t.Fatalf("unexpected meta delta: %+v", metaEv.Meta)
	}

	// 7. Structural reset (Clear) -> full snapshot event.
	if err := ag.Clear(); err != nil {
		t.Fatalf("ag.Clear: %v", err)
	}
	resetEv := waitAgentEvent(t, evCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "snapshot" && e.Snapshot != nil && len(e.Snapshot.Items) == 0
	}, "clear structural snapshot")
	if resetEv.Snapshot == nil || len(resetEv.Snapshot.Items) != 0 {
		t.Fatalf("expected empty snapshot after clear: %+v", resetEv)
	}

	// 8. Resuming with exact current revision skips redundant initial snapshot.
	curRev := ag.Revision()
	resumedCh, cancelResumed, err := client.AgentStream.StreamAgent(ctx, agentPane.UID, curRev)
	if err != nil {
		t.Fatalf("StreamAgent(sinceRevision): %v", err)
	}
	defer cancelResumed()
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "step-2", Text: "resumed"})
	firstResumed := waitAgentEvent(t, resumedCh, func(e appport.AgentStreamEvent) bool {
		return e.Kind == "item" && e.Item != nil && e.Item.Text == "resumed"
	}, "resumed incremental item")
	if firstResumed.Kind == "snapshot" {
		t.Fatalf("expected incremental event without full snapshot when sinceRevision matched")
	}

	// 9. Clean cancellation closes channel.
	cancel()
	select {
	case _, open := <-evCh:
		for open {
			_, open = <-evCh
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for StreamAgent channel close")
	}
}

func TestWorkbenchSurface_SplitRatioPopupSyncInputAndSnapshotFields(t *testing.T) {
	mgr, _ := newPipeTestManager(t)
	client := server.NewLocalAppClient(mgr)
	ctx := context.Background()

	snap0, err := client.Queries.ListWorkspaces(ctx)
	if err != nil || len(snap0.Panes) == 0 {
		t.Fatalf("ListWorkspaces: %+v err=%v", snap0, err)
	}
	leftPane := snap0.Panes[0]
	rightPane, err := client.Layout.SplitPane(ctx, appport.SplitRequest{
		Target:    leftPane.UID,
		Direction: "right",
		Kind:      "terminal",
	})
	if err != nil {
		t.Fatalf("SplitPane: %v", err)
	}

	// Subscribe to layout.changed events to confirm SetSplitRatio publishes domain events.
	evCh, unsubEv := mgr.Kernel().Events().Subscribe(0, 32)
	defer unsubEv()

	// Clamp upper bound (0.99 -> 0.85) via LeftPaneID/RightPaneID.
	if err := client.Surface.SetSplitRatio(ctx, appport.SetSplitRatioRequest{
		LeftPaneID:  leftPane.PaneID,
		RightPaneID: rightPane.PaneID,
		Ratio:       0.99,
	}); err != nil {
		t.Fatalf("SetSplitRatio(0.99): %v", err)
	}
	readRootRatio := func() float64 {
		s, err := client.Queries.ListWorkspaces(ctx)
		if err != nil || len(s.Workspaces) == 0 || len(s.Workspaces[0].Tabs) == 0 || s.Workspaces[0].Tabs[0].Layout == nil {
			t.Fatalf("unexpected workspace snapshot: %+v err=%v", s, err)
		}
		return s.Workspaces[0].Tabs[0].Layout.Ratio
	}
	if got := readRootRatio(); math.Abs(got-0.85) > 1e-6 {
		t.Fatalf("upper clamped ratio = %v, want 0.85", got)
	}
	sawLayoutEv := false
	for deadline := time.After(time.Second); !sawLayoutEv; {
		select {
		case ev := <-evCh:
			if ev.Type == "layout.changed" {
				sawLayoutEv = true
			}
		case <-deadline:
			t.Fatal("expected layout.changed event from SetSplitRatio")
		}
	}

	// Clamp lower bound (0.01 -> 0.15) via Target + Axis.
	if err := client.Surface.SetSplitRatio(ctx, appport.SetSplitRatioRequest{
		Target: rightPane.UID,
		Axis:   "horizontal",
		Ratio:  0.01,
	}); err != nil {
		t.Fatalf("SetSplitRatio(0.01): %v", err)
	}
	if got := readRootRatio(); math.Abs(got-0.15) > 1e-6 {
		t.Fatalf("lower clamped ratio = %v, want 0.15", got)
	}

	// Exact interior ratio.
	if err := client.Surface.SetSplitRatio(ctx, appport.SetSplitRatioRequest{
		Target: leftPane.UID,
		Axis:   "horizontal",
		Ratio:  0.62,
	}); err != nil {
		t.Fatalf("SetSplitRatio(0.62): %v", err)
	}
	if got := readRootRatio(); math.Abs(got-0.62) > 1e-6 {
		t.Fatalf("interior ratio = %v, want 0.62", got)
	}

	// TogglePopup open -> hide -> show -> ClosePopup, checking WorkspaceInfo.Floating.
	popOpen, err := client.Surface.TogglePopup(ctx, appport.PopupRequest{
		Workspace: "w1",
		Title:     "scratch",
		WidthPct:  80,
		HeightPct: 70,
		Toggle:    true,
	})
	if err != nil {
		t.Fatalf("TogglePopup(open): %v", err)
	}
	if !popOpen.OK || !popOpen.Visible || popOpen.Floating == nil || popOpen.Floating.PaneUID == "" || popOpen.Floating.Title != "scratch" {
		t.Fatalf("unexpected popOpen: %+v", popOpen)
	}
	wsSnap, err := client.Queries.ListWorkspaces(ctx)
	if err != nil || len(wsSnap.Workspaces) == 0 || wsSnap.Workspaces[0].Floating == nil || !wsSnap.Workspaces[0].Floating.Visible {
		t.Fatalf("expected visible Floating in ListWorkspaces, got %+v err=%v", wsSnap, err)
	}
	// Verify StreamTerminal can target the floating popup by PaneUID!
	floatFrames, cancelFloat, err := client.TerminalStream.StreamTerminal(ctx, appport.TerminalStreamRequest{
		Target: popOpen.Floating.PaneUID,
		Width:  30,
		Height: 5,
	})
	if err != nil {
		t.Fatalf("StreamTerminal on floating popup: %v", err)
	}
	ff := waitTermFrame(t, floatFrames, func(f appport.TerminalFrame) bool { return f.Full }, "floating initial frame")
	if ff.PaneUID != popOpen.Floating.PaneUID {
		t.Fatalf("floating frame PaneUID=%q want %q", ff.PaneUID, popOpen.Floating.PaneUID)
	}
	cancelFloat()

	popHide, err := client.Surface.TogglePopup(ctx, appport.PopupRequest{Workspace: "w1", Toggle: true})
	if err != nil || popHide.Visible {
		t.Fatalf("expected TogglePopup to hide, got %+v err=%v", popHide, err)
	}
	wsSnap, _ = client.Queries.ListWorkspaces(ctx)
	if wsSnap.Workspaces[0].Floating == nil || wsSnap.Workspaces[0].Floating.Visible {
		t.Fatalf("expected hidden Floating in ListWorkspaces, got %+v", wsSnap.Workspaces[0].Floating)
	}

	if err := client.Surface.ClosePopup(ctx, "w1"); err != nil {
		t.Fatalf("ClosePopup: %v", err)
	}
	wsSnap, _ = client.Queries.ListWorkspaces(ctx)
	if wsSnap.Workspaces[0].Floating != nil {
		t.Fatalf("expected Floating == nil after ClosePopup, got %+v", wsSnap.Workspaces[0].Floating)
	}

	// ToggleSyncInput flips TabInfo.SyncInput true -> false.
	syncOn, err := client.Surface.ToggleSyncInput(ctx, "w1", "t1")
	if err != nil || !syncOn {
		t.Fatalf("ToggleSyncInput(on): enabled=%v err=%v", syncOn, err)
	}
	wsSnap, _ = client.Queries.ListWorkspaces(ctx)
	if !wsSnap.Workspaces[0].Tabs[0].SyncInput {
		t.Fatalf("expected TabInfo.SyncInput == true in ListWorkspaces")
	}
	syncOff, err := client.Surface.ToggleSyncInput(ctx, "w1", "t1")
	if err != nil || syncOff {
		t.Fatalf("ToggleSyncInput(off): enabled=%v err=%v", syncOff, err)
	}
	wsSnap, _ = client.Queries.ListWorkspaces(ctx)
	if wsSnap.Workspaces[0].Tabs[0].SyncInput {
		t.Fatalf("expected TabInfo.SyncInput == false in ListWorkspaces")
	}
}

func TestStreamAndSurface_RPCRoundTrip(t *testing.T) {
	mgr, starter := newPipeTestManager(t)
	disp := server.NewControlDispatcher(mgr)
	ctx := context.Background()

	// Create a terminal pane via RPC split so we have both Agent and Terminal panes.
	splitRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxSplit, mustMarshalJSON(t, daemon.MuxSplitRequest{
		Kind: "terminal",
		Axis: "horizontal",
	}))
	if err != nil {
		t.Fatalf("mux.split RPC: %v", err)
	}
	var splitResp daemon.MuxSplitResponse
	if err := json.Unmarshal(splitRaw, &splitResp); err != nil {
		t.Fatalf("unmarshal splitResp: %v", err)
	}
	termUID := splitResp.Pane.UID
	rec := starter.latest()
	rec.sess.Feed([]byte("\x1b[?1000h\x1b[?1006h\x1b[?1004hrpc-line-1\r\nrpc-line-2"))

	// 1. ActionMuxTermScrollback
	sbRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermScrollback, mustMarshalJSON(t, daemon.MuxTerminalScrollbackRequest{
		Target: termUID,
		Offset: 0,
		Limit:  10,
	}))
	if err != nil {
		t.Fatalf("ActionMuxTermScrollback: %v", err)
	}
	var sbPage daemon.MuxTerminalScrollbackPage
	if err := json.Unmarshal(sbRaw, &sbPage); err != nil {
		t.Fatalf("unmarshal scrollback: %v", err)
	}
	if sbPage.PaneUID != termUID || len(sbPage.Rows) == 0 || !strings.Contains(joinRowText(sbPage.Rows[0]), "rpc-line-1") {
		t.Fatalf("unexpected scrollback RPC page: %+v", sbPage)
	}

	// 2. ActionMuxTermMouse & ActionMuxTermFocus
	rec.buf.Reset()
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermMouse, mustMarshalJSON(t, daemon.MuxTerminalMouseRequest{
		Target: termUID,
		Kind:   "press",
		Button: 1,
		X:      2,
		Y:      1,
	})); err != nil {
		t.Fatalf("ActionMuxTermMouse: %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[<0;3;2M")

	rec.buf.Reset()
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermFocus, mustMarshalJSON(t, daemon.MuxTerminalFocusRequest{
		Target:  termUID,
		Focused: true,
	})); err != nil {
		t.Fatalf("ActionMuxTermFocus: %v", err)
	}
	waitBufContains(t, rec.buf, "\x1b[I")

	// 3. ActionMuxTermTabs / NewTab / SwitchTab / RestartTab / CloseTab
	newTabRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermNewTab, mustMarshalJSON(t, daemon.MuxTerminalTabsRequest{
		Target: termUID,
		Title:  "worker",
	}))
	if err != nil {
		t.Fatalf("ActionMuxTermNewTab: %v", err)
	}
	var newTabResp daemon.MuxTerminalNewTabResponse
	if err := json.Unmarshal(newTabRaw, &newTabResp); err != nil {
		t.Fatalf("unmarshal newTabResp: %v", err)
	}
	if newTabResp.Tab.Index != 1 || newTabResp.Tab.Title != "worker" {
		t.Fatalf("unexpected newTabResp: %+v", newTabResp)
	}

	tabsRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermTabs, mustMarshalJSON(t, daemon.MuxTerminalTabsRequest{Target: termUID}))
	if err != nil {
		t.Fatalf("ActionMuxTermTabs: %v", err)
	}
	var tabsResp daemon.MuxTerminalTabsResponse
	if err := json.Unmarshal(tabsRaw, &tabsResp); err != nil {
		t.Fatalf("unmarshal tabsResp: %v", err)
	}
	if len(tabsResp.Tabs) != 2 {
		t.Fatalf("expected 2 term tabs via RPC, got %+v", tabsResp.Tabs)
	}
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermSwitchTab, mustMarshalJSON(t, daemon.MuxTerminalTabsRequest{Target: termUID, TabIndex: 0})); err != nil {
		t.Fatalf("ActionMuxTermSwitchTab: %v", err)
	}
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermRestartTab, mustMarshalJSON(t, daemon.MuxTerminalTabsRequest{Target: termUID})); err != nil {
		t.Fatalf("ActionMuxTermRestartTab: %v", err)
	}
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxTermCloseTab, mustMarshalJSON(t, daemon.MuxTerminalTabsRequest{Target: termUID, TabIndex: 1})); err != nil {
		t.Fatalf("ActionMuxTermCloseTab: %v", err)
	}

	// 4. ActionMuxSetSplitRatio + ActionMuxPopup + ActionMuxSyncInput
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxSetSplitRatio, mustMarshalJSON(t, daemon.MuxSetSplitRatioRequest{
		Target: termUID,
		Axis:   "horizontal",
		Ratio:  0.40,
	})); err != nil {
		t.Fatalf("ActionMuxSetSplitRatio: %v", err)
	}
	popRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxPopup, mustMarshalJSON(t, daemon.MuxPopupRequest{
		Target: "w1",
		Title:  "rpc-popup",
		Toggle: true,
	}))
	if err != nil {
		t.Fatalf("ActionMuxPopup: %v", err)
	}
	var popResp daemon.MuxPopupResponse
	if err := json.Unmarshal(popRaw, &popResp); err != nil {
		t.Fatalf("unmarshal popResp: %v", err)
	}
	if !popResp.OK || !popResp.Visible || popResp.Pane == nil || popResp.Pane.UID == "" {
		t.Fatalf("unexpected popResp: %+v", popResp)
	}
	syncRaw, err := disp.HandleControlRPC(ctx, daemon.ActionMuxSyncInput, mustMarshalJSON(t, daemon.MuxSyncInputRequest{
		Target: "w1:t1",
		Mode:   "toggle",
	}))
	if err != nil {
		t.Fatalf("ActionMuxSyncInput: %v", err)
	}
	var syncResp daemon.MuxSyncInputResponse
	if err := json.Unmarshal(syncRaw, &syncResp); err != nil {
		t.Fatalf("unmarshal syncResp: %v", err)
	}
	if !syncResp.OK || !syncResp.SyncInput {
		t.Fatalf("unexpected syncResp: %+v", syncResp)
	}

	// 5. SubscribeHandler round-trip for SubscribeKindTerminal & SubscribeKindAgent.
	subHandler := muxrpc.NewSubscribeHandler(disp)
	termSubCtx, termSubCancel := context.WithCancel(ctx)
	var termReady bool
	var gotTermFrames []appport.TerminalFrame
	termInitCh := make(chan struct{})
	var termInitOnce sync.Once
	termDone := make(chan error, 1)
	go func() {
		termDone <- subHandler.HandleSubscribeRPC(termSubCtx, mustMarshalJSON(t, daemon.MuxSubscribeRequest{
			Kind:   daemon.SubscribeKindTerminal,
			Target: termUID,
			Width:  36,
			Height: 5,
			MaxFPS: 60,
		}), func(raw json.RawMessage) error {
			if len(raw) == 0 {
				termReady = true
				return nil
			}
			var f appport.TerminalFrame
			if err := json.Unmarshal(raw, &f); err != nil {
				return err
			}
			gotTermFrames = append(gotTermFrames, f)
			if len(gotTermFrames) == 1 {
				termInitOnce.Do(func() { close(termInitCh) })
			}
			if len(gotTermFrames) >= 2 {
				termSubCancel()
			}
			return nil
		})
	}()

	select {
	case <-termInitCh:
	case <-time.After(3 * time.Second):
		termSubCancel()
		t.Fatal("timed out waiting for initial terminal frame from SubscribeHandler")
	}
	restartedSess, ok := mgr.Kernel().PaneTerminalSession(splitResp.Pane.PaneID)
	if !ok || restartedSess == nil {
		t.Fatal("expected active terminal session for termUID")
	}
	restartedSess.Feed([]byte("hello-over-rpc"))
	mgr.PublishPaneOutput(splitResp.Pane.WorkspaceID, splitResp.Pane.TabID, splitResp.Pane.PaneID)

	select {
	case err := <-termDone:
		if err != nil {
			t.Fatalf("HandleSubscribeRPC(terminal) error: %v", err)
		}
	case <-time.After(3 * time.Second):
		termSubCancel()
		t.Fatal("timed out waiting for SubscribeHandler(terminal)")
	}
	if !termReady || len(gotTermFrames) < 2 || !gotTermFrames[0].Full || gotTermFrames[1].Full {
		t.Fatalf("unexpected terminal SubscribeHandler frames (ready=%v): %+v", termReady, gotTermFrames)
	}

	// Direct SubscribeHandler round-trip for SubscribeKindAgent.
	listSnap := mgr.Kernel().SnapshotWorkspaces("", core.PaneAgent)
	agentUID := listSnap.Workspaces[0].Panes[0].UID
	agentPaneID := listSnap.Workspaces[0].Panes[0].PaneID
	ag, _ := mgr.Kernel().PaneAgent(agentPaneID)

	directAgentCtx, directAgentCancel := context.WithCancel(ctx)
	var directAgentReady bool
	var directAgentEvs []appport.AgentStreamEvent
	directInitCh := make(chan struct{})
	var directInitOnce sync.Once
	directItemCh := make(chan struct{})
	var directItemOnce sync.Once
	directAgentDone := make(chan error, 1)
	go func() {
		directAgentDone <- subHandler.HandleSubscribeRPC(directAgentCtx, mustMarshalJSON(t, daemon.MuxSubscribeRequest{
			Kind:   daemon.SubscribeKindAgent,
			Target: agentUID,
		}), func(raw json.RawMessage) error {
			if len(raw) == 0 {
				directAgentReady = true
				return nil
			}
			var ev appport.AgentStreamEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				return err
			}
			directAgentEvs = append(directAgentEvs, ev)
			if ev.Kind == "snapshot" {
				directInitOnce.Do(func() { close(directInitCh) })
			}
			if ev.Kind == "item" && ev.Item != nil && ev.Item.Text == "direct" {
				directItemOnce.Do(func() { close(directItemCh) })
			}
			if ev.Kind == "delta" && ev.AppendText == "-delta" {
				directAgentCancel()
			}
			return nil
		})
	}()
	select {
	case <-directInitCh:
	case <-time.After(3 * time.Second):
		directAgentCancel()
		t.Fatal("timed out waiting for initial SubscribeHandler(agent) snapshot")
	}
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "m-direct", Text: "direct"})
	select {
	case <-directItemCh:
	case <-time.After(3 * time.Second):
		directAgentCancel()
		t.Fatal("timed out waiting for direct SubscribeHandler(agent) item")
	}
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "m-direct", Text: "-delta"})
	select {
	case err := <-directAgentDone:
		if err != nil {
			t.Fatalf("HandleSubscribeRPC(agent) error: %v", err)
		}
	case <-time.After(3 * time.Second):
		directAgentCancel()
		t.Fatal("timed out waiting for SubscribeHandler(agent)")
	}
	if !directAgentReady || len(directAgentEvs) < 2 {
		t.Fatalf("unexpected direct agent SubscribeHandler events (ready=%v): %+v", directAgentReady, directAgentEvs)
	}

	// 6. Full remote daemon.Server + daemon.SubscribeWithReady for SubscribeKindTerminal & SubscribeKindAgent.
	ep, meta := testParityEndpoint(t, "", "stream-rpc-test")
	srv, err := daemon.NewServer("stream-rpc-test", ep, meta, "", "test", mgr.Root())
	if err != nil {
		t.Fatalf("daemon.NewServer: %v", err)
	}
	srv.SetControlHandler(disp.HandleControlRPC)
	srv.SetSubscribeHandler(disp.HandleSubscribeRPC)
	srv.Start(0)
	defer srv.Close()

	// Remote terminal stream over daemon.SubscribeWithReady.
	remoteTermCtx, remoteTermCancel := context.WithCancel(ctx)
	var remoteTermFrames []appport.TerminalFrame
	var remoteTermMu sync.Mutex
	remoteTermReady := make(chan struct{})
	remoteTermInit := make(chan struct{})
	var remoteTermInitOnce sync.Once
	remoteTermDone := make(chan error, 1)
	go func() {
		remoteTermDone <- daemon.SubscribeWithReady(remoteTermCtx, ep, daemon.MuxSubscribeRequest{
			Kind:   daemon.SubscribeKindTerminal,
			Target: termUID,
			Width:  36,
			Height: 5,
			MaxFPS: 60,
		}, func() {
			close(remoteTermReady)
		}, func(raw json.RawMessage) error {
			var f appport.TerminalFrame
			if err := json.Unmarshal(raw, &f); err != nil {
				return err
			}
			remoteTermMu.Lock()
			remoteTermFrames = append(remoteTermFrames, f)
			n := len(remoteTermFrames)
			remoteTermMu.Unlock()
			if n == 1 {
				remoteTermInitOnce.Do(func() { close(remoteTermInit) })
			}
			if n >= 2 {
				remoteTermCancel()
			}
			return nil
		})
	}()
	select {
	case <-remoteTermReady:
	case err := <-remoteTermDone:
		t.Fatalf("SubscribeWithReady(terminal) exited before ready: %v", err)
	case <-time.After(3 * time.Second):
		remoteTermCancel()
		t.Fatal("timed out waiting for SubscribeWithReady(terminal)")
	}
	select {
	case <-remoteTermInit:
	case <-time.After(3 * time.Second):
		remoteTermCancel()
		t.Fatal("timed out waiting for initial remote terminal frame")
	}
	restartedSess.Feed([]byte("\r\nremote-dirty-row"))
	mgr.PublishPaneOutput(splitResp.Pane.WorkspaceID, splitResp.Pane.TabID, splitResp.Pane.PaneID)
	select {
	case err := <-remoteTermDone:
		if err != nil && remoteTermCtx.Err() == nil {
			t.Fatalf("SubscribeWithReady(terminal) error: %v", err)
		}
	case <-time.After(3 * time.Second):
		remoteTermCancel()
		t.Fatal("timed out waiting for remote terminal dirty frame")
	}
	remoteTermMu.Lock()
	if len(remoteTermFrames) < 2 || !remoteTermFrames[0].Full || remoteTermFrames[1].Full {
		remoteTermMu.Unlock()
		t.Fatalf("unexpected remote terminal frames: %+v", remoteTermFrames)
	}
	remoteTermMu.Unlock()

	agentSubCtx, agentSubCancel := context.WithCancel(ctx)
	var agentEvs []appport.AgentStreamEvent
	var agentMu sync.Mutex
	readyCh := make(chan struct{})
	sawFirstItemCh := make(chan struct{})
	var sawFirstItemOnce sync.Once
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- daemon.SubscribeWithReady(agentSubCtx, ep, daemon.MuxSubscribeRequest{
			Kind:   daemon.SubscribeKindAgent,
			Target: agentUID,
		}, func() {
			close(readyCh)
		}, func(raw json.RawMessage) error {
			var ev appport.AgentStreamEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				return err
			}
			agentMu.Lock()
			agentEvs = append(agentEvs, ev)
			if ev.Kind == "item" && ev.Item != nil && ev.Item.Text == "hello" {
				sawFirstItemOnce.Do(func() { close(sawFirstItemCh) })
			}
			done := ev.Kind == "delta" && ev.AppendText == " remote"
			agentMu.Unlock()
			if done {
				agentSubCancel()
			}
			return nil
		})
	}()

	select {
	case <-readyCh:
	case err := <-agentDone:
		t.Fatalf("SubscribeWithReady(agent) exited before ready: %v", err)
	case <-time.After(3 * time.Second):
		agentSubCancel()
		t.Fatal("timed out waiting for SubscribeWithReady(agent)")
	}

	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "m-rpc", Text: "hello"})
	select {
	case <-sawFirstItemCh:
	case <-time.After(3 * time.Second):
		agentSubCancel()
		t.Fatal("timed out waiting for first remote agent item")
	}
	ag.HandleBackendEvent(core.AgentBackendEvent{Kind: "text_delta", MessageID: "m-rpc", Text: " remote"})

	select {
	case err := <-agentDone:
		if err != nil && agentSubCtx.Err() == nil {
			t.Fatalf("SubscribeWithReady(agent) error: %v", err)
		}
	case <-time.After(3 * time.Second):
		agentSubCancel()
		t.Fatal("timed out waiting for remote agent delta over daemon.SubscribeWithReady")
	}

	agentMu.Lock()
	defer agentMu.Unlock()
	var sawSnap, sawItem, sawDelta bool
	for _, ev := range agentEvs {
		switch ev.Kind {
		case "snapshot":
			sawSnap = true
		case "item":
			if ev.Item != nil && ev.Item.Text == "hello" {
				sawItem = true
			}
		case "delta":
			if ev.AppendText == " remote" {
				sawDelta = true
			}
		}
	}
	if !sawSnap || !sawItem || !sawDelta {
		t.Fatalf("expected snapshot+item+delta over daemon.SubscribeWithReady, got %+v", agentEvs)
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	return b
}
