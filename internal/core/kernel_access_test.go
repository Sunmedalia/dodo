package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/session"
)

func newKernelTestManager(t *testing.T) (*WorkspaceManager, *Kernel) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Default()
	cfg.ExtraPaths = []string{"/opt/custom/bin"}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      cfg,
		Version:     "1.2.3-test",
		BuildID:     "build-abc",
		DaemonID:    "dm_test01",
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })
	return mgr, mgr.Kernel()
}

func TestKernelNilSafety(t *testing.T) {
	t.Parallel()
	var nilMgr *WorkspaceManager
	if got := nilMgr.Kernel(); got != nil {
		t.Fatalf("expected nil Kernel for nil manager, got %v", got)
	}
	var k *Kernel
	if k.Root() != "" || k.DaemonID() != "" || k.Version() != "" || k.BuildID() != "" {
		t.Fatal("expected empty identity fields on nil Kernel")
	}
	if k.ActiveWorkspaceID() != 0 || k.LastPaneID() != 0 || k.WorkspaceCount() != 0 || k.StructuralRevision() != 0 {
		t.Fatal("expected zero counters on nil Kernel")
	}
	if k.Events() != nil || k.Backend() != nil || k.ToolResolver() != nil {
		t.Fatal("expected nil handles on nil Kernel")
	}
	if _, err := k.ResolvePaneTarget(""); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable, got %v", err)
	}
	if _, err := k.SplitPane(KernelSplitOptions{}); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable, got %v", err)
	}
	if _, err := k.CapturePane(KernelCaptureRequest{}); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable, got %v", err)
	}
	if _, err := k.SnapshotWorkspace(""); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable, got %v", err)
	}
	if !k.CanDeliverGroupEvent(events.Event{Type: "pane.created"}, "", "", "") {
		t.Fatal("expected non-group events to pass nil Kernel delivery check")
	}
	if k.CanDeliverGroupEvent(events.Event{Type: "group.message"}, "pn_12345678", "", "") {
		t.Fatal("expected group event with caller identity to fail closed on nil Kernel")
	}
}

