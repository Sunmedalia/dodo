package muxrpc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/inbox"
)

func TestMapDomainErrorMappings(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		err      error
		wantCode string
		wantMsg  string
	}{
		{"invalid", appport.NewError(appport.CodeInvalidArgument, "bad arg"), daemon.CodeControlInvalid, "bad arg"},
		{"not_found", appport.NewError(appport.CodeNotFound, "missing"), daemon.CodeControlNotFound, "missing"},
		{"stale", appport.NewError(appport.CodeStalePrecondition, "stale rev"), daemon.CodeControlStale, "stale rev"},
		{"busy", appport.NewError(appport.CodeBusy, "running"), daemon.CodeControlBusy, "running"},
		{"timeout", appport.NewError(appport.CodeTimeout, "too slow"), daemon.CodeControlTimeout, "too slow"},
		{"cancelled", appport.NewError(appport.CodeCancelled, "aborted"), daemon.CodeControlCancelled, "aborted"},
		{"unsupported", appport.NewError(appport.CodeUnsupported, "no op"), daemon.CodeControlUnsupported, "no op"},
		{"internal", appport.NewError(appport.CodeInternal, "boom"), daemon.CodeControlInternal, "boom"},
		{"deadline", context.DeadlineExceeded, daemon.CodeControlTimeout, context.DeadlineExceeded.Error()},
		{"passthrough_ce", &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "keep"}, daemon.CodeControlBusy, "keep"},
	}
	for _, tc := range cases {
		got := MapDomainError(tc.err)
		var ce *daemon.ControlError
		if !errors.As(got, &ce) || ce.Code != tc.wantCode || ce.Message != tc.wantMsg {
			t.Fatalf("%s: got (%T %v), want code=%q msg=%q", tc.name, got, got, tc.wantCode, tc.wantMsg)
		}
	}

	if got := MapDomainError(appport.WrapError(appport.CodeCancelled, "canceled", context.Canceled)); !errors.Is(got, context.Canceled) {
		t.Fatalf("wrapped context.Canceled should stay context.Canceled, got %v", got)
	}
	if got := MapDomainError(context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("context.Canceled should pass through, got %v", got)
	}
	if got := MapDomainError(nil); got != nil {
		t.Fatalf("nil error mapped to %v", got)
	}
}

type fakeDiagnosticsBackend struct {
	sum appport.DiagnosticsSummary
}

func (f fakeDiagnosticsBackend) DiagnosticsSnapshot(context.Context) appport.DiagnosticsSummary {
	return f.sum
}

func TestDiagnosticsHandlerWireMapping(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	r := NewRouter()
	RegisterDiagnosticsHandlers(r, fakeDiagnosticsBackend{
		sum: appport.DiagnosticsSummary{
			CapturedAt:  now,
			Version:     "0.1.18",
			BuildID:     "build-1",
			DaemonID:    "d-1",
			ProjectName: "dodo",
			Workspaces:  2,
			Session:     appport.SessionDiagnostics{SnapshotPath: "~/s.json", PauseAutoSave: true, RestoreFailed: 1},
			Events:      appport.EventDiagnostics{CurrentSeq: 99, SeqGapCount: 2, DaemonChangeCount: 7},
			Inbox:       appport.InboxDiagnostics{TotalMessages: 5, UnreadCount: 2, PendingScheduleRetries: []string{"M001"}},
			Orchestration: appport.OrchestrationDiagnostics{
				ActiveRuns:         1,
				PendingNotices:     true,
				PausedIntegrations: []string{"run_1"},
				BlockedTasks:       []appport.BlockedTaskDiagnostic{{RunID: "run_1", TaskID: "t1", Status: "blocked", OpenGateID: "g1"}},
				ReadError:          "none",
			},
		},
	})
	raw, err := r.Dispatch(context.Background(), daemon.ActionMuxDiagnostics, nil)
	if err != nil {
		t.Fatalf("dispatch diagnostics: %v", err)
	}
	var got daemon.MuxDiagnosticsResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal diagnostics: %v", err)
	}
	if got.DaemonID != "d-1" || got.Workspaces != 2 || !got.Session.PauseAutoSave ||
		got.Events.CurrentSeq != 99 || len(got.Inbox.PendingScheduleRetries) != 1 ||
		len(got.Orchestration.BlockedTasks) != 1 || got.Orchestration.BlockedTasks[0].OpenGateID != "g1" {
		t.Fatalf("unexpected diagnostics payload: %+v", got)
	}
}

