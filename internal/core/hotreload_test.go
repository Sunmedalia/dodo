package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/workspace"
)

func TestWorkspaceManagerToolResolverWiring(t *testing.T) {
	dir := t.TempDir()
	fakeBinDir := filepath.Join(dir, "custom-bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTool := filepath.Join(fakeBinDir, "dodo-custom-tool")
	if err := os.WriteFile(fakeTool, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.ExtraPaths = []string{fakeBinDir}
	cfg.Tools = map[string]string{"demo": fakeTool}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Verify LocalBackend receives ExtraPaths + Tools on startup.
	lb, ok := mgr.Backend().(*workspace.LocalBackend)
	if !ok {
		t.Fatalf("expected *workspace.LocalBackend")
	}
	if got, err := lb.LookPath(context.Background(), "dodo-custom-tool"); err != nil || got != fakeTool {
		t.Fatalf("LocalBackend LookPath failed to use ExtraPaths: got=%q err=%v", got, err)
	}

	// UpdateConfig refreshes ToolResolver dynamically.
	cfg2 := cfg
	cfg2.ExtraPaths = nil
	mgr.UpdateConfig(cfg2)
	if got := lb.ToolResolver().Config().ExtraPaths; len(got) != 0 {
		t.Fatalf("expected ExtraPaths updated to empty, got %v", got)
	}
}
