package clientapp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

type domainViewsMock struct {
	mu           sync.Mutex
	expandedSeen [][]string
	filesFilter  string
	stagedOps    []appport.GitStageRequest
	commits      []string
	branchOps    []appport.GitBranchActionRequest
	worktrees    []appport.WorktreeInfo
	cfg          appport.ConfigSnapshot
	reloaded     int
	groups       []appport.GroupSummary
	members      []appport.GroupMemberSummary
	candidates   []appport.GroupCandidate
	messages     []appport.GroupMessageSummary
	lastTopic    string
}

func newDomainViewsMock() *domainViewsMock {
	return &domainViewsMock{
		worktrees: []appport.WorktreeInfo{
			{Path: "/repo", Branch: "main", IsMain: true, WorkspaceID: 1, WorkspaceRef: "w1"},
			{Path: "/repo/.worktrees/feat", Branch: "dodo/feat", IsMain: false, WorkspaceID: 2, WorkspaceRef: "w2"},
		},
		cfg: appport.ConfigSnapshot{
			ConfigPath:           "/tmp/config.json",
			UserName:             "alice",
			DefaultProvider:      "openai",
			DefaultModel:         "gpt-5",
			DefaultMode:          "auto",
			ThemeName:            "dodo",
			ThemeMode:            "dark",
			MouseCapture:         true,
			ActivityIcons:        "unicode",
			DesktopNotifications: "auto",
			TerminalScrollback:   5000,
			AvailableThemes:      []string{"dodo", "github-light", "auto"},
			Providers: []appport.ProviderSummary{
				{ID: "openai", Name: "OpenAI", Kind: "openai-responses", HasAPIKey: true, ModelCount: 2},
			},
			Models: []appport.ModelSummary{
				{ProviderID: "openai", ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000, IsDefault: true},
				{ProviderID: "openai", ModelID: "gpt-5-mini", Name: "GPT-5 Mini", ContextWindow: 128000},
			},
		},
		groups: []appport.GroupSummary{
			{ID: "grp_1", Name: "core", Topic: "separation", MemberCount: 1},
		},
		members: []appport.GroupMemberSummary{
			{ID: "mbr_1", GroupID: "grp_1", Alias: "codex", AgentID: "codex", Status: "online", PaneRef: "w1:t1:p1"},
		},
		candidates: []appport.GroupCandidate{
			{Kind: "pane", AgentID: "dodo", DisplayName: "Dodo", SuggestedAlias: "dodo", PaneUID: "pn_a1"},
		},
		messages: []appport.GroupMessageSummary{
			{Code: "gmsg_1", SenderAlias: "codex", Body: "ready to review"},
		},
	}
}

func (m *domainViewsMock) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	return appport.WorkspaceSnapshot{
		DaemonID:          "d-wb",
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_a1",
		Workspaces: []appport.WorkspaceInfo{
			{ID: 1, Ref: "w1", Title: "main", Branch: "main", Active: true, ActivePaneUID: "pn_a1"},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, PaneID: 1, UID: "pn_a1", Kind: "agent", Title: "Agent"},
		},
	}, nil
}

// FilesPort
func (m *domainViewsMock) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expandedSeen = append(m.expandedSeen, append([]string(nil), req.Expanded...))
	m.filesFilter = req.Filter
	entries := []appport.FilesTreeEntry{
		{Path: "/repo/pkg", RelPath: "pkg", Name: "pkg", Depth: 0, Dir: true, Expanded: len(req.Expanded) > 0},
	}
	if len(req.Expanded) > 0 {
		entries = append(entries, appport.FilesTreeEntry{Path: "/repo/pkg/app.go", RelPath: "pkg/app.go", Name: "app.go", Depth: 1})
	}
	entries = append(entries, appport.FilesTreeEntry{Path: "/repo/README.md", RelPath: "README.md", Name: "README.md", Depth: 0})
	return appport.FilesTreeResult{WorkspaceID: 1, Root: "/repo", Entries: entries}, nil
}

func (m *domainViewsMock) ReadFilePreview(_ context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	return appport.FilePreviewResult{
		WorkspaceID: 1, Root: "/repo", Path: "/repo/" + req.Path, RelPath: req.Path,
		Lines: []string{"package pkg", "func Main() {}"}, TotalLines: 2, StartLine: 1, Language: "go",
	}, nil
}

func (m *domainViewsMock) SearchFiles(_ context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	return appport.FileSearchResult{
		WorkspaceID: 1, Root: "/repo", Query: req.Query,
		Hits: []appport.FileSearchHit{{Path: "/repo/pkg/app.go", RelPath: "pkg/app.go", Line: 2, Text: "func Main() {}"}},
	}, nil
}