type fakeSessionBackend struct {
	saveRes    SessionSaveResult
	saveErr    error
	restoreRes SessionRestoreResult
	restoreErr error
	status     appport.RestoreStatus
	retryRes   appport.RestoreStatus
	retryErr   error
	disposeRes appport.SessionDisposeResult
	disposeErr error
}

func (f *fakeSessionBackend) SaveSnapshot(string) (SessionSaveResult, error) {
	return f.saveRes, f.saveErr
}
func (f *fakeSessionBackend) RestoreSnapshot(context.Context, string, bool) (SessionRestoreResult, error) {
	return f.restoreRes, f.restoreErr
}
func (f *fakeSessionBackend) RestoreStatus() appport.RestoreStatus { return f.status }
func (f *fakeSessionBackend) RetryRestoreStatus(context.Context) (appport.RestoreStatus, error) {
	return f.retryRes, f.retryErr
}
func (f *fakeSessionBackend) DisposeSnapshot(string) (appport.SessionDisposeResult, error) {
	return f.disposeRes, f.disposeErr
}

func TestSessionHandlerWirePayloadsAndErrors(t *testing.T) {
	t.Parallel()
	fb := &fakeSessionBackend{
		saveRes: SessionSaveResult{Path: "/s.json", Workspaces: 1, Tabs: 2, Panes: 3, HiddenPanes: 1},
		status: appport.RestoreStatus{
			Path:          "/s.json",
			PauseAutoSave: true,
			Report: &appport.RestoreReport{
				Succeeded: 1,
				Failed:    1,
				Items:     []appport.RestoreReportItem{{Category: "layout", ID: "f1", Status: "failed", Retryable: true}},
			},
		},
		retryRes: appport.RestoreStatus{
			Path:   "/s.json",
			Report: &appport.RestoreReport{Succeeded: 2},
		},
		disposeRes: appport.SessionDisposeResult{OK: true, Action: "keep", Path: "/s.json", PauseAutoSave: true, Message: "kept"},
	}
	r := NewRouter()
	RegisterSessionHandlers(r, fb)

	raw, err := r.Dispatch(context.Background(), daemon.ActionMuxSaveSession, nil)
	if err != nil {
		t.Fatalf("save_session: %v", err)
	}
	var saveResp daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(raw, &saveResp); err != nil || !saveResp.OK || saveResp.Panes != 3 || saveResp.HiddenPanes != 1 {
		t.Fatalf("unexpected save resp: %+v err=%v", saveResp, err)
	}

	// Restore failure with disposal metadata attaches ControlError.Payload JSON.
	fb.restoreRes = SessionRestoreResult{
		OK:                false,
		Path:              "/s.json",
		PauseAutoSave:     true,
		DisposalOptions:   []string{"Keep snapshot"},
		SnapshotErrorKind: "future_version",
	}
	fb.restoreErr = appport.NewError(appport.CodeInvalidArgument, "version 99 unsupported")
	_, err = r.Dispatch(context.Background(), daemon.ActionMuxRestoreSession, json.RawMessage(`{"path":"/s.json"}`))
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid || ce.Message != "version 99 unsupported" || len(ce.Payload) == 0 {
		t.Fatalf("expected invalid ControlError with payload, got %v", err)
	}
	var errPayload daemon.MuxSessionSnapshotResponse
	if err := json.Unmarshal(ce.Payload, &errPayload); err != nil || !errPayload.PauseAutoSave || errPayload.SnapshotErrorKind != "future_version" {
		t.Fatalf("unexpected error payload: %+v err=%v", errPayload, err)
	}

	// Busy restore without payload maps to CodeControlBusy cleanly.
	fb.restoreRes = SessionRestoreResult{}
	fb.restoreErr = appport.NewError(appport.CodeBusy, "agent turn running")
	_, err = r.Dispatch(context.Background(), daemon.ActionMuxRestoreSession, nil)
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlBusy || len(ce.Payload) != 0 {
		t.Fatalf("expected CodeControlBusy without payload, got %v", err)
	}

	// RestoreReport, RetryRestore, DisposeSession round-trip.
	if raw, err := r.Dispatch(context.Background(), daemon.ActionMuxRestoreReport, nil); err != nil || !strings.Contains(string(raw), `"retryable":true`) {
		t.Fatalf("restore_report = (%s, %v)", raw, err)
	}
	if raw, err := r.Dispatch(context.Background(), daemon.ActionMuxRetryRestore, nil); err != nil || !strings.Contains(string(raw), `"succeeded":2`) {
		t.Fatalf("retry_restore = (%s, %v)", raw, err)
	}
	if raw, err := r.Dispatch(context.Background(), daemon.ActionMuxSessionDispose, json.RawMessage(`{"action":"keep"}`)); err != nil || !strings.Contains(string(raw), `"pauseAutoSave":true`) {
		t.Fatalf("session_dispose = (%s, %v)", raw, err)
	}
}

