package inboxsvc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/layout"
	"dodo/internal/inbox"
)

type fakeInboxPaneLocator struct {
	panes        map[string]InboxPaneInfo
	wsTitles     map[int]string
	liveAddrs    map[string]bool
	activeWS     int
	activeTitle  string
	activePaneID int
}

func newFakeInboxPaneLocator() *fakeInboxPaneLocator {
	pi1 := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 2,
		PaneUID: "pn_pi1", PaneRef: "w1:t1:p2", PaneKind: layout.PaneTerminal,
		RecipientName: "pi-1", PaneName: "pi-1", ExternalAgent: "pi",
	}
	pi2 := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 3,
		PaneUID: "pn_pi2", PaneRef: "w1:t1:p3", PaneKind: layout.PaneTerminal,
		RecipientName: "pi-2", PaneName: "pi-2", ExternalAgent: "pi",
	}
	unnamed := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 4,
		PaneUID: "pn_unnamed", PaneRef: "w1:t1:p4", PaneKind: layout.PaneTerminal,
		RecipientName: "", PaneName: "claude", ExternalAgent: "claude",
	}
	claude := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 1,
		PaneUID: "pn_claude", PaneRef: "w1:t1:p1", PaneKind: layout.PaneTerminal,
		RecipientName: "claude", PaneName: "claude", ExternalAgent: "claude",
	}
	return &fakeInboxPaneLocator{
		panes: map[string]InboxPaneInfo{
			"pn_pi1": pi1, "w1:t1:p2": pi1,
			"pn_pi2": pi2, "w1:t1:p3": pi2,
			"pn_unnamed": unnamed, "w1:t1:p4": unnamed,
			"pn_claude": claude, "w1:t1:p1": claude,
		},
		wsTitles: map[int]string{1: "main"},
		liveAddrs: map[string]bool{
			"pn_pi1": true, "w1:t1:p2": true,
			"pn_pi2": true, "w1:t1:p3": true,
			"pn_unnamed": true, "w1:t1:p4": true,
			"pn_claude": true, "w1:t1:p1": true,
		},
		activeWS: 1, activeTitle: "main", activePaneID: 1,
	}
}

func (f *fakeInboxPaneLocator) ResolvePane(target string) (InboxPaneInfo, error) {
	if p, ok := f.panes[inbox.NormalizeRecipient(target)]; ok {
		return p, nil
	}
	return InboxPaneInfo{}, errors.New("pane not found: " + target)
}
func (f *fakeInboxPaneLocator) WorkspaceTitle(wsID int) string { return f.wsTitles[wsID] }
func (f *fakeInboxPaneLocator) PaneRefByID(paneID int) string {
	for _, p := range f.panes {
		if p.PaneID == paneID {
			return p.PaneRef
		}
	}
	return ""
}
func (f *fakeInboxPaneLocator) PaneAliases(wsID, paneID int) (string, []string) {
	for _, p := range f.panes {
		if p.WorkspaceID == wsID && p.PaneID == paneID {
			return p.WorkspaceName, []string{p.PaneRef, p.PaneUID}
		}
	}
	return f.wsTitles[wsID], nil
}
func (f *fakeInboxPaneLocator) ActiveTarget() (int, string, int) {
	return f.activeWS, f.activeTitle, f.activePaneID
}
func (f *fakeInboxPaneLocator) LivePaneAddrs() map[string]bool {
	out := make(map[string]bool, len(f.liveAddrs))
	for k, v := range f.liveAddrs {
		out[k] = v
	}
	return out
}
func (f *fakeInboxPaneLocator) MatchingAgentPanes(name string) []InboxPaneInfo {
	seen := map[int]bool{}
	var out []InboxPaneInfo
	for _, p := range f.panes {
		if seen[p.PaneID] {
			continue
		}
		if p.PaneName == name || p.ExternalAgent == name {
			seen[p.PaneID] = true
			out = append(out, p)
		}
	}
	return out
}

type fakeInboxOrch struct {
	targets   map[string]struct{ runID, target string }
	notifyErr error
	notified  []string
}

func (f *fakeInboxOrch) ResolveRecipient(_ context.Context, addr string) (string, string, error) {
	if t, ok := f.targets[addr]; ok {
		return t.runID, t.target, nil
	}
	return "", "", errors.New("unknown orchestration target: " + addr)
}
func (f *fakeInboxOrch) NotifyMessage(runID, target, msgID, kind string) error {
	f.notified = append(f.notified, runID+":"+target+":"+msgID+":"+kind)
	return f.notifyErr
}

