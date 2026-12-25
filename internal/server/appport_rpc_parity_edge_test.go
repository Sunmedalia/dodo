package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/inbox"
)

func newInMemoryAppPortRPC(mgr *testManager) appport.WorkbenchClient {
	return client.NewRPCClient("inmem", client.Options{
		ClientID: "edge-parity-rpc",
		Control: func(ctx context.Context, _ string, action string, req, resp any) error {
			var payload json.RawMessage
			if req != nil {
				raw, err := json.Marshal(req)
				if err != nil {
					return err
				}
				payload = raw
			}
			rawResp, err := mgr.HandleControlRPC(ctx, action, payload)
			if err != nil {
				return err
			}
			if resp != nil && len(rawResp) > 0 {
				return json.Unmarshal(rawResp, resp)
			}
			return nil
		},
	})
}

func TestAppPortLocalVsRPCParityEdgeCases(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ctx := context.Background()
	local := NewLocalAppClient(mgr.WorkspaceManager)
	rpc := newInMemoryAppPortRPC(mgr)

	// 1. ListPorts: empty listening ports must return non-nil []appport.PortInfo{} on both local & RPC.
	locPorts, lErr := local.Scripts.ListPorts(ctx, "")
	rpcPorts, rErr := rpc.Scripts.ListPorts(ctx, "")
	if lErr != nil || rErr != nil || locPorts.Ports == nil || rpcPorts.Ports == nil || len(locPorts.Ports) != 0 || len(rpcPorts.Ports) != 0 {
		t.Fatalf("empty ListPorts parity mismatch: local=(%#v,%v) rpc=(%#v,%v)", locPorts.Ports, lErr, rpcPorts.Ports, rErr)
	}

	// 2. ListReviewFiles: a tracked file with 0 hunks (e.g. empty newly created file)
	// must return non-nil []appport.ReviewHunk{} on both local & RPC.
	ws := mgr.ActiveWorkspace()
	reviewedPath := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(reviewedPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ws.Review.RecordAgentWrite(reviewedPath, "", false, "", "dodo")
	locRev, lErr := local.Review.ListReviewFiles(ctx, ws.ID)
	rpcRev, rErr := rpc.Review.ListReviewFiles(ctx, ws.ID)
	if lErr != nil || rErr != nil || len(locRev.Files) != 1 || len(rpcRev.Files) != 1 {
		t.Fatalf("ListReviewFiles parity mismatch: local=(%+v,%v) rpc=(%+v,%v)", locRev, lErr, rpcRev, rErr)
	}
	if locRev.Files[0].Hunks == nil || rpcRev.Files[0].Hunks == nil || len(locRev.Files[0].Hunks) != 0 || len(rpcRev.Files[0].Hunks) != 0 {
		t.Fatalf("0-hunk ReviewFileSummary.Hunks parity mismatch: local=%#v rpc=%#v", locRev.Files[0].Hunks, rpcRev.Files[0].Hunks)
	}

	// 3. ListPermissions: a permission with 0 options must return non-nil []appport.PermissionOption{} on both local & RPC.
	agPane := ws.ActivePane()
	if agPane == nil || agPane.Agent == nil {
		t.Fatalf("expected active agent pane, got %+v", agPane)
	}
	instID := agPane.Agent.InstanceID()
	agPane.Agent.SetPermissionsForTest([]*core.PendingPermission{{
		ID:         instID + ":perm-empty-opts",
		InstanceID: instID,
		Title:      "Confirm action",
		Options:    nil,
	}})
	locPerms, lErr := local.Approvals.ListPermissions(ctx, "")
	rpcPerms, rErr := rpc.Approvals.ListPermissions(ctx, "")
	if lErr != nil || rErr != nil || len(locPerms) != 1 || len(rpcPerms) != 1 {
		t.Fatalf("ListPermissions parity mismatch: local=(%+v,%v) rpc=(%+v,%v)", locPerms, lErr, rpcPerms, rErr)
	}
	if locPerms[0].Options == nil || rpcPerms[0].Options == nil || len(locPerms[0].Options) != 0 || len(rpcPerms[0].Options) != 0 {
		t.Fatalf("0-option PermissionItem.Options parity mismatch: local=%#v rpc=%#v", locPerms[0].Options, rpcPerms[0].Options)
	}

	// 4. RetryInboxSchedule: lookup failure (rec == nil) must return Path=="" & Delivery==nil on both local & RPC.
	locRetry, lErr := local.Inbox.RetryInboxSchedule(ctx, 0, "M99999")
	rpcRetry, rErr := rpc.Inbox.RetryInboxSchedule(ctx, 0, "M99999")
	if appport.CodeOf(lErr) != appport.CodeOf(rErr) || lErr == nil {
		t.Fatalf("missing RetryInboxSchedule error code mismatch: local=%v (%s) rpc=%v (%s)", lErr, appport.CodeOf(lErr), rErr, appport.CodeOf(rErr))
	}
	if locRetry.Path != "" || rpcRetry.Path != "" || locRetry.Delivery != nil || rpcRetry.Delivery != nil {
		t.Fatalf("missing RetryInboxSchedule result parity mismatch: local=%+v rpc=%+v", locRetry, rpcRetry)
	}

	// And when RetryInboxSchedule fails after resolving a tracked message (rec != nil), both return Path and Delivery.
	orch := &parityStubInboxOrch{runID: "run_p2", target: "pn_w99", notifyErr: errors.New("scheduler down")}
	inb := mgr.Inbox()
	inb.SetOrchestrationForTest(orch)
	sent, err := inb.PostErr(inbox.Message{From: "coord", To: "human", Kind: "dispatch", Title: "retry", Body: "payload"})
	if sent.ID == 0 {
		t.Fatalf("seed message failed: %v", err)
	}
	inb.RecordDeliveryForTest(core.InboxDeliveryRecord{
		MessageID: sent.ID,
		DisplayID: sent.DisplayID(),
		State:     core.DeliveryScheduleFailed,
		RunID:     "run_p2",
		Target:    "pn_w99",
		Kind:      "dispatch",
		LastError: "initial failure",
	})
	locFail, lErr := local.Inbox.RetryInboxSchedule(ctx, sent.ID, sent.DisplayID())
	rpcFail, rErr := rpc.Inbox.RetryInboxSchedule(ctx, sent.ID, sent.DisplayID())
	if appport.CodeOf(lErr) != appport.CodeOf(rErr) || lErr == nil {
		t.Fatalf("failed RetryInboxSchedule error code mismatch: local=%v rpc=%v", lErr, rErr)
	}
	if locFail.Path != inb.Path() || rpcFail.Path != inb.Path() || locFail.Delivery == nil || rpcFail.Delivery == nil {
		t.Fatalf("failed RetryInboxSchedule payload parity mismatch: local=%+v rpc=%+v", locFail, rpcFail)
	}
}

type parityStubInboxOrch struct {
	runID     string
	target    string
	notifyErr error
}

func (s *parityStubInboxOrch) ResolveRecipient(_ context.Context, _ string) (string, string, error) {
	return s.runID, s.target, nil
}

func (s *parityStubInboxOrch) NotifyMessage(_, _, _, _ string) error {
	return s.notifyErr
}