type fakeReviewBackend struct {
	workspaceID  int
	hasReview    bool
	stateGen     uint64
	files        []appport.ReviewFileSummary
	materialized []int
	listErr      error
	ctxRes       appport.ReviewHunkContext
	ctxErr       error
	decideOut    ReviewDecisionOutcome
	decideErr    error
}

func (f *fakeReviewBackend) OpenReviewSnapshot(int) (ReviewSnapshotHandle, error) {
	if f.listErr != nil {
		return ReviewSnapshotHandle{}, f.listErr
	}
	return ReviewSnapshotHandle{
		WorkspaceID: f.workspaceID,
		HasReview:   f.hasReview,
		StateGen:    f.stateGen,
		FileCount:   len(f.files),
		FileAt: func(index int) appport.ReviewFileSummary {
			f.materialized = append(f.materialized, index)
			return f.files[index]
		},
	}, nil
}
func (f *fakeReviewBackend) ExpandReviewContext(appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	return f.ctxRes, f.ctxErr
}
func (f *fakeReviewBackend) DecideReview(appport.ReviewHunkDecision) (ReviewDecisionOutcome, error) {
	return f.decideOut, f.decideErr
}

func TestReviewHandlerChunkingPaginationAndStalePayload(t *testing.T) {
	t.Parallel()
	fb := &fakeReviewBackend{
		workspaceID: 2,
		hasReview:   true,
		stateGen:    7,
		files: []appport.ReviewFileSummary{
			{Path: "/a.go", RelPath: "a.go", Status: "pending", Diff: "short"},
			{Path: "/b.go", RelPath: "b.go", Status: "pending", Diff: strings.Repeat("Z", 1200)},
			{Path: "/c.go", RelPath: "c.go", Status: "accepted", Diff: "tail"},
		},
		ctxRes: appport.ReviewHunkContext{
			WorkspaceID: 2,
			Path:        "/a.go",
			HunkIndex:   0,
			Direction:   "up",
			Above:       []appport.ReviewDiffLine{{Kind: "context", OldLine: 1, NewLine: 1, Text: "line1"}},
		},
	}
	h := NewReviewHandler(fb)
	h.maxPageBytes = 512 // force multi-page & chunked file split

	pages := 0
	collected, err := daemon.CollectReviewPages(context.Background(), 2, func(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
		pages++
		return h.ReviewList(req)
	})
	if err != nil {
		t.Fatalf("CollectReviewPages: %v", err)
	}
	if pages < 4 || len(collected.Files) != 3 || collected.Files[1].Diff != strings.Repeat("Z", 1200) {
		t.Fatalf("unexpected paginated review result: pages=%d files=%d", pages, len(collected.Files))
	}

	// Stale stateGen on continuation page returns CodeControlStale without materializing any file.
	fb.materialized = nil
	_, err = h.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: 2, FileOffset: 1, ExpectedStateGen: 6})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlStale {
		t.Fatalf("stale page cursor: got %v, want CodeControlStale", err)
	}
	if len(fb.materialized) != 0 {
		t.Fatalf("stale cursor materialized files %v, want none", fb.materialized)
	}
	// Negative / out-of-range cursors fail fast without materializing any file.
	for _, badReq := range []daemon.MuxReviewListRequest{
		{WorkspaceID: 2, FileOffset: -1},
		{WorkspaceID: 2, ByteOffset: -1},
		{WorkspaceID: 2, FileOffset: 3, ExpectedStateGen: 7},
	} {
		fb.materialized = nil
		_, err = h.ReviewList(badReq)
		if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
			t.Fatalf("bad cursor %+v: got %v, want CodeControlInvalid", badReq, err)
		}
		if len(fb.materialized) != 0 {
			t.Fatalf("bad cursor %+v materialized files %v, want none", badReq, fb.materialized)
		}
	}

	// Stale decision attaches MuxReviewDecideResponse JSON payload onto ControlError.
	fb.decideOut = ReviewDecisionOutcome{
		Applied: false,
		Path:    "/a.go",
		Action:  "accept",
		Stale:   true,
		Message: "review revision changed since snapshot",
	}
	fb.decideErr = appport.NewError(appport.CodeStalePrecondition, "stale review revision")
	_, err = h.ReviewDecide(daemon.MuxReviewDecideRequest{WorkspaceID: 2, Path: "/a.go", Action: "accept"})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlStale || ce.Message != "stale review revision" {
		t.Fatalf("stale decide err = %v", err)
	}
	var decPayload daemon.MuxReviewDecideResponse
	if err := json.Unmarshal(ce.Payload, &decPayload); err != nil || !decPayload.Stale || decPayload.Message != "review revision changed since snapshot" {
		t.Fatalf("stale decide payload mismatch: %+v err=%v", decPayload, err)
	}

	// Context expansion maps fields properly.
	ctxResp, err := h.ReviewContext(daemon.MuxReviewContextRequest{WorkspaceID: 2, Path: "/a.go", Direction: "up"})
	if err != nil || len(ctxResp.Above) != 1 || ctxResp.Above[0].Text != "line1" {
		t.Fatalf("review context = (%+v, %v)", ctxResp, err)
	}
}

