package core

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/grouporch"
	"dodo/internal/group"
)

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

func TestGroupDispatchLiveStateExternalAndRace(t *testing.T) {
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
	termPane := ws.ActivePane()
	if termPane == nil || termPane.Kind != PaneTerminal {
		t.Fatalf("expected active terminal pane, got %+v", termPane)
	}

	// Queued and delivering states.
	qLive := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_q", PaneUID: termPane.UID, Status: group.DispatchQueued})
	if qLive.Phase != "queued" || qLive.PhaseLabel != "Queued" {
		t.Fatalf("unexpected queued live state: %+v", qLive)
	}
	delLive := mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "d_d", PaneUID: termPane.UID, Status: group.DispatchDelivering})
	if delLive.Phase != "delivering" || delLive.PhaseLabel != "Delivering…" {
		t.Fatalf("unexpected delivering live state: %+v", delLive)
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
				_ = mgr.Groups().GroupDispatchLiveState(group.Dispatch{ID: "gdsp_ext", PaneUID: extUID, Status: group.DispatchWorking})
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				disp.UpdateGroupActivityForTest(extUID, "gdsp_ext", "step")
				disp.UpdateGroupPreviewForTest(extUID, "gdsp_ext", "text")
			}
		}()
	}
	wg.Wait()
}
