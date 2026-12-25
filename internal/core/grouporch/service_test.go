package grouporch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/events"
	"dodo/internal/group"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

type fakeHosts struct {
	mu           sync.Mutex
	root         string
	inboxPath    string
	closed       bool
	cfg          config.Config
	userName     string
	activeWSID   int
	panes        map[string]PaneInfo
	nextPaneID   int
	events       []events.Event
	changes      int
	paints       int
	closedGroups []string
	orchFn       func(ctx context.Context, req o.Request) (o.Response, error)
}

func newFakeHosts(t *testing.T) *fakeHosts {
	t.Helper()
	dir := t.TempDir()
	return &fakeHosts{
		root:       dir,
		inboxPath:  filepath.Join(dir, "inbox", "test.jsonl"),
		cfg:        config.Default(),
		userName:   "operator",
		activeWSID: 1,
		panes:      map[string]PaneInfo{},
		nextPaneID: 10,
	}
}

// WorkspaceHost
func (f *fakeHosts) Root() string              { return f.root }
func (f *fakeHosts) InboxPath() string         { return f.inboxPath }
func (f *fakeHosts) IsClosed() bool            { return f.closed }
func (f *fakeHosts) Config() config.Config     { return f.cfg }
func (f *fakeHosts) EffectiveUserName() string { return f.userName }
func (f *fakeHosts) ActiveWorkspaceID() int    { return f.activeWSID }
func (f *fakeHosts) WorkspaceRootForPane(string) string {
	return f.root
}
func (f *fakeHosts) TargetOS() string { return "darwin" }
func (f *fakeHosts) ResolveToolPath(req toolpath.ResolveRequest) (string, error) {
	return "", fmt.Errorf("not found: %s", req.Primary.Command)
}
func (f *fakeHosts) ResolveExternalLaunch(context.Context, string, string, string) (agentctrl.ExternalLaunchSpec, bool, error) {
	return agentctrl.ExternalLaunchSpec{}, false, nil
}
func (f *fakeHosts) SummarizeWithNativeBackend(context.Context, agentctrl.SummaryRequest) (string, bool, error) {
	return "", false, nil
}
func (f *fakeHosts) ResolveOrCreateMemberWorkspace(context.Context, MemberWorkspaceRequest) (MemberWorkspaceInfo, error) {
	return MemberWorkspaceInfo{ID: 1, UID: "ws_1", Root: f.root}, nil
}

// PaneHost
func (f *fakeHosts) ResolvePane(ref string) (PaneInfo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.panes[ref]
	return p, ok
}
func (f *fakeHosts) ListCandidatePanes() []CandidatePaneInfo { return nil }
func (f *fakeHosts) SpawnMemberPane(_ context.Context, req MemberPaneSpawnRequest) (PaneInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPaneID++
	info := PaneInfo{
		ID:            f.nextPaneID,
		UID:           req.PaneUID,
		Ref:           fmt.Sprintf("w1.p%d", f.nextPaneID),
		WorkspaceID:   req.WorkspaceID,
		WorkspaceUID:  "ws_1",
		WorkspaceRoot: f.root,
		Kind:          req.Kind,
		CustomTitle:   req.Title,
		OwnerGroupID:  req.GroupID,
		Hidden:        req.ManagedHidden,
	}
	f.panes[info.UID] = info
	return info, nil
}
func (f *fakeHosts) ClosePane(paneID int, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range f.panes {
		if v.ID == paneID {
			delete(f.panes, k)
		}
	}
	return nil
}
func (f *fakeHosts) CloseGroupOwnedPanes(groupID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closedGroups = append(f.closedGroups, groupID)
	for k, v := range f.panes {
		if v.OwnerGroupID == groupID {
			delete(f.panes, k)
		}
	}
}
func (f *fakeHosts) SetPaneCustomTitle(paneUID, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.panes[paneUID]; ok {
		p.CustomTitle = title
		f.panes[paneUID] = p
	}
}
func (f *fakeHosts) ClearPaneOwnerGroup(paneUID, groupID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.panes[paneUID]; ok && p.OwnerGroupID == groupID {
		p.OwnerGroupID = ""
		f.panes[paneUID] = p
	}
}
func (f *fakeHosts) BindGroupPane(int, string, string) bool { return true }
func (f *fakeHosts) GroupPaneID(int) string                 { return "" }
func (f *fakeHosts) GroupSessionOwnerID(int) string         { return "" }
func (f *fakeHosts) HideGroupSession(paneID int, groupID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range f.panes {
		if v.ID == paneID {
			v.Hidden = true
			f.panes[k] = v
			return nil
		}
	}
	return errors.New("pane not found")
}
func (f *fakeHosts) MarkRestoredMemberPane(string, string, bool) {}

