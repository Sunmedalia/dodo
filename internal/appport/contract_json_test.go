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
			PaneID: 2, Ref: "w1:t1:p2", UID: "pn_1", Kind: "terminal", Title: "zsh",
			Branch: "main", CWD: "/repo", Width: 120, Height: 40,
			Focused: true, Zoomed: true, Collapsed: false, Foreground: "zsh",
			AltScreen: true, Exited: true, ExitCode: 1, State: "blocked",
			ExternalAgent: "codex", ExternalState: "idle",
			PendingPermissions: 1, Blocked: true, BlockSummary: "approval needed",
		}},
	}, "daemonId", "version", "activeWorkspaceId", "activePaneUid", "workspaces", "panes")

	assertJSONRoundTrip(t, "BotSnapshot", BotSnapshot{
		Configured: true, Enabled: true, Kind: "openai-chat", Model: "gpt-4o-mini",
		Busy: true, LastError: "", Revision: 4,
		Usage: &BotUsage{
			Requests: 2, InputTokens: 100, OutputTokens: 30, CacheReadTokens: 800, CacheWriteTokens: 100,
			LastInputTokens: 20, LastCacheReadTokens: 900,
		},
		Messages: []BotMessage{{
			ID: "bm_1", Role: "assistant", Text: "Created workspace.", Finished: true, CreatedAt: ts,
			Tools: []BotToolCall{{
				ID: "tc_1", Name: "dodo_new_workspace", Args: `{"title":"api"}`,
				Result: `{"ref":"w2"}`, DurationMs: 12, Status: "done",
			}},
		}},
		PendingConfirm: &BotPendingConfirm{
			ID: "cf_1", ToolName: "dodo_kill_workspace", Summary: "Kill w2", Detail: "removeWorktree=true", CreatedAt: ts,
		},
	}, "configured", "enabled", "kind", "model", "busy", "revision", "messages", "pendingConfirm")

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

	assertJSONRoundTrip(t, "ConfigSnapshot", ConfigSnapshot{
		ConfigPath: "/home/.dodo/config.json", ProjectConfigPath: "/repo/.dodo/config.jsonc",
		UserName: "alice", ThemeName: "dodo", ThemeMode: "dark",
		MouseCapture: true, SidebarShowPanes: true, ActivityIcons: "nerd",
		DesktopNotifications: "always", TerminalScrollback: 10000, SessionRestore: "auto",
		Shell: "/bin/zsh", WorkspaceRoot: "/repo", WorkspaceTrusted: true,
		AvailableThemes: []string{"dodo", "nord"},
		Bot: BotConfigInfo{
			Enabled: true, Kind: "openai-chat", BaseURL: "https://api.openai.com/v1",
			Model: "gpt-4o-mini", HasAPIKey: true, KeySource: "env:OPENAI_API_KEY",
			MaxSteps: 20, TimeoutSec: 120, ConfirmDestructive: true,
			PromptCacheTTL: "1h", MessageCacheTTL: "5m", PromptCacheKey: boolPtr(true),
		},
	}, "userName", "availableThemes", "bot")
}

func TestActionAndDomainDTOJSONStability(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)

	assertJSONRoundTrip(t, "BotSendRequest", BotSendRequest{
		Prompt: "split a terminal for claude", ReadOnly: false, AutoApprove: true, Workspace: "w1",
	}, "prompt", "autoApprove", "workspace")
	assertJSONRoundTrip(t, "BotConfirmRequest", BotConfirmRequest{
		ConfirmID: "cf_1", Allow: true,
	}, "confirmId", "allow")
	assertJSONRoundTrip(t, "BotActionResult", BotActionResult{
		OK: true, Busy: false, Message: "done",
	}, "ok", "message")
	assertJSONRoundTrip(t, "BotConfigUpdateRequest", BotConfigUpdateRequest{
		Enabled: boolPtr(true), Kind: strPtr("anthropic"), Model: strPtr("claude-sonnet-4-5"),
		MaxSteps: intPtr(25), ConfirmDestructive: boolPtr(true),
		PromptCacheTTL: strPtr("1h"), MessageCacheTTL: strPtr("1h"), PromptCacheKey: boolPtr(true), Persist: true,
	}, "enabled", "kind", "model", "maxSteps", "confirmDestructive", "promptCacheTtl", "messageCacheTtl", "promptCacheKey", "persist")

	assertJSONRoundTrip(t, "NewTabRequest", NewTabRequest{
		Workspace: "w1", Kind: "terminal", Title: "shell", Agent: "claude", Focus: boolPtr(true),
	}, "workspace", "kind", "title", "agent", "focus")
	assertJSONRoundTrip(t, "SplitRequest", SplitRequest{
		Target: "w1:t1:p1", Direction: "down", Kind: "terminal", Agent: "codex", Cmd: "bash", Dir: "/repo", Title: "term", Ratio: 0.35, Before: true, Focus: boolPtr(false),
	}, "target", "direction", "kind", "ratio", "before", "focus")
	assertJSONRoundTrip(t, "RunSummary", RunSummary{
		ID: "run_1", Title: "wave4", Status: "running", Integration: "ready",
		Tasks: []TaskSummary{{
			ID: "t1", Title: "harden", Spec: "spec", Status: "done", Agent: "codex", Worktree: "wt1", Reason: "ok", WorkerID: "w1", PaneUID: "pn_w1",
			StartedAt: ts,
			Gates:     []GateSummary{{ID: "g1", Question: "ship?", Options: []string{"yes", "no"}, Resolution: "yes"}},
		}},
	}, "id", "title", "status", "tasks")
}

// TestAllWireDTOJSONTagsAreConsistent enforces camelCase explicit JSON tags
// with zero duplicate keys across every wire DTO struct in internal/appport.
func TestAllWireDTOJSONTagsAreConsistent(t *testing.T) {
	t.Parallel()

	wireStructs := []any{
		WorkspaceInfo{}, PaneInfo{}, WorkspaceSnapshot{},
		BotUsage{}, BotToolCall{}, BotMessage{}, BotPendingConfirm{}, BotSnapshot{},
		BotSummary{}, BotListResult{}, BotSendRequest{}, BotConfirmRequest{},
		BotActionRequest{}, BotSetModeRequest{}, BotBindPaneRequest{}, BotProfileUpsertRequest{},
		BotActionResult{}, BotConfigInfo{}, BotConfigUpdateRequest{},
		ReviewFileSummary{}, ReviewSnapshot{}, ReviewDecision{}, ReviewDecisionResult{},
		SplitRequest{}, GateSummary{}, TaskSummary{}, RunSummary{},
		TerminalCapture{}, SubscribeRequest{}, EventEnvelope{},
		TabActionResult{},
		LayoutNodeSpec{}, TabInfo{}, NewTabRequest{}, NewTabResult{},
		ResizePaneRequest{}, ZoomPaneResult{}, TerminalSendRequest{}, TerminalFollowRequest{},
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
		ThemePresetSummary{}, ConfigSnapshot{}, ConfigUpdateRequest{},
		EcosystemHookInfo{}, EcosystemExternalHarnessInfo{}, EcosystemSnapshot{}, EcosystemMutationRequest{},
		GroupCandidate{}, GroupAddMemberRequest{}, GroupRemoveMemberRequest{},
		GroupMemberFailure{}, GroupWakeResult{}, GroupHideResult{},
		JoinPaneRequest{}, RootSplitMoveRequest{}, MergeTabRequest{},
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
