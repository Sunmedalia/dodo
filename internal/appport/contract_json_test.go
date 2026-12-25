package appport

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }
func strPtr(v string) *string {
	return &v
}

// assertJSONRoundTrip verifies that v marshals to a JSON object containing every
// expected key and unmarshals back into an identical Go value.
func assertJSONRoundTrip[T any](t *testing.T, name string, want T, wantKeys ...string) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal %s into map: %v (raw=%s)", name, err, string(raw))
		}
		for _, k := range wantKeys {
			if _, ok := obj[k]; !ok {
				t.Fatalf("%s JSON missing expected key %q; raw=%s", name, k, string(raw))
			}
		}
		var got T
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s round-trip mismatch:\n got: %#v\nwant: %#v", name, got, want)
		}
	})
}

func TestSnapshotAndEventDTOJSONStability(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 12, 25, 10, 30, 0, 0, time.UTC)

	assertJSONRoundTrip(t, "WorkspaceSnapshot", WorkspaceSnapshot{
		DaemonID:          "dmn-1",
		Version:           42,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_1",
		Workspaces: []WorkspaceInfo{{
			ID: 1, Ref: "w1", UID: "ws_1", Title: "main", Root: "/repo",
			Branch: "main", IsWorktree: true, Active: true,
			ActiveTabID: 1, ActivePaneID: 2, ActivePaneUID: "pn_1", ZoomedPaneID: 2,
			SetupState: "ok", SetupMessage: "ready", PendingReviews: 3,
			Tabs: []TabInfo{{
				ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", UID: "tb_1", Title: "dev",
				Active: true, ActivePaneID: 2, ZoomedPaneID: 2, PaneCount: 2, HiddenCount: 1,
				Layout: &LayoutNodeSpec{
					Axis: "horizontal", Ratio: 0.5,
					Left:  &LayoutNodeSpec{PaneID: 1, PaneUID: "pn_0"},
					Right: &LayoutNodeSpec{PaneID: 2, PaneUID: "pn_1"},
				},
			}},
		}},
		Panes: []PaneInfo{{
			WorkspaceID: 1, WorkspaceTitle: "main", TabID: 1, TabIndex: 1, TabTitle: "dev",
			PaneID: 2, Ref: "w1:t1:p2", UID: "pn_1", Kind: "agent", Title: "dodo",
			Branch: "main", CWD: "/repo", Width: 120, Height: 40,
			Focused: true, Zoomed: true, Collapsed: false, Foreground: "zsh",
			AltScreen: true, Exited: true, ExitCode: 1, State: "blocked",
			AgentID: "dodo", AgentState: "running", AgentTurnActive: true,
			ExternalAgent: "codex", ExternalState: "idle",
			PendingPermissions: 1, Blocked: true, BlockSummary: "approval needed",
		}},
	}, "daemonId", "version", "activeWorkspaceId", "activePaneUid", "workspaces", "panes")

	assertJSONRoundTrip(t, "AgentTranscriptSnapshot", AgentTranscriptSnapshot{
		DaemonID: "dmn-1", WorkspaceID: 1, PaneID: 2, PaneUID: "pn_1",
		SessionID: "sess_1", InstanceID: "inst_1", AgentID: "dodo", IsNative: true,
		ProviderID: "openai", Model: "gpt-5", Mode: "code", ReasoningEffort: "high",
		State: "running", TurnActive: true, LastError: "warn",
		InputTokens: 100, OutputTokens: 50, LastPromptTokens: 84000,
		ContextWindow: 200000, FallbackWindow: 128000, PromptEstimated: false,
		LastCacheRead: 78000, HasPricing: true, CostUSD: 0.0125,
		OutputTokensPerSecond: 42.5, SpeedEstimated: false, Revision: 9,
		Items: []TranscriptItem{{
			ID: "it_1", Kind: "tool", Text: "ran tests", Title: "Bash",
			ToolName: "run_command", ToolStatus: "done", Summary: "ok", Detail: "exit 0",
			Finished: true, CreatedAt: ts,
		}},
		Permissions: []PermissionItem{{
			ID: "perm_1", InstanceID: "inst_1", WorkspaceID: 1, PaneID: 2,
			AgentName: "dodo", ToolName: "Bash", Title: "Run tests",
			Detail: "go test ./...", Risk: "medium", CanAlways: true,
			Options: []PermissionOption{{ID: "allow_once", Kind: "allow_once", Name: "Allow once"}},
		}},
	}, "daemonId", "workspaceId", "paneId", "paneUid", "reasoningEffort", "lastPromptTokens", "contextWindow", "lastCacheRead", "costUsd", "revision", "items", "permissions")

	assertJSONRoundTrip(t, "ReviewSnapshot", ReviewSnapshot{
		WorkspaceID: 1, StateGen: 7,
		Files: []ReviewFileSummary{{
			Path: "/repo/a.go", RelPath: "a.go", Status: "pending",
			Added: 2, Removed: 1, Revision: 3, ContentHash: "sha256:abc",
			Diff: "@@ -1 +1 @@", TotalOldLines: 10, TotalNewLines: 11, CanUndo: true,
			Hunks: []ReviewHunk{{
				Index: 0, ID: "h0", Status: "pending",
				OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 3,
				Added: 2, Removed: 1, Header: "@@ -1,2 +1,3 @@",
				Lines:        []ReviewDiffLine{{Kind: "add", OldLine: 0, NewLine: 2, Text: "x := 1"}},
				ContextAbove: 1, ContextBelow: 2,
			}},
		}},
	}, "workspaceId", "stateGen", "files")

	assertJSONRoundTrip(t, "TerminalCapture", TerminalCapture{
		WorkspaceID: 1, PaneID: 2, PaneUID: "pn_2", Width: 80, Height: 24,
		CursorX: 5, CursorY: 3, CursorVisible: true, AltScreen: true,
		Exited: true, ExitCode: 130, FeedSeq: 99, Foreground: "vim",
		ANSI: true, Text: "\x1b[32mok\x1b[0m", Lines: []string{"\x1b[32mok\x1b[0m"},
	}, "workspaceId", "paneId", "paneUid", "cursorX", "cursorY", "cursorVisible", "ansi", "lines")

	assertJSONRoundTrip(t, "EventEnvelope", EventEnvelope{
		DaemonID: "dmn-1", Seq: 100, Type: EventTypeResyncRequired, TimestampMs: 1700000000000,
		WorkspaceID: 1, WorkspaceRef: "w1", TabID: 2, PaneID: 3, PaneRef: "w1:t2:p3", PaneUID: "pn_3",
		ExitCode: intPtr(0), Detail: "gap", Text: "resync",
		ResyncRequired: true, ResyncReason: ResyncReasonSeqGap,
	}, "daemonId", "seq", "type", "timestampMs", "workspaceRef", "paneUid", "exitCode", "resyncRequired", "resyncReason")

	assertJSONRoundTrip(t, "SubscribeRequest", SubscribeRequest{
		SinceSeq: 55, ExpectedDaemonID: "dmn-1", Target: "w1:t1:p1",
		Types: []string{"pane.output", "agent.turn_end"}, Replay: true,
	}, "sinceSeq", "expectedDaemonId", "target", "types", "replay")

	assertJSONRoundTrip(t, "DiagnosticsSummary", DiagnosticsSummary{
		CapturedAt: ts, Version: "0.2.0", BuildID: "b1", DaemonID: "dmn-1", ProjectName: "dodo", Workspaces: 2,
		Session: SessionDiagnostics{
			SnapshotPath: "/tmp/s.json", LastSaveAt: ts, LastSaveError: "none",
			LastExitOperation: "save", LastExitError: "err", LastExitHint: "hint",
			PauseAutoSave: true, DisposalOptionsCount: 2, MigratedFrom: 1,
			RestoreSucceeded: 3, RestoreSkipped: 1, RestoreFailed: 1, NeedsVerifyWorkers: 1,
		},
		Events: EventDiagnostics{CurrentSeq: 88, SeqGapCount: 1, DaemonChangeCount: 2},
		Inbox:  InboxDiagnostics{TotalMessages: 5, UnreadCount: 2, PendingScheduleRetries: []string{"M001"}},
		Orchestration: OrchestrationDiagnostics{
			ActiveRuns: 1, PendingNotices: true, PausedIntegrations: []string{"run_1"},
			BlockedTasks: []BlockedTaskDiagnostic{{
				RunID: "run_1", TaskID: "t1", DispatchID: "d1", WorkerID: "w1", Agent: "codex", Status: "blocked", OpenGateID: "g1",
			}},
			ReadError: "",
		},
	}, "capturedAt", "daemonId", "session", "events", "inbox", "orchestration")

	assertJSONRoundTrip(t, "RestoreStatus", RestoreStatus{
		Path: "/tmp/session.json", PauseAutoSave: true, SnapshotErrorKind: "corrupt",
		DisposalOptions: []string{"keep", "backup_and_clear"},
		Report: &RestoreReport{
			Succeeded: 2, Skipped: 1, Failed: 1, NeedsVerifyWorkers: 1, MigratedFrom: 1, MigrationBackup: "/tmp/bak",
			Items: []RestoreReportItem{{
				Category: "session", ID: "p1", Label: "Agent 1", Status: "failed", Detail: "missing",
				Retryable: true, WorkspaceID: 1, PaneID: 2, SessionID: "s1", FilePath: "/repo/a.go",
			}},
		},
	}, "path", "pauseAutoSave", "snapshotErrorKind", "disposalOptions", "report")

	assertJSONRoundTrip(t, "ConfigSnapshot", ConfigSnapshot{
		ConfigPath: "/home/.dodo/config.toml", ProjectConfigPath: "/repo/.dodo.toml",
		UserName: "alice", DefaultAgent: "dodo", DefaultProvider: "openai", DefaultModel: "gpt-5",
		DefaultMode: "code", ReasoningEffort: "high", ThemeName: "dodo", ThemeMode: "dark",
		MouseCapture: true, SidebarShowPanes: true, ActivityIcons: "nerd",
		DesktopNotifications: "always", TerminalScrollback: 10000, SessionRestore: "auto",
		Shell: "/bin/zsh", WorkspaceRoot: "/repo", WorkspaceTrusted: true,
		AvailableThemes: []string{"dodo", "nord"},
		Providers: []ProviderSummary{{
			ID: "openai", Name: "OpenAI", Kind: "openai", BaseURL: "https://api.openai.com",
			APIKeyEnv: "OPENAI_API_KEY", HasAPIKey: true, Disabled: false, ModelCount: 2,
		}},
		Models: []ModelSummary{{
			ProviderID: "openai", ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000,
			MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true, IsDefault: true,
		}},
	}, "userName", "defaultProvider", "defaultModel", "availableThemes", "providers", "models")

	assertJSONRoundTrip(t, "WorkbenchSnapshot", WorkbenchSnapshot{
		Version: 2, SavedAt: ts, ProjectRoot: "/repo", ActiveWorkspace: 1,
		NextWSID: 3, NextPaneID: 9, SidebarOpen: boolPtr(true), SidebarWidth: 28,
		Workspaces: []MuxLayoutSpec{{
			Version: 2, WorkspaceID: 1, UID: "ws_1", NextTabID: 2, Workspace: "main",
			Root: "/repo", IsWorktree: true, Worktree: "feat", BaseRef: "main",
			Tabs: []MuxTabLayoutSpec{{
				TabID: 1, UID: "tb_1", Title: "dev", Active: true, ZoomedNode: 1, SyncInput: true,
				Layout: &MuxLayoutNodeSpec{
					NodeID: 1, PaneID: 2, UID: "pn_2", Kind: "terminal", Title: "sh",
					Dir: "/repo", TerminalCWD: "/repo/sub", Cmd: "zsh", Focused: true,
					Terms: []MuxTerminalTabSpec{{Title: "t1", CustomTitle: true, Dir: "/repo", Active: true}},
				},
				HiddenPanes: []MuxHiddenPaneSpec{{
					GroupManaged: true, Siblings: []int{1}, Axis: "vertical", Ratio: 0.4, First: true,
					Pane: MuxLayoutNodeSpec{NodeID: 2, PaneID: 3, UID: "pn_3", Kind: "agent", AgentID: "dodo", Hidden: true},
				}},
			}},
		}},
	}, "version", "savedAt", "projectRoot", "activeWorkspace", "sidebarOpen", "workspaces")
}

