package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type fakeAdvAgentPort struct {
	*fakeAgentPort

	advMu          sync.Mutex
	sentReqs       []appport.PromptRequest
	runModeReqs    []appport.AgentRunModeRequest
	rewindOptReqs  []appport.RewindOptionsRequest
	verifyPolicies []string
	switchedTo     []string
	reconnectedMCP []string
	slashCmds      []appport.SlashCommandInfo
	searchHits     []appport.AgentSessionSearchHit
	mcpServers     []appport.MCPServerStatusInfo
}

func (f *fakeAdvAgentPort) SendPrompt(ctx context.Context, req appport.PromptRequest) error {
	f.advMu.Lock()
	f.sentReqs = append(f.sentReqs, req)
	f.advMu.Unlock()
	return f.fakeAgentPort.SendPrompt(ctx, req)
}

func (f *fakeAdvAgentPort) SetAgentEffort(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeAdvAgentPort) SetAgentVerify(_ context.Context, _, policy string) (appport.AgentActionResult, error) {
	f.advMu.Lock()
	f.verifyPolicies = append(f.verifyPolicies, policy)
	f.advMu.Unlock()
	return appport.AgentActionResult{OK: true, Message: "verify " + policy}, nil
}
func (f *fakeAdvAgentPort) SwitchAgentBackend(_ context.Context, _, id string) (appport.AgentActionResult, error) {
	f.advMu.Lock()
	f.switchedTo = append(f.switchedTo, id)
	f.advMu.Unlock()
	return appport.AgentActionResult{OK: true, AgentID: id}, nil
}
func (f *fakeAdvAgentPort) AgentRunMode(_ context.Context, req appport.AgentRunModeRequest) (appport.AgentActionResult, error) {
	f.advMu.Lock()
	f.runModeReqs = append(f.runModeReqs, req)
	f.advMu.Unlock()
	return appport.AgentActionResult{OK: true, Message: req.Kind + " " + req.Action}, nil
}
func (f *fakeAdvAgentPort) RewindAgentWithOptions(_ context.Context, req appport.RewindOptionsRequest) (appport.AgentActionResult, error) {
	f.advMu.Lock()
	f.rewindOptReqs = append(f.rewindOptReqs, req)
	f.advMu.Unlock()
	return appport.AgentActionResult{OK: true, Message: "rewound " + req.CheckpointID}, nil
}
func (f *fakeAdvAgentPort) SearchAgentSessions(context.Context, string, string, bool, int) ([]appport.AgentSessionSearchHit, error) {
	f.advMu.Lock()
	defer f.advMu.Unlock()
	return append([]appport.AgentSessionSearchHit(nil), f.searchHits...), nil
}
func (f *fakeAdvAgentPort) ListSlashCommands(context.Context, string) ([]appport.SlashCommandInfo, error) {
	f.advMu.Lock()
	defer f.advMu.Unlock()
	return append([]appport.SlashCommandInfo(nil), f.slashCmds...), nil
}
func (f *fakeAdvAgentPort) MCPStatus(context.Context, string) ([]appport.MCPServerStatusInfo, error) {
	f.advMu.Lock()
	defer f.advMu.Unlock()
	return append([]appport.MCPServerStatusInfo(nil), f.mcpServers...), nil
}
func (f *fakeAdvAgentPort) ReconnectMCPServer(_ context.Context, _, srv string) (appport.AgentActionResult, error) {
	f.advMu.Lock()
	f.reconnectedMCP = append(f.reconnectedMCP, srv)
	f.advMu.Unlock()
	return appport.AgentActionResult{OK: true, Message: "reconnected " + srv}, nil
}

