package tui

import (
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestSingleGlyphToolHeadersAndMiddlePathTruncation(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)

	// Single leading status symbol (no ▸ ✓ double icon stacking).
	doneRow := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Read",
		Title:      "Read internal/tui/transcript.go",
		ToolStatus: "done",
		Collapsed:  true,
		Summary:    "Read 120 lines",
	}, 80, " · 42ms")
	if !strings.HasPrefix(doneRow.text, "● Read ") {
		t.Fatalf("expected single '● ' prefix without caret, got %q", doneRow.text)
	}
	if !strings.Contains(doneRow.text, "Read 120 lines") || !strings.Contains(doneRow.text, "42ms") {
		t.Fatalf("expected inline summary and duration on single Read row, got %q", doneRow.text)
	}

	failRow := app.renderToolItemHeaderLine(core.TranscriptItem{
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash go test ./...",
		ToolStatus: "failed",
		Collapsed:  true,
	}, 80, "")
	if !strings.HasPrefix(failRow.text, "✗ Bash ") {
		t.Fatalf("expected '✗ ' failure prefix, got %q", failRow.text)
	}

	// Narrow width middle-truncates long paths while preserving the basename.
	longPath := "internal/agent/harness/very/deep/nested/tool_execution.go"
	got := fitMiddlePath(longPath, 30, false)
	if !strings.HasSuffix(got, "tool_execution.go") || !strings.Contains(got, "…/") || displayWidth(got) > 30 {
		t.Fatalf("fitMiddlePath(%q, 30) = %q (w=%d), expected middle ellipsis preserving basename", longPath, got, displayWidth(got))
	}
}

func TestLiveExplorationGroupAndExpandedTreeIndent(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 90, H: 20}

	liveSnap := core.AgentSnapshot{
		TurnActive: true,
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "ReadMany", ToolStatus: "done", Title: "Read a.go (+1)", DurationMs: 25},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Git", ToolStatus: "done", Title: "Git status", DurationMs: 15},
			{ID: "r3", Kind: core.ItemToolCall, ToolName: "web_search", ToolStatus: "running", Title: "WebSearch go 1.26", CreatedAt: time.Now().Add(-200 * time.Millisecond)},
		},
	}
	app.drawAgentTranscript(r, liveSnap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "Exploring") || !strings.Contains(txt, "1 file") || !strings.Contains(txt, "1 search") || !strings.Contains(txt, "1 check") {
		t.Fatalf("expected live Exploring group with breakdown:\n%s", txt)
	}
	if !strings.Contains(txt, "⎿ WebSearch go 1.26") {
		t.Fatalf("expected active running item shown under live Exploring group:\n%s", txt)
	}

	// Failed items must NOT be swallowed into the exploration group.
	failSnap := core.AgentSnapshot{
		Items: []core.TranscriptItem{
			{ID: "r1", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "done", Title: "Read a.go"},
			{ID: "r2", Kind: core.ItemToolCall, ToolName: "Grep", ToolStatus: "done", Title: "Grep foo"},
			{ID: "r3", Kind: core.ItemToolCall, ToolName: "Read", ToolStatus: "failed", Title: "Read secret.env", Summary: "blocked by policy"},
		},
	}
	v.expanded = nil
	scr.Clear()
	app.drawAgentTranscript(r, failSnap, v, p.Agent)
	if len(v.blocks) != 2 || v.blocks[0] != "group:r1" || v.blocks[1] != "r3" {
		t.Fatalf("expected failed Read to stay outside group, blocks=%v", v.blocks)
	}

	// Expanding group indents child items with tree connectors.
	v.expanded = map[string]bool{"group:r1": true}
	scr.Clear()
	app.drawAgentTranscript(r, failSnap, v, p.Agent)
	expTxt := screenText(scr)
	if !strings.Contains(expTxt, "│ ● Read a.go") || !strings.Contains(expTxt, "╰ ● Grep foo") {
		t.Fatalf("expected expanded group children indented with tree lines:\n%s", expTxt)
	}
}

