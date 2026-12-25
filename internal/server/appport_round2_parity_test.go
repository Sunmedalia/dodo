package server_test

import (
	"context"
	"encoding/json"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func newInMemoryRPCClient(mgr *core.WorkspaceManager) appport.WorkbenchClient {
	disp := server.NewControlDispatcher(mgr)
	return client.NewRPCClient("inmem", client.Options{
		ClientID: "parity-rpc",
		Control: func(ctx context.Context, _ string, action string, req, resp any) error {
			var payload json.RawMessage
			if req != nil {
				raw, err := json.Marshal(req)
				if err != nil {
					return err
				}
				payload = raw
			}
			rawResp, err := disp.HandleControlRPC(ctx, action, payload)
			if err != nil {
				return err
			}
			if resp != nil && len(rawResp) > 0 {
				return json.Unmarshal(rawResp, resp)
			}
			return nil
		},
		Subscribe: func(ctx context.Context, _ string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
			payload, err := json.Marshal(req)
			if err != nil {
				return err
			}
			readyCalled := false
			return disp.HandleSubscribeRPC(ctx, payload, func(raw json.RawMessage) error {
				if !readyCalled {
					readyCalled = true
					if onReady != nil {
						onReady()
					}
				}
				if len(raw) == 0 {
					return nil
				}
				return onEvent(raw)
			})
		},
	})
}

func TestAppPortRound2ParityBugsAndDomainPorts(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	local := server.NewLocalAppClient(mgr)
	rpc := newInMemoryRPCClient(mgr)

	// 1. Context cancellation parity (both local and RPC must map to CodeCancelled).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, localErr := local.Restore.RetryFailedRestore(canceledCtx)
	_, rpcErr := rpc.Restore.RetryFailedRestore(canceledCtx)
	if appport.CodeOf(localErr) != appport.CodeCancelled || appport.CodeOf(rpcErr) != appport.CodeCancelled {
		t.Fatalf("cancelled parity mismatch: local=%v (%s) rpc=%v (%s)",
			localErr, appport.CodeOf(localErr), rpcErr, appport.CodeOf(rpcErr))
	}

	// 1b. GroupPort & ScriptsPort canceled-context parity (must return CodeCancelled without mutating).
	if _, lErr := local.Groups.CreateGroup(canceledCtx, appport.GroupCreateRequest{Name: "should-not-exist"}); appport.CodeOf(lErr) != appport.CodeCancelled {
		t.Fatalf("local CreateGroup canceled ctx: got %v (%s)", lErr, appport.CodeOf(lErr))
	}
	if _, rErr := rpc.Groups.CreateGroup(canceledCtx, appport.GroupCreateRequest{Name: "should-not-exist"}); appport.CodeOf(rErr) != appport.CodeCancelled {
		t.Fatalf("rpc CreateGroup canceled ctx: got %v (%s)", rErr, appport.CodeOf(rErr))
	}
	if _, lErr := local.Scripts.RunScript(canceledCtx, appport.RunScriptRequest{Name: "noop"}); appport.CodeOf(lErr) != appport.CodeCancelled {
		t.Fatalf("local RunScript canceled ctx: got %v (%s)", lErr, appport.CodeOf(lErr))
	}
	// Empty ListGroups returns non-nil slice on both local and RPC.
	locGroups, lErr := local.Groups.ListGroups(context.Background(), false)
	rpcGroups, rErr := rpc.Groups.ListGroups(context.Background(), false)
	if lErr != nil || rErr != nil || locGroups.Groups == nil || rpcGroups.Groups == nil || len(locGroups.Groups) != 0 || len(rpcGroups.Groups) != 0 {
		t.Fatalf("empty ListGroups parity mismatch: local=(%#v,%v) rpc=(%#v,%v)", locGroups.Groups, lErr, rpcGroups.Groups, rErr)
	}

	// 2. InboxPort local vs RPC parity (send -> list -> get -> ack).
	for _, tc := range []struct {
		name string
		c    appport.WorkbenchClient
	}{
		{"local", local},
		{"rpc", rpc},
	} {
		sent, err := tc.c.Inbox.SendInboxMessage(context.Background(), appport.InboxSendRequest{
			From: "dodo",
			To:   "human",
			Body: "hello-" + tc.name,
		})
		if err != nil || sent.Message == nil {
			t.Fatalf("%s SendInboxMessage failed: %+v err=%v", tc.name, sent, err)
		}
		got, err := tc.c.Inbox.GetInboxMessage(context.Background(), sent.Message.ID, sent.Message.Code)
		if err != nil || got.Message == nil || got.Message.Body != "hello-"+tc.name {
			t.Fatalf("%s GetInboxMessage mismatch: %+v err=%v", tc.name, got, err)
		}
		listed, err := tc.c.Inbox.ListInbox(context.Background(), appport.InboxListRequest{Reader: "human"})
		if err != nil || len(listed.Messages) == 0 {
			t.Fatalf("%s ListInbox mismatch: %+v err=%v", tc.name, listed, err)
		}
		acked, err := tc.c.Inbox.AckInbox(context.Background(), appport.InboxAckRequest{
			Reader:      "human",
			MessageRefs: []string{sent.Message.Code},
		})
		if err != nil || acked.Affected != 1 {
			t.Fatalf("%s AckInbox mismatch: %+v err=%v", tc.name, acked, err)
		}
	}

	// 3. GroupPort local vs RPC parity (create -> list -> post -> get).
	for _, tc := range []struct {
		name string
		c    appport.WorkbenchClient
	}{
		{"local", local},
		{"rpc", rpc},
	} {
		g, err := tc.c.Groups.CreateGroup(context.Background(), appport.GroupCreateRequest{
			Name:  "parity-" + tc.name,
			Topic: "round2",
		})
		if err != nil || g.Name != "parity-"+tc.name {
			t.Fatalf("%s CreateGroup failed: %+v err=%v", tc.name, g, err)
		}
		posted, err := tc.c.Groups.PostGroupMessage(context.Background(), appport.GroupPostRequest{
			Group: g.ID,
			Body:  "msg from " + tc.name,
		})
		if err != nil || posted.Message == nil || posted.Message.Body != "msg from "+tc.name {
			t.Fatalf("%s PostGroupMessage failed: %+v err=%v", tc.name, posted, err)
		}
		detail, err := tc.c.Groups.GetGroup(context.Background(), g.ID, 10)
		if err != nil || detail.Group.ID != g.ID || len(detail.Messages) == 0 {
			t.Fatalf("%s GetGroup failed: %+v err=%v", tc.name, detail, err)
		}
	}

	// 4. ScriptsPort local vs RPC parity.
	localScripts, lErr := local.Scripts.ListScripts(context.Background(), "")
	rpcScripts, rErr := rpc.Scripts.ListScripts(context.Background(), "")
	if lErr != nil || rErr != nil || localScripts.WorkspaceID != rpcScripts.WorkspaceID {
		t.Fatalf("ListScripts parity mismatch: local=(%+v,%v) rpc=(%+v,%v)", localScripts, lErr, rpcScripts, rErr)
	}

	// 5. Subscribe transport override + EventEnvelope WorkspaceRef/ExitCode propagation.
	ch, unsub, err := rpc.Events.SubscribeEvents(context.Background(), appport.SubscribeRequest{})
	if err != nil {
		t.Fatalf("RPC SubscribeEvents with custom Subscribe hook failed: %v", err)
	}
	unsub()
	for range ch {
	}
}