func TestKernelIdentityConfigEventsAndEnv(t *testing.T) {
	t.Parallel()
	mgr, k := newKernelTestManager(t)

	if k.Root() != mgr.Root() {
		t.Fatalf("Root = %q, want %q", k.Root(), mgr.Root())
	}
	if k.DaemonID() != "dm_test01" || k.Version() != "1.2.3-test" || k.BuildID() != "build-abc" {
		t.Fatalf("unexpected identity: daemon=%q ver=%q build=%q", k.DaemonID(), k.Version(), k.BuildID())
	}
	if k.ActiveWorkspaceID() != 1 || k.WorkspaceCount() != 1 {
		t.Fatalf("unexpected workspace state: active=%d count=%d", k.ActiveWorkspaceID(), k.WorkspaceCount())
	}

	// ExtraPaths must return a defensive copy.
	paths := k.ExtraPaths()
	if len(paths) != 1 || paths[0] != "/opt/custom/bin" {
		t.Fatalf("unexpected ExtraPaths: %v", paths)
	}
	paths[0] = "/mutated"
	if got := k.ExtraPaths(); got[0] != "/opt/custom/bin" {
		t.Fatalf("ExtraPaths was mutated through returned slice: %v", got)
	}

	// Config update and reload.
	cfg := k.Config()
	cfg.UserName = "alice"
	k.UpdateConfig(cfg)
	if got := k.Config().UserName; got != "alice" {
		t.Fatalf("Config.UserName = %q, want alice", got)
	}
	k.ReloadConfig(cfg)
	if k.Backend() == nil {
		t.Fatal("expected non-nil Backend")
	}

	// Event bus, counters, and DiagnosticsMeta.
	if k.Events() == nil {
		t.Fatal("expected non-nil Events bus")
	}
	seqBefore := k.CurrentEventSeq()
	k.PublishEvent(events.Event{Type: "custom.test", WorkspaceID: 1, Detail: "hi"})
	if k.CurrentEventSeq() <= seqBefore {
		t.Fatalf("expected event seq to advance after PublishEvent: before=%d after=%d", seqBefore, k.CurrentEventSeq())
	}
	if got := k.RecordEventSeqGap(); got != 1 || k.EventSeqGapCount() != 1 {
		t.Fatalf("unexpected seq gap count: %d / %d", got, k.EventSeqGapCount())
	}
	if got := k.RecordEventDaemonChange(); got != 1 || k.EventDaemonChangeCount() != 1 {
		t.Fatalf("unexpected daemon change count: %d / %d", got, k.EventDaemonChangeCount())
	}
	meta := k.DiagnosticsMeta()
	if meta.Version != "1.2.3-test" || meta.BuildID != "build-abc" || meta.DaemonID != "dm_test01" ||
		meta.Workspaces != 1 || meta.EventSeqGapCount != 1 || meta.DaemonChangeCount != 1 || meta.CurrentEventSeq == 0 {
		t.Fatalf("unexpected DiagnosticsMeta: %+v", meta)
	}

	// PaneMuxEnv and WorkspaceRootMap / FindWorkspaceByRoot.
	rp, err := k.ResolvePaneTarget("")
	if err != nil {
		t.Fatalf("ResolvePaneTarget active: %v", err)
	}
	env := k.PaneMuxEnv(rp.WorkspaceID, rp.PaneID)
	joined := strings.Join(env, "\n")
	for _, want := range []string{"DODO_WORKSPACE_ID=1", "DODO_WORKSPACE_REF=w1", "DODO_DAEMON_ID=dm_test01", "DODO_PANE_UID=" + rp.PaneUID} {
		if !strings.Contains(joined, want) {
			t.Fatalf("PaneMuxEnv missing %q in %v", want, env)
		}
	}

	rootMap := k.WorkspaceRootMap()
	if ref, ok := rootMap[filepath.Clean(k.Root())]; !ok || ref.ID != 1 || ref.Ref != "w1" {
		t.Fatalf("WorkspaceRootMap missing main root: %+v", rootMap)
	}
	if ref, ok := k.FindWorkspaceByRoot(k.Root()); !ok || ref.ID != 1 {
		t.Fatalf("FindWorkspaceByRoot failed: ref=%+v ok=%v", ref, ok)
	}

	// Narrow service accessors.
	if k.Sessions() == nil || k.Inbox() == nil || k.Groups() == nil ||
		k.Orchestration() == nil || k.Git() == nil || k.Layouts() == nil || k.Queries() == nil {
		t.Fatal("expected all narrow core service accessors to be non-nil")
	}

	// NewSessionAutoSaverWithCallback & PermissionToAppPort.
	var saved atomic.Int32
	saver := NewSessionAutoSaverWithCallback(func(ui *WorkbenchUIState) error {
		saved.Add(1)
		return nil
	}, func() *WorkbenchUIState { return &WorkbenchUIState{} }, nil, 10*time.Millisecond, time.Hour)
	saver.Start()
	saver.MarkDirty()
	if err := saver.StopAndFlush(); err != nil {
		t.Fatalf("StopAndFlush: %v", err)
	}
	if saved.Load() == 0 {
		t.Fatal("expected NewSessionAutoSaverWithCallback to invoke saveFn on flush")
	}
	permItem := PermissionToAppPort(1, rp.PaneID, &PendingPermission{ID: "perm-1", Title: "Allow shell"})
	if permItem.ID != "perm-1" || permItem.WorkspaceID != 1 || permItem.PaneID != rp.PaneID {
		t.Fatalf("unexpected PermissionToAppPort: %+v", permItem)
	}
}

