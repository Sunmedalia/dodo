package core

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/grouporch"
	"dodo/internal/group"
)

func TestNativeLiveTurnActivityAndTurnIsolation(t *testing.T) {
	a := NewAgentController(t.TempDir(), config.Default(), nil, nil, nil)
	started := time.Now().Add(-3 * time.Second)
	baseItems := []TranscriptItem{
		// Prior turn items must NEVER leak into current turn activity.
		{Kind: ItemUser, Text: "old question"},
		{Kind: ItemThinking, Text: "old secret thinking", Finished: true},
		{Kind: ItemToolCall, ToolName: "Read", Title: "Read old.go", ToolStatus: "done", Finished: true},
		{Kind: ItemAssistant, Text: "old reply", Finished: true},
		// Current turn.
		{Kind: ItemUser, Text: "new question"},
		{Kind: ItemThinking, Text: strings.Repeat("思", 500), Finished: false},
		{Kind: ItemToolCall, ToolName: "Read", Title: "Read a.go", ToolStatus: "done", Finished: true},
		{Kind: ItemToolCall, ToolName: "Grep", Title: "Grep foo", ToolStatus: "running", Finished: false},
	}
	a.SetLiveTurnStateForTest(true, "thinking", started, baseItems, nil)

	act := a.LiveTurnActivity()
	if !act.Active || !act.ThinkingActive {
		t.Fatalf("expected active thinking, got %+v", act)
	}
	if len(act.ThinkingText) > 1200 || !strings.HasSuffix(act.ThinkingText, "思") {
		t.Fatalf("expected UTF-8 tail-capped thinking text <=1200B, got len=%d", len(act.ThinkingText))
	}
	if act.ActiveTool != "Grep foo" || act.Reads != 1 || act.Searches != 0 || act.CompletedTools != 1 {
		t.Fatalf("unexpected tool telemetry: %+v", act)
	}
	if act.StreamingReply != "" {
		t.Fatalf("expected prior turn reply isolated, got %q", act.StreamingReply)
	}

	// Add streaming assistant reply and permission request.
	a.AppendItemForTest(TranscriptItem{Kind: ItemAssistant, Text: "Draft answer...", Finished: false})
	act = a.LiveTurnActivity()
	if act.StreamingReply != "Draft answer..." {
		t.Fatalf("expected streaming reply, got %q", act.StreamingReply)
	}

	a.SetPermissionsForTest([]*PendingPermission{{ToolName: "Bash", Title: "Run tests?", Detail: "go test ./..."}})
	act = a.LiveTurnActivity()
	if act.PermissionTitle != "Run tests?" || act.PermissionTool != "Bash" {
		t.Fatalf("unexpected permission info: %+v", act)
	}

	// Idle with no permissions returns zero value.
	a.SetTurnActiveForTest(false)
	a.SetPermissionsForTest(nil)
	if idle := a.LiveTurnActivity(); idle.Active || idle.ThinkingText != "" || idle.StreamingReply != "" {
		t.Fatalf("expected zero activity when idle, got %+v", idle)
	}
}

func TestExtractExternalLiveActivityFiltering(t *testing.T) {
	before := "old screen line\n"
	after := before + strings.Join([]string{
		`<group_context id="g1">`,
		"Dodo captures your final answer.",
		`</group_context>`,
		"• Thinking about concurrency locks in dispatcher",
		"────────────────────",
		"› ",
		"esc to interrupt",
	}, "\n")
	if got := grouporch.ExtractExternalLiveActivity("gdsp_1", "codex", before, after); got != "Thinking about concurrency locks in dispatcher" {
		t.Fatalf("unexpected activity: %q", got)
	}

	// Markers and chrome only -> empty string.
	onlyChrome := before + "BEGIN-gdsp_abc123\nEND-gdsp_abc123\n---\n> \n"
	if got := grouporch.ExtractExternalLiveActivity("gdsp_abc123", "agy", before, onlyChrome); got != "" {
		t.Fatalf("expected empty activity for markers/chrome, got %q", got)
	}

	// Unchanged screen -> empty string.
	if got := grouporch.ExtractExternalLiveActivity("gdsp_1", "codex", before, before); got != "" {
		t.Fatalf("expected empty activity when unchanged, got %q", got)
	}

	// Codex folded prompt / scrollback without </group_context> must skip stale
	// beforeTail lines and CLI footer chrome.
	staleBefore := "Previous completed answer from last round\n88% left\n? for shortcuts"
	foldedAfter := "Previous completed answer from last round\n[Pasted Content 900 chars]\n85% left\n? for shortcuts\nshift+tab to cycle"
	if got := grouporch.ExtractExternalLiveActivity("gdsp_2", "codex", staleBefore, foldedAfter); got != "" {
		t.Fatalf("expected stale line and footer chrome ignored, got %q", got)
	}
	foldedWithReal := foldedAfter + "\n• Inspecting router middleware"
	if got := grouporch.ExtractExternalLiveActivity("gdsp_2", "codex", staleBefore, foldedWithReal); got != "Inspecting router middleware" {
		t.Fatalf("expected real activity line extracted after folded prompt, got %q", got)
	}
	// dispatch="..." fallback when </group_context> scrolled off.
	scrolled := `dispatch="gdsp_3" from human` + "\n• Running focused check\n? for shortcuts"
	if got := grouporch.ExtractExternalLiveActivity("gdsp_3", "codex", staleBefore, scrolled); got != "Running focused check" {
		t.Fatalf("expected dispatch fallback activity, got %q", got)
	}
}

