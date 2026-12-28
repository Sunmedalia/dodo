package grouporch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

func TestGroupRPCWave3ExtensionHandlers(t *testing.T) {
	ctx := context.Background()

	svc, hosts := newStandaloneService(t)
	var gotOrch o.Request
	hosts.orchFn = func(_ context.Context, req o.Request) (o.Response, error) {
		gotOrch = req
		return o.Response{RunID: "run_w3", TaskID: "task_w3"}, nil
	}
	hosts.panes["pn_group_1"] = PaneInfo{ID: 77, UID: "pn_group_1", Ref: "w1:t1:p77", Kind: PaneKindGroup}

	eng, _, err := svc.Engine()
	if err != nil {
		t.Fatalf("Engine: %v", err)
	}
	store := eng.Store()

	createdResp, err := svc.Group(ctx, group.Request{
		Op:   "group.create",
		Name: "w3-rpc",
	})
	if err != nil || createdResp.Group == nil {
		t.Fatalf("group.create: err=%v resp=%+v", err, createdResp)
	}
	gid := createdResp.Group.ID

	// Add an attached member pane and record historical override model.
	hosts.mu.Lock()
	hosts.panes["pn_mem_1"] = PaneInfo{
		ID:            88,
		UID:           "pn_mem_1",
		Ref:           "w1:t1:p88",
		Kind:          PaneKindTerminal,
		OwnerGroupID:  gid,
		WorkspaceRoot: hosts.root,
	}
	hosts.mu.Unlock()
	if _, err := store.AddMember(group.Member{
		GroupID:         gid,
		Alias:           "rev",
		AgentID:         "codex",
		DisplayName:     "Codex",
		Source:          group.SourceSpawned,
		PaneUID:         "pn_mem_1",
		ModelOverride:   "custom-codex-model",
		ReasoningEffort: "high",
	}, false); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	// Post a message + dispatch to test group.dispatches, group.live_state, group.retry, group.recent_rounds.
	manualEng := group.NewEngine(store, nil)
	svc.SetEngineForTest(manualEng, true)

	postRes, err := manualEng.PostMessage(group.PostInput{
		GroupRef:    gid,
		SenderType:  group.SenderHuman,
		SenderAlias: "operator",
		Targets:     []string{"rev"},
		Body:        "@rev inspect patch",
	})
	if err != nil || len(postRes.Dispatches) != 1 {
		t.Fatalf("PostMessage = (%+v, %v)", postRes, err)
	}
	msg := postRes.Message
	dispRec := postRes.Dispatches[0]
	if _, _, err := manualEng.MarkDispatchStatus(dispRec.ID, group.DispatchWorking, ""); err != nil {
		t.Fatalf("MarkDispatchStatus working: %v", err)
	}

	// 1. group.dispatches (active + range) & group.live_state.
	dResp, err := svc.Group(ctx, group.Request{Op: "group.dispatches", Group: gid, ActiveOnly: true})
	if err != nil || len(dResp.Dispatches) != 1 || dResp.Dispatches[0].ID != dispRec.ID {
		t.Fatalf("group.dispatches active = (%+v, %v)", dResp, err)
	}
	lsResp, err := svc.Group(ctx, group.Request{Op: "group.live_state", Group: gid})
	if err != nil || len(lsResp.LiveStates) != 1 || lsResp.LiveStates[0].DispatchID != dispRec.ID {
		t.Fatalf("group.live_state = (%+v, %v)", lsResp, err)
	}
	// Verify blind-guard / caller isolation on member pane for group.live_state + non-operator group.compact block.
	if _, err := svc.Group(ctx, group.Request{Op: "group.compact", Group: gid, CallerPaneUID: "pn_mem_1"}); err == nil || !strings.Contains(err.Error(), "only the operator") {
		t.Fatalf("expected non-operator group.compact error, got %v", err)
	}

	// Fail dispatch -> retry via group.retry.
	if _, _, err := manualEng.MarkDispatchStatus(dispRec.ID, group.DispatchFailed, "simulated failure"); err != nil {
		t.Fatalf("MarkDispatchStatus failed: %v", err)
	}
	retryResp, err := svc.Group(ctx, group.Request{Op: "group.retry", DispatchID: dispRec.ID})
	if err != nil || len(retryResp.Dispatches) != 1 || retryResp.Message == nil {
		t.Fatalf("group.retry = (%+v, %v)", retryResp, err)
	}
	// Range dispatches query.
	rangeResp, err := svc.Group(ctx, group.Request{Op: "group.dispatches", Group: gid, FirstSeq: msg.GroupSeq, LastSeq: msg.GroupSeq})
	if err != nil || len(rangeResp.Dispatches) == 0 {
		t.Fatalf("group.dispatches range = (%+v, %v)", rangeResp, err)
	}

	// 2. group.recent_rounds
	rrResp, err := svc.Group(ctx, group.Request{Op: "group.recent_rounds", Group: gid, Limit: 10})
	if err != nil || len(rrResp.RecentRounds) == 0 || rrResp.RecentRounds[0].RootSeq != msg.GroupSeq {
		t.Fatalf("group.recent_rounds = (%+v, %v)", rrResp, err)
	}

	// 3. group.start_task
	stResp, err := svc.Group(ctx, group.Request{
		Op:        "group.start_task",
		Group:     gid,
		ReplyTo:   msg.Code,
		AgentID:   "codex",
		Title:     "Fix API",
		Body:      "Implement endpoint",
		RequestID: "req_w3_1",
	})
	if err != nil || stResp.RunID != "run_w3" || stResp.TaskID != "task_w3" || gotOrch.SourceGroupID != gid {
		t.Fatalf("group.start_task = (%+v, %v, orch=%+v)", stResp, err, gotOrch)
	}

	// 4. group.member_models (recent SQLite model + catalog JSON)
	t.Setenv("CODEX_HOME", t.TempDir())
	mmResp, err := svc.Group(ctx, group.Request{
		Op:             "group.member_models",
		Group:          gid,
		AgentID:        "codex",
		IncludeCatalog: true,
	})
	if err != nil {
		t.Fatalf("group.member_models: %v", err)
	}
	raw, _ := json.Marshal(mmResp)
	if !strings.Contains(string(raw), "custom-codex-model") {
		t.Fatalf("expected custom-codex-model in response %s", raw)
	}

	// 5. group.bind_pane (and error on missing pane)
	bpResp, err := svc.Group(ctx, group.Request{
		Op:    "group.bind_pane",
		Pane:  "pn_group_1",
		Group: gid,
		Title: "#w3-rpc",
	})
	if err != nil || bpResp.Group == nil || bpResp.Group.ID != gid || bpResp.PaneID != 77 {
		t.Fatalf("group.bind_pane = (%+v, %v)", bpResp, err)
	}
	if _, err := svc.Group(ctx, group.Request{Op: "group.bind_pane", Pane: "pn_missing", Group: gid}); err == nil {
		t.Fatal("expected error binding nonexistent pane")
	}
	if _, err := svc.Group(ctx, group.Request{Op: "group.retry"}); err == nil {
		t.Fatal("expected error on missing dispatchId")
	}
	_ = errors.New
}
