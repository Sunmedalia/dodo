package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestLocalWatcherCoalescingPriorityLimitAndAtomicSave(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()

	w, err := NewLocalWatcherWithOptions(2, 30*time.Millisecond)
	if err != nil {
		t.Fatalf("NewLocalWatcherWithOptions: %v", err)
	}
	defer w.Close()

	// Priority cap: only first 2 dirs watched, degraded=true.
	watched, degraded := w.SyncDirs([]string{dirA, dirB, dirC})
	if watched != 2 || !degraded {
		t.Fatalf("SyncDirs(3 with cap 2) = (%d, %v), want (2, true)", watched, degraded)
	}

	// Atomic rename save inside dirA must fire a coalesced event.
	tmp := filepath.Join(dirA, ".tmp-file")
	target := filepath.Join(dirA, "hello.txt")
	if err := os.WriteFile(tmp, []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, target); err != nil {
		t.Fatal(err)
	}

	seenTarget := false
	deadline := time.After(2 * time.Second)
	for !seenTarget {
		select {
		case batch := <-w.Events():
			for _, ev := range batch.Events {
				if filepath.Clean(ev.Path) == filepath.Clean(target) {
					seenTarget = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for watch event on %s", target)
		}
	}

	// Shrinking watch list clears degraded flag.
	watched, degraded = w.SyncDirs([]string{dirA})
	if watched != 1 || degraded {
		t.Fatalf("SyncDirs(1) = (%d, %v), want (1, false)", watched, degraded)
	}

	// In-place write to an existing file must emit a WatchWrite event.
	waitPath := func(want string) WatchEvent {
		t.Helper()
		dl := time.After(2 * time.Second)
		for {
			select {
			case batch, ok := <-w.Events():
				if !ok {
					t.Fatalf("events channel closed waiting for %s", want)
				}
				for _, ev := range batch.Events {
					if filepath.Clean(ev.Path) == filepath.Clean(want) {
						return ev
					}
				}
			case <-dl:
				t.Fatalf("timed out waiting for watch event on %s", want)
			}
		}
	}

	if err := os.WriteFile(target, []byte("v2-in-place"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ev := waitPath(target); ev.Op&(WatchWrite|WatchCreate) == 0 {
		t.Fatalf("in-place write op = %v, want Write|Create", ev.Op)
	}

	// Atomic replacement of an existing file must also fire an event for target.
	tmp2 := filepath.Join(dirA, ".tmp-replace")
	if err := os.WriteFile(tmp2, []byte("v3-atomic"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp2, target); err != nil {
		t.Fatal(err)
	}
	waitPath(target)

	// Removing target must fire a Remove event.
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if ev := waitPath(target); ev.Op&WatchRemove == 0 {
		t.Fatalf("remove op = %v, want Remove", ev.Op)
	}
}

func TestProjectNameLinkedWorktree(t *testing.T) {
	repo := t.TempDir()
	heads := filepath.Join(repo, ".git", "refs", "heads")
	if err := os.MkdirAll(heads, 0755); err != nil {
		t.Fatal(err)
	}

	// Linked worktree with .git file pointing to gitdir + commondir.
	wt := t.TempDir()
	wtGit := filepath.Join(repo, ".git", "worktrees", "wt1")
	if err := os.MkdirAll(wtGit, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGit, "commondir"), []byte("../..\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wtGit+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ProjectName(wt); got != filepath.Base(repo) {
		t.Fatalf("linked project = %q, want %q", got, filepath.Base(repo))
	}
	if got := ProjectName(repo); got != filepath.Base(repo) {
		t.Fatalf("main checkout = %q", got)
	}
	// Absolute commondir with trailing slash must still resolve main checkout name.
	if err := os.WriteFile(filepath.Join(wtGit, "commondir"), []byte(filepath.Join(repo, ".git")+string(os.PathSeparator)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ProjectName(wt); got != filepath.Base(repo) {
		t.Fatalf("absolute commondir with trailing slash = %q, want %q", got, filepath.Base(repo))
	}
}

func countWorkspaceTestOpenFDs() (int, bool) {
	for _, dir := range []string{"/dev/fd", "/proc/self/fd"} {
		f, err := os.Open(dir)
		if err != nil {
			continue
		}
		names, rerr := f.Readdirnames(-1)
		_ = f.Close()
		if rerr == nil {
			return len(names), true
		}
	}
	return 0, false
}

func TestLocalWatcherConcurrentWritesAndCloseNoDeadlockOrFDLeak(t *testing.T) {
	runCycle := func(cycle int) {
		dirs := []string{t.TempDir(), t.TempDir(), t.TempDir()}
		w, err := NewLocalWatcherWithOptions(8, 10*time.Millisecond)
		if err != nil {
			t.Fatalf("cycle %d: NewLocalWatcherWithOptions: %v", cycle, err)
		}
		if watched, degraded := w.SyncDirs(dirs); watched != len(dirs) || degraded {
			_ = w.Close()
			t.Fatalf("cycle %d: SyncDirs = (%d, %v), want (%d, false)", cycle, watched, degraded, len(dirs))
		}

		stopWriters := make(chan struct{})
		var writers sync.WaitGroup
		writers.Add(2)
		go func() {
			defer writers.Done()
			for i := 0; ; i++ {
				select {
				case <-stopWriters:
					return
				default:
				}
				d := dirs[i%len(dirs)]
				p := filepath.Join(d, fmt.Sprintf("f-%d.txt", i%6))
				_ = os.WriteFile(p, []byte("payload"), 0o600)
				_ = os.Remove(p)
				if runtime.GOOS == "windows" {
					time.Sleep(time.Millisecond)
				}
			}
		}()
		go func() {
			defer writers.Done()
			for i := 0; ; i++ {
				select {
				case <-stopWriters:
					return
				default:
				}
				if i%2 == 0 {
					w.SyncDirs(dirs[:2])
				} else {
					w.SyncDirs(dirs)
				}
				time.Sleep(time.Millisecond)
			}
		}()

		time.Sleep(35 * time.Millisecond)

		closeDone := make(chan error, 1)
		t0 := time.Now()
		go func() {
			closeDone <- w.Close()
		}()
		select {
		case err := <-closeDone:
			if err != nil {
				close(stopWriters)
				writers.Wait()
				t.Fatalf("cycle %d: Close returned error: %v", cycle, err)
			}
			if elapsed := time.Since(t0); elapsed >= time.Second {
				close(stopWriters)
				writers.Wait()
				t.Fatalf("cycle %d: Close took %v, expected < 1s", cycle, elapsed)
			}
		case <-time.After(time.Second):
			close(stopWriters)
			writers.Wait()
			t.Fatalf("cycle %d: deadlock in LocalWatcher.Close under concurrent writes", cycle)
		}

		if err := w.Close(); err != nil {
			close(stopWriters)
			writers.Wait()
			t.Fatalf("cycle %d: second Close failed: %v", cycle, err)
		}
		for range w.Events() {
		}

		close(stopWriters)
		writers.Wait()
	}

	// Warm up one cycle so runtime/kqueue one-time FDs are included in baseline.
	runCycle(0)
	runtime.GC()
	baseFD, fdSupported := countWorkspaceTestOpenFDs()

	for cycle := 1; cycle <= 5; cycle++ {
		runCycle(cycle)
	}

	if fdSupported {
		deadline := time.Now().Add(time.Second)
		gotFD := 0
		for {
			runtime.GC()
			if cur, ok := countWorkspaceTestOpenFDs(); ok {
				gotFD = cur
				if cur <= baseFD+4 {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("LocalWatcher FD leak across 5 cycles: fds=%d (base=%d)", gotFD, baseFD)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
