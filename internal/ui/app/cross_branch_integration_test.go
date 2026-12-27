package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/agent"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/panes/terminal"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type crossBranchFilesPort struct {
	mu       sync.Mutex
	requests []appport.FilesTreeRequest
	result   appport.FilesTreeResult
}

func (f *crossBranchFilesPort) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	return f.result, nil
}

func (f *crossBranchFilesPort) ReadFilePreview(context.Context, appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	return appport.FilePreviewResult{}, nil
}

func (f *crossBranchFilesPort) SearchFiles(context.Context, appport.FileSearchRequest) (appport.FileSearchResult, error) {
	return appport.FileSearchResult{}, nil
}

type crossBranchAgentPort struct {
	*integratedPorts
	parityMu     sync.Mutex
	toggleCalled int
}

var _ appport.AgentParityPort = (*crossBranchAgentPort)(nil)

func (p *crossBranchAgentPort) QueuePromptWithFocus(context.Context, string, string, []string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}

func (p *crossBranchAgentPort) TakeDraft(context.Context, string) (string, error) {
	return "", nil
}

func (p *crossBranchAgentPort) SetThinkingDisplay(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}

func (p *crossBranchAgentPort) ToggleLatestThinking(context.Context, string) (appport.AgentActionResult, error) {
	p.parityMu.Lock()
	p.toggleCalled++
	p.parityMu.Unlock()
	return appport.AgentActionResult{OK: true}, nil
}

type crossBranchConfigPort struct {
	mu   sync.Mutex
	snap appport.ConfigSnapshot
	eco  appport.EcosystemSnapshot
}

var (
	_ appport.ConfigPort         = (*crossBranchConfigPort)(nil)
	_ appport.ConfigAdvancedPort = (*crossBranchConfigPort)(nil)
)

func (c *crossBranchConfigPort) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *crossBranchConfigPort) UpdateConfig(context.Context, appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *crossBranchConfigPort) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *crossBranchConfigPort) InspectEcosystem(context.Context) (appport.EcosystemSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eco, nil
}
func (c *crossBranchConfigPort) UpsertProvider(context.Context, appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *crossBranchConfigPort) DeleteProvider(context.Context, string) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *crossBranchConfigPort) FetchProviderModels(context.Context, string) (appport.FetchModelsResult, error) {
	return appport.FetchModelsResult{}, nil
}
func (c *crossBranchConfigPort) FetchProviderModelsWithOptions(context.Context, appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	return appport.FetchModelsResult{}, nil
}
func (c *crossBranchConfigPort) LookupModelMetadata(context.Context, appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	return appport.RemoteModelInfo{}, nil
}
func (c *crossBranchConfigPort) MutateEcosystem(context.Context, appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eco, nil
}

func TestCrossBranchOpenQuickOpenPassesFlatTrue(t *testing.T) {
	fb := newFakeBackend()
	fp := &crossBranchFilesPort{
		result: appport.FilesTreeResult{
			WorkspaceID: 1,
			Root:        "/repo/main-app",
			Entries: []appport.FilesTreeEntry{
				{Path: "/repo/main-app/internal/ui/app/model.go", RelPath: "internal/ui/app/model.go", Name: "internal/ui/app/model.go"},
				{Path: "/repo/main-app/README.md", RelPath: "README.md", Name: "README.md"},
			},
		},
	}
	client := fb.client()
	client.Files = fp
	client.Agent = &integratedPorts{}
	client.Terminal = &integratedPorts{}
	client.TerminalStream = &integratedPorts{}

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	h.DrainCmds(ctx)

	// Open Quick Open via Ctrl+P when idle Agent pane does not claim Ctrl+P.
	h.SendKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)

	if m.overlay != overlayQuickOpen {
		t.Fatalf("expected overlayQuickOpen, got %v", m.overlay)
	}
	fp.mu.Lock()
	var foundQuickOpenReq bool
	for _, req := range fp.requests {
		if req.WorkspaceID == 1 && req.Limit == 1000 && req.Flat {
			foundQuickOpenReq = true
			break
		}
	}
	reqs := append([]appport.FilesTreeRequest(nil), fp.requests...)
	fp.mu.Unlock()
	if !foundQuickOpenReq {
		t.Fatalf("expected openQuickOpen ListFilesTree request with Flat=true and Limit=1000, got %+v", reqs)
	}
	if len(m.quickOpenPicker.Filtered()) != 2 {
		t.Fatalf("expected 2 recursive files in Quick Open picker, got %+v", m.quickOpenPicker.Filtered())
	}
}

