package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

func TestRPCClientInboxGroupsAndScriptsWireFidelity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ts := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)

	retryErrWithPayload := false
	var groupOps []string

	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, reqRaw json.RawMessage) (any, error) {
			switch action {
			case daemon.ActionMuxInbox:
				var req daemon.MuxInboxRequest
				_ = json.Unmarshal(reqRaw, &req)
				msg := daemon.MuxInboxMessage{
					ID: 7, Code: "M007", Timestamp: ts, WorkspaceID: 1, From: "dodo", To: "human", Kind: "notice", Title: "hi", Body: "body",
					ReadBy: map[string]int64{"human": 1},
				}
				del := &daemon.MuxInboxDeliveryRecord{MessageID: 7, DisplayID: "M007", State: "scheduled", Attempts: 1, UpdatedAt: ts}
				switch req.Action {
				case "list":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Messages: []daemon.MuxInboxMessage{msg}, Total: 1, Unread: 1}, nil
				case "get", "send":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Message: &msg, Delivery: del, Warning: "no hook"}, nil
				case "ack", "unack":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Identity: "human", Affected: 1, Unread: 0, Skipped: []string{"M999"}}, nil
				case "delete", "clear":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Affected: 2}, nil
				case "path":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl"}, nil
				case "pending_retries":
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Deliveries: []daemon.MuxInboxDeliveryRecord{*del}}, nil
				case "delivery", "retry_schedule", "complete":
					if req.Action == "retry_schedule" && retryErrWithPayload {
						raw, _ := json.Marshal(daemon.MuxInboxResponse{Path: "/inbox.jsonl", Delivery: del})
						return nil, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "scheduler offline", Payload: raw}
					}
					return daemon.MuxInboxResponse{OK: true, Path: "/inbox.jsonl", Delivery: del, Affected: 1}, nil
				default:
					return nil, &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: "unknown inbox action " + req.Action}
				}
			case daemon.ActionMuxGroup:
				m := decodeJSONMap(t, reqRaw)
				op, _ := m["op"].(string)
				groupOps = append(groupOps, op)
				grp := appport.GroupSummary{ID: "grp_9", Name: "arch", Topic: "wave4", CreatedAt: ts, UpdatedAt: ts}
				gmsg := appport.GroupMessageSummary{Seq: 1, GroupSeq: 1, Code: "G001", GroupID: "grp_9", SenderType: "user", SenderAlias: "alice", Body: "hello", CreatedAt: ts}
				switch op {
				case "group.list":
					return map[string]any{"ok": true, "groups": []appport.GroupSummary{grp}}, nil
				case "group.show":
					return map[string]any{"ok": true, "group": grp, "members": []appport.GroupMemberSummary{{ID: "m1", Alias: "codex"}}}, nil
				case "group.history":
					if m["group"] != "grp_9" || m["limit"] != float64(50) {
						return nil, &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: fmt.Sprintf("unexpected history req %v", m)}
					}
					return map[string]any{"ok": true, "messages": []appport.GroupMessageSummary{gmsg}, "hasMore": true}, nil
				case "group.create":
					return map[string]any{"ok": true, "group": grp}, nil
				case "group.send":
					return map[string]any{"ok": true, "message": gmsg, "warning": "offline", "unknownMentions": []string{"ghost"}}, nil
				case "group.stop":
					return map[string]any{"ok": true, "cancelled": 3}, nil
				case "group.clear":
					return map[string]any{"ok": true, "resetMembers": 2}, nil
				default:
					return nil, &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: "unexpected group op " + op}
				}
			case daemon.ActionMuxScripts:
				return daemon.MuxScriptsResponse{
					WorkspaceID: 1, WorkspaceRoot: "/repo", WorkspaceTrusted: true,
					Scripts: []daemon.MuxScriptInfo{{Name: "test", Cmd: "go test ./...", Mode: "once", Source: "config", Trusted: true}},
				}, nil
			case daemon.ActionMuxRunScript:
				ec := 0
				return daemon.MuxRunScriptResponse{
					OK: true, WorkspaceID: 1, PaneID: 5, PaneUID: "pn_5",
					Script: daemon.MuxScriptInfo{Name: "test", Cmd: "go test ./..."}, ExitCode: &ec, Output: "PASS", ElapsedMs: 42,
				}, nil
			case daemon.ActionMuxPorts:
				return daemon.MuxPortsResponse{
					DaemonID: "dmn-1", Root: "/repo",
					Ports: []daemon.MuxPortInfo{{WorkspaceID: 1, PaneID: 5, Proto: "tcp", Address: "127.0.0.1", Port: 8080, PID: 123}},
				}, nil
			default:
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected " + action}
			}
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{ClientID: "domains-test", Control: ft.control})

	// Inbox (all 11 methods + ack/unack + error payload)
	if res, err := wb.Inbox.ListInbox(ctx, appport.InboxListRequest{WorkspaceID: 1, UnreadOnly: true, Limit: 10}); err != nil || len(res.Messages) != 1 || res.Unread != 1 {
		t.Fatalf("ListInbox: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.GetInboxMessage(ctx, 7, "M007"); err != nil || res.Message == nil || res.Delivery == nil {
		t.Fatalf("GetInboxMessage: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.SendInboxMessage(ctx, appport.InboxSendRequest{From: "dodo", To: "human", Body: "body"}); err != nil || res.Warning != "no hook" || res.Message == nil {
		t.Fatalf("SendInboxMessage: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.AckInbox(ctx, appport.InboxAckRequest{Reader: "human", IDs: []uint64{7}}); err != nil || res.Affected != 1 || len(res.Skipped) != 1 {
		t.Fatalf("AckInbox(ack): %+v err=%v", res, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["action"] != "ack" {
		t.Fatalf("AckInbox(ack) wire action = %v", m["action"])
	}
	if _, err := wb.Inbox.AckInbox(ctx, appport.InboxAckRequest{Unread: true, Reader: "human", MessageRefs: []string{"M007"}}); err != nil {
		t.Fatalf("AckInbox(unack): %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["action"] != "unack" {
		t.Fatalf("AckInbox(unack) wire action = %v", m["action"])
	}
	if res, err := wb.Inbox.DeleteInbox(ctx, appport.InboxDeleteRequest{IDs: []uint64{7}, SkipInvalid: true}); err != nil || res.Affected != 2 {
		t.Fatalf("DeleteInbox: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.ClearInbox(ctx, 1, true); err != nil || res.Affected != 2 {
		t.Fatalf("ClearInbox: %+v err=%v", res, err)
	}
	if p, err := wb.Inbox.InboxPath(ctx); err != nil || p != "/inbox.jsonl" {
		t.Fatalf("InboxPath: %q err=%v", p, err)
	}
	if res, err := wb.Inbox.InboxDelivery(ctx, 7, "M007"); err != nil || res.Delivery == nil || res.Delivery.State != "scheduled" {
		t.Fatalf("InboxDelivery: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.PendingInboxRetries(ctx); err != nil || len(res.Deliveries) != 1 {
		t.Fatalf("PendingInboxRetries: %+v err=%v", res, err)
	}
	if res, err := wb.Inbox.RetryInboxSchedule(ctx, 7, "M007"); err != nil || res.Affected != 1 {
		t.Fatalf("RetryInboxSchedule ok: %+v err=%v", res, err)
	}
	retryErrWithPayload = true
	if res, err := wb.Inbox.RetryInboxSchedule(ctx, 7, "M007"); !appport.IsCode(err, appport.CodeBusy) || res.Path != "/inbox.jsonl" || res.Delivery == nil {
		t.Fatalf("RetryInboxSchedule err payload: res=%+v err=%v", res, err)
	}
	retryErrWithPayload = false
	if res, err := wb.Inbox.CompleteInboxDelivery(ctx, 7, "M007"); err != nil || res.Affected != 1 {
		t.Fatalf("CompleteInboxDelivery: %+v err=%v", res, err)
	}

	// Groups (all 6 methods)
	if res, err := wb.Groups.ListGroups(ctx, true); err != nil || len(res.Groups) != 1 {
		t.Fatalf("ListGroups: %+v err=%v", res, err)
	}
	if detail, err := wb.Groups.GetGroup(ctx, "arch", 0); err != nil || detail.Group.ID != "grp_9" || len(detail.Members) != 1 || len(detail.Messages) != 1 || !detail.HasMore {
		t.Fatalf("GetGroup: %+v err=%v", detail, err)
	}
	if g, err := wb.Groups.CreateGroup(ctx, appport.GroupCreateRequest{Name: "arch", Topic: "wave4", WorkspaceID: 1}); err != nil || g.ID != "grp_9" {
		t.Fatalf("CreateGroup: %+v err=%v", g, err)
	}
	if post, err := wb.Groups.PostGroupMessage(ctx, appport.GroupPostRequest{Group: "grp_9", Body: "hello", Targets: []string{"codex"}, Discuss: true}); err != nil || post.Message == nil || len(post.UnknownMentions) != 1 {
		t.Fatalf("PostGroupMessage: %+v err=%v", post, err)
	}
	if n, err := wb.Groups.StopGroup(ctx, "grp_9"); err != nil || n != 3 {
		t.Fatalf("StopGroup: %d err=%v", n, err)
	}
	if n, err := wb.Groups.ClearGroup(ctx, "grp_9"); err != nil || n != 2 {
		t.Fatalf("ClearGroup: %d err=%v", n, err)
	}
	if len(groupOps) != 7 {
		t.Fatalf("expected 7 group RPC ops (including show+history), got %v", groupOps)
	}

	// Scripts & Ports (all 3 methods)
	if res, err := wb.Scripts.ListScripts(ctx, "w1"); err != nil || len(res.Scripts) != 1 || !res.WorkspaceTrusted {
		t.Fatalf("ListScripts: %+v err=%v", res, err)
	}
	if res, err := wb.Scripts.RunScript(ctx, appport.RunScriptRequest{Workspace: "w1", Name: "test", Wait: true, TimeoutMs: 5000}); err != nil || !res.OK || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("RunScript: %+v err=%v", res, err)
	}
	if res, err := wb.Scripts.ListPorts(ctx, "w1"); err != nil || len(res.Ports) != 1 || res.Ports[0].Port != 8080 {
		t.Fatalf("ListPorts: %+v err=%v", res, err)
	}
}

func TestRPCClientSubscribeEventsAndFollowPaneLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("onReady_resync_daemon_changed_seq_gap_and_monotonic_seq", func(t *testing.T) {
		var gotReq daemon.MuxSubscribeRequest
		subDone := make(chan struct{})
		releaseStream := make(chan struct{})

		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(subCtx context.Context, _ string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				defer close(subDone)
				gotReq = req
				onReady()

				exit0 := 0
				events := []daemon.MuxEvent{
					{DaemonID: "dmn-new", Seq: 100, Type: appport.EventTypeResyncRequired, ResyncRequired: true, ResyncReason: appport.ResyncReasonDaemonChanged, Detail: "restarted"},
					{DaemonID: "dmn-new", Seq: 101, Type: appport.EventTypeResyncRequired, ResyncRequired: true, ResyncReason: appport.ResyncReasonSeqGap, Detail: "ring evicted"},
					{DaemonID: "dmn-new", Seq: 102, Type: "pane.output", WorkspaceID: 1, WorkspaceRef: "w1", PaneID: 2, PaneRef: "w1:t1:p2", PaneUID: "pn_2", Text: "line1"},
					{DaemonID: "dmn-new", Seq: 103, Type: "pane.exited", WorkspaceID: 1, PaneID: 2, PaneUID: "pn_2", ExitCode: &exit0},
				}
				for _, ev := range events {
					raw, _ := json.Marshal(ev)
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				// Malformed JSON frame must be safely ignored without dropping stream.
				if err := onEvent(json.RawMessage(`{broken-json`)); err != nil {
					return err
				}
				// Final monotonic event.
				raw, _ := json.Marshal(daemon.MuxEvent{DaemonID: "dmn-new", Seq: 104, Type: "agent.turn_end", PaneUID: "pn_2"})
				if err := onEvent(raw); err != nil {
					return err
				}
				select {
				case <-releaseStream:
				case <-subCtx.Done():
				}
				return subCtx.Err()
			},
		})

		ch, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
			SinceSeq:         12,
			ExpectedDaemonID: "dmn-old",
			Target:           "pn_2",
			Types:            []string{"pane.output", "pane.exited", "agent.turn_end"},
		})
		if err != nil {
			t.Fatalf("SubscribeEvents: %v", err)
		}

		if gotReq.Kind != "events" || gotReq.SinceSeq != 12 || !gotReq.Replay || gotReq.ExpectedDaemonID != "dmn-old" || gotReq.Target != "pn_2" {
			t.Fatalf("unexpected subscribe wire request: %+v", gotReq)
		}

		var received []appport.EventEnvelope
		for len(received) < 5 {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("channel closed early after %d events", len(received))
				}
				received = append(received, ev)
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for events, got %d", len(received))
			}
		}

		if !received[0].NeedsResync() || received[0].ResyncReason != appport.ResyncReasonDaemonChanged || received[0].DaemonID != "dmn-new" {
			t.Fatalf("event[0] expected daemon_changed resync, got %+v", received[0])
		}
		if !received[1].NeedsResync() || received[1].ResyncReason != appport.ResyncReasonSeqGap {
			t.Fatalf("event[1] expected seq_gap resync, got %+v", received[1])
		}
		if received[3].ExitCode == nil || *received[3].ExitCode != 0 {
			t.Fatalf("event[3] expected ExitCode=0, got %+v", received[3])
		}
		for i := 1; i < len(received); i++ {
			if received[i].Seq <= received[i-1].Seq {
				t.Fatalf("non-monotonic Seq: [%d]=%d <= [%d]=%d", i, received[i].Seq, i-1, received[i-1].Seq)
			}
		}

		unsub()
		close(releaseStream)
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("subscribe goroutine did not exit after unsub()")
		}
		// Channel must close cleanly after goroutine exits.
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("expected channel to be closed after unsub()")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("channel did not close after unsub()")
		}
	})

	t.Run("handshake_error_before_onReady_and_canceled_ctx", func(t *testing.T) {
		subDone := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), _ func(json.RawMessage) error) error {
				defer close(subDone)
				return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "pane not found"}
			},
		})
		ch, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Target: "pn_missing"})
		if !appport.IsCode(err, appport.CodeNotFound) || ch != nil {
			t.Fatalf("expected CodeNotFound and nil chan, got ch=%v err=%v", ch, err)
		}
		unsub()
		select {
		case <-subDone:
		case <-time.After(2 * time.Second):
			t.Fatal("failed subscribe goroutine leaked")
		}

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := wb.Events.SubscribeEvents(canceledCtx, appport.SubscribeRequest{}); !appport.IsCode(err, appport.CodeCancelled) {
			t.Fatalf("pre-canceled SubscribeEvents: got %v (%q)", err, appport.CodeOf(err))
		}
	})

	t.Run("midstream_error_emits_resync_required", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), _ func(json.RawMessage) error) error {
				onReady()
				return errors.New("broken pipe")
			},
		})
		ch, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{})
		if err != nil {
			t.Fatalf("SubscribeEvents: %v", err)
		}
		defer unsub()

		var last appport.EventEnvelope
		count := 0
		for ev := range ch {
			last = ev
			count++
		}
		if count != 1 || !last.NeedsResync() || !strings.Contains(last.ResyncReason, "broken pipe") {
			t.Fatalf("expected synthetic stream_error resync event, got count=%d ev=%+v", count, last)
		}
	})

	t.Run("event_without_onReady_does_not_deadlock", func(t *testing.T) {
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, _ func(), onEvent func(json.RawMessage) error) error {
				raw, _ := json.Marshal(daemon.MuxEvent{Seq: 1, Type: "pane.output", Text: "direct"})
				return onEvent(raw)
			},
		})
		ch, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{})
		if err != nil {
			t.Fatalf("SubscribeEvents: %v", err)
		}
		defer unsub()
		var got []appport.EventEnvelope
		for ev := range ch {
			got = append(got, ev)
		}
		if len(got) != 1 || got[0].Seq != 1 || got[0].Text != "direct" {
			t.Fatalf("expected 1 direct event, got %+v", got)
		}
	})

	t.Run("buffer_overflow_marks_tail_resync_required", func(t *testing.T) {
		pushedAll := make(chan struct{})
		wb := client.NewRPCClient("inmem", client.Options{
			Subscribe: func(_ context.Context, _ string, _ daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
				onReady()
				for seq := uint64(1); seq <= 140; seq++ {
					raw, _ := json.Marshal(daemon.MuxEvent{Seq: seq, Type: "pane.output"})
					if err := onEvent(raw); err != nil {
						return err
					}
				}
				close(pushedAll)
				return nil
			},
		})
		ch, unsub, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{})
		if err != nil {
			t.Fatalf("SubscribeEvents: %v", err)
		}
		defer unsub()

		// Wait until producer finishes bursting >128 events before draining so overflow is 100% deterministic.
		select {
		case <-pushedAll:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for overflow burst")
		}

		sawOverflow := false
		var lastSeq uint64
		for ev := range ch {
			if ev.Seq <= lastSeq {
				t.Fatalf("non-monotonic Seq after overflow: %d <= %d", ev.Seq, lastSeq)
			}
			if lastSeq > 0 && ev.Seq > lastSeq+1 {
				// Any sequence gap MUST be flagged on the very first surviving event after the gap.
				if !ev.ResyncRequired || ev.ResyncReason != appport.ResyncReasonBufferOverflow {
					t.Fatalf("gap %d->%d missing ResyncRequired on first surviving event: %+v", lastSeq, ev.Seq, ev)
				}
			}
			if ev.ResyncRequired && ev.ResyncReason == appport.ResyncReasonBufferOverflow {
				sawOverflow = true
			}
			lastSeq = ev.Seq
		}
		if !sawOverflow || lastSeq != 140 {
			t.Fatalf("expected client_buffer_overflow on first post-gap event and tail Seq=140, sawOverflow=%v lastSeq=%d", sawOverflow, lastSeq)
		}
	})

	t.Run("follow_pane_wire_fidelity_and_zero_goroutine_leaks", func(t *testing.T) {
		runtime.GC()
		baseline := runtime.NumGoroutine()

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			var gotReq daemon.MuxSubscribeRequest
			wb := client.NewRPCClient("inmem", client.Options{
				Subscribe: func(subCtx context.Context, _ string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
					wg.Add(1)
					defer wg.Done()
					gotReq = req
					onReady()
					raw, _ := json.Marshal(daemon.MuxEvent{Seq: 1, Type: "pane.snapshot", PaneUID: "pn_term", Text: "\x1b[36m$\x1b[0m "})
					if err := onEvent(raw); err != nil {
						return err
					}
					<-subCtx.Done()
					return subCtx.Err()
				},
			})

			ch, unsub, err := wb.Terminal.FollowPane(ctx, appport.TerminalFollowRequest{
				Target:          "pn_term",
				ScrollbackLines: 250,
				ANSI:            true,
				IncludeSnapshot: true,
			})
			if err != nil {
				t.Fatalf("iter %d FollowPane: %v", i, err)
			}
			if gotReq.Kind != "follow" || gotReq.Target != "pn_term" || gotReq.ScrollbackLines != 250 || !gotReq.ANSI || !gotReq.IncludeSnapshot {
				t.Fatalf("unexpected FollowPane wire req: %+v", gotReq)
			}
			select {
			case ev := <-ch:
				if ev.Type != "pane.snapshot" || ev.PaneUID != "pn_term" || !strings.Contains(ev.Text, "\x1b[36m") {
					t.Fatalf("unexpected FollowPane event: %+v", ev)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("iter %d timed out waiting for snapshot event", i)
			}
			unsub()
			for range ch {
			}
		}

		wg.Wait()
		// Allow brief scheduler settle and confirm no leaked subscriber goroutines.
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			runtime.GC()
			if runtime.NumGoroutine() <= baseline+2 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if after := runtime.NumGoroutine(); after > baseline+2 {
			t.Fatalf("suspected goroutine leak after FollowPane cancellations: baseline=%d after=%d", baseline, after)
		}
	})
}
