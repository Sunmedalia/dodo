package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/daemon"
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
		PaneUID: "pn_pi1", PaneRef: "w1:t1:p2", PaneKind: PaneTerminal,
		RecipientName: "pi-1", PaneName: "pi-1", ExternalAgent: "pi",
	}
	pi2 := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 3,
		PaneUID: "pn_pi2", PaneRef: "w1:t1:p3", PaneKind: PaneTerminal,
		RecipientName: "pi-2", PaneName: "pi-2", ExternalAgent: "pi",
	}
	unnamed := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 4,
		PaneUID: "pn_unnamed", PaneRef: "w1:t1:p4", PaneKind: PaneTerminal,
		RecipientName: "", PaneName: "claude", ExternalAgent: "claude",
	}
	native := InboxPaneInfo{
		WorkspaceID: 1, WorkspaceName: "main", PaneID: 1,
		PaneUID: "pn_native", PaneRef: "w1:t1:p1", PaneKind: PaneAgent,
		RecipientName: "dodo", PaneName: "dodo",
	}
	loc := &fakeInboxPaneLocator{
		panes: map[string]InboxPaneInfo{
			"pn_pi1": pi1, "w1:t1:p2": pi1,
			"pn_pi2": pi2, "w1:t1:p3": pi2,
			"pn_unnamed": unnamed, "w1:t1:p4": unnamed,
			"pn_native": native, "w1:t1:p1": native,
		},
		wsTitles: map[int]string{1: "main"},
		liveAddrs: map[string]bool{
			"pn_pi1": true, "w1:t1:p2": true,
			"pn_pi2": true, "w1:t1:p3": true,
			"pn_unnamed": true, "w1:t1:p4": true,
			"pn_native": true, "w1:t1:p1": true,
		},
		activeWS: 1, activeTitle: "main", activePaneID: 1,
	}
	return loc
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
				WorkspaceID: 1, From: "codex", To: "dodo", Kind: "handoff", Title: "Review ready",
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

			// 5. Native Inbox tool shares exact same ack + event emission rules as RPC/TUI!
			out, err := svc.HandleAgentTool(context.Background(), 1, 1, "dodo", tools.InboxRequest{
				Action:    "ack",
				MessageID: m1.ID,
			})
			if err != nil || !strings.Contains(out, "Marked 1 message(s) read") {
				t.Fatalf("HandleAgentTool(ack) = (%q, %v)", out, err)
			}
			evs = drainBusEvents(ch)
			if len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != m1.DisplayID() {
				t.Fatalf("native tool ack must emit 1 inbox.acked event, got %+v", evs)
			}
			// Re-ack via native tool emits 0 events.
			if _, err := svc.HandleAgentTool(context.Background(), 1, 1, "dodo", tools.InboxRequest{
				Action: "ack", MessageID: m1.ID,
			}); err != nil {
				t.Fatalf("repeat HandleAgentTool(ack): %v", err)
			}
			if evs := drainBusEvents(ch); len(evs) != 0 {
				t.Fatalf("repeat native tool ack emitted %+v", evs)
			}

			// 6. RPC error code mapping: invalid vs not_found.
			inbRPC := muxrpc.NewInboxHandler(svc)
			_, err = inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "get", MessageID: 99999})
			var ce *daemon.ControlError
			if !errors.As(err, &ce) || ce.Code != daemon.CodeControlNotFound {
				t.Fatalf("missing get err = %v, want CodeControlNotFound", err)
			}
			_, err = inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "send", From: "human"})
			if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
				t.Fatalf("empty send err = %v, want CodeControlInvalid", err)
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