func TestCrossBranchConfigToAppToAgentConfigAndToggleThinking(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.ActivePaneUID = "pn_cfg"
	fb.snap.Workspaces[0].ActivePaneID = 9
	fb.snap.Workspaces[0].ActivePaneUID = "pn_cfg"
	fb.snap.Workspaces[0].Tabs[0].ActivePaneID = 9
	fb.snap.Workspaces[0].Tabs[0].PaneCount = 2
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 9, PaneUID: "pn_cfg"},
		Right: &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
	}
	fb.snap.Panes = []appport.PaneInfo{
		{WorkspaceID: 1, TabID: 10, PaneID: 9, UID: "pn_cfg", Ref: "w1:t1:p9", Kind: "config", Title: "Settings"},
		{WorkspaceID: 1, TabID: 10, PaneID: 1, UID: "pn_agent", Ref: "w1:t1:p1", Kind: "agent", Title: "Agent"},
	}

	ip := &integratedPorts{
		agentSnap: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn_agent",
			Revision: 2,
			AgentID:  "dodo",
			Model:    "gemini-2.5",
			Items: []appport.TranscriptItem{
				{ID: "th1", Kind: "thinking", Text: "Planning edits", Collapsed: true, Finished: true},
				{ID: "a1", Kind: "assistant", Text: "Done.", Finished: true},
			},
		},
	}
	agPort := &crossBranchAgentPort{integratedPorts: ip}
	cfgPort := &crossBranchConfigPort{
		snap: appport.ConfigSnapshot{
			ThemeName: "dark",
			Providers: []appport.ProviderSummary{{ID: "openai", BaseURL: "https://api.openai.com/v1"}},
		},
		eco: appport.EcosystemSnapshot{
			MCPServers: []appport.EcosystemMCPInfo{{ID: "docs", Transport: "stdio", Command: "docs-mcp"}},
		},
	}

	client := fb.client()
	client.Agent = agPort
	client.Config = cfgPort
	client.Files = ip

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	h := runtime.NewTestHarness(m, 150, 44)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 150, Height: 44})
	for range 4 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// 1. In Config pane (focused), filter to "Agent · MCP" and press Enter twice
	// (confirm search filter, then activate row) -> emits HostAction{Kind:"open_agent_config", Target:"mcp"}
	// -> App routes FocusActionMsg{"open_agent_config:mcp"} to real *agent.Model.
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "Agent · MCP" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	agPane, ok := m.panes["pn_agent"].(*agent.Model)
	if !ok {
		t.Fatalf("expected *agent.Model for pn_agent, got %T", m.panes["pn_agent"])
	}
	if !agPane.ClaimsCtrlP() {
		t.Fatalf("expected real Agent pane to open Agent Config overlay (ClaimsCtrlP=true) after Config->App->Agent open_agent_config:mcp")
	}
	view := h.ViewText()
	if !strings.Contains(view, "Agent Configuration") || !strings.Contains(view, "docs") {
		t.Fatalf("expected Agent Configuration MCP tab showing 'docs' server:\n%s", view)
	}

	// 2. Close Agent Config overlay and verify bare HostAction{Kind:"open_agent_config"} (empty Target)
	// also opens Agent Configuration on the real *agent.Model.
	m.store.FocusedPaneUID = "pn_agent"
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if agPane.ClaimsCtrlP() {
		t.Fatal("expected Esc to close Agent Config overlay")
	}
	if cmd := m.handlePaneHostAction(pane.HostAction{Kind: "open_agent_config"}); cmd != nil {
		h.Send(cmd(ctx))
		h.DrainCmds(ctx)
	}
	if !agPane.ClaimsCtrlP() {
		t.Fatal("expected bare open_agent_config (empty Target) to open Agent Configuration overlay")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 3. Palette toggle_thinking action routes to real *agent.Model and calls ToggleLatestThinking.
	if cmd := m.executePaletteAction("toggle_thinking"); cmd != nil {
		h.Send(cmd(ctx))
		h.DrainCmds(ctx)
	}
	agPort.parityMu.Lock()
	called := agPort.toggleCalled
	agPort.parityMu.Unlock()
	if called != 1 {
		t.Fatalf("expected toggle_thinking palette action to invoke ToggleLatestThinking once, got %d", called)
	}
}

type crossBranchGroupAdvPort struct {
	*fakeAppGroupPort
	exportMarkdown string
}

var _ appport.GroupAdvancedPort = (*crossBranchGroupAdvPort)(nil)

