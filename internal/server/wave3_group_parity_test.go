package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

var (
	fakeCodexExeOnce sync.Once
	fakeCodexExeBin  []byte
	fakeCodexExeErr  error
)

func setupFakeCodexBinDir(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	if runtime.GOOS == "windows" {
		fakeCodexExeOnce.Do(func() {
			buildDir, err := os.MkdirTemp("", "dodo-fake-codex-*")
			if err != nil {
				fakeCodexExeErr = err
				return
			}
			defer os.RemoveAll(buildDir)
			src := filepath.Join(buildDir, "main.go")
			out := filepath.Join(buildDir, "codex.exe")
			code := "package main\nimport (\"os\"; \"time\")\nfunc main() {\n\tif len(os.Args) > 1 && os.Args[1] == \"--help\" {\n\t\t_, _ = os.Stdout.WriteString(\"--config\\n\")\n\t\treturn\n\t}\n\ttime.Sleep(30 * time.Second)\n}\n"
			if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
				fakeCodexExeErr = err
				return
			}
			if raw, err := exec.Command("go", "build", "-o", out, src).CombinedOutput(); err != nil {
				fakeCodexExeErr = fmt.Errorf("go build fake codex.exe: %w: %s", err, string(raw))
				return
			}
			fakeCodexExeBin, fakeCodexExeErr = os.ReadFile(out)
		})
		if fakeCodexExeErr != nil {
			t.Fatalf("build fake codex.exe: %v", fakeCodexExeErr)
		}
		if err := os.WriteFile(filepath.Join(binDir, "codex.exe"), fakeCodexExeBin, 0o755); err != nil {
			t.Fatal(err)
		}
		return binDir
	}
	script := "#!/bin/sh\nif [ \"$1\" = --help ]; then echo --config; exit 0; fi\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func TestWave3GroupPortParityLocalAndRPC(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon transport unsupported on this platform")
	}
	ctx := context.Background()
	t.Setenv("CODEX_HOME", t.TempDir())

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.ExtraPaths = append(cfg.ExtraPaths, setupFakeCodexBinDir(t))
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	sock, meta := testParityEndpoint(t, cfgPath, "wave3-srv-1")
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        repoDir,
		Config:      cfg,
		DaemonID:    "wave3-srv-1",
		DaemonSock:  sock,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("wave3-srv-1", sock, meta, cfgPath, "test", repoDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager: mgr,
		Server:  srv,
		Config:  cfg,
	})
	host.InstallHandlers()
	srv.Start(0)
	hostCtx, cancelHost := context.WithCancel(ctx)
	hostDone := make(chan error, 1)
	go func() { hostDone <- host.RunHeadless(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	local := server.NewLocalAppClient(mgr)
	rpc := client.NewRPCClient(sock, client.Options{ClientID: "wave3-rpc"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := rpc.Queries.ListWorkspaces(ctx); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Assert both local and RPC implement GroupAdvancedPort + GroupCollabPort.
	rpcAdv, ok := rpc.Groups.(appport.GroupAdvancedPort)
	if !ok {
		t.Fatal("RPCClient.Groups must implement appport.GroupAdvancedPort")
	}
	rpcCollab, ok := rpc.Groups.(appport.GroupCollabPort)
	if !ok {
		t.Fatal("RPCClient.Groups must implement appport.GroupCollabPort")
	}
	localAdv, ok := local.Groups.(appport.GroupAdvancedPort)
	if !ok {
		t.Fatal("localAppClient.Groups must implement appport.GroupAdvancedPort")
	}
	if _, ok := local.Groups.(appport.GroupCollabPort); !ok {
		t.Fatal("localAppClient.Groups must implement appport.GroupCollabPort")
	}

	// Subscribe to events to verify EventEnvelope.GroupID & GroupAlias propagation over RPC.
	evCh, stopEv, err := rpc.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
		Types: []string{"group.created", "group.updated", "group.member", "group.message"},
	})
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer stopEv()

	// Create group + open Group pane -> BindGroupPane -> verify PaneInfo.GroupID across local & RPC.
	grp, err := rpc.Groups.CreateGroup(ctx, appport.GroupCreateRequest{
		Name:  "arch-team",
		Topic: "Wave 3 parity",
	})
	if err != nil || grp.ID == "" {
		t.Fatalf("CreateGroup: grp=%+v err=%v", grp, err)
	}
	groupPane, err := rpc.Layout.SplitPane(ctx, appport.SplitRequest{
		Target: "w1",
		Kind:   "group",
	})
	if err != nil {
		t.Fatalf("SplitPane group: %v", err)
	}
	bindRes, err := rpcAdv.BindGroupPane(ctx, groupPane.PaneID, groupPane.UID, grp.ID, "#arch-team")
	if err != nil || bindRes.Group.ID != grp.ID {
		t.Fatalf("BindGroupPane = (%+v, %v)", bindRes, err)
	}
	snapRPC, err := rpc.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces RPC: %v", err)
	}
	var foundBound bool
	for _, p := range snapRPC.Panes {
		if p.PaneID == groupPane.PaneID && p.GroupID == grp.ID {
			foundBound = true
			break
		}
	}
	if !foundBound {
		t.Fatalf("expected RPC PaneInfo.GroupID == %q on pane %d, panes=%+v", grp.ID, groupPane.PaneID, snapRPC.Panes)
	}

	// Update group policy + list presets + post decision + export markdown + search + recent rounds + history.
	hops := 5
	updatedGrp, err := rpcAdv.UpdateGroupPolicy(ctx, grp.ID, appport.GroupPolicyPatch{MaxAgentHops: &hops})
	if err != nil || updatedGrp.Policy.MaxAgentHops != 5 {
		t.Fatalf("UpdateGroupPolicy = (%+v, %v)", updatedGrp, err)
	}
	presets, err := rpcAdv.ListGroupPresets(ctx)
	if err != nil || len(presets) == 0 {
		t.Fatalf("ListGroupPresets = (%+v, %v)", presets, err)
	}

	// Post message with @main.go:L1-L2 file ref to verify Attachment parsing + GroupPostResult.Group + GetGroupHistory.
	postRes, err := rpc.Groups.PostGroupMessage(ctx, appport.GroupPostRequest{
		Group: grp.ID,
		Body:  "Check @main.go:L1-L2 before merging",
	})
	if err != nil || postRes.Message == nil || postRes.Group == nil {
		t.Fatalf("PostGroupMessage = (%+v, %v)", postRes, err)
	}
	if len(postRes.Message.Attachments) != 1 || postRes.Message.Attachments[0].Path != "main.go" || postRes.Message.Attachments[0].StartLine != 1 || postRes.Message.Attachments[0].EndLine != 2 {
		t.Fatalf("expected Attachments on posted message, got %+v", postRes.Message.Attachments)
	}

	decRes, err := rpcAdv.PostGroupDecision(ctx, appport.GroupDecisionRequest{
		Group:    grp.ID,
		RoundRef: postRes.Message.Code,
		Body:     "Proceed with Option A",
	})
	if err != nil || decRes.Message == nil {
		t.Fatalf("PostGroupDecision = (%+v, %v)", decRes, err)
	}
	decisions, err := rpcAdv.ListGroupDecisions(ctx, grp.ID, "", 10, false)
	if err != nil || len(decisions) != 1 {
		t.Fatalf("ListGroupDecisions = (%+v, %v)", decisions, err)
	}
	rounds, err := rpcAdv.ListRecentRounds(ctx, grp.ID, 10)
	if err != nil || len(rounds) == 0 {
		t.Fatalf("ListRecentRounds = (%+v, %v)", rounds, err)
	}
	roundDetail, err := rpcAdv.GetGroupRound(ctx, grp.ID, rounds[0].RootCode)
	if err != nil || len(roundDetail.Messages) < 2 {
		t.Fatalf("GetGroupRound = (%+v, %v)", roundDetail, err)
	}
	hits, err := rpcAdv.SearchGroupMessages(ctx, grp.ID, "Option A", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("SearchGroupMessages = (%+v, %v)", hits, err)
	}
	hist, err := rpcAdv.GetGroupHistory(ctx, appport.GroupHistoryRequest{Group: grp.ID, Limit: 1})
	if err != nil || len(hist.Messages) != 1 || !hist.HasMore {
		t.Fatalf("GetGroupHistory page 1 = (%+v, %v)", hist, err)
	}
	older, err := localAdv.GetGroupHistory(ctx, appport.GroupHistoryRequest{Group: grp.ID, BeforeSeq: hist.Messages[0].GroupSeq, Limit: 1})
	if err != nil || len(older.Messages) != 1 {
		t.Fatalf("GetGroupHistory page 2 = (%+v, %v)", older, err)
	}
	md, err := rpcAdv.ExportGroupMarkdown(ctx, grp.ID)
	if err != nil || !strings.Contains(md, "Proceed with Option A") {
		t.Fatalf("ExportGroupMarkdown = (%q, %v)", md, err)
	}

	// Add spawned external CLI member, inspect candidate BinaryPath / member telemetry / UpdateGroupMember / member_models / Dispatches / LiveState.
	addedMem, err := rpc.GroupMembers.AddGroupMember(ctx, appport.GroupAddMemberRequest{
		Group:   grp.ID,
		AgentID: "codex",
		Alias:   "helper",
		Role:    "Reviewer",
	})
	if err != nil || addedMem.Alias != "helper" {
		t.Fatalf("AddGroupMember = (%+v, %v)", addedMem, err)
	}
	adm := true
	updMem, err := rpcCollab.UpdateGroupMember(ctx, appport.GroupUpdateMemberRequest{
		Group:  grp.ID,
		Member: "helper",
		Admin:  &adm,
	})
	if err != nil || !updMem.Admin {
		t.Fatalf("UpdateGroupMember = (%+v, %v)", updMem, err)
	}
	modelsRes, err := rpcCollab.GetGroupMemberModels(ctx, grp.ID, "codex", "")
	if err != nil {
		t.Fatalf("GetGroupMemberModels = (%+v, %v)", modelsRes, err)
	}
	disps, err := rpcAdv.ListGroupDispatches(ctx, appport.GroupDispatchesRequest{Group: grp.ID, ActiveOnly: true})
	if err != nil {
		t.Fatalf("ListGroupDispatches = (%+v, %v)", disps, err)
	}
	live, err := rpcAdv.GetGroupLiveState(ctx, appport.GroupLiveStateRequest{Group: grp.ID})
	if err != nil {
		t.Fatalf("GetGroupLiveState = (%+v, %v)", live, err)
	}

	// Confirm group.* EventEnvelope includes GroupID over RPC stream.
	gotGroupEvent := false
	var seenEvents []appport.EventEnvelope
	evDeadline := time.After(2 * time.Second)
	for !gotGroupEvent {
		select {
		case ev, ok := <-evCh:
			if !ok {
				t.Fatalf("evCh closed before receiving EventEnvelope with GroupID=%q (seen=%+v)", grp.ID, seenEvents)
			}
			seenEvents = append(seenEvents, ev)
			if strings.HasPrefix(ev.Type, "group.") && ev.GroupID == grp.ID {
				gotGroupEvent = true
			}
		case <-evDeadline:
			t.Fatalf("timed out waiting for EventEnvelope with GroupID=%q (seen=%+v)", grp.ID, seenEvents)
		}
	}
}
