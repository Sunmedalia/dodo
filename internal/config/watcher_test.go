package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestConfigWatcherHotReloadErrorRecoveryAndSelfWriteDedupe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{\n  \"theme\": { \"name\": \"dodo\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := NewConfigWatcherWithDebounce(LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	}, 40*time.Millisecond)
	if err != nil {
		t.Fatalf("NewConfigWatcher: %v", err)
	}
	defer w.Close()

	waitEvent := func(timeout time.Duration) (WatchEvent, bool) {
		select {
		case ev := <-w.Events():
			return ev, true
		case <-time.After(timeout):
			return WatchEvent{}, false
		}
	}

	// 1. External edit -> hot reload.
	if err := os.WriteFile(cfgPath, []byte("{\n  // changed\n  \"theme\": { \"name\": \"nord\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok := waitEvent(2 * time.Second)
	if !ok || ev.Err != nil || ev.Config.Theme.Name != "nord" {
		t.Fatalf("expected nord reload event, ok=%v err=%v theme=%q", ok, ev.Err, ev.Config.Theme.Name)
	}

	// 2. Broken syntax -> emits Err without modifying user file!
	broken := "{\n  \"theme\": { \"name\": \"nord\" \n"
	if err := os.WriteFile(cfgPath, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok = waitEvent(2 * time.Second)
	if !ok || ev.Err == nil {
		t.Fatalf("expected syntax error watch event, ok=%v err=%v", ok, ev.Err)
	}
	onDisk, _ := os.ReadFile(cfgPath)
	if string(onDisk) != broken {
		t.Fatalf("watcher must never overwrite invalid user file")
	}

	// 3. Fix syntax -> recovers cleanly.
	if err := os.WriteFile(cfgPath, []byte("{\n  \"theme\": { \"name\": \"dracula\" }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, ok = waitEvent(2 * time.Second)
	if !ok || ev.Err != nil || ev.Config.Theme.Name != "dracula" {
		t.Fatalf("expected recovery to dracula, ok=%v err=%v theme=%q", ok, ev.Err, ev.Config.Theme.Name)
	}

	// 4. Project .dodo/config.jsonc created live -> triggers reload with project layer!
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, ".dodo", "config.jsonc"), []byte(`{"nativeAgent":{"maxStepsPerTurn":33}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	gotProject := false
	for time.Now().Before(deadline) {
		ev, ok := waitEvent(500 * time.Millisecond)
		if ok && ev.Err == nil && ev.Config.NativeAgent.MaxStepsPerTurn == 33 {
			gotProject = true
			break
		}
	}
	if !gotProject {
		t.Fatal("expected live creation of .dodo/config.jsonc to trigger reload")
	}

	// 5. Self-write suppression: SaveTheme + MarkSelfWrite should not emit duplicate reload.
	if err := SaveTheme(cfgPath, "github-light"); err != nil {
		t.Fatal(err)
	}
	w.MarkSelfWrite()
	if ev, ok := waitEvent(200 * time.Millisecond); ok && strings.EqualFold(ev.Config.Theme.Name, "github-light") {
		t.Fatalf("expected self-write suppressed, got event: %+v", ev)
	}
}

func TestWatcherFingerprintReusesCachedHashForUnmodifiedFiles(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"theme":{"name":"dark"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(cfgPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	w, err := NewConfigWatcherWithDebounce(LoadOptions{GlobalPath: cfgPath}, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	w.mu.Lock()
	fp1 := w.computeFingerprintLocked()
	hash1, ok := w.fileHashes[filepath.Clean(cfgPath)]
	if !ok {
		w.mu.Unlock()
		t.Fatal("expected cached hash entry for config file")
	}
	fp2 := w.computeFingerprintLocked()
	hash2 := w.fileHashes[filepath.Clean(cfgPath)]
	w.mu.Unlock()
	if fp1 != fp2 || hash1 != hash2 {
		t.Fatalf("expected identical fingerprint/hash for unmodified file: %s vs %s", fp1, fp2)
	}

	if err := os.WriteFile(cfgPath, []byte(`{"theme":{"name":"light"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	fp3 := w.computeFingerprintLocked()
	w.mu.Unlock()
	if fp3 == fp1 {
		t.Fatal("expected modified file to change fingerprint immediately")
	}

	if runtime.GOOS != "windows" {
		// Equal-length atomic replacement preserving mtime must invalidate cached hash via os.SameFile.
		if err := os.WriteFile(cfgPath, []byte(`{"theme":{"name":"dark"}}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(cfgPath, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		fpBefore := w.computeFingerprintLocked()
		w.mu.Unlock()

		tmp, err := os.CreateTemp(dir, ".dodo-watch-replace-*")
		if err != nil {
			t.Fatal(err)
		}
		tmpName := tmp.Name()
		if _, err := tmp.WriteString(`{"theme":{"name":"blue"}}`); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			t.Fatal(err)
		}
		if err := tmp.Chmod(0600); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			t.Fatal(err)
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			t.Fatal(err)
		}
		if err := os.Chtimes(tmpName, oldTime, oldTime); err != nil {
			_ = os.Remove(tmpName)
			t.Fatal(err)
		}
		if err := os.Rename(tmpName, cfgPath); err != nil {
			_ = os.Remove(tmpName)
			t.Fatal(err)
		}
		w.mu.Lock()
		fpAfter := w.computeFingerprintLocked()
		w.mu.Unlock()
		if fpAfter == fpBefore {
			t.Fatal("expected equal-length mtime-preserving atomic replace to invalidate ConfigWatcher hash cache")
		}
	}
}