func (g *crossBranchGroupAdvPort) ListGroupsFiltered(ctx context.Context, includeArchived, _ bool) (appport.GroupListResult, error) {
	return g.ListGroups(ctx, includeArchived)
}
func (g *crossBranchGroupAdvPort) ListGroupPresets(context.Context) ([]appport.GroupPresetInfo, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) CreateGroupFromPreset(context.Context, appport.GroupCreateRequest) (appport.GroupPresetCreateResult, error) {
	return appport.GroupPresetCreateResult{}, nil
}
func (g *crossBranchGroupAdvPort) UpdateGroupPolicy(context.Context, string, appport.GroupPolicyPatch) (appport.GroupSummary, error) {
	return appport.GroupSummary{}, nil
}
func (g *crossBranchGroupAdvPort) GetGroupHistory(context.Context, appport.GroupHistoryRequest) (appport.GroupHistoryResult, error) {
	return appport.GroupHistoryResult{}, nil
}
func (g *crossBranchGroupAdvPort) GetGroupRound(context.Context, string, string) (appport.GroupRound, error) {
	return appport.GroupRound{}, nil
}
func (g *crossBranchGroupAdvPort) ListRecentRounds(context.Context, string, int) ([]appport.GroupRoundSummary, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) SearchGroupMessages(context.Context, string, string, int) ([]appport.GroupMessageSummary, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) ListGroupDecisions(context.Context, string, string, int, bool) ([]appport.GroupMessageSummary, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) PostGroupDecision(context.Context, appport.GroupDecisionRequest) (appport.GroupDecisionResult, error) {
	return appport.GroupDecisionResult{}, nil
}
func (g *crossBranchGroupAdvPort) ListGroupDispatches(context.Context, appport.GroupDispatchesRequest) ([]appport.GroupDispatch, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) GetGroupLiveState(context.Context, appport.GroupLiveStateRequest) ([]appport.GroupDispatchLive, error) {
	return nil, nil
}
func (g *crossBranchGroupAdvPort) ExportGroupMarkdown(context.Context, string) (string, error) {
	return g.exportMarkdown, nil
}
func (g *crossBranchGroupAdvPort) BindGroupPane(context.Context, int, string, string, string) (appport.GroupBindResult, error) {
	return appport.GroupBindResult{}, nil
}

func TestCrossBranchBindHistoryScopeSelectionViewportAndClaimsCtrlP(t *testing.T) {
	wsRoot := t.TempDir()
	fb := newFakeBackend()
	fb.snap.Workspaces[0].UID = "ws-uid-cross"
	fb.snap.Workspaces[0].Root = wsRoot
	fb.snap.ActivePaneUID = "pn_group"
	fb.snap.Workspaces[0].ActivePaneID = 8
	fb.snap.Workspaces[0].ActivePaneUID = "pn_group"
	fb.snap.Workspaces[0].Tabs[0].ActivePaneID = 8
	fb.snap.Workspaces[0].Tabs[0].PaneCount = 2
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
		Right: &appport.LayoutNodeSpec{PaneID: 8, PaneUID: "pn_group"},
	}
	fb.snap.Panes = []appport.PaneInfo{
		{WorkspaceID: 1, TabID: 10, PaneID: 1, UID: "pn_agent", Ref: "w1:t1:p1", Kind: "agent", Title: "Agent"},
		{WorkspaceID: 1, TabID: 10, PaneID: 8, UID: "pn_group", Ref: "w1:t1:p8", Kind: "group", Title: "Group"},
	}

	gp := &crossBranchGroupAdvPort{
		fakeAppGroupPort: &fakeAppGroupPort{
			groups: []appport.GroupSummary{{ID: "g1", Name: "arch", MemberCount: 1}},
		},
		exportMarkdown: "# arch\n\nExported transcript\n",
	}
	ip := &integratedPorts{
		agentSnap: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn_agent",
			Revision: 1,
			AgentID:  "dodo",
			Items:    []appport.TranscriptItem{{ID: "a1", Kind: "assistant", Text: "hello", Finished: true}},
		},
	}

	client := fb.client()
	client.Agent = ip
	client.Files = ip
	client.Groups = gp
	client.GroupMembers = gp

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 160, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 160, Height: 40})
	for range 4 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	agPane, ok := m.panes["pn_agent"].(*agent.Model)
	if !ok {
		t.Fatalf("expected *agent.Model, got %T", m.panes["pn_agent"])
	}
	grpPane, ok := m.panes["pn_group"].(*group.Model)
	if !ok {
		t.Fatalf("expected *group.Model, got %T", m.panes["pn_group"])
	}

	// 1. Verify bindHistoryScope wired SetWorkspaceRoot on Group pane: relative /export writes into wsRoot.
	for _, r := range "/export notes.md" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	for range 2 {
		h.DrainCmds(ctx)
	}
	if _, err := os.Stat(filepath.Join(wsRoot, "notes.md")); err != nil {
		t.Fatalf("expected Group pane /export to resolve relative path via bindHistoryScope SetWorkspaceRoot(%q): %v", wsRoot, err)
	}

	// 2. Verify SelectionViewport clips both real Agent and Group panes above their composers.
	h.Draw()
	agPaneRect := m.paneRects["pn_agent"]
	agVP := agPane.SelectionViewport()
	agSelRect := m.selectionViewportRect("pn_agent", agVP.Y)
	if agSelRect.H <= 0 || agSelRect.H >= agPaneRect.H || agSelRect != agVP {
		t.Fatalf("expected Agent SelectionViewport clipped below pane height: full=%+v vp=%+v clipped=%+v", agPaneRect, agVP, agSelRect)
	}
	grpPaneRect := m.paneRects["pn_group"]
	grpVP := grpPane.SelectionViewport()
	grpSelRect := m.selectionViewportRect("pn_group", grpVP.Y)
	if grpSelRect.H <= 0 || grpSelRect.H >= grpPaneRect.H || grpSelRect != grpVP {
		t.Fatalf("expected Group SelectionViewport clipped below pane height: full=%+v vp=%+v clipped=%+v", grpPaneRect, grpVP, grpSelRect)
	}

	// 3. Verify ClaimsCtrlP yields on idle Group pane, then claims Ctrl+P when Group popup opens.
	if m.focusedPaneClaimsCtrlP() {
		t.Fatal("expected idle Group pane NOT to claim Ctrl+P")
	}
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	h.DrainCmds(ctx)
	if !grpPane.ClaimsCtrlP() || !m.focusedPaneClaimsCtrlP() {
		t.Fatal("expected Group pane with open slash popup to claim Ctrl+P")
	}
}

