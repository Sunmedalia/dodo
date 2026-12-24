package session

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/daemon"
)

func sampleNestedSnapshot() daemon.WorkbenchSnapshot {
	open := true
	return daemon.WorkbenchSnapshot{
		Version:      3,
		ProjectRoot:  "/proj",
		SidebarOpen:  &open,
		SidebarWidth: 28,
		Workspaces: []daemon.MuxLayoutSpec{
			{
				Workspace: "main",
				Root:      "/proj",
				Tabs: []daemon.MuxTabLayoutSpec{
					{
						TabID:  1,
						Title:  "tab-one",
						Active: true,
						Layout: &daemon.MuxLayoutNodeSpec{
							Axis:  "horizontal",
							Ratio: 0.5,
							Left:  &daemon.MuxLayoutNodeSpec{NodeID: 1, Kind: "agent", Title: "lead"},
							Right: &daemon.MuxLayoutNodeSpec{
								NodeID: 2,
								Kind:   "terminal",
								Terms:  []daemon.MuxTerminalTabSpec{{Title: "shell-1", Dir: "/proj", Active: true}},
							},
						},
						HiddenPanes: []daemon.MuxHiddenPaneSpec{
							{Pane: daemon.MuxLayoutNodeSpec{NodeID: 3, Kind: "files", File: "README.md"}, Siblings: []int{1}},
						},
					},
				},
			},
		},
	}
}

func runRepositoryContractTests(t *testing.T, newRepo func(t *testing.T) (repo Repository, path string, seedCorrupt func([]byte), readRaw func(string) ([]byte, error))) {
	t.Helper()

	t.Run("missing load and idempotent remove", func(t *testing.T) {
		t.Parallel()
		repo, path, _, _ := newRepo(t)
		if _, err := repo.Load(path); !os.IsNotExist(err) {
			t.Fatalf("Load missing = %v, want os.ErrNotExist", err)
		}
		if err := repo.Remove(path); err != nil {
			t.Fatalf("Remove missing = %v, want nil", err)
		}
	})

	t.Run("deep copy isolation on save and load", func(t *testing.T) {
		t.Parallel()
		repo, path, _, _ := newRepo(t)
		orig := sampleNestedSnapshot()
		if err := repo.Save(path, orig); err != nil {
			t.Fatalf("Save: %v", err)
		}
		// Mutate original struct, pointer, and deeply nested slices after Save.
		*orig.SidebarOpen = false
		orig.Workspaces[0].Workspace = "mutated-after-save"
		orig.Workspaces[0].Tabs[0].Title = "mutated-tab"
		orig.Workspaces[0].Tabs[0].Layout.Right.Terms[0].Title = "mutated-term"
		orig.Workspaces[0].Tabs[0].HiddenPanes[0].Siblings[0] = 999

		loaded1, err := repo.Load(path)
		if err != nil {
			t.Fatalf("Load 1: %v", err)
		}
		if loaded1.SidebarOpen == nil || !*loaded1.SidebarOpen {
			t.Fatalf("SidebarOpen mutated through Save: %v", loaded1.SidebarOpen)
		}
		if loaded1.Workspaces[0].Workspace != "main" ||
			loaded1.Workspaces[0].Tabs[0].Title != "tab-one" ||
			loaded1.Workspaces[0].Tabs[0].Layout.Right.Terms[0].Title != "shell-1" ||
			loaded1.Workspaces[0].Tabs[0].HiddenPanes[0].Siblings[0] != 1 {
			t.Fatalf("stored snapshot mutated after Save: %+v", loaded1)
		}

		// Mutate returned struct & nested slices after Load.
		*loaded1.SidebarOpen = false
		loaded1.Workspaces[0].Workspace = "mutated-after-load"
		loaded1.Workspaces[0].Tabs[0].Layout.Left.Title = "hacked"
		loaded1.Workspaces[0].Tabs[0].HiddenPanes[0].Pane.File = "hacked.md"

		loaded2, err := repo.Load(path)
		if err != nil {
			t.Fatalf("Load 2: %v", err)
		}
		if loaded2.SidebarOpen == nil || !*loaded2.SidebarOpen ||
			loaded2.Workspaces[0].Workspace != "main" ||
			loaded2.Workspaces[0].Tabs[0].Layout.Left.Title != "lead" ||
			loaded2.Workspaces[0].Tabs[0].HiddenPanes[0].Pane.File != "README.md" {
			t.Fatalf("stored snapshot mutated after Load: %+v", loaded2)
		}
	})

	t.Run("empty workspaces rejected and backup readable", func(t *testing.T) {
		t.Parallel()
		repo, path, seedCorrupt, readRaw := newRepo(t)
		if err := repo.Save(path, daemon.WorkbenchSnapshot{Version: 3}); err != nil {
			t.Fatalf("Save empty: %v", err)
		}
		if _, err := repo.Load(path); err == nil {
			t.Fatal("expected error loading empty workspaces snapshot")
		}

		// Valid snapshot backup is loadable via returned backupPath.
		snap := sampleNestedSnapshot()
		if err := repo.Save(path, snap); err != nil {
			t.Fatalf("Save valid: %v", err)
		}
		backupValid, err := repo.BackupCorrupt(path, time.Unix(1700000001, 0))
		if err != nil {
			t.Fatalf("BackupCorrupt valid: %v", err)
		}
		if _, err := repo.Load(path); !os.IsNotExist(err) {
			t.Fatalf("original path should be gone after backup, got %v", err)
		}
		gotValid, err := repo.Load(backupValid)
		if err != nil || len(gotValid.Workspaces) != 1 || gotValid.Workspaces[0].Workspace != "main" {
			t.Fatalf("Load(backupValid) = (%+v, %v)", gotValid, err)
		}

		// Corrupt raw bytes backup is readable via returned backupPath.
		corruptBytes := []byte("{broken json")
		seedCorrupt(corruptBytes)
		if _, err := repo.Load(path); err == nil || os.IsNotExist(err) {
			t.Fatalf("expected decode error on corrupt snapshot, got %v", err)
		}
		backupCorrupt, err := repo.BackupCorrupt(path, time.Unix(1700000002, 0))
		if err != nil {
			t.Fatalf("BackupCorrupt raw: %v", err)
		}
		gotRaw, err := readRaw(backupCorrupt)
		if err != nil || string(gotRaw) != string(corruptBytes) {
			t.Fatalf("readRaw(backupCorrupt) = (%q, %v), want %q", string(gotRaw), err, string(corruptBytes))
		}
	})
}

