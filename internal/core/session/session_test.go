package session

import (
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/daemon"
)

func TestFileRepositoryRoundTripAndCorruptBackup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	var repo FileRepository

	snap := daemon.WorkbenchSnapshot{
		Version:     3,
		ProjectRoot: "/proj",
		Workspaces: []daemon.MuxLayoutSpec{
			{Workspace: "main", Root: "/proj"},
		},
	}
	if err := repo.Save(path, snap); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := repo.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ProjectRoot != "/proj" || len(loaded.Workspaces) != 1 {
		t.Fatalf("unexpected loaded snapshot: %+v", loaded)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	// Windows exposes the read-only attribute, not POSIX access bits.
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot permissions = %o, want 0600", st.Mode().Perm())
	}

	// Empty workspace list must be rejected.
	if err := repo.Save(path, daemon.WorkbenchSnapshot{Version: 3}); err != nil {
		t.Fatalf("Save empty: %v", err)
	}
	if _, err := repo.Load(path); err == nil {
		t.Fatal("expected error loading empty workspaces snapshot")
	}

	// Corrupt backup moves file aside.
	now := time.Unix(1700000000, 0)
	backup, err := repo.BackupCorrupt(path, now)
	if err != nil {
		t.Fatalf("BackupCorrupt: %v", err)
	}
	if filepath.Base(backup) != "session.json.corrupt.1700000000" {
		t.Fatalf("backup name = %s", backup)
	}
	if err := repo.Remove(path); err != nil {
		t.Fatalf("Remove missing file should succeed, got %v", err)
	}
	if err := repo.Remove(backup); err != nil {
		t.Fatalf("Remove backup: %v", err)
	}
}

func TestMemoryRepository(t *testing.T) {
	t.Parallel()
	repo := NewMemoryRepository()
	if _, err := repo.Load("/missing"); !os.IsNotExist(err) {
		t.Fatalf("Load missing err = %v, want os.ErrNotExist", err)
	}
	snap := daemon.WorkbenchSnapshot{Workspaces: []daemon.MuxLayoutSpec{{Workspace: "main"}}}
	if err := repo.Save("/a", snap); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if repo.Count() != 1 {
		t.Fatalf("Count = %d, want 1", repo.Count())
	}
	got, err := repo.Load("/a")
	if err != nil || len(got.Workspaces) != 1 {
		t.Fatalf("Load = (%+v, %v)", got, err)
	}
	if _, err := repo.BackupCorrupt("/a", time.Unix(42, 0)); err != nil {
		t.Fatalf("BackupCorrupt: %v", err)
	}
	if repo.Count() != 0 {
		t.Fatalf("Count after backup = %d, want 0", repo.Count())
	}
}

func TestAutoSaverDebouncePauseAndFlush(t *testing.T) {
	t.Parallel()
	var saves atomic.Int32
	s := NewAutoSaver(func() error {
		saves.Add(1)
		return nil
	}, AutoSaverOptions{
		Debounce: 20 * time.Millisecond,
		Periodic: 10 * time.Second,
	})
	s.Start()

	// Multiple dirty marks coalesce into one save.
	s.MarkDirty()
	s.MarkDirty()
	s.MarkDirty()
	deadline := time.Now().Add(500 * time.Millisecond)
	for saves.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := saves.Load(); got != 1 {
		t.Fatalf("coalesced saves = %d, want 1", got)
	}

	// Paused suppresses SaveNow and StopAndFlush.
	s.SetPaused(true)
	if !s.IsPaused() {
		t.Fatal("expected IsPaused = true")
	}
	s.MarkDirty()
	_ = s.SaveNow()
	_ = s.StopAndFlush()
	if got := saves.Load(); got != 1 {
		t.Fatalf("paused saves = %d, want 1", got)
	}

	// Unpaused StopAndFlush writes once synchronously.
	s2 := NewAutoSaver(func() error {
		saves.Add(1)
		return nil
	}, AutoSaverOptions{Debounce: time.Hour, Periodic: time.Hour})
	s2.Start()
	if err := s2.StopAndFlush(); err != nil {
		t.Fatalf("StopAndFlush: %v", err)
	}
	if got := saves.Load(); got != 2 {
		t.Fatalf("StopAndFlush saves = %d, want 2", got)
	}

	// StopWithoutFlush skips final write.
	s3 := NewAutoSaver(func() error {
		saves.Add(1)
		return nil
	}, AutoSaverOptions{Debounce: time.Hour, Periodic: time.Hour})
	s3.Start()
	s3.StopWithoutFlush()
	if got := saves.Load(); got != 2 {
		t.Fatalf("StopWithoutFlush saves = %d, want 2", got)
	}
}
