package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

// --- Fake 20-port WorkbenchClient for deterministic, race-safe unit tests ---

type fakeBackend struct {
	mu sync.Mutex

	snap            appport.WorkspaceSnapshot
	listErr         error
	splits          []appport.SplitRequest
	focuses         []string
	closes          []string
	hides           []string
	shows           []string
	resizes         []appport.ResizePaneRequest
	zooms           []struct{ target, mode string }
	swaps           []struct{ src, dst string }
	presets         []struct{ ws, tab, preset string }
	balances        []string
	newWorkspaces   []string
	switchWS        []string
	renameWS        []struct{ target, title string }
	newTabs         []appport.NewTabRequest
	switchTabs      []struct{ ws, tab string }
	closeTabs       []struct{ ws, tab string }
	renameTabs      []struct{ ws, tab, title string }
	splitRatios     []appport.SetSplitRatioRequest
	movedTabs       []appport.MoveTabRequest
	popupToggles    []appport.PopupRequest
	popupCloses     []string
	syncToggles     []struct{ ws, tab string }
	popupVisible    bool
	zoomedPaneID    int
	eventCh         chan appport.EventEnvelope
	termFrameCh     chan appport.TerminalFrame
	streamStartedCh chan string
	bot             appport.BotPort
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		snap: sampleWorkspaceSnapshot(),
	}
}

func sampleWorkspaceSnapshot() appport.WorkspaceSnapshot {
	return appport.WorkspaceSnapshot{
		DaemonID:          "d-test",
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_agent",
		Workspaces: []appport.WorkspaceInfo{
			{
				ID:             1,
				Ref:            "w1",
				Title:          "main-app",
				Root:           "/repo/main-app",
				Branch:         "feat/u2",
				Active:         true,
				ActiveTabID:    10,
				ActivePaneID:   1,
				ActivePaneUID:  "pn_agent",
				PendingReviews: 2,
				Tabs: []appport.TabInfo{
					{
						ID:           10,
						WorkspaceID:  1,
						Index:        1,
						Ref:          "t1",
						Title:        "Code",
						Active:       true,
						ActivePaneID: 1,
						PaneCount:    3,
						Layout: &appport.LayoutNodeSpec{
							Axis:  "horizontal",
							Ratio: 0.5,
							Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
							Right: &appport.LayoutNodeSpec{
								Axis:  "vertical",
								Ratio: 0.5,
								Left:  &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn_term"},
								Right: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "pn_files"},
							},
						},
					},
					{
						ID:           11,
						WorkspaceID:  1,
						Index:        2,
						Ref:          "t2",
						Title:        "Review",
						ActivePaneID: 4,
						PaneCount:    1,
						Layout:       &appport.LayoutNodeSpec{PaneID: 4, PaneUID: "pn_diff"},
					},
				},
			},
			{
				ID:            2,
				Ref:           "w2",
				Title:         "docs",
				Root:          "/repo/docs",
				Branch:        "main",
				ActiveTabID:   20,
				ActivePaneID:  5,
				ActivePaneUID: "pn_w2_term",
				Tabs: []appport.TabInfo{
					{
						ID:           20,
						WorkspaceID:  2,
						Index:        1,
						Ref:          "t1",
						Title:        "Shell",
						Active:       true,
						ActivePaneID: 5,
						PaneCount:    1,
						Layout:       &appport.LayoutNodeSpec{PaneID: 5, PaneUID: "pn_w2_term"},
					},
				},
			},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 10, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_agent", Kind: "terminal", Title: "claude", Focused: true, ExternalAgent: "claude", ExternalState: "running", PendingPermissions: 1},
			{WorkspaceID: 1, TabID: 10, PaneID: 2, Ref: "w1:t1:p2", UID: "pn_term", Kind: "terminal", Title: "zsh"},
			{WorkspaceID: 1, TabID: 10, PaneID: 3, Ref: "w1:t1:p3", UID: "pn_files", Kind: "files", Title: "Files"},
			{WorkspaceID: 1, TabID: 11, PaneID: 4, Ref: "w1:t2:p4", UID: "pn_diff", Kind: "diff", Title: "Diff Review"},
			{WorkspaceID: 2, TabID: 20, PaneID: 5, Ref: "w2:t1:p5", UID: "pn_w2_term", Kind: "terminal", Title: "docs-sh"},
		},
	}
}

func (f *fakeBackend) client() appport.WorkbenchClient {
	return appport.WorkbenchClient{
		Queries:      f,
		Layout:       f,
		Review:       fakeReviewPort{},
		Tasks:        fakeTaskPort{},
		Terminal:     fakeTerminalPort{},
		Events:       f,
		Diagnostics:  fakeDiagnosticsPort{},
		Restore:      fakeRestorePort{},
		Inbox:        fakeInboxPort{},
		Groups:       fakeGroupPort{},
		GroupMembers: fakeGroupMemberPort{},
		Scripts:      fakeScriptsPort{},
		Files:        fakeFilesPort{},
		Git:          fakeGitPort{},
		Config:       &fakeConfigPort{},
		Bot: func() appport.BotPort {
			if f.bot != nil {
				return f.bot
			}
			return &fakeBotPort{}
		}(),
		TerminalStream: f,
		Surface:        f,
	}
}

// WorkspaceQueryPort
func (f *fakeBackend) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return appport.WorkspaceSnapshot{}, f.listErr
	}
	return f.snap, nil
}