func TestCrossBranchTerminalFrameNotifyBadgeWithoutDuplicateToast(t *testing.T) {
	fb := newFakeBackend()
	ip := &integratedPorts{
		termTabs: []appport.TerminalTabInfo{
			{ID: 1, Index: 0, Title: "zsh", Active: true},
		},
	}
	client := fb.client()
	client.Agent = ip
	client.Files = ip
	client.Terminal = ip
	client.TerminalStream = ip

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// Ensure pn_agent is focused and pn_term is unfocused.
	if m.store.FocusedPaneUID != "pn_agent" {
		t.Fatalf("expected pn_agent focused, got %q", m.store.FocusedPaneUID)
	}
	beforeToasts := len(m.ops.toastLog)

	// Deliver terminal notification frame for unfocused pn_term.
	h.Send(store.TerminalFrameMsg{
		PaneUID: "pn_term",
		Frame: appport.TerminalFrame{
			PaneUID:     "pn_term",
			TabID:       1,
			FeedSeq:     2,
			Width:       60,
			Height:      18,
			Full:        true,
			NotifyTitle: "Build",
			NotifyBody:  "All checks passed",
		},
	})
	h.DrainCmds(ctx)

	afterToasts := m.ops.toastLog
	if len(afterToasts)-beforeToasts != 1 {
		t.Fatalf("expected exactly 1 shell toast (no duplicate from terminal ctx.Notify), got %d new toasts: %+v", len(afterToasts)-beforeToasts, afterToasts)
	}
	last := afterToasts[len(afterToasts)-1]
	if last.Level != kit.ToastInfo || last.Title != "Build" || last.Message != "All checks passed" {
		t.Fatalf("unexpected toast payload: %+v", last)
	}
	termPane, ok := m.panes["pn_term"].(*terminal.Model)
	if !ok {
		t.Fatalf("expected *terminal.Model for pn_term, got %T", m.panes["pn_term"])
	}
	if badge := termPane.Badge(); badge == "" {
		t.Fatalf("expected unfocused terminal.Model to show notify badge after handleTerminalFrame, got empty badge")
	}
}

type recordingCreateGroupPort struct {
	*fakeAppGroupPort
	mu      sync.Mutex
	created []appport.GroupCreateRequest
}

func (p *recordingCreateGroupPort) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	p.mu.Lock()
	p.created = append(p.created, req)
	p.mu.Unlock()
	return appport.GroupSummary{ID: "g-created", Name: req.Name}, nil
}