func TestWaveC2PlanGoalLoopAttachmentsHistorySearchMCPAndRewind(t *testing.T) {
	base := &fakeAgentPort{
		rewindPts: []appport.RewindPointInfo{
			{ID: "rw-1", CheckpointID: "chk-1", Prompt: "Fix auth bug", FilesCount: 2, Files: []string{"auth.go", "main.go"}},
		},
	}
	adv := &fakeAdvAgentPort{
		fakeAgentPort: base,
		slashCmds: []appport.SlashCommandInfo{
			{Name: "/custom-skill", Description: "Run custom workspace skill"},
		},
		searchHits: []appport.AgentSessionSearchHit{
			{SessionID: "sess-hit-1", Title: "Auth migration", Snippet: "updated oauth callback"},
		},
		mcpServers: []appport.MCPServerStatusInfo{
			{Name: "github", Transport: "stdio", Status: "connected", ToolCount: 12},
		},
	}
	tmpDir := t.TempDir()
	histFile := filepath.Join(tmpDir, "history.jsonl")

	m := New("pn-c2", 1, adv, &fakeApprovalPort{}, &fakeFilesPort{})
	m.SetHistoryPath(histFile)
	m.SetClipboardImageReader(func() ([]byte, string, error) {
		return []byte{0x89, 0x50, 0x4e, 0x47}, "image/png", nil
	})
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }

	h, _ := newHarness(m, 110, 32, false)
	ctx := context.Background()

	// 1. Stream snapshot carrying Plan, Goal, Exploratory Tools, Thinking, and Draft.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn-c2",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn-c2",
			Revision: 10,
			Kind:     "snapshot",
			Snapshot: &appport.AgentTranscriptSnapshot{
				PaneUID:         "pn-c2",
				Revision:        10,
				Model:           "claude-sonnet",
				ThinkingDisplay: "collapsed",
				Draft:           "restored draft",
				Plan: []appport.PlanEntryInfo{
					{Content: "Audit backend", Status: "completed"},
					{Content: "Wire UI", Status: "in_progress"},
				},
				Goal: &appport.GoalModeInfo{
					Objective:     "All tests green",
					Status:        "running",
					Iteration:     2,
					MaxIterations: 6,
					Active:        true,
				},
				Items: []appport.TranscriptItem{
					{ID: "th1", Kind: "thinking", Text: "deep thought", DurationMs: 420, Finished: true},
					{ID: "t1", Kind: "tool", ToolName: "read_file", ToolStatus: "done", Summary: "a.go", DurationMs: 50, Finished: true},
					{ID: "t2", Kind: "tool", ToolName: "grep", ToolStatus: "done", Summary: "foo", DurationMs: 70, Finished: true},
				},
			},
		},
	})
	h.Draw()
	view := h.ViewText()
	for _, want := range []string{"Plan 1/2", "Audit backend", "Wire UI", "GOAL [running 2/6]", "Explored 1 file, 1 search", "120ms", "restored draft"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected C2 snapshot view to contain %q:\n%s", want, view)
		}
	}

	// Incomplete plan auto-expands; Ctrl+T collapses and re-expands it.
	h.SendKey(tcell.KeyCtrlT, 0, tcell.ModCtrl)
	h.Draw()
	if strings.Contains(h.ViewText(), "Audit backend") {
		t.Fatalf("expected collapsed Plan steps after first Ctrl+T:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlT, 0, tcell.ModCtrl)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Audit backend") {
		t.Fatalf("expected expanded Plan steps after second Ctrl+T:\n%s", h.ViewText())
	}
	// Ctrl+O toggles latest thinking block expanded/collapsed.
	h.SendKey(tcell.KeyCtrlO, 0, tcell.ModCtrl) // collapsed -> expanded
	h.Draw()
	if !strings.Contains(h.ViewText(), "▾ Thinking") {
		t.Fatalf("expected expanded thinking card after Ctrl+O:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlO, 0, tcell.ModCtrl) // expanded -> collapsed
	h.Draw()
	if !strings.Contains(h.ViewText(), "▸ Thinking") {
		t.Fatalf("expected collapsed thinking card after second Ctrl+O:\n%s", h.ViewText())
	}

	// 2. Composer Undo / Redo (Ctrl+Z / Ctrl+Y) + long single-line paste folding.
	m.composer.Clear()
	typeText(h, "hello")
	h.SendKey(tcell.KeyCtrlZ, 0, tcell.ModCtrl)
	if m.composer.FullText() == "hello" {
		t.Fatalf("expected Ctrl+Z to undo last edit")
	}
	h.SendKey(tcell.KeyCtrlY, 0, tcell.ModCtrl)
	if m.composer.FullText() != "hello" {
		t.Fatalf("expected Ctrl+Y to redo edit, got %q", m.composer.FullText())
	}
	m.composer.Clear()
	longOneLine := strings.Repeat("a", 450)
	h.Send(runtime.PasteMsg{Text: longOneLine})
	if !strings.Contains(m.composer.DisplayText(), "[Pasted 450 chars]") {
		t.Fatalf("expected single-line 450-char paste to fold, got %q", m.composer.DisplayText())
	}

	// 3. Clipboard image paste (Ctrl+V) + prompt submission + history persistence.
	m.composer.Clear()
	h.SendKey(tcell.KeyCtrlV, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	typeText(h, "describe this screenshot")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	adv.advMu.Lock()
	if len(adv.sentReqs) != 1 || len(adv.sentReqs[0].Attachments) != 1 || adv.sentReqs[0].Attachments[0].MimeType != "image/png" {
		t.Fatalf("expected PromptRequest with 1 PNG attachment, got %+v", adv.sentReqs)
	}
	adv.advMu.Unlock()
	histBytes, err := os.ReadFile(histFile)
	if err != nil || !strings.Contains(string(histBytes), "describe this screenshot") {
		t.Fatalf("expected persisted history.jsonl to contain submitted prompt, err=%v data=%q", err, string(histBytes))
	}

	// 4. Ctrl+R reverse fuzzy search history.
	h.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Prompt History") || !strings.Contains(h.ViewText(), "describe this screenshot") {
		t.Fatalf("expected Ctrl+R history picker:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.composer.FullText() != "describe this screenshot" {
		t.Fatalf("expected Ctrl+R Enter to populate composer, got %q", m.composer.FullText())
	}
	m.composer.Clear()

	// 5. Dynamic slash commands merge on '/' trigger.
	typeText(h, "/custom")
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "/custom-skill") {
		t.Fatalf("expected dynamic slash command '/custom-skill' in popup:\n%s", h.ViewText())
	}
	m.composer.Clear()
	m.closeComposerPopups()

	// 6. /goal, /loop, /search, /mcp slash commands.
	typeText(h, "/goal Ship Wave C")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	typeText(h, "/loop 5m Watch CI")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	adv.advMu.Lock()
	if len(adv.runModeReqs) != 2 || adv.runModeReqs[0].Kind != "goal" || adv.runModeReqs[1].Kind != "loop" || adv.runModeReqs[1].Interval != "5m" {
		t.Fatalf("unexpected runModeReqs: %+v", adv.runModeReqs)
	}
	adv.advMu.Unlock()

	// /search opens cross-session search picker and selects hit.
	typeText(h, "/search oauth")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Auth migration") {
		t.Fatalf("expected /search session hit 'Auth migration':\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	base.mu.Lock()
	if len(base.resumed) != 1 || base.resumed[0] != "sess-hit-1" {
		t.Fatalf("expected selecting /search hit to resume sess-hit-1, got %+v", base.resumed)
	}
	base.mu.Unlock()

	// /mcp opens MCP modal and 'r' reconnects github.
	typeText(h, "/mcp")
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "github") {
		t.Fatalf("expected /mcp modal to display 'github':\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	adv.advMu.Lock()
	if len(adv.reconnectedMCP) != 1 || adv.reconnectedMCP[0] != "github" {
		t.Fatalf("expected MCP reconnect for github, got %+v", adv.reconnectedMCP)
	}
	adv.advMu.Unlock()

	// 7. Double-Esc opens Rewind picker -> selecting checkpoint with FilesCount>0 opens
	// two-mode ConfirmModal ("Code + Conversation" vs "Conversation Only") and restores prompt!
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	now = now.Add(200 * time.Millisecond)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Rewind Checkpoint") {
		t.Fatalf("expected double-Esc to open Rewind Checkpoint picker:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Code + Conversation") || !strings.Contains(h.ViewText(), "Conversation Only") {
		t.Fatalf("expected Rewind two-mode confirm dialog:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'c', tcell.ModNone) // Conversation Only
	h.DrainCmds(ctx)
	adv.advMu.Lock()
	if len(adv.rewindOptReqs) != 1 || adv.rewindOptReqs[0].CheckpointID != "chk-1" || adv.rewindOptReqs[0].RestoreFiles {
		t.Fatalf("expected RewindAgentWithOptions(chk-1, restoreFiles=false), got %+v", adv.rewindOptReqs)
	}
	adv.advMu.Unlock()
	if m.composer.FullText() != "Fix auth bug" {
		t.Fatalf("expected Rewind to restore original prompt 'Fix auth bug', got %q", m.composer.FullText())
	}
}

func TestHistoryIsolatedAcrossDaemonsWithSameWorkspaceID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	open := func(uid string) *Model {
		m := New("pane", 1, nil, nil, nil)
		m.SetHistoryScope(uid)
		m.SetHistoryPath(path)
		return m
	}
	open("ws_a").persistPromptHistory("only A")
	if got := open("ws_b").composer.HistoryEntries(); len(got) != 0 {
		t.Fatalf("unexpected history from another workspace: %v", got)
	}
	open("ws_b").persistPromptHistory("only B")
	if got := open("ws_a").composer.HistoryEntries(); len(got) != 1 || got[0] != "only A" {
		t.Fatalf("workspace A history: %v", got)
	}
}