func TestGroupDispatchLiveStateNativeExternalAndRace(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	_, disp, err := mgr.Groups().groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	ws := mgr.ActiveWorkspace()
	nativePane := ws.ActivePane()
	if nativePane == nil || nativePane.Kind != PaneAgent || nativePane.Agent == nil {
		t.Fatalf("expected active native agent pane, got %+v", nativePane)
	}

	// Queued and delivering states.
	qLive := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_q", PaneUID: nativePane.UID, Status: group.DispatchQueued})
	if qLive.Phase != "queued" || qLive.PhaseLabel != "Queued" {
		t.Fatalf("unexpected queued live state: %+v", qLive)
	}
	delLive := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_d", PaneUID: nativePane.UID, Status: group.DispatchDelivering})
	if delLive.Phase != "delivering" || delLive.PhaseLabel != "Delivering…" {
		t.Fatalf("unexpected delivering live state: %+v", delLive)
	}

	// Native thinking -> tool -> writing -> permission.
	ag := nativePane.Agent
	started := time.Now().Add(-2 * time.Second)
	items := []TranscriptItem{
		{Kind: ItemUser, Text: "analyze repo"},
		{Kind: ItemThinking, Text: "Inspecting layout first", Finished: false},
	}
	ag.SetLiveTurnStateForTest(true, "thinking", started, items, nil)

	live := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_n", PaneUID: nativePane.UID, MemberAlias: "dodo", Status: group.DispatchWorking})
	if live.Phase != "thinking" || !strings.Contains(live.ThinkingPreview, "Inspecting layout first") {
		t.Fatalf("expected native thinking live state, got %+v", live)
	}

	items = append(items, TranscriptItem{Kind: ItemToolCall, ToolName: "Read", Title: "Read group.go", ToolStatus: "running", Finished: false})
	ag.SetLiveTurnStateForTest(true, "thinking", started, items, nil)
	live = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_n", PaneUID: nativePane.UID, MemberAlias: "dodo", Status: group.DispatchWorking})
	if live.Phase != "tool" || live.PhaseLabel != "Read group.go" {
		t.Fatalf("expected native tool live state, got %+v", live)
	}

	items[len(items)-1].ToolStatus = "done"
	items[len(items)-1].Finished = true
	items = append(items, TranscriptItem{Kind: ItemAssistant, Text: "Here is my analysis", Finished: false})
	ag.SetLiveTurnStateForTest(true, "thinking", started, items, nil)
	live = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_n", PaneUID: nativePane.UID, MemberAlias: "dodo", Status: group.DispatchWorking})
	if live.Phase != "writing" || live.ReplyPreview != "Here is my analysis" || !strings.Contains(live.ToolSummary, "1 file") {
		t.Fatalf("expected native writing live state with tool summary, got %+v", live)
	}

	perm := agentctrl.NewPendingPermissionForTest("", "", "Allow rm?", nil)
	perm.ToolName = "Bash"
	ag.SetPermissionsForTest([]*PendingPermission{perm})
	live = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_n", PaneUID: nativePane.UID, MemberAlias: "dodo", Status: group.DispatchWorking})
	if live.Phase != "permission" || live.PermissionText != "Allow rm?" {
		t.Fatalf("expected native permission live state, got %+v", live)
	}

	// External CLI activity and streaming reply preview.
	extUID := "pn_ext_codex"
	disp.SetPendingGroupContextEntry(extUID, "gdsp_ext", "", true)
	disp.UpdateGroupActivityForTest(extUID, "gdsp_ext", "Scanning auth middleware")
	extLive := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "gdsp_ext", PaneUID: extUID, MemberAlias: "codex", Status: group.DispatchWorking})
	if extLive.Phase != "thinking" || extLive.ThinkingPreview != "Scanning auth middleware" {
		t.Fatalf("expected external activity thinking state, got %+v", extLive)
	}
	disp.UpdateGroupPreviewForTest(extUID, "gdsp_ext", "Partial codex answer")
	extLive = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "gdsp_ext", PaneUID: extUID, MemberAlias: "codex", Status: group.DispatchWorking})
	if extLive.Phase != "writing" || extLive.ReplyPreview != "Partial codex answer" {
		t.Fatalf("expected external writing state, got %+v", extLive)
	}
	if got := mgr.Groups().GroupReplyPreview(group.Dispatch{ID: "gdsp_ext", PaneUID: extUID, Status: group.DispatchWorking}); got != "Partial codex answer" {
		t.Fatalf("GroupReplyPreview mismatch: %q", got)
	}

	// Concurrent reads/writes under -race must not deadlock or race.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_n", PaneUID: nativePane.UID, Status: group.DispatchWorking})
				_ = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "gdsp_ext", PaneUID: extUID, Status: group.DispatchWorking})
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				disp.UpdateGroupActivityForTest(extUID, "gdsp_ext", "step")
				disp.UpdateGroupPreviewForTest(extUID, "gdsp_ext", "text")
				ag.SetStateForTest("running")
			}
		}()
	}
	wg.Wait()
}