func TestActionAndDomainDTOJSONStability(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)

	assertJSONRoundTrip(t, "NewTabRequest", NewTabRequest{
		Workspace: "w1", Kind: "agent", Title: "chat", Agent: "dodo", Focus: boolPtr(true),
	}, "workspace", "kind", "title", "agent", "focus")
	assertJSONRoundTrip(t, "NewTabResult", NewTabResult{
		Tab:  TabInfo{ID: 2, WorkspaceID: 1, Index: 2, Title: "chat"},
		Pane: PaneInfo{WorkspaceID: 1, PaneID: 4, Ref: "w1:t2:p4", UID: "pn_4", Kind: "agent", Title: "chat"},
	}, "tab", "pane")
	assertJSONRoundTrip(t, "TabActionResult", TabActionResult{
		OK: true, WorkspaceRef: "w1", TabRef: "w1:t2", PaneRef: "w1:t2:p4", PaneUID: "pn_4", WorkspaceID: 1, TabID: 2, PaneID: 4,
	}, "ok", "workspaceRef", "tabRef", "paneRef", "paneUid")
	assertJSONRoundTrip(t, "SplitRequest", SplitRequest{
		Target: "w1:t1:p1", Direction: "down", Kind: "terminal", Agent: "dodo", Cmd: "bash", Dir: "/repo", Title: "term", Ratio: 0.35, Before: true, Focus: boolPtr(false),
	}, "target", "direction", "kind", "ratio", "before", "focus")
	assertJSONRoundTrip(t, "ResizePaneRequest", ResizePaneRequest{Target: "p1", Direction: "right", Step: 0.1}, "target", "direction", "step")
	assertJSONRoundTrip(t, "ZoomPaneResult", ZoomPaneResult{WorkspaceID: 1, PaneID: 2, Zoomed: true, ZoomedPaneID: 2}, "workspaceId", "paneId", "zoomed", "zoomedPaneId")
	assertJSONRoundTrip(t, "TerminalSendRequest", TerminalSendRequest{Target: "p1", Args: []string{"ls"}, Literal: true, Paste: true, Enter: true}, "target", "args", "literal", "paste", "enter")
	assertJSONRoundTrip(t, "TerminalFollowRequest", TerminalFollowRequest{Target: "p1", ScrollbackLines: 200, ANSI: true, IncludeSnapshot: true}, "target", "scrollbackLines", "ansi", "includeSnapshot")

	assertJSONRoundTrip(t, "PromptRequest", PromptRequest{Target: "p1", Prompt: "hello", FocusPaths: []string{"a.go"}, Wait: true}, "target", "prompt", "focusPaths", "wait")
	assertJSONRoundTrip(t, "AgentActionResult", AgentActionResult{OK: true, WorkspaceID: 1, PaneID: 2, Op: "mode", Mode: "plan", Model: "gpt-5", AgentID: "dodo", Message: "ok"}, "ok", "workspaceId", "paneId", "op", "mode", "model")
	assertJSONRoundTrip(t, "AgentCapabilities", AgentCapabilities{
		Name: "dodo", Kind: "native", SupportsResume: true, SupportsApproval: true, SupportsRewind: true,
		SupportsCompact: true, SupportsGoal: true, SupportsLoop: true, SupportsStreamingEvents: true,
		HostInbox: true, HostGroup: true, HostOrchestration: true,
	}, "name", "kind", "supportsResume", "supportsStreamingEvents", "hostOrchestration")
	assertJSONRoundTrip(t, "AgentSessionSummary", AgentSessionSummary{ID: "s1", Title: "t", ProviderID: "openai", Model: "gpt-5", MessageCount: 4, UpdatedAt: "2026-12-25T11:00:00Z"}, "id", "providerId", "messageCount")
	assertJSONRoundTrip(t, "RewindPointInfo", RewindPointInfo{ID: "r1", CheckpointID: "cp1", BeforeNodeID: "n1", Prompt: "fix", CreatedAt: "2026-12-25T11:00:00Z", FilesCount: 1, Files: []string{"a.go"}}, "id", "checkpointId", "beforeNodeId", "filesCount", "files")
	assertJSONRoundTrip(t, "ApprovalDecision", ApprovalDecision{Target: "p1", PermissionID: "perm_1", Decision: "allow_once", ClientID: "tui-1"}, "target", "permissionId", "decision", "clientId")
	assertJSONRoundTrip(t, "ApprovalResult", ApprovalResult{WorkspaceID: 1, PaneID: 2, PermissionID: "perm_1", InstanceID: "inst_1", Decision: "allow_once", ResolvedBy: "tui-1", Applied: true, AlreadyResolved: false, Reason: "ok"}, "workspaceId", "paneId", "permissionId", "applied")

	assertJSONRoundTrip(t, "ReviewDecision", ReviewDecision{WorkspaceID: 1, Path: "a.go", Action: "accept", ExpectedRevision: 3, ExpectedHash: "h"}, "workspaceId", "path", "action", "expectedRevision", "expectedHash")
	assertJSONRoundTrip(t, "ReviewDecisionResult", ReviewDecisionResult{Applied: true, Path: "a.go", Action: "accept", Message: "accepted"}, "applied", "path", "action", "message")
	assertJSONRoundTrip(t, "ReviewContextRequest", ReviewContextRequest{WorkspaceID: 1, Path: "a.go", HunkIndex: 1, Direction: "both", Lines: 5, Offset: 2}, "workspaceId", "path", "hunkIndex", "direction", "lines", "offset")
	assertJSONRoundTrip(t, "ReviewHunkContext", ReviewHunkContext{
		WorkspaceID: 1, Path: "a.go", HunkIndex: 1, Direction: "both",
		Above:          []ReviewDiffLine{{Kind: "context", OldLine: 1, NewLine: 1, Text: "package main"}},
		Below:          []ReviewDiffLine{{Kind: "context", OldLine: 5, NewLine: 6, Text: "}"}},
		RemainingAbove: 0, RemainingBelow: 3,
	}, "workspaceId", "hunkIndex", "above", "below", "remainingAbove", "remainingBelow")
	assertJSONRoundTrip(t, "ReviewHunkDecision", ReviewHunkDecision{WorkspaceID: 1, Path: "a.go", HunkIndex: 2, Action: "accept_hunk", ExpectedRevision: 4, ExpectedHash: "abc"}, "workspaceId", "hunkIndex", "action", "expectedRevision", "expectedHash")

	ver := &VerificationSummary{Command: "go test ./...", ExitCode: 0, Passed: true, WhitespaceOK: true, Output: "ok", VerifiedTreeHash: "th1", VerifiedAt: ts, Stale: true, StaleReason: "edited"}
	assertJSONRoundTrip(t, "RunSummary", RunSummary{
		ID: "run_1", Title: "wave4", Status: "running", Integration: "ready", Conflict: "", Verification: ver,
		Tasks: []TaskSummary{{
			ID: "t1", Title: "harden", Spec: "spec", Status: "done", Agent: "codex", Worktree: "wt1", Reason: "ok", WorkerID: "w1", PaneUID: "pn_w1",
			Result: &TaskResultSummary{
				Status: "done", Summary: "all green", BaseCommit: "abc", ChangedPaths: []string{"a.go"},
				TestCommand: "go test", ExitCode: intPtr(0), Evidence: []string{"pass"}, Artifacts: []string{"log"},
				Unresolved: []string{"none"}, SelfReported: true, SystemVerified: ver,
			},
			Gates: []GateSummary{{ID: "g1", Question: "ship?", Options: []string{"yes", "no"}, Resolution: "yes"}},
		}},
	}, "id", "title", "status", "verification", "tasks")
	assertJSONRoundTrip(t, "TaskEventSummary", TaskEventSummary{Seq: 4, RunID: "run_1", Type: "task.done", Detail: "ok", Time: ts}, "seq", "runId", "type", "detail", "time")
	assertJSONRoundTrip(t, "CreateTaskRequest", CreateTaskRequest{RunID: "run_1", Title: "t", Spec: "s", Agent: "dodo", Worktree: "wt", Depends: []string{"t0"}}, "runId", "title", "spec", "depends")
	assertJSONRoundTrip(t, "StartWorkerRequest", StartWorkerRequest{RunID: "run_1", TaskID: "t1", Title: "t", Spec: "s", Agent: "dodo", Worktree: "wt"}, "runId", "taskId", "agent")
	assertJSONRoundTrip(t, "VerifyRunRequest", VerifyRunRequest{RunID: "run_1", TestCommand: "go test", Confirmed: true, ConfirmedTreeHash: "th1"}, "runId", "testCommand", "confirmed", "confirmedTreeHash")
	assertJSONRoundTrip(t, "RunActionResult", RunActionResult{TreeHash: "th1", RunID: "run_1", TaskID: "t1", DispatchID: "d1", WorkerID: "w1", Output: "diff", Verification: ver}, "treeHash", "runId", "taskId", "dispatchId", "workerId", "verification")
	assertJSONRoundTrip(t, "SessionDisposeResult", SessionDisposeResult{OK: true, Action: "backup_and_clear", Path: "/s.json", BackupPath: "/s.bak", PauseAutoSave: false, Message: "done"}, "ok", "action", "backupPath", "pauseAutoSave")

	msg := InboxMessage{
		ID: 1, Code: "M001", Timestamp: ts, WorkspaceID: 1, Workspace: "main", PaneID: 2, PaneRef: "w1:t1:p2", PaneTag: "dodo",
		ReplyTo: 0, Supersedes: 0, From: "dodo", To: "human", Kind: "notice", Event: "done", Title: "hi", Body: "body",
		FilePath: "a.go", RecipientName: "human", RecipientRef: "w1:t1:p1", Expired: true, ExpiredReason: "ttl",
		ReadBy: map[string]int64{"human": 1700000000},
	}
	del := &InboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "scheduled", RunID: "r1", Target: "pn_1", Kind: "dispatch", LastError: "", Attempts: 2, UpdatedAt: ts}
	assertJSONRoundTrip(t, "InboxListRequest", InboxListRequest{Target: "p1", WorkspaceID: 1, AllWorkspaces: true, From: "a", To: "b", DirectOnly: true, Kind: "notice", Reader: "r", UnreadOnly: true, IncludeSuperseded: true, SinceID: 2, SinceRef: "M002", Limit: 20}, "workspaceId", "allWorkspaces", "directOnly", "unreadOnly", "sinceId", "limit")
	assertJSONRoundTrip(t, "InboxListResult", InboxListResult{Path: "/inbox.jsonl", Messages: []InboxMessage{msg}, Total: 1, Truncated: true, Unread: 1}, "path", "messages", "total", "truncated", "unread")
	assertJSONRoundTrip(t, "InboxSendRequest", InboxSendRequest{SenderPane: "p1", Target: "p2", WorkspaceID: 1, From: "a", To: "b", Kind: "msg", Event: "ev", Title: "t", Body: "b", FilePath: "f", ReplyTo: 1, ReplyToRef: "M001", Supersedes: 2, SupersedesRef: "M002"}, "senderPane", "replyToRef", "supersedesRef")
	assertJSONRoundTrip(t, "InboxMessageResult", InboxMessageResult{Path: "/inbox.jsonl", Message: &msg, Delivery: del, Warning: "no hook"}, "path", "message", "delivery", "warning")
	assertJSONRoundTrip(t, "InboxAckRequest", InboxAckRequest{Unread: true, AllMessages: true, SenderPane: "p1", Target: "p2", WorkspaceID: 1, Reader: "r", UpToID: 5, UpToRef: "M005", IDs: []uint64{1}, MessageRefs: []string{"M001"}}, "unread", "allMessages", "upToId", "messageRefs")
	assertJSONRoundTrip(t, "InboxDeleteRequest", InboxDeleteRequest{SkipInvalid: true, IDs: []uint64{1}, MessageRefs: []string{"M001"}}, "skipInvalid", "ids", "messageRefs")
	assertJSONRoundTrip(t, "InboxMutationResult", InboxMutationResult{Path: "/inbox.jsonl", Identity: "human", Affected: 1, Unread: 0, Skipped: []string{"M999"}}, "path", "identity", "affected", "skipped")
	assertJSONRoundTrip(t, "InboxDeliveryResult", InboxDeliveryResult{Path: "/inbox.jsonl", Delivery: del, Affected: 1}, "path", "delivery", "affected")
	assertJSONRoundTrip(t, "InboxPendingRetriesResult", InboxPendingRetriesResult{Path: "/inbox.jsonl", Deliveries: []InboxDeliveryRecord{*del}}, "path", "deliveries")

	grp := GroupSummary{ID: "grp_1", Name: "team", Topic: "arch", WorkspaceID: 1, Archived: true, MemberCount: 2, MsgCount: 5, CreatedAt: ts, UpdatedAt: ts}
	mem := GroupMemberSummary{ID: "m1", GroupID: "grp_1", Alias: "codex", AgentID: "codex", DisplayName: "Codex", Role: "reviewer", Source: "pane", PaneUID: "pn_1", PaneRef: "w1:t1:p1", Status: "online", Tool: "codex", Admin: true}
	gmsg := GroupMessageSummary{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G001", GroupID: "grp_1", Intent: "review", SenderType: "agent", SenderAlias: "codex", SenderAgentID: "codex", ReplyToCode: "G000", Mentions: []string{"dodo"}, Body: "lgtm", CreatedAt: ts}
	assertJSONRoundTrip(t, "GroupListResult", GroupListResult{Groups: []GroupSummary{grp}}, "groups")
	assertJSONRoundTrip(t, "GroupDetailResult", GroupDetailResult{Group: grp, Members: []GroupMemberSummary{mem}, Messages: []GroupMessageSummary{gmsg}, HasMore: true}, "group", "members", "messages", "hasMore")
	assertJSONRoundTrip(t, "GroupCreateRequest", GroupCreateRequest{Name: "team", Topic: "arch", WorkspaceID: 1}, "name", "topic", "workspaceId")
	assertJSONRoundTrip(t, "GroupPostRequest", GroupPostRequest{Group: "grp_1", Body: "hi", ReplyTo: "G001", Targets: []string{"codex"}, Discuss: true}, "group", "body", "replyTo", "targets", "discuss")
	assertJSONRoundTrip(t, "GroupPostResult", GroupPostResult{Message: &gmsg, Warning: "warn", UnknownMentions: []string{"ghost"}}, "message", "warning", "unknownMentions")
	assertJSONRoundTrip(t, "GroupCandidate", GroupCandidate{Kind: "pane", AgentID: "codex", DisplayName: "Codex", SuggestedAlias: "codex", PaneUID: "pn_1", PaneRef: "w1:t1:p1", WorkspaceRef: "w1", WorkspaceTitle: "main", Branch: "main", State: "idle", SupportsHook: true, Hooked: true}, "kind", "agentId", "suggestedAlias", "supportsHook")
	assertJSONRoundTrip(t, "GroupAddMemberRequest", GroupAddMemberRequest{Group: "grp_1", AgentID: "codex", Pane: "pn_1", Alias: "codex", Role: "rev", Source: "pane", WorktreeMode: "shared", ManagedHidden: boolPtr(true), ProviderOverride: "openai", ModelOverride: "gpt-5", ReasoningEffort: "high", PrivilegeMode: "safe", Admin: true, SkipHistory: true, AutoSuffixAlias: true}, "group", "agentId", "managedHidden", "providerOverride", "autoSuffixAlias")
	assertJSONRoundTrip(t, "GroupRemoveMemberRequest", GroupRemoveMemberRequest{Group: "grp_1", Alias: "codex", ClosePane: true}, "group", "alias", "closePane")
	assertJSONRoundTrip(t, "GroupWakeResult", GroupWakeResult{GroupID: "grp_1", Woken: []GroupMemberSummary{mem}, ResumedCount: 1, AlreadyOnline: 1, AlreadyWaking: 1, Failed: []GroupMemberFailure{{MemberID: "m2", Alias: "pi", Error: "offline"}}}, "groupId", "woken", "resumedCount", "failed")
	assertJSONRoundTrip(t, "GroupHideResult", GroupHideResult{GroupID: "grp_1", Hidden: []string{"codex"}, AlreadyHidden: 1, Offline: 1, Failed: []GroupMemberFailure{{Alias: "pi", Error: "err"}}}, "groupId", "hidden", "alreadyHidden", "offline", "failed")

	sc := ScriptInfo{Name: "test", Cmd: "go test ./...", CWD: "/repo", Env: map[string]string{"CI": "1"}, Mode: "once", Title: "Test", Description: "Run tests", Source: "config", Trusted: true}
	assertJSONRoundTrip(t, "ScriptsListResult", ScriptsListResult{WorkspaceRef: "w1", WorkspaceID: 1, WorkspaceRoot: "/repo", WorkspaceTrusted: true, Scripts: []ScriptInfo{sc}}, "workspaceId", "workspaceRoot", "workspaceTrusted", "scripts")
	assertJSONRoundTrip(t, "RunScriptRequest", RunScriptRequest{Workspace: "w1", Name: "test", Restart: true, Popup: true, InPane: true, Wait: true, TimeoutMs: 5000, AllowUntrustedRun: true}, "workspace", "name", "timeoutMs", "allowUntrustedRun")
	assertJSONRoundTrip(t, "RunScriptResult", RunScriptResult{OK: true, WorkspaceRef: "w1", WorkspaceID: 1, PaneRef: "w1:t1:p3", PaneUID: "pn_3", PaneID: 3, Script: sc, Reused: true, Popup: true, ExitCode: intPtr(0), Output: "ok", ElapsedMs: 120}, "ok", "workspaceId", "script", "exitCode", "elapsedMs")
	assertJSONRoundTrip(t, "PortsListResult", PortsListResult{DaemonID: "dmn-1", Root: "/repo", Ports: []PortInfo{{WorkspaceRef: "w1", WorkspaceID: 1, WorkspaceTitle: "main", PaneRef: "w1:t1:p2", PaneUID: "pn_2", PaneID: 2, PaneTitle: "srv", Proto: "tcp", Address: "127.0.0.1", Port: 8080, PID: 1234, Process: "node", URL: "http://127.0.0.1:8080"}}}, "daemonId", "root", "ports")

	assertJSONRoundTrip(t, "FilesTreeRequest", FilesTreeRequest{Workspace: "w1", WorkspaceID: 1, Filter: "*.go", Expanded: []string{"internal"}, Limit: 100}, "workspace", "workspaceId", "filter", "expanded", "limit")
	assertJSONRoundTrip(t, "FilesTreeResult", FilesTreeResult{WorkspaceID: 1, WorkspaceRef: "w1", Root: "/repo", Entries: []FilesTreeEntry{{Path: "/repo/a.go", RelPath: "a.go", Name: "a.go", Depth: 1, Dir: false, Expanded: false}}, Truncated: true}, "workspaceId", "root", "entries", "truncated")
	assertJSONRoundTrip(t, "FilePreviewRequest", FilePreviewRequest{Workspace: "w1", WorkspaceID: 1, Path: "a.go", MaxBytes: 4096, StartLine: 1, MaxLines: 50}, "path", "maxBytes", "startLine", "maxLines")
	assertJSONRoundTrip(t, "FilePreviewResult", FilePreviewResult{WorkspaceID: 1, Root: "/repo", Path: "/repo/a.go", RelPath: "a.go", Lines: []string{"package main"}, TotalLines: 1, StartLine: 1, Size: 12, Truncated: true, Binary: false, Language: "go"}, "workspaceId", "lines", "totalLines", "startLine", "language")
	assertJSONRoundTrip(t, "FileSearchRequest", FileSearchRequest{Workspace: "w1", WorkspaceID: 1, Query: "main", CaseSensitive: true, Regex: true, Include: "*.go", Exclude: "vendor", Limit: 50}, "query", "caseSensitive", "regex", "include", "exclude", "limit")
	assertJSONRoundTrip(t, "FileSearchResult", FileSearchResult{WorkspaceID: 1, Root: "/repo", Query: "main", Hits: []FileSearchHit{{Path: "/repo/a.go", RelPath: "a.go", Line: 1, Column: 9, Text: "package main"}}, Truncated: true}, "workspaceId", "query", "hits", "truncated")

	assertJSONRoundTrip(t, "GitTargetRequest", GitTargetRequest{Workspace: "w1", WorkspaceID: 1}, "workspace", "workspaceId")
	assertJSONRoundTrip(t, "GitStatusResult", GitStatusResult{WorkspaceID: 1, WorkspaceRef: "w1", Root: "/repo", Branch: "main", Head: "abc", Upstream: "origin/main", Ahead: 1, Behind: 2, Detached: false, HasCommits: true, MergeInProgress: true, Files: []GitFileStatus{{Path: "a.go", OldPath: "old.go", Index: "M", Worktree: "M", Staged: true, Changed: true, Untracked: false, Conflicted: true}}}, "workspaceId", "branch", "hasCommits", "mergeInProgress", "files")
	assertJSONRoundTrip(t, "GitDiffRequest", GitDiffRequest{Workspace: "w1", WorkspaceID: 1, Path: "a.go", Staged: true}, "path", "staged")
	assertJSONRoundTrip(t, "GitDiffResult", GitDiffResult{WorkspaceID: 1, Path: "a.go", Staged: true, Diff: "+ok", Truncated: true}, "workspaceId", "path", "diff", "truncated")
	assertJSONRoundTrip(t, "GitStageRequest", GitStageRequest{Workspace: "w1", WorkspaceID: 1, Op: "stage", Path: "a.go"}, "op", "path")
	assertJSONRoundTrip(t, "GitCommitRequest", GitCommitRequest{Workspace: "w1", WorkspaceID: 1, Message: "feat: ok", Amend: true}, "message", "amend")
	assertJSONRoundTrip(t, "GitBranchesResult", GitBranchesResult{WorkspaceID: 1, Root: "/repo", Branches: []GitBranchInfo{{Name: "main", Ref: "refs/heads/main", Upstream: "origin/main", Hash: "abc", Subject: "init", Worktree: "/repo", Current: true, Remote: false}}}, "workspaceId", "branches")
	assertJSONRoundTrip(t, "GitBranchActionRequest", GitBranchActionRequest{Workspace: "w1", WorkspaceID: 1, Op: "create", Name: "feat", NewName: "feat2", From: "main", SwitchTo: true}, "op", "name", "newName", "from", "switchTo")
	assertJSONRoundTrip(t, "GitLogRequest", GitLogRequest{Workspace: "w1", WorkspaceID: 1, Path: "a.go", Limit: 20}, "path", "limit")
	assertJSONRoundTrip(t, "GitLogResult", GitLogResult{WorkspaceID: 1, Root: "/repo", Commits: []GitCommitSummary{{Hash: "abc", Author: "alice", Age: "2h", Date: "2026-12-25", Refs: "HEAD", Subject: "init"}}}, "workspaceId", "commits")
	assertJSONRoundTrip(t, "WorktreeListResult", WorktreeListResult{Root: "/repo", Worktrees: []WorktreeInfo{{Path: "/repo/wt", HEAD: "abc", Branch: "feat", Bare: false, Detached: false, Locked: true, Prunable: true, IsMain: true, WorkspaceID: 2, WorkspaceRef: "w2"}}}, "root", "worktrees")
	assertJSONRoundTrip(t, "WorktreeCreateRequest", WorktreeCreateRequest{Name: "feat", BaseRef: "main", InitialKind: "agent", NoSetup: true}, "name", "baseRef", "initialKind", "noSetup")
	assertJSONRoundTrip(t, "WorktreeRemoveRequest", WorktreeRemoveRequest{Target: "w2", Force: true, NoTeardown: true}, "target", "force", "noTeardown")
	assertJSONRoundTrip(t, "GitActionResult", GitActionResult{OK: true, WorkspaceID: 1, Op: "commit", Branch: "main", Message: "committed"}, "ok", "workspaceId", "op", "branch", "message")
	assertJSONRoundTrip(t, "ConfigUpdateRequest", ConfigUpdateRequest{
		UserName: strPtr("alice"), ThemeName: strPtr("dodo"), ThemeMode: strPtr("dark"),
		MouseCapture: boolPtr(true), SidebarShowPanes: boolPtr(false), ActivityIcons: strPtr("unicode"),
		DesktopNotifications: strPtr("off"), TerminalScrollback: intPtr(5000),
		DefaultProvider: strPtr("openai"), DefaultModel: strPtr("gpt-5"), DefaultMode: strPtr("plan"),
		ReasoningEffort: strPtr("high"), TrustWorkspace: boolPtr(true), Persist: true,
	}, "userName", "themeName", "mouseCapture", "terminalScrollback", "trustWorkspace", "persist")
}

