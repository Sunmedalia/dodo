package agent

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// --- Thread-safe Fake Narrow Ports ---

type fakeAgentPort struct {
	mu sync.Mutex

	snapshot     appport.AgentTranscriptSnapshot
	snapshotErr  error
	snapshotHits int

	sentPrompts []appport.PromptRequest
	queued      []struct {
		target   string
		prompt   string
		followUp bool
	}
	canceled  []string
	cleared   []string
	compacted []string
	modes     []string
	models    [][2]string
	rewindPts []appport.RewindPointInfo
	rewound   []string
	sessions  []appport.AgentSessionSummary
	resumed   []string
	actionErr error
}

func (f *fakeAgentPort) AgentSnapshot(_ context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshotHits++
	if f.snapshotErr != nil {
		return appport.AgentTranscriptSnapshot{}, f.snapshotErr
	}
	cp := f.snapshot
	if cp.PaneUID == "" {
		cp.PaneUID = target
	}
	return cp, nil
}

func (f *fakeAgentPort) SendPrompt(_ context.Context, req appport.PromptRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.actionErr != nil {
		return f.actionErr
	}
	f.sentPrompts = append(f.sentPrompts, req)
	return nil
}

func (f *fakeAgentPort) CancelAgent(_ context.Context, target string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, target)
	return appport.AgentActionResult{OK: true, Op: "cancel", Message: "Turn cancelled"}, f.actionErr
}

func (f *fakeAgentPort) SetAgentMode(_ context.Context, _, mode string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, mode)
	return appport.AgentActionResult{OK: true, Op: "mode", Mode: mode}, f.actionErr
}

func (f *fakeAgentPort) SetAgentModel(_ context.Context, _, providerID, model string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.models = append(f.models, [2]string{providerID, model})
	return appport.AgentActionResult{OK: true, Op: "model", Model: model}, f.actionErr
}

func (f *fakeAgentPort) QueuePrompt(_ context.Context, target, prompt string, followUp bool) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queued = append(f.queued, struct {
		target   string
		prompt   string
		followUp bool
	}{target: target, prompt: prompt, followUp: followUp})
	return appport.AgentActionResult{OK: true, Op: "queue", Message: "Queued"}, f.actionErr
}

func (f *fakeAgentPort) ClearAgent(_ context.Context, target string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared = append(f.cleared, target)
	return appport.AgentActionResult{OK: true, Op: "clear", Message: "Cleared"}, f.actionErr
}

func (f *fakeAgentPort) CompactAgent(_ context.Context, _, focus string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.compacted = append(f.compacted, focus)
	return appport.AgentActionResult{OK: true, Op: "compact", Message: "Compacted"}, f.actionErr
}

func (f *fakeAgentPort) ListRewindPoints(_ context.Context, _ string) ([]appport.RewindPointInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.RewindPointInfo(nil), f.rewindPts...), f.actionErr
}

func (f *fakeAgentPort) RewindAgent(_ context.Context, _, checkpointID string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewound = append(f.rewound, checkpointID)
	return appport.AgentActionResult{OK: true, Op: "rewind", Message: "Rewound"}, f.actionErr
}

func (f *fakeAgentPort) ListAgentSessions(_ context.Context, _ string) ([]appport.AgentSessionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.AgentSessionSummary(nil), f.sessions...), f.actionErr
}

func (f *fakeAgentPort) ResumeAgentSession(_ context.Context, _, sessionID string) (appport.AgentActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumed = append(f.resumed, sessionID)
	return appport.AgentActionResult{OK: true, Op: "resume", Message: "Resumed"}, f.actionErr
}

func (f *fakeAgentPort) AgentCapabilities(_ context.Context, _ string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{Name: "dodo-native", SupportsResume: true, SupportsRewind: true, SupportsApproval: true}, nil
}

type fakeApprovalPort struct {
	mu       sync.Mutex
	perms    []appport.PermissionItem
	resolved []appport.ApprovalDecision
	err      error
}

func (f *fakeApprovalPort) ListPermissions(_ context.Context, _ string) ([]appport.PermissionItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.PermissionItem(nil), f.perms...), f.err
}

func (f *fakeApprovalPort) ResolvePermission(_ context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved = append(f.resolved, dec)
	if f.err != nil {
		return appport.ApprovalResult{}, f.err
	}
	return appport.ApprovalResult{
		PermissionID: dec.PermissionID,
		Decision:     dec.Decision,
		Applied:      true,
	}, nil
}

type fakeFilesPort struct {
	mu       sync.Mutex
	requests []appport.FilesTreeRequest
	entries  []appport.FilesTreeEntry
	err      error
}

func (f *fakeFilesPort) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if f.err != nil {
		return appport.FilesTreeResult{}, f.err
	}
	return appport.FilesTreeResult{
		WorkspaceID: req.WorkspaceID,
		Entries:     append([]appport.FilesTreeEntry(nil), f.entries...),
	}, nil
}

func (f *fakeFilesPort) ReadFilePreview(_ context.Context, _ appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	return appport.FilePreviewResult{}, nil
}

func (f *fakeFilesPort) SearchFiles(_ context.Context, _ appport.FileSearchRequest) (appport.FileSearchResult, error) {
	return appport.FileSearchResult{}, nil
}

// --- Test Harness Adapter wrapping pane.Model into runtime.Model ---

type paneHarnessAdapter struct {
	model   *Model
	ctx     pane.Context
	runInit bool
	notices []string
	opened  []string
	copied  []string
}

func newHarness(m *Model, w, h int, runInit bool) (*runtime.TestHarness, *paneHarnessAdapter) {
	// Disable anti-mispress grace window by default in deterministic unit tests;
	// dedicated grace-window tests explicitly set m.permGrace and m.now.
	m.permGrace = 0
	ad := &paneHarnessAdapter{
		model:   m,
		runInit: runInit,
		ctx: pane.Context{
			PaneID:      1,
			PaneUID:     m.PaneUID(),
			WorkspaceID: 7,
			Title:       "Agent",
			Focused:     true,
			Width:       w,
			Height:      h,
			Theme:       theme.DarkTheme(),
		},
	}
	ad.ctx.Notify = func(kind, text string) {
		ad.notices = append(ad.notices, kind+":"+text)
	}
	ad.ctx.OpenFile = func(path string, line int) {
		ad.opened = append(ad.opened, fmt.Sprintf("%s:%d", path, line))
	}
	ad.ctx.CopyText = func(text string) {
		ad.copied = append(ad.copied, text)
	}
	return runtime.NewTestHarness(ad, w, h), ad
}

func (a *paneHarnessAdapter) Init() runtime.Cmd {
	if a.runInit {
		return a.model.InitCmd()
	}
	return nil
}

func (a *paneHarnessAdapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	if r, ok := msg.(runtime.ResizeMsg); ok {
		a.ctx.Width = r.Width
		a.ctx.Height = r.Height
	}
	return a, a.model.Update(msg, a.ctx)
}

func (a *paneHarnessAdapter) View(c *render.Canvas, hm *render.HitMap) {
	a.model.View(c, hm, a.ctx)
}

func (a *paneHarnessAdapter) Subs() runtime.SubSet { return nil }