func TestRepositoryContractFileAndMemory(t *testing.T) {
	t.Parallel()

	t.Run("FileRepository", func(t *testing.T) {
		runRepositoryContractTests(t, func(t *testing.T) (Repository, string, func([]byte), func(string) ([]byte, error)) {
			path := filepath.Join(t.TempDir(), "session.json")
			return FileRepository{}, path,
				func(data []byte) {
					if err := os.WriteFile(path, data, 0o600); err != nil {
						t.Fatal(err)
					}
				},
				os.ReadFile
		})
	})

	t.Run("MemoryRepository", func(t *testing.T) {
		runRepositoryContractTests(t, func(t *testing.T) (Repository, string, func([]byte), func(string) ([]byte, error)) {
			repo := NewMemoryRepository()
			path := "/mem/session.json"
			return repo, path,
				func(data []byte) { repo.SeedRaw(path, data) },
				repo.ReadRaw
		})
	})
}

func TestFileRepositoryUnixPermissions(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.json")
	var repo FileRepository
	if err := repo.Save(path, sampleNestedSnapshot()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if st.Mode().Perm()&0o077 != 0 {
			t.Fatalf("snapshot permissions = %o, want 0600", st.Mode().Perm())
		}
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
}

func TestAutoSaverStopWithoutFlushPreventsLateWriteAndSurfacesErrors(t *testing.T) {
	t.Parallel()
	repo := NewMemoryRepository()
	path := "/mem/session.json"
	snap := sampleNestedSnapshot()

	inFlightStarted := make(chan struct{}, 1)
	releaseSave := make(chan struct{})
	var once sync.Once
	s := NewAutoSaver(func() error {
		once.Do(func() {
			inFlightStarted <- struct{}{}
			<-releaseSave
		})
		return repo.Save(path, snap)
	}, AutoSaverOptions{Debounce: 5 * time.Millisecond, Periodic: time.Hour})
	s.Start()
	s.MarkDirty()

	<-inFlightStarted
	stopDone := make(chan struct{})
	go func() {
		s.StopWithoutFlush()
		_ = repo.Remove(path)
		close(stopDone)
	}()

	// Let the in-flight save finish while StopWithoutFlush waits on saveMu.
	close(releaseSave)
	<-stopDone

	// Late SaveNow and MarkDirty after StopWithoutFlush must be no-ops.
	s.MarkDirty()
	_ = s.SaveNow()
	if _, err := repo.Load(path); !os.IsNotExist(err) {
		t.Fatalf("cleared snapshot was recreated by a late write: %v", err)
	}

	// Verify background save errors surface through OnSaveError.
	errCh := make(chan error, 1)
	wantErr := errors.New("disk write failed")
	sErr := NewAutoSaver(func() error {
		return wantErr
	}, AutoSaverOptions{
		Debounce: 5 * time.Millisecond,
		Periodic: time.Hour,
		OnSaveError: func(err error) {
			select {
			case errCh <- err:
			default:
			}
		},
	})
	sErr.Start()
	defer sErr.StopWithoutFlush()
	sErr.MarkDirty()
	select {
	case got := <-errCh:
		if !errors.Is(got, wantErr) {
			t.Fatalf("OnSaveError = %v, want %v", got, wantErr)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for OnSaveError")
	}
}

func TestAutoSaverSlowCallbackFullQueueAndBoundedShutdown(t *testing.T) {
	t.Parallel()

	// 1. Blocked/wedged OnSaveError callback must NOT block StopWithoutFlush or deadlock saveMu.
	cbEntered := make(chan struct{}, 1)
	releaseCB := make(chan struct{})
	defer close(releaseCB)

	var saveCalls atomic.Int32
	s := NewAutoSaver(func() error {
		saveCalls.Add(1)
		return errors.New("simulated write failure")
	}, AutoSaverOptions{
		Debounce:          5 * time.Millisecond,
		Periodic:          time.Hour,
		ErrorCallbackWait: 30 * time.Millisecond,
		OnSaveError: func(error) {
			select {
			case cbEntered <- struct{}{}:
			default:
			}
			// Simulate a full UI postCh queue that never drains during shutdown.
			<-releaseCB
		},
	})
	s.Start()
	s.MarkDirty()
	select {
	case <-cbEntered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blocked OnSaveError to start")
	}

	stopStart := time.Now()
	s.StopWithoutFlush()
	if elapsed := time.Since(stopStart); elapsed > 500*time.Millisecond {
		t.Fatalf("StopWithoutFlush took %v with wedged callback, expected bounded shutdown", elapsed)
	}
	afterStop := saveCalls.Load()
	s.MarkDirty()
	_ = s.SaveNow()
	if saveCalls.Load() != afterStop {
		t.Fatalf("late writes executed after StopWithoutFlush: before=%d after=%d", afterStop, saveCalls.Load())
	}

	// 2. StopAndFlush returns the final error directly without double-firing OnSaveError.
	var bgReports atomic.Int32
	finalErr := errors.New("final flush disk error")
	s2 := NewAutoSaver(func() error {
		return finalErr
	}, AutoSaverOptions{
		Debounce:    time.Hour,
		Periodic:    time.Hour,
		OnSaveError: func(error) { bgReports.Add(1) },
	})
	s2.Start()
	gotErr := s2.StopAndFlush()
	if !errors.Is(gotErr, finalErr) {
		t.Fatalf("StopAndFlush() = %v, want %v", gotErr, finalErr)
	}
	if bgReports.Load() != 0 {
		t.Fatalf("StopAndFlush double-reported via OnSaveError: count=%d, want 0", bgReports.Load())
	}
}

func TestSnapshotMigrationHistoricalSamplesAndFutureProtection(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)

	v1Raw := []byte(`{
  "version": 1,
  "projectRoot": "/proj/legacy",
  "workspaces": [
    {
      "workspace": "legacy-main",
      "root": "/proj/legacy",
      "tabs": [
        {"active": true, "layout": {"kind": "shell", "focused": true}}
      ]
    }
  ]
}`)
	v2Raw := []byte(`{
  "version": 2,
  "projectRoot": "/proj/v2",
  "workspaces": [
    {
      "workspaceId": 1,
      "workspace": "v2-main",
      "root": "/proj/v2",
      "tabs": [
        {"tabId": 1, "active": true, "layout": {"axis": "horizontal", "ratio": 0.5, "left": {"kind": "chat", "focused": true}, "right": {"kind": "review"}}}
      ]
    }
  ]
}`)
	futureRaw := []byte(`{"version": 99, "workspaces": [{"workspace": "future", "tabs": [{"layout": {"kind": "agent"}}]}]}`)
	badLayoutRaw := []byte(`{"version": 3, "workspaces": [{"workspace": "bad", "tabs": [{"layout": {"kind": "quantum_canvas"}}]}]}`)
	halfSplitRaw := []byte(`{"version": 3, "workspaces": [{"workspace": "half", "tabs": [{"layout": {"axis": "horizontal", "left": {"kind": "agent"}}}]}]}`)

	runCases := func(t *testing.T, name string, setup func(t *testing.T) (Repository, string, func([]byte), func(string) ([]byte, error))) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// 1. Historical v1 migrates to v3 ("shell" -> "terminal") and writes readable pre-migration backup.
			repo, path, seed, readRaw := setup(t)
			seed(v1Raw)
			snap, meta, err := LoadWithMigration(repo, path, now)
			if err != nil {
				t.Fatalf("v1 LoadWithMigration failed: %v", err)
			}
			if snap.Version != CurrentVersion || meta.MigratedFrom != 1 || meta.MigrationBackup == "" {
				t.Fatalf("unexpected v1 migration result: ver=%d meta=%+v", snap.Version, meta)
			}
			if gotKind := snap.Workspaces[0].Tabs[0].Layout.Kind; gotKind != "terminal" {
				t.Fatalf("v1 legacy kind = %q, want terminal", gotKind)
			}
			bakBytes, err := readRaw(meta.MigrationBackup)
			if err != nil || string(bakBytes) != string(v1Raw) {
				t.Fatalf("v1 pre-migration backup unreadable or altered: err=%v got=%q", err, string(bakBytes))
			}

			// 2. Historical v2 migrates to v3 ("chat" -> "agent", "review" -> "diff") with readable backup.
			repo2, path2, seed2, readRaw2 := setup(t)
			seed2(v2Raw)
			snap2, meta2, err := LoadWithMigration(repo2, path2, now)
			if err != nil || meta2.MigratedFrom != 2 || meta2.MigrationBackup == "" {
				t.Fatalf("v2 LoadWithMigration failed: meta=%+v err=%v", meta2, err)
			}
			if snap2.Workspaces[0].Tabs[0].Layout.Left.Kind != "agent" || snap2.Workspaces[0].Tabs[0].Layout.Right.Kind != "diff" {
				t.Fatalf("v2 migrated kinds mismatch: %+v", snap2.Workspaces[0].Tabs[0].Layout)
			}
			if bak2, err := readRaw2(meta2.MigrationBackup); err != nil || string(bak2) != string(v2Raw) {
				t.Fatalf("v2 backup mismatch: err=%v", err)
			}

			// 3. Future version is rejected with ErrFutureSnapshotVersion and original stays untouched.
			repo3, path3, seed3, readRaw3 := setup(t)
			seed3(futureRaw)
			if _, _, err := LoadWithMigration(repo3, path3, now); !errors.Is(err, ErrFutureSnapshotVersion) {
				t.Fatalf("future version err = %v, want ErrFutureSnapshotVersion", err)
			}
			if orig, err := readRaw3(path3); err != nil || string(orig) != string(futureRaw) {
				t.Fatalf("future snapshot must stay untouched: err=%v", err)
			}

			// 4. Unsupported pane kind and half-split return ErrUnsupportedSnapshotLayout and keep original intact.
			for _, bad := range [][]byte{badLayoutRaw, halfSplitRaw} {
				rBad, pBad, sBad, rdBad := setup(t)
				sBad(bad)
				if _, _, err := LoadWithMigration(rBad, pBad, now); !errors.Is(err, ErrUnsupportedSnapshotLayout) {
					t.Fatalf("bad layout err = %v, want ErrUnsupportedSnapshotLayout", err)
				}
				if orig, err := rdBad(pBad); err != nil || string(orig) != string(bad) {
					t.Fatalf("unsupported snapshot must stay untouched: err=%v", err)
				}
			}
		})
	}

	runCases(t, "FileRepository", func(t *testing.T) (Repository, string, func([]byte), func(string) ([]byte, error)) {
		p := filepath.Join(t.TempDir(), "session.json")
		return FileRepository{}, p, func(d []byte) {
			if err := os.WriteFile(p, d, 0o600); err != nil {
				t.Fatal(err)
			}
		}, os.ReadFile
	})
	runCases(t, "MemoryRepository", func(t *testing.T) (Repository, string, func([]byte), func(string) ([]byte, error)) {
		r := NewMemoryRepository()
		p := "/mem/session.json"
		return r, p, func(d []byte) { r.SeedRaw(p, d) }, r.ReadRaw
	})
}
