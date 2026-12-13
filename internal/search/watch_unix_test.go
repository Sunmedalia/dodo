//go:build darwin || linux || freebsd || openbsd || netbsd

package search

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnixDirWatcherCachesAndInvalidatesTreeAndContent(t *testing.T) {
	root := t.TempDir()
	f1 := filepath.Join(root, "alpha.go")
	if err := os.WriteFile(f1, []byte("package demo\nfunc Alpha() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()

	if !cache.HasActiveWatcher(root) {
		t.Fatal("expected active Unix fsnotify dirWatcher on temp repo")
	}

	var builds atomic.Int32
	buildFn := func(_ context.Context, dir string) ([]string, error) {
		builds.Add(1)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, e := range entries {
			if !e.IsDir() {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
		return out, nil
	}

	files1, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files1) != 1 || builds.Load() != 1 {
		t.Fatalf("first tree build mismatch: files=%v err=%v builds=%d", files1, err, builds.Load())
	}
	files2, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files2) != 1 || builds.Load() != 1 {
		t.Fatalf("expected warm tree cache hit: files=%v err=%v builds=%d", files2, err, builds.Load())
	}

	// Create a new file on disk without calling cache.InvalidatePath explicitly;
	// fsnotify watcher must invalidate tree automatically.
	f2 := filepath.Join(root, "beta.go")
	if err := os.WriteFile(f2, []byte("package demo\nfunc Beta() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
		if err == nil && len(got) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	files3, err := cache.GetOrBuildTree(context.Background(), root, false, buildFn)
	if err != nil || len(files3) != 2 {
		t.Fatalf("expected watcher invalidation to expose beta.go, got files=%v err=%v", files3, err)
	}
}

func TestUnixDirWatcherDegradesSafelyAboveMaxDirs(t *testing.T) {
	unixWatchMaxDirsForTest.Store(2)
	defer unixWatchMaxDirsForTest.Store(0)

	root := t.TempDir()
	for _, sub := range []string{"d1", "d2", "d3"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}

	cache := NewWorkspaceCacheWithCapacity(true, 4*1024*1024)
	defer cache.Close()

	// Exceeding maxDirs must refuse partial watching rather than serving stale hits.
	if cache.HasActiveWatcher(root) {
		t.Fatal("expected watcher to fail closed when directory count exceeds maxDirs")
	}
}