// TerminalIOHost
func (f *fakeHosts) CapturePane(PaneCaptureRequest) (PaneCaptureResult, error) {
	return PaneCaptureResult{}, nil
}
func (f *fakeHosts) WaitPaneWithOutput(context.Context, PaneWaitRequest, func(string) bool) (PaneWaitResult, error) {
	return PaneWaitResult{}, nil
}
func (f *fakeHosts) CaptureTerminalScreen(string, *terminal.Session) ([]string, bool) {
	return nil, false
}
func (f *fakeHosts) ClearExternalSessionID(string, time.Time, string) {}
func (f *fakeHosts) TerminalShellPIDs() map[int]string                { return map[int]string{} }

// RuntimeHost
func (f *fakeHosts) PublishEvent(ev events.Event) {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.mu.Unlock()
}
func (f *fakeHosts) EmitChange()             { f.mu.Lock(); f.changes++; f.mu.Unlock() }
func (f *fakeHosts) EmitStreamPaint()        { f.mu.Lock(); f.paints++; f.mu.Unlock() }
func (f *fakeHosts) CurrentEventSeq() uint64 { return 0 }
func (f *fakeHosts) SpawnBG(fn func(context.Context)) {
	go fn(context.Background())
}
func (f *fakeHosts) ProcessAlive(int) bool { return false }
func (f *fakeHosts) NewPaneUID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextPaneID++
	return fmt.Sprintf("pn_fake_%d", f.nextPaneID)
}
func (f *fakeHosts) Orchestrate(ctx context.Context, req o.Request) (o.Response, error) {
	if f.orchFn != nil {
		return f.orchFn(ctx, req)
	}
	return o.Response{}, errors.New("orchestration disabled")
}
func (f *fakeHosts) WorkerDiffStat(context.Context, string, string) string { return "" }

func newStandaloneService(t *testing.T) (*Service, *fakeHosts) {
	t.Helper()
	h := newFakeHosts(t)
	svc := New(Options{
		Workspace:  h,
		Panes:      h,
		TerminalIO: h,
		Runtime:    h,
	})
	t.Cleanup(svc.Close)
	return svc, h
}

