package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestTranscriptCollapsedExplorationGroupNoPerFrameRebuild(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	snap := core.AgentSnapshot{
		TurnActive: true,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", Title: "Read a.go", ToolStatus: "done", DurationMs: 5},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Grep", Title: "Grep foo", ToolStatus: "done", DurationMs: 7},
			{ID: "a1", Kind: core.ItemAssistant, Text: "Working on it..."},
		},
	}
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}
	app.agentCtrl.drawAgentTranscript(r, snap, v, pane.Agent)
	if len(v.groupCache) != 1 {
		t.Fatalf("expected 1 cached exploration group, got %d", len(v.groupCache))
	}
	if len(v.transcriptLines) < 2 {
		t.Fatalf("expected transcriptLines populated, got %d", len(v.transcriptLines))
	}

	// Place a sentinel in line 0 (the frozen exploration group row). On an identical
	// frame AND on a streaming delta to the trailing assistant block, line 0 must NOT
	// be overwritten because the exploration group did not mutate!
	const sentinel = "__UNTOUCHED_GROUP_ROW__"
	v.transcriptLines[0] = sentinel

	app.agentCtrl.drawAgentTranscript(r, snap, v, pane.Agent)
	if v.transcriptLines[0] != sentinel {
		t.Fatalf("identical frame rebuilt collapsed exploration group row: got %q", v.transcriptLines[0])
	}

	snap.Items[2].Text += "\nMore streaming text."
	app.agentCtrl.drawAgentTranscript(r, snap, v, pane.Agent)
	if v.transcriptLines[0] != sentinel {
		t.Fatalf("trailing streaming delta rebuilt prefix exploration group row: got %q", v.transcriptLines[0])
	}
}

func TestTranscriptStreamingSkipsCodeBlockScanAndReleasesMdState(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	md := "Here is code:\n```go\npackage main\nfunc main() {}\n```\nDone."
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}

	// While streaming: codeBlocks is skipped (nil) and mdState is active.
	streamingSnap := core.AgentSnapshot{
		TurnActive: true,
		Items:      []core.TranscriptItem{{ID: "a1", Kind: core.ItemAssistant, Text: md}},
	}
	app.agentCtrl.drawAgentTranscript(r, streamingSnap, v, pane.Agent)
	cb := v.cache["a1"]
	if len(cb.codeBlocks) != 0 {
		t.Fatalf("expected codeBlocks skipped while streaming, got %d", len(cb.codeBlocks))
	}
	if cb.mdState == nil {
		t.Fatal("expected mdState retained while streaming")
	}

	// Once turn completes: codeBlocks populated and mdState released for GC.
	doneSnap := core.AgentSnapshot{
		TurnActive: false,
		Items:      []core.TranscriptItem{{ID: "a1", Kind: core.ItemAssistant, Text: md}},
	}
	app.agentCtrl.drawAgentTranscript(r, doneSnap, v, pane.Agent)
	cb = v.cache["a1"]
	if len(cb.codeBlocks) != 1 || !strings.Contains(cb.codeBlocks[0].code, "func main()") {
		t.Fatalf("expected finalized codeBlocks populated, got %+v", cb.codeBlocks)
	}
	if cb.mdState != nil {
		t.Fatal("expected mdState released (nil) after streaming ends")
	}
}

func TestThinkingIncrementalWrapMatchesFullWrapAndReleasesState(t *testing.T) {
	chunks := []string{
		"First paragraph with several words that should wrap cleanly across narrow width",
		"\n\nSecond paragraph",
		" still growing on the same line",
		"\r\nThird line\nFourth line end.",
	}
	state := &streamingThinkingState{}
	var acc string
	const width = 28
	for _, ch := range chunks {
		acc += ch
		inc := wrapThinkingIncremental(acc, width, state)
		full := wrapWordText(strings.TrimSpace(acc), width)
		if strings.Join(inc, "\n") != strings.Join(full, "\n") {
			t.Fatalf("incremental wrap mismatch for %q:\ninc:  %q\nfull: %q", acc, inc, full)
		}
	}

	// Verify cachedBlock releases thinkState when Finished flips to true.
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)
	r := core.Rect{X: 0, Y: 0, W: 80, H: 20}

	liveSnap := core.AgentSnapshot{
		TurnActive:      true,
		ThinkingDisplay: config.ThinkingDisplayExpanded,
		Items: []core.TranscriptItem{{
			ID:        "th1",
			Kind:      core.ItemThinking,
			Text:      acc,
			Finished:  false,
			Collapsed: false,
			CreatedAt: time.Now(),
		}},
	}
	app.agentCtrl.drawAgentTranscript(r, liveSnap, v, pane.Agent)
	if v.cache["th1"].thinkState == nil {
		t.Fatal("expected thinkState active while thinking is unfinished")
	}

	liveSnap.Items[0].Finished = true
	liveSnap.TurnActive = false
	app.agentCtrl.drawAgentTranscript(r, liveSnap, v, pane.Agent)
	if v.cache["th1"].thinkState != nil {
		t.Fatal("expected thinkState released once thinking is finished")
	}
}