func TestVerifierCreateGroupZeroHopsValidationFormResetAndUpwardAutoscroll(t *testing.T) {
	fb := newFakeBackend()
	gp := &recordingCreateGroupPort{fakeAppGroupPort: &fakeAppGroupPort{}}
	ip := &integratedPorts{}
	client := fb.client()
	client.Agent = ip
	client.Files = ip
	client.Terminal = ip
	client.TerminalStream = ip
	client.Groups = gp
	client.GroupMembers = gp

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	zero := 0
	m.ops.groupPresets = []appport.GroupPresetInfo{
		{ID: "zero-hops", Topic: "No handoffs", Policy: &appport.GroupPolicyPatch{MaxAgentHops: &zero}},
	}
	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	h.DrainCmds(ctx)

	// 1. Open Create Group form: selecting zero-hops preset sets max_hops="0" (not overwritten with 3).
	m.openCreateGroupForm()
	m.formModal.SetFieldValue("name", "solo")
	// Cycle preset field from "(none)" -> "zero-hops" via OnChange.
	m.formModal.FocusIdx = 1
	h.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	if got := m.formModal.FieldValue("max_hops"); got != "0" {
		t.Fatalf("expected zero-hops preset to set max_hops='0', got %q", got)
	}

	// 2. Invalid max_hops ("99") is blocked by Validate without closing modal.
	m.formModal.SetFieldValue("max_hops", "99")
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	if m.overlay != overlayForm || m.formModal.Error == "" {
		t.Fatalf("expected max_hops=99 validation error keeping form open, overlay=%v err=%q", m.overlay, m.formModal.Error)
	}

	// 3. Valid max_hops ("0") submits with Patch.MaxAgentHops == 0!
	m.formModal.SetFieldValue("max_hops", "0")
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	if len(gp.created) != 1 || gp.created[0].PolicyPatch == nil || gp.created[0].PolicyPatch.MaxAgentHops == nil || *gp.created[0].PolicyPatch.MaxAgentHops != 0 {
		gp.mu.Unlock()
		t.Fatalf("expected CreateGroup request with MaxAgentHops=0, got %+v", gp.created)
	}
	gp.mu.Unlock()

	// 4. Opening another shell form on shared m.formModal clears stale OnChange & Validate callbacks.
	m.openRunPopupForm()
	if m.formModal.OnChange != nil || m.formModal.Validate != nil {
		t.Fatalf("expected shared m.formModal.Open to clear stale OnChange/Validate callbacks")
	}
	m.closeOverlay()

	// 5. Upward edge-drag autoscroll captures first bottom row up to startX, then resets startX to full width.
	h.Draw()
	rect := m.paneRects["pn_agent"]
	if rect.W < 12 || rect.H < 4 {
		t.Fatalf("unexpected pn_agent rect: %+v", rect)
	}
	// Populate deterministic bottom-row snapshot text.
	setSnapRow := func(y int, text string) {
		for i, r := range []rune(text) {
			if rect.X+i >= rect.X+rect.W {
				break
			}
			idx := y*m.sel.snapW + (rect.X + i)
			m.sel.snapRunes[idx] = r
			m.sel.snapComb[idx] = nil
			m.sel.snapWidth[idx] = 1
		}
	}
	bottomY := rect.Y + rect.H - 1
	setSnapRow(bottomY, "ABCDEFGHIJKL")
	m.sel.armed = true
	m.sel.dragging = true
	m.sel.active = true
	m.sel.paneUID = "pn_agent"
	m.sel.paneRect = rect
	m.sel.startX = rect.X + 3
	m.sel.startY = bottomY
	m.sel.scrolledBelow = nil

	// First upward drag above top edge clips row 1 at original startX (index 3 -> "ABCD") and resets startX to full width.
	_ = m.updateShellSelectionDrag(rect.X, rect.Y-1)
	if len(m.sel.scrolledBelow) != 1 || m.sel.scrolledBelow[0] != "ABCD" {
		t.Fatalf("first upward autoscroll row = %q, want [ABCD]", m.sel.scrolledBelow)
	}
	if m.sel.startX != rect.X+rect.W-1 {
		t.Fatalf("expected startX reset to right edge %d, got %d", rect.X+rect.W-1, m.sel.startX)
	}
	// Simulate viewport scrolling up a new full line at bottomY; second upward drag captures full line.
	setSnapRow(bottomY, "0123456789XY")
	_ = m.updateShellSelectionDrag(rect.X, rect.Y-1)
	if len(m.sel.scrolledBelow) != 2 || !strings.HasPrefix(m.sel.scrolledBelow[0], "0123456789XY") {
		t.Fatalf("second upward autoscroll row clipped unexpectedly: %#v", m.sel.scrolledBelow)
	}
}