// LayoutCommandPort
func (f *fakeBackend) NewWorkspace(_ context.Context, title string) (appport.WorkspaceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newWorkspaces = append(f.newWorkspaces, title)
	return appport.WorkspaceInfo{ID: 99, Ref: "w99", Title: title}, nil
}
func (f *fakeBackend) SwitchWorkspace(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchWS = append(f.switchWS, target)
	return nil
}
func (f *fakeBackend) KillWorkspace(context.Context, string, bool) error { return nil }
func (f *fakeBackend) RenameWorkspace(_ context.Context, target, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renameWS = append(f.renameWS, struct{ target, title string }{target, title})
	return nil
}
func (f *fakeBackend) NewTab(_ context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newTabs = append(f.newTabs, req)
	return appport.NewTabResult{
		Tab:  appport.TabInfo{ID: 19, WorkspaceID: 1, Title: req.Kind},
		Pane: appport.PaneInfo{PaneID: 19, UID: "pn_newtab", Kind: req.Kind},
	}, nil
}
func (f *fakeBackend) SwitchTab(_ context.Context, ws, tab string) (appport.TabActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchTabs = append(f.switchTabs, struct{ ws, tab string }{ws, tab})
	return appport.TabActionResult{OK: true}, nil
}
func (f *fakeBackend) CloseTab(_ context.Context, ws, tab string, _ bool) (appport.TabActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeTabs = append(f.closeTabs, struct{ ws, tab string }{ws, tab})
	return appport.TabActionResult{OK: true}, nil
}
func (f *fakeBackend) RenameTab(_ context.Context, ws, tab, title string) (appport.TabActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renameTabs = append(f.renameTabs, struct{ ws, tab, title string }{ws, tab, title})
	return appport.TabActionResult{OK: true}, nil
}
func (f *fakeBackend) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.splits = append(f.splits, req)
	return appport.PaneInfo{WorkspaceID: 1, TabID: 10, PaneID: 42, UID: "pn_split", Kind: req.Kind}, nil
}
func (f *fakeBackend) FocusPane(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.focuses = append(f.focuses, target)
	return nil
}
func (f *fakeBackend) ClosePane(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes = append(f.closes, target)
	return nil
}
func (f *fakeBackend) ResizePane(_ context.Context, req appport.ResizePaneRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, req)
	return nil
}
func (f *fakeBackend) ZoomPane(_ context.Context, target, mode string) (appport.ZoomPaneResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.zooms = append(f.zooms, struct{ target, mode string }{target, mode})
	if f.zoomedPaneID == 0 {
		f.zoomedPaneID = 1
		f.snap.Workspaces[0].Tabs[0].ZoomedPaneID = 1
		return appport.ZoomPaneResult{WorkspaceID: 1, PaneID: 1, Zoomed: true, ZoomedPaneID: 1}, nil
	}
	f.zoomedPaneID = 0
	f.snap.Workspaces[0].Tabs[0].ZoomedPaneID = 0
	return appport.ZoomPaneResult{WorkspaceID: 1, PaneID: 1, Zoomed: false}, nil
}
func (f *fakeBackend) SwapPane(_ context.Context, src, dst string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.swaps = append(f.swaps, struct{ src, dst string }{src, dst})
	return nil
}
func (f *fakeBackend) ApplyLayoutPreset(_ context.Context, ws, tab, preset string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.presets = append(f.presets, struct{ ws, tab, preset string }{ws, tab, preset})
	return nil
}
func (f *fakeBackend) BalanceLayout(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.balances = append(f.balances, target)
	return nil
}
func (f *fakeBackend) HidePane(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hides = append(f.hides, target)
	return nil
}
func (f *fakeBackend) ShowPane(_ context.Context, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shows = append(f.shows, target)
	return nil
}
func (f *fakeBackend) RenamePane(context.Context, string, string) error { return nil }
func (f *fakeBackend) RespawnPane(context.Context, string) error        { return nil }

// WorkbenchSurfacePort
func (f *fakeBackend) SetSplitRatio(_ context.Context, req appport.SetSplitRatioRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.splitRatios = append(f.splitRatios, req)
	return nil
}
func (f *fakeBackend) MoveTab(_ context.Context, req appport.MoveTabRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.movedTabs = append(f.movedTabs, req)
	return nil
}
func (f *fakeBackend) TogglePopup(_ context.Context, req appport.PopupRequest) (appport.PopupResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.popupToggles = append(f.popupToggles, req)
	f.popupVisible = !f.popupVisible
	fp := &appport.FloatingPaneInfo{
		PaneID:  99,
		PaneUID: "pn_popup",
		Kind:    "files",
		Title:   "Scratch Popup",
		Visible: f.popupVisible,
	}
	f.snap.Workspaces[0].Floating = fp
	return appport.PopupResult{OK: true, Visible: f.popupVisible, Floating: fp}, nil
}
func (f *fakeBackend) ClosePopup(_ context.Context, ws string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.popupCloses = append(f.popupCloses, ws)
	f.popupVisible = false
	if f.snap.Workspaces[0].Floating != nil {
		f.snap.Workspaces[0].Floating.Visible = false
	}
	return nil
}
func (f *fakeBackend) ToggleSyncInput(_ context.Context, ws, tab string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncToggles = append(f.syncToggles, struct{ ws, tab string }{ws, tab})
	return true, nil
}