// TestAllWireDTOJSONTagsAreConsistent enforces camelCase explicit JSON tags
// with zero duplicate keys across every wire DTO struct in internal/appport.
func TestAllWireDTOJSONTagsAreConsistent(t *testing.T) {
	t.Parallel()

	wireStructs := []any{
		WorkspaceInfo{}, PaneInfo{}, WorkspaceSnapshot{},
		TranscriptItem{}, PermissionOption{}, PermissionItem{}, AgentTranscriptSnapshot{},
		PromptRequest{}, ApprovalDecision{}, ApprovalResult{},
		ReviewFileSummary{}, ReviewSnapshot{}, ReviewDecision{}, ReviewDecisionResult{},
		SplitRequest{}, GateSummary{}, TaskSummary{}, RunSummary{},
		TerminalCapture{}, SubscribeRequest{}, EventEnvelope{},
		TabActionResult{}, AgentActionResult{},
		LayoutNodeSpec{}, TabInfo{}, NewTabRequest{}, NewTabResult{},
		ResizePaneRequest{}, ZoomPaneResult{}, TerminalSendRequest{}, TerminalFollowRequest{},
		AgentCapabilities{}, AgentSessionSummary{}, RewindPointInfo{},
		MuxTerminalTabSpec{}, MuxLayoutNodeSpec{}, MuxHiddenPaneSpec{},
		MuxTabLayoutSpec{}, MuxLayoutSpec{}, WorkbenchSnapshot{},
		ReviewDiffLine{}, ReviewHunk{}, ReviewContextRequest{}, ReviewHunkContext{}, ReviewHunkDecision{},
		VerificationSummary{}, TaskResultSummary{}, TaskEventSummary{},
		CreateTaskRequest{}, StartWorkerRequest{}, VerifyRunRequest{}, RunActionResult{},
		SessionDiagnostics{}, EventDiagnostics{}, InboxDiagnostics{}, BlockedTaskDiagnostic{},
		OrchestrationDiagnostics{}, DiagnosticsSummary{},
		RestoreReportItem{}, RestoreReport{}, RestoreStatus{}, SessionDisposeResult{},
		InboxMessage{}, InboxDeliveryRecord{}, InboxListRequest{}, InboxListResult{},
		InboxSendRequest{}, InboxMessageResult{}, InboxAckRequest{}, InboxDeleteRequest{},
		InboxMutationResult{}, InboxDeliveryResult{}, InboxPendingRetriesResult{},
		GroupSummary{}, GroupMemberSummary{}, GroupMessageSummary{},
		GroupListResult{}, GroupDetailResult{}, GroupCreateRequest{}, GroupPostRequest{}, GroupPostResult{},
		ScriptInfo{}, ScriptsListResult{}, RunScriptRequest{}, RunScriptResult{}, PortInfo{}, PortsListResult{},
		FilesTreeRequest{}, FilesTreeEntry{}, FilesTreeResult{},
		FilePreviewRequest{}, FilePreviewResult{}, FileSearchRequest{}, FileSearchHit{}, FileSearchResult{},
		GitTargetRequest{}, GitFileStatus{}, GitStatusResult{}, GitDiffRequest{}, GitDiffResult{},
		GitStageRequest{}, GitCommitRequest{}, GitBranchInfo{}, GitBranchesResult{}, GitBranchActionRequest{},
		GitLogRequest{}, GitCommitSummary{}, GitLogResult{},
		WorktreeInfo{}, WorktreeListResult{}, WorktreeCreateRequest{}, WorktreeRemoveRequest{}, GitActionResult{},
		ProviderSummary{}, ModelSummary{}, ConfigSnapshot{}, ConfigUpdateRequest{},
		GroupCandidate{}, GroupAddMemberRequest{}, GroupRemoveMemberRequest{},
		GroupMemberFailure{}, GroupWakeResult{}, GroupHideResult{},
	}

	for _, sample := range wireStructs {
		rt := reflect.TypeOf(sample)
		seenKeys := make(map[string]string, rt.NumField())
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "" {
				t.Errorf("%s.%s missing explicit json struct tag", rt.Name(), f.Name)
				continue
			}
			key := strings.Split(tag, ",")[0]
			if key == "" || key == "-" {
				t.Errorf("%s.%s has invalid json key %q", rt.Name(), f.Name, tag)
				continue
			}
			if key[0] < 'a' || key[0] > 'z' {
				t.Errorf("%s.%s json key %q must start with lowercase letter (camelCase)", rt.Name(), f.Name, key)
			}
			if prev, dup := seenKeys[key]; dup {
				t.Errorf("%s has duplicate json key %q on fields %s and %s", rt.Name(), key, prev, f.Name)
			}
			seenKeys[key] = f.Name
		}
	}
}
