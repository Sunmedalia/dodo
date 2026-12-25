package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
)

func TestDiagnosticsSummaryIncludesHealthAndExcludesSensitiveData(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		DaemonID:    "diag-daemon-1",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Seed sensitive data that MUST NOT leak into DiagnosticsSummary JSON.
	secretToken := "sk-live-SUPER_SECRET_CREDENTIAL_998877"
	secretBody := "CONFIDENTIAL_INBOX_BODY_DO_NOT_LEAK"
	secretPrompt := "SECRET_TASK_SPEC_WITH_API_KEY=" + secretToken
	t.Setenv("DODO_TEST_DIAG_SECRET_ENV", secretToken)

	// Trigger an inbox message with secret body + a simulated event seq gap.
	mgr.Inbox().Post(inbox.Message{
		From:  "claude",
		To:    "dodo",
		Kind:  "message",
		Title: "Alert",
		Body:  secretBody,
	})
	mgr.events = events.NewBus(events.WithHistoryCapacity(2, 2))
	for i := 0; i < 6; i++ {
		mgr.publishEvent(events.Event{Type: "inbox.message", Detail: "x"})
	}
	subPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{Kind: "events", SinceSeq: 1, NoFollow: true})
	_ = mgr.HandleSubscribeRPC(ctx, subPayload, func(json.RawMessage) error { return nil })

	// Seed an active orchestration run with an unknown/blocked task containing secret prompt text.
	st, err := o.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eng := o.New(st, &verifyBindRuntime{locs: map[string]o.Location{"t1": {Pane: "pn_w1", Root: root}}})
	created, err := eng.Do(ctx, o.Request{Op: "worker.start", ID: "t1", Title: "secret work", Spec: secretPrompt, Agent: "codex", Coordinator: "pn_coord"})
	if err != nil {
		t.Fatal(err)
	}
	show, _ := eng.Do(ctx, o.Request{Op: "run.show", ID: created.RunID})
	eng.LaunchTask(ctx, show.Runs[0], show.Runs[0].Tasks[0])
	show, _ = eng.Do(ctx, o.Request{Op: "run.show", ID: created.RunID})
	d1 := show.Runs[0].Tasks[0].Current()
	ask, err := eng.Do(ctx, o.Request{Op: "task.ask", Dispatch: d1.ID, Caller: d1.Pane, Question: "Secret gate question: " + secretToken})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Orchestration().state.mu.Lock()
	mgr.Orchestration().state.engine = eng
	mgr.Orchestration().state.mu.Unlock()

	summary := mgr.Diagnostics().Summary(ctx, DiagnosticsOptions{
		Version: "0.2.0",
		BuildID: "diag123",
		LastExitErr: &SessionExitError{
			Operation: "save",
			Path:      "/tmp/session.json",
			Hint:      "free disk space",
			Err:       errors.New("disk full"),
		},
		RestoreState: &RestoreReport{Succeeded: 2, Skipped: 1, Failed: 0, NeedsVerifyWorkers: 1},
	})

	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("marshal diagnostics: %v", err)
	}
	text := string(raw)

	// Verify required operational health signals ARE present.
	if summary.Version != "0.2.0" || summary.BuildID != "diag123" || summary.DaemonID != "diag-daemon-1" {
		t.Fatalf("build/daemon metadata mismatch: %+v", summary)
	}
	if summary.Session.LastExitOperation != "save" || summary.Session.NeedsVerifyWorkers != 1 {
		t.Fatalf("session diagnostics mismatch: %+v", summary.Session)
	}
	if summary.Events.SeqGapCount != 1 || summary.Events.CurrentSeq == 0 {
		t.Fatalf("event diagnostics mismatch: %+v", summary.Events)
	}
	if summary.Inbox.TotalMessages != 1 || summary.Inbox.UnreadCount != 1 {
		t.Fatalf("inbox diagnostics mismatch: %+v", summary.Inbox)
	}
	if summary.Orchestration.ActiveRuns != 1 || len(summary.Orchestration.BlockedTasks) != 1 || summary.Orchestration.BlockedTasks[0].OpenGateID != ask.Gates[0].ID {
		t.Fatalf("orchestration diagnostics mismatch: %+v", summary.Orchestration)
	}

	// Verify NO credentials, message bodies, prompts, or env values leak into output!
	for _, forbidden := range []string{secretToken, secretBody, secretPrompt, "DODO_TEST_DIAG_SECRET_ENV"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("diagnostics leaked sensitive string %q:\n%s", forbidden, text)
		}
	}
}