// GitPort
func (m *domainViewsMock) GitStatus(context.Context, appport.GitTargetRequest) (appport.GitStatusResult, error) {
	return appport.GitStatusResult{
		WorkspaceID: 1, Root: "/repo", Branch: "main", Ahead: 1,
		Files: []appport.GitFileStatus{{Path: "pkg/app.go", Worktree: "M", Changed: true}},
	}, nil
}
func (m *domainViewsMock) GitDiff(_ context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{WorkspaceID: 1, Path: req.Path, Staged: req.Staged, Diff: "@@ -1 +1 @@\n-old\n+new"}, nil
}
func (m *domainViewsMock) GitStage(_ context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	m.mu.Lock()
	m.stagedOps = append(m.stagedOps, req)
	m.mu.Unlock()
	return appport.GitActionResult{OK: true, Op: req.Op, Message: "ok:" + req.Op}, nil
}
func (m *domainViewsMock) GitCommit(_ context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	m.mu.Lock()
	m.commits = append(m.commits, req.Message)
	m.mu.Unlock()
	return appport.GitActionResult{OK: true, Op: "commit", Message: "Committed"}, nil
}
func (m *domainViewsMock) GitBranches(context.Context, appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	return appport.GitBranchesResult{
		WorkspaceID: 1, Root: "/repo",
		Branches: []appport.GitBranchInfo{
			{Name: "main", Current: true, Hash: "abc1234", Subject: "init"},
			{Name: "dev", Current: false, Hash: "def5678", Subject: "wip"},
		},
	}, nil
}
func (m *domainViewsMock) GitBranchAction(_ context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	m.mu.Lock()
	m.branchOps = append(m.branchOps, req)
	m.mu.Unlock()
	return appport.GitActionResult{OK: true, Op: req.Op, Branch: req.Name, Message: "branch:" + req.Op}, nil
}
func (m *domainViewsMock) GitLog(context.Context, appport.GitLogRequest) (appport.GitLogResult, error) {
	return appport.GitLogResult{
		WorkspaceID: 1, Root: "/repo",
		Commits: []appport.GitCommitSummary{{Hash: "abc1234", Author: "alice", Age: "1m", Subject: "init"}},
	}, nil
}
func (m *domainViewsMock) ListWorktrees(context.Context, appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.WorktreeListResult{Root: "/repo", Worktrees: append([]appport.WorktreeInfo(nil), m.worktrees...)}, nil
}
func (m *domainViewsMock) CreateWorktree(_ context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{ID: 3, Ref: "w3", Title: req.Name, Branch: "dodo/" + req.Name, IsWorktree: true}, nil
}
func (m *domainViewsMock) RemoveWorktree(_ context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true, Op: "remove_worktree", Message: "Removed " + req.Target}, nil
}

// ConfigPort
func (m *domainViewsMock) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg, nil
}
func (m *domainViewsMock) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.ThemeMode != nil {
		m.cfg.ThemeMode = *req.ThemeMode
	}
	if req.ThemeName != nil {
		m.cfg.ThemeName = *req.ThemeName
	}
	if req.DefaultProvider != nil {
		m.cfg.DefaultProvider = *req.DefaultProvider
	}
	if req.DefaultModel != nil {
		m.cfg.DefaultModel = *req.DefaultModel
	}
	if req.UserName != nil {
		m.cfg.UserName = *req.UserName
	}
	return m.cfg, nil
}
func (m *domainViewsMock) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	m.mu.Lock()
	m.reloaded++
	snap := m.cfg
	m.mu.Unlock()
	return snap, nil
}

// GroupPort + GroupMemberPort
func (m *domainViewsMock) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.GroupListResult{Groups: append([]appport.GroupSummary(nil), m.groups...)}, nil
}
func (m *domainViewsMock) GetGroup(context.Context, string, int) (appport.GroupDetailResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.GroupDetailResult{
		Group:    m.groups[0],
		Members:  append([]appport.GroupMemberSummary(nil), m.members...),
		Messages: append([]appport.GroupMessageSummary(nil), m.messages...),
	}, nil
}
func (m *domainViewsMock) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	g := appport.GroupSummary{ID: "grp_2", Name: req.Name}
	m.mu.Lock()
	m.groups = append(m.groups, g)
	m.mu.Unlock()
	return g, nil
}
func (m *domainViewsMock) PostGroupMessage(_ context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	msg := appport.GroupMessageSummary{Code: "gmsg_2", SenderAlias: "human", Body: req.Body}
	m.mu.Lock()
	m.messages = append(m.messages, msg)
	m.mu.Unlock()
	return appport.GroupPostResult{Message: &msg}, nil
}
func (m *domainViewsMock) StopGroup(context.Context, string) (int, error)  { return 1, nil }
func (m *domainViewsMock) ClearGroup(context.Context, string) (int, error) { return 1, nil }
func (m *domainViewsMock) ListGroupCandidates(context.Context, string) ([]appport.GroupCandidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]appport.GroupCandidate(nil), m.candidates...), nil
}
func (m *domainViewsMock) AddGroupMember(_ context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	mem := appport.GroupMemberSummary{ID: "mbr_2", GroupID: req.Group, Alias: req.Alias, AgentID: req.AgentID, Status: "online"}
	m.mu.Lock()
	m.members = append(m.members, mem)
	m.mu.Unlock()
	return mem, nil
}
func (m *domainViewsMock) RemoveGroupMember(_ context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []appport.GroupMemberSummary
	var removed appport.GroupMemberSummary
	for _, mem := range m.members {
		if mem.Alias == req.Alias {
			removed = mem
			continue
		}
		out = append(out, mem)
	}
	m.members = out
	return removed, nil
}
func (m *domainViewsMock) UpdateGroupTopic(_ context.Context, _, topic string) (appport.GroupSummary, error) {
	m.mu.Lock()
	m.lastTopic = topic
	m.groups[0].Topic = topic
	g := m.groups[0]
	m.mu.Unlock()
	return g, nil
}
func (m *domainViewsMock) ArchiveGroup(_ context.Context, _ string, archive bool) (appport.GroupSummary, error) {
	m.mu.Lock()
	m.groups[0].Archived = archive
	g := m.groups[0]
	m.mu.Unlock()
	return g, nil
}
func (m *domainViewsMock) DeleteGroup(context.Context, string) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: "grp_1"}, nil
}
func (m *domainViewsMock) WakeGroupMembers(_ context.Context, g string, _ []string) (appport.GroupWakeResult, error) {
	return appport.GroupWakeResult{GroupID: g, AlreadyOnline: 1}, nil
}
func (m *domainViewsMock) HideGroupMembers(_ context.Context, g string, _ []string) (appport.GroupHideResult, error) {
	return appport.GroupHideResult{GroupID: g, AlreadyHidden: 1}, nil
}