func typeText(h *runtime.TestHarness, s string) {
	for _, r := range s {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
}

func findHitByID(hm *render.HitMap, id string) (render.HitTarget, bool) {
	for _, t := range hm.Targets() {
		if t.ID == id {
			return t, true
		}
	}
	return render.HitTarget{}, false
}

// --- Tests ---

func TestInitialSnapshotFallbackAndHeaderTelemetry(t *testing.T) {
	ag := &fakeAgentPort{
		snapshot: appport.AgentTranscriptSnapshot{
			PaneUID:      "pn-agent-1",
			AgentID:      "dodo-coder",
			Model:        "claude-sonnet-4",
			Mode:         "code",
			State:        "idle",
			InputTokens:  1500,
			OutputTokens: 420,
			CostUSD:      0.0125,
			Revision:     3,
			Items: []appport.TranscriptItem{
				{ID: "u1", Kind: "user", Text: "Summarize the diff", CreatedAt: time.Date(2026, 12, 25, 14, 5, 0, 0, time.UTC)},
				{ID: "a1", Kind: "assistant", Text: "## Summary\n\nAll tests pass.\n\n```go\nfunc ok() bool { return true }\n```", Finished: true},
				{ID: "s1", Kind: "system", Text: "Context restored"},
				{ID: "e1", Kind: "error", Text: "Transient rate limit"},
			},
		},
	}

	m := New("pn-agent-1", 7, ag, &fakeApprovalPort{}, &fakeFilesPort{})
	if m.Kind() != "agent" || m.PaneUID() != "pn-agent-1" || !m.AcceptsRawKeys() {
		t.Fatalf("unexpected initial pane metadata: kind=%q uid=%q raw=%v", m.Kind(), m.PaneUID(), m.AcceptsRawKeys())
	}

	h, _ := newHarness(m, 96, 28, true)
	if drained := h.DrainCmds(context.Background()); drained == 0 {
		t.Fatal("expected initial fallback AgentSnapshot command to be drained")
	}

	view := h.ViewText()
	for _, want := range []string{
		"● dodo-coder",
		"dodo-coder",
		"claude-sonnet-4",
		"code",
		"1.5k/420 tok",
		"$0.0125",
		"You",
		"Summarize the diff",
		"Summary",
		"All tests pass.",
		"func ok() bool",
		"Context restored",
		"Transient rate limit",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("rendered view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "● idle") {
		t.Fatalf("idle state should use status light without redundant 'idle' text:\n%s", view)
	}
	if ind := m.StatusIndicator(); ind.Glyph != "●" || ind.Label != "" || ind.Tone != "success" {
		t.Fatalf("idle StatusIndicator = %+v, want green light with empty label", ind)
	}
	if m.Title() != "dodo-coder" {
		t.Fatalf("Title = %q, want dodo-coder", m.Title())
	}
}

func TestIncrementalDeltaStreamingAndMarkdownCache(t *testing.T) {
	ag := &fakeAgentPort{
		snapshot: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn-stream",
			Revision: 99,
			Items:    []appport.TranscriptItem{{ID: "resynced", Kind: "system", Text: "Resynced OK"}},
		},
	}
	m := New("pn-stream", 7, ag, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 90, 26, false)

	// Send initial stream snapshot.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-stream",
			Revision: 10,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:    "pn-stream",
				AgentID:    "dodo",
				Model:      "gpt-5",
				TurnActive: true,
				Revision:   10,
				Items: []appport.TranscriptItem{
					{ID: "u1", Kind: "user", Text: "Write hello world"},
					{ID: "a1", Kind: "assistant", Text: "Historical answer.\n\nAlready finalized.", Finished: true},
					{ID: "th1", Kind: "thinking", Text: "Step 1: analyze", Finished: false},
					{ID: "a2", Kind: "assistant", Text: "# Live Stream\n\nIntro paragraph.\n\n", Finished: false},
				},
			},
		},
	})
	_ = h.ViewText()

	// Ignore stream events belonging to a sibling pane UID.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-other",
		Event: appport.AgentStreamEvent{
			PaneUID:    "pn-other",
			Revision:   999,
			Kind:       "delta",
			ItemID:     "a2",
			AppendText: "WRONG_PANE",
		},
	})
	if strings.Contains(m.items[3].Text, "WRONG_PANE") {
		t.Fatal("must ignore AgentStreamMsg for non-matching PaneUID")
	}

	// Capture backing array pointer of m.items to prove deltas mutate in place without reallocating history slice.
	sliceDataPtr := unsafe.Pointer(&m.items[0])
	initialMisses := m.MarkdownCacheStats().Misses

	// Stream incremental deltas to thinking and assistant tail blocks.
	for _, chunk := range []string{"```go\npackage main\nfunc main() {}\n```\n\n", "Done streaming!"} {
		h.Send(store.AgentStreamMsg{
			PaneUID: "pn-stream",
			Event: appport.AgentStreamEvent{
				PaneUID:    "pn-stream",
				Revision:   11,
				Kind:       "delta",
				ItemID:     "a2",
				ItemKind:   "assistant",
				AppendText: chunk,
			},
		})
		_ = h.ViewText()
	}
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event: appport.AgentStreamEvent{
			PaneUID:    "pn-stream",
			Revision:   12,
			Kind:       "delta",
			ItemID:     "th1",
			ItemKind:   "thinking",
			AppendText: "\nStep 2: emit code",
		},
	})

	if unsafe.Pointer(&m.items[0]) != sliceDataPtr {
		t.Fatal("incremental delta streaming reallocated historical items slice")
	}
	st := m.MarkdownCacheStats()
	if st.IncrementalUpdates < 2 {
		t.Fatalf("expected >= 2 incremental MarkdownCache updates, got %+v", st)
	}
	if st.Misses != initialMisses {
		t.Fatalf("expected zero additional cache misses on historical items: before=%d after=%d", initialMisses, st.Misses)
	}
	if !strings.Contains(m.items[2].Text, "Step 2: emit code") {
		t.Fatalf("thinking delta not appended: %q", m.items[2].Text)
	}

	// Stream an Item patch (tool running -> tool done) and Meta telemetry update.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-stream",
			Revision: 13,
			Kind:     "item",
			ItemID:   "t1",
			ItemKind: "tool",
			Item:     &appport.TranscriptItem{ID: "t1", Kind: "tool", ToolName: "Bash", ToolStatus: "running", Summary: "go test ./..."},
		},
	})
	h.Send(runtime.FrameTickMsg{Now: time.Now().Add(time.Second)})
	viewRunning := h.ViewText()
	if !strings.Contains(viewRunning, "Bash") || !strings.Contains(viewRunning, "go test ./...") {
		t.Fatalf("running tool card not rendered:\n%s", viewRunning)
	}

	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-stream",
			Revision: 14,
			Kind:     "item",
			ItemID:   "t1",
			ItemKind: "tool",
			Item:     &appport.TranscriptItem{ID: "t1", Kind: "tool", ToolName: "Bash", ToolStatus: "done", Summary: "go test ./...", Detail: "PASS\nok dodo/internal/ui", Finished: true},
		},
	})
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-stream",
			Revision: 15,
			Kind:     "meta",
			Meta: &appport.AgentMetaDelta{
				State:        "idle",
				TurnActive:   false,
				InputTokens:  2400,
				OutputTokens: 900,
				CostUSD:      0.045,
			},
		},
	})
	viewDone := h.ViewText()
	if !strings.Contains(viewDone, "✓ Bash") || !strings.Contains(viewDone, "● dodo") || !strings.Contains(viewDone, "2.4k/900 tok") {
		t.Fatalf("post-completion view mismatch:\n%s", viewDone)
	}
	if strings.Contains(viewDone, "● idle") {
		t.Fatalf("idle state should use green light only without 'idle' word:\n%s", viewDone)
	}

	// Resync event triggers fallback AgentSnapshot fetch.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-stream",
		Event:   appport.AgentStreamEvent{PaneUID: "pn-stream", Kind: "resync_required", ResyncRequired: true},
	})
	h.DrainCmds(context.Background())
	if !strings.Contains(h.ViewText(), "Resynced OK") {
		t.Fatalf("expected resync_required to fetch fresh snapshot:\n%s", h.ViewText())
	}
}