func TestKernelTargetResolution(t *testing.T) {
	t.Parallel()
	_, k := newKernelTestManager(t)

	agentPane, err := k.ResolvePaneTarget("")
	if err != nil {
		t.Fatalf("ResolvePaneTarget active: %v", err)
	}
	termInfo, err := k.SplitPane(KernelSplitOptions{
		Target:   agentPane.StableTarget(),
		Axis:     SplitHorizontal,
		Kind:     PaneTerminal,
		TermOpts: KernelTerminalSpawnOpts{Title: "build-shell"},
	})
	if err != nil {
		t.Fatalf("SplitPane: %v", err)
	}

	// Verify UID, scoped ref, relative, predicate, and title lookups.
	cases := []struct {
		target string
		wantID int
	}{
		{"", termInfo.PaneID},
		{".", termInfo.PaneID},
		{"active", termInfo.PaneID},
		{termInfo.UID, termInfo.PaneID},
		{termInfo.Ref, termInfo.PaneID},
		{"uid:" + agentPane.PaneUID, agentPane.PaneID},
		{"ref:" + agentPane.PaneRef, agentPane.PaneID},
		{"last", agentPane.PaneID},
		{"next", agentPane.PaneID},
		{"prev", agentPane.PaneID},
		{"kind:agent", agentPane.PaneID},
		{"kind:terminal", termInfo.PaneID},
		{"title:build-shell", termInfo.PaneID},
		{"w1:term", termInfo.PaneID},
		{"w1:build-shell", termInfo.PaneID},
	}
	for _, tc := range cases {
		got, err := k.ResolvePaneTarget(tc.target)
		if err != nil {
			t.Fatalf("ResolvePaneTarget(%q): %v", tc.target, err)
		}
		if got.PaneID != tc.wantID {
			t.Fatalf("ResolvePaneTarget(%q) = p%d, want p%d", tc.target, got.PaneID, tc.wantID)
		}
	}

	// Reject bare numeric and unscoped pN / tN targets with CodeInvalidArgument.
	for _, bad := range []string{"1", "p1", "t1", "w1:1", "uid:bad:val", "ref:invalid"} {
		if _, err := k.ResolvePaneTarget(bad); !appport.IsCode(err, appport.CodeInvalidArgument) {
			t.Fatalf("ResolvePaneTarget(%q): expected CodeInvalidArgument, got %v", bad, err)
		}
	}
	// Missing targets return CodeNotFound.
	for _, missing := range []string{"w99", "w1:t9:p9", "pn_deadbeef", "nonexistent-pane"} {
		if _, err := k.ResolvePaneTarget(missing); !appport.IsCode(err, appport.CodeNotFound) {
			t.Fatalf("ResolvePaneTarget(%q): expected CodeNotFound, got %v", missing, err)
		}
	}

	// Ambiguous duplicate tab titles rejected strictly.
	if _, _, err := k.CreateTab(KernelCreateTabOptions{Workspace: "w1", Kind: PaneTerminal, Title: "dup"}); err != nil {
		t.Fatalf("CreateTab 1: %v", err)
	}
	if _, _, err := k.CreateTab(KernelCreateTabOptions{Workspace: "w1", Kind: PaneTerminal, Title: "dup"}); err != nil {
		t.Fatalf("CreateTab 2: %v", err)
	}
	if _, _, err := k.ResolveWorkspaceAndTab("w1", "dup"); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected ambiguous tab error (CodeInvalidArgument), got %v", err)
	}

	// ResolvePaneForIO and ResolveExecEnv.
	ioPane, err := k.ResolvePaneForIO(agentPane.StableTarget())
	if err != nil || ioPane.Agent == nil || ioPane.Pane.PaneID != agentPane.PaneID {
		t.Fatalf("ResolvePaneForIO failed: ioPane=%+v err=%v", ioPane, err)
	}
	execEnv, err := k.ResolveExecEnv(termInfo.Ref)
	if err != nil || execEnv.WorkspaceID != 1 || execEnv.PaneID != termInfo.PaneID || execEnv.CWD == "" || len(execEnv.MuxEnv) == 0 {
		t.Fatalf("ResolveExecEnv failed: env=%+v err=%v", execEnv, err)
	}
}