// EventStreamPort, TerminalStreamPort, AgentStreamPort
func (f *fakeBackend) SubscribeEvents(ctx context.Context, _ appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.mu.Lock()
	ch := f.eventCh
	started := f.streamStartedCh
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- "events":
		default:
		}
	}
	if ch == nil {
		local := make(chan appport.EventEnvelope)
		go func() {
			<-ctx.Done()
			close(local)
		}()
		return local, func() {}, nil
	}
	return ch, func() {}, nil
}

func (f *fakeBackend) StreamTerminal(ctx context.Context, req appport.TerminalStreamRequest) (<-chan appport.TerminalFrame, func(), error) {
	f.mu.Lock()
	ch := f.termFrameCh
	started := f.streamStartedCh
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- "term:" + req.Target:
		default:
		}
	}
	if ch == nil {
		local := make(chan appport.TerminalFrame)
		go func() {
			<-ctx.Done()
			close(local)
		}()
		return local, func() {}, nil
	}
	return ch, func() {}, nil
}
func (f *fakeBackend) FetchTerminalScrollback(context.Context, appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error) {
	return appport.TerminalScrollbackPage{}, nil
}
func (f *fakeBackend) SendTerminalMouse(context.Context, appport.TerminalMouseRequest) error {
	return nil
}
func (f *fakeBackend) SendTerminalFocus(context.Context, string, bool) error { return nil }
func (f *fakeBackend) ListTerminalTabs(context.Context, string) ([]appport.TerminalTabInfo, error) {
	return nil, nil
}
func (f *fakeBackend) NewTerminalTab(context.Context, string, string) (appport.TerminalTabInfo, error) {
	return appport.TerminalTabInfo{}, nil
}
func (f *fakeBackend) SwitchTerminalTab(context.Context, string, int) error { return nil }
func (f *fakeBackend) CloseTerminalTab(context.Context, string, int) error  { return nil }
func (f *fakeBackend) RestartTerminalTab(context.Context, string) error     { return nil }

// Stubs for the remaining ports to guarantee a complete WorkbenchClient.
type fakeBotPort struct {
	mu       sync.Mutex
	snap     appport.BotSnapshot
	sends    []appport.BotSendRequest
	confirms []appport.BotConfirmRequest
	cancels  int
	clears   int
}

func (f *fakeBotPort) BotList(context.Context) (appport.BotListResult, error) {
	return appport.BotListResult{DefaultBotID: "default"}, nil
}
func (f *fakeBotPort) BotSnapshot(context.Context, string) (appport.BotSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}
func (f *fakeBotPort) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, req)
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}
func (f *fakeBotPort) BotCancel(context.Context, string) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
	f.snap.Busy = false
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}
func (f *fakeBotPort) BotClear(context.Context, string) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clears++
	f.snap.Messages = nil
	f.snap.PendingConfirm = nil
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}
func (f *fakeBotPort) BotRestart(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}
func (f *fakeBotPort) BotConfirm(_ context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, req)
	f.snap.PendingConfirm = nil
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}
func (f *fakeBotPort) BotSetMode(context.Context, appport.BotSetModeRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}
func (f *fakeBotPort) BotBindPane(context.Context, appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}
func (f *fakeBotPort) BotUpsertProfile(context.Context, appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
}
func (f *fakeBotPort) BotDeleteProfile(context.Context, string) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
}

type fakeReviewPort struct{ appport.ReviewPort }

func (fakeReviewPort) ListReviewFiles(context.Context, int) (appport.ReviewSnapshot, error) {
	return appport.ReviewSnapshot{}, nil
}

type fakeTaskPort struct{ appport.TaskPort }

func (fakeTaskPort) ListRuns(context.Context) ([]appport.RunSummary, error) {
	return nil, nil
}

type fakeTerminalPort struct{ appport.TerminalIOPort }

func (fakeTerminalPort) ResizeTerminal(context.Context, string, int, int) error { return nil }
func (fakeTerminalPort) SendTerminalKeys(context.Context, appport.TerminalSendRequest) error {
	return nil
}

type fakeDiagnosticsPort struct{ appport.DiagnosticsPort }
type fakeRestorePort struct{ appport.SessionRestorePort }

func (fakeRestorePort) RestoreReport(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{}, nil
}
func (fakeRestorePort) RestoreSession(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{}, nil
}
func (fakeRestorePort) RetryFailedRestore(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{}, nil
}
func (fakeRestorePort) DisposeSession(context.Context, string) (appport.SessionDisposeResult, error) {
	return appport.SessionDisposeResult{}, nil
}

type fakeInboxPort struct{ appport.InboxPort }

func (fakeInboxPort) ListInbox(context.Context, appport.InboxListRequest) (appport.InboxListResult, error) {
	return appport.InboxListResult{}, nil
}

type fakeGroupPort struct{ appport.GroupPort }

func (fakeGroupPort) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	return appport.GroupListResult{}, nil
}

type fakeGroupMemberPort struct{ appport.GroupMemberPort }
type fakeScriptsPort struct{ appport.ScriptsPort }

func (fakeScriptsPort) ListScripts(context.Context, string) (appport.ScriptsListResult, error) {
	return appport.ScriptsListResult{}, nil
}

func (fakeScriptsPort) ListPorts(context.Context, string) (appport.PortsListResult, error) {
	return appport.PortsListResult{}, nil
}