func TestThinkingAndToolCollapseExpandWithDiffView(t *testing.T) {
	sampleDiff := strings.Join([]string{
		"diff --git a/internal/demo.go b/internal/demo.go",
		"--- a/internal/demo.go",
		"+++ b/internal/demo.go",
		"@@ -1,3 +1,3 @@",
		" package demo",
		"-const val = 1",
		"+const val = 2",
	}, "\n")

	m := New("pn-cards", 7, &fakeAgentPort{}, &fakeApprovalPort{}, &fakeFilesPort{})
	h, ad := newHarness(m, 96, 26, false)

	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-cards",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-cards",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-cards",
				Revision: 1,
				Items: []appport.TranscriptItem{
					{ID: "th1", Kind: "thinking", Text: "Deep secret reasoning line\nSecond thought", Collapsed: true, Finished: true},
					{ID: "t1", Kind: "tool", ToolName: "Edit", ToolStatus: "done", Summary: "internal/demo.go", Detail: sampleDiff, Collapsed: true, Finished: true},
				},
			},
		},
	})

	// Initially collapsed: thinking detail and diff hunks are hidden.
	collapsedView := h.ViewText()
	if !strings.Contains(collapsedView, "▸ Thinking") || strings.Contains(collapsedView, "Second thought") {
		t.Fatalf("expected collapsed thinking card:\n%s", collapsedView)
	}
	if !strings.Contains(collapsedView, "✓ Edit") || strings.Contains(collapsedView, "@@ -1,3 +1,3 @@") {
		t.Fatalf("expected collapsed tool diff card:\n%s", collapsedView)
	}

	// Click tool card via HitMap to expand inline kit.DiffView.
	toolHit, ok := findHitByID(h.HitMap(), "agent:toggle:t1")
	if !ok {
		t.Fatal("missing HitTarget for agent:toggle:t1")
	}
	h.SendMouse(toolHit.Rect.X+2, toolHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(toolHit.Rect.X+2, toolHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)

	expandedView := h.ViewText()
	if !strings.Contains(expandedView, "@@ -1,3 +1,3 @@") || !strings.Contains(expandedView, "const val = 2") {
		t.Fatalf("expected expanded inline DiffView content:\n%s", expandedView)
	}
	// Verify DiffAddBG cell styling from kit.DiffView is actually painted on surface.
	dark := theme.DarkTheme()
	foundAddBG := false
	surf := h.Surface()
	w, ht := surf.Size()
	for y := 0; y < ht; y++ {
		for x := 0; x < w; x++ {
			cell, _ := surf.CellAt(x, y)
			if cell.Style.GetBackground() == dark.DiffAddBG {
				foundAddBG = true
				break
			}
		}
	}
	if !foundAddBG {
		t.Fatal("expected kit.DiffView DiffAddBG styling in expanded tool card")
	}

	// Click "open" badge on tool card to verify OpenFile callback.
	openHit, ok := findHitByID(h.HitMap(), "agent:open:t1")
	if !ok {
		t.Fatal("expected open file HitTarget on tool card")
	}
	h.SendMouse(openHit.Rect.X, openHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(openHit.Rect.X, openHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if len(ad.opened) != 1 || ad.opened[0] != "internal/demo.go:1" {
		t.Fatalf("OpenFile callbacks = %#v, want [internal/demo.go:1]", ad.opened)
	}

	// Click tool card again to collapse.
	toolHit, _ = findHitByID(h.HitMap(), "agent:toggle:t1")
	h.SendMouse(toolHit.Rect.X+2, toolHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(toolHit.Rect.X+2, toolHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if strings.Contains(h.ViewText(), "@@ -1,3 +1,3 @@") {
		t.Fatal("expected tool card to collapse after second click")
	}

	// Toggle thinking card via keyboard (Esc -> browse mode -> [ -> [ -> Enter).
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.AcceptsRawKeys() {
		t.Fatal("AcceptsRawKeys should be false in transcript browse mode")
	}
	h.SendKey(tcell.KeyRune, '[', tcell.ModNone) // selects latest collapsible (t1)
	h.SendKey(tcell.KeyRune, '[', tcell.ModNone) // steps back to th1
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(h.ViewText(), "▾ Thinking") || !strings.Contains(h.ViewText(), "Second thought") {
		t.Fatalf("expected thinking card expanded via Enter:\n%s", h.ViewText())
	}
}

func TestPermissionApprovalCardShortcutsAndClicks(t *testing.T) {
	approvals := &fakeApprovalPort{}
	m := New("pn-perm", 7, &fakeAgentPort{}, approvals, &fakeFilesPort{})
	h, _ := newHarness(m, 100, 24, false)

	sendPerms := func(perms ...appport.PermissionItem) {
		h.Send(store.AgentStreamMsg{
			PaneUID: "pn-perm",
			Event: appport.AgentStreamEvent{
				PaneUID:     "pn-perm",
				Revision:    2,
				Kind:        "permissions",
				Permissions: perms,
			},
		})
	}

	sendPerms(
		appport.PermissionItem{
			ID:        "perm-1",
			ToolName:  "Bash",
			Title:     "Run database migration",
			Detail:    "migrate up --env=staging",
			Risk:      "high",
			CanAlways: true,
		},
		appport.PermissionItem{
			ID:        "perm-2",
			ToolName:  "Write",
			Title:     "Update config.yaml",
			Detail:    "write /etc/app/config.yaml",
			Risk:      "medium",
			CanAlways: true,
		},
	)

	view := h.ViewText()
	for _, want := range []string{
		"⚠ approval",
		"Permission Required",
		"Bash",
		"HIGH",
		"Run database migration",
		"migrate up --env=staging",
		"[1/a] Allow Once",
		"[2/A] Always Allow",
		"[3/r] Reject",
		"[4/c] Cancel",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("permission card view missing %q:\n%s", want, view)
		}
	}
	if m.Badge() != "⚠ 2" {
		t.Fatalf("Badge = %q, want ⚠ 2", m.Badge())
	}

	// Keyboard shortcut 'a' -> Allow Once for perm-1.
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())

	approvals.mu.Lock()
	if len(approvals.resolved) != 1 || approvals.resolved[0].PermissionID != "perm-1" || approvals.resolved[0].Decision != "allow_once" || approvals.resolved[0].Target != "pn-perm" {
		t.Fatalf("unexpected allow_once decision: %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// Mouse click on [3/r] Reject for perm-2.
	_ = h.ViewText()
	rejHit, ok := findHitByID(h.HitMap(), "agent:perm:reject")
	if !ok {
		t.Fatal("missing HitTarget for agent:perm:reject")
	}
	h.SendMouse(rejHit.Rect.X+1, rejHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.DrainCmds(context.Background())

	approvals.mu.Lock()
	if len(approvals.resolved) != 2 || approvals.resolved[1].PermissionID != "perm-2" || approvals.resolved[1].Decision != "reject" {
		t.Fatalf("unexpected reject decision: %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// Test 'A' (allow_always) and '4' (cancel).
	sendPerms(
		appport.PermissionItem{ID: "perm-3", ToolName: "Read", Title: "Read file", CanAlways: true},
		appport.PermissionItem{ID: "perm-4", ToolName: "Bash", Title: "Clean cache", CanAlways: true},
	)
	h.SendKey(tcell.KeyRune, 'A', tcell.ModShift)
	h.DrainCmds(context.Background())
	h.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	h.DrainCmds(context.Background())

	approvals.mu.Lock()
	defer approvals.mu.Unlock()
	if len(approvals.resolved) != 4 || approvals.resolved[2].Decision != "allow_always" || approvals.resolved[3].Decision != "cancel" {
		t.Fatalf("unexpected always/cancel decisions: %+v", approvals.resolved)
	}
}

func TestComposerSubmitQueueCancelNewlineAndIME(t *testing.T) {
	ag := &fakeAgentPort{}
	m := New("pn-comp", 7, ag, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 80, 22, false)

	// Mark snapshot loaded so no initial fetch runs.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-comp",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-comp",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn-comp", Revision: 1, IsNative: true},
		},
	})

	// Type multiline text using Shift+Enter, Alt+Enter, Ctrl+J.
	typeText(h, "line 1")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModShift)
	typeText(h, "line 2")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModAlt)
	h.SendKey(tcell.KeyCtrlJ, 0, tcell.ModNone)
	typeText(h, "line 3")

	if _, _, ok := h.IMEAnchor(); !ok {
		t.Fatal("expected IMEAnchor to be set while composer is focused")
	}

	// Enter submits via SendPrompt when idle.
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())

	ag.mu.Lock()
	if len(ag.sentPrompts) != 1 || ag.sentPrompts[0].Prompt != "line 1\nline 2\n\nline 3" {
		t.Fatalf("sentPrompts = %+v", ag.sentPrompts)
	}
	ag.mu.Unlock()

	// Ctrl+C when idle clears non-empty draft without calling CancelAgent.
	typeText(h, "temporary draft")
	h.SendKey(tcell.KeyCtrlC, 0, tcell.ModNone)
	if !m.composer.Empty() {
		t.Fatalf("expected Ctrl+C to clear idle draft, got %q", m.composer.FullText())
	}
	ag.mu.Lock()
	if len(ag.canceled) != 0 {
		t.Fatalf("idle Ctrl+C should not call CancelAgent: %+v", ag.canceled)
	}
	ag.mu.Unlock()

	// Mark TurnActive == true via meta event: Enter queues prompt with "Queued" feedback!
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-comp",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-comp",
			Revision: 2,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "thinking", TurnActive: true},
		},
	})
	typeText(h, "follow-up question")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(h.ViewText(), "Queued") {
		t.Fatalf("expected visible Queued feedback while TurnActive:\n%s", h.ViewText())
	}
	h.DrainCmds(context.Background())

	ag.mu.Lock()
	if len(ag.queued) != 1 || ag.queued[0].prompt != "follow-up question" {
		t.Fatalf("queued = %+v", ag.queued)
	}
	ag.mu.Unlock()

	// Ctrl+C while TurnActive calls CancelAgent.
	h.SendKey(tcell.KeyCtrlC, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	ag.mu.Lock()
	if len(ag.canceled) != 1 || ag.canceled[0] != "pn-comp" {
		t.Fatalf("canceled = %+v", ag.canceled)
	}
	ag.mu.Unlock()
}

