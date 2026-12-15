package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/toolpath"
)

func TestWorkerWorktreeReportAndIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	root := initTestGitRepo(t)
	bin := t.TempDir()
	// The test executable never calls a model. It stays alive until the host
	// simulates an explicit report from its pane.
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(`#!/bin/sh
printf '%s' "$DODO_DISPATCH_ID" > result.txt
exec sleep 30
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := NewWorkspaceManager(ManagerOptions{Root: root, Config: config.Default(), InboxPath: filepath.Join(t.TempDir(), "inbox", "test.jsonl")})
	defer m.Close()
	found, err := m.backend.ToolResolver().Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "codex"}, DisallowBatch: true})
	if err != nil || found.Path != filepath.Join(bin, "codex") {
		t.Fatalf("expected fake executable: %s %v", found.Path, err)
	}
	invoke := func(q o.Request) o.Response {
		t.Helper()
		res, err := m.Orchestrate(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	start := invoke(o.Request{Op: "worker.start", Agent: "codex", Spec: "no model", RequestID: "first"})
	var d *o.Dispatch
	until := time.Now().Add(10 * time.Second)
	for {
		d = invoke(o.Request{Op: "task.show", ID: start.TaskID}).Tasks[0].Current()
		if d.Status == "failed" || time.Now().After(until) {
			t.Fatalf("worker failed %+v %+v", d, d.Result)
		}
		if b, err := os.ReadFile(filepath.Join(d.Root, "result.txt")); err == nil && string(b) == d.ID && d.Status == "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if d.Root == root || d.Delivery != "argv" {
		t.Fatal(d)
	}
	if _, err := os.Stat(filepath.Join(root, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("worker wrote to project root")
	}
	msg, err := m.postInboxErr(inbox.Message{To: "task:" + start.TaskID, Kind: "question", Body: "ready?"})
	if err != nil || msg.To != d.Pane {
		t.Fatal(msg, err)
	}
	if _, err = m.muxHook(t.Context(), daemon.MuxHookRequest{Target: d.Pane, Agent: "codex", Event: "Stop"}); err != nil {
		t.Fatal(err)
	}
	if got := invoke(o.Request{Op: "task.show", ID: start.TaskID}).Tasks[0].Status; got != "running" {
		t.Fatal("Stop incorrectly settled task:", got)
	}
	invoke(o.Request{Op: "worker.done", Caller: d.Pane, Dispatch: d.ID, Status: "succeeded", Summary: "ok"})
	if diff := invoke(o.Request{Op: "run.diff", ID: start.RunID}).Output; !strings.Contains(diff, d.ID) {
		t.Fatal(diff)
	}
	wt := invoke(o.Request{Op: "run.integrate", ID: start.RunID}).Output
	if b, err := os.ReadFile(filepath.Join(wt, "result.txt")); err != nil || string(b) != d.ID {
		t.Fatal(err, string(b))
	}
	invoke(o.Request{Op: "run.verify", ID: start.RunID})
}
