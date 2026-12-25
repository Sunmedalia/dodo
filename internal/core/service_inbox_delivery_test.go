package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"dodo/internal/core/muxrpc"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func TestInboxDeliverySidecarPersistenceRPCAndWorkerCompletion(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	inboxPath := filepath.Join(dir, "inbox.jsonl")
	st1, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatalf("open inbox: %v", err)
	}
	orch := &stubInboxOrch{
		runID:     "run_42",
		target:    "pn_w42",
		notifyErr: errors.New("scheduler busy"),
	}
	loc := &stubInboxLocator{
		panes: map[string]InboxPaneInfo{
			"pn_w42": {WorkspaceID: 1, WorkspaceName: "main", PaneID: 2, PaneUID: "pn_w42", PaneRef: "1.2"},
		},
	}
	svc1 := NewInboxService(InboxServiceOptions{
		Store:         st1,
		Locator:       loc,
		Orchestration: orch,
	})

	// 1. Send fails scheduler -> DeliveryScheduleFailed persisted to sidecar.
	sendResp, err := muxrpc.NewInboxHandler(svc1).Inbox(context.Background(), daemon.MuxInboxRequest{
		Action: "send",
		From:   "coord",
		To:     "worker:wk_42",
		Kind:   "dispatch",
		Title:  "do task",
		Body:   "please implement",
	})
	if err != nil || !sendResp.OK || sendResp.Message == nil {
		t.Fatalf("send RPC failed: resp=%+v err=%v", sendResp, err)
	}
	if sendResp.Delivery == nil || sendResp.Delivery.State != string(DeliveryScheduleFailed) {
		t.Fatalf("expected schedule_failed delivery in send response, got %+v", sendResp.Delivery)
	}
	msgID := sendResp.Message.DisplayID()

	// 2. Simulate daemon restart: reopen store + new InboxService -> pending retry survives via sidecar!
	st2, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatalf("reopen inbox: %v", err)
	}
	orch.notifyErr = nil
	svc2 := NewInboxService(InboxServiceOptions{
		Store:         st2,
		Locator:       loc,
		Orchestration: orch,
	})
	h2 := muxrpc.NewInboxHandler(svc2)
	pendingResp, err := h2.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "pending_retries"})
	if err != nil || len(pendingResp.Deliveries) != 1 || pendingResp.Deliveries[0].DisplayID != msgID {
		t.Fatalf("expected persisted pending retry after restart, got %+v err=%v", pendingResp, err)
	}

	// 3. Retry schedule via RPC succeeds and persists DeliveryScheduled.
	retryResp, err := h2.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "retry_schedule", MessageRef: msgID})
	if err != nil || retryResp.Delivery == nil || retryResp.Delivery.State != string(DeliveryScheduled) {
		t.Fatalf("retry_schedule failed: resp=%+v err=%v", retryResp, err)
	}

	// 4. MarkRunTargetDeliveriesCompleted transitions message to DeliveryCompleted and survives restart.
	if n := svc2.MarkRunTargetDeliveriesCompleted("run_42", "pn_w42"); n != 1 {
		t.Fatalf("expected 1 message marked completed, got %d", n)
	}
	st3, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatalf("reopen inbox 3: %v", err)
	}
	svc3 := NewInboxService(InboxServiceOptions{Store: st3, Locator: loc, Orchestration: orch})
	h3 := muxrpc.NewInboxHandler(svc3)
	delResp, err := h3.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "delivery", MessageRef: msgID})
	if err != nil || delResp.Delivery == nil || delResp.Delivery.State != string(DeliveryCompleted) {
		t.Fatalf("expected completed delivery persisted across restart, got %+v err=%v", delResp, err)
	}

	// 5. SkipInvalid delete prunes deliveries cleanly.
	delOp, err := h3.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action:      "delete",
		SkipInvalid: true,
		MessageRefs: []string{msgID, "msg_nonexistent"},
	})
	if err != nil || delOp.Affected != 1 {
		t.Fatalf("SkipInvalid delete failed: %+v err=%v", delOp, err)
	}
	if _, ok := svc3.DeliveryStatus(msgID); ok {
		t.Fatalf("expected deleted message pruned from deliveries")
	}
}

