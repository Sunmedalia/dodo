package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/hookctrl"
	"dodo/internal/terminal"
)

func TestKernelWaitPaneRequireOutputScreenBusyAndHookReply(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.FocusKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected initial terminal pane")
	}
	sess, err := terminal.StartBackendWithOptions(newPipeTermBackend(nil), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	termPane.ActiveTerminal().Session = sess
	defer func() {
		termPane.ActiveTerminal().Session = nil
		sess.Close()
	}()
	termRef := mgr.PaneRefByID(termPane.ID)
	feedSafe := func(b []byte) {
		termPane.ActiveTerminal().VTMu.Lock()
		sess.Feed(b)
		termPane.ActiveTerminal().VTMu.Unlock()
	}

	// 1. Seed initial prompt (no busy indicator) and check RequireOutput blocks StableMs when FeedSeq == PreFeedSeq.
	feedSafe([]byte("Ready\r\n> explain repo\r\n"))
	cap0, err := mgr.Kernel().CapturePane(KernelCaptureRequest{Target: termRef, ScrollbackLines: 200, JoinWrapped: true})
	if err != nil {
		t.Fatalf("CapturePane: %v", err)
	}

	// With PreFeedSeq == current FeedSeq and RequireOutput=true, StableMs MUST NOT short-circuit before timeout.
	timeoutRes, err := mgr.Kernel().WaitPane(context.Background(), KernelWaitRequest{
		Target:        termRef,
		Idle:          true,
		RequireOutput: true,
		PreFeedSeq:    cap0.FeedSeq,
		StableMs:      50,
		IntervalMs:    20,
		TimeoutMs:     140,
	}, nil)
	if err == nil || timeoutRes.Matched {
		t.Fatalf("expected RequireOutput=true with unchanged FeedSeq not to match StableMs prematurely, got res=%+v err=%v", timeoutRes, err)
	}

	// 2. Feed new assistant output while "esc to interrupt" is visible -> screenShowsBusyIndicator blocks hookless idle,
	// then structured Stop hook arrives and WaitPane returns HookReply.
	preSeq := mgr.Kernel().Events().CurrentSeq()
	doneCh := make(chan struct{})
	var waitRes KernelWaitResult
	var waitErr error
	go func() {
		defer close(doneCh)
		waitRes, waitErr = mgr.Kernel().WaitPane(context.Background(), KernelWaitRequest{
			Target:         termRef,
			Idle:           true,
			Blocked:        true,
			Error:          true,
			Exit:           true,
			AfterSend:      true,
			RequireOutput:  true,
			PreFeedSeq:     cap0.FeedSeq,
			PreEventSeq:    preSeq,
			HasPreEventSeq: true,
			StableMs:       60,
			IntervalMs:     25,
			TimeoutMs:      2000,
		}, nil)
	}()

	time.Sleep(40 * time.Millisecond)
	// First feed keeps "esc to interrupt" -> must wait rather than treating spinner screen as idle.
	feedSafe([]byte("Working...\r\nesc to interrupt\r\n"))
	time.Sleep(100 * time.Millisecond)
	select {
	case <-doneCh:
		t.Fatalf("WaitPane matched prematurely while screen still showed busy indicator: %+v", waitRes)
	default:
	}

	// Fire structured Stop hook -> WaitPane resolves cleanly with HookReply populated.
	if _, err := mgr.Kernel().ProcessExternalHook(context.Background(), hookctrl.Request{
		Target: termRef,
		Agent:  "codex",
		Event:  "Stop",
		Payload: map[string]any{
			"last_assistant_message": "Kernel wait captured structured Stop reply.",
		},
	}); err != nil {
		t.Fatalf("ProcessExternalHook Stop: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Kernel.WaitPane after Stop hook")
	}
	if waitErr != nil || !waitRes.Matched || waitRes.State != "completed" {
		t.Fatalf("unexpected WaitPane result: res=%+v err=%v", waitRes, waitErr)
	}
	if !strings.Contains(waitRes.HookReply, "Kernel wait captured structured Stop reply.") {
		t.Fatalf("expected WaitPane HookReply populated from agent.turn_end, got %+v", waitRes)
	}
}
