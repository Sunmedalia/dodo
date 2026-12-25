package main

import (
	"strings"
	"testing"

	"dodo/internal/cli"
)

func TestCmdDodoClientModeValidationAndHooks(t *testing.T) {
	hooks := buildRuntimeHooks()
	if hooks.AttachLocal == nil || hooks.AttachRemote == nil || hooks.AttachMux == nil || hooks.RunDaemonServer == nil || hooks.RunStandalone == nil {
		t.Fatalf("expected all runtime hooks wired: %+v", hooks)
	}

	code, err := cli.Run([]string{"--client-mode=invalid"}, cli.BuildInfo{Version: version, BuildID: buildID}, hooks)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "legacy") || !strings.Contains(err.Error(), "structured") {
		t.Fatalf("cli.Run(--client-mode=invalid) = (%d, %v), want exit 2 with allowed values", code, err)
	}

	t.Setenv("DODO_CLIENT_MODE", "unsupported")
	code, err = cli.Run([]string{}, cli.BuildInfo{Version: version, BuildID: buildID}, hooks)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "DODO_CLIENT_MODE") {
		t.Fatalf("cli.Run(DODO_CLIENT_MODE=unsupported) = (%d, %v), want exit 2", code, err)
	}
}