func TestSlashCommandsAndInlinePickers(t *testing.T) {
	ag := &fakeAgentPort{
		rewindPts: []appport.RewindPointInfo{
			{ID: "pt1", CheckpointID: "chk-alpha", Prompt: "Before refactor", FilesCount: 3, CreatedAt: "14:00"},
			{ID: "pt2", CheckpointID: "chk-beta", Prompt: "After tests", FilesCount: 1, CreatedAt: "14:10"},
		},
		sessions: []appport.AgentSessionSummary{
			{ID: "sess-1", Title: "Auth middleware work", Model: "claude-sonnet-4", MessageCount: 12, UpdatedAt: "today"},
			{ID: "sess-2", Title: "UI streaming pane", Model: "gpt-5", MessageCount: 8, UpdatedAt: "now"},
		},
	}
	m := New("pn-slash", 7, ag, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 92, 26, false)
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-slash",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-slash",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-slash",
				Revision: 1,
				Items:    []appport.TranscriptItem{{ID: "u1", Kind: "user", Text: "Old msg"}},
			},
		},
	})

	runCmd := func(cmd string) {
		typeText(h, cmd)
		h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
		h.DrainCmds(context.Background())
	}

	runCmd("/mode plan")
	runCmd("/model openai/gpt-5")
	runCmd("/compact focus on architecture")
	runCmd("/queue next step")
	runCmd("/cancel")
	runCmd("/clear")

	ag.mu.Lock()
	if len(ag.modes) != 1 || ag.modes[0] != "plan" {
		t.Fatalf("modes = %+v", ag.modes)
	}
	if len(ag.models) != 1 || ag.models[0] != [2]string{"openai", "gpt-5"} {
		t.Fatalf("models = %+v", ag.models)
	}
	if len(ag.compacted) != 1 || ag.compacted[0] != "focus on architecture" {
		t.Fatalf("compacted = %+v", ag.compacted)
	}
	if len(ag.queued) != 1 || ag.queued[0].prompt != "next step" {
		t.Fatalf("queued = %+v", ag.queued)
	}
	if len(ag.canceled) != 1 {
		t.Fatalf("canceled = %+v", ag.canceled)
	}
	if len(ag.cleared) != 1 || len(m.items) != 0 {
		t.Fatalf("cleared = %+v items=%d", ag.cleared, len(m.items))
	}
	ag.mu.Unlock()

	// /rewind opens inline FuzzyPicker -> filter & select chk-beta.
	runCmd("/rewind")
	if !strings.Contains(h.ViewText(), "Rewind Checkpoint") || !strings.Contains(h.ViewText(), "Before refactor") {
		t.Fatalf("expected rewind picker modal:\n%s", h.ViewText())
	}
	typeText(h, "tests")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())

	ag.mu.Lock()
	if len(ag.rewound) != 1 || ag.rewound[0] != "chk-beta" {
		t.Fatalf("rewound = %+v, want [chk-beta]", ag.rewound)
	}
	ag.mu.Unlock()

	// /resume opens inline session picker (index 0 = Full-Text Search, index 1 = sess-1, index 2 = sess-2).
	runCmd("/resume")
	if !strings.Contains(h.ViewText(), "Resume Session") || !strings.Contains(h.ViewText(), "UI streaming pane") {
		t.Fatalf("expected resume picker modal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())

	ag.mu.Lock()
	if len(ag.resumed) != 1 || ag.resumed[0] != "sess-2" {
		t.Fatalf("resumed = %+v, want [sess-2]", ag.resumed)
	}
	ag.mu.Unlock()
}

func TestAtFileAttachmentPopupAndFocusPaths(t *testing.T) {
	ag := &fakeAgentPort{}
	files := &fakeFilesPort{
		entries: []appport.FilesTreeEntry{
			{Path: "/repo/internal/appport/ports.go", RelPath: "internal/appport/ports.go", Name: "ports.go"},
			{Path: "/repo/internal/appport/errors.go", RelPath: "internal/appport/errors.go", Name: "errors.go"},
		},
	}
	m := New("pn-files", 42, ag, &fakeApprovalPort{}, files)
	h, _ := newHarness(m, 90, 24, false)
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-files",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-files",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn-files", Revision: 1},
		},
	})

	typeText(h, "Check @app")
	h.DrainCmds(context.Background())

	popupView := h.ViewText()
	if !strings.Contains(popupView, "@ Attach File") || !strings.Contains(popupView, "internal/appport/ports.go") {
		t.Fatalf("expected @file popup with matching entries:\n%s", popupView)
	}

	files.mu.Lock()
	if len(files.requests) == 0 || files.requests[len(files.requests)-1].WorkspaceID != 42 {
		t.Fatalf("unexpected ListFilesTree requests: %+v", files.requests)
	}
	files.mu.Unlock()

	// Select second file with Down + Tab.
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	typeText(h, "please review")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())

	ag.mu.Lock()
	defer ag.mu.Unlock()
	if len(ag.sentPrompts) != 1 {
		t.Fatalf("expected 1 submitted prompt, got %d", len(ag.sentPrompts))
	}
	gotPaths := ag.sentPrompts[0].FocusPaths
	if len(gotPaths) != 1 || gotPaths[0] != "internal/appport/errors.go" {
		t.Fatalf("FocusPaths = %#v, want [internal/appport/errors.go]", gotPaths)
	}
}