type fakeFilesPort struct{ appport.FilesPort }

func (fakeFilesPort) ListFilesTree(context.Context, appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	return appport.FilesTreeResult{}, nil
}
func (fakeFilesPort) ReadFilePreview(context.Context, appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	return appport.FilePreviewResult{}, nil
}

type fakeGitPort struct{ appport.GitPort }

func (fakeGitPort) GitBranches(context.Context, appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	return appport.GitBranchesResult{
		WorkspaceID: 1,
		Branches: []appport.GitBranchInfo{
			{Name: "feat/u2", Hash: "abcdef12", Current: true},
			{Name: "main", Hash: "12345678"},
		},
	}, nil
}
func (fakeGitPort) GitBranchAction(context.Context, appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}
func (fakeGitPort) GitStatus(context.Context, appport.GitTargetRequest) (appport.GitStatusResult, error) {
	return appport.GitStatusResult{WorkspaceID: 1, Branch: "feat/u2"}, nil
}
func (fakeGitPort) ListWorktrees(context.Context, appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	return appport.WorktreeListResult{
		Worktrees: []appport.WorktreeInfo{
			{Path: "/repo/main", Branch: "main", IsMain: true, WorkspaceID: 1},
		},
	}, nil
}
func (fakeGitPort) GitDiff(context.Context, appport.GitDiffRequest) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{}, nil
}
func (fakeGitPort) GitLog(context.Context, appport.GitLogRequest) (appport.GitLogResult, error) {
	return appport.GitLogResult{}, nil
}
func (fakeGitPort) GitStage(context.Context, appport.GitStageRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}
func (fakeGitPort) GitCommit(context.Context, appport.GitCommitRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}

type fakeConfigPort struct {
	mu      sync.Mutex
	updates []appport.ConfigUpdateRequest
}

func (f *fakeConfigPort) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	return appport.ConfigSnapshot{}, nil
}
func (f *fakeConfigPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, req)
	return appport.ConfigSnapshot{}, nil
}
func (f *fakeConfigPort) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	return appport.ConfigSnapshot{}, nil
}

// --- Recording Fake Pane ---

type recordingPane struct {
	kind        string
	uid         string
	acceptsRaw  bool
	claimsCtrlP bool
	keys        []string
	pastes      []string
	actions     []string
	resizes     [][2]int
	mice        int
	copyOnKey   string
	openOnKey   string
}

func (p *recordingPane) Kind() string         { return p.kind }
func (p *recordingPane) PaneUID() string      { return p.uid }
func (p *recordingPane) Title() string        { return strings.ToUpper(p.kind) + ":" + p.uid }
func (p *recordingPane) Badge() string        { return "" }
func (p *recordingPane) AcceptsRawKeys() bool { return p.acceptsRaw }
func (p *recordingPane) ClaimsCtrlP() bool    { return p.claimsCtrlP }
func (p *recordingPane) FooterHints() []pane.Hint {
	return []pane.Hint{{Key: "Enter", Label: "Send-" + p.kind}}
}
func (p *recordingPane) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	switch m := msg.(type) {
	case runtime.KeyMsg:
		if m.EventKey != nil {
			k := m.EventKey.Str()
			if k == "" {
				k = tcell.KeyNames[m.EventKey.Key()]
			}
			p.keys = append(p.keys, k)
			if p.copyOnKey != "" && k == p.copyOnKey && ctx.CopyText != nil {
				ctx.CopyText("hello world")
			}
			if p.openOnKey != "" && k == p.openOnKey && ctx.OpenFile != nil {
				ctx.OpenFile("main.go", 42)
			}
		}
	case runtime.PasteMsg:
		p.pastes = append(p.pastes, m.Text)
	case pane.FocusActionMsg:
		p.actions = append(p.actions, m.Action)
	case runtime.MouseMsg:
		p.mice++
	case runtime.ResizeMsg:
		p.resizes = append(p.resizes, [2]int{m.Width, m.Height})
	}
	return nil
}
func (p *recordingPane) View(c *render.Canvas, _ *render.HitMap, ctx pane.Context) {
	b := c.Bounds()
	c.Fill(b, ' ', ctx.Theme.BaseStyle())
	c.DrawTextEllipsis(b.X, b.Y, b.W, "BODY:"+p.uid, ctx.Theme.BaseStyle())
}

func newTestWorkbench(t *testing.T, fb *fakeBackend, optsFn func(*Options)) (*WorkbenchModel, *runtime.TestHarness, map[string]*recordingPane) {
	t.Helper()
	if !fb.client().Complete() {
		t.Fatalf("fake WorkbenchClient missing ports: %v", fb.client().MissingPorts())
	}
	recs := make(map[string]*recordingPane)
	opts := Options{
		Client:    fb.client(),
		ThemeName: "dark",
		ModeLabel: "v2",
		ClientID:  "test-client",
		PaneFactory: func(kind, uid string, _ int, _ appport.WorkbenchClient) pane.Model {
			raw := kind == "agent" || kind == "terminal"
			rp := &recordingPane{kind: kind, uid: uid, acceptsRaw: raw}
			recs[uid] = rp
			return rp
		},
	}
	if optsFn != nil {
		optsFn(&opts)
	}
	m := New(opts)
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 120, 36)
	h.DrainCmds(context.Background())
	h.Draw()
	return m, h, recs
}