func TestClientAppWorkbenchDomainViewsKeyboardAndRender(t *testing.T) {
	ctx := context.Background()
	scr := newMockScreen(t, 110, 30)
	mock := newDomainViewsMock()

	app := New(Options{
		ClientID: "c-dom",
		Screen:   scr,
		Client: appport.WorkbenchClient{
			Queries:      mock,
			Files:        mock,
			Git:          mock,
			Config:       mock,
			Groups:       mock,
			GroupMembers: mock,
		},
	})
	if err := app.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Key '8' opens Files view, Enter toggles dir, Down previews file, Draw renders preview.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "8", tcell.ModNone))
	if app.ViewState().ActiveView != ViewFiles {
		t.Fatalf("expected ViewFiles on key 8, got %q", app.ViewState().ActiveView)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	tree, prev, _ := app.FilesState()
	if len(tree.Entries) != 3 || prev.RelPath != "pkg/app.go" {
		t.Fatalf("expected expanded tree (3 entries) & preview pkg/app.go, got entries=%d prev=%q", len(tree.Entries), prev.RelPath)
	}
	app.Draw()
	if txt := screenDump(scr); !strings.Contains(txt, "pkg/app.go") || !strings.Contains(txt, "func Main()") {
		t.Fatalf("Files render missing expected content:\n%s", txt)
	}

	// 2. Key '9' opens Git view, 's' stages file, 'Tab' switches to branches, Down+Enter switches branch.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "9", tcell.ModNone))
	if app.ViewState().ActiveView != ViewGit {
		t.Fatalf("expected ViewGit on key 9, got %q", app.ViewState().ActiveView)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "s", tcell.ModNone))
	if len(mock.stagedOps) != 1 || mock.stagedOps[0].Op != "stage" {
		t.Fatalf("expected stage op on 's', got %+v", mock.stagedOps)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if len(mock.branchOps) != 1 || mock.branchOps[0].Op != "switch" || mock.branchOps[0].Name != "dev" {
		t.Fatalf("expected branch switch to dev, got %+v", mock.branchOps)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "w", tcell.ModNone))
	app.Draw()
	if txt := screenDump(scr); !strings.Contains(txt, "[main]") || !strings.Contains(txt, "[wt]") {
		t.Fatalf("Worktrees tab render missing entries:\n%s", txt)
	}

	// 3. Key '0' opens Settings view, 'm' switches to Models, Down+Enter selects second model, 'r' reloads.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "0", tcell.ModNone))
	if app.ViewState().ActiveView != ViewSettings {
		t.Fatalf("expected ViewSettings on key 0, got %q", app.ViewState().ActiveView)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if snap := app.ConfigSnapshot(); snap.DefaultModel != "gpt-5-mini" {
		t.Fatalf("expected default model gpt-5-mini after Enter, got %+v", snap)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone))
	if mock.reloaded != 1 {
		t.Fatalf("expected 1 reload call on 'r', got %d", mock.reloaded)
	}
	app.Draw()
	if txt := screenDump(scr); !strings.Contains(txt, "Settings & Models") || !strings.Contains(txt, "gpt-5-mini") {
		t.Fatalf("Settings render missing content:\n%s", txt)
	}

	// 4. Key '7' opens Groups view, 'a' shows candidates, Enter adds candidate, Tab focuses members, 'x' removes member.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "7", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if det := app.GroupDetail(); len(det.Members) != 2 {
		t.Fatalf("expected 2 members after adding candidate, got %+v", det.Members)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	if det := app.GroupDetail(); len(det.Members) != 1 {
		t.Fatalf("expected 1 member after removing selected member, got %+v", det.Members)
	}
	app.Draw()
	if txt := screenDump(scr); !strings.Contains(txt, "#core") || !strings.Contains(txt, "ready to review") {
		t.Fatalf("Groups render missing content:\n%s", txt)
	}
}
