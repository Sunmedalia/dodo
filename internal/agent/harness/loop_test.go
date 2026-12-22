package harness

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/llm"
)

func TestParseLoopCommand(t *testing.T) {
	c1, err := ParseLoopCommand(`5m --max 4 --until "go test ./..." --fresh check CI`, 5)
	if err != nil {
		t.Fatalf("periodic parse: %v", err)
	}
	if c1.Action != "start" || c1.Config.Kind != LoopKindPeriodic || c1.Config.Interval != 5*time.Minute || c1.Config.MaxIterations != 4 || !c1.Config.FreshContext || c1.Config.UntilCmd != "go test ./..." || c1.Config.Prompt != "check CI" {
		t.Fatalf("unexpected c1: %+v", c1)
	}

	c2, err := ParseLoopCommand(`every 2m check logs`, 5)
	if err != nil || c2.Config.Kind != LoopKindPeriodic || c2.Config.Interval != 2*time.Minute || c2.Config.Prompt != "check logs" {
		t.Fatalf("every parse failed: %+v err=%v", c2, err)
	}

	c3, err := ParseLoopCommand(`--max 3 --until-match "ALL PASS" fix tests`, 5)
	if err != nil || c3.Config.Kind != LoopKindContinuous || c3.Config.MaxIterations != 3 || c3.Config.UntilMatch != "ALL PASS" || c3.Config.Prompt != "fix tests" {
		t.Fatalf("continuous parse failed: %+v err=%v", c3, err)
	}

	for _, sub := range []string{"status", "pause", "resume", "now", "stop"} {
		c, err := ParseLoopCommand(sub, 5)
		if err != nil || c.Action != sub {
			t.Fatalf("sub %s failed: %+v err=%v", sub, c, err)
		}
	}

	if _, err := ParseLoopCommand(`1s too fast`, 5); err == nil {
		t.Fatal("expected interval < minLoopInterval error")
	}
	if _, err := ParseLoopCommand(`--until-match "[invalid" prompt`, 5); err == nil {
		t.Fatal("expected invalid regex error")
	}
	if _, err := ParseLoopCommand(`--max 2`, 5); err == nil {
		t.Fatal("expected empty prompt error")
	}
}

func TestLoopContinuousUntilMatchAndFresh(t *testing.T) {
	var seenDigest atomic.Bool
	prov := &goalLoopProvider{
		handler: func(call int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			if call == 2 {
				for _, m := range req.Messages {
					for _, p := range m.Parts {
						if strings.Contains(p.Text, "Previous iteration digest:") && strings.Contains(p.Text, "progress-1") {
							seenDigest.Store(true)
						}
					}
				}
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Status: ALL GREEN"})
				return llm.Usage{}, "end_turn", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "progress-1"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	sess := newGoalTestSession(t, prov, "loop-match")
	st, err := RunLoop(context.Background(), sess, LoopConfig{
		Prompt:        "iterate",
		MaxIterations: 5,
		UntilMatch:    `ALL GREEN`,
		FreshContext:  true,
		Cooldown:      5 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("RunLoop: %v", err)
	}
	if st.Status != LoopCompleted || st.LastOutcome != "until_met" || st.Iteration != 2 {
		t.Fatalf("unexpected loop state: %+v", st)
	}
	if !seenDigest.Load() {
		t.Fatal("expected --fresh carry-over digest in iteration 2 prompt")
	}
}

func TestLoopConsecutiveErrorsPause(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
			return llm.Usage{}, "", errors.New("provider boom")
		},
	}
	sess := newGoalTestSession(t, prov, "loop-err")
	st, err := RunLoop(context.Background(), sess, LoopConfig{
		Prompt:        "retry task",
		MaxIterations: 10,
		Cooldown:      2 * time.Millisecond,
	}, nil)
	if err == nil {
		t.Fatal("expected error from consecutive failures")
	}
	if st.Status != LoopPaused || st.ConsecutiveErrors != maxLoopConsecutiveErr || st.Iteration != maxLoopConsecutiveErr {
		t.Fatalf("expected paused after %d consecutive errors, got %+v", maxLoopConsecutiveErr, st)
	}
}

func TestLoopPeriodicFiresAndStops(t *testing.T) {
	oldMin := minLoopInterval
	minLoopInterval = 10 * time.Millisecond
	t.Cleanup(func() { minLoopInterval = oldMin })

	prov := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "tick ok"})
			return llm.Usage{}, "end_turn", nil
		},
	}
	sess := newGoalTestSession(t, prov, "loop-periodic")
	st, err := RunLoop(context.Background(), sess, LoopConfig{
		Prompt:        "health check",
		Interval:      20 * time.Millisecond,
		MaxIterations: 2,
	}, nil)
	if err != nil {
		t.Fatalf("RunLoop periodic: %v", err)
	}
	if st.Status != LoopCompleted || st.Iteration != 2 {
		t.Fatalf("unexpected periodic state: %+v", st)
	}
}

func TestLoopTimeoutDuringActivePromptReportsTimeout(t *testing.T) {
	prov := &goalLoopProvider{
		handler: func(call int, _ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
			time.Sleep(120 * time.Millisecond)
			return llm.Usage{}, "", context.DeadlineExceeded
		},
	}
	sess := newGoalTestSession(t, prov, "loop-timeout-mid")
	st, err := RunLoop(context.Background(), sess, LoopConfig{
		Prompt:        "slow check",
		MaxIterations: 3,
		Timeout:       50 * time.Millisecond,
	}, nil)
	if err != nil {
		t.Fatalf("RunLoop timeout: %v", err)
	}
	if st.Status != LoopCompleted || st.LastOutcome != "timeout" {
		t.Fatalf("expected LoopCompleted/timeout on mid-prompt deadline, got %+v", st)
	}
}