func sendPrefix(h *runtime.TestHarness, key tcell.Key, r rune, mod tcell.ModMask) {
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.SendKey(key, r, mod)
}

func TestCtrlBPrefixArmingEscCancelLiteralPassthroughAndRawKeys(t *testing.T) {
	fb := newFakeBackend()
	m, h, recs := newTestWorkbench(t, fb, nil)

	agentPane := recs["pn_agent"]
	if agentPane == nil {
		t.Fatal("expected pn_agent to be instantiated on initial draw")
	}

	// 1. Without Ctrl+B prefix, raw keys (Ctrl+C, Ctrl+D, Ctrl+L, Ctrl+R, Esc, vim keys, ':')
	// go straight to the focused pane with ZERO workbench collisions.
	h.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyCtrlD, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyCtrlL, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	h.SendKey(tcell.KeyRune, ':', tcell.ModNone)
	if len(agentPane.keys) != 7 {
		t.Fatalf("expected all 7 raw keys forwarded to focused pane, got %v", agentPane.keys)
	}
	if m.ActiveOverlay() != "" || m.PrefixArmed() {
		t.Fatalf("raw keys must not open overlays or arm prefix: overlay=%q prefix=%v", m.ActiveOverlay(), m.PrefixArmed())
	}

	// 2. Ctrl+B arms prefix and renders highlighted "^B PREFIX" pill in StatusBar.
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	if !m.PrefixArmed() {
		t.Fatal("expected Ctrl+B to arm prefix mode")
	}
	if len(agentPane.keys) != 7 {
		t.Fatalf("Ctrl+B must not leak to pane while arming prefix: %v", agentPane.keys)
	}
	statusRow := h.RowText(35)
	if !strings.Contains(statusRow, "^B PREFIX") {
		t.Fatalf("expected StatusBar to display ^B PREFIX pill when armed, got %q", statusRow)
	}

	// 3. Esc cancels prefix mode cleanly without sending Esc to pane.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.PrefixArmed() {
		t.Fatal("expected Esc to disarm prefix mode")
	}
	if len(agentPane.keys) != 7 {
		t.Fatalf("Esc canceling prefix must not forward to pane: %v", agentPane.keys)
	}

	// 4. ^B ^B sends literal_ctrl_b FocusActionMsg to focused pane.
	sendPrefix(h, tcell.KeyCtrlB, 0, tcell.ModCtrl)
	if m.PrefixArmed() {
		t.Fatal("expected ^B ^B to disarm prefix")
	}
	if len(agentPane.actions) != 1 || agentPane.actions[0] != "literal_ctrl_b" {
		t.Fatalf("expected literal_ctrl_b action, got %v", agentPane.actions)
	}

	// 5. Fallback / non-raw-key pane also receives keys cleanly when prefix is not armed.
	m2 := New(Options{
		Client: fb.client(),
		PaneFactory: func(kind, uid string, wsID int, _ appport.WorkbenchClient) pane.Model {
			return NewFallbackPane(kind, uid, wsID)
		},
	})
	h2 := runtime.NewTestHarness(m2, 100, 30)
	h2.DrainCmds(context.Background())
	h2.Draw()
	h2.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	fp, ok := m2.PaneModel("pn_agent").(*FallbackPane)
	if !ok || fp.LastKey() != "x" {
		t.Fatalf("expected FallbackPane to receive key 'x', got %+v", m2.PaneModel("pn_agent"))
	}
}