func TestKernelSnapshotsCaptureAndLayoutDump(t *testing.T) {
	t.Parallel()
	_, k := newKernelTestManager(t)

	term, err := k.SplitPane(KernelSplitOptions{
		Target:   "",
		Axis:     SplitHorizontal,
		Kind:     PaneTerminal,
		TermOpts: KernelTerminalSpawnOpts{Title: "logs"},
	})
	if err != nil {
		t.Fatalf("SplitPane terminal: %v", err)
	}
	if _, err := k.SplitPane(KernelSplitOptions{Target: term.UID, Axis: SplitVertical, Kind: PaneDiff}); err != nil {
		t.Fatalf("SplitPane diff: %v", err)
	}
	if _, err := k.SplitPane(KernelSplitOptions{Target: term.UID, Axis: SplitVertical, Kind: PaneConfig}); err != nil {
		t.Fatalf("SplitPane config: %v", err)
	}

	list := k.SnapshotWorkspaces("", "")
	if list.DaemonID != "dm_test01" || len(list.Workspaces) != 1 || len(list.Workspaces[0].Panes) != 4 {
		t.Fatalf("unexpected SnapshotWorkspaces: %+v", list)
	}
	onlyTerms := k.SnapshotWorkspaces("w1", PaneTerminal)
	if len(onlyTerms.Workspaces) != 1 || len(onlyTerms.Workspaces[0].Panes) != 1 || onlyTerms.Workspaces[0].Panes[0].PaneID != term.PaneID {
		t.Fatalf("unexpected kind-filtered snapshot: %+v", onlyTerms)
	}
	wsInfo, err := k.SnapshotWorkspaceByID(1)
	if err != nil || wsInfo.ID != 1 || len(wsInfo.Tabs) != 1 {
		t.Fatalf("SnapshotWorkspaceByID failed: info=%+v err=%v", wsInfo, err)
	}
	apInfo, err := k.WorkspaceAppPortInfo(1)
	if err != nil || apInfo.ID != 1 || apInfo.Ref != "w1" {
		t.Fatalf("WorkspaceAppPortInfo failed: info=%+v err=%v", apInfo, err)
	}
	wsID, tabs, err := k.SnapshotTabs("w1")
	if err != nil || wsID != 1 || len(tabs) != 1 || tabs[0].Layout == nil {
		t.Fatalf("SnapshotTabs failed: wsID=%d tabs=%+v err=%v", wsID, tabs, err)
	}
	tabSnap, paneSnap, err := k.SnapshotTabByID(1, tabs[0].ID, term.PaneID)
	if err != nil || tabSnap.ID != tabs[0].ID || paneSnap.PaneID != term.PaneID {
		t.Fatalf("SnapshotTabByID failed: tab=%+v pane=%+v err=%v", tabSnap, paneSnap, err)
	}

	// CapturePane across pane kinds + SinceSeq fast path.
	agCap, err := k.CapturePane(KernelCaptureRequest{Target: "kind:agent"})
	if err != nil || agCap.AgentSnapshot == nil {
		t.Fatalf("CapturePane agent failed: cap=%+v err=%v", agCap, err)
	}
	cfgCap, err := k.CapturePane(KernelCaptureRequest{Target: "kind:config"})
	if err != nil || cfgCap.Text != "Native Agent Settings" {
		t.Fatalf("CapturePane config failed: cap=%+v err=%v", cfgCap, err)
	}
	if agCap.FeedSeq > 0 {
		unchanged, err := k.CapturePane(KernelCaptureRequest{Target: "kind:agent", SinceSeq: agCap.FeedSeq})
		if err != nil || !unchanged.UnchangedBySeq {
			t.Fatalf("expected SinceSeq fast unchanged capture, got %+v err=%v", unchanged, err)
		}
	}

	// SnapshotWorkspacePS & TerminalShellPIDs & DumpWorkspaceLayoutSpec.
	ps, err := k.SnapshotWorkspacePS("")
	if err != nil || len(ps.Workspaces) != 1 || ps.Workspaces[0].PaneCount != 4 {
		t.Fatalf("SnapshotWorkspacePS failed: ps=%+v err=%v", ps, err)
	}
	daemonID, root, pids, err := k.TerminalShellPIDs("w1")
	if err != nil || daemonID != "dm_test01" || root == "" || len(pids) != 0 {
		t.Fatalf("TerminalShellPIDs failed: daemon=%q root=%q pids=%v err=%v", daemonID, root, pids, err)
	}
	spec, err := k.DumpWorkspaceLayoutSpec("w1")
	if err != nil || len(spec.Tabs) != 1 || spec.Tabs[0].Layout == nil {
		t.Fatalf("DumpWorkspaceLayoutSpec failed: spec=%+v err=%v", spec, err)
	}
}