func TestBuiltInEditDiffStatBadgeAndInlinePreview(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	// Match both parenthesized native tool title and unparenthesized format.
	for _, title := range []string{"Edit foo.go (+3 -1)", "MultiEdit internal/a.go (+12 -4)", "Edit bar.go  +2 −1"} {
		row := app.agentCtrl.renderToolHeaderLine("● ", title, "", "", 80, app.styles.Success)
		var sawAdd, sawDel bool
		for _, rn := range row.runs {
			if strings.Contains(rn.text, "+") && rn.style == app.styles.Success.Bold(true) {
				sawAdd = true
			}
			if (strings.Contains(rn.text, "-") || strings.Contains(rn.text, "−")) && rn.style == app.styles.Danger.Bold(true) {
				sawDel = true
			}
		}
		if !sawAdd || !sawDel {
			t.Fatalf("title %q missing colored +N/-M badge runs: %+v", title, row.runs)
		}
	}

	// Tool body with unified diff renders green '+' and red '-' diff markers.
	it := core.TranscriptItem{
		ID:         "e1",
		Kind:       core.ItemToolCall,
		ToolName:   "Edit",
		Title:      "Edit foo.go (+1 -1)",
		ToolStatus: "done",
		Collapsed:  false,
		Detail:     "@@ -1,3 +1,3 @@\n package main\n-var x = 1\n+var x = 2",
	}
	bodyRows := app.agentCtrl.renderToolBodyRows(it, 80)
	var sawPlusMarker, sawMinusMarker bool
	for _, row := range bodyRows {
		for _, rn := range row.runs {
			if strings.TrimSpace(rn.text) == "+" && rn.style.GetForeground() == app.palette.Success {
				sawPlusMarker = true
			}
			if strings.TrimSpace(rn.text) == "-" && rn.style.GetForeground() == app.palette.Danger {
				sawMinusMarker = true
			}
		}
	}
	if !sawPlusMarker || !sawMinusMarker {
		t.Fatalf("expected colored +/- diff markers in tool body rows, got %+v", bodyRows)
	}
}

func TestHandleDaemonNotifySkipsSaveOnStreamDelta(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	lastRev := app.mgr.StructuralRevision()

	// Without structural revision change (e.g. token delta), handleDaemonNotify returns false.
	if app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected handleDaemonNotify=false when StructuralRevision is unchanged")
	}

	// Structural change (new tab) bumps StructuralRevision and triggers handleDaemonNotify=true.
	ws := app.mgr.ActiveWorkspace()
	app.mgr.NewWorkspaceTabIn(ws.ID, core.PaneTerminal, false)
	if !app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected handleDaemonNotify=true after structural workspace change")
	}
	if lastRev != app.mgr.StructuralRevision() {
		t.Fatalf("expected lastRev synced to %d, got %d", app.mgr.StructuralRevision(), lastRev)
	}
	// Immediate second call without another structural change returns false.
	if app.handleDaemonNotify(&lastRev) {
		t.Fatal("expected second handleDaemonNotify=false with no new structural change")
	}
}

func BenchmarkAgentKeyStateVsSnapshot(b *testing.B) {
	ag := core.NewAgentController(b.TempDir(), config.Default(), nil, nil, nil)
	for i := 0; i < 400; i++ {
		ag.AppendSystem(fmt.Sprintf("history entry %d", i))
	}
	b.Run("KeyState", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ks := ag.KeyState()
			if !ks.HasItems {
				b.Fatal("expected items")
			}
		}
	})
	b.Run("Snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s := ag.Snapshot()
			if len(s.Items) == 0 {
				b.Fatal("expected items")
			}
		}
	})
}

func TestTranscriptWidthChangeDefersOffscreenReflowAndUpdatesVisibleCodeAnchors(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	items := make([]core.TranscriptItem, 0, 30)
	items = append(items, core.TranscriptItem{
		ID:       "a0",
		Kind:     core.ItemAssistant,
		Finished: true,
		Text:     "Intro line that wraps when the pane narrows down significantly.\n\n```go\npackage main\nfunc hi() {}\n```\n\nTrailing paragraph with plenty of words to wrap across columns.",
	})
	for i := 1; i < 30; i++ {
		items = append(items, core.TranscriptItem{
			ID:       fmt.Sprintf("u%d", i),
			Kind:     core.ItemUser,
			Finished: true,
			Text:     fmt.Sprintf("Message %d with enough words to test width reflow behavior", i),
		})
	}
	snap := core.AgentSnapshot{Items: items}

	// Render at W=100 (w=97) pinned to bottom.
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 100, H: 14}, snap, v, pane.Agent)
	if v.cache["a0"].width != 97 || v.cache["u29"].width != 97 {
		t.Fatalf("unexpected initial widths: a0=%d u29=%d", v.cache["a0"].width, v.cache["u29"].width)
	}

	// Resize narrower to W=60 (w=57): visible tail reflows, off-screen a0 stays cached at 97.
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 60, H: 14}, snap, v, pane.Agent)
	if v.cache["u29"].width != 57 {
		t.Fatalf("expected visible tail u29 reflowed to 57, got %d", v.cache["u29"].width)
	}
	if v.cache["a0"].width != 97 {
		t.Fatalf("expected off-screen a0 deferred at width 97, got %d", v.cache["a0"].width)
	}

	// Scroll to top: a0 lazily reflows to 57 and registers a value-type copy click target.
	app.clicks = app.clicks[:0]
	v.scrollLines = 10000
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 60, H: 14}, snap, v, pane.Agent)
	if v.cache["a0"].width != 57 {
		t.Fatalf("expected scrolled-in a0 reflowed to 57, got %d", v.cache["a0"].width)
	}
	foundCopy := false
	for _, ct := range app.clicks {
		if ct.kind == clickActionCopyCodeBlock && strings.Contains(ct.id, "func hi()") {
			foundCopy = true
			break
		}
	}
	if !foundCopy {
		t.Fatalf("expected clickActionCopyCodeBlock target after lazy reflow, clicks=%d", len(app.clicks))
	}
}