func TestReviewHandlerLazyPageMaterialization(t *testing.T) {
	t.Parallel()
	fb := &fakeReviewBackend{
		workspaceID: 4,
		hasReview:   true,
		stateGen:    11,
		files: []appport.ReviewFileSummary{
			{Path: "/f0.go", RelPath: "f0.go", Status: "pending", Diff: strings.Repeat("a", 180)},
			{Path: "/f1.go", RelPath: "f1.go", Status: "pending", Diff: strings.Repeat("b", 1200)},
			{Path: "/f2.go", RelPath: "f2.go", Status: "pending", Diff: strings.Repeat("c", 180)},
			{Path: "/f3.go", RelPath: "f3.go", Status: "pending", Diff: strings.Repeat("d", 180)},
			{Path: "/f4.go", RelPath: "f4.go", Status: "pending", Diff: strings.Repeat("e", 180)},
		},
	}
	h := NewReviewHandler(fb)
	h.maxPageBytes = 420

	// 1. Page 0 fits f0, inspects f1 (overflow), and must NOT materialize f2..f4.
	p0, err := h.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: 4})
	if err != nil || len(p0.Files) != 1 || p0.NextFile != 1 || p0.NextByte != 0 {
		t.Fatalf("page 0 = (%+v, %v)", p0, err)
	}
	if len(fb.materialized) != 2 || fb.materialized[0] != 0 || fb.materialized[1] != 1 {
		t.Fatalf("page 0 materialized %v, want [0 1]", fb.materialized)
	}

	// 2. Chunked continuation on oversized f1 must ONLY materialize f1.
	fb.materialized = nil
	p1, err := h.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: 4, ExpectedStateGen: 11, FileOffset: 1})
	if err != nil || len(p1.FileChunk) == 0 || p1.NextFile != 1 || p1.NextByte == 0 {
		t.Fatalf("page 1 chunk = (%+v, %v)", p1, err)
	}
	if len(fb.materialized) != 1 || fb.materialized[0] != 1 {
		t.Fatalf("chunk page materialized %v, want [1]", fb.materialized)
	}

	// 3. Starting directly at FileOffset=3 must NEVER materialize f0..f2.
	fb.materialized = nil
	p3, err := h.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: 4, ExpectedStateGen: 11, FileOffset: 3})
	if err != nil || len(p3.Files) == 0 {
		t.Fatalf("page from offset 3 = (%+v, %v)", p3, err)
	}
	for _, idx := range fb.materialized {
		if idx < 3 {
			t.Fatalf("offset-3 page materialized earlier index %d (all=%v)", idx, fb.materialized)
		}
	}

	// 4. Workspace without ReviewController returns empty response with 0 materializations.
	fb.hasReview = false
	fb.materialized = nil
	empty, err := h.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: 4, FileOffset: 1})
	if err != nil || empty.WorkspaceID != 4 || len(fb.materialized) != 0 {
		t.Fatalf("no-review response = (%+v, %v), materialized=%v", empty, err, fb.materialized)
	}
}