func TestKernelMutationsEndToEnd(t *testing.T) {
	t.Parallel()
	mgr, k := newKernelTestManager(t)
	ctx := context.Background()

	// Create file in workspace root for OpenFileInPane test.
	samplePath := filepath.Join(k.Root(), "hello.txt")
	if err := os.WriteFile(samplePath, []byte("hello kernel\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	first, err := k.ResolvePaneTarget("")
	if err != nil {
		t.Fatal(err)
	}

	// SplitPane with Focus=false keeps previous active pane focused.
	noFocus := false
	second, err := k.SplitPane(KernelSplitOptions{
		Target:   first.StableTarget(),
		Axis:     SplitHorizontal,
		Kind:     PaneTerminal,
		Focus:    &noFocus,
		TermOpts: KernelTerminalSpawnOpts{Title: "worker-term"},
	})
	if err != nil {
		t.Fatalf("SplitPane: %v", err)
	}
	if cur, _ := k.ResolvePaneTarget(""); cur.PaneID != first.PaneID {
		t.Fatalf("expected Focus=false to keep p%d focused, got p%d", first.PaneID, cur.PaneID)
	}

	// FocusTarget, ZoomPane, ResizePaneLayout, BalanceLayout, ApplyLayoutPreset.
	if focused, err := k.FocusTarget(second.UID); err != nil || focused.PaneID != second.PaneID {
		t.Fatalf("FocusTarget failed: %+v err=%v", focused, err)
	}
	if k.LastPaneID() != first.PaneID {
		t.Fatalf("LastPaneID = %d, want %d", k.LastPaneID(), first.PaneID)
	}
	z, err := k.ZoomPane(second.UID, "on")
	if err != nil || !z.Zoomed || z.ZoomedPaneID != second.PaneID {
		t.Fatalf("ZoomPane on failed: %+v err=%v", z, err)
	}
	z, err = k.ZoomPane(second.UID, "off")
	if err != nil || z.Zoomed {
		t.Fatalf("ZoomPane off failed: %+v err=%v", z, err)
	}
	if _, _, err := k.ResizePaneLayout(second.UID, DirLeft, 0.1); err != nil {
		t.Fatalf("ResizePaneLayout: %v", err)
	}
	if _, err := k.ResizeTerminalPane(second.UID, 0, 24); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for invalid dims, got %v", err)
	}
	if _, err := k.BalanceLayout("w1"); err != nil {
		t.Fatalf("BalanceLayout: %v", err)
	}
	if _, _, err := k.ApplyLayoutPreset("w1", "active", PresetEvenV); err != nil {
		t.Fatalf("ApplyLayoutPreset: %v", err)
	}

	// Hide, Show, TogglePaneKind, RenamePaneTarget, SwapPaneTargets, SwapPaneIDs.
	if _, err := k.HidePaneTarget(second.UID); err != nil {
		t.Fatalf("HidePaneTarget: %v", err)
	}
	if _, err := k.ShowPaneTarget(second.UID); err != nil {
		t.Fatalf("ShowPaneTarget: %v", err)
	}
	if _, act, err := k.TogglePaneKind("w1", PaneTerminal); err != nil || act != "hidden" {
		t.Fatalf("TogglePaneKind hide: act=%q err=%v", act, err)
	}
	if _, act, err := k.TogglePaneKind("w1", PaneTerminal); err != nil || act != "shown" {
		t.Fatalf("TogglePaneKind show: act=%q err=%v", act, err)
	}
	renamed, err := k.RenamePaneTarget(second.UID, "renamed-term")
	if err != nil || renamed.CustomTitle != "renamed-term" {
		t.Fatalf("RenamePaneTarget: %+v err=%v", renamed, err)
	}
	if _, err := k.SwapPaneTargets(first.PaneUID, second.UID); err != nil {
		t.Fatalf("SwapPaneTargets: %v", err)
	}
	if err := k.SwapPaneIDs(first.PaneID, second.PaneID); err != nil {
		t.Fatalf("SwapPaneIDs: %v", err)
	}

	// RespawnPaneTarget (works on terminal, fails on non-terminal).
	if _, err := k.RespawnPaneTarget(second.UID, false); err != nil {
		t.Fatalf("RespawnPaneTarget terminal: %v", err)
	}
	if _, err := k.RespawnPaneTarget(first.PaneUID, false); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument respawning agent pane, got %v", err)
	}

	// OpenFileInPane.
	if fp, rel, err := k.OpenFileInPane(ctx, "", "hello.txt"); err != nil || fp.Kind != PaneFiles || rel != "hello.txt" {
		t.Fatalf("OpenFileInPane: fp=%+v rel=%q err=%v", fp, rel, err)
	}

	// SetSyncInput & Popup.
	if _, _, on, err := k.SetSyncInput("w1", "on"); err != nil || !on {
		t.Fatalf("SetSyncInput on: on=%v err=%v", on, err)
	}
	if _, _, on, err := k.SetSyncInput("w1", "toggle"); err != nil || on {
		t.Fatalf("SetSyncInput toggle: on=%v err=%v", on, err)
	}
	pop, err := k.Popup(KernelPopupOptions{Target: "w1", Title: "scratch"})
	if err != nil || !pop.Visible {
		t.Fatalf("Popup open: %+v err=%v", pop, err)
	}
	popClosed, err := k.Popup(KernelPopupOptions{Target: "w1", Close: true})
	if err != nil || popClosed.Visible {
		t.Fatalf("Popup close: %+v err=%v", popClosed, err)
	}

	// Busy safety guard on ClosePaneTarget.
	mgr.mu.Lock()
	if p := mgr.workspaces[0].Panes[second.PaneID]; p != nil {
		p.SetExternalAgent(&ExternalAgentStatus{Agent: "claude", State: "running", UpdatedAt: time.Now()})
	}
	mgr.mu.Unlock()
	if busy, _ := k.IsPaneBusy(second.PaneID); !busy {
		t.Fatal("expected IsPaneBusy true while external agent running")
	}
	if _, err := k.ClosePaneTarget(second.UID, false); !appport.IsCode(err, appport.CodeBusy) {
		t.Fatalf("expected CodeBusy closing busy pane without force, got %v", err)
	}
	if _, err := k.ClosePaneTarget(second.UID, true); err != nil {
		t.Fatalf("ClosePaneTarget force=true: %v", err)
	}

	// Tab lifecycle: CreateTab, SwitchTab, RenameTab, CloseTab.
	newTab, newPane, err := k.CreateTab(KernelCreateTabOptions{
		Workspace: "w1",
		Kind:      PaneTerminal,
		Title:     "ci-tab",
	})
	if err != nil || newTab.Title != "ci-tab" || newPane.Kind != PaneTerminal {
		t.Fatalf("CreateTab: tab=%+v pane=%+v err=%v", newTab, newPane, err)
	}
	if _, _, err := k.RenameTab("w1", newTab.UID, "ci-renamed"); err != nil {
		t.Fatalf("RenameTab: %v", err)
	}
	if sw, err := k.SwitchTab("w1", "ci-renamed"); err != nil || sw.TabID != newTab.ID {
		t.Fatalf("SwitchTab: %+v err=%v", sw, err)
	}
	if _, _, err := k.CloseTab("w1", newTab.UID, false); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}

	// LaunchScriptPane create + reuse + restart.
	sc1, err := k.LaunchScriptPane(KernelScriptPaneOptions{
		WorkspaceID: 1,
		ScriptName:  "dev",
		Title:       "Dev Server",
		Dir:         k.Root(),
		Cmd:         "echo hi",
		IsService:   true,
	})
	if err != nil || sc1.Reused {
		t.Fatalf("LaunchScriptPane create: %+v err=%v", sc1, err)
	}
	sc2, err := k.LaunchScriptPane(KernelScriptPaneOptions{
		WorkspaceID: 1,
		ScriptName:  "dev",
		Title:       "Dev Server",
		Dir:         k.Root(),
		Cmd:         "echo hi",
		IsService:   true,
	})
	if err != nil || !sc2.Reused || sc2.Pane.PaneID != sc1.Pane.PaneID {
		t.Fatalf("LaunchScriptPane reuse: %+v err=%v", sc2, err)
	}

	// ApplyWorkspaceLayoutSpec (NewWorkspace=true) + RenameWorkspaceTarget + CloseWorkspaceTarget.
	applied, err := k.ApplyWorkspaceLayoutSpec(ctx, KernelApplyLayoutOptions{
		NewWorkspace: true,
		Spec: session.LayoutSpec{
			Workspace: "spec-ws",
			Tabs: []session.TabLayoutSpec{
				{
					Title:  "main-tab",
					Active: true,
					Layout: &session.LayoutNodeSpec{
						Axis:  "horizontal",
						Ratio: 0.6,
						Left:  &session.LayoutNodeSpec{Kind: "agent", Focused: true},
						Right: &session.LayoutNodeSpec{Kind: "terminal", Title: "right-shell"},
					},
				},
			},
		},
	})
	if err != nil || applied.Title != "spec-ws" || len(applied.Panes) != 2 {
		t.Fatalf("ApplyWorkspaceLayoutSpec: %+v err=%v", applied, err)
	}
	if wsID, err := k.RenameWorkspaceTarget(applied.Ref, "spec-renamed"); err != nil || wsID != applied.ID {
		t.Fatalf("RenameWorkspaceTarget: id=%d err=%v", wsID, err)
	}
	if wsID, _, err := k.CloseWorkspaceTarget(ctx, "spec-renamed", KernelCloseWorkspaceOptions{}); err != nil || wsID != applied.ID {
		t.Fatalf("CloseWorkspaceTarget: id=%d err=%v", wsID, err)
	}
}

