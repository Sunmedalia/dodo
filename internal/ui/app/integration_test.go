package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/panes/agent"
	"dodo/internal/ui/panes/config"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/panes/inbox"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/panes/terminal"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type integratedPorts struct {
	mu sync.Mutex

	agentSnap     appport.AgentTranscriptSnapshot
	filesTree     appport.FilesTreeResult
	filePreviews  map[string]appport.FilePreviewResult
	reviewSnap    appport.ReviewSnapshot
	termTabs      []appport.TerminalTabInfo
	termResizes   [][2]int
	termSentKeys  []appport.TerminalSendRequest
	termMouseReqs []appport.TerminalMouseRequest
}

func (p *integratedPorts) AgentSnapshot(context.Context, string) (appport.AgentTranscriptSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agentSnap, nil
}
func (p *integratedPorts) SendPrompt(context.Context, appport.PromptRequest) error { return nil }
func (p *integratedPorts) QueuePrompt(context.Context, string, string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) CancelAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) ClearAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) CompactAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) SetAgentMode(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) SetAgentModel(context.Context, string, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) ListRewindPoints(context.Context, string) ([]appport.RewindPointInfo, error) {
	return nil, nil
}
func (p *integratedPorts) RewindAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) ListAgentSessions(context.Context, string) ([]appport.AgentSessionSummary, error) {
	return nil, nil
}
func (p *integratedPorts) ResumeAgentSession(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (p *integratedPorts) AgentCapabilities(context.Context, string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{}, nil
}

func (p *integratedPorts) ListFilesTree(context.Context, appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.filesTree, nil
}
func (p *integratedPorts) ReadFilePreview(_ context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prev, ok := p.filePreviews[req.Path]; ok {
		return prev, nil
	}
	return appport.FilePreviewResult{
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		RelPath:     req.Path,
		Lines:       []string{"package main", "", "func main() {}"},
		TotalLines:  3,
	}, nil
}
func (p *integratedPorts) SearchFiles(context.Context, appport.FileSearchRequest) (appport.FileSearchResult, error) {
	return appport.FileSearchResult{}, nil
}

func (p *integratedPorts) ListReviewFiles(context.Context, int) (appport.ReviewSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reviewSnap, nil
}
func (p *integratedPorts) DecideReviewFile(context.Context, appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	return appport.ReviewDecisionResult{Applied: true}, nil
}
func (p *integratedPorts) ExpandReviewContext(context.Context, appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	return appport.ReviewHunkContext{}, nil
}
func (p *integratedPorts) DecideReviewHunk(context.Context, appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	return appport.ReviewDecisionResult{Applied: true}, nil
}

func (p *integratedPorts) CapturePane(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}
func (p *integratedPorts) CapturePaneANSI(context.Context, string, int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{}, nil
}
func (p *integratedPorts) SendTerminalInput(context.Context, string, string, bool) error {
	return nil
}
func (p *integratedPorts) SendTerminalKeys(_ context.Context, req appport.TerminalSendRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.termSentKeys = append(p.termSentKeys, req)
	return nil
}
func (p *integratedPorts) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	return nil, nil, nil
}

func (p *integratedPorts) StreamTerminal(context.Context, appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	ch := make(chan appport.TerminalFrame)
	return ch, func() { close(ch) }, nil
}
func (p *integratedPorts) ResizeTerminal(_ context.Context, _ string, cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.termResizes = append(p.termResizes, [2]int{cols, rows})
	return nil
}
func (p *integratedPorts) SendTerminalMouse(_ context.Context, req appport.TerminalMouseRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.termMouseReqs = append(p.termMouseReqs, req)
	return nil
}
func (p *integratedPorts) SendTerminalFocus(context.Context, string, bool) error { return nil }
func (p *integratedPorts) FetchTerminalScrollback(context.Context, appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	return appport.TerminalScrollbackPage{}, nil
}
func (p *integratedPorts) ListTerminalTabs(context.Context, string) ([]appport.TerminalTabInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.termTabs, nil
}
func (p *integratedPorts) NewTerminalTab(context.Context, string, string) (appport.TerminalTabInfo, error) {
	return appport.TerminalTabInfo{ID: 2, Index: 1, Title: "zsh-2", Active: true}, nil
}
func (p *integratedPorts) SwitchTerminalTab(context.Context, string, int) error { return nil }
func (p *integratedPorts) CloseTerminalTab(context.Context, string, int) error  { return nil }
func (p *integratedPorts) RestartTerminalTab(context.Context, string) error     { return nil }

