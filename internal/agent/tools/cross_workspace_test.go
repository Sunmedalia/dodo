package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

func reviewFixtureDir(t *testing.T) string {
	t.Helper()
	// Approval fixtures must live outside the system temporary directory.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(cache, "dodo-review-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	return base
}

func TestBypassModeCrossWorkspaceBashRequiresApproval(t *testing.T) {
	base := reviewFixtureDir(t)
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(other, "hello.txt")
	if err := os.WriteFile(otherFile, []byte("from-other-workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	var seenReqs []acp.RequestPermissionParams
	decision := "reject_once"
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		seenReqs = append(seenReqs, req)
		return acp.SelectedPermissionResult(decision), nil
	}

	bypassEC := &ExecContext{
		Host:              host,
		Mode:              "bypass",
		BypassPermissions: true,
	}

	// 1. Inside-workspace command in bypass mode skips approval prompts.
	inOut := (BashTool{}).Execute(context.Background(), bypassEC, json.RawMessage(`{"command":"echo inside-ok && pwd"}`))
	if inOut.IsError || len(seenReqs) != 0 || !strings.Contains(inOut.Text, "inside-ok") {
		t.Fatalf("inside-workspace command in bypass mode should not prompt: out=%+v reqs=%d", inOut, len(seenReqs))
	}

	// 2. Cross-workspace command in bypass mode MUST prompt (and reject stops execution).
	cmdOutside, _ := json.Marshal(map[string]any{"command": "cat " + otherFile})
	rejOut := (BashTool{}).Execute(context.Background(), bypassEC, cmdOutside)
	if !rejOut.IsError || len(seenReqs) != 1 {
		t.Fatalf("expected cross-workspace command to prompt and be rejected: out=%+v reqs=%d", rejOut, len(seenReqs))
	}
	// Verify cross-workspace prompt NEVER offers allow_always and marks cross_workspace=true.
	req := seenReqs[0]
	if !strings.HasPrefix(req.ToolCall.ToolCallID, "native-xws-") {
		t.Fatalf("expected native-xws- ToolCallID, got %q", req.ToolCall.ToolCallID)
	}
	for _, opt := range req.Options {
		if opt.Kind == acp.PermissionAllowAlways {
			t.Fatalf("cross-workspace command must never offer allow_always: %+v", req.Options)
		}
	}
	if !strings.Contains(string(req.ToolCall.RawInput), `"cross_workspace":true`) {
		t.Fatalf("expected cross_workspace=true in RawInput: %s", string(req.ToolCall.RawInput))
	}

	// 3. Approving cross-workspace command executes it cleanly.
	decision = "allow_once"
	okOut := (BashTool{}).Execute(context.Background(), bypassEC, cmdOutside)
	if okOut.IsError || len(seenReqs) != 2 || !strings.Contains(okOut.Text, "from-other-workspace") {
		t.Fatalf("expected approved cross-workspace command to succeed: out=%+v reqs=%d", okOut, len(seenReqs))
	}

	// 4. Cross-workspace cwd parameter in bypass mode MUST prompt and work when approved.
	cwdPayload, _ := json.Marshal(map[string]any{"command": "cat hello.txt", "cwd": other})
	cwdOut := (BashTool{}).Execute(context.Background(), bypassEC, cwdPayload)
	if cwdOut.IsError || len(seenReqs) != 3 || !strings.Contains(cwdOut.Text, "from-other-workspace") {
		t.Fatalf("expected approved cross-workspace cwd command to succeed: out=%+v reqs=%d", cwdOut, len(seenReqs))
	}
	if !strings.Contains(seenReqs[2].ToolCall.Title, "Cross-workspace") {
		t.Fatalf("expected Cross-workspace in title, got %q", seenReqs[2].ToolCall.Title)
	}

	// 5. Auto mode MUST reject cross-workspace cwd immediately without prompting.
	autoEC := &ExecContext{Host: host, Mode: "auto", BypassPermissions: false}
	autoCWDOut := (BashTool{}).Execute(context.Background(), autoEC, cwdPayload)
	if !autoCWDOut.IsError || len(seenReqs) != 3 {
		t.Fatalf("auto mode must deny outside cwd without prompting: out=%+v reqs=%d", autoCWDOut, len(seenReqs))
	}

	// 6. Headless AutoApprove without PermissionFn must NEVER silently auto-approve cross-workspace commands.
	headlessHost := agent.NewLocalHostEnv(ws, false, true)
	headlessEC := &ExecContext{Host: headlessHost, Mode: "bypass", BypassPermissions: true}
	hlOut := (BashTool{}).Execute(context.Background(), headlessEC, cmdOutside)
	if !hlOut.IsError || !strings.Contains(hlOut.Title, "rejected") {
		t.Fatalf("headless AutoApprove without PermissionFn must reject cross-workspace commands: %+v", hlOut)
	}

	// 7. Verify CommandRequest preserves Sandbox=true (never turns off sandbox!)
	// and scopes SandboxExtraWriteRoots only to explicitly approved bypass targets.
	var captured []agent.CommandRequest
	capHost := &captureCmdHost{LocalHostEnv: host, captured: &captured}
	sbEC := &ExecContext{Host: capHost, Mode: "bypass", BypassPermissions: true, SandboxCommands: true}
	if out := (BashTool{}).Execute(context.Background(), sbEC, json.RawMessage(`{"command":"pwd"}`)); out.IsError {
		t.Fatalf("inside command failed: %+v", out)
	}
	if out := (BashTool{}).Execute(context.Background(), sbEC, cwdPayload); out.IsError {
		t.Fatalf("approved cross-workspace command failed: %+v", out)
	}
	// Auto mode with SandboxCommands=true must also keep Sandbox=true and no extra write roots.
	autoSbEC := &ExecContext{Host: capHost, Mode: "auto", BypassPermissions: false, SandboxCommands: true}
	if out := (BashTool{}).Execute(context.Background(), autoSbEC, cmdOutside); out.IsError {
		t.Fatalf("approved auto cross-workspace command failed: %+v", out)
	}
	if len(captured) != 3 {
		t.Fatalf("expected 3 captured command requests, got %d", len(captured))
	}
	if !captured[0].Sandbox || captured[0].AllowOutsideWorkspace || len(captured[0].SandboxExtraWriteRoots) != 0 {
		t.Fatalf("inside workspace request mismatch: %+v", captured[0])
	}
	if !captured[1].Sandbox || !captured[1].AllowOutsideWorkspace || len(captured[1].SandboxExtraWriteRoots) == 0 {
		t.Fatalf("approved bypass cross-workspace request must keep Sandbox=true and scope SandboxExtraWriteRoots: %+v", captured[1])
	}
	if !captured[2].Sandbox || captured[2].AllowOutsideWorkspace || len(captured[2].SandboxExtraWriteRoots) != 0 {
		t.Fatalf("auto mode cross-workspace request must keep Sandbox=true with no extra write roots: %+v", captured[2])
	}

	// 8. Relative symlink inside a workspace subdir with explicit cwd MUST trigger approval in bypass mode.
	subDir := filepath.Join(ws, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherFile, filepath.Join(subDir, "rel_link.txt")); err == nil {
		beforeReqs := len(seenReqs)
		decision = "reject_once"
		relLinkCmd, _ := json.Marshal(map[string]any{"command": "cat rel_link.txt", "cwd": "sub"})
		relOut := (BashTool{}).Execute(context.Background(), bypassEC, relLinkCmd)
		if !relOut.IsError || len(seenReqs) != beforeReqs+1 {
			t.Fatalf("relative symlink in cwd=sub must trigger cross-workspace approval: out=%+v reqs=%d->%d", relOut, beforeReqs, len(seenReqs))
		}
	}
}

type captureCmdHost struct {
	*agent.LocalHostEnv
	captured *[]agent.CommandRequest
}

func (h *captureCmdHost) RunHostCommand(_ context.Context, req agent.CommandRequest, _ func([]byte)) (agent.CommandResult, error) {
	*h.captured = append(*h.captured, req)
	return agent.CommandResult{Output: "ok\n", ExitCode: 0}, nil
}

func TestBypassModeCrossWorkspaceFileToolsRequireApproval(t *testing.T) {
	base := reviewFixtureDir(t)
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(other, "demo.go")
	if err := os.WriteFile(otherFile, []byte("package demo\n\nfunc Hello() string { return \"old\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	var prompted []acp.RequestPermissionParams
	decision := "reject_once"
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompted = append(prompted, req)
		return acp.SelectedPermissionResult(decision), nil
	}

	// In auto mode, cross-workspace file tools are strictly denied without prompting.
	autoEC := &ExecContext{Host: host, Mode: "auto", Reads: NewReadTracker()}
	readArgs, _ := json.Marshal(map[string]any{"file_path": otherFile})
	if out := (ReadTool{}).Execute(context.Background(), autoEC, readArgs); !out.IsError || len(prompted) != 0 {
		t.Fatalf("auto mode Read outside workspace must fail without prompt: out=%+v prompts=%d", out, len(prompted))
	}

	// In bypass mode, rejected prompts block every cross-workspace file tool.
	bypassEC := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true, Reads: NewReadTracker()}
	if out := (ReadTool{}).Execute(context.Background(), bypassEC, readArgs); !out.IsError || len(prompted) != 1 {
		t.Fatalf("expected rejected cross-workspace Read to fail after 1 prompt: out=%+v prompts=%d", out, len(prompted))
	}
	for _, opt := range prompted[0].Options {
		if opt.Kind == acp.PermissionAllowAlways {
			t.Fatalf("cross-workspace file tool must never offer allow_always: %+v", prompted[0].Options)
		}
	}

	// Approve cross-workspace operations and verify Read, ListDir, Glob, Grep, Edit, Write all work and prompt each time.
	decision = "allow_once"
	if out := (ReadTool{}).Execute(context.Background(), bypassEC, readArgs); out.IsError || !strings.Contains(out.Text, "func Hello") {
		t.Fatalf("approved cross-workspace Read failed: %+v", out)
	}
	listArgs, _ := json.Marshal(map[string]any{"path": other})
	if out := (ListDirTool{}).Execute(context.Background(), bypassEC, listArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace ListDir failed: %+v", out)
	}
	globArgs, _ := json.Marshal(map[string]any{"pattern": "*.go", "path": other})
	if out := (GlobTool{}).Execute(context.Background(), bypassEC, globArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace Glob failed: %+v", out)
	}
	grepArgs, _ := json.Marshal(map[string]any{"pattern": "Hello", "path": other})
	if out := (GrepTool{}).Execute(context.Background(), bypassEC, grepArgs); out.IsError || !strings.Contains(out.Text, "demo.go") {
		t.Fatalf("approved cross-workspace Grep failed: %+v", out)
	}
	editArgs, _ := json.Marshal(map[string]any{"file_path": otherFile, "old_string": `"old"`, "new_string": `"new"`})
	if out := (EditTool{}).Execute(context.Background(), bypassEC, editArgs); out.IsError {
		t.Fatalf("approved cross-workspace Edit failed: %+v", out)
	}
	got, err := os.ReadFile(otherFile)
	if err != nil || !strings.Contains(string(got), `"new"`) {
		t.Fatalf("cross-workspace Edit did not persist: err=%v content=%q", err, string(got))
	}
	newExternal := filepath.Join(other, "created.txt")
	writeArgs, _ := json.Marshal(map[string]any{"file_path": newExternal, "content": "created outside\n"})
	if out := (WriteTool{}).Execute(context.Background(), bypassEC, writeArgs); out.IsError {
		t.Fatalf("approved cross-workspace Write failed: %+v", out)
	}
	if b, err := os.ReadFile(newExternal); err != nil || string(b) != "created outside\n" {
		t.Fatalf("cross-workspace Write did not persist: err=%v content=%q", err, string(b))
	}
	// 1 rejected Read + 6 approved operations = 7 prompts total.
	if len(prompted) != 7 {
		t.Fatalf("expected 7 cross-workspace prompts (no caching/allow_always), got %d", len(prompted))
	}

	// Protected .git internals outside workspace must STILL be blocked without prompting.
	gitWriteArgs, _ := json.Marshal(map[string]any{"file_path": filepath.Join(other, ".git", "config"), "content": "pwned"})
	if out := (WriteTool{}).Execute(context.Background(), bypassEC, gitWriteArgs); !out.IsError || len(prompted) != 7 {
		t.Fatalf("cross-workspace write to .git must be hard-blocked: out=%+v prompts=%d", out, len(prompted))
	}

	// Read-only workspace must still refuse cross-workspace access even with BypassPermissions.
	roEC := &ExecContext{Host: agent.NewLocalHostEnv(ws, true, false), Mode: "bypass", BypassPermissions: true}
	if out := (ReadTool{}).Execute(context.Background(), roEC, readArgs); !out.IsError {
		t.Fatalf("read-only workspace must block cross-workspace Read even in bypass mode: %+v", out)
	}
}

func TestGrepSingleFileDoesNotScanSiblingFiles(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	// Sibling file with 2500 matches (> global search.Limit=2000) sorted ahead of target.
	noisy := filepath.Join(other, "aaa_noisy.txt")
	if err := os.WriteFile(noisy, []byte(strings.Repeat("NEEDLE_TOKEN\n", 2500)), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(other, "zzz_target.txt")
	if err := os.WriteFile(target, []byte("header\nNEEDLE_TOKEN on line 2\nfooter\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	prompts := 0
	host.PermissionFn = func(_ context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		return acp.SelectedPermissionResult("allow_once"), nil
	}
	ec := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true}

	raw, _ := json.Marshal(map[string]any{
		"pattern":     "NEEDLE_TOKEN",
		"path":        target,
		"output_mode": "content",
	})
	out := (GrepTool{}).Execute(context.Background(), ec, raw)
	if out.IsError || prompts != 0 {
		t.Fatalf("single-file cross-workspace Grep failed: out=%+v prompts=%d", out, prompts)
	}
	if !strings.Contains(out.Text, "NEEDLE_TOKEN on line 2") {
		t.Fatalf("single-file Grep missed target match (sibling noise starvation?):\n%s", out.Text)
	}
	if strings.Contains(out.Text, "aaa_noisy.txt") {
		t.Fatalf("single-file Grep leaked sibling file results:\n%s", out.Text)
	}
}

func TestGrepSingleFileStreamsLargeFilesOver4MiB(t *testing.T) {
	ws := t.TempDir()
	largePath := filepath.Join(ws, "huge.log")
	// Build a ~4.6 MiB file (exceeds acp.MaxReadFileBytes = 4 MiB) with matches near the end.
	paddingLine := strings.Repeat("a", 1023) + "\n"
	f, err := os.Create(largePath)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4600; i++ {
		if _, err := f.WriteString(paddingLine); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	for i := 1; i <= 5; i++ {
		if _, err := f.WriteString("LARGE_FILE_NEEDLE_MATCH\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(ws, false, false)
	ec := &ExecContext{Host: host, Mode: "auto"}

	// 1. content mode with head_limit=2 bounds matches and succeeds past 4 MiB.
	rawContent, _ := json.Marshal(map[string]any{
		"pattern":     "LARGE_FILE_NEEDLE_MATCH",
		"path":        "huge.log",
		"output_mode": "content",
		"head_limit":  2,
	})
	out := (GrepTool{}).Execute(context.Background(), ec, rawContent)
	if out.IsError {
		t.Fatalf("single-file Grep on >4MiB file failed: %+v", out)
	}
	if !strings.Contains(out.Text, "huge.log:4601:LARGE_FILE_NEEDLE_MATCH") ||
		!strings.Contains(out.Text, "huge.log:4602:LARGE_FILE_NEEDLE_MATCH") ||
		strings.Contains(out.Text, "huge.log:4603:") {
		t.Fatalf("unexpected bounded content output:\n%s", out.Text)
	}

	// 2. count mode reports all 5 matches.
	rawCount, _ := json.Marshal(map[string]any{
		"pattern":     "LARGE_FILE_NEEDLE_MATCH",
		"path":        "huge.log",
		"output_mode": "count",
	})
	countOut := (GrepTool{}).Execute(context.Background(), ec, rawCount)
	if countOut.IsError || !strings.Contains(countOut.Text, "huge.log:5") {
		t.Fatalf("single-file Grep count on >4MiB file failed: %+v", countOut)
	}

	// 3. files_with_matches mode succeeds cleanly.
	rawFiles, _ := json.Marshal(map[string]any{
		"pattern": "LARGE_FILE_NEEDLE_MATCH",
		"path":    "huge.log",
	})
	filesOut := (GrepTool{}).Execute(context.Background(), ec, rawFiles)
	if filesOut.IsError || strings.TrimSpace(filesOut.Text) != "huge.log" {
		t.Fatalf("single-file Grep files_with_matches on >4MiB file failed: %+v", filesOut)
	}
}

func TestBypassLocalTemporaryAccess(t *testing.T) {
	host := agent.NewLocalHostEnv(reviewFixtureDir(t), false, false)
	prompts := 0
	host.PermissionFn = func(context.Context, acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
		prompts++
		return acp.SelectedPermissionResult("reject_once"), nil
	}
	ec := &ExecContext{Host: host, Mode: "bypass", BypassPermissions: true, Reads: NewReadTracker()}
	ctx := context.Background()
	tmp := t.TempDir()
	file := filepath.Join(tmp, "sample.txt")
	args, _ := json.Marshal(map[string]string{"file_path": file, "content": "hello"})
	if out := (WriteTool{}).Execute(ctx, ec, args); out.IsError || prompts != 0 {
		t.Fatalf("temporary write: %+v prompts=%d", out, prompts)
	}
	read, _ := json.Marshal(map[string]string{"file_path": file})
	if out := (ReadTool{}).Execute(ctx, ec, read); out.IsError || prompts != 0 || !strings.Contains(out.Text, "hello") {
		t.Fatalf("temporary read: %+v prompts=%d", out, prompts)
	}
	if os.PathSeparator != '/' {
		return
	}
	run := func(cmd, cwd string) ToolOutput {
		raw, _ := json.Marshal(map[string]string{"command": cmd, "cwd": cwd})
		return (BashTool{}).Execute(ctx, ec, raw)
	}
	for _, tc := range [][2]string{{"cd /tmp && pwd", ""}, {"cat sample.txt", tmp}, {"cat '" + file + "'", ""}} {
		if out := run(tc[0], tc[1]); out.IsError || prompts != 0 {
			t.Fatalf("%v: %+v prompts=%d", tc, out, prompts)
		}
	}
	external := reviewFixtureDir(t)
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"ls /tmp '" + external + "'", "ls '" + link + "'", "ls /tmp-other"} {
		before := prompts
		if out := run(cmd, tmp); !out.IsError || prompts != before+1 {
			t.Fatalf("expected approval for %q: %+v prompts=%d", cmd, out, prompts)
		}
	}
	ec.Mode, ec.BypassPermissions = "auto", false
	if out := run("ls /tmp", ""); !out.IsError || prompts != 4 {
		t.Fatalf("auto mode must still review /tmp: %+v prompts=%d", out, prompts)
	}
}