func TestInboxNonRecipientAckAndFailedCompletionPreserveScheduleFailed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	st, err := inbox.Open(filepath.Join(dir, "inbox.jsonl"), inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatalf("open inbox: %v", err)
	}
	orch := &stubInboxOrch{
		runID:     "run_99",
		target:    "pn_w99",
		notifyErr: errors.New("scheduler unavailable"),
	}
	loc := &stubInboxLocator{
		panes: map[string]InboxPaneInfo{
			"pn_w99": {WorkspaceID: 1, WorkspaceName: "main", PaneID: 2, PaneUID: "pn_w99", PaneRef: "1.2"},
		},
	}
	svc := NewInboxService(InboxServiceOptions{
		Store:         st,
		Locator:       loc,
		Orchestration: orch,
	})

	h := muxrpc.NewInboxHandler(svc)
	sendResp, err := h.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action: "send",
		From:   "coord",
		To:     "worker:wk_99",
		Kind:   "dispatch",
		Title:  "retryable job",
		Body:   "payload",
	})
	if err != nil || sendResp.Message == nil {
		t.Fatalf("send: %+v err=%v", sendResp, err)
	}
	msgID := sendResp.Message.DisplayID()

	// 1. Human inspecting/acking the worker message in TUI must NOT clobber DeliveryScheduleFailed.
	if _, err := h.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action:     "ack",
		MessageRef: msgID,
		Reader:     "human",
	}); err != nil {
		t.Fatalf("human ack: %v", err)
	}
	rec, ok := svc.DeliveryStatus(msgID)
	if !ok || rec.State != DeliveryScheduleFailed {
		t.Fatalf("expected human ack to preserve schedule_failed, got %+v (ok=%v)", rec, ok)
	}

	// 2. MarkRunTargetDeliveriesCompleted must NOT overwrite an unresolved DeliveryScheduleFailed record.
	if n := svc.MarkRunTargetDeliveriesCompleted("run_99", "pn_w99"); n != 0 {
		t.Fatalf("expected 0 schedule_failed records marked completed, got %d", n)
	}
	rec, ok = svc.DeliveryStatus(msgID)
	if !ok || rec.State != DeliveryScheduleFailed {
		t.Fatalf("expected schedule_failed preserved after MarkRunTargetDeliveriesCompleted, got %+v", rec)
	}
}

type stubInboxOrch struct {
	runID     string
	target    string
	notifyErr error
	notified  int
}

func (s *stubInboxOrch) ResolveRecipient(_ context.Context, _ string) (string, string, error) {
	return s.runID, s.target, nil
}

func (s *stubInboxOrch) NotifyMessage(_, _, _, _ string) error {
	s.notified++
	return s.notifyErr
}

type stubInboxLocator struct {
	panes map[string]InboxPaneInfo
}

func (s *stubInboxLocator) ResolvePane(target string) (InboxPaneInfo, error) {
	if p, ok := s.panes[target]; ok {
		return p, nil
	}
	return InboxPaneInfo{}, errors.New("not found")
}

func (s *stubInboxLocator) ActiveTarget() (int, string, int)          { return 1, "main", 1 }
func (s *stubInboxLocator) WorkspaceTitle(int) string                 { return "main" }
func (s *stubInboxLocator) PaneRefByID(int) string                    { return "1.1" }
func (s *stubInboxLocator) PaneAliases(int, int) (string, []string)   { return "main", nil }
func (s *stubInboxLocator) LivePaneAddrs() map[string]bool            { return map[string]bool{"pn_w42": true} }
func (s *stubInboxLocator) MatchingAgentPanes(string) []InboxPaneInfo { return nil }

type slowFirstPersist struct {
	InboxStore
	calls         atomic.Int32
	held, release chan struct{}
}

func (st *slowFirstPersist) Path() string {
	if st.calls.Add(1) == 2 {
		close(st.held)
		<-st.release
	}
	return st.InboxStore.Path()
}