func TestScrollAutoFollowLockAndJumpToLatest(t *testing.T) {
	m := New("pn-scroll", 7, &fakeAgentPort{}, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 80, 18, false)

	var items []appport.TranscriptItem
	for i := 1; i <= 18; i++ {
		items = append(items, appport.TranscriptItem{
			ID:       fmt.Sprintf("m%d", i),
			Kind:     "assistant",
			Text:     fmt.Sprintf("Transcript entry number %02d with detail text.", i),
			Finished: true,
		})
	}
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-scroll",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-scroll",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn-scroll", Revision: 1, Items: items},
		},
	})

	// Auto-follow shows the newest entry at bottom.
	if !strings.Contains(h.ViewText(), "entry number 18") || !m.followBottom {
		t.Fatalf("expected auto-follow at bottom:\n%s", h.ViewText())
	}

	// Scroll up via mouse wheel locks scroll position and shows "↓ Jump to latest" pill.
	h.SendMouse(10, 5, tcell.WheelUp, tcell.ModNone)
	h.SendMouse(10, 5, tcell.WheelUp, tcell.ModNone)
	lockedOff := m.scrollOffset
	if m.followBottom {
		t.Fatal("expected WheelUp to lock scroll and disable followBottom")
	}

	// New streaming item arrives while scrolled up -> scroll stays locked!
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-scroll",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-scroll",
			Revision: 2,
			Kind:     "item",
			ItemID:   "m19",
			Item:     &appport.TranscriptItem{ID: "m19", Kind: "assistant", Text: "Brand new entry 19", Finished: true},
		},
	})
	scrolledView := h.ViewText()
	if m.scrollOffset != lockedOff {
		t.Fatalf("scrollOffset moved while locked: got %d want %d", m.scrollOffset, lockedOff)
	}
	if !strings.Contains(scrolledView, "below · G") {
		t.Fatalf("expected ↓ N below · G pill while scrolled up:\n%s", scrolledView)
	}

	// Click "↓ Jump to latest" pill via HitMap -> jumps to bottom & resumes auto-follow.
	jumpHit, ok := findHitByID(h.HitMap(), "agent:jump_latest")
	if !ok {
		t.Fatal("missing HitTarget for agent:jump_latest")
	}
	h.SendMouse(jumpHit.Rect.X+1, jumpHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)

	bottomView := h.ViewText()
	if !m.followBottom || !strings.Contains(bottomView, "Brand new entry 19") {
		t.Fatalf("expected Jump to latest to pin bottom:\n%s", bottomView)
	}
	if strings.Contains(bottomView, "↓ Jump to latest") {
		t.Fatal("Jump to latest pill should hide once back at bottom")
	}
}

func TestInPaneSearchAndFocusActions(t *testing.T) {
	m := New("pn-search", 7, &fakeAgentPort{}, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 88, 18, false)

	items := []appport.TranscriptItem{
		{ID: "i1", Kind: "user", Text: "Find needle alpha first"},
		{ID: "i2", Kind: "assistant", Text: "Middle filler\n\nline 1\n\nline 2\n\nline 3\n\nline 4\n\nline 5", Finished: true},
		{ID: "i3", Kind: "assistant", Text: "Second needle beta here", Finished: true},
		{ID: "i4", Kind: "assistant", Text: "Third needle gamma end", Finished: true},
	}
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-search",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-search",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn-search", Revision: 1, Items: items},
		},
	})
	_ = h.ViewText()

	// Open inline search via FocusActionMsg("search").
	h.Send(pane.FocusActionMsg{PaneUID: "pn-search", Action: "search"})
	if !m.search.active || !m.AcceptsRawKeys() {
		t.Fatal("expected inline search bar active and accepting raw keys")
	}
	typeText(h, "needle")
	if len(m.search.matches) != 3 || m.search.activeIdx != 0 {
		t.Fatalf("search matches=%d active=%d, want 3 and 0", len(m.search.matches), m.search.activeIdx)
	}
	searchView := h.ViewText()
	if !strings.Contains(searchView, "1/3") {
		t.Fatalf("expected 1/3 match counter in search bar:\n%s", searchView)
	}

	// Verify active match warning highlight cell is rendered.
	dark := theme.DarkTheme()
	surf := h.Surface()
	foundHighlight := false
	w, ht := surf.Size()
	for y := 2; y < ht-3; y++ {
		for x := 0; x < w; x++ {
			cell, _ := surf.CellAt(x, y)
			if cell.Main == 'n' && cell.Style.GetBackground() == dark.Warning {
				foundHighlight = true
				break
			}
		}
	}
	if !foundHighlight {
		t.Fatalf("expected active search match highlighted with Warning background:\n%s", searchView)
	}

	// Commit query with Enter, then navigate with n / N.
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if m.search.activeIdx != 1 {
		t.Fatalf("after 'n', activeIdx=%d, want 1", m.search.activeIdx)
	}
	h.SendKey(tcell.KeyRune, 'N', tcell.ModShift)
	if m.search.activeIdx != 0 {
		t.Fatalf("after 'N', activeIdx=%d, want 0", m.search.activeIdx)
	}

	// Close search via Esc.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.search.active || !m.composerFocused {
		t.Fatal("expected Esc to close search and refocus composer")
	}

	// FocusActionMsg("literal_ctrl_b") moves composer cursor left.
	typeText(h, "abc")
	h.Send(pane.FocusActionMsg{PaneUID: "pn-search", Action: "literal_ctrl_b"})
	typeText(h, "X")
	if got := m.composer.FullText(); got != "abXc" {
		t.Fatalf("literal_ctrl_b cursor move failed: got %q, want %q", got, "abXc")
	}

	// FocusActionMsg("focus_composer") restores composer focus from browse mode.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.AcceptsRawKeys() {
		t.Fatal("expected browse mode after Esc")
	}
	h.Send(pane.FocusActionMsg{PaneUID: "pn-search", Action: "focus_composer"})
	if !m.AcceptsRawKeys() || !m.composerFocused {
		t.Fatal("expected focus_composer to restore composer focus")
	}
}

func TestZeroForbiddenImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	forbiddenPrefixes := []string{
		"dodo/internal/ui/panes/",
		"dodo/internal/server",
		"dodo/internal/daemon",
		"dodo/internal/terminal",
		"dodo/internal/agent",
		"dodo/internal/git",
		"dodo/internal/group",
		"dodo/internal/inbox",
		"dodo/internal/orchestration",
		"dodo/internal/review",
		"dodo/internal/workspace",
		"github.com/charmbracelet/x/vt",
		"modernc.org/sqlite",
	}

	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "dodo/internal/core" || path == "dodo/internal/tui" {
				t.Fatalf("%s imports forbidden package %q", name, path)
			}
			if strings.HasPrefix(path, "dodo/internal/core/") && path != "dodo/internal/core/layout" {
				t.Fatalf("%s imports forbidden core subpackage %q", name, path)
			}
			for _, forbid := range forbiddenPrefixes {
				if path == forbid || strings.HasPrefix(path, forbid+"/") {
					t.Fatalf("%s imports forbidden dependency %q", name, path)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one production Go file in internal/ui/panes/agent")
	}
}

func TestAsyncCommandsConcurrentRaceSafety(t *testing.T) {
	ag := &fakeAgentPort{
		snapshot: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn-race",
			Model:    "gpt-5",
			Revision: 1,
			Items:    []appport.TranscriptItem{{ID: "u1", Kind: "user", Text: "Concurrent test"}},
		},
	}
	approvals := &fakeApprovalPort{}
	files := &fakeFilesPort{
		entries: []appport.FilesTreeEntry{{RelPath: "README.md", Name: "README.md"}},
	}

	m := New("pn-race", 1, ag, approvals, files)
	ctx := pane.Context{
		PaneID:      1,
		PaneUID:     "pn-race",
		WorkspaceID: 1,
		Focused:     true,
		Width:       80,
		Height:      24,
		Theme:       theme.DarkTheme(),
	}

	// Collect several async commands and execute them concurrently across goroutines
	// (matching runtime.Program's Batch execution model) to verify zero data races.
	var cmds []runtime.Cmd
	cmds = append(cmds, m.InitCmd())
	m.composer.AddAttachment("README.md")
	cmds = append(cmds, m.submitComposerText("check @README.md", ctx))
	cmds = append(cmds, m.dispatchPermission(appport.PermissionItem{ID: "p1", Title: "Run"}, "allow_once", ctx))
	cmds = append(cmds, m.listFilesTreeCmd("READ", 1))
	if slashCmd, _ := m.executeSlashCommand("/compact focus", ctx); slashCmd != nil {
		cmds = append(cmds, slashCmd)
	}

	results := make(chan runtime.Msg, len(cmds))
	var wg sync.WaitGroup
	for _, cmd := range cmds {
		if cmd == nil {
			continue
		}
		wg.Add(1)
		go func(c runtime.Cmd) {
			defer wg.Done()
			if msg := c(context.Background()); msg != nil {
				results <- msg
			}
		}(cmd)
	}
	wg.Wait()
	close(results)

	buf := render.NewBufferSurface(80, 24)
	hm := render.NewHitMap()
	for msg := range results {
		m.Update(msg, ctx)
		hm.Clear()
		m.View(render.NewCanvas(buf), hm, ctx)
	}
	if !strings.Contains(buf.String(), "Concurrent test") {
		t.Fatalf("expected snapshot content after concurrent command drain:\n%s", buf.String())
	}
}

func TestEdgeCasesSmallSizesPastePermissionsAndPopups(t *testing.T) {
	ag := &fakeAgentPort{}
	approvals := &fakeApprovalPort{}
	files := &fakeFilesPort{
		entries: []appport.FilesTreeEntry{
			{RelPath: "cmd/dodo/main.go", Name: "main.go"},
		},
	}
	m := New("pn-edge", 3, ag, approvals, files)
	h, ad := newHarness(m, 88, 22, false)

	// Snapshot with Markdown table, failed tool, and restricted permission (CanAlways=false with explicit options).
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-edge",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-edge",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-edge",
				Revision: 1,
				Items: []appport.TranscriptItem{
					{ID: "a1", Kind: "assistant", Text: "| Col A | Col B |\n| --- | --- |\n| one | two |", Finished: true},
					{ID: "tfail", Kind: "tool", ToolName: "Bash", ToolStatus: "failed", Summary: "exit status 1", Detail: "fatal: boom\nline 2", Collapsed: true, Finished: true},
				},
				Permissions: []appport.PermissionItem{{
					ID:        "p-restricted",
					ToolName:  "Bash",
					Title:     "Cross-workspace command",
					Risk:      "high",
					CanAlways: false,
					Options: []appport.PermissionOption{
						{ID: "allow_once", Kind: "allow_once", Name: "Allow once"},
						{ID: "reject", Kind: "reject", Name: "Reject"},
					},
				}},
			},
		},
	})

	view := h.ViewText()
	if !strings.Contains(view, "Col A") || !strings.Contains(view, "✗ Bash") {
		t.Fatalf("expected Markdown table and failed tool card:\n%s", view)
	}

	// Attempting '2' (Always Allow) on restricted permission must not dispatch allow_always.
	h.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 0 {
		t.Fatalf("restricted permission must not allow always: %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// Typing a draft while permission is pending keeps 'a'/'r'/'c' inside composer rather than hijacking.
	typeText(h, "wait a sec")
	if got := m.composer.FullText(); got != "wait a sec" {
		t.Fatalf("draft typing was hijacked while permission pending: got %q", got)
	}
	// Alt+1 resolves even with non-empty draft.
	h.SendKey(tcell.KeyRune, '1', tcell.ModAlt)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 1 || approvals.resolved[0].Decision != "allow_once" {
		t.Fatalf("Alt+1 should resolve permission with non-empty draft: %+v", approvals.resolved)
	}
	approvals.mu.Unlock()
	m.composer.Clear()

	// Large paste folds into [Pasted 8 lines] pill and submits verbatim full text.
	largePaste := "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8"
	h.Send(runtime.PasteMsg{Text: largePaste})
	if !strings.Contains(h.ViewText(), "[Pasted 8 lines]") {
		t.Fatalf("expected folded paste pill:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	ag.mu.Lock()
	if len(ag.sentPrompts) != 1 || ag.sentPrompts[0].Prompt != largePaste {
		t.Fatalf("folded paste did not submit verbatim: %+v", ag.sentPrompts)
	}
	ag.mu.Unlock()

	// PgUp / PgDn scroll transcript while composer remains focused.
	for i := 0; i < 12; i++ {
		h.Send(store.AgentStreamMsg{
			PaneUID: "pn-edge",
			Event: appport.AgentStreamEvent{
				PaneUID:  "pn-edge",
				Revision: uint64(2 + i),
				Kind:     "item",
				ItemID:   fmt.Sprintf("extra-%d", i),
				Item:     &appport.TranscriptItem{ID: fmt.Sprintf("extra-%d", i), Kind: "assistant", Text: fmt.Sprintf("Extra block %d", i), Finished: true},
			},
		})
	}
	_ = h.ViewText()
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	if m.followBottom {
		t.Fatal("PgUp should lock scroll and disable followBottom")
	}
	for i := 0; i < 6; i++ {
		h.SendKey(tcell.KeyPgDn, 0, tcell.ModNone)
	}
	if !m.followBottom {
		t.Fatal("PgDn to bottom should re-enable followBottom")
	}

	// Switch theme to Light and render at tiny viewport sizes without panicking.
	ad.ctx.Theme = theme.LightTheme()
	for _, sz := range [][2]int{{16, 5}, {8, 3}, {1, 1}, {0, 0}, {88, 22}} {
		h.Resize(sz[0], sz[1])
		_ = h.ViewText()
	}

	// Non-diff tool expand via click reveals plain detail text.
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	h.SendKey(tcell.KeyPgUp, 0, tcell.ModNone)
	_ = h.ViewText()
	if hit, ok := findHitByID(h.HitMap(), "agent:toggle:tfail"); ok {
		h.SendMouse(hit.Rect.X+1, hit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
		if !strings.Contains(h.ViewText(), "fatal: boom") {
			t.Fatalf("expected expanded plain tool detail:\n%s", h.ViewText())
		}
	}
}

func TestAgentResyncAcceptsAuthoritativeSnapshotAndDedupsDeltasAndCanAlways(t *testing.T) {
	ctx := context.Background()
	agPort := &fakeAgentPort{
		snapshot: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn-resync",
			Revision: 5,
			Items: []appport.TranscriptItem{
				{ID: "a1", Kind: "assistant", Text: "Recovered", Finished: true},
			},
		},
	}
	m := New("pn-resync", 1, agPort, nil, nil)
	h, _ := newHarness(m, 80, 20, false)

	// Advance client revision beyond authoritative snapshot revision.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-resync",
		Event: appport.AgentStreamEvent{
			PaneUID:    "pn-resync",
			Revision:   10,
			Kind:       "delta",
			ItemID:     "a1",
			ItemKind:   "assistant",
			AppendText: "Partial",
		},
	})
	// resync_required must accept authoritative snapshot even with Revision=5 < 10.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-resync",
		Event: appport.AgentStreamEvent{
			PaneUID:        "pn-resync",
			Kind:           "resync_required",
			ResyncRequired: true,
		},
	})
	h.DrainCmds(ctx)
	if len(m.items) != 1 || m.items[0].Text != "Recovered" {
		t.Fatalf("resync snapshot dropped: items=%+v", m.items)
	}

	// Duplicate delta at revision <= snapshotRevision must be ignored.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-resync",
		Event: appport.AgentStreamEvent{
			PaneUID:    "pn-resync",
			Revision:   5,
			Kind:       "delta",
			ItemID:     "a1",
			ItemKind:   "assistant",
			AppendText: "DUP",
		},
	})
	if m.items[0].Text != "Recovered" {
		t.Fatalf("duplicate delta applied after snapshot: got %q", m.items[0].Text)
	}

	// canAllowAlways must respect CanAlways=false even when Options is empty.
	if canAllowAlways(appport.PermissionItem{ID: "p1", CanAlways: false}) {
		t.Fatal("canAllowAlways should return false when CanAlways=false and Options is empty")
	}
}