type fakeInboxBackend struct {
	available bool
	path      string
	retryRec  *appport.InboxDeliveryRecord
	retryErr  error
	lastAck   InboxAckInput
	lastDel   InboxDeleteInput
	listOut   InboxListOutcome
}

func (f *fakeInboxBackend) Available() bool { return f.available }
func (f *fakeInboxBackend) Path() string    { return f.path }
func (f *fakeInboxBackend) ResolveIdentity(string) (string, error) {
	return "pi-1", nil
}
func (f *fakeInboxBackend) GetMessage(InboxMessageLookup) (inbox.Message, *appport.InboxDeliveryRecord, error) {
	return inbox.Message{
		ID:          1,
		Code:        "M001",
		From:        "dodo",
		To:          "pi-1",
		Kind:        "message",
		Body:        "hello",
		InjectedBy:  map[string]int64{"pi-1": 100},
		InjectCount: map[string]int{"pi-1": 1},
		RepliedBy:   map[string]int64{"pi-1": 200},
	}, nil, nil
}
func (f *fakeInboxBackend) DeliveryByRef(InboxMessageLookup) (appport.InboxDeliveryRecord, error) {
	return appport.InboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "scheduled"}, nil
}
func (f *fakeInboxBackend) PendingRetries() []appport.InboxDeliveryRecord {
	return []appport.InboxDeliveryRecord{{MessageID: 1, DisplayID: "M001", State: "schedule_failed"}}
}
func (f *fakeInboxBackend) RetrySchedule(context.Context, InboxMessageLookup) (*appport.InboxDeliveryRecord, error) {
	return f.retryRec, f.retryErr
}
func (f *fakeInboxBackend) CompleteDelivery(InboxMessageLookup) (appport.InboxDeliveryRecord, error) {
	return appport.InboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "completed"}, nil
}
func (f *fakeInboxBackend) ListMessages(appport.InboxListRequest) (InboxListOutcome, error) {
	return f.listOut, nil
}
func (f *fakeInboxBackend) SendMessage(appport.InboxSendRequest) (InboxSendOutcome, error) {
	return InboxSendOutcome{Message: inbox.Message{ID: 2, Code: "M002", From: "human", Body: "hi"}, Warning: "advisory"}, nil
}
func (f *fakeInboxBackend) AckMessages(req InboxAckInput) (appport.InboxMutationResult, error) {
	f.lastAck = req
	return appport.InboxMutationResult{Path: f.path, Identity: req.Reader, Affected: 1, Unread: 0}, nil
}
func (f *fakeInboxBackend) DeleteMessages(req InboxDeleteInput) (appport.InboxMutationResult, error) {
	f.lastDel = req
	return appport.InboxMutationResult{Path: f.path, Affected: 1, Skipped: []string{"bad"}}, nil
}
func (f *fakeInboxBackend) ClearMessages(int, string, bool) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{Path: f.path, Affected: 3}, nil
}

