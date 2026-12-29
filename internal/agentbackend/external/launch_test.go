package external_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	externalbackend "dodo/internal/agentbackend/external"
)

func TestInteractiveBypassAndReadOnlyModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub help test is posix")
	}
	root := t.TempDir()
	binDir := t.TempDir()

	claudeBin := filepath.Join(binDir, "claude")
	if err := os.WriteFile(claudeBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then\n  echo \"  --dangerously-skip-permissions\"\n  echo \"  --permission-mode <mode> (plan, bypassPermissions)\"\n  echo \"  --settings <json>\"\n  exit 0\nfi\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	opts := externalbackend.InteractiveLaunchOpts{Program: claudeBin}
	warn := externalbackend.ConfigureInteractiveLaunch(t.Context(), &opts, "claude", "bypass", root, "")
	if warn != "" {
		t.Fatalf("unexpected claude bypass warning: %q", warn)
	}
	if !slices.Contains(opts.ProgramArgs, "--dangerously-skip-permissions") {
		t.Fatalf("expected --dangerously-skip-permissions in bypass mode, got %v", opts.ProgramArgs)
	}

	optsRO := externalbackend.InteractiveLaunchOpts{Program: claudeBin}
	_ = externalbackend.ConfigureInteractiveLaunch(t.Context(), &optsRO, "claude", "read-only", root, "")
	if !slices.Equal(optsRO.ProgramArgs, []string{"--permission-mode", "plan"}) {
		t.Fatalf("expected claude read-only to use --permission-mode plan, got %v", optsRO.ProgramArgs)
	}

	optsConfirm := externalbackend.InteractiveLaunchOpts{Program: claudeBin}
	_ = externalbackend.ConfigureInteractiveLaunch(t.Context(), &optsConfirm, "claude", "confirm", root, "")
	if len(optsConfirm.ProgramArgs) != 0 {
		t.Fatalf("expected confirm mode to keep default args, got %v", optsConfirm.ProgramArgs)
	}

	// Verify non-codex CLI without --permission-mode plan does not receive codex-only --sandbox flag in read-only mode.
	piBin := filepath.Join(binDir, "pi")
	if err := os.WriteFile(piBin, []byte("#!/bin/sh\necho '  --approve'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	optsPiRO := externalbackend.InteractiveLaunchOpts{Program: piBin}
	if warning := externalbackend.ConfigureInteractiveLaunch(t.Context(), &optsPiRO, "pi", "read-only", root, ""); warning == "" {
		t.Fatal("unsupported read-only launch reported success")
	}
	if len(optsPiRO.ProgramArgs) != 0 {
		t.Fatalf("expected pi read-only not to receive unsupported --sandbox flags, got %v", optsPiRO.ProgramArgs)
	}
}