func TestInlineLineNumberedDiffAndRedundantArgSuppression(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	app, _, _, _ := newTestApp(t, 100, 30)
	app.SetTheme("github-dark", false)

	it := core.TranscriptItem{
		ID:         "e1",
		Kind:       core.ItemToolCall,
		ToolName:   "Edit",
		Title:      "Edit main.go  +2 −1",
		ToolStatus: "done",
		IsDiff:     true,
		Collapsed:  false,
		Args:       `{"file_path":"main.go","old_string":"old","new_string":"new","replace_all":true}`,
		Detail:     "@@ -10,3 +10,4 @@\n ctx\n-old\n+new1\n+new2\n@@ -30,2 +31,2 @@\n-a\n+b",
	}
	rows := app.renderToolBodyRows(it, 80)
	var joined strings.Builder
	hasAddBG, hasDelBG := false, false
	for _, row := range rows {
		joined.WriteString(row.text)
		joined.WriteByte('\n')
		for _, rn := range row.runs {
			if rn.style.GetBackground() == app.palette.DiffAddBG && strings.Contains(rn.text, "new1") {
				hasAddBG = true
			}
			if rn.style.GetBackground() == app.palette.DiffDelBG && strings.Contains(rn.text, "old") {
				hasDelBG = true
			}
		}
	}
	out := joined.String()
	if strings.Contains(out, "old_string:") || strings.Contains(out, "new_string:") || strings.Contains(out, "file_path:") {
		t.Fatalf("expected redundant Edit args suppressed:\n%s", out)
	}
	if !strings.Contains(out, "replace_all: true") {
		t.Fatalf("expected non-redundant arg replace_all kept:\n%s", out)
	}
	if strings.Contains(out, "@@ -10") {
		t.Fatalf("expected raw first hunk header suppressed:\n%s", out)
	}
	if !strings.Contains(out, "···") || !strings.Contains(out, "10") || !strings.Contains(out, "31") {
		t.Fatalf("expected multi-hunk separator and exact line numbers:\n%s", out)
	}
	if !hasAddBG || !hasDelBG {
		t.Fatalf("expected soft diff tinted backgrounds add=%v del=%v:\n%s", hasAddBG, hasDelBG, out)
	}

	// Bash suppresses redundant command arg but preserves cwd.
	bashIt := core.TranscriptItem{
		ID:         "b1",
		Kind:       core.ItemToolCall,
		ToolName:   "Bash",
		Title:      "Bash go test ./...",
		ToolStatus: "done",
		Collapsed:  false,
		Args:       `{"command":"go test ./...","cwd":"./internal"}`,
		Detail:     "ok dodo/internal",
	}
	var bashOut strings.Builder
	for _, row := range app.renderToolBodyRows(bashIt, 80) {
		bashOut.WriteString(row.text + "\n")
	}
	if strings.Contains(bashOut.String(), "command:") || !strings.Contains(bashOut.String(), "cwd: ./internal") {
		t.Fatalf("expected Bash command arg suppressed and cwd retained:\n%s", bashOut.String())
	}
}

func TestCollapsedResultPreviewUserTimestampThinkingAndWorkingPulse(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 100, 30)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)
	r := core.Rect{X: 0, Y: 0, W: 80, H: 24}

	ts := time.Date(2026, 4, 20, 14, 30, 0, 0, time.Local)
	snap := core.AgentSnapshot{
		TurnActive:      true,
		TurnStartedAt:   time.Now().Add(-4 * time.Second),
		State:           "verifying",
		ThinkingDisplay: config.ThinkingDisplayStreamCollapse,
		Items: []core.TranscriptItem{
			{ID: "u1", Kind: core.ItemUser, Text: "Refine output layout across narrow and wide panes cleanly.", CreatedAt: ts},
			{ID: "th1", Kind: core.ItemThinking, Text: "Plan the layout tweaks\nmore", Finished: true, Collapsed: true, DurationMs: 2400},
			{ID: "b1", Kind: core.ItemToolCall, ToolName: "Bash", Title: "Bash go test ./...", ToolStatus: "done", Collapsed: true, Summary: "ok  dodo/internal/tui  1.14s", DurationMs: 1140},
		},
	}

	app.drawAgentTranscript(r, snap, v, p.Agent)
	txt := screenText(scr)
	if !strings.Contains(txt, "Thought for 2.4s · Plan the layout tweaks") {
		t.Fatalf("expected past-tense folded thinking header:\n%s", txt)
	}
	if !strings.Contains(txt, "⎿ ok  dodo/internal/tui  1.14s") {
		t.Fatalf("expected collapsed Bash 1-line summary with ⎿:\n%s", txt)
	}
	if !strings.Contains(txt, "Verifying…") || !strings.Contains(txt, "Esc to stop") {
		t.Fatalf("expected inline verifying pulse at transcript bottom:\n%s", txt)
	}
	// Timestamp should appear on row 0 on the right side (not before the user prompt text).
	lines := strings.Split(txt, "\n")
	if len(lines) == 0 || !strings.Contains(lines[0], "14:30") || strings.Index(lines[0], "Refine") > strings.Index(lines[0], "14:30") {
		t.Fatalf("expected right-aligned timestamp on user message row 0, got %q", lines[0])
	}
	// Verify no leading blank row at top of transcript.
	if strings.TrimSpace(lines[0]) == "" {
		t.Fatalf("expected no leading blank row at top of transcript:\n%s", txt)
	}

	// Verify dark/light/transparent/terminal-default/ASCII/NO_COLOR sweep without panic.
	for _, themeName := range []string{"dodo", "github-light", "terminal-default"} {
		app.SetTheme(themeName, false)
		app.ascii = themeName == "terminal-default"
		scr.Clear()
		app.drawAgentTranscript(r, snap, v, p.Agent)
	}
	app.palette.NoColor = true
	app.ascii = true
	scr.Clear()
	app.drawAgentTranscript(r, snap, v, p.Agent)
}

func TestTranscriptBlockSpacingRhythm(t *testing.T) {
	if needsSpacerBetween(blockNone, blockUser, false) {
		t.Fatal("first block must never get a leading spacer")
	}
	if !needsSpacerBetween(blockUser, blockAction, true) {
		t.Fatal("expected spacer between user message and action cluster")
	}
	if needsSpacerBetween(blockAction, blockAction, false) {
		t.Fatal("expected compact 0-line spacing between consecutive single-line actions")
	}
	if !needsSpacerBetween(blockAction, blockAction, true) {
		t.Fatal("expected spacer after expanded multi-line action before next action")
	}
	if !needsSpacerBetween(blockAction, blockAssistant, false) {
		t.Fatal("expected spacer before assistant prose")
	}
	if needsSpacerBetween(blockSystem, blockSystem, false) {
		t.Fatal("expected 0-line spacing between consecutive system notices")
	}
}