type failingInboxStore struct {
	InboxStore
	postErr    error
	setReadErr error
}

func (f *failingInboxStore) Post(msg inbox.Message) (inbox.Message, error) {
	if f.postErr != nil {
		return inbox.Message{}, f.postErr
	}
	return f.InboxStore.Post(msg)
}

func (f *failingInboxStore) SetRead(change inbox.ReadChange) (int, error) {
	if f.setReadErr != nil {
		return 0, f.setReadErr
	}
	return f.InboxStore.SetRead(change)
}

func drainBusEvents(ch <-chan events.Event) []events.Event {
	var out []events.Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

// TestInboxServiceContractMemoryAndFile runs the exact same behavioral contract
// suite against both in-memory and file-backed stores without WorkspaceManager,
// subprocesses, or sockets.
func TestInboxServiceContractMemoryAndFile(t *testing.T) {
	t.Parallel()
	backends := []struct {
		name      string
		makeStore func(t *testing.T) *inbox.Store
	}{
		{
			name: "memory",
			makeStore: func(t *testing.T) *inbox.Store {
				st, err := inbox.Open("", inbox.DefaultMaxMessages)
				if err != nil {
					t.Fatalf("inbox.Open memory: %v", err)
				}
				return st
			},
		},
		{
			name: "file",
			makeStore: func(t *testing.T) *inbox.Store {
				st, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.jsonl"), inbox.DefaultMaxMessages)
				if err != nil {
					t.Fatalf("inbox.Open file: %v", err)
				}
				return st
			},
		},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			st := b.makeStore(t)
			loc := newFakeInboxPaneLocator()
			orch := &fakeInboxOrch{
				targets: map[string]struct{ runID, target string }{
					"task:t1": {runID: "run-1", target: "pn_pi1"},
				},
			}
			bus := events.NewBus()
			ch, unsub := bus.Subscribe(0, 64)
			defer unsub()
			changes := 0
			svc := NewInboxService(InboxServiceOptions{
				Store:         st,
				Locator:       loc,
				Orchestration: orch,
				Publisher:     bus,
				OnChange:      func() { changes++ },
			})

			// 1. Normal recipient delivery emits exactly 1 inbox.message event.
			m1, err := svc.PostErr(inbox.Message{
				WorkspaceID: 1, From: "codex", To: "claude", Kind: "handoff", Title: "Review ready",
			})
			if err != nil {
				t.Fatalf("PostErr normal: %v", err)
			}
			evs := drainBusEvents(ch)
			if len(evs) != 1 || evs[0].Type != "inbox.message" || evs[0].InboxID != m1.DisplayID() {
				t.Fatalf("expected 1 inbox.message event, got %+v", evs)
			}
			if changes != 1 {
				t.Fatalf("onChange = %d, want 1", changes)
			}

			// 2. Named pane isolation (pi-1 vs pi-2) and pane UID addressing.
			mPi1, err := svc.PostErr(inbox.Message{From: "human", To: "w1:t1:p2", Kind: "message", Title: "for pi-1"})
			if err != nil {
				t.Fatalf("PostErr pane ref: %v", err)
			}
			if mPi1.To != "pn_pi1" || mPi1.RecipientName != "pi-1" || mPi1.RecipientRef != "w1:t1:p2" {
				t.Fatalf("unexpected pi-1 resolution: %+v", mPi1)
			}
			mUnnamed, err := svc.PostErr(inbox.Message{From: "human", To: "pn_unnamed", Kind: "message", Title: "for unnamed"})
			if err != nil {
				t.Fatalf("PostErr unnamed pane UID: %v", err)
			}
			if mUnnamed.To != "pn_unnamed" || mUnnamed.RecipientName != "" {
				t.Fatalf("unnamed pane must keep empty RecipientName: %+v", mUnnamed)
			}
			// Sibling pi-2 cannot see pi-1 or unnamed pane mail.
			if got := svc.List(inbox.Filter{DirectTo: "pi-2"}); len(got) != 0 {
				t.Fatalf("pi-2 leaked sibling mail: %+v", got)
			}
			_ = drainBusEvents(ch)

			// 3. Task recipient resolves via orchestration port & notifies once.
			mTask, err := svc.PostErr(inbox.Message{From: "lead", To: "task:t1", Kind: "question", Title: "status?"})
			if err != nil {
				t.Fatalf("PostErr task recipient: %v", err)
			}
			if mTask.To != "pn_pi1" || len(orch.notified) != 1 {
				t.Fatalf("task delivery mismatch: msg=%+v notified=%+v", mTask, orch.notified)
			}
			if evs := drainBusEvents(ch); len(evs) != 1 || evs[0].Type != "inbox.message" {
				t.Fatalf("expected 1 event for task send, got %+v", evs)
			}

			// 4. Ack emits inbox.acked ONLY for changed messages; re-ack emits 0 events.
			changesBefore := changes
			n, err := svc.AckErr("pi-1", 0, []uint64{mPi1.ID, mTask.ID})
			if err != nil || n != 2 {
				t.Fatalf("first AckErr = (%d, %v), want (2, nil)", n, err)
			}
			evs = drainBusEvents(ch)
			if len(evs) != 2 || evs[0].Type != "inbox.acked" || evs[1].Type != "inbox.acked" {
				t.Fatalf("expected 2 inbox.acked events, got %+v", evs)
			}
			if changes != changesBefore+1 {
				t.Fatalf("onChange after ack = %d, want %d", changes, changesBefore+1)
			}
			// Re-ack must emit ZERO events and ZERO onChange.
			changesBefore = changes
			n, err = svc.AckErr("pi-1", 0, []uint64{mPi1.ID, mTask.ID})
			if err != nil || n != 0 {
				t.Fatalf("repeat AckErr = (%d, %v), want (0, nil)", n, err)
			}
			if evs := drainBusEvents(ch); len(evs) != 0 || changes != changesBefore {
				t.Fatalf("repeat ack emitted events=%+v or changed=%d", evs, changes-changesBefore)
			}

			// 5. AckMessages via RPC service path shares exact same ack + event emission rules.
			ackRes, err := svc.AckMessages(InboxAckInput{
				InboxAckRequest: appport.InboxAckRequest{Reader: "claude", WorkspaceID: 1, IDs: []uint64{m1.ID}},
			})
			if err != nil || ackRes.Affected != 1 {
				t.Fatalf("AckMessages = (%+v, %v)", ackRes, err)
			}
			evs = drainBusEvents(ch)
			if len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != m1.DisplayID() {
				t.Fatalf("AckMessages must emit 1 inbox.acked event, got %+v", evs)
			}
			// Re-ack emits 0 events.
			if _, err := svc.AckMessages(InboxAckInput{
				InboxAckRequest: appport.InboxAckRequest{Reader: "claude", WorkspaceID: 1, IDs: []uint64{m1.ID}},
			}); err != nil {
				t.Fatalf("repeat AckMessages: %v", err)
			}
			if evs := drainBusEvents(ch); len(evs) != 0 {
				t.Fatalf("repeat AckMessages emitted %+v", evs)
			}

			// 6. Domain error code mapping: invalid vs not_found.
			_, _, err = svc.GetMessage(InboxMessageLookup{MessageID: 99999})
			if !appport.IsCode(err, appport.CodeNotFound) {
				t.Fatalf("missing get err = %v, want CodeNotFound", err)
			}
			_, err = svc.SendMessage(appport.InboxSendRequest{From: "human"})
			if !appport.IsCode(err, appport.CodeInvalidArgument) {
				t.Fatalf("empty send err = %v, want CodeInvalidArgument", err)
			}

			// 7. SweepDeadPanes expires only owned dead panes.
			delete(loc.liveAddrs, "pn_unnamed")
			delete(loc.liveAddrs, "w1:t1:p4")
			if expired := svc.SweepDeadPanes(); expired != 1 {
				t.Fatalf("SweepDeadPanes = %d, want 1", expired)
			}
		})
	}
}