func TestValueTypeClickTargetsExecuteWithoutClosures(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	items := []core.TranscriptItem{
		{ID: "t1", Kind: core.ItemToolCall, ToolName: "Bash", Title: "echo hi", ToolStatus: "done", Detail: "hi", Collapsed: true},
		{ID: "a1", Kind: core.ItemAssistant, Finished: true, Text: "```sh\necho hi\n```"},
	}
	for i := 0; i < 25; i++ {
		items = append(items, core.TranscriptItem{ID: fmt.Sprintf("m%d", i), Kind: core.ItemUser, Text: "line"})
	}
	snap := core.AgentSnapshot{Items: items}
	v.scrollLines = 10000
	app.clicks = app.clicks[:0]
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 90, H: 12}, snap, v, pane.Agent)

	var gotToggle, gotCopy, gotBottom bool
	var bottomTarget clickTarget
	for _, ct := range app.clicks {
		switch ct.kind {
		case clickActionToggleTranscriptBlock:
			gotToggle = true
			if ct.fn != nil {
				t.Fatal("toggle clickTarget unexpectedly allocated closure")
			}
		case clickActionCopyCodeBlock:
			gotCopy = true
			if ct.fn != nil {
				t.Fatal("copy clickTarget unexpectedly allocated closure")
			}
		case clickActionScrollTranscriptBottom:
			gotBottom = true
			bottomTarget = ct
			if ct.fn != nil {
				t.Fatal("scroll-bottom clickTarget unexpectedly allocated closure")
			}
		}
	}
	if !gotToggle || !gotCopy || !gotBottom {
		t.Fatalf("missing value-type targets: toggle=%v copy=%v bottom=%v", gotToggle, gotCopy, gotBottom)
	}
	v.selected = "t1"
	bottomTarget.run(app)
	if v.scrollLines != 0 || v.selected != "" {
		t.Fatalf("scroll-bottom action failed: scrollLines=%d selected=%q", v.scrollLines, v.selected)
	}
}

func TestTranscriptWideningReflowsAllPulledInVisibleBlocksInSingleFrame(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 30)
	pane := app.mgr.ActiveWorkspace().ActivePane()
	v := app.agentView(pane.ID)

	longText := "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon phi chi psi omega alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu"
	items := make([]core.TranscriptItem, 0, 40)
	for i := 0; i < 40; i++ {
		items = append(items, core.TranscriptItem{
			ID:       fmt.Sprintf("a%d", i),
			Kind:     core.ItemAssistant,
			Finished: true,
			Text:     fmt.Sprintf("item-%d %s", i, longText),
		})
	}
	snap := core.AgentSnapshot{Items: items}

	// Initial render narrow (W=30 -> w=27) pinned at bottom.
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 30, H: 15}, snap, v, pane.Agent)
	if got := v.cache["a39"].width; got != 27 {
		t.Fatalf("expected narrow width 27 for a39, got %d", got)
	}
	if got := v.cache["a0"].width; got != 27 {
		t.Fatalf("expected narrow width 27 for a0, got %d", got)
	}

	// Widen drastically to W=120 (w=117) in a SINGLE frame.
	app.agentCtrl.drawAgentTranscript(core.Rect{X: 0, Y: 0, W: 120, H: 15}, snap, v, pane.Agent)

	// Walk backward from the last item counting lines from v.lastStart..v.lastStart+15;
	// every visible item (including earlier ones pulled in by shortening) must be reflowed to 117.
	visibleCount := 0
	for id := range v.blockRows {
		if !strings.HasPrefix(id, "msg:") {
			continue
		}
		itemID := strings.TrimPrefix(id, "msg:")
		visibleCount++
		if got := v.cache[itemID].width; got != 117 {
			t.Fatalf("visible block %s kept stale width %d after single-frame widening, want 117", itemID, got)
		}
	}
	if visibleCount < 3 {
		t.Fatalf("expected widening to pull in at least 3 visible blocks, got %d (blockRows=%v)", visibleCount, v.blockRows)
	}
	if got := v.cache["a0"].width; got != 27 {
		t.Fatalf("expected off-screen a0 to remain deferred at width 27, got %d", got)
	}
}
