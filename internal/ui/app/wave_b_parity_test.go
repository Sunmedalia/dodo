package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type fakeWaveBPorts struct {
	appport.InboxPort
	appport.GroupPort
	appport.GroupMemberPort
	appport.TaskPort

	mu sync.Mutex

	// Inbox
	unreadCount int
	sentInbox   []appport.InboxSendRequest

	// Groups
	groups        []appport.GroupSummary
	createdGroups []appport.GroupCreateRequest

	// Tasks
	runs          []appport.RunSummary
	diffCalls     []string
	integrateReqs [][2]string
	verifyCalls   []string
	gateRes       [][2]string
	retryCalls    [][3]string
	stopCalls     []string

	// Restore
	restoreStatus   appport.RestoreStatus
	retryRestores   int
	restoreNowCalls int
	disposals       []string

	// Diagnostics
	diag appport.DiagnosticsSummary

	// Scripts
	scripts    appport.ScriptsListResult
	ports      appport.PortsListResult
	runScripts []appport.RunScriptRequest
}

// InboxPort overrides
func (f *fakeWaveBPorts) ListInbox(context.Context, appport.InboxListRequest) (appport.InboxListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.InboxListResult{Unread: f.unreadCount, Total: f.unreadCount}, nil
}
func (f *fakeWaveBPorts) SendInboxMessage(_ context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentInbox = append(f.sentInbox, req)
	f.unreadCount++
	return appport.InboxMessageResult{Message: &appport.InboxMessage{ID: 1, Title: req.Title, Body: req.Body}}, nil
}

// GroupPort overrides
func (f *fakeWaveBPorts) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GroupListResult{Groups: append([]appport.GroupSummary(nil), f.groups...)}, nil
}
func (f *fakeWaveBPorts) GetGroup(_ context.Context, groupRef string, _ int) (appport.GroupDetailResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.groups {
		if g.ID == groupRef || g.Name == groupRef {
			return appport.GroupDetailResult{Group: g}, nil
		}
	}
	return appport.GroupDetailResult{}, nil
}
func (f *fakeWaveBPorts) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createdGroups = append(f.createdGroups, req)
	g := appport.GroupSummary{ID: "grp-new", Name: req.Name, Topic: req.Topic}
	f.groups = append(f.groups, g)
	return g, nil
}

// TaskPort overrides
func (f *fakeWaveBPorts) ListRuns(context.Context) ([]appport.RunSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.RunSummary(nil), f.runs...), nil
}
func (f *fakeWaveBPorts) DiffRun(_ context.Context, runID string) (appport.RunActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diffCalls = append(f.diffCalls, runID)
	return appport.RunActionResult{RunID: runID, TreeHash: "tree-hash-99", Output: "+added line from worker"}, nil
}
func (f *fakeWaveBPorts) IntegrateRun(_ context.Context, runID, expectedTreeHash string) (appport.RunActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.integrateReqs = append(f.integrateReqs, [2]string{runID, expectedTreeHash})
	return appport.RunActionResult{RunID: runID}, nil
}
func (f *fakeWaveBPorts) VerifyRun(_ context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyCalls = append(f.verifyCalls, req.RunID)
	return appport.RunActionResult{RunID: req.RunID, Verification: &appport.VerificationSummary{Passed: true}}, nil
}
func (f *fakeWaveBPorts) ResolveGate(_ context.Context, gateID, choice string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gateRes = append(f.gateRes, [2]string{gateID, choice})
	return nil
}
func (f *fakeWaveBPorts) RetryTask(_ context.Context, runID, taskID, agent string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryCalls = append(f.retryCalls, [3]string{runID, taskID, agent})
	return nil
}
func (f *fakeWaveBPorts) StopWorker(_ context.Context, workerID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls = append(f.stopCalls, workerID)
	return nil
}

// SessionRestorePort
func (f *fakeWaveBPorts) RestoreReport(context.Context) (appport.RestoreStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.restoreStatus, nil
}
func (f *fakeWaveBPorts) RestoreSession(context.Context) (appport.RestoreStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restoreNowCalls++
	return f.restoreStatus, nil
}
func (f *fakeWaveBPorts) RetryFailedRestore(context.Context) (appport.RestoreStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryRestores++
	return f.restoreStatus, nil
}
func (f *fakeWaveBPorts) DisposeSession(_ context.Context, action string) (appport.SessionDisposeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disposals = append(f.disposals, action)
	return appport.SessionDisposeResult{Action: action, Message: "ok"}, nil
}