func TestDefaultPaneFactoryWiresAllFourWaveU2PanesAndFallback(t *testing.T) {
	ip := &integratedPorts{}
	client := appport.WorkbenchClient{
		Agent:          ip,
		Files:          ip,
		Review:         ip,
		Terminal:       ip,
		TerminalStream: ip,
	}
	factory := DefaultPaneFactory()

	if _, ok := factory("agent", "p1", 1, client).(*agent.Model); !ok {
		t.Fatalf("expected *agent.Model for kind 'agent'")
	}
	if _, ok := factory("terminal", "p2", 1, client).(*terminal.Model); !ok {
		t.Fatalf("expected *terminal.Model for kind 'terminal'")
	}
	if _, ok := factory("diff", "p3", 1, client).(*review.Model); !ok {
		t.Fatalf("expected *review.Model for kind 'diff'")
	}
	if _, ok := factory("review", "p4", 1, client).(*review.Model); !ok {
		t.Fatalf("expected *review.Model for kind 'review'")
	}
	if _, ok := factory("files", "p5", 1, client).(*files.Model); !ok {
		t.Fatalf("expected *files.Model for kind 'files'")
	}
	if _, ok := factory("inbox", "p6", 1, client).(*inbox.Model); !ok {
		t.Fatalf("expected *inbox.Model for kind 'inbox'")
	}
	if _, ok := factory("group", "p7", 1, client).(*group.Model); !ok {
		t.Fatalf("expected *group.Model for kind 'group'")
	}
	if _, ok := factory("config", "p8", 1, client).(*config.Model); !ok {
		t.Fatalf("expected *config.Model for kind 'config'")
	}
	if _, ok := factory("settings", "p9", 1, client).(*config.Model); !ok {
		t.Fatalf("expected *config.Model for kind 'settings'")
	}
	if _, ok := factory("unknown", "p10", 1, client).(*FallbackPane); !ok {
		t.Fatalf("expected *FallbackPane for unknown kind 'unknown'")
	}
}