func TestStandaloneServiceRPCAndAuthAndTools(t *testing.T) {
	svc, h := newStandaloneService(t)
	ctx := context.Background()

	// Lazy initialization: ListLoadedGroups must not open DB yet.
	loaded, initialized, err := svc.ListLoadedGroups(false)
	if err != nil || initialized || len(loaded) != 0 {
		t.Fatalf("expected unloaded state before first use, got (%v, %v, %v)", loaded, initialized, err)
	}

	// Create group via RPC as operator.
	created, err := svc.Group(ctx, group.Request{Op: "group.create", Name: "arch", Topic: "DAG extraction"})
	if err != nil || created.Group == nil || created.Group.Name != "arch" {
		t.Fatalf("group.create failed: resp=%+v err=%v", created, err)
	}
	gid := created.Group.ID

	// Register two synthetic member panes via store and manual engine for deterministic tool tests.
	origEng, disp, err := svc.Engine()
	if err != nil {
		t.Fatalf("Engine: %v", err)
	}
	manualEng := group.NewEngine(origEng.Store(), nil)
	svc.SetEngineForTest(manualEng, true)

	h.panes["pn_alice"] = PaneInfo{ID: 1, UID: "pn_alice", Ref: "w1.p1", Kind: PaneKindAgent}
	h.panes["pn_bob"] = PaneInfo{ID: 2, UID: "pn_bob", Ref: "w1.p2", Kind: PaneKindAgent}
	alice, err := manualEng.Store().AddMember(group.Member{GroupID: gid, Alias: "alice", AgentID: "dodo", Source: group.SourceSpawned, PaneUID: "pn_alice", Admin: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := manualEng.Store().AddMember(group.Member{GroupID: gid, Alias: "bob", AgentID: "codex", Source: group.SourceSpawned, PaneUID: "pn_bob"}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Non-operator (member) cannot run operator-only RPCs like group.delete or group.topic.
	if _, err := svc.Group(ctx, group.Request{Op: "group.topic", Group: gid, Topic: "hijack", CallerPaneUID: "pn_bob"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid_argument for non-operator topic edit, got %v", err)
	}
	// Missing group returns CodeNotFound.
	if _, err := svc.Group(ctx, group.Request{Op: "group.show", Group: "nonexistent"}); !appport.IsCode(err, appport.CodeNotFound) {
		t.Fatalf("expected not_found for nonexistent group, got %v", err)
	}

	// GroupSetHistory via native tool by admin alice toggles bob's SkipHistory and clears bob's session digest.
	disp.RecordSettledSession(gid, bob.ID, bob.PaneUID, "s1", "d1")
	var setHistTool agentctrl.AgentHostTool
	for _, tl := range svc.GroupTools("pn_alice") {
		if tl.Name() == "GroupSetHistory" {
			setHistTool = tl
		}
	}
	raw, _ := json.Marshal(map[string]any{"group": gid, "alias": "bob", "enabled": false})
	out := setHistTool.Execute(ctx, nil, raw)
	if out.IsError {
		t.Fatalf("GroupSetHistory failed: %s", out.Text)
	}
	if _, ok := disp.SessionDigest(bob.ID, bob.PaneUID); ok {
		t.Fatal("expected bob's session digest cleared after GroupSetHistory")
	}
	// Bob's group.history RPC is now rejected.
	if _, err := svc.Group(ctx, group.Request{Op: "group.history", Group: gid, CallerPaneUID: "pn_bob"}); err == nil {
		t.Fatal("expected bob history read denied while SkipHistory=true")
	}

	// Operator posts a /any race and alice claims it via GroupClaim tool.
	race, err := manualEng.PostMessage(group.PostInput{GroupRef: gid, SenderType: group.SenderHuman, Any: true, Body: "@all who handles this?"})
	if err != nil || len(race.Dispatches) != 2 {
		t.Fatalf("race post failed: %+v err=%v", race, err)
	}
	var claimTool agentctrl.AgentHostTool
	for _, tl := range svc.GroupTools("pn_alice") {
		if tl.Name() == "GroupClaim" {
			claimTool = tl
		}
	}
	var aliceDispID string
	for _, d := range race.Dispatches {
		if d.MemberID == alice.ID {
			aliceDispID = d.ID
		}
	}
	claimRaw, _ := json.Marshal(map[string]any{"group": gid, "dispatch": aliceDispID})
	claimOut := claimTool.Execute(ctx, nil, claimRaw)
	if claimOut.IsError || !strings.Contains(claimOut.Text, `"claimed":true`) {
		t.Fatalf("GroupClaim failed: %+v", claimOut)
	}

	// Archive and DeleteGroup cleanly close owned panes.
	if _, err := svc.ArchiveGroup(gid); err != nil {
		t.Fatalf("ArchiveGroup: %v", err)
	}
	if _, err := svc.DeleteGroup(gid); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if len(h.closedGroups) != 1 || h.closedGroups[0] != gid {
		t.Fatalf("expected CloseGroupOwnedPanes(%s), got %v", gid, h.closedGroups)
	}
}

func TestStandaloneCouncilPipeline(t *testing.T) {
	oldPoll := CouncilPollInterval
	CouncilPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { CouncilPollInterval = oldPoll })

	svc, _ := newStandaloneService(t)
	origEng, _, err := svc.Engine()
	if err != nil {
		t.Fatal(err)
	}
	eng := group.NewEngine(origEng.Store(), nil)
	svc.SetEngineForTest(eng, true)

	g, err := eng.Store().CreateGroup("council", "review", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob", "chair"} {
		if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: alias, AgentID: "dodo", PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}

	res, err := svc.StartCouncil(context.Background(), CouncilRequest{
		GroupRef:  g.ID,
		Reviewers: []string{"alice", "bob"},
		Chair:     "chair",
		Prompt:    "Review the port split",
		Anonymous: true,
	})
	if err != nil {
		t.Fatalf("StartCouncil: %v", err)
	}

	// Settle stage 1 replies.
	for _, d := range res.Dispatches {
		if _, _, _, err := eng.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "stage1 review from " + d.MemberAlias}); err != nil {
			t.Fatalf("settle stage1 %s: %v", d.MemberAlias, err)
		}
	}

	// Wait for stage 2 critique dispatches and settle them.
	deadline := time.Now().Add(3 * time.Second)
	var stage2Disps []group.Dispatch
	for time.Now().Before(deadline) {
		active, _ := eng.Store().ActiveDispatches(g.ID)
		if len(active) == 2 {
			stage2Disps = active
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(stage2Disps) != 2 {
		t.Fatalf("expected 2 stage 2 critique dispatches, got %d", len(stage2Disps))
	}
	for _, d := range stage2Disps {
		if _, _, _, err := eng.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "critique from " + d.MemberAlias}); err != nil {
			t.Fatalf("settle stage2 %s: %v", d.MemberAlias, err)
		}
	}

	// Wait for stage 3 chair synthesis dispatch and settle it.
	var stage3Disp group.Dispatch
	for time.Now().Before(deadline) {
		active, _ := eng.Store().ActiveDispatches(g.ID)
		if len(active) == 1 && active[0].MemberAlias == "chair" {
			stage3Disp = active[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if stage3Disp.ID == "" {
		t.Fatal("expected stage 3 chair dispatch")
	}
	if _, _, _, err := eng.SettleReply(group.SettleInput{DispatchID: stage3Disp.ID, Body: "final chair synthesis"}); err != nil {
		t.Fatalf("settle stage3: %v", err)
	}

	select {
	case <-res.Done:
	case <-time.After(3 * time.Second):
		t.Fatal("council did not complete")
	}
	round, err := eng.Store().Round(g.ID, res.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	foundComplete := false
	for _, m := range round.Messages {
		if strings.Contains(m.Body, "delivered final synthesis") {
			foundComplete = true
		}
	}
	if !foundComplete {
		t.Fatalf("expected completion notice in round messages, got %+v", round.Messages)
	}
}