func TestInboxHandlerWireContractAndRetryPayload(t *testing.T) {
	t.Parallel()
	fb := &fakeInboxBackend{available: true, path: "/inbox.jsonl"}
	h := NewInboxHandler(fb)

	// Get preserves InjectedBy, InjectCount, and RepliedBy wire fields.
	got, err := h.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "get", MessageID: 1})
	if err != nil || got.Message == nil || got.Message.InjectCount["pi-1"] != 1 || got.Message.RepliedBy["pi-1"] != 200 {
		t.Fatalf("get mismatch: %+v err=%v", got, err)
	}

	// scoped-unack maps to Unread=true and forwards singular MessageID/MessageRef.
	ackResp, err := h.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action: "scoped-unack", Reader: "human", MessageID: 5, MessageRef: "M005",
	})
	if err != nil || !ackResp.OK || !fb.lastAck.Unread || fb.lastAck.MessageID != 5 || fb.lastAck.MessageRef != "M005" {
		t.Fatalf("scoped-unack mismatch: resp=%+v captured=%+v err=%v", ackResp, fb.lastAck, err)
	}

	// retry_schedule failure with delivery record attaches JSON payload to ControlError.
	fb.retryRec = &appport.InboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "schedule_failed", LastError: "down"}
	fb.retryErr = appport.NewError(appport.CodeInvalidArgument, "scheduler down")
	_, err = h.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "retry-schedule", MessageRef: "M001"})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid || len(ce.Payload) == 0 {
		t.Fatalf("retry_schedule failure err = %v", err)
	}
	var retryPayload daemon.MuxInboxResponse
	if err := json.Unmarshal(ce.Payload, &retryPayload); err != nil || retryPayload.OK || retryPayload.Delivery == nil || retryPayload.Delivery.LastError != "down" {
		t.Fatalf("retry_schedule payload mismatch: %+v err=%v", retryPayload, err)
	}

	// Unknown action returns CodeControlInvalid.
	_, err = h.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "bogus"})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("unknown action err = %v", err)
	}

	// Unavailable inbox returns CodeControlInvalid before routing.
	fb.available = false
	_, err = h.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "path"})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("unavailable inbox err = %v", err)
	}
}

type fakeAgentBackend struct{}

func (fakeAgentBackend) ListPermissions(string) ([]appport.PermissionItem, error) {
	return []appport.PermissionItem{{
		ID: "p1", WorkspaceID: 1, PaneID: 2, Title: "Run bash", CanAlways: true,
		Options: []appport.PermissionOption{{ID: "o1", Kind: "allow_once", Name: "Allow"}},
	}}, nil
}
func (fakeAgentBackend) ResolveApproval(req appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if req.Decision == "stale" {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeStalePrecondition, "stale perm")
	}
	return appport.ApprovalResult{
		Applied: false, AlreadyResolved: true, WorkspaceID: 1, PaneID: 2,
		PermissionID: req.PermissionID, ResolvedBy: "other", Reason: "already_resolved",
	}, nil
}
func (fakeAgentBackend) ExecuteAgentOp(_ context.Context, req AgentOpRequest) (AgentOpResult, error) {
	return AgentOpResult{
		OK: true, WorkspaceID: 1, PaneID: 2, Op: req.Op,
		Capabilities: &appport.AgentCapabilities{Name: "dodo", Kind: "native", SupportsResume: true},
		Sessions:     []appport.AgentSessionSummary{{ID: "s1", Title: "chat"}},
		RewindPoints: []appport.RewindPointInfo{{ID: "rw1", Files: []string{"a.go"}}},
	}, nil
}
func (fakeAgentBackend) AgentTranscriptSnapshot(string) (appport.AgentTranscriptSnapshot, error) {
	return appport.AgentTranscriptSnapshot{
		DaemonID: "d1", WorkspaceID: 1, PaneID: 2, PaneUID: "pn_abc123", Revision: 4,
		Items:       []appport.TranscriptItem{{ID: "i1", Kind: "assistant", Text: "hi"}},
		Permissions: []appport.PermissionItem{{ID: "p1", WorkspaceID: 1, PaneID: 2, Title: "Run"}},
	}, nil
}

type fakeHookBackend struct {
	last HookRequest
}

