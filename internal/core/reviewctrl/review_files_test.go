package reviewctrl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/workspace"
)

func TestReviewControllerAcceptRejectUndoAndDecide(t *testing.T) {
	root := t.TempDir()
	backend := workspace.NewLocalBackend()
	changes := 0
	rc := NewReviewController(root, backend, func() { changes++ })

	target := filepath.Join(root, "hello.go")
	oldText := "package main\n\nfunc greet() string {\n\treturn \"hi\"\n}\n"
	newText := "package main\n\nfunc greet() string {\n\treturn \"hello\"\n}\n"
	if err := os.WriteFile(target, []byte(newText), 0o644); err != nil {
		t.Fatal(err)
	}
	rc.RecordAgentWrite(target, oldText, true, newText, "dodo")
	if changes == 0 {
		t.Fatal("expected onChange callback fired")
	}
	gen, files := rc.SnapshotFiles()
	if gen == 0 || len(files) != 1 {
		t.Fatalf("expected 1 tracked review file, got gen=%d files=%d", gen, len(files))
	}

	// Build summary and expand context around hunk 0.
	summary := BuildFileSummary(files[0])
	if summary.Status != "pending" || len(summary.Hunks) != 1 || summary.ContentHash == "" {
		t.Fatalf("unexpected file summary: %+v", summary)
	}
	ctxRes, err := ExpandContext(rc, 1, appport.ReviewContextRequest{
		WorkspaceID: 1,
		Path:        "hello.go",
		HunkIndex:   0,
		Direction:   "both",
		Lines:       5,
	})
	if err != nil || ctxRes.Path != target {
		t.Fatalf("ExpandContext failed: res=%+v err=%v", ctxRes, err)
	}

	// Stale revision rejected.
	out, err := Decide(rc, root, appport.ReviewHunkDecision{
		Path:             "hello.go",
		Action:           "accept",
		ExpectedRevision: summary.Revision + 99,
	})
	if err == nil || !out.Stale || !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected stale precondition error, got out=%+v err=%v", out, err)
	}

	// Reject hunk reverts file back to oldText.
	out, err = Decide(rc, root, appport.ReviewHunkDecision{
		Path:             "hello.go",
		Action:           "reject_hunk",
		HunkIndex:        0,
		ExpectedRevision: summary.Revision,
		ExpectedHash:     summary.ContentHash,
	})
	if err != nil || !out.Applied {
		t.Fatalf("Decide reject_hunk failed: out=%+v err=%v", out, err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != oldText {
		t.Fatalf("expected file reverted to oldText, got %q err=%v", string(got), err)
	}

	// Rebase hold blocks accept/reject until released.
	rc.BeginRebase()
	if !rc.Reloading() {
		t.Fatal("expected Reloading=true during rebase hold")
	}
	if _, err := rc.AcceptFile(0); err != ErrReviewReloading {
		t.Fatalf("expected ErrReviewReloading, got %v", err)
	}
	if err := rc.EndRebase(context.Background(), false); err != nil {
		t.Fatalf("EndRebase: %v", err)
	}
	if rc.Reloading() {
		t.Fatal("expected Reloading=false after EndRebase")
	}
}

func TestFilesControllerTreeFilterToggleAndPreview(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(subDir, "main.go")
	if err := os.WriteFile(goFile, []byte("package pkg\n\nfunc Answer() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binFile := filepath.Join(root, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x00, 0x01, 0xff, 0xfe}, 0o644); err != nil {
		t.Fatal(err)
	}

	fc := NewFilesController(root, workspace.NewLocalBackend())
	ctx := context.Background()
	if err := fc.RefreshTree(ctx); err != nil {
		t.Fatalf("RefreshTree: %v", err)
	}
	if fc.TreeRev() == 0 {
		t.Fatal("expected TreeRev > 0 after RefreshTree")
	}

	rows, _, rev := fc.TreeRowsWithRev("main.go")
	if rev == 0 || len(rows) != 1 || !strings.HasSuffix(rows[0].Name, "main.go") {
		t.Fatalf("expected filtered row for main.go, got rows=%+v rev=%d", rows, rev)
	}

	fc.ToggleDir(ctx, subDir)
	if !fc.IsExpanded(subDir) {
		t.Fatal("expected subDir expanded after ToggleDir")
	}

	if err := fc.OpenFile(ctx, "pkg/main.go"); err != nil {
		t.Fatalf("OpenFile text: %v", err)
	}
	snap := fc.Snapshot()
	if snap.Binary || snap.LoadErr != "" || snap.RelPath != "pkg/main.go" || len(snap.Lines) < 3 {
		t.Fatalf("unexpected text preview snapshot: %+v", snap)
	}

	if err := fc.OpenFile(ctx, "blob.bin"); err != nil {
		t.Fatalf("OpenFile binary: %v", err)
	}
	if !fc.Snapshot().Binary {
		t.Fatal("expected Binary=true for binary preview")
	}
}
