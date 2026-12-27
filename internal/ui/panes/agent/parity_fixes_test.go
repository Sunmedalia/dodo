package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type fakeParityAgentPort struct {
	*fakeAdvAgentPort

	parityMu           sync.Mutex
	queuedWithFocus    []queuedFocusCall
	draftToTake        string
	takeDraftCalls     int
	thinkingDisplays   []string
	toggleLatestCalled int
}

type queuedFocusCall struct {
	target     string
	prompt     string
	focusPaths []string
	followUp   bool
}

func (f *fakeParityAgentPort) QueuePromptWithFocus(_ context.Context, target, prompt string, focusPaths []string, followUp bool) (appport.AgentActionResult, error) {
	f.parityMu.Lock()
	f.queuedWithFocus = append(f.queuedWithFocus, queuedFocusCall{
		target:     target,
		prompt:     prompt,
		focusPaths: append([]string(nil), focusPaths...),
		followUp:   followUp,
	})
	f.parityMu.Unlock()
	if f.actionErr != nil {
		return appport.AgentActionResult{}, f.actionErr
	}
	return appport.AgentActionResult{OK: true, Op: "queue", Message: "Queued"}, nil
}

func (f *fakeParityAgentPort) TakeDraft(_ context.Context, _ string) (string, error) {
	f.parityMu.Lock()
	defer f.parityMu.Unlock()
	f.takeDraftCalls++
	d := f.draftToTake
	f.draftToTake = ""
	return d, nil
}

func (f *fakeParityAgentPort) SetThinkingDisplay(_ context.Context, _, mode string) (appport.AgentActionResult, error) {
	f.parityMu.Lock()
	f.thinkingDisplays = append(f.thinkingDisplays, mode)
	f.parityMu.Unlock()
	return appport.AgentActionResult{OK: true, Op: "thinking_display", Message: mode}, nil
}

func (f *fakeParityAgentPort) ToggleLatestThinking(_ context.Context, _ string) (appport.AgentActionResult, error) {
	f.parityMu.Lock()
	f.toggleLatestCalled++
	f.parityMu.Unlock()
	return appport.AgentActionResult{OK: true, Op: "toggle_latest_thinking"}, nil
}

type fakeEcoConfigPort struct {
	*fakeAgentCfgPort
	loadHits int
}

func (f *fakeEcoConfigPort) InspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	f.loadHits++
	f.mu.Unlock()
	return f.fakeAgentCfgPort.InspectEcosystem(ctx)
}

func (f *fakeEcoConfigPort) MutateEcosystem(_ context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mutations = append(f.mutations, req)
	if req.Op == "set_agent_pref" && req.Key == "auto_verify" {
		f.eco.AutoVerify = req.Value
	}
	return f.eco, nil
}