func (f *fakeHookBackend) ProcessExternalHook(_ context.Context, req HookRequest) (HookResult, error) {
	f.last = req
	if req.Event == "" {
		return HookResult{}, appport.NewError(appport.CodeInvalidArgument, "hook event is required")
	}
	return HookResult{OK: true, PiPolicyChecked: req.PiPolicy != nil, WorkspaceID: 1, PaneID: 3, State: "running", AdditionalContext: "ctx"}, nil
}

type fakePortsBackend struct{}

func (fakePortsBackend) ListListeningPorts(string) (appport.PortsListResult, error) {
	return appport.PortsListResult{
		DaemonID: "d1",
		Root:     "/repo",
		Ports:    []appport.PortInfo{{WorkspaceID: 1, PaneID: 2, Proto: "tcp", Port: 8080, Process: "node"}},
	}, nil
}

type fakeGroupService struct {
	gotPeerPID int
	gotOp      string
}

func (f *fakeGroupService) GroupWithPeerPID(_ context.Context, peerPID int, req group.Request) (group.Response, error) {
	f.gotPeerPID = peerPID
	f.gotOp = req.Op
	return group.Response{OK: true}, nil
}

func TestAgentHookPortsAndGroupPeerPIDHandlers(t *testing.T) {
	t.Parallel()
	r := NewRouter()
	hb := &fakeHookBackend{}
	gs := &fakeGroupService{}
	RegisterAgentHandlers(r, fakeAgentBackend{})
	RegisterHookHandlers(r, hb)
	RegisterPortsHandlers(r, fakePortsBackend{})
	RegisterGroupHandlers(r, gs)

	// Permissions & AlreadyResolved approve.
	raw, err := r.Dispatch(context.Background(), daemon.ActionMuxPermissions, nil)
	if err != nil || !strings.Contains(string(raw), `"canAlways":true`) {
		t.Fatalf("permissions = (%s, %v)", raw, err)
	}
	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxApprove, json.RawMessage(`{"permissionId":"p1","decision":"allow"}`))
	if err != nil || !strings.Contains(string(raw), `"alreadyResolved":true`) {
		t.Fatalf("approve already_resolved = (%s, %v)", raw, err)
	}
	_, err = r.Dispatch(context.Background(), daemon.ActionMuxApprove, json.RawMessage(`{"permissionId":"p1","decision":"stale"}`))
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlStale {
		t.Fatalf("stale approve err = %v", err)
	}

	// Agent & AgentSnapshot.
	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxAgent, json.RawMessage(`{"op":"capabilities"}`))
	if err != nil || !strings.Contains(string(raw), `"supportsResume":true`) {
		t.Fatalf("agent = (%s, %v)", raw, err)
	}
	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxAgentSnapshot, nil)
	if err != nil || !strings.Contains(string(raw), `"paneUid":"pn_abc123"`) {
		t.Fatalf("agent snapshot = (%s, %v)", raw, err)
	}

	// Hook forwards PiPolicy and maps response fields.
	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxHook, json.RawMessage(`{"agent":"pi","event":"PreToolUse","piPolicy":{"fields":{"cmd":"ls"},"incomplete":true}}`))
	if err != nil || !strings.Contains(string(raw), `"piPolicyChecked":true`) || hb.last.PiPolicy == nil || !hb.last.PiPolicy.Incomplete {
		t.Fatalf("hook = (%s, %v) last=%+v", raw, err, hb.last)
	}

	// Ports maps listening ports.
	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxPorts, nil)
	if err != nil || !strings.Contains(string(raw), `"port":8080`) {
		t.Fatalf("ports = (%s, %v)", raw, err)
	}

	// Group handler extracts daemon.ControlPeerPID from context at transport boundary.
	ctx := daemon.WithControlPeerPID(context.Background(), 42424)
	if _, err := r.Dispatch(ctx, daemon.ActionMuxGroup, json.RawMessage(`{"op":"group.list"}`)); err != nil {
		t.Fatalf("group dispatch: %v", err)
	}
	if gs.gotPeerPID != 42424 || gs.gotOp != "group.list" {
		t.Fatalf("expected peerPID=42424 op=group.list, got pid=%d op=%q", gs.gotPeerPID, gs.gotOp)
	}
}