func TestWaveAAgentPermGraceDetailsSteerQueueMentionsAndCodeCopy(t *testing.T) {
	ag := &fakeAgentPort{}
	approvals := &fakeApprovalPort{}
	m := New("pn-wave-a", 7, ag, approvals, &fakeFilesPort{})
	h, ad := newHarness(m, 90, 24, false)

	// 1. Permission 400ms grace window blocks accidental immediate keypress, allows after 450ms.
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.permGrace = 400 * time.Millisecond

	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-wave-a",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-wave-a",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-wave-a",
				Revision: 1,
				IsNative: true,
				Items: []appport.TranscriptItem{
					{ID: "u1", Kind: "user", Text: "show code", Finished: true},
					{ID: "a1", Kind: "assistant", Text: "Here:\n```go\nfmt.Println(\"hi\")\n```\n", Finished: true},
				},
				Permissions: []appport.PermissionItem{{
					ID:        "perm-g",
					ToolName:  "Bash",
					Title:     "Run dangerous script",
					Detail:    "rm -rf /tmp/demo-cache && echo done",
					Risk:      "high",
					CanAlways: false,
				}},
			},
		},
	})

	// At t+100ms: 'a' must be blocked by anti-mispress guard.
	now = now.Add(100 * time.Millisecond)
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 0 {
		t.Fatalf("expected permGrace to block immediate keypress, got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// 'd' opens full permission details modal; 'c' copies payload; Esc closes.
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if !strings.Contains(h.ViewText(), "Permission Details") || !strings.Contains(h.ViewText(), "rm -rf /tmp/demo-cache") {
		t.Fatalf("expected permission details modal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	if len(ad.copied) == 0 || ad.copied[len(ad.copied)-1] != "rm -rf /tmp/demo-cache && echo done" {
		t.Fatalf("expected 'c' in details modal to copy payload, got %v", ad.copied)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// At t+450ms: 'a' succeeds!
	now = now.Add(350 * time.Millisecond)
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 1 || approvals.resolved[0].Decision != "allow_once" {
		t.Fatalf("expected allow_once after grace window, got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// 2. Steer (Enter -> followUp=false) vs Queue (Ctrl+G -> followUp=true) during active turn.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-wave-a",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-wave-a",
			Revision: 2,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "thinking", TurnActive: true},
		},
	})
	typeText(h, "steer now")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	typeText(h, "queue next")
	h.SendKey(tcell.KeyCtrlG, 0, tcell.ModCtrl)
	h.DrainCmds(context.Background())
	ag.mu.Lock()
	if len(ag.queued) != 2 || ag.queued[0].followUp != false || ag.queued[1].followUp != true {
		t.Fatalf("expected Enter=steer(followUp=false) and Ctrl+G=queue(followUp=true), got %+v", ag.queued)
	}
	ag.mu.Unlock()

	// 3. Removing @attachment pill strips matching @"path with spaces" inline token.
	m.composer.SetValue(`check @"my dir/file.go" please`)
	m.composer.AddAttachment("my dir/file.go")
	m.composer.RemoveAttachment("my dir/file.go")
	if got := m.composer.FullText(); got != "check please" {
		t.Fatalf("expected RemoveAttachment to strip inline mention, got %q", got)
	}

	// 4. Folded paste pill survives Up/Down prompt history recall.
	m.composer.Clear()
	h.Send(runtime.PasteMsg{Text: "a\nb\nc\nd\ne\nf\ng\nh"})
	if len(m.composer.Pastes()) != 1 {
		t.Fatalf("expected 1 folded paste, got %d", len(m.composer.Pastes()))
	}
	_, _ = m.composer.Submit()
	if !m.composer.HistoryPrev() || len(m.composer.Pastes()) != 1 {
		t.Fatalf("expected folded paste preserved across HistoryPrev, pastes=%d", len(m.composer.Pastes()))
	}

	// 5. Browse mode 'Y' copies latest fenced code block (once turn completes).
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-wave-a",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-wave-a",
			Revision: 3,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "idle", TurnActive: false},
		},
	})
	m.composer.Clear()
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'Y', tcell.ModShift)
	if len(ad.copied) == 0 || ad.copied[len(ad.copied)-1] != `fmt.Println("hi")` {
		t.Fatalf("expected 'Y' to copy latest code block, got %v", ad.copied)
	}
}