func TestParityToolCardsGroupsDiffSearchAndTruncation(t *testing.T) {
	m := New("pn-tool-parity", 1, &fakeAgentPort{}, &fakeApprovalPort{}, &fakeFilesPort{})
	h, ad := newHarness(m, 96, 60, false)

	// Build long non-diff output (30 lines) for head(18)+tail(4) truncation test.
	var longLines []string
	for i := 1; i <= 30; i++ {
		longLines = append(longLines, fmt.Sprintf("output line %02d", i))
	}
	plainUnifiedDiff := "--- a/internal/foo.go\n+++ b/internal/foo.go\n@@ -1,2 +1,2 @@\n-oldNeedle\n+newNeedle"

	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-tool-parity",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-tool-parity",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:         "pn-tool-parity",
				Revision:        1,
				IsNative:        true,
				ThinkingDisplay: "collapsed",
				Items: []appport.TranscriptItem{
					// Exploratory group: read + bridged collapsed thinking + grep + git.
					{ID: "e1", Kind: "tool", ToolName: "read_file", Title: "Read internal/a.go", ToolStatus: "done", DurationMs: 20, Collapsed: true, Finished: true},
					{ID: "th-mid", Kind: "thinking", Text: "bridged thought", Collapsed: true, Finished: true},
					{ID: "e2", Kind: "tool", ToolName: "grep", Title: "Grep needle", ToolStatus: "done", DurationMs: 30, Collapsed: true, Finished: true},
					{ID: "e3", Kind: "tool", ToolName: "git", Title: "Git status", ToolStatus: "done", DurationMs: 10, Collapsed: true, Finished: true},
					// Collapsed tool with Title + diff stats + summary (⎿ line) + extractable path.
					{ID: "t-sum", Kind: "tool", ToolName: "Edit", Title: "Edit internal/demo.go +4 -2", Summary: "Updated handler signature", Detail: plainUnifiedDiff, Collapsed: true, Finished: true},
					// Auto-expanded failed tool (Collapsed: false) with head+tail truncation.
					{ID: "t-fail", Kind: "tool", ToolName: "Bash", Title: "Run go test", ToolStatus: "failed", Detail: strings.Join(longLines, "\n"), Collapsed: false, Finished: true},
					// Auto-expanded diff tool without IsDiff flag (detected via isUnifiedDiff).
					{ID: "t-diff", Kind: "tool", ToolName: "patch", Title: "Patch internal/foo.go", ToolStatus: "done", Detail: plainUnifiedDiff, IsDiff: false, Collapsed: false, Finished: true},
				},
			},
		},
	})

	view := h.ViewText()
	// 1. Bridged exploration group collapses all 3 tools + bridged thinking into typed counts.
	if !strings.Contains(view, "▸ Explored 1 file, 1 search, 1 check · 60ms") {
		t.Fatalf("expected bridged exploration group header:\n%s", view)
	}
	if strings.Contains(view, "bridged thought") {
		t.Fatalf("bridged thinking inside collapsed group should be hidden:\n%s", view)
	}
	// 2. Collapsed tool shows Title primary + collapsed ⎿ summary.
	if !strings.Contains(view, "Edit internal/demo.go") || !strings.Contains(view, "+4") || !strings.Contains(view, "⎿ Updated handler signature") {
		t.Fatalf("expected title + diff stats + ⎿ summary:\n%s", view)
	}
	// 3. Auto-expanded failed tool honors !item.Collapsed and applies head(18)+tail(4) truncation.
	if !strings.Contains(view, "output line 01") || !strings.Contains(view, "… +8 more lines") || !strings.Contains(view, "output line 30") {
		t.Fatalf("expected auto-expanded head+tail truncated detail:\n%s", view)
	}
	// 4. OpenFile extracts path from unified diff Detail (`+++ b/internal/foo.go`) and Title fallback.
	if openHit, ok := findHitByID(h.HitMap(), "agent:open:t-sum"); ok {
		h.SendMouse(openHit.Rect.X, openHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
		h.SendMouse(openHit.Rect.X, openHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
		if len(ad.opened) == 0 || ad.opened[0] != "internal/foo.go:1" {
			t.Fatalf("expected extractToolFilePath to open internal/foo.go:1, got %v", ad.opened)
		}
	}
	if got := extractToolFilePath("Edit internal/demo.go +4 -2", "Updated", ""); got != "internal/demo.go" {
		t.Fatalf("extractToolFilePath(title) = %q, want internal/demo.go", got)
	}

	// 5. Expand exploration group -> clickable header stays visible at gStart, persists across snapshot!
	gHit, ok := findHitByID(h.HitMap(), "agent:toggle:group:e1")
	if !ok {
		t.Fatalf("missing group toggle hit target")
	}
	h.SendMouse(gHit.Rect.X+2, gHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(gHit.Rect.X+2, gHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	expView := h.ViewText()
	if !strings.Contains(expView, "▾ Explored 1 file, 1 search, 1 check") || !strings.Contains(expView, "Read internal/a.go") || !strings.Contains(expView, "Git status") {
		t.Fatalf("expected expanded exploration group with clickable header and members:\n%s", expView)
	}
	// Resending snapshot must preserve expanded "group:e1" state!
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-tool-parity",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-tool-parity",
			Revision: 2,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:         "pn-tool-parity",
				Revision:        2,
				IsNative:        true,
				ThinkingDisplay: "collapsed",
				Items:           m.items,
			},
		},
	})
	if !m.expandedItems["group:e1"] {
		t.Fatal("applySnapshot dropped expanded group:e1 key")
	}
	// Clicking expanded group header re-collapses it.
	gHit2, ok := findHitByID(h.HitMap(), "agent:toggle:group:e1")
	if !ok {
		t.Fatal("missing expanded group header hit target for re-collapse")
	}
	h.SendMouse(gHit2.Rect.X+2, gHit2.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(gHit2.Rect.X+2, gHit2.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if m.expandedItems["group:e1"] {
		t.Fatal("clicking expanded group header should re-collapse it")
	}

	// 6. Search indexes inline diff rows (detected via isUnifiedDiff even when IsDiff=false).
	m.openSearch()
	typeText(h, "newNeedle")
	if len(m.search.matches) == 0 {
		t.Fatalf("expected search to index inline diff content for newNeedle")
	}
	if dv := m.toolDiffs["t-diff"]; dv == nil || !dv.WrapLines {
		t.Fatalf("expected tool DiffView with WrapLines=true, got %+v", dv)
	}

	// 7. Filtered tool args suppress redundant content/path keys for diff tools.
	rows := formatToolArgsFiltered("write_file", `{"path":"a.go","content":"big","mode":"0644"}`, true, 60, theme.DarkTheme())
	joined := ""
	for _, r := range rows {
		joined += r.plain + "\n"
	}
	if strings.Contains(joined, "big") || !strings.Contains(joined, "0644") {
		t.Fatalf("expected redundant write_file path/content suppressed while keeping mode: %q", joined)
	}
}

func TestParityEscAbortDraftRestoreNonNativeAndFocusQueue(t *testing.T) {
	base := &fakeAgentPort{}
	adv := &fakeAdvAgentPort{fakeAgentPort: base}
	parity := &fakeParityAgentPort{fakeAdvAgentPort: adv, draftToTake: "restored from backend"}
	m := New("pn-p0", 7, parity, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 96, 24, false)

	// 1. Prepend draft on snapshot + TakeDraft clears backend draft.
	m.composer.SetValue("typed locally")
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-p0",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-p0",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-p0",
				Revision: 1,
				IsNative: true,
				Draft:    "restored from backend",
			},
		},
	})
	h.DrainCmds(context.Background())
	if got := m.composer.FullText(); got != "restored from backend\ntyped locally" {
		t.Fatalf("expected backend draft prepended, got %q", got)
	}
	parity.parityMu.Lock()
	if parity.takeDraftCalls != 1 {
		t.Fatalf("expected 1 TakeDraft call, got %d", parity.takeDraftCalls)
	}
	parity.parityMu.Unlock()

	// 2. Native active turn: Enter queues via QueuePromptWithFocus preserving FocusPaths!
	m.composer.Clear()
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-p0",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-p0",
			Revision: 2,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "running", TurnActive: true},
		},
	})
	m.composer.AddAttachment("internal/a.go")
	typeText(h, "check @internal/a.go")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	parity.parityMu.Lock()
	if len(parity.queuedWithFocus) != 1 || len(parity.queuedWithFocus[0].focusPaths) != 1 || parity.queuedWithFocus[0].focusPaths[0] != "internal/a.go" {
		t.Fatalf("expected QueuePromptWithFocus with FocusPaths=[internal/a.go], got %+v", parity.queuedWithFocus)
	}
	parity.parityMu.Unlock()

	// 3. /sessions and /compact guarded during turnActive (composer draft kept!).
	typeText(h, "/compact")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.composer.FullText() != "/compact" {
		t.Fatalf("rejected /compact during active turn should not clear composer, got %q", m.composer.FullText())
	}
	m.composer.Clear()

	// 4. Esc while TurnActive cancels active turn (both composer and transcript browse).
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	base.mu.Lock()
	if len(base.canceled) != 1 {
		t.Fatalf("expected Esc in composer during TurnActive to call CancelAgent, got %+v", base.canceled)
	}
	base.mu.Unlock()

	// Start another active turn, enter browse mode, and verify Esc cancels there too.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-p0",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-p0",
			Revision: 3,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "running", TurnActive: true},
		},
	})
	m.composerFocused = false
	m.composer.Focused = false
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	base.mu.Lock()
	if len(base.canceled) != 2 {
		t.Fatalf("expected Esc in browse mode during TurnActive to call CancelAgent, got %+v", base.canceled)
	}
	base.mu.Unlock()
	m.composerFocused = true
	m.composer.Focused = true

	// 5. Failed send restores draft + attachments!
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-p0",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-p0",
			Revision: 4,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{State: "idle", TurnActive: false},
		},
	})
	base.mu.Lock()
	base.actionErr = errors.New("backend down")
	base.mu.Unlock()
	m.composer.AddAttachment("keep.go")
	typeText(h, "important prompt")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	if m.composer.FullText() != "important prompt" || len(m.composer.Attachments) != 1 {
		t.Fatalf("failed SendPrompt should restore draft & attachments: text=%q atts=%v", m.composer.FullText(), m.composer.Attachments)
	}
	base.mu.Lock()
	base.actionErr = nil
	base.mu.Unlock()

	// 6. Non-native active turn sends directly via SendPrompt (not QueuePrompt) and hides Effort footer.
	m.composer.Clear()
	m.composer.ClearAttachments()
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-p0",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-p0",
			Revision: 5,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:         "pn-p0",
				Revision:        5,
				IsNative:        false,
				TurnActive:      true,
				ReasoningEffort: "high",
			},
		},
	})
	footerView := h.ViewText()
	if strings.Contains(footerView, "Effort: high") || strings.Contains(footerView, "Select model") {
		t.Fatalf("non-native agent should hide native Effort/Select model chips:\n%s", footerView)
	}
	typeText(h, "direct to cli")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	adv.advMu.Lock()
	if len(adv.sentReqs) == 0 || adv.sentReqs[len(adv.sentReqs)-1].Prompt != "direct to cli" {
		t.Fatalf("non-native active-turn Enter should call SendPrompt, got %+v", adv.sentReqs)
	}
	adv.advMu.Unlock()
}