func TestKernelConcurrencyRaceFree(t *testing.T) {
	t.Parallel()
	_, k := newKernelTestManager(t)

	// Seed a few panes and a second tab so concurrent reads and mutations have rich targets.
	p1, err := k.ResolvePaneTarget("")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := k.SplitPane(KernelSplitOptions{Target: p1.StableTarget(), Axis: SplitHorizontal, Kind: PaneTerminal, TermOpts: KernelTerminalSpawnOpts{Title: "c-term-1"}})
	if err != nil {
		t.Fatal(err)
	}
	p3, err := k.SplitPane(KernelSplitOptions{Target: p2.UID, Axis: SplitVertical, Kind: PaneTerminal, TermOpts: KernelTerminalSpawnOpts{Title: "c-term-2"}})
	if err != nil {
		t.Fatal(err)
	}
	tab2, _, err := k.CreateTab(KernelCreateTabOptions{Workspace: "w1", Kind: PaneTerminal, Title: "c-tab-2"})
	if err != nil {
		t.Fatal(err)
	}

	const iterations = 40
	var wg sync.WaitGroup

	// Concurrent snapshot/query readers.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_ = k.SnapshotWorkspaces("", "")
				_, _ = k.SnapshotWorkspacePS("")
				_, _, _ = k.SnapshotTabs("w1")
				_ = k.DiagnosticsMeta()
				_ = k.WorkspaceRootMap()
				_, _ = k.ResolvePaneTarget("")
				_, _ = k.ResolvePaneTarget(p2.UID)
				_, _ = k.ResolvePaneForIO(p1.PaneUID)
				_, _ = k.ResolveExecEnv(p3.UID)
				_, _ = k.CapturePane(KernelCaptureRequest{Target: p1.PaneUID})
				_, _ = k.DumpWorkspaceLayoutSpec("w1")
				_ = k.PaneMuxEnv(1, p2.PaneID)
				_ = k.PaneCurrentSeq(p2.PaneID)
				_ = k.PaneExternalAgentStale(p2.PaneID, "claude")
				_, _, _, _ = k.TerminalShellPIDs("")
				_, _ = k.IsWorkspaceBusy(1)
				_ = k.Config()
				_ = k.ExtraPaths()
			}
		}(r)
	}

	// Concurrent layout/focus/zoom/rename/sync mutators.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_, _ = k.FocusTarget(p2.UID)
			_, _ = k.ZoomPane(p2.UID, "toggle")
			_, _, _ = k.ResizePaneLayout(p2.UID, DirLeft, 0.02)
			_, _ = k.RenamePaneTarget(p3.UID, "c-term-2")
			_, _ = k.BalanceLayout("w1")
			_, _, _, _ = k.SetSyncInput("w1", "toggle")
			_ = k.SwapPaneIDs(p2.PaneID, p3.PaneID)
			_, _ = k.HidePaneTarget(p3.UID)
			_, _ = k.ShowPaneTarget(p3.UID)
		}
	}()

	// Concurrent tab/script/config/event mutators.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			_, _ = k.SwitchTab("w1", tab2.UID)
			_, _, _ = k.RenameTab("w1", tab2.UID, "c-tab-2")
			_, _ = k.SwitchTab("w1", "t1")
			k.PublishEvent(events.Event{Type: "race.tick", WorkspaceID: 1, PaneID: p1.PaneID})
			_ = k.RecordEventSeqGap()
			_ = k.RecordEventDaemonChange()
			cfg := k.Config()
			k.UpdateConfig(cfg)
			_, _ = k.LaunchScriptPane(KernelScriptPaneOptions{
				WorkspaceID: 1,
				ScriptName:  "race-script",
				Title:       "Race Script",
				Dir:         k.Root(),
				Cmd:         "echo race",
				IsService:   true,
			})
		}
	}()

	// Concurrent split & close churn on a dedicated tab.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations/2; i++ {
			sp, err := k.SplitPane(KernelSplitOptions{
				Target:   tab2.UID,
				Axis:     SplitHorizontal,
				Kind:     PaneTerminal,
				TermOpts: KernelTerminalSpawnOpts{Title: "ephemeral"},
			})
			if err == nil {
				_, _ = k.ClosePaneTarget(sp.UID, true)
			}
		}
	}()

	wg.Wait()

	// Post-stress consistency checks.
	if k.WorkspaceCount() != 1 {
		t.Fatalf("unexpected workspace count after stress: %d", k.WorkspaceCount())
	}
	if k.EventSeqGapCount() != iterations || k.EventDaemonChangeCount() != iterations {
		t.Fatalf("unexpected counters after stress: gaps=%d daemonChanges=%d", k.EventSeqGapCount(), k.EventDaemonChangeCount())
	}
	snap := k.SnapshotWorkspaces("", "")
	if len(snap.Workspaces) != 1 || len(snap.Workspaces[0].Panes) < 3 {
		t.Fatalf("unexpected snapshot after stress: %+v", snap)
	}
}