// DiagnosticsPort
func (f *fakeWaveBPorts) Diagnostics(context.Context) (appport.DiagnosticsSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.diag, nil
}

// ScriptsPort
func (f *fakeWaveBPorts) ListScripts(context.Context, string) (appport.ScriptsListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.scripts, nil
}
func (f *fakeWaveBPorts) RunScript(_ context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runScripts = append(f.runScripts, req)
	return appport.RunScriptResult{Script: appport.ScriptInfo{Name: req.Name}}, nil
}
func (f *fakeWaveBPorts) ListPorts(context.Context, string) (appport.PortsListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ports, nil
}

func TestWaveBOpsModalsSidebarGroupsAndInboxBadge(t *testing.T) {
	fb := newFakeBackend()
	wp := &fakeWaveBPorts{
		unreadCount: 3,
		groups: []appport.GroupSummary{
			{ID: "grp-1", Name: "architecture", MemberCount: 2, MsgCount: 4},
		},
		runs: []appport.RunSummary{
			{
				ID:     "run-1",
				Title:  "Wave B Audit",
				Status: "running",
				Tasks: []appport.TaskSummary{
					{
						ID:       "task-1",
						Title:    "Review changes",
						Status:   "waiting_gate",
						Agent:    "codex",
						WorkerID: "wrk-1",
						Gates: []appport.GateSummary{
							{ID: "gate-1", Question: "Approve migration?", Options: []string{"approve", "reject"}},
						},
					},
				},
			},
		},
		restoreStatus: appport.RestoreStatus{
			Path:          "/tmp/session.json",
			PauseAutoSave: true,
			Report: &appport.RestoreReport{
				Succeeded: 3,
				Failed:    1,
				Items: []appport.RestoreReportItem{
					{Category: "pane", Label: "Term 2", Status: "failed", Detail: "cwd missing"},
				},
			},
		},
		diag: appport.DiagnosticsSummary{
			Version:     "0.9.0-test",
			DaemonID:    "daemon-4242",
			ProjectName: "dodo",
			Workspaces:  1,
		},
		scripts: appport.ScriptsListResult{
			WorkspaceTrusted: false,
			Scripts: []appport.ScriptInfo{
				{Name: "test", Cmd: "go test ./...", Source: "Makefile", Trusted: false},
				{Name: "dev", Cmd: "npm run dev", Source: "package.json", Trusted: true},
			},
		},
		ports: appport.PortsListResult{
			Ports: []appport.PortInfo{{Port: 3000, Process: "node", URL: "http://127.0.0.1:3000"}},
		},
	}

	client := fb.client()
	client.Inbox = wp
	client.Groups = wp
	client.GroupMembers = wp
	client.Tasks = wp
	client.Restore = wp
	client.Diagnostics = wp
	client.Scripts = wp

	var copiedText string
	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
		ClipboardCopy: func(text string) error {
			copiedText = text
			return nil
		},
	})
	m.toasts.DefaultDuration = 10 * time.Millisecond
	h := runtime.NewTestHarness(m, 140, 40)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 40})
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Draw()

	// 0. Startup restore check auto-opens the Restore modal when Failed > 0 or PauseAutoSave=true.
	if m.ActiveOverlay() != "ops" || !strings.Contains(h.ViewText(), "Term 2") {
		t.Fatalf("expected startup restore check to auto-open Restore modal with 'Term 2', overlay=%q view:\n%s", m.ActiveOverlay(), h.ViewText())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.Draw()

	// 1. Unread Inbox badge ("✉ 3") is rendered in StatusBar when unread > 0.
	if !strings.Contains(h.ViewText(), "✉ 3") {
		t.Fatalf("expected StatusBar to display unread Inbox badge '✉ 3':\n%s", h.ViewText())
	}

	// 2. Stacked sidebar renders loaded groups immediately (and tabs mode exposes sidebar:mode:groups).
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "#architecture") {
		t.Fatalf("expected stacked sidebar Groups section to render '#architecture':\n%s", h.ViewText())
	}
	m.sidebarLayout = sidebarLayoutTabs
	h.Draw()
	var groupsTabX, groupsTabY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:mode:groups" {
			groupsTabX, groupsTabY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if groupsTabX == 0 && groupsTabY == 0 {
		t.Fatal("expected sidebar:mode:groups hit target in tabs layout")
	}
	h.SendMouse(groupsTabX, groupsTabY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(groupsTabX, groupsTabY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "#architecture") {
		t.Fatalf("expected sidebar Groups mode to render '#architecture':\n%s", h.ViewText())
	}

	// 3. Tasks & Runs Ops Modal (^B O) -> diff ('d'), integrate ('i'), verify ('v'), gate ('g').
	sendPrefix(h, tcell.KeyRune, 'O', tcell.ModShift)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Wave B Audit") || !strings.Contains(h.ViewText(), "Approve migration?") {
		t.Fatalf("expected Tasks modal to render run and gate:\n%s", h.ViewText())
	}
	// Diff run ('d'), exit diff ('Esc'), integrate ('i'), verify ('v').
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "+added line from worker") {
		t.Fatalf("expected diff overlay in Tasks modal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'i', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyRune, 'v', tcell.ModNone)
	h.DrainCmds(ctx)
	// Select task row ('j') -> resolve gate ('g' opens form), retry ('r' opens agent form + confirm), stop worker ('x' opens confirm).
	h.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'g', tcell.ModNone)
	if m.ActiveOverlay() != "form" {
		t.Fatalf("expected 'g' in tasks list to open gate prompt form, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	if m.ActiveOverlay() != "form" {
		t.Fatalf("expected 'r' in tasks list to open retry agent form, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.ActiveOverlay() != "confirm" {
		t.Fatalf("expected retry form submit to open retry confirm modal, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)

	h.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	if m.ActiveOverlay() != "confirm" {
		t.Fatalf("expected 'x' in tasks list to open stop worker confirm modal, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	wp.mu.Lock()
	if len(wp.diffCalls) != 1 || len(wp.integrateReqs) != 1 || wp.integrateReqs[0][1] != "tree-hash-99" ||
		len(wp.verifyCalls) != 1 || len(wp.gateRes) != 1 || wp.gateRes[0][0] != "gate-1" ||
		len(wp.retryCalls) != 1 || len(wp.stopCalls) != 1 {
		t.Fatalf("tasks modal actions incomplete: diff=%v int=%v ver=%v gate=%v retry=%v stop=%v",
			wp.diffCalls, wp.integrateReqs, wp.verifyCalls, wp.gateRes, wp.retryCalls, wp.stopCalls)
	}
	wp.mu.Unlock()

	// 4. Diagnostics modal (^B D) -> renders version/daemon, 'y' copies report, 's' jumps to Restore modal.
	sendPrefix(h, tcell.KeyRune, 'D', tcell.ModShift)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "0.9.0-test") || !strings.Contains(h.ViewText(), "daemon-4242") {
		t.Fatalf("expected Diagnostics modal to render version and daemon ID:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	if !strings.Contains(copiedText, "0.9.0-test") {
		t.Fatalf("expected 'y' in Diagnostics modal to copy report, got %q", copiedText)
	}

	// 5. Session Restore modal ('s' from Diagnostics) -> 'r' retry, 'R' restore now, 'K' keep, 'b' backup_and_clear, 'u' resume_autosave.
	h.SendKey(tcell.KeyRune, 's', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Term 2") {
		t.Fatalf("expected Restore modal to show failure 'Term 2':\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyRune, 'R', tcell.ModShift)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyRune, 'K', tcell.ModShift)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyRune, 'b', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyRune, 'u', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	wp.mu.Lock()
	if wp.retryRestores != 1 || wp.restoreNowCalls != 1 ||
		len(wp.disposals) != 3 || wp.disposals[0] != "keep" || wp.disposals[1] != "backup_and_clear" || wp.disposals[2] != "resume_autosave" {
		t.Fatalf("unexpected restore actions: retries=%d restoreNow=%d disposals=%v", wp.retryRestores, wp.restoreNowCalls, wp.disposals)
	}
	wp.mu.Unlock()

	// 6. Scripts & Ports modal (^B B) -> untrusted script opens ConfirmModal, confirming runs it.
	sendPrefix(h, tcell.KeyRune, 'B', tcell.ModShift)
	h.DrainCmds(ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "go test ./...") || !strings.Contains(h.ViewText(), "3000") {
		t.Fatalf("expected Scripts modal to show script and port:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // Untrusted "test" script -> confirm modal
	h.Draw()
	if m.ActiveOverlay() != "confirm" {
		t.Fatalf("expected untrusted script to open confirm modal, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	wp.mu.Lock()
	if len(wp.runScripts) != 1 || wp.runScripts[0].Name != "test" || !wp.runScripts[0].AllowUntrustedRun {
		t.Fatalf("expected confirmed script run for 'test', got %+v", wp.runScripts)
	}
	wp.mu.Unlock()
}