func TestInboxServiceWriteFailureEmitsNoEvents(t *testing.T) {
	t.Parallel()
	base, err := inbox.Open("", inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	failStore := &failingInboxStore{
		InboxStore: base,
		postErr:    errors.New("disk full"),
		setReadErr: errors.New("read state locked"),
	}
	bus := events.NewBus()
	ch, unsub := bus.Subscribe(0, 8)
	defer unsub()
	changes := 0
	svc := NewInboxService(InboxServiceOptions{
		Store:     failStore,
		Locator:   newFakeInboxPaneLocator(),
		Publisher: bus,
		OnChange:  func() { changes++ },
	})

	if _, err := svc.PostErr(inbox.Message{From: "a", To: "b", Kind: "message", Title: "fail"}); err == nil {
		t.Fatal("expected write failure from PostErr")
	}
	if evs := drainBusEvents(ch); len(evs) != 0 || changes != 0 {
		t.Fatalf("write failure must emit 0 events & 0 changes, got evs=%+v changes=%d", evs, changes)
	}

	failStore.postErr = nil
	saved, err := svc.PostErr(inbox.Message{From: "a", To: "b", Kind: "message", Title: "ok"})
	if err != nil {
		t.Fatalf("PostErr after recovery: %v", err)
	}
	_ = drainBusEvents(ch)
	changes = 0

	if _, err := svc.AckErr("b", 0, []uint64{saved.ID}); err == nil {
		t.Fatal("expected SetRead failure from AckErr")
	}
	if evs := drainBusEvents(ch); len(evs) != 0 || changes != 0 {
		t.Fatalf("ack failure must emit 0 events & 0 changes, got evs=%+v changes=%d", evs, changes)
	}
}

type failSecondReadStore struct {
	InboxStore
	writes int
}

func (s *failSecondReadStore) SetRead(change inbox.ReadChange) (int, error) {
	s.writes++
	if s.writes == 2 {
		return 0, errors.New("read state unavailable")
	}
	return s.InboxStore.SetRead(change)
}

func TestInboxEventsTrackCommittedWrites(t *testing.T) {
	for _, backend := range []string{"memory", "file"} {
		t.Run(backend, func(t *testing.T) {
			path := ""
			if backend == "file" {
				path = filepath.Join(t.TempDir(), "inbox.jsonl")
			}
			raw, err := inbox.Open(path, inbox.DefaultMaxMessages)
			if err != nil {
				t.Fatal(err)
			}
			st := &failSecondReadStore{InboxStore: raw}
			bus := events.NewBus()
			ch, unsub := bus.Subscribe(0, 16)
			defer unsub()
			changes := 0
			orch := &fakeInboxOrch{targets: map[string]struct{ runID, target string }{"task:t1": {"run-1", "pn_pi1"}}, notifyErr: errors.New("scheduler unavailable")}
			svc := NewInboxService(InboxServiceOptions{Store: st, Locator: newFakeInboxPaneLocator(), Orchestration: orch, Publisher: bus, OnChange: func() { changes++ }})
			out, err := svc.SendMessage(appport.InboxSendRequest{From: "dodo", To: "task:t1", Kind: "question", Title: "hello"})
			if err != nil || out.Message.ID == 0 || !strings.Contains(out.Warning, orch.notifyErr.Error()) {
				t.Fatalf("stored post must return a delivery warning: %+v, %v", out, err)
			}
			evs := drainBusEvents(ch)
			if _, ok := raw.Get(out.Message.ID); !ok || len(evs) != 1 || evs[0].Type != "inbox.message" || evs[0].InboxID != out.Message.DisplayID() || changes != 1 {
				t.Fatalf("stored=%v events=%v changes=%d", ok, evs, changes)
			}
			one, err := svc.PostErr(inbox.Message{From: "dodo", To: "pn_unnamed", Title: "one"})
			if err != nil {
				t.Fatal(err)
			}
			two, err := svc.PostErr(inbox.Message{From: "dodo", To: "claude", Title: "two"})
			if err != nil {
				t.Fatal(err)
			}
			drainBusEvents(ch)
			changes = 0
			ackReq := InboxAckInput{InboxAckRequest: appport.InboxAckRequest{SenderPane: "pn_unnamed", IDs: []uint64{one.ID, two.ID}}}
			_, err = svc.AckMessages(ackReq)
			evs = drainBusEvents(ch)
			m, _ := st.Get(one.ID)
			if err == nil || !m.IsReadBy("pn_unnamed") || len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != one.DisplayID() || changes != 1 {
				t.Fatalf("partial ack: err=%v events=%v changes=%d", err, evs, changes)
			}
			if _, err = svc.AckMessages(ackReq); err != nil {
				t.Fatal(err)
			}
			if evs = drainBusEvents(ch); len(evs) != 1 || evs[0].InboxID != two.DisplayID() || changes != 2 {
				t.Fatalf("retry: events=%v changes=%d", evs, changes)
			}
		})
	}
}

func TestInboxDeliveryStatesAndIdempotentRetry(t *testing.T) {
	t.Parallel()

	st, err := inbox.Open("", inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	orch := &fakeInboxOrch{
		targets:   map[string]struct{ runID, target string }{"task:t1": {"run-1", "pn_pi1"}},
		notifyErr: errors.New("scheduler offline"),
	}
	svc := NewInboxService(InboxServiceOptions{
		Store:         st,
		Locator:       newFakeInboxPaneLocator(),
		Orchestration: orch,
		Publisher:     events.NewBus(),
	})

	plain, err := svc.PostErr(inbox.Message{From: "human", To: "claude", Title: "fyi"})
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := svc.DeliveryStatus(plain.DisplayID()); !ok || rec.State != DeliveryStored {
		t.Fatalf("plain DeliveryStatus = (%+v, %v), want stored", rec, ok)
	}

	saved, err := svc.PostErr(inbox.Message{From: "dodo", To: "task:t1", Kind: "question", Title: "need decision"})
	if err == nil || saved.ID == 0 {
		t.Fatalf("expected post-persist scheduling error, got saved=%+v err=%v", saved, err)
	}
	pending := svc.PendingScheduleRetries()
	if len(pending) != 1 || pending[0].DisplayID != saved.DisplayID() || pending[0].State != DeliveryScheduleFailed {
		t.Fatalf("PendingScheduleRetries = %+v", pending)
	}

	orch.notifyErr = nil
	rec, err := svc.RetryScheduleNotification(context.Background(), saved.DisplayID())
	if err != nil || rec.State != DeliveryScheduled || rec.Attempts != 2 {
		t.Fatalf("RetryScheduleNotification = (%+v, %v)", rec, err)
	}
	if len(svc.PendingScheduleRetries()) != 0 {
		t.Fatalf("expected 0 pending retries after recovery, got %+v", svc.PendingScheduleRetries())
	}
	beforeCalls := len(orch.notified)
	if rec2, err := svc.RetryScheduleNotification(context.Background(), saved.DisplayID()); err != nil || rec2.State != DeliveryScheduled || len(orch.notified) != beforeCalls {
		t.Fatalf("idempotent second retry should not re-notify: rec=%+v err=%v calls=%d->%d", rec2, err, beforeCalls, len(orch.notified))
	}

	if _, err := svc.SetReadWithEvents(inbox.ReadChange{Reader: "pi-1", IDs: []uint64{saved.ID}}, true); err != nil {
		t.Fatal(err)
	}
	if rec, _ := svc.DeliveryStatus(saved.DisplayID()); rec.State != DeliveryAcked {
		t.Fatalf("after ack state = %q, want acked", rec.State)
	}
	if !svc.MarkDeliveryCompleted(saved.DisplayID()) {
		t.Fatal("MarkDeliveryCompleted returned false")
	}
	if rec, _ := svc.DeliveryStatus(saved.DisplayID()); rec.State != DeliveryCompleted {
		t.Fatalf("after completion state = %q, want completed", rec.State)
	}
}

func TestInboxDeliveryDiskUnreadAndOrchestrationAddressNormalization(t *testing.T) {
	t.Parallel()
	if !inbox.IsOrchestrationAddress("@TASK:t1") || !inbox.IsOrchestrationAddress("  worker:w-1 ") {
		t.Fatal("expected normalized orchestration addresses to be recognized")
	}

	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st1, err := inbox.Open(path, inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := st1.Post(inbox.Message{From: "claude", To: "codex", Kind: "message", Title: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := inbox.Open(path, inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewInboxService(InboxServiceOptions{Store: st2})
	rec, ok := svc.DeliveryStatus(msg.DisplayID())
	if !ok || rec.State != DeliveryStored {
		t.Fatalf("expected unread reloaded message state=stored, got ok=%v rec=%+v", ok, rec)
	}
	if _, err := st2.SetRead(inbox.ReadChange{Reader: "codex", IDs: []uint64{msg.ID}}); err != nil {
		t.Fatal(err)
	}
	svcReload := NewInboxService(InboxServiceOptions{Store: st2})
	rec2, ok := svcReload.DeliveryStatus(msg.DisplayID())
	if !ok || rec2.State != DeliveryAcked {
		t.Fatalf("expected acked reloaded message state=acked, got ok=%v rec=%+v", ok, rec2)
	}
}