func TestInboxServiceParityWithWorkspaceManager(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	if mgr.Inbox() != mgr.Inbox() {
		t.Fatal("WorkspaceManager.Inbox() must return the single persistent InboxService instance")
	}
	ch, unsub := mgr.events.Subscribe(0, 16)
	defer unsub()

	resp, err := muxrpc.NewInboxHandler(mgr.Inbox()).Inbox(context.Background(), daemon.MuxInboxRequest{
		Action: "send",
		From:   "human",
		To:     "dodo",
		Body:   "unified path check",
	})
	if err != nil || !resp.OK || resp.Message == nil {
		t.Fatalf("HandleRPC send = (%+v, %v)", resp, err)
	}
	evs := drainBusEvents(ch)
	if len(evs) != 1 || evs[0].Type != "inbox.message" {
		t.Fatalf("expected exactly 1 inbox.message event, got %+v", evs)
	}

	// Native tool ack through WorkspaceManager delegates to the exact same InboxService.
	ws := mgr.ActiveWorkspace()
	if _, err := mgr.Inbox().HandleAgentTool(context.Background(), ws.ID, ws.ActivePaneID, "dodo", tools.InboxRequest{
		Action:    "ack",
		MessageID: resp.Message.ID,
	}); err != nil {
		t.Fatalf("handleAgentInboxTool(ack): %v", err)
	}
	evs = drainBusEvents(ch)
	if len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != resp.Message.DisplayID() {
		t.Fatalf("expected 1 inbox.acked event from native tool, got %+v", evs)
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
			inbRPC := muxrpc.NewInboxHandler(svc)
			resp, err := inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "send", From: "dodo", To: "task:t1", Kind: "question", Title: "hello"})
			if err != nil || !resp.OK || resp.Message == nil || !strings.Contains(resp.Warning, orch.notifyErr.Error()) {
				t.Fatalf("stored post must return a delivery warning: %+v, %v", resp, err)
			}
			evs := drainBusEvents(ch)
			if _, ok := raw.Get(resp.Message.ID); !ok || len(evs) != 1 || evs[0].Type != "inbox.message" || evs[0].InboxID != resp.Message.DisplayID() || changes != 1 {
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
			req := daemon.MuxInboxRequest{Action: "ack", SenderPane: "pn_unnamed", IDs: []uint64{one.ID, two.ID}}
			_, err = inbRPC.Inbox(context.Background(), req)
			evs = drainBusEvents(ch)
			m, _ := st.Get(one.ID)
			if err == nil || !m.IsReadBy("pn_unnamed") || len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != one.DisplayID() || changes != 1 {
				t.Fatalf("partial ack: err=%v events=%v changes=%d", err, evs, changes)
			}
			if _, err = inbRPC.Inbox(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			if evs = drainBusEvents(ch); len(evs) != 1 || evs[0].InboxID != two.DisplayID() || changes != 2 {
				t.Fatalf("retry: events=%v changes=%d", evs, changes)
			}
		})
	}
}

