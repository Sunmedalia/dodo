package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"dodo/internal/core/hookctrl"
	"dodo/internal/daemon"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=dodo-test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=dodo-test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init")
	return dir
}

// muxHook is a core-local test helper that converts daemon.MuxHookRequest into
// transport-free hookctrl.Request and invokes Kernel.ProcessExternalHook.
func (m *WorkspaceManager) muxHook(ctx context.Context, req daemon.MuxHookRequest) (hookctrl.Result, error) {
	hreq := hookctrl.Request{
		Target:            req.Target,
		TargetFromEnv:     req.TargetFromEnv,
		RequireAgentMatch: req.RequireAgentMatch,
		Agent:             req.Agent,
		Event:             req.Event,
		Tool:              req.Tool,
		Message:           req.Message,
		FilePath:          req.FilePath,
		SessionID:         req.SessionID,
		CWD:               req.CWD,
		FromHook:          req.FromHook,
		DeliverInbox:      req.DeliverInbox,
		AcceptContext:     req.AcceptContext,
		Payload:           req.Payload,
	}
	if req.PiPolicy != nil {
		hreq.PiPolicy = &hookctrl.PiPolicyPayload{
			Fields:     req.PiPolicy.Fields,
			Incomplete: req.PiPolicy.Incomplete,
		}
	}
	return m.Kernel().ProcessExternalHook(ctx, hreq)
}
