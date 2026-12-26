package server_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/tui/clientapp"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func newSimScreen(t *testing.T, w, h int) tcell.Screen {
	t.Helper()
	scr, err := tcell.NewTerminfoScreenFromTty(vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)}))
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	if err := scr.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	t.Cleanup(scr.Fini)
	return scr
}

func dumpSimScreen(scr tcell.Screen) string {
	w, h := scr.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			str, _, _ := scr.Get(x, y)
			if str == "" {
				str = " "
			}
			b.WriteString(str)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestHeadlessServerRPCClientAppWorkbenchDomainsE2E(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon transport unsupported on this platform")
	}
	ctx := context.Background()

	// 1. Create a real Git repo with nested directories, text & binary files, and an initial commit.
	repoDir := t.TempDir()
	runGitCmd(t, repoDir, "init", "-b", "main")
	runGitCmd(t, repoDir, "config", "user.name", "Test User")
	runGitCmd(t, repoDir, "config", "user.email", "test@example.com")
	runGitCmd(t, repoDir, "config", "commit.gpgsign", "false")
	if err := os.MkdirAll(filepath.Join(repoDir, "pkg", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Dodo Workbench\nHello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg", "alpha", "service.go"), []byte("package alpha\n\nfunc Greet() string {\n\treturn \"workbench-needle\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "bin.dat"), []byte{0x00, 0x01, 0x02, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", ".")
	runGitCmd(t, repoDir, "commit", "-m", "initial commit")

	// 2. Create a real config file with providers & models (and an API key secret that must stay redacted).
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.UserName = "alice"
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {
			Kind:    "openai-responses",
			Name:    "OpenAI",
			BaseURL: "https://api.openai.com/v1",
			Headers: map[string]string{
				"Authorization": "Bearer super-secret-header-token",
				"X-Tenant":      "${env:TENANT_ID}",
			},
			Models: []config.ModelConfig{
				{ID: "gpt-5", Name: "GPT-5", ContextWindow: 128000},
				{ID: "gpt-5-mini", Name: "GPT-5 Mini", ContextWindow: 128000},
			},
		},
		"anthropic": {
			Kind:    "anthropic",
			Name:    "Anthropic",
			BaseURL: "https://api.anthropic.com",
			Models: []config.ModelConfig{
				{ID: "claude-sonnet", Name: "Claude Sonnet", ContextWindow: 200000},
			},
		},
	}
	cfg.AgentSecrets = map[string]string{"openai": "sk-super-secret-value-never-leak"}
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Start a pure headless backend server (DaemonHost + daemon.Server, ZERO tui.App).
	sock, meta := testParityEndpoint(t, cfgPath, "e2e-wb-1")
	backend := &focusCaptureBackend{}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         repoDir,
		Config:       cfg,
		AgentBackend: backend,
		DaemonID:     "e2e-wb-1",
		DaemonSock:   sock,
		SkipTermPTY:  true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("e2e-wb-1", sock, meta, cfgPath, "test", repoDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager: mgr,
		Server:  srv,
		Config:  cfg,
	})
	host.InstallHandlers()
	srv.Start(0)

	hostCtx, cancelHost := context.WithCancel(ctx)
	hostDone := make(chan error, 1)
	go func() { hostDone <- host.RunHeadless(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	local := server.NewLocalAppClient(mgr)
	rpcA := client.NewRPCClient(sock, client.Options{ClientID: "client-A"})
	rpcB := client.NewRPCClient(sock, client.Options{ClientID: "client-B"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := rpcA.Queries.ListWorkspaces(ctx); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	scrA := newSimScreen(t, 120, 32)
	scrB := newSimScreen(t, 120, 32)
	appA := clientapp.New(clientapp.Options{ClientID: "client-A", Client: rpcA, Screen: scrA})
	appB := clientapp.New(clientapp.Options{ClientID: "client-B", Client: rpcB, Screen: scrB})
	if err := appA.Refresh(ctx); err != nil {
		t.Fatalf("appA.Refresh: %v", err)
	}
	if err := appB.Refresh(ctx); err != nil {
		t.Fatalf("appB.Refresh: %v", err)
	}

	// =========================================================================
	// A. FILES DOMAIN: Parity + Security + Multi-Client Isolation + clientapp UI
	// =========================================================================
	locTree, err := local.Files.ListFilesTree(ctx, appport.FilesTreeRequest{WorkspaceID: 1})
	if err != nil {
		t.Fatalf("local ListFilesTree: %v", err)
	}
	remTree, err := rpcA.Files.ListFilesTree(ctx, appport.FilesTreeRequest{WorkspaceID: 1})
	if err != nil {
		t.Fatalf("remote ListFilesTree: %v", err)
	}
	if len(locTree.Entries) != len(remTree.Entries) || len(remTree.Entries) == 0 {
		t.Fatalf("files tree parity mismatch: local=%d remote=%d", len(locTree.Entries), len(remTree.Entries))
	}

	// Security: workspace root escape must fail with CodeInvalidArgument on both local and remote.
	if _, err := local.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{WorkspaceID: 1, Path: "../outside.txt"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("local path escape err = %v, want CodeInvalidArgument", err)
	}
	if _, err := rpcA.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{WorkspaceID: 1, Path: "../outside.txt"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("remote path escape err = %v, want CodeInvalidArgument", err)
	}
	if _, err := rpcA.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{WorkspaceID: 1, Path: "does-not-exist.go"}); !appport.IsCode(err, appport.CodeNotFound) {
		t.Fatalf("remote missing file err = %v, want CodeNotFound", err)
	}
	binPrev, err := rpcA.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{WorkspaceID: 1, Path: "bin.dat"})
	if err != nil || !binPrev.Binary {
		t.Fatalf("expected binary preview for bin.dat, got %+v err=%v", binPrev, err)
	}

	// Client A opens Files view, expands pkg/ and searches for "workbench-needle";
	// Client B stays unexpanded independently.
	appA.SetView(clientapp.ViewFiles)
	appB.SetView(clientapp.ViewFiles)
	if err := appA.RefreshFiles(ctx); err != nil {
		t.Fatalf("appA.RefreshFiles: %v", err)
	}
	if err := appB.RefreshFiles(ctx); err != nil {
		t.Fatalf("appB.RefreshFiles: %v", err)
	}
	// Expand "pkg" on client A (first entry is directory "pkg" because dirs sort first).
	if err := appA.ToggleSelectedFileOrDir(ctx); err != nil {
		t.Fatalf("appA ToggleSelectedFileOrDir: %v", err)
	}
	treeA, _, _ := appA.FilesState()
	treeB, _, _ := appB.FilesState()
	if len(treeA.Entries) <= len(treeB.Entries) {
		t.Fatalf("expected client A expanded tree (%d) > client B collapsed tree (%d)", len(treeA.Entries), len(treeB.Entries))
	}
	if err := appA.SearchWorkspaceFiles(ctx, "workbench-needle"); err != nil {
		t.Fatalf("appA.SearchWorkspaceFiles: %v", err)
	}
	_, prevA, srA := appA.FilesState()
	if len(srA.Hits) != 1 || !strings.HasSuffix(srA.Hits[0].RelPath, "pkg/alpha/service.go") {
		t.Fatalf("expected 1 search hit in pkg/alpha/service.go, got %+v", srA.Hits)
	}
	if prevA.RelPath != "pkg/alpha/service.go" || !strings.Contains(strings.Join(prevA.Lines, "\n"), "workbench-needle") {
		t.Fatalf("expected auto-preview of top search hit, got %+v", prevA)
	}
	appA.Draw()
	if out := dumpSimScreen(scrA); !strings.Contains(out, "workbench-needle") || !strings.Contains(out, "pkg/alpha/service.go") {
		t.Fatalf("expected rendered Files screen to display search hit and preview, got:\n%s", out)
	}

	// =========================================================================
	// B. GIT & WORKTREE DOMAIN: Stage, Diff, Commit, Branches, Log, Worktrees
	// =========================================================================
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Dodo Workbench\nHello E2E\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	appA.SetView(clientapp.ViewGit)
	if err := appA.RefreshGit(ctx); err != nil {
		t.Fatalf("appA.RefreshGit: %v", err)
	}
	stA, _, _, _ := appA.GitState()
	if stA.Branch != "main" || len(stA.Files) != 1 || stA.Files[0].Path != "README.md" {
		t.Fatalf("unexpected git status: %+v", stA)
	}
	// Parity with local GitStatus & GitDiff.
	locSt, err := local.Git.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: 1})
	if err != nil || locSt.Branch != stA.Branch || len(locSt.Files) != len(stA.Files) {
		t.Fatalf("local/remote GitStatus mismatch: local=%+v remote=%+v err=%v", locSt, stA, err)
	}
	diffRes, err := rpcA.Git.GitDiff(ctx, appport.GitDiffRequest{WorkspaceID: 1, Path: "README.md"})
	if err != nil || !strings.Contains(diffRes.Diff, "+Hello E2E") {
		t.Fatalf("GitDiff expected +Hello E2E, got %+v err=%v", diffRes, err)
	}
	appA.Draw()
	if out := dumpSimScreen(scrA); !strings.Contains(out, "README.md") || !strings.Contains(out, "+Hello E2E") {
		t.Fatalf("expected rendered Git screen to show README.md and diff, got:\n%s", out)
	}

	// Stage -> Commit -> Verify clean status and new log entry.
	if err := appA.StageToggleSelectedGitFile(ctx); err != nil {
		t.Fatalf("StageToggleSelectedGitFile: %v", err)
	}
	stStaged, _, _, _ := appA.GitState()
	if len(stStaged.Files) != 1 || !stStaged.Files[0].Staged {
		t.Fatalf("expected README.md staged, got %+v", stStaged.Files)
	}
	if err := appA.CommitGitChanges(ctx, "e2e update readme"); err != nil {
		t.Fatalf("CommitGitChanges: %v", err)
	}
	if err := appA.SetGitTab(ctx, "log"); err != nil {
		t.Fatalf("SetGitTab(log): %v", err)
	}
	stClean, _, lgA, _ := appA.GitState()
	if len(stClean.Files) != 0 {
		t.Fatalf("expected clean tree after commit, got %+v", stClean.Files)
	}
	if len(lgA.Commits) < 2 || lgA.Commits[0].Subject != "e2e update readme" {
		t.Fatalf("expected new commit at top of log, got %+v", lgA.Commits)
	}

	// Branch create + switch + list + switch back.
	if err := appA.CreateGitBranch(ctx, "feature/e2e", true); err != nil {
		t.Fatalf("CreateGitBranch: %v", err)
	}
	if err := appA.SetGitTab(ctx, "branches"); err != nil {
		t.Fatalf("SetGitTab(branches): %v", err)
	}
	stBranch, brA, _, _ := appA.GitState()
	if stBranch.Branch != "feature/e2e" || len(brA.Branches) < 2 {
		t.Fatalf("expected current branch feature/e2e, got status=%+v branches=%+v", stBranch, brA.Branches)
	}
	if _, err := rpcA.Git.GitBranchAction(ctx, appport.GitBranchActionRequest{WorkspaceID: 1, Op: "switch", Name: "main"}); err != nil {
		t.Fatalf("switch back to main: %v", err)
	}

	// Worktree create -> list -> remove (and reject removing main worktree).
	wtWS, err := appA.CreateWorktreeWorkspace(ctx, "wt-alpha")
	if err != nil || !wtWS.IsWorktree || wtWS.ID == 0 {
		t.Fatalf("CreateWorktreeWorkspace: %+v err=%v", wtWS, err)
	}
	if err := appA.SetGitTab(ctx, "worktrees"); err != nil {
		t.Fatalf("SetGitTab(worktrees): %v", err)
	}
	_, _, _, wtList := appA.GitState()
	if len(wtList.Worktrees) < 2 {
		t.Fatalf("expected >= 2 worktrees after create, got %+v", wtList.Worktrees)
	}
	// Refusing to remove main repo worktree.
	if _, err := rpcA.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: repoDir}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument removing main worktree, got %v", err)
	}
	// Removing isolated worktree cleanly closes workspace and removes worktree directory.
	if _, err := rpcA.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: wtWS.Ref, Force: true}); err != nil {
		t.Fatalf("RemoveWorktree(%s): %v", wtWS.Ref, err)
	}
	_ = appA.SelectWorkspace(ctx, 1)

	// =========================================================================
	// C. SETTINGS & MODELS DOMAIN: Redaction, Update, Persist, Reload, clientapp
	// =========================================================================
	appA.SetView(clientapp.ViewSettings)
	if err := appA.RefreshConfig(ctx); err != nil {
		t.Fatalf("appA.RefreshConfig: %v", err)
	}
	cfgSnap := appA.ConfigSnapshot()
	rawSnap, _ := json.Marshal(cfgSnap)
	if strings.Contains(string(rawSnap), "sk-super-secret-value-never-leak") {
		t.Fatal("ConfigSnapshot leaked secret API key value!")
	}
	if strings.Contains(string(rawSnap), "super-secret-header-token") {
		t.Fatal("ConfigSnapshot leaked literal provider Authorization header value!")
	}
	for _, p := range cfgSnap.Providers {
		if p.ID == "openai" {
			if p.Headers["Authorization"] != "[REDACTED]" {
				t.Fatalf("expected Authorization header redacted, got %q", p.Headers["Authorization"])
			}
			if p.Headers["X-Tenant"] != "${env:TENANT_ID}" {
				t.Fatalf("expected ${env:...} header reference preserved, got %q", p.Headers["X-Tenant"])
			}
		}
	}

	// Ecosystem validation guardrails: relative set_tool & relative add_trusted_folder must be rejected.
	if advCfg, ok := local.Config.(appport.ConfigAdvancedPort); ok {
		if _, err := advCfg.MutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "set_tool", Key: "git", Value: "relative/git"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
			t.Fatalf("set_tool relative path err = %v, want CodeInvalidArgument", err)
		}
		if _, err := advCfg.MutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "add_trusted_folder", Value: "."}); !appport.IsCode(err, appport.CodeInvalidArgument) {
			t.Fatalf("add_trusted_folder relative path err = %v, want CodeInvalidArgument", err)
		}
		if _, err := advCfg.MutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "set_theme_override", Key: "accent", Value: "#112233"}); err != nil {
			t.Fatalf("set_theme_override(accent) failed: %v", err)
		}
		if _, err := advCfg.MutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "set_theme_override", Key: "warning", Value: "#445566"}); err != nil {
			t.Fatalf("set_theme_override(warning) failed: %v", err)
		}
	}
	if cfgSnap.UserName != "alice" || len(cfgSnap.Providers) != 2 || len(cfgSnap.Models) != 3 {
		t.Fatalf("unexpected ConfigSnapshot: user=%q providers=%d models=%d", cfgSnap.UserName, len(cfgSnap.Providers), len(cfgSnap.Models))
	}
	hasOpenAIKey := false
	for _, p := range cfgSnap.Providers {
		if p.ID == "openai" && p.HasAPIKey {
			hasOpenAIKey = true
		}
	}
	if !hasOpenAIKey {
		t.Fatalf("expected openai HasAPIKey=true in redacted summary, got %+v", cfgSnap.Providers)
	}

	// Update settings + persist via clientapp over RPC, verify clientapp switches theme and disk persists.
	newUser := "bob"
	lightMode := "light"
	newProv := "anthropic"
	newMod := "claude-sonnet"
	updated, err := appA.UpdateSetting(ctx, appport.ConfigUpdateRequest{
		UserName:        &newUser,
		ThemeMode:       &lightMode,
		DefaultProvider: &newProv,
		DefaultModel:    &newMod,
		Persist:         true,
	})
	if err != nil {
		t.Fatalf("UpdateSetting: %v", err)
	}
	if updated.UserName != "bob" || updated.ThemeMode != "light" || updated.DefaultProvider != "anthropic" || updated.DefaultModel != "claude-sonnet" {
		t.Fatalf("unexpected updated config snapshot: %+v", updated)
	}
	if !appA.Theme().IsLight {
		t.Fatal("expected clientapp to switch to LightTheme when ThemeMode updated to light")
	}
	// Reload from disk and verify persisted values survived reload!
	reloaded, err := appA.ReloadServerConfig(ctx)
	if err != nil {
		t.Fatalf("ReloadServerConfig: %v", err)
	}
	if reloaded.UserName != "bob" || reloaded.DefaultProvider != "anthropic" || reloaded.DefaultModel != "claude-sonnet" {
		t.Fatalf("persisted config did not survive reload: %+v", reloaded)
	}
	// Invalid scrollback must return CodeInvalidArgument on both local and remote.
	badScroll := 10
	if _, err := local.Config.UpdateConfig(ctx, appport.ConfigUpdateRequest{TerminalScrollback: &badScroll}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("local invalid scrollback err = %v, want CodeInvalidArgument", err)
	}
	if _, err := rpcA.Config.UpdateConfig(ctx, appport.ConfigUpdateRequest{TerminalScrollback: &badScroll}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("remote invalid scrollback err = %v, want CodeInvalidArgument", err)
	}
	appA.Draw()
	if out := dumpSimScreen(scrA); !strings.Contains(out, "Settings & Models") || !strings.Contains(out, "bob") || !strings.Contains(out, "anthropic/claude-sonnet") {
		t.Fatalf("expected rendered Settings screen to show settings & models, got:\n%s", out)
	}

	// =========================================================================
	// D. GROUPS & MEMBER OPERATIONS: Create, Candidates, Add, Post, Topic, Remove, Archive
	// =========================================================================
	createdGrp, err := rpcA.Groups.CreateGroup(ctx, appport.GroupCreateRequest{
		Name:  "fe-be-council",
		Topic: "Initial topic",
	})
	if err != nil || createdGrp.ID == "" {
		t.Fatalf("CreateGroup: %+v err=%v", createdGrp, err)
	}
	appA.SetView(clientapp.ViewGroups)
	if err := appA.RefreshGroups(ctx); err != nil {
		t.Fatalf("appA.RefreshGroups: %v", err)
	}
	cands, err := appA.RefreshGroupCandidates(ctx)
	if err != nil {
		t.Fatalf("RefreshGroupCandidates: %v", err)
	}
	// Local vs RPC candidates parity.
	locCands, err := local.GroupMembers.ListGroupCandidates(ctx, createdGrp.ID)
	if err != nil || len(locCands) != len(cands) {
		t.Fatalf("ListGroupCandidates parity mismatch: local=%d remote=%d err=%v", len(locCands), len(cands), err)
	}
	// Attach the workspace's active native agent pane as a group member.
	wsSnap, _ := rpcA.Queries.ListWorkspaces(ctx)
	var agentPaneUID string
	for _, p := range wsSnap.Panes {
		if p.Kind == "agent" {
			agentPaneUID = p.UID
			break
		}
	}
	if agentPaneUID == "" {
		t.Fatalf("expected an agent pane in workspace snapshot: %+v", wsSnap.Panes)
	}
	addedMem, err := appA.AddMemberToSelectedGroup(ctx, appport.GroupAddMemberRequest{
		Pane:  agentPaneUID,
		Alias: "architect",
		Role:  "lead",
	})
	if err != nil || addedMem.Alias != "architect" {
		t.Fatalf("AddMemberToSelectedGroup: %+v err=%v", addedMem, err)
	}
	if err := appA.UpdateSelectedGroupTopic(ctx, "Headless RPC Parity"); err != nil {
		t.Fatalf("UpdateSelectedGroupTopic: %v", err)
	}
	if err := appA.PostSelectedGroupMessage(ctx, "hello from clientapp"); err != nil {
		t.Fatalf("PostSelectedGroupMessage: %v", err)
	}
	detail := appA.GroupDetail()
	if detail.Group.Topic != "Headless RPC Parity" || len(detail.Members) != 1 || len(detail.Messages) == 0 {
		t.Fatalf("unexpected group detail: %+v", detail)
	}
	appA.Draw()
	if out := dumpSimScreen(scrA); !strings.Contains(out, "#fe-be-council") || !strings.Contains(out, "@architect") || !strings.Contains(out, "hello from clientapp") {
		t.Fatalf("expected rendered Groups screen to show group, member, and message, got:\n%s", out)
	}

	// Remove member, archive & unarchive, and delete group over RPC.
	if err := appA.RemoveSelectedGroupMember(ctx, false); err != nil {
		t.Fatalf("RemoveSelectedGroupMember: %v", err)
	}
	if err := appA.ToggleArchiveSelectedGroup(ctx); err != nil {
		t.Fatalf("ToggleArchiveSelectedGroup (archive): %v", err)
	}
	if gUnarch, err := rpcA.GroupMembers.ArchiveGroup(ctx, createdGrp.ID, false); err != nil || gUnarch.Archived {
		t.Fatalf("ArchiveGroup(false): %+v err=%v", gUnarch, err)
	}
	if _, err := rpcA.GroupMembers.DeleteGroup(ctx, createdGrp.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}

	// Canceled-context parity across new domain ports.
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if _, err := local.Files.ListFilesTree(canceledCtx, appport.FilesTreeRequest{}); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("local ListFilesTree canceled ctx = %v, want CodeCancelled", err)
	}
	if _, err := rpcA.Files.ListFilesTree(canceledCtx, appport.FilesTreeRequest{}); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("remote ListFilesTree canceled ctx = %v, want CodeCancelled", err)
	}
	if _, err := local.Git.GitStatus(canceledCtx, appport.GitTargetRequest{}); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("local GitStatus canceled ctx = %v, want CodeCancelled", err)
	}
	if _, err := rpcA.Git.GitStatus(canceledCtx, appport.GitTargetRequest{}); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("remote GitStatus canceled ctx = %v, want CodeCancelled", err)
	}
	if _, err := local.Config.GetConfig(canceledCtx); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("local GetConfig canceled ctx = %v, want CodeCancelled", err)
	}
	if _, err := rpcA.Config.GetConfig(canceledCtx); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("remote GetConfig canceled ctx = %v, want CodeCancelled", err)
	}
}