func TestInboxToolParityStandaloneVsWorkbench(t *testing.T) {
	t.Parallel()

	runDriver := func(t *testing.T, name string, execReq func(wsID int, agent string, req tools.InboxRequest) (string, error), seed func(inbox.Message) inbox.Message) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m1 := seed(inbox.Message{WorkspaceID: 1, From: "claude", To: "dodo", Kind: "message", Title: "WS1 initial", Body: "body 1"})
			m2 := seed(inbox.Message{WorkspaceID: 2, From: "codex", To: "dodo", Kind: "message", Title: "WS2 cross", Body: "body 2"})

			// 1. send with supersedes replacing m1
			out, err := execReq(1, "claude", tools.InboxRequest{
				Action:        "send",
				To:            "dodo",
				Kind:          "message",
				Title:         "WS1 replacement",
				Message:       "updated body",
				SupersedesRef: m1.DisplayID(),
			})
			if err != nil || !strings.Contains(out, "Posted inbox") || !strings.Contains(out, "WS1 replacement") {
				t.Fatalf("send supersedes = (%q, %v)", out, err)
			}

			// 2. list default excludes superseded m1 and WS2
			listDefault, err := execReq(1, "dodo", tools.InboxRequest{Action: "list"})
			if err != nil {
				t.Fatalf("list default: %v", err)
			}
			if !strings.Contains(listDefault, "WS1 replacement") || strings.Contains(listDefault, "WS1 initial") || strings.Contains(listDefault, "WS2 cross") {
				t.Fatalf("list default mismatch:\n%s", listDefault)
			}

			// 3. list with all_workspaces + include_superseded reveals both m1 and m2
			listAll, err := execReq(1, "dodo", tools.InboxRequest{Action: "list", AllWorkspaces: true, IncludeSuperseded: true})
			if err != nil {
				t.Fatalf("list all+superseded: %v", err)
			}
			if !strings.Contains(listAll, "WS1 initial") || !strings.Contains(listAll, "WS2 cross") || !strings.Contains(listAll, "[superseded by") {
				t.Fatalf("list all+superseded mismatch:\n%s", listAll)
			}

			// 4. get valid ref vs invalid ref
			got, err := execReq(1, "dodo", tools.InboxRequest{Action: "get", MessageRef: m2.DisplayID()})
			if err != nil || !strings.Contains(got, "WS2 cross") {
				t.Fatalf("get valid = (%q, %v)", got, err)
			}
			if _, err := execReq(1, "dodo", tools.InboxRequest{Action: "get", MessageRef: "999999"}); err == nil {
				t.Fatal("expected error for invalid get ref")
			}

			// 5. ack, unack, delete
			ackOut, err := execReq(2, "dodo", tools.InboxRequest{Action: "ack", MessageRef: m2.DisplayID()})
			if err != nil || !strings.Contains(ackOut, "Marked 1 message(s) read") {
				t.Fatalf("ack = (%q, %v)", ackOut, err)
			}
			unackOut, err := execReq(2, "dodo", tools.InboxRequest{Action: "unack", MessageRef: m2.DisplayID()})
			if err != nil || !strings.Contains(unackOut, "Marked 1 message(s) unread") {
				t.Fatalf("unack = (%q, %v)", unackOut, err)
			}
			delOut, err := execReq(2, "dodo", tools.InboxRequest{Action: "delete", MessageRef: m2.DisplayID()})
			if err != nil || !strings.Contains(delOut, "Deleted 1 inbox message(s)") {
				t.Fatalf("delete = (%q, %v)", delOut, err)
			}
		})
	}

	// Standalone inbox.ExecuteToolRequestWithAliases
	stStandalone, err := inbox.Open("", inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}
	toInboxToolReq := func(req tools.InboxRequest) inbox.ToolRequest {
		return inbox.ToolRequest{
			Action: req.Action, To: req.To, UnreadOnly: req.UnreadOnly,
			IncludeBroadcasts: req.IncludeBroadcasts, IncludeSuperseded: req.IncludeSuperseded,
			AllWorkspaces: req.AllWorkspaces, SinceID: req.SinceID, SinceRef: req.SinceRef,
			MessageID: req.MessageID, MessageRef: req.MessageRef, ReplyTo: req.ReplyTo,
			ReplyToRef: req.ReplyToRef, Supersedes: req.Supersedes, SupersedesRef: req.SupersedesRef,
			Limit: req.Limit, Kind: req.Kind, Title: req.Title, Message: req.Message,
			IDs: req.IDs, IDRefs: req.IDRefs, UpToID: req.UpToID, UpToRef: req.UpToRef,
		}
	}
	runDriver(t, "StandaloneTool", func(wsID int, agent string, req tools.InboxRequest) (string, error) {
		return inbox.ExecuteToolRequestWithAliases(stStandalone, agent, nil, wsID, "", 0, toInboxToolReq(req))
	}, func(m inbox.Message) inbox.Message {
		saved, err := stStandalone.Post(m)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	})

	// Standalone explicitly explains missing scheduler / pane capabilities.
	if _, err := inbox.ExecuteToolRequestWithAliases(stStandalone, "dodo", nil, 1, "", 0, inbox.ToolRequest{
		Action: "send", To: "task:t1", Message: "ping",
	}); err == nil || !strings.Contains(err.Error(), "standalone Inbox tool cannot schedule") {
		t.Fatalf("expected standalone orchestration capability error, got %v", err)
	}
	if _, err := inbox.ExecuteToolRequestWithAliases(stStandalone, "dodo", nil, 1, "", 0, inbox.ToolRequest{
		Action: "send", To: "pn_abc12345", Message: "ping",
	}); err == nil || !strings.Contains(err.Error(), "standalone Inbox tool cannot resolve pane") {
		t.Fatalf("expected standalone pane capability error, got %v", err)
	}

	// Workbench InboxService (both Memory and File stores)
	for _, storeKind := range []struct {
		name string
		path func(t *testing.T) string
	}{
		{"WorkbenchMemory", func(t *testing.T) string { return "" }},
		{"WorkbenchFile", func(t *testing.T) string { return filepath.Join(t.TempDir(), "inbox.jsonl") }},
	} {
		st, err := inbox.Open(storeKind.path(t), inbox.DefaultMaxMessages)
		if err != nil {
			t.Fatal(err)
		}
		svc := NewInboxService(InboxServiceOptions{Store: st, Publisher: events.NewBus()})
		runDriver(t, storeKind.name, func(wsID int, agent string, req tools.InboxRequest) (string, error) {
			return svc.HandleAgentTool(context.Background(), wsID, 0, agent, req)
		}, func(m inbox.Message) inbox.Message {
			saved, err := svc.PostErr(m)
			if err != nil {
				t.Fatal(err)
			}
			return saved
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

	// 1. Plain stored message has DeliveryStored state.
	plain, err := svc.PostErr(inbox.Message{From: "human", To: "claude", Title: "fyi"})
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok := svc.DeliveryStatus(plain.DisplayID()); !ok || rec.State != DeliveryStored {
		t.Fatalf("plain DeliveryStatus = (%+v, %v), want stored", rec, ok)
	}

	// 2. Persisted message whose scheduler failed is tracked as schedule_failed and retryable by ID.
	saved, err := svc.PostErr(inbox.Message{From: "dodo", To: "task:t1", Kind: "question", Title: "need decision"})
	if err == nil || saved.ID == 0 {
		t.Fatalf("expected post-persist scheduling error, got saved=%+v err=%v", saved, err)
	}
	pending := svc.PendingScheduleRetries()
	if len(pending) != 1 || pending[0].DisplayID != saved.DisplayID() || pending[0].State != DeliveryScheduleFailed {
		t.Fatalf("PendingScheduleRetries = %+v", pending)
	}

	// Recover scheduler and retry twice -> transitions to scheduled and second retry is a no-op.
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

	// 3. Ack advances state to acked; MarkDeliveryCompleted advances to completed.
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

func TestEventSubscriptionResyncSeqGapAndDaemonChanged(t *testing.T) {
	t.Parallel()

	// 1. Same daemon ring eviction triggers seq_gap resync before incremental replay.
	m := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), DaemonID: "daemon-A", SkipTermPTY: true})
	defer m.Close()
	m.events = events.NewBus(events.WithHistoryCapacity(4, 4))

	for i := 0; i < 10; i++ {
		m.publishEvent(events.Event{Type: "inbox.message", Detail: "msg"})
	}
	payload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		SinceSeq:         1,
		ExpectedDaemonID: "daemon-A",
		NoFollow:         true,
	})
	var received []daemon.MuxEvent
	if err := m.HandleSubscribeRPC(context.Background(), payload, func(raw json.RawMessage) error {
		if raw == nil {
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		received = append(received, ev)
		return nil
	}); err != nil {
		t.Fatalf("HandleSubscribeRPC seq_gap: %v", err)
	}
	if len(received) < 2 || received[0].Type != "events.resync_required" || !received[0].ResyncRequired || received[0].ResyncReason != "seq_gap" || received[0].DaemonID != "daemon-A" {
		t.Fatalf("expected seq_gap resync event first, got %+v", received)
	}

	// 2. Replaced daemon triggers daemon_changed resync.
	payloadReplaced, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		SinceSeq:         10,
		ExpectedDaemonID: "daemon-OLD",
		NoFollow:         true,
	})
	received = nil
	if err := m.HandleSubscribeRPC(context.Background(), payloadReplaced, func(raw json.RawMessage) error {
		if raw == nil {
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		received = append(received, ev)
		return nil
	}); err != nil {
		t.Fatalf("HandleSubscribeRPC daemon_changed: %v", err)
	}
	if len(received) != 1 || received[0].Type != "events.resync_required" || received[0].ResyncReason != "daemon_changed" || received[0].DaemonID != "daemon-A" {
		t.Fatalf("expected daemon_changed resync event, got %+v", received)
	}
}

func TestInboxDeliveryDiskUnreadAndOrchestrationAddressNormalization(t *testing.T) {
	t.Parallel()
	if !inbox.IsOrchestrationAddress("@TASK:t1") || !inbox.IsOrchestrationAddress("  worker:w-1 ") {
		t.Fatal("expected normalized orchestration addresses to be recognized")
	}

	// Reloaded disk message whose ReadBy only contains sender must report DeliveryStored (not DeliveryAcked).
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
	// Once non-sender recipient acks, DeliveryStatus transitions to DeliveryAcked.
	if _, err := st2.SetRead(inbox.ReadChange{Reader: "codex", IDs: []uint64{msg.ID}}); err != nil {
		t.Fatal(err)
	}
	svcReload := NewInboxService(InboxServiceOptions{Store: st2})
	rec2, ok := svcReload.DeliveryStatus(msg.DisplayID())
	if !ok || rec2.State != DeliveryAcked {
		t.Fatalf("expected acked reloaded message state=acked, got ok=%v rec=%+v", ok, rec2)
	}
}