func TestMultiPaneIntegrationAsyncRoutingClicksOpenFileAndNoDoubleOSC52(t *testing.T) {
	fb := newFakeBackend()
	// Give Tab 1 a 4-pane grid with Agent (focused), Terminal, Files, and Review visible at once.
	fb.snap.Workspaces[0].Tabs[0].PaneCount = 4
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left: &appport.LayoutNodeSpec{
			Axis:  "vertical",
			Ratio: 0.5,
			Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
			Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn_term"},
		},
		Right: &appport.LayoutNodeSpec{
			Axis:  "vertical",
			Ratio: 0.5,
			Left:  &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "pn_files"},
			Right: &appport.LayoutNodeSpec{PaneID: 4, PaneUID: "pn_diff"},
		},
	}
	fb.snap.Panes[3].TabID = 10 // Move pn_diff into Tab 1 so all 4 real panes are simultaneously visible.

	ip := &integratedPorts{
		agentSnap: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn_agent",
			Revision: 3,
			AgentID:  "dodo",
			Model:    "gemini-2.5",
			Items: []appport.TranscriptItem{
				{ID: "m1", Kind: "assistant", Text: "Ready to review main.go"},
			},
		},
		filesTree: appport.FilesTreeResult{
			WorkspaceID: 1,
			Root:        "/repo/main-app",
			Entries: []appport.FilesTreeEntry{
				{Path: "/repo/main-app/main.go", RelPath: "main.go", Name: "main.go"},
				{Path: "/repo/main-app/README.md", RelPath: "README.md", Name: "README.md"},
			},
		},
		filePreviews: map[string]appport.FilePreviewResult{
			"main.go": {
				WorkspaceID: 1,
				Path:        "/repo/main-app/main.go",
				RelPath:     "main.go",
				Lines:       []string{"package main", "func hello() {}", "func main() {}"},
				TotalLines:  3,
			},
		},
		reviewSnap: appport.ReviewSnapshot{
			WorkspaceID: 1,
			Files: []appport.ReviewFileSummary{
				{
					Path:     "/repo/main-app/main.go",
					RelPath:  "main.go",
					Status:   "pending",
					Revision: 1,
					Added:    1,
					Hunks: []appport.ReviewHunk{
						{
							Index:    0,
							Status:   "pending",
							OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 2,
							Header: "@@ -1,1 +1,2 @@",
							Lines: []appport.ReviewDiffLine{
								{Kind: "context", OldLine: 1, NewLine: 1, Text: "package main"},
								{Kind: "add", NewLine: 2, Text: "func hello() {}"},
							},
						},
					},
				},
			},
		},
		termTabs: []appport.TerminalTabInfo{
			{ID: 1, Index: 0, Title: "zsh", Active: true},
		},
	}

	client := fb.client()
	client.Agent = ip
	client.Files = ip
	client.Review = ip
	client.Terminal = ip
	client.TerminalStream = ip

	var copied []string
	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
		ModeLabel:   "v2/integration",
		ClipboardCopy: func(text string) error {
			copied = append(copied, text)
			return nil
		},
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 160, 46)
	ctx := context.Background()

	// Drain initial snapshot + all 4 panes' async Init/fetch commands (3 non-focused!).
	h.Send(runtime.ResizeMsg{Width: 160, Height: 46})
	for range 4 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// 1. Verify all 4 concrete panes loaded even though ONLY pn_agent was focused!
	view := h.ViewText()
	for _, want := range []string{"Ready to review main.go", "main.go", "UNIFIED"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected integrated 4-pane view to contain %q", want)
		}
	}
	ip.mu.Lock()
	resizeCount := len(ip.termResizes)
	ip.mu.Unlock()
	if resizeCount == 0 {
		t.Fatal("expected visible non-focused terminal pane to receive ResizeTerminal RPC with inner split size")
	}

	// 2. Click inside Review pane's [UNIFIED] button while Agent is focused -> focuses Review AND toggles Split mode!
	var modeBtnX, modeBtnY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pn_diff:btn:mode" {
			modeBtnX = tgt.Rect.X + 1
			modeBtnY = tgt.Rect.Y
			break
		}
	}
	if modeBtnX == 0 && modeBtnY == 0 {
		t.Fatal("expected Review pane mode button hit target pn_diff:btn:mode")
	}
	h.SendMouse(modeBtnX, modeBtnY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(modeBtnX, modeBtnY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	revPane, ok := m.PaneModel("pn_diff").(*review.Model)
	if !ok {
		t.Fatalf("expected *review.Model for pn_diff")
	}
	if m.Store().FocusedPaneUID != "pn_diff" {
		t.Fatalf("clicking Review button focused = %q, want pn_diff", m.Store().FocusedPaneUID)
	}
	if revPane.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("clicking Review mode button did not toggle to Split mode: got %v", revPane.DiffMode())
	}

	// 3. OpenFileMsg switches to Files pane and loads preview at line 2!
	h.Send(files.OpenFileMsg{Path: "main.go", Line: 2})
	for range 3 {
		h.DrainCmds(ctx)
	}
	filesPane, ok := m.PaneModel("pn_files").(*files.Model)
	if !ok {
		t.Fatalf("expected *files.Model for pn_files")
	}
	if m.Store().FocusedPaneUID != "pn_files" {
		t.Fatalf("OpenFile focused = %q, want pn_files", m.Store().FocusedPaneUID)
	}
	if filesPane.PreviewPath() != "main.go" {
		t.Fatalf("Files pane preview = %q, want main.go", filesPane.PreviewPath())
	}

	// 4. TerminalFrame with OSC 52 + Notify copies ONCE and pushes ONE toast (no duplication with terminal pane).
	h.Send(store.TerminalFrameMsg{
		PaneUID: "pn_term",
		Frame: appport.TerminalFrame{
			PaneUID:        "pn_term",
			Full:           true,
			Width:          60,
			Height:         18,
			FeedSeq:        1,
			ClipboardOSC52: "copied-once",
			NotifyTitle:    "Build",
			NotifyBody:     "Done",
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "$ echo hello world"}}},
			},
		},
	})
	if len(copied) != 1 || copied[0] != "copied-once" {
		t.Fatalf("expected OSC 52 to copy exactly once, got %v", copied)
	}
	buildToasts := 0
	for _, toast := range m.toasts.Active(m.now()) {
		if toast.Title == "Build" {
			buildToasts++
		}
	}
	if buildToasts != 1 {
		t.Fatalf("expected exactly 1 Build toast (no duplicate from terminal pane), got %d", buildToasts)
	}
	h.DrainCmds(ctx)

	// 5. Drag-select + mouse release inside Terminal copies selected text via mouseCapturePaneUID!
	h.Draw()
	termRect := m.paneRects["pn_term"]
	h.SendMouse(termRect.X+2, termRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+11, termRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+11, termRect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(copied) != 2 || !strings.Contains(copied[1], "echo hello") {
		t.Fatalf("expected drag-select + release in Terminal to copy 'echo hello', got %v", copied)
	}

	// 6. Toggle sidebar (^B e) recomputes inner Terminal geometry and sends updated ResizeTerminal RPC.
	ip.mu.Lock()
	beforeResizes := len(ip.termResizes)
	ip.mu.Unlock()
	sendPrefix(h, tcell.KeyRune, 'e', tcell.ModNone)
	h.DrainCmds(ctx)
	ip.mu.Lock()
	afterResizes := len(ip.termResizes)
	ip.mu.Unlock()
	if afterResizes <= beforeResizes {
		t.Fatalf("expected ^B e sidebar toggle to resize visible Terminal pane (before=%d after=%d)", beforeResizes, afterResizes)
	}
}