func TestParityBrowseNavYankResumeLatestVerifyThinkingAndPlan(t *testing.T) {
	base := &fakeAgentPort{
		sessions: []appport.AgentSessionSummary{
			{ID: "s-cur", Title: "Current work", Model: "claude", MessageCount: 4},
			{ID: "s-old", Title: "Earlier work", Model: "gpt", MessageCount: 2},
		},
		rewindPts: []appport.RewindPointInfo{
			{ID: "rw1", CheckpointID: "cp1", Prompt: "restore me", FilesCount: 2, Files: []string{"a.go", "b.go"}},
		},
	}
	adv := &fakeAdvAgentPort{fakeAgentPort: base}
	parity := &fakeParityAgentPort{fakeAdvAgentPort: adv}
	eco := &fakeEcoConfigPort{
		fakeAgentCfgPort: &fakeAgentCfgPort{
			eco: appport.EcosystemSnapshot{
				AutoVerify:     "always",
				ShowToolArgs:   true,
				ShowTimestamps: true,
				ShowTokenSpeed: true,
				ExternalHarnesses: []appport.EcosystemExternalHarnessInfo{
					{ID: "codex", Name: "Codex CLI", Detected: true, Hooked: false},
				},
			},
		},
	}
	m := New("pn-nav", 1, parity, &fakeApprovalPort{}, &fakeFilesPort{})
	m.SetConfigPort(eco)
	h, ad := newHarness(m, 96, 22, false)
	var hostActions []pane.HostAction
	ad.ctx.HostAction = func(act pane.HostAction) {
		hostActions = append(hostActions, act)
	}

	// 1. Welcome screen shows ^B W (not Alt+N) and launches unhooked detected CLI.
	h.DrainCmds(context.Background())
	welcomeView := h.ViewText()
	if strings.Contains(welcomeView, "Alt+N") || !strings.Contains(welcomeView, "^B W") {
		t.Fatalf("expected Welcome hint ^B W without stale Alt+N:\n%s", welcomeView)
	}
	m.activateWelcomeRow(welcomeRow{id: "codex", label: "Codex CLI", hooked: false}, ad.ctx)
	if len(hostActions) == 0 || hostActions[len(hostActions)-1].Kind != "launch_cli" || hostActions[len(hostActions)-1].Target != "codex" {
		t.Fatalf("expected unhooked detected CLI to emit launch_cli, got %+v", hostActions)
	}

	// 2. Load snapshot with assistant replies + multiple code blocks + error banner + completed plan.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-nav",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-nav",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:   "pn-nav",
				Revision:  1,
				IsNative:  true,
				SessionID: "s-cur",
				LastError: "rate limit exceeded",
				Plan: []appport.PlanEntryInfo{
					{Content: "Done step 1", Status: "completed"},
					{Content: "Done step 2", Status: "completed"},
				},
				Items: []appport.TranscriptItem{
					{ID: "u1", Kind: "user", Text: "first question", Finished: true},
					{ID: "a1", Kind: "assistant", Text: "Reply one\n```go\nfirstCode()\n```\n\n```sh\nsecondCode\n```", Finished: true},
					{ID: "th1", Kind: "thinking", Text: "deep thought", Collapsed: true, Finished: true},
					{ID: "a2", Kind: "assistant", Text: "Reply two final", Finished: true},
				},
			},
		},
	})
	view := h.ViewText()
	if !strings.Contains(view, "rate limit exceeded") {
		t.Fatalf("expected LastError banner visible:\n%s", view)
	}
	if strings.Contains(view, "Done step 1") {
		t.Fatalf("all-completed plan should auto-collapse:\n%s", view)
	}

	// 3. Browse mode: { / } cycle replies & code blocks, y copies selected target, Y copies latest code block.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, '{', tcell.ModNone) // latest target = msg:a2
	if m.selectedTarget != "msg:a2" {
		t.Fatalf("first '{' target = %q, want msg:a2", m.selectedTarget)
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	if len(ad.copied) == 0 || ad.copied[len(ad.copied)-1] != "Reply two final" {
		t.Fatalf("expected 'y' to copy selected msg:a2, got %v", ad.copied)
	}
	h.SendKey(tcell.KeyRune, '{', tcell.ModNone) // previous target = code:a1:1
	if m.selectedTarget != "code:a1:1" {
		t.Fatalf("second '{' target = %q, want code:a1:1", m.selectedTarget)
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	if ad.copied[len(ad.copied)-1] != "secondCode" {
		t.Fatalf("expected 'y' on code:a1:1 to copy secondCode, got %v", ad.copied)
	}
	h.SendKey(tcell.KeyRune, 'i', tcell.ModNone) // back to composer

	// 4. /resume latest does NOT open stuck modal; /verify persists via MutateEcosystem & marks active policy.
	typeText(h, "/resume latest")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	if m.activePicker != pickerNone {
		t.Fatalf("/resume latest left picker open: %v", m.activePicker)
	}
	base.mu.Lock()
	if len(base.resumed) != 1 || base.resumed[0] != "s-cur" {
		t.Fatalf("/resume latest resumed = %v, want [s-cur]", base.resumed)
	}
	base.mu.Unlock()

	typeText(h, "/verify off")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	eco.mu.Lock()
	foundVerifyMut := false
	for _, mut := range eco.mutations {
		if mut.Op == "set_agent_pref" && mut.Key == "auto_verify" && mut.Value == "off" {
			foundVerifyMut = true
		}
	}
	eco.mu.Unlock()
	if !foundVerifyMut || m.depth.autoVerify != "off" {
		t.Fatalf("expected /verify off to persist via MutateEcosystem, autoVerify=%q", m.depth.autoVerify)
	}

	// 5. /thinking alias ("expand") calls live SetThinkingDisplay + FocusActionMsg hooks work.
	typeText(h, "/thinking expand")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	parity.parityMu.Lock()
	if len(parity.thinkingDisplays) != 1 || parity.thinkingDisplays[0] != "expanded" {
		t.Fatalf("expected SetThinkingDisplay(expanded), got %v", parity.thinkingDisplays)
	}
	parity.parityMu.Unlock()

	h.Send(pane.FocusActionMsg{Action: "toggle_thinking"})
	h.DrainCmds(context.Background())
	parity.parityMu.Lock()
	if parity.toggleLatestCalled != 1 {
		t.Fatalf("expected FocusActionMsg toggle_thinking to call ToggleLatestThinking, got %d", parity.toggleLatestCalled)
	}
	parity.parityMu.Unlock()

	h.Send(pane.FocusActionMsg{Action: "open_agent_config:models"})
	if !m.cfgOverlay.open || m.cfgOverlay.tab != agentCfgModels {
		t.Fatalf("expected open_agent_config:models to open Agent Config Models tab: open=%v tab=%v", m.cfgOverlay.open, m.cfgOverlay.tab)
	}
	if !m.ClaimsCtrlP() {
		t.Fatal("expected ClaimsCtrlP=true while Agent Config overlay is open")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ClaimsCtrlP() {
		t.Fatal("expected ClaimsCtrlP=false in normal idle composer state")
	}
	if vp := m.SelectionViewport(); vp.W <= 0 || vp.H <= 0 || vp.H >= 22 {
		t.Fatalf("expected SelectionViewport clipped to transcript above composer/footer, got %+v", vp)
	}

	// 6. config.* event refreshes UI prefs even when len(m.items) > 0.
	eco.mu.Lock()
	beforeLoads := eco.loadHits
	eco.eco.ShowToolArgs = false
	eco.mu.Unlock()
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "config.updated"}})
	h.DrainCmds(context.Background())
	eco.mu.Lock()
	afterLoads := eco.loadHits
	eco.mu.Unlock()
	if afterLoads <= beforeLoads || m.showToolArgs {
		t.Fatalf("expected config.* event to reload UI prefs with non-empty items: loads %d->%d showToolArgs=%v", beforeLoads, afterLoads, m.showToolArgs)
	}

	// 7. Double-Esc rewind works even with non-empty draft when idle!
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	typeText(h, "unsent draft")
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	now = now.Add(150 * time.Millisecond)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(context.Background())
	if m.activePicker != pickerRewind {
		t.Fatalf("expected double-Esc with draft to open rewind picker, got %v", m.activePicker)
	}
	// Rewind item detail shows modified file names.
	if !strings.Contains(h.ViewText(), "a.go, b.go") {
		t.Fatalf("expected rewind picker detail to show modified files:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
}

func TestParityPopupsHistoryAttachmentsAndFormValidation(t *testing.T) {
	wsDir := t.TempDir()
	// Create a valid PNG file, a directory, and a regular text file with space in name.
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	imgPath := filepath.Join(wsDir, "shot.png")
	_ = os.WriteFile(imgPath, pngBytes, 0o600)
	subDir := filepath.Join(wsDir, "subdir")
	_ = os.MkdirAll(subDir, 0o755)
	spacedFile := filepath.Join(wsDir, "my notes.md")
	_ = os.WriteFile(spacedFile, []byte("hello"), 0o600)

	// Seed history file with both wsRoot-keyed and other-workspace entries.
	histFile := filepath.Join(wsDir, "history.jsonl")
	type histRec struct {
		Workspace string `json:"workspace"`
		Text      string `json:"text"`
		Timestamp string `json:"timestamp"`
	}
	var hb strings.Builder
	for _, r := range []histRec{
		{Workspace: "other-ws", Text: "shared query from other", Timestamp: "2026-12-27T01:00:00Z"},
		{Workspace: wsDir, Text: "shared query from current", Timestamp: "2026-12-27T01:01:00Z"},
	} {
		raw, _ := json.Marshal(r)
		hb.Write(raw)
		hb.WriteByte('\n')
	}
	_ = os.WriteFile(histFile, []byte(hb.String()), 0o600)

	files := &fakeFilesPort{
		entries: []appport.FilesTreeEntry{
			{Path: filepath.Join(wsDir, "a_first.go"), RelPath: "a_first.go", Name: "a_first.go"},
			{Path: filepath.Join(wsDir, "z_mru.go"), RelPath: "z_mru.go", Name: "z_mru.go"},
		},
	}
	m := New("pn-pop", 1, &fakeAgentPort{}, &fakeApprovalPort{}, files)
	m.SetHistoryPath(histFile)
	m.SetHistoryScope("ws-uid-1")
	m.SetWorkspaceRoot(wsDir)
	h, _ := newHarness(m, 96, 24, false)
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-pop",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-pop",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn-pop", Revision: 1, IsNative: true},
		},
	})

	// 1. History loaded via wsRoot match even though scopeKey is ws-uid-1; Ctrl+R ranks current workspace first & Tab accepts.
	h.SendKey(tcell.KeyUp, 0, tcell.ModNone)
	if m.composer.FullText() != "shared query from current" {
		t.Fatalf("expected wsRoot history entry loaded via Up, got %q", m.composer.FullText())
	}
	m.composer.Clear()
	h.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	if m.activePicker != pickerHistory {
		t.Fatalf("expected Ctrl+R to open pickerHistory")
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	if m.activePicker != pickerNone || m.composer.FullText() != "shared query from current" {
		t.Fatalf("expected Tab in pickerHistory to accept top same-WS match, got %q", m.composer.FullText())
	}

	// 2. Slash popup accepts partial prefix on Enter and suppresses exact single match.
	m.composer.Clear()
	typeText(h, "/comp")
	if !m.slashPopup.open {
		t.Fatal("expected slash popup open for /comp")
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.HasPrefix(m.composer.FullText(), "/compact") {
		t.Fatalf("expected Enter on /comp to accept /compact, got %q", m.composer.FullText())
	}
	m.composer.SetValue("/compact")
	m.syncComposerTriggers()
	if m.slashPopup.open {
		t.Fatal("exact single match /compact should suppress slash popup")
	}

	// 3. @file autocomplete passes Flat=true to ListFilesTree, boosts MRU files, and suppresses exact single match.
	m.composer.Clear()
	m.recordLocalMRUFile("z_mru.go")
	typeText(h, "@.go")
	h.DrainCmds(context.Background())
	files.mu.Lock()
	if len(files.requests) == 0 || !files.requests[len(files.requests)-1].Flat {
		files.mu.Unlock()
		t.Fatalf("expected @file listFilesTreeCmd to pass Flat=true, got %+v", files.requests)
	}
	files.mu.Unlock()
	if !m.atPopup.open || len(m.atPopup.entries) < 2 || m.atPopup.entries[0].RelPath != "z_mru.go" {
		t.Fatalf("expected MRU z_mru.go ranked first, got %+v", m.atPopup.entries)
	}

	// 3b. Bare FocusActionMsg "open_agent_config" (without :tab) opens Agent Config Providers tab.
	h.Send(pane.FocusActionMsg{Action: "open_agent_config"})
	if !m.cfgOverlay.open || m.cfgOverlay.tab != agentCfgProviders {
		t.Fatalf("expected bare open_agent_config to open Providers tab: open=%v tab=%v", m.cfgOverlay.open, m.cfgOverlay.tab)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4. Drag-drop: ignores directories, quotes workspace-relative path with space, enforces 4-image cap.
	m.composer.Clear()
	m.composer.ClearAttachments()
	h.Send(runtime.PasteMsg{Text: subDir})
	if len(m.composer.Attachments) != 0 {
		t.Fatalf("dropping directory must not attach: %v", m.composer.Attachments)
	}
	m.composer.Clear()
	h.Send(runtime.PasteMsg{Text: spacedFile})
	if !strings.Contains(m.composer.FullText(), `@"my notes.md"`) {
		t.Fatalf("expected workspace-relative quoted @path for spaced file, got %q", m.composer.FullText())
	}
	m.composer.Clear()
	for i := 0; i < 5; i++ {
		h.Send(runtime.PasteMsg{Text: imgPath})
	}
	if len(m.depth.pendingImages) != maxComposerImages {
		t.Fatalf("expected 4-image cap, got %d", len(m.depth.pendingImages))
	}

	// 5. /goal form validates invalid max_iters without closing modal.
	m.composer.Clear()
	m.openGoalForm()
	m.depth.formModal.SetFieldValue("objective", "Ship parity")
	m.depth.formModal.SetFieldValue("max_iters", "not-a-number")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.depth.formModal == nil || m.depth.formModal.Error == "" {
		t.Fatalf("expected invalid /goal max_iters to keep form open with error")
	}
}

func TestVerifierAgentCopyTargetsAtQuotedRangeAndEcoDepthSync(t *testing.T) {
	// 1. copyBlockTargets deduplicates multi-line fenced code blocks so '{'/'}' never gets stuck.
	m := New("pn-copy-cycle", 1, &fakeAgentPort{}, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 96, 26, false)
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-copy-cycle",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-copy-cycle",
			Revision: 1,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:  "pn-copy-cycle",
				Revision: 1,
				AgentID:  "dodo",
				Items: []appport.TranscriptItem{
					{
						ID:       "a1",
						Kind:     "assistant",
						Finished: true,
						Text:     "First reply:\n```go\nfunc one() {}\nfunc two() {}\nfunc three() {}\n```\n",
					},
					{
						ID:       "a2",
						Kind:     "assistant",
						Finished: true,
						Text:     "Second reply without code.",
					},
				},
			},
		},
	})
	h.Draw()

	targets := m.copyBlockTargets()
	if len(targets) != 3 {
		t.Fatalf("expected 3 unique copy targets (msg:a1, code:a1:0, msg:a2), got %+v", targets)
	}
	if targets[0].targetID != "msg:a1" || targets[1].targetID != "code:a1:0" || targets[2].targetID != "msg:a2" {
		t.Fatalf("unexpected target order: %+v", targets)
	}

	// Switch to browse mode and cycle { / } across the multi-line code block without looping.
	m.composerFocused = false
	m.composer.Focused = false
	m.selectedTarget = "msg:a1"
	h.SendKey(tcell.KeyRune, '}', tcell.ModNone)
	if m.selectedTarget != "code:a1:0" {
		t.Fatalf("first '}' = %q, want code:a1:0", m.selectedTarget)
	}
	h.SendKey(tcell.KeyRune, '}', tcell.ModNone)
	if m.selectedTarget != "msg:a2" {
		t.Fatalf("second '}' stuck on multi-line code block: got %q, want msg:a2", m.selectedTarget)
	}
	h.SendKey(tcell.KeyRune, '{', tcell.ModNone)
	if m.selectedTarget != "code:a1:0" {
		t.Fatalf("'{' = %q, want code:a1:0", m.selectedTarget)
	}

	// 2. extractInlineAtPaths preserves :L10-L20 and :L5 suffixes on quoted paths with spaces.
	got := extractInlineAtPaths(`Inspect @"dir name/file.go":L10-L20, @"other dir/a.go":L5 and @"spaced dir/b.go": please`)
	want := []string{"dir name/file.go:L10-L20", "other dir/a.go:L5", "spaced dir/b.go"}
	if len(got) != len(want) {
		t.Fatalf("extractInlineAtPaths = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("extractInlineAtPaths[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	// 3. agentCfgEcoLoadedMsg immediately syncs autoVerify, goalMaxIters, and loopMaxIters.
	h.Send(agentCfgEcoLoadedMsg{
		op: "save",
		eco: appport.EcosystemSnapshot{
			AutoVerify:          "always",
			GoalMaxIterations:   14,
			LoopDefaultMaxIters: 9,
		},
	})
	if m.depth.autoVerify != "always" || m.depth.goalMaxIters != 14 || m.depth.loopMaxIters != 9 {
		t.Fatalf("expected agentCfgEcoLoadedMsg to sync depth prefs, got autoVerify=%q goal=%d loop=%d",
			m.depth.autoVerify, m.depth.goalMaxIters, m.depth.loopMaxIters)
	}
}

func TestDraftRecoveryUsesAtomicTakeResult(t *testing.T) {
	p := &fakeParityAgentPort{fakeAdvAgentPort: &fakeAdvAgentPort{fakeAgentPort: &fakeAgentPort{}}, draftToTake: "first"}
	m := New("pn", 1, p, &fakeApprovalPort{}, &fakeFilesPort{})
	h, _ := newHarness(m, 96, 24, false)
	m.composer.SetValue("local")
	h.Send(store.AgentStreamMsg{PaneUID: "pn", Event: appport.AgentStreamEvent{PaneUID: "pn", Revision: 1, Kind: "snapshot", Snapshot: &appport.AgentTranscriptSnapshot{PaneUID: "pn", Revision: 1, IsNative: true, Draft: "first"}}})
	p.draftToTake = "first\nsecond"
	h.DrainCmds(context.Background())
	if got := m.composer.FullText(); got != "first\nsecond\nlocal" || p.draftToTake != "" || p.takeDraftCalls != 1 {
		t.Fatalf("backend cleared, composer contains %q", got)
	}
}