func TestPrefixKeymapDispatchAllCoreCommands(t *testing.T) {
	fb := newFakeBackend()
	var shutdownCalls []bool
	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.OnShutdownDaemon = func(_ context.Context, force bool) error {
			shutdownCalls = append(shutdownCalls, force)
			return nil
		}
	})
	ctx := context.Background()

	// Splits: %, " (terminal splits); Alt+B opens Dodo Bot overlay.
	sendPrefix(h, tcell.KeyRune, '%', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, '"', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.splits) != 2 ||
		fb.splits[0].Direction != "right" || fb.splits[0].Kind != "terminal" ||
		fb.splits[1].Direction != "down" || fb.splits[1].Kind != "terminal" {
		t.Fatalf("unexpected split dispatches: %+v", fb.splits)
	}

	// Cardinal BSP focus: l -> pn_term, j -> pn_files, k -> pn_term, h -> pn_agent
	sendPrefix(h, tcell.KeyRune, 'l', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_term" {
		t.Fatalf("after ^B l focused = %q, want pn_term", m.Store().FocusedPaneUID)
	}
	sendPrefix(h, tcell.KeyRune, 'j', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_files" {
		t.Fatalf("after ^B j focused = %q, want pn_files", m.Store().FocusedPaneUID)
	}
	sendPrefix(h, tcell.KeyRune, 'k', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_term" {
		t.Fatalf("after ^B k focused = %q, want pn_term", m.Store().FocusedPaneUID)
	}
	sendPrefix(h, tcell.KeyRune, 'h', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_agent" {
		t.Fatalf("after ^B h focused = %q, want pn_agent", m.Store().FocusedPaneUID)
	}

	// Last pane (;) and cycle next (o)
	sendPrefix(h, tcell.KeyRune, ';', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_term" {
		t.Fatalf("after ^B ; focused = %q, want pn_term", m.Store().FocusedPaneUID)
	}
	sendPrefix(h, tcell.KeyRune, 'o', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_files" {
		t.Fatalf("after ^B o focused = %q, want pn_files", m.Store().FocusedPaneUID)
	}
	// Focus terminal back via ^B t (from pn_files -> pn_agent)
	sendPrefix(h, tcell.KeyRune, 't', tcell.ModNone)
	if m.Store().FocusedPaneUID != "pn_agent" {
		t.Fatalf("after ^B t focused = %q, want pn_agent", m.Store().FocusedPaneUID)
	}

	// Resize H/J/K/L, swap {/}, balance =, cycle preset Space
	sendPrefix(h, tcell.KeyRune, 'L', tcell.ModShift)
	sendPrefix(h, tcell.KeyRune, '}', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, '=', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, ' ', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.resizes) != 1 || fb.resizes[0].Direction != "right" {
		t.Fatalf("unexpected resizes: %+v", fb.resizes)
	}
	if len(fb.swaps) != 1 || fb.swaps[0].src != "pn_agent" || fb.swaps[0].dst != "pn_term" {
		t.Fatalf("unexpected swaps: %+v", fb.swaps)
	}
	if len(fb.balances) != 1 || len(fb.presets) != 1 || fb.presets[0].preset != "main-left" {
		t.Fatalf("unexpected balance/preset: balances=%v presets=%+v", fb.balances, fb.presets)
	}

	// Zoom toggle ^B z
	sendPrefix(h, tcell.KeyRune, 'z', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.Store().EffectiveZoomPaneUID() != "pn_agent" {
		t.Fatalf("expected pn_agent zoomed, got %q", m.Store().EffectiveZoomPaneUID())
	}
	if len(m.splitView.LastLayout().Dividers) != 0 {
		t.Fatalf("expected 0 dividers when zoomed, got %d", len(m.splitView.LastLayout().Dividers))
	}
	sendPrefix(h, tcell.KeyRune, 'z', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.Store().EffectiveZoomPaneUID() != "" {
		t.Fatalf("expected zoom cleared, got %q", m.Store().EffectiveZoomPaneUID())
	}

	// Sidebar toggle ^B e
	if !m.Store().SidebarOpen {
		t.Fatal("expected sidebar open by default")
	}
	sendPrefix(h, tcell.KeyRune, 'e', tcell.ModNone)
	if m.Store().SidebarOpen {
		t.Fatal("expected ^B e to close sidebar")
	}
	sendPrefix(h, tcell.KeyRune, 'e', tcell.ModNone)
	if !m.Store().SidebarOpen {
		t.Fatal("expected second ^B e to reopen sidebar")
	}

	// Pane focus actions: [, /, y, T
	sendPrefix(h, tcell.KeyRune, '[', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, '/', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, 'y', tcell.ModNone)
	sendPrefix(h, tcell.KeyRune, 'T', tcell.ModShift)
	wantActions := []string{"copy_mode", "search", "quick_hints", "new_term_tab"}
	gotActions := recs["pn_agent"].actions
	if len(gotActions) != len(wantActions) {
		t.Fatalf("pane actions = %v, want %v", gotActions, wantActions)
	}
	for i := range wantActions {
		if gotActions[i] != wantActions[i] {
			t.Fatalf("action[%d] = %q, want %q", i, gotActions[i], wantActions[i])
		}
	}

	// Floating popup ^B u -> renders popup -> Esc dismisses non-raw floating popup
	sendPrefix(h, tcell.KeyRune, 'u', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "POPUP") || !strings.Contains(h.ViewText(), "Scratch Popup") {
		t.Fatalf("expected floating popup rendered, got:\n%s", h.ViewText())
	}
	// Esc dismisses non-raw popup ("files" kind has acceptsRaw=false).
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if fb.popupVisible {
		t.Fatal("expected Esc on non-raw floating popup to toggle/dismiss it")
	}

	// Theme cycle ^B m
	sendPrefix(h, tcell.KeyRune, 'm', tcell.ModNone)
	if m.ThemeName() != "light" || m.Theme().IsDark {
		t.Fatalf("after ^B m theme = (%q, dark=%v), want light", m.ThemeName(), m.Theme().IsDark)
	}

	// Rename tab prompt ^B ,
	sendPrefix(h, tcell.KeyRune, ',', tcell.ModNone)
	if m.ActiveOverlay() != "prompt" {
		t.Fatalf("expected prompt overlay, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 'X', tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.renameTabs) != 1 || fb.renameTabs[0].title != "X" {
		t.Fatalf("expected rename tab to 'X', got %+v", fb.renameTabs)
	}

	// Quit modal ^B Q -> 's' triggers graceful shutdown -> QuitMsg("shutdown")
	sendPrefix(h, tcell.KeyRune, 'Q', tcell.ModShift)
	if m.ActiveOverlay() != "quit" {
		t.Fatalf("expected quit modal, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 's', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(shutdownCalls) != 1 || shutdownCalls[0] {
		t.Fatalf("expected graceful OnShutdownDaemon(false), got %v", shutdownCalls)
	}
	if reason, ok := h.Quit(); !ok || reason != "shutdown" {
		t.Fatalf("Quit = (%q, %v), want ('shutdown', true)", reason, ok)
	}

	// Direct detach ^B d on a fresh harness
	_, hDetach, _ := newTestWorkbench(t, newFakeBackend(), nil)
	sendPrefix(hDetach, tcell.KeyRune, 'd', tcell.ModNone)
	hDetach.DrainCmds(ctx)
	if reason, ok := hDetach.Quit(); !ok || reason != "detach" {
		t.Fatalf("^B d Quit = (%q, %v), want ('detach', true)", reason, ok)
	}
}

func TestBSPMouseFocusDividerDragSidebarEdgeDragAndHeaderButtons(t *testing.T) {
	fb := newFakeBackend()
	m, h, recs := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	view := h.ViewText()
	for _, want := range []string{"main-app", "feat/u2", "Spaces", "Agents", "Groups", "Menu ▴", "claude", "zsh", "Files"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected workbench view to contain %q", want)
		}
	}
	if strings.Contains(view, "+ Space") || strings.Contains(view, "+ Tab") {
		t.Fatalf("sidebar must not render redundant bottom footer dock (+ Space / + Tab):\n%s", view)
	}
	if strings.Contains(h.RowText(0), "connected") {
		t.Fatalf("healthy TopBar should omit noisy 'connected' text, got %q", h.RowText(0))
	}

	// 1. Click inside pn_term -> focuses pn_term and forwards MouseMsg.
	termRect := m.paneRects["pn_term"]
	if termRect.W <= 0 || termRect.H <= 0 {
		t.Fatalf("invalid pn_term rect: %+v", termRect)
	}
	h.SendMouse(termRect.X+1, termRect.Y+1, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(termRect.X+1, termRect.Y+1, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.Store().FocusedPaneUID != "pn_term" {
		t.Fatalf("click pn_term focused = %q, want pn_term", m.Store().FocusedPaneUID)
	}
	if recs["pn_term"].mice == 0 {
		t.Fatal("expected click inside pn_term to forward MouseMsg to pane")
	}

	// 2. Drag the vertical 1-cell BSP divider -> calls Surface.SetSplitRatio.
	divs := m.splitView.LastLayout().Dividers
	if len(divs) < 2 {
		t.Fatalf("expected 2 BSP dividers in 3-pane main-left layout, got %d", len(divs))
	}
	vDiv := divs[0]
	dragX := vDiv.Rect.X + 8
	h.SendMouse(vDiv.Rect.X, vDiv.Rect.Y+2, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(dragX, vDiv.Rect.Y+2, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(dragX, vDiv.Rect.Y+2, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.splitRatios) == 0 {
		t.Fatal("expected dragging BSP divider to call Surface.SetSplitRatio")
	}
	lastReq := fb.splitRatios[len(fb.splitRatios)-1]
	if lastReq.Axis != "horizontal" || lastReq.LeftPaneID != 1 || lastReq.RightPaneID != 2 || lastReq.Ratio <= 0.5 {
		t.Fatalf("unexpected SetSplitRatio request: %+v", lastReq)
	}
	if math.Abs(lastReq.Ratio-0.5) < 0.05 {
		t.Fatalf("expected ratio shift > 0.05 from 0.5, got %v", lastReq.Ratio)
	}

	// 3. Drag HitSidebarEdge right -> updates ClientStore.SidebarWidth smoothly.
	h.Draw()
	edgeX := m.sidebarEdgeRect.X
	edgeY := m.sidebarEdgeRect.Y + 3
	hit, ok := h.HitAt(edgeX, edgeY)
	if !ok || hit.Kind != render.HitSidebarEdge {
		t.Fatalf("expected HitSidebarEdge at (%d,%d), got (%+v, %v)", edgeX, edgeY, hit, ok)
	}
	h.SendMouse(edgeX, edgeY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(36, edgeY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(36, edgeY, tcell.ButtonNone, tcell.ModNone)
	if m.Store().SidebarWidth != 36 {
		t.Fatalf("after sidebar edge drag width = %d, want 36", m.Store().SidebarWidth)
	}

	// 4. Click TopBar second tab (HitTab) -> switches tab.
	h.Draw()
	var tab2Hit render.HitTarget
	for _, tgt := range h.HitMap().Targets() {
		if tgt.Kind == render.HitTab && tgt.Index == 1 {
			tab2Hit = tgt
			break
		}
	}
	if tab2Hit.Rect.W == 0 {
		t.Fatal("expected second TopBar HitTab target")
	}
	h.SendMouse(tab2Hit.Rect.X+1, tab2Hit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(tab2Hit.Rect.X+1, tab2Hit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.Store().FocusedTabID != 11 || len(fb.switchTabs) == 0 {
		t.Fatalf("clicking TopBar tab 2 failed: focusedTab=%d calls=%+v", m.Store().FocusedTabID, fb.switchTabs)
	}
}

func TestCommandPaletteHelpModalLiveOSC2031ThemeAndClipboard(t *testing.T) {
	fb := newFakeBackend()
	var oscBuf bytes.Buffer
	var copied []string
	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.ThemeName = "auto"
		o.OSC52Writer = &oscBuf
		o.ClipboardCopy = func(s string) error {
			copied = append(copied, s)
			return nil
		}
	})
	ctx := context.Background()

	// 1. Live OSC 2031 ColorSchemeMsg switches theme when ThemeName == "auto".
	h.Send(runtime.ColorSchemeMsg{Dark: false})
	if m.Theme().IsDark || m.Theme().Name != "light" {
		t.Fatalf("expected light theme on ColorSchemeMsg{Dark:false}, got %+v", m.Theme().Name)
	}
	h.Send(runtime.ColorSchemeMsg{Dark: true})
	if !m.Theme().IsDark || m.Theme().Name != "dark" {
		t.Fatalf("expected dark theme on ColorSchemeMsg{Dark:true}, got %+v", m.Theme().Name)
	}

	// 2. Command Palette filtering & execution (^B : -> "sidebar" -> Enter).
	sendPrefix(h, tcell.KeyRune, ':', tcell.ModNone)
	if m.ActiveOverlay() != "palette" {
		t.Fatalf("expected palette overlay, got %q", m.ActiveOverlay())
	}
	for _, r := range "sidebar" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.Draw()
	if !strings.Contains(h.ViewText(), "Toggle Sidebar") {
		t.Fatalf("expected filtered palette to show 'Toggle Sidebar'")
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.ActiveOverlay() != "" || m.Store().SidebarOpen {
		t.Fatalf("expected palette execution to close overlay and toggle sidebar off: overlay=%q sidebar=%v", m.ActiveOverlay(), m.Store().SidebarOpen)
	}

	// 3. Keybinding Help modal (^B ?) renders 2-column table and closes on Esc.
	sendPrefix(h, tcell.KeyRune, '?', tcell.ModNone)
	if m.ActiveOverlay() != "help" {
		t.Fatalf("expected help modal, got %q", m.ActiveOverlay())
	}
	helpView := h.ViewText()
	for _, want := range []string{"Keybindings (^B Prefix)", "^B % / v", "^B z", "^B : / ^K", "^B d / Q"} {
		if !strings.Contains(helpView, want) {
			t.Fatalf("expected help modal to contain %q", want)
		}
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ActiveOverlay() != "" {
		t.Fatalf("expected Esc to close help modal, got %q", m.ActiveOverlay())
	}

	// 4. Clipboard helper writes OSC 52 + calls ClipboardCopy + shows "Copied N chars" toast.
	m.toasts.DefaultDuration = 100 * time.Millisecond
	recs["pn_agent"].copyOnKey = "c"
	h.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	h.Draw()
	wantB64 := base64.StdEncoding.EncodeToString([]byte("hello world"))
	if !strings.Contains(oscBuf.String(), wantB64) {
		t.Fatalf("expected OSC 52 output containing %q, got %q", wantB64, oscBuf.String())
	}
	if len(copied) != 1 || copied[0] != "hello world" {
		t.Fatalf("ClipboardCopy calls = %v, want [hello world]", copied)
	}
	if !strings.Contains(h.ViewText(), "Copied 11 chars") {
		t.Fatalf("expected 'Copied 11 chars' toast in view")
	}
	m.toasts.DefaultDuration = 10 * time.Millisecond

	// 5. OpenFile callback from pane focuses existing files pane and shows toast.
	recs["pn_agent"].openOnKey = "o"
	h.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.Store().FocusedPaneUID != "pn_files" {
		t.Fatalf("OpenFile focused = %q, want pn_files", m.Store().FocusedPaneUID)
	}

	// 6. Error toast on failed clipboard copy when only ClipboardCopy errors and no OSC52Writer.
	mErr := New(Options{
		Client: fb.client(),
		ClipboardCopy: func(string) error {
			return errors.New("clip unavailable")
		},
	})
	_ = mErr.copyText("abc")
	if len(mErr.toasts.Active(mErr.now())) == 0 {
		t.Fatal("expected error toast on failed clipboard copy")
	}
}

func TestRunWithReasonLiveProgramRaceSafeDetach(t *testing.T) {
	fb := newFakeBackend()
	fb.streamStartedCh = make(chan string, 8)
	mt := vt.NewMockTerm(vt.MockOptSize{X: 100, Y: 30})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	if err := scr.Init(); err != nil {
		t.Fatalf("scr.Init: %v", err)
	}
	defer scr.Fini()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type result struct {
		reason string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		r, runErr := RunWithReason(ctx, scr, Options{
			Client:      fb.client(),
			PaneFactory: DefaultPaneFactory(),
			ThemeName:   "auto",
			ModeLabel:   "v2/test",
			Version:     "test",
		})
		done <- result{reason: r, err: runErr}
	}()

	// Wait until events subscription starts, then send Ctrl+B d to detach cleanly.
	select {
	case <-fb.streamStartedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event subscription start")
	}
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone)

	select {
	case res := <-done:
		if res.err != nil || res.reason != "detach" {
			t.Fatalf("RunWithReason = (%q, %v), want ('detach', nil)", res.reason, res.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RunWithReason to exit cleanly")
	}
}

func TestStoreReconnectStateBadgesInTopBar(t *testing.T) {
	fb := newFakeBackend()
	_, h, _ := newTestWorkbench(t, fb, nil)

	h.Send(store.ReconnectStateMsg{State: store.ConnReconnecting, Attempt: 2})
	if !strings.Contains(h.RowText(0), "◐ reconnecting") {
		t.Fatalf("expected reconnecting badge in TopBar, got %q", h.RowText(0))
	}

	h.Send(store.ReconnectStateMsg{State: store.ConnDisconnected, Err: errors.New("lost")})
	if !strings.Contains(h.RowText(0), "✗ offline") {
		t.Fatalf("expected offline badge in TopBar, got %q", h.RowText(0))
	}
}
