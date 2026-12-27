package server_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/termctrl"
	"dodo/internal/server"
)

func TestWorkbenchDevPanesParityLocalOps(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	runGitCmd(t, repoDir, "init", "-b", "main")
	runGitCmd(t, repoDir, "config", "user.name", "Test User")
	runGitCmd(t, repoDir, "config", "user.email", "test@example.com")
	runGitCmd(t, repoDir, "config", "commit.gpgsign", "false")

	// Create nested files including a deep fuzzy match target beyond a tight Limit.
	for _, rel := range []string{
		"a/f01.txt", "a/f02.txt", "a/f03.txt", "a/f04.txt", "a/f05.txt",
		"deep/nested/target_widget.go",
	} {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Binary file in a commit to verify WorkbenchGitCommitFileDiff Binary propagation.
	if err := os.WriteFile(filepath.Join(repoDir, "img.bin"), []byte{0x00, 0x01, 0x02, 0x03, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", ".")
	runGitCmd(t, repoDir, "commit", "-m", "initial commit")
	headHash := runGitCmd(t, repoDir, "rev-parse", "HEAD")

	// Add an untracked file to verify WorkbenchGitStageHunk falls back to file-level stage.
	if err := os.WriteFile(filepath.Join(repoDir, "untracked.go"), []byte("package demo\nvar u = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create a >256 KiB text file (300 KiB) to verify default 1 MiB preview cap doesn't truncate it.
	bigText := strings.Repeat("hello world line\n", 18000) // ~306 KiB
	if err := os.WriteFile(filepath.Join(repoDir, "medium.txt"), []byte(bigText), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        repoDir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	local := server.NewLocalAppClient(mgr)

	// 1. Flat: true returns recursive workspace files even with empty Filter.
	flatRes, err := local.Files.ListFilesTree(ctx, appport.FilesTreeRequest{
		WorkspaceID: 1,
		Flat:        true,
		Limit:       100,
	})
	if err != nil {
		t.Fatalf("ListFilesTree(Flat=true): %v", err)
	}
	foundDeep := false
	for _, e := range flatRes.Entries {
		if e.RelPath == "deep/nested/target_widget.go" {
			foundDeep = true
			break
		}
	}
	if !foundDeep {
		t.Fatalf("expected Flat=true to return recursive file deep/nested/target_widget.go, got %+v", flatRes.Entries)
	}

	// 2. Fuzzy Filter ranks across ALL recursive files BEFORE applying tight Limit=2.
	fuzzyRes, err := local.Files.ListFilesTree(ctx, appport.FilesTreeRequest{
		WorkspaceID: 1,
		Filter:      "twgo", // fuzzy match for target_widget.go
		Limit:       2,
	})
	if err != nil {
		t.Fatalf("ListFilesTree(Filter=twgo): %v", err)
	}
	if len(fuzzyRes.Entries) == 0 || fuzzyRes.Entries[0].RelPath != "deep/nested/target_widget.go" {
		t.Fatalf("expected fuzzy filter 'twgo' with Limit=2 to rank deep/nested/target_widget.go first, got %+v", fuzzyRes.Entries)
	}

	// 3. Default file preview cap is 1 MiB (306 KiB file is NOT truncated).
	prevRes, err := local.Files.ReadFilePreview(ctx, appport.FilePreviewRequest{
		WorkspaceID: 1,
		Path:        "medium.txt",
	})
	if err != nil {
		t.Fatalf("ReadFilePreview(medium.txt): %v", err)
	}
	if prevRes.Truncated {
		t.Fatalf("expected 306 KiB file not to be truncated under 1 MiB default cap")
	}

	gitAdv, ok := local.Git.(appport.GitAdvancedPort)
	if !ok {
		t.Fatal("expected local.Git to implement appport.GitAdvancedPort")
	}

	// 4. WorkbenchGitStageHunk falls back to staging untracked file when hunk 0 is requested.
	hunkRes, err := gitAdv.GitStageHunk(ctx, appport.GitStageHunkRequest{
		WorkspaceID: 1,
		Path:        "untracked.go",
		Staged:      false,
		HunkIndex:   0,
	})
	if err != nil || !hunkRes.OK {
		t.Fatalf("expected GitStageHunk on untracked file to succeed, got res=%+v err=%v", hunkRes, err)
	}
	stRes, err := local.Git.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: 1})
	if err != nil {
		t.Fatalf("GitStatus: %v", err)
	}
	var untrackedStaged bool
	for _, f := range stRes.Files {
		if f.Path == "untracked.go" && f.Staged {
			untrackedStaged = true
		}
	}
	if !untrackedStaged {
		t.Fatalf("expected untracked.go to be staged after GitStageHunk fallback, status=%+v", stRes.Files)
	}

	// 5. WorkbenchGitCommit with Amend=true returns "Amended commit".
	amendRes, err := local.Git.GitCommit(ctx, appport.GitCommitRequest{
		WorkspaceID: 1,
		Message:     "amended commit msg",
		Amend:       true,
	})
	if err != nil || amendRes.Message != "Amended commit" {
		t.Fatalf("expected Amend commit message 'Amended commit', got res=%+v err=%v", amendRes, err)
	}

	// 6. WorkbenchGitCommitFileDiff propagates Binary=true.
	binDiff, err := gitAdv.GitCommitFileDiff(ctx, appport.GitCommitFileDiffRequest{
		WorkspaceID: 1,
		Hash:        headHash,
		Path:        "img.bin",
		Status:      "A",
	})
	if err != nil {
		t.Fatalf("GitCommitFileDiff(img.bin): %v", err)
	}
	if !binDiff.Binary {
		t.Fatalf("expected Binary=true for img.bin commit diff, got %+v", binDiff)
	}

	// 7. termctrl.Tab.ClearUnreadAlert clears UnreadAlert atomically.
	tab := &termctrl.Tab{}
	tab.UnreadAlert.Store(true)
	tab.ClearUnreadAlert()
	if tab.UnreadAlert.Load() {
		t.Fatal("expected ClearUnreadAlert to clear UnreadAlert")
	}
}
