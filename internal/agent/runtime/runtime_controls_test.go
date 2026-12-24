package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/config"
)

func TestRuntimeSessionControlsQueueRewindLoopHistoryAndMCP(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	sessDir := t.TempDir()
	cpDir := t.TempDir()
	scratchDir := t.TempDir()

	prov := &scriptedProvider{
		steps: []scriptedStep{
			{text: "first reply", stopReason: "end_turn"},
			{text: "loop iteration ok DONE", stopReason: "end_turn"},
		},
	}

	s, err := NewSession(Options{
		WorkspaceRoot: ws,
		SessionDir:    sessDir,
		CheckpointDir: cpDir,
		ScratchDir:    scratchDir,
		Provider:      prov,
		ProviderID:    "mock",
		Model:         "mock-1",
		Interactive:   true,
		AutoApprove:   true,
		Config:        config.Default().NativeAgent,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer s.Close()

	// 1. Run a turn, verify history projection & rewind points.
	res, err := s.Send(context.Background(), "hello runtime", harness.PromptOptions{})
	if err != nil || res.Status != TurnCompleted {
		t.Fatalf("Send failed: res=%+v err=%v", res, err)
	}
	hist := s.ReplayTranscript()
	if len(hist) < 2 || hist[0].Kind != "user" || !strings.Contains(hist[0].Text, "hello runtime") {
		t.Fatalf("unexpected ReplayTranscript: %+v", hist)
	}
	pts := s.ListRewindPoints()
	if len(pts) == 0 {
		t.Fatalf("expected at least 1 rewind point after turn")
	}

	// 2. Steer / FollowUp queue & ClearQueues (only accepts while turn is active or via harness queue).
	s.Steer("urgent steer", nil, nil)
	s.FollowUp("later follow", nil, nil)
	_, _ = s.PendingQueueCounts()
	_, _ = s.ClearQueues()

	// 3. Slash commands & MCP connect (empty config succeeds cleanly).
	if cmds := s.AvailableSlashCommands(context.Background()); len(cmds) == 0 {
		t.Fatalf("expected built-in slash commands")
	}
	if _, err := s.ConnectMCPServers(context.Background()); err != nil {
		t.Fatalf("ConnectMCPServers: %v", err)
	}

	// 4. Managed Loop completes when UntilMatch matches.
	if err := s.StartLoop(harness.LoopConfig{
		Prompt:        "check status",
		MaxIterations: 2,
		Cooldown:      10 * time.Millisecond,
		UntilMatch:    "DONE",
	}, 2); err != nil {
		t.Fatalf("StartLoop: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := s.LoopState()
		if st != nil && !st.IsActive() {
			if st.Status != harness.LoopCompleted || st.LastOutcome != "until_met" {
				t.Fatalf("unexpected loop final state: %+v", st)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := s.LoopState(); st == nil || st.Status != harness.LoopCompleted {
		t.Fatalf("expected loop completed before deadline, got %+v", st)
	}

	// 5. Rewind conversation-only succeeds and clears turns.
	if msg, filesRestored, err := s.RewindToPoint(context.Background(), pts[0], false); err != nil || filesRestored || msg == "" {
		t.Fatalf("RewindToPoint failed: msg=%q files=%v err=%v", msg, filesRestored, err)
	}

	// 6. SessionExists confirms persisted session on disk.
	exists, err := SessionExists(sessDir, ws, s.SessionID())
	if err != nil || !exists {
		t.Fatalf("expected SessionExists=true, got exists=%v err=%v", exists, err)
	}
}
