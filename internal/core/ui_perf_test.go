package core

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
)

type spyWorkspaceBackend struct {
	workspace.Backend
	listFilesCalls atomic.Int32
	readTreeCalls  atomic.Int32
	gitStatusGate  chan struct{}
	gitStatusEnter chan struct{}
	gitStatusVal   gitservice.Status
}

func (s *spyWorkspaceBackend) ListFiles(ctx context.Context, root string) ([]string, error) {
	s.listFilesCalls.Add(1)
	return s.Backend.ListFiles(ctx, root)
}

func (s *spyWorkspaceBackend) ReadTree(ctx context.Context, root string, expanded map[string]bool, limit int) ([]workspace.TreeEntry, bool, error) {
	s.readTreeCalls.Add(1)
	return s.Backend.ReadTree(ctx, root, expanded, limit)
}

func (s *spyWorkspaceBackend) GitReadStatus(ctx context.Context, dir string) (gitservice.Status, error) {
	if s.gitStatusEnter != nil {
		select {
		case s.gitStatusEnter <- struct{}{}:
		default:
		}
	}
	if s.gitStatusGate != nil {
		<-s.gitStatusGate
	}
	return s.gitStatusVal, nil
}

func (s *spyWorkspaceBackend) GitReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error) {
	return "package main\nfunc old() {}\n", true, nil
}

func TestFilesControllerToggleDirDecoupledFromListFilesAndMemoizedRows(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.go"), []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{Backend: local}

	// Constructor must not block scanning the filesystem.
	fc := NewFilesController(dir, spy)
	if spy.listFilesCalls.Load() != 0 || spy.readTreeCalls.Load() != 0 {
		t.Fatalf("NewFilesController should be non-blocking, got listFiles=%d readTree=%d", spy.listFilesCalls.Load(), spy.readTreeCalls.Load())
	}

	fc.RefreshTree(context.Background())
	if spy.listFilesCalls.Load() != 1 || spy.readTreeCalls.Load() != 1 {
		t.Fatalf("expected 1 full refresh, got listFiles=%d readTree=%d", spy.listFilesCalls.Load(), spy.readTreeCalls.Load())
	}
	rev1 := fc.TreeRev()

	// Expanding a directory must NOT invoke ListFiles (expensive full repo scan).
	fc.ToggleDir(context.Background(), sub)
	if spy.listFilesCalls.Load() != 1 {
		t.Fatalf("ToggleDir must not re-run ListFiles; calls=%d", spy.listFilesCalls.Load())
	}
	if spy.readTreeCalls.Load() != 2 {
		t.Fatalf("expected ReadTree called once more on ToggleDir, got %d", spy.readTreeCalls.Load())
	}
	rev2 := fc.TreeRev()
	if rev2 <= rev1 {
		t.Fatalf("expected TreeRev to increase after ToggleDir: rev1=%d rev2=%d", rev1, rev2)
	}

	rows, truncated := fc.TreeRows("")
	if truncated {
		t.Fatalf("expected small tree not truncated")
	}
	foundSub, foundChild := false, false
	for _, row := range rows {
		if row.Path == sub && row.Dir && row.Expanded {
			foundSub = true
		}
		if row.Path == filepath.Join(sub, "a.go") && !row.Dir {
			foundChild = true
		}
	}
	if !foundSub || !foundChild {
		t.Fatalf("expected expanded pkg dir and child a.go in TreeRows, got %+v", rows)
	}
}

func TestReviewControllerRefreshFromGitDoesNotBlockReads(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\nfunc updated() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := workspace.NewLocalBackend()
	defer local.Close()
	spy := &spyWorkspaceBackend{
		Backend:        local,
		gitStatusGate:  make(chan struct{}),
		gitStatusEnter: make(chan struct{}, 1),
		gitStatusVal: gitservice.Status{
			Root:       dir,
			Branch:     "main",
			Head:       "abc123",
			HasCommits: true,
			Files: []gitservice.File{
				{Path: "main.go", Worktree: "M"},
			},
		},
	}

	rc := NewReviewController(dir, spy, nil)
	done := make(chan struct{})
	go func() {
		rc.RefreshFromGit(context.Background())
		close(done)
	}()

	select {
	case <-spy.gitStatusEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit to enter GitReadStatus")
	}

	// While RefreshFromGit is blocked in slow git I/O, UI reads must NOT block on r.mu.
	readDone := make(chan struct{})
	go func() {
		_ = rc.Summary()
		_ = rc.Files()
		close(readDone)
	}()
	select {
	case <-readDone:
	case <-time.After(200 * time.Millisecond):
		close(spy.gitStatusGate)
		t.Fatal("Summary/Files blocked on ReviewController mutex during RefreshFromGit")
	}

	close(spy.gitStatusGate)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RefreshFromGit completion")
	}

	if got := rc.Summary().PendingFiles; got != 1 {
		t.Fatalf("expected 1 pending diff file after RefreshFromGit, got %d", got)
	}
}