func TestPermissionPopupRealOptionsRejectOnceFormattingAndNarrowLayout(t *testing.T) {
	approvals := &fakeApprovalPort{}
	m := New("pn-perm-real", 7, &fakeAgentPort{}, approvals, &fakeFilesPort{})
	h, ad := newHarness(m, 92, 24, false)

	now := time.Date(2026, 12, 26, 12, 30, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.permGrace = 400 * time.Millisecond

	fullJSON := `{"command":"rm -rf build && echo finished-full-command","cwd":"/Volumes/l/dodo","risk":"high","reason":"destructive command"}`
	sendPerm := func(id string, createdAt time.Time, canAlways bool) {
		opts := []appport.PermissionOption{
			{ID: "allow_once", Name: "Allow once", Kind: "allow_once"},
			{ID: "reject_once", Name: "Reject", Kind: "reject_once"},
		}
		if canAlways {
			opts = []appport.PermissionOption{
				{ID: "allow_once", Name: "Allow once", Kind: "allow_once"},
				{ID: "allow_always", Name: "Allow always", Kind: "allow_always"},
				{ID: "reject_once", Name: "Reject", Kind: "reject_once"},
			}
		}
		h.Send(store.AgentStreamMsg{
			PaneUID: "pn-perm-real",
			Event: appport.AgentStreamEvent{
				PaneUID:  "pn-perm-real",
				Revision: 10,
				Kind:     "permissions",
				Permissions: []appport.PermissionItem{{
					ID:         id,
					ToolName:   "execute",
					Title:      "Run shell command",
					Detail:     fullJSON[:48] + "…",
					FullDetail: fullJSON,
					Risk:       "high",
					CanAlways:  canAlways,
					Options:    opts,
					CreatedAt:  createdAt,
				}},
			},
		})
	}

	// 1. Real ACP/native options with Kind="reject_once" render clean summary (not raw JSON),
	//    omit Always Allow when CanAlways=false, include Cancel, and normalize click to "reject".
	sendPerm("perm-r1", now.Add(-5*time.Second), false)
	view := h.ViewText()
	if strings.Contains(view, `{"command":`) {
		t.Fatalf("permission card should format JSON command cleanly instead of raw JSON:\n%s", view)
	}
	for _, want := range []string{"$ rm -rf build && echo finished-full-command", "[d] Details", "[3/r] Reject", "[4/c] Cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("permission card missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Always") {
		t.Fatalf("permission card must omit Always Allow when CanAlways=false:\n%s", view)
	}
	rejHit, ok := findHitByID(h.HitMap(), "agent:perm:reject")
	if !ok {
		t.Fatal("expected normalized hit target agent:perm:reject (not agent:perm:reject_once)")
	}
	h.SendMouse(rejHit.Rect.X+1, rejHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(rejHit.Rect.X+1, rejHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 1 || approvals.resolved[0].Decision != "reject" {
		t.Fatalf("clicking reject_once option must dispatch canonical 'reject', got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// 2. Details modal formats FullDetail cleanly, copies the extracted full command, and resolves on 'r' after grace.
	sendPerm("perm-r2", now.Add(-2*time.Second), true)
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	detView := h.ViewText()
	for _, want := range []string{"Permission Details · execute", "Risk: HIGH — destructive command", "CWD: /Volumes/l/dodo", "Command:", "rm -rf build && echo finished-full-command"} {
		if !strings.Contains(detView, want) {
			t.Fatalf("details modal missing %q:\n%s", want, detView)
		}
	}
	h.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	if len(ad.copied) == 0 || ad.copied[len(ad.copied)-1] != "rm -rf build && echo finished-full-command" {
		t.Fatalf("expected details copy to extract full command, got %v", ad.copied)
	}
	now = now.Add(500 * time.Millisecond)
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 2 || approvals.resolved[1].PermissionID != "perm-r2" || approvals.resolved[1].Decision != "reject" {
		t.Fatalf("expected 'r' inside details modal to dispatch reject, got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// 3. Alt+Y resolves even with draft text in composer and during grace window (never collides with Alt+1..9).
	sendPerm("perm-r3", now, true)
	m.composer.SetValue("draft in progress")
	h.SendKey(tcell.KeyRune, 'y', tcell.ModAlt)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 3 || approvals.resolved[2].PermissionID != "perm-r3" || approvals.resolved[2].Decision != "allow_once" {
		t.Fatalf("Alt+Y must resolve allow_once with non-empty draft, got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()
	m.composer.Clear()

	// 4. Narrow split pane (46 cols): all buttons + Details stay visible and clickable via compact/wrapped layout.
	sendPerm("perm-r4", now.Add(-2*time.Second), true)
	h.Resize(46, 20)
	_ = h.ViewText()
	for _, id := range []string{"agent:perm:allow_once", "agent:perm:allow_always", "agent:perm:reject", "agent:perm:cancel", "agent:perm:details"} {
		if _, ok := findHitByID(h.HitMap(), id); !ok {
			t.Fatalf("narrow 46-col permission card missing clickable hit target %q:\n%s", id, h.ViewText())
		}
	}
}

func TestApprovalReviewRegressions(t *testing.T) {
	approvals := &fakeApprovalPort{}
	m := New("pn-perm-reg", 7, &fakeAgentPort{}, approvals, &fakeFilesPort{})
	h, _ := newHarness(m, 90, 24, false)

	now := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.permGrace = 400 * time.Millisecond

	// 1. Two queued permissions arrive; only front perm-1 starts grace timer.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-perm-reg",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-perm-reg",
			Revision: 1,
			Kind:     "permissions",
			Permissions: []appport.PermissionItem{
				{ID: "perm-1", ToolName: "Bash", Title: "First", CreatedAt: now.Add(-10 * time.Second)},
				{ID: "perm-2", ToolName: "Bash", Title: "Second", CreatedAt: now.Add(-10 * time.Second)},
			},
		},
	})
	// Immediately after arrival, CreatedAt in past must NOT bypass permGrace!
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != 0 {
		t.Fatalf("CreatedAt backdating must not bypass permGrace: %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// Open details modal for perm-1, advance past grace, and simulate CodeAlreadyResolved error.
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if !m.permDetailOpen || m.permDetailID != "perm-1" {
		t.Fatalf("expected permDetailOpen for perm-1, got open=%v id=%q", m.permDetailOpen, m.permDetailID)
	}
	now = now.Add(500 * time.Millisecond)
	approvals.mu.Lock()
	approvals.err = appport.NewError(appport.CodeAlreadyResolved, "already resolved")
	approvals.mu.Unlock()
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())

	// CodeAlreadyResolved must prune perm-1, close details modal, and arm fresh grace for perm-2!
	if len(m.permissions) != 1 || m.permissions[0].ID != "perm-2" {
		t.Fatalf("expected perm-1 pruned on CodeAlreadyResolved, remaining=%+v", m.permissions)
	}
	if m.permDetailOpen {
		t.Fatal("permDetailOpen must close when perm-1 is pruned")
	}
	// perm-2 just became front-most: immediate 'a' must be blocked by fresh permGrace!
	approvals.mu.Lock()
	approvals.err = nil
	prevCount := len(approvals.resolved)
	approvals.mu.Unlock()
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(context.Background())
	approvals.mu.Lock()
	if len(approvals.resolved) != prevCount {
		t.Fatalf("newly promoted perm-2 must receive fresh permGrace, got %+v", approvals.resolved)
	}
	approvals.mu.Unlock()

	// Tiny pane (<20x8): pressing 'd' must NOT soft-lock by setting permDetailOpen=true.
	h.Resize(18, 6)
	h.Draw()
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if m.permDetailOpen {
		t.Fatal("details modal must not open on tiny pane (<20x8)")
	}
}