func TestDeliveryCannotRegressWhenEarlierWriterArrivesLast(t *testing.T) {
	st, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.jsonl"), inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	sp := &slowFirstPersist{InboxStore: st, held: make(chan struct{}), release: make(chan struct{})}
	svc := NewInboxService(InboxServiceOptions{Store: sp})
	msg, err := st.Post(inbox.Message{From: "coord", To: "worker", Body: "task"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		svc.recordDelivery(InboxDeliveryRecord{MessageID: msg.ID, DisplayID: msg.DisplayID(), State: DeliveryScheduled, RunID: "r", Target: "worker"})
		close(done)
	}()
	<-sp.held
	if svc.MarkRunTargetDeliveriesCompleted("r", "worker") != 1 {
		t.Fatal("did not mark completed")
	}
	close(sp.release)
	<-done
	before, _ := svc.DeliveryStatus(msg.DisplayID())
	restart := NewInboxService(InboxServiceOptions{Store: st})
	after, _ := restart.DeliveryStatus(msg.DisplayID())
	if after.State != before.State {
		t.Fatalf("before restart=%s after restart=%s", before.State, after.State)
	}
}

type notifyingInboxOrch struct {
	stubInboxOrch
	onNotify func(string)
}

func (o *notifyingInboxOrch) NotifyMessage(_, _, id, _ string) error {
	o.onNotify(id)
	return o.notifyErr
}

func TestInboxInitialNotificationPreservesConcurrentChanges(t *testing.T) {
	for _, action := range []string{"ack", "complete", "delete"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "inbox.jsonl")
			st, err := inbox.Open(path, inbox.DefaultMaxMessages)
			if err != nil {
				t.Fatal(err)
			}
			orch := &notifyingInboxOrch{stubInboxOrch: stubInboxOrch{runID: "run_42", target: "worker42"}}
			svc := NewInboxService(InboxServiceOptions{Store: st, Orchestration: orch})
			orch.onNotify = func(ref string) {
				id, err := svc.ResolveID(ref)
				if err != nil {
					t.Fatal(err)
				}
				switch action {
				case "ack":
					if n, err := svc.AckErr(orch.target, 0, []uint64{id}); n != 1 || err != nil {
						t.Fatalf("ack = %d, %v", n, err)
					}
				case "complete":
					svc.MarkRunTargetDeliveriesCompleted(orch.runID, orch.target)
				case "delete":
					if svc.Delete([]uint64{id}) != 1 {
						t.Fatal("delete failed")
					}
				}
			}
			msg, err := svc.PostErr(inbox.Message{From: "coord", To: "worker:wk_42", Kind: "dispatch", Body: "work"})
			if err != nil {
				t.Fatal(err)
			}
			for _, current := range []*InboxService{svc, NewInboxService(InboxServiceOptions{Store: st})} {
				rec, ok := current.DeliveryStatus(msg.DisplayID())
				if action == "delete" {
					if ok || len(current.deliveries) != 0 {
						t.Fatalf("deleted record resurrected: %+v", current.deliveries)
					}
					continue
				}
				want := DeliveryAcked
				if action == "complete" {
					want = DeliveryCompleted
				}
				if !ok || rec.State != want || rec.RunID != orch.runID || rec.Attempts != 1 {
					t.Fatalf("expected %s after scheduling, got %+v", want, rec)
				}
			}
		})
	}
}

func TestInboxInterruptedInitialNotificationIsRetryableAfterRestart(t *testing.T) {
	st, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.jsonl"), inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := st.Post(inbox.Message{From: "coord", To: "worker42", Kind: "dispatch", Body: "work"})
	if err != nil {
		t.Fatal(err)
	}
	orch := &stubInboxOrch{runID: "r", target: "worker42"}
	opts := InboxServiceOptions{Store: st, Orchestration: orch}
	svc := NewInboxService(opts)
	svc.recordDelivery(InboxDeliveryRecord{MessageID: msg.ID, DisplayID: msg.DisplayID(), Kind: msg.Kind, State: DeliveryStored, RunID: orch.runID, Target: orch.target})
	if _, err := svc.RetryScheduleNotification(t.Context(), msg.DisplayID()); err == nil || orch.notified != 0 {
		t.Fatal("retry raced initial notification")
	}
	restarted := NewInboxService(opts)
	if pending := restarted.PendingScheduleRetries(); len(pending) != 1 || pending[0].MessageID != msg.ID {
		t.Fatalf("interrupted notification lost: %+v", pending)
	}
	if rec, err := restarted.RetryScheduleNotification(t.Context(), msg.DisplayID()); err != nil || rec.State != DeliveryScheduled || orch.notified != 1 {
		t.Fatalf("retry = %+v, %v", rec, err)
	}
}
