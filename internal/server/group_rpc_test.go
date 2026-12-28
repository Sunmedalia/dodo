package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func TestGroupRPCSenderIdentityEnforcement(t *testing.T) {
	dir := t.TempDir()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox", "group.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)

	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()

	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatalf("EnsureDefaultGroup: %v", err)
	}
	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatalf("GroupEngine: %v", err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID:      g.ID,
		PaneUID:      agentPane.UID,
		WorkspaceUID: ws.UID,
		Alias:        "codex",
		AgentID:      "codex",
		Source:       group.SourceAttached,
	}, false); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	payload, _ := json.Marshal(group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: agentPane.UID,
		Body:          "hello from pane",
	})
	rawResp, err := disp.HandleControlRPC(context.Background(), daemon.ActionMuxGroup, payload)
	if err != nil {
		t.Fatalf("HandleControlRPC group.send: %v", err)
	}
	var resp group.Response
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Message == nil || resp.Message.SenderType != group.SenderAgent || resp.Message.SenderAlias != "codex" {
		t.Fatalf("expected sender agent @codex, got %+v", resp.Message)
	}
}

func TestGroupSubscribeRPCSuppressesBlindCritiqueEvents(t *testing.T) {
	dir := t.TempDir()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox", "blind.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)

	orig, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	eng := group.NewEngine(orig.Store(), nil)
	mgr.Groups().SetEngineForTest(eng, false)
	g, err := eng.Store().CreateGroup("council", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alice", PaneUID: "pn_alice", AgentID: "claude"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "bob", PaneUID: "pn_bob", AgentID: "codex"}, false); err != nil {
		t.Fatal(err)
	}
	s1, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice @bob propose"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range s1.Dispatches {
		if _, _, _, err := eng.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "stage1 " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.Critique(g.ID, s1.Message.Code, nil, true); err != nil {
		t.Fatal(err)
	}
	mgr.Kernel().PublishEvent(events.Event{Type: "group.message", GroupID: g.ID, Detail: "secret"})
	mgr.Kernel().PublishEvent(events.Event{Type: "group.dispatch", GroupID: g.ID, GroupAlias: "bob", Detail: "secret"})

	var received []string
	subPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:          "events",
		Types:         []string{"group.message", "group.dispatch"},
		Replay:        true,
		NoFollow:      true,
		CallerPaneUID: "pn_bob",
	})
	err = disp.HandleSubscribeRPC(context.Background(), subPayload, func(raw json.RawMessage) error {
		if len(raw) > 0 {
			received = append(received, string(raw))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("HandleSubscribeRPC: %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("expected blind-phase group events suppressed, got %v", received)
	}
}
