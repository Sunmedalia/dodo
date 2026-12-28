package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"dodo/internal/cli"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/server"
)

var (
	fakeCodexExeOnce sync.Once
	fakeCodexExeBin  []byte
	fakeCodexExeErr  error
)

func setupFakeCodexBinDir(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	if runtime.GOOS == "windows" {
		fakeCodexExeOnce.Do(func() {
			buildDir, err := os.MkdirTemp("", "dodo-fake-codex-*")
			if err != nil {
				fakeCodexExeErr = err
				return
			}
			defer os.RemoveAll(buildDir)
			src := filepath.Join(buildDir, "main.go")
			out := filepath.Join(buildDir, "codex.exe")
			code := "package main\nimport (\"os\"; \"time\")\nfunc main() {\n\tif len(os.Args) > 1 && os.Args[1] == \"--help\" {\n\t\t_, _ = os.Stdout.WriteString(\"--config\\n\")\n\t\treturn\n\t}\n\ttime.Sleep(30 * time.Second)\n}\n"
			if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
				fakeCodexExeErr = err
				return
			}
			if raw, err := exec.Command("go", "build", "-o", out, src).CombinedOutput(); err != nil {
				fakeCodexExeErr = fmt.Errorf("go build fake codex.exe: %w: %s", err, string(raw))
				return
			}
			fakeCodexExeBin, fakeCodexExeErr = os.ReadFile(out)
		})
		if fakeCodexExeErr != nil {
			t.Fatalf("build fake codex.exe: %v", fakeCodexExeErr)
		}
		if err := os.WriteFile(filepath.Join(binDir, "codex.exe"), fakeCodexExeBin, 0o755); err != nil {
			t.Fatal(err)
		}
		return binDir
	}
	script := "#!/bin/sh\nif [ \"$1\" = --help ]; then echo --config; exit 0; fi\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(binDir, "codex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func TestGroupCLIRoundTrip(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	const daemonID = "grp"
	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(root, cfgPath, daemonID)
	metaPath := filepath.Join(root, "daemon.json")

	cfg := config.Default()
	cfg.ExtraPaths = append(cfg.ExtraPaths, setupFakeCodexBinDir(t))
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer(daemonID, sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatalf("daemon.NewServer: %v", err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(mgr).HandleControlRPC)
	srv.Start(0)

	run := func(stdin string, args ...string) (int, string) {
		t.Helper()
		var out bytes.Buffer
		env := cli.MuxCLIEnv{Stdout: &out, Stderr: &out}
		if stdin != "" {
			env.Stdin = strings.NewReader(stdin)
		}
		code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true}, args, env)
		if err != nil {
			t.Fatalf("group %v error: %v (out=%s)", args, err, out.String())
		}
		return code, out.String()
	}

	// 1. Create group
	code, raw := run("", "create", "auth-review", "--topic", "Review JWT", "--max-hops", "4", "--mode", "sequential", "--max-dispatches", "9", "--max-parallel", "2", "--round-timeout", "90")
	if code != 0 {
		t.Fatalf("create code=%d", code)
	}
	var createResp group.Response
	if err := json.Unmarshal([]byte(raw), &createResp); err != nil {
		t.Fatalf("unmarshal create: %v\n%s", err, raw)
	}
	if createResp.Group == nil || createResp.Group.Name != "auth-review" || createResp.Group.Policy.MaxAgentHops != 4 {
		t.Fatalf("unexpected created group: %+v", createResp.Group)
	}
	policy := createResp.Group.Policy
	if policy.MaxDispatchesPerRound != 9 || policy.MaxParallelAgents != 2 || policy.RoundTimeoutSec != 90 {
		t.Fatalf("unexpected policy: %+v", policy)
	}
	gid := createResp.Group.ID

	// 2. Discover candidates and add external CLI member (codex)
	_, raw = run("", "candidates", "--group", gid)
	var candResp group.Response
	if err := json.Unmarshal([]byte(raw), &candResp); err != nil {
		t.Fatalf("unmarshal candidates: %v\n%s", err, raw)
	}
	foundCodex := false
	for _, c := range candResp.Candidates {
		if c.AgentID == "codex" {
			foundCodex = true
			break
		}
	}
	if !foundCodex {
		t.Fatalf("expected codex candidate, got %+v", candResp.Candidates)
	}

	_, raw = run("", "add", gid, "--agent", "codex", "--as", "codex", "--role", "Reviewer")
	var addResp group.Response
	if err := json.Unmarshal([]byte(raw), &addResp); err != nil {
		t.Fatalf("unmarshal add: %v\n%s", err, raw)
	}
	if addResp.Member == nil || addResp.Member.Alias != "codex" || addResp.Member.PaneUID == "" {
		t.Fatalf("unexpected member: %+v", addResp.Member)
	}
	paneUID := addResp.Member.PaneUID

	// 3. Send a human note via --stdin.
	_, raw = run("check `token.go` $JWT", "send", gid, "--stdin")
	var sendResp group.Response
	if err := json.Unmarshal([]byte(raw), &sendResp); err != nil {
		t.Fatalf("unmarshal send: %v\n%s", err, raw)
	}
	if sendResp.Message == nil || len(sendResp.Dispatches) != 0 || !strings.Contains(sendResp.Message.Body, "$JWT") {
		t.Fatalf("unexpected note: %+v", sendResp)
	}
	// Seed a pending dispatch without racing a real model turn against the CLI reply.
	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := group.NewEngine(eng.Store(), nil).PostMessage(group.PostInput{GroupRef: gid, Body: "@codex check", ReplyToRef: sendResp.Message.Code})
	if err != nil || len(prompt.Dispatches) != 1 {
		t.Fatal(prompt, err)
	}
	dispID := prompt.Dispatches[0].ID

	// 4. Reply using DODO_GROUP_ID / DODO_PANE_UID env vars
	t.Setenv("DODO_GROUP_ID", gid)
	t.Setenv("DODO_PANE_UID", paneUID)
	_, raw = run("Looks good overall!", "reply", "--dispatch", dispID, "--stdin")
	var replyResp group.Response
	if err := json.Unmarshal([]byte(raw), &replyResp); err != nil {
		t.Fatalf("unmarshal reply: %v\n%s", err, raw)
	}
	if !replyResp.Settled || replyResp.Message == nil || replyResp.Message.SenderAlias != "codex" {
		t.Fatalf("unexpected reply response: %+v", replyResp)
	}

	_, raw = run("", "round", gid, sendResp.Message.Code)
	var snapshot group.Response
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil || snapshot.Round == nil || snapshot.Round.Replied != 1 || snapshot.Round.Budget != 9 {
		t.Fatalf("round %s: %v", raw, err)
	}
	// 5. History (including --before), search, policy update, export, delete
	_, raw = run("", "history", gid)
	var histResp group.Response
	if err := json.Unmarshal([]byte(raw), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v\n%s", err, raw)
	}
	if len(histResp.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(histResp.Messages))
	}

	_, raw = run("", "history", gid, "--before", "3", "--limit", "1")
	var beforeResp group.Response
	if err := json.Unmarshal([]byte(raw), &beforeResp); err != nil {
		t.Fatalf("unmarshal history --before: %v\n%s", err, raw)
	}
	if !beforeResp.HasMore || len(beforeResp.Messages) != 1 || beforeResp.Messages[0].GroupSeq != 2 {
		t.Fatalf("unexpected history --before response: hasMore=%v msgs=%+v", beforeResp.HasMore, beforeResp.Messages)
	}

	_, raw = run("", "search", gid, "Looks good", "--limit", "10")
	var searchResp group.Response
	if err := json.Unmarshal([]byte(raw), &searchResp); err != nil {
		t.Fatalf("unmarshal search: %v\n%s", err, raw)
	}
	if len(searchResp.Messages) != 1 || !strings.Contains(searchResp.Messages[0].Body, "Looks good overall!") {
		t.Fatalf("unexpected search response: %+v", searchResp.Messages)
	}

	// Member pane cannot invoke operator-only actions or read another group.
	otherGroup, err := eng.Store().CreateGroup("private-other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatalf("create other group: %v", err)
	}
	for _, blocked := range [][]string{
		{"policy", gid, "--mode", "parallel"},
		{"export", gid},
		{"archive", gid},
		{"delete", gid, "--yes"},
		{"edit", gid, "codex", "--role", "hijack"},
		{"history", otherGroup.ID},
		{"search", otherGroup.ID, "anything"},
		{"show", otherGroup.ID},
	} {
		var out bytes.Buffer
		if _, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true}, blocked, cli.MuxCLIEnv{Stdout: &out, Stderr: &out}); err == nil {
			t.Fatalf("expected member pane to be rejected for %v, got output: %s", blocked, out.String())
		}
	}

	// Switch back to operator context for admin operations.
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_GROUP_ID", "")
	_, _ = run("", "delete", otherGroup.ID, "--yes")

	_, raw = run("", "policy", gid, "--agent-mentions", "off", "--max-hops", "2", "--max-parallel", "1", "--mode", "independent")
	var polResp group.Response
	if err := json.Unmarshal([]byte(raw), &polResp); err != nil {
		t.Fatalf("unmarshal policy: %v\n%s", err, raw)
	}
	if polResp.Group.Policy.DispatchMode != "independent" || polResp.Group.Policy.MaxParallelAgents != 1 || polResp.Group.Policy.AllowAgentMentions || polResp.Group.Policy.MaxAgentHops != 2 {
		t.Fatalf("unexpected policy: %+v", polResp.Group.Policy)
	}

	_, raw = run("", "export", gid)
	var expResp group.Response
	if err := json.Unmarshal([]byte(raw), &expResp); err != nil {
		t.Fatalf("unmarshal export: %v\n%s", err, raw)
	}
	if !strings.Contains(expResp.Markdown, "# #auth-review") || !strings.Contains(expResp.Markdown, "Looks good overall!") {
		t.Fatalf("unexpected markdown export:\n%s", expResp.Markdown)
	}

	// Forwarded via `dodo mux group list`
	var muxOut bytes.Buffer
	muxCode, muxErr := cli.RunMuxWithEnv([]string{"--socket", sockPath, "--json", "group", "list"}, cli.MuxCLIEnv{Stdout: &muxOut, Stderr: &muxOut})
	if muxErr != nil || muxCode != 0 || !strings.Contains(muxOut.String(), "auth-review") {
		t.Fatalf("mux group list failed: code=%d err=%v out=%s", muxCode, muxErr, muxOut.String())
	}

	_, _ = run("", "delete", gid, "--yes")
	_, raw = run("", "list")
	var listResp group.Response
	_ = json.Unmarshal([]byte(raw), &listResp)
	if len(listResp.Groups) != 0 {
		t.Fatalf("expected 0 groups after delete, got %+v", listResp.Groups)
	}
}

func TestGroupCLIWait(t *testing.T) {
	t.Setenv("DODO_PANE_REF", "")
	t.Setenv("DODO_PANE_UID", "")
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	sock := daemon.DaemonEndpoint(dir, cfg, "rr")
	m := core.NewWorkspaceManager(core.ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	srv, err := daemon.NewServer("rr", sock, filepath.Join(dir, "meta.json"), cfg, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(m).HandleControlRPC)
	srv.Start(0)
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("test", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alice", AgentID: "codex", PaneUID: "pn_missing"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	exit, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"send", g.Name, "@alice check", "--wait", "--timeout", "2s"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Store().Round(g.ID, "")
	if err != nil || len(r.Dispatches) != 1 {
		t.Fatal(err, r)
	}
	if r.Dispatches[0].Status != group.DispatchFailed || exit != 1 || !strings.Contains(out.String(), "@alice failed") {
		t.Fatalf("all recipients failed but exit=%d, output=%q", exit, out.String())
	}
	out.Reset()
	exit, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"send", g.Name, "@alice check", "--wait", "--timeout", "2s"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	var resp group.Response
	if err != nil || exit != 1 || json.Unmarshal(out.Bytes(), &resp) != nil || resp.OK || resp.TimedOut || len(resp.Dispatches) != 1 || resp.Dispatches[0].Status != group.DispatchFailed {
		t.Fatalf("JSON wait exit=%d, error=%v, output=%q", exit, err, out.String())
	}
}

func TestGroupCLIDecisions(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	sock := daemon.DaemonEndpoint(dir, cfg, "dec")
	m := core.NewWorkspaceManager(core.ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	srv, err := daemon.NewServer("dec", sock, filepath.Join(dir, "meta.json"), cfg, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(m).HandleControlRPC)
	srv.Start(0)

	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("arch", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", PaneUID: "pn_codex"}, false); err != nil {
		t.Fatal(err)
	}
	r1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "round 1"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "round 2"})
	if err != nil {
		t.Fatal(err)
	}

	// Empty list text output.
	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decisions", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "No decisions recorded yet") {
		t.Fatalf("empty decisions output: code=%d err=%v out=%q", code, err, out.String())
	}

	// Agent pane cannot record a human decision.
	t.Setenv("DODO_PANE_UID", "pn_codex")
	out.Reset()
	if _, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decision", g.Name, "bad agent decision"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out}); err == nil {
		t.Fatal("expected agent pane to be rejected by dodo group decision")
	}
	t.Setenv("DODO_PANE_UID", "")

	// Record decision on round 1 (mentioning @codex must NOT wake codex) and round 2.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decision", g.Name, "--round", r1.Message.Code, "@codex use WAL"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decision r1 failed: code=%d err=%v out=%s", code, err, out.String())
	}
	var decResp group.Response
	if err := json.Unmarshal(out.Bytes(), &decResp); err != nil || decResp.Message == nil || decResp.Message.Intent != "decision" || decResp.Message.RoundSeq != r1.Message.GroupSeq {
		t.Fatalf("unexpected decision JSON: %s (%v)", out.String(), err)
	}
	if active, aerr := e.Store().ActiveDispatches(g.ID); aerr != nil || len(active) != 0 {
		t.Fatalf("decision woke agent: %+v err=%v", active, aerr)
	}

	// Omitting --round attaches to the latest human message's round (round #1 here, since d1 was the latest human message).
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decision", g.Name, "keep latest round"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "round #1") {
		t.Fatalf("decision default round failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// Explicit --round attaches to round #2.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decision", g.Name, "--round", r2.Message.Code, "keep schema v4"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "round #2") {
		t.Fatalf("decision r2 failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// List all decisions in text mode.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decisions", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "@codex use WAL") || !strings.Contains(out.String(), "keep schema v4") {
		t.Fatalf("decisions list failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// Filter by round 2 in JSON mode.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decisions", g.Name, "--round", r2.Message.Code}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decisions --round failed: code=%d err=%v out=%s", code, err, out.String())
	}
	var listResp group.Response
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || len(listResp.Messages) != 1 || listResp.Messages[0].Body != "keep schema v4" {
		t.Fatalf("unexpected filtered decisions JSON: %s (%v)", out.String(), err)
	}
}

func TestGroupCLIAdminAddEditShowSend(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	sockDir, err := os.MkdirTemp("", "dda-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	const daemonID = "adm"
	cfgPath := filepath.Join(root, "config.json")
	sock := daemon.DaemonEndpoint(sockDir, cfgPath, daemonID)
	metaPath := filepath.Join(sockDir, "daemon.json")
	cfg := config.Default()
	cfg.ExtraPaths = append(cfg.ExtraPaths, setupFakeCodexBinDir(t))
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	srv, err := daemon.NewServer(daemonID, sock, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(mgr).HandleControlRPC)
	srv.Start(0)
	e, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("team", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "peer1", AgentID: "codex", PaneUID: "pn_p1"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "peer2", AgentID: "claude", PaneUID: "pn_p2"}, false); err != nil {
		t.Fatal(err)
	}

	// Add admin member via CLI --admin.
	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"add", g.Name, "--agent", "codex", "--as", "lead", "--admin"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "[admin]") {
		t.Fatalf("group add --admin failed: code=%d err=%v out=%q", code, err, out.String())
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var leadPane string
	for _, m := range members {
		if m.Alias == "lead" {
			leadPane = m.PaneUID
			if !m.Admin {
				t.Fatalf("expected lead Admin=true, got %+v", m)
			}
		}
	}
	if leadPane == "" {
		t.Fatal("lead member missing")
	}

	// show displays [admin].
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"show", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "[admin]") {
		t.Fatalf("group show missing [admin]: code=%d err=%v out=%q", code, err, out.String())
	}

	// Admin pane running `dodo group send team "@all check"` dispatches 2 peers as SenderAgent @lead.
	t.Setenv("DODO_PANE_UID", leadPane)
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"send", g.Name, "@all check"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("admin group send failed: code=%d err=%v out=%s", code, err, out.String())
	}
	var sendResp group.Response
	if err := json.Unmarshal(out.Bytes(), &sendResp); err != nil {
		t.Fatal(err)
	}
	if sendResp.Message == nil || sendResp.Message.SenderType != group.SenderAgent || sendResp.Message.SenderAlias != "lead" || len(sendResp.Dispatches) != 2 {
		t.Fatalf("unexpected admin send JSON: %s", out.String())
	}

	// Revoke admin via CLI edit --admin off (operator).
	t.Setenv("DODO_PANE_UID", "")
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"edit", g.Name, "lead", "--admin", "off"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || strings.Contains(out.String(), "[admin]") {
		t.Fatalf("group edit --admin off failed: code=%d err=%v out=%q", code, err, out.String())
	}
	// Non-admin pane send emits warning and 0 dispatches.
	t.Setenv("DODO_PANE_UID", leadPane)
	var stdout, stderr bytes.Buffer
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"send", g.Name, "@all again"}, cli.MuxCLIEnv{Stdout: &stdout, Stderr: &stderr})
	if err != nil || code != 0 || !strings.Contains(stdout.String(), "0 dispatch(es)") || !strings.Contains(stderr.String(), "Warning:") {
		t.Fatalf("expected non-admin send warning: code=%d err=%v stdout=%q stderr=%q", code, err, stdout.String(), stderr.String())
	}
}

func TestGroupCLIPassClaimAnyAndAgentPassPolicy(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	sockDir, err := os.MkdirTemp("", "ddp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	const daemonID = "passclaim"
	cfgPath := filepath.Join(root, "config.json")
	sock := daemon.DaemonEndpoint(sockDir, cfgPath, daemonID)
	metaPath := filepath.Join(sockDir, "daemon.json")
	cfg := config.Default()
	cfg.ExtraPaths = append(cfg.ExtraPaths, setupFakeCodexBinDir(t))
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	srv, err := daemon.NewServer(daemonID, sock, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(mgr).HandleControlRPC)
	srv.Start(0)
	e, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("ops", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "a", AgentID: "claude", PaneUID: "pn_a"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "b", AgentID: "gemini", PaneUID: "pn_b"}, false); err != nil {
		t.Fatal(err)
	}

	// dodo group send --any creates IntentAny message with 2 dispatches.
	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"send", g.Name, "--any", "@all quick check"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("send --any failed: code=%d err=%v out=%s", code, err, out.String())
	}
	var sr group.Response
	if err := json.Unmarshal(out.Bytes(), &sr); err != nil || sr.Message == nil || sr.Message.Intent != group.IntentAny || len(sr.Dispatches) != 2 {
		t.Fatalf("unexpected send --any JSON: %s (%v)", out.String(), err)
	}

	// Post a deterministic /any round via nil-runtime engine sharing the same store
	// so fake test panes stay queued instead of immediately failing offline.
	detEng := group.NewEngine(e.Store(), nil)
	det, err := detEng.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Any:        true,
		Body:       "@all deterministic claim test",
	})
	if err != nil || len(det.Dispatches) != 2 {
		t.Fatalf("deterministic post failed: %+v err=%v", det, err)
	}

	// @a claims, @b loses claim with exit 0.
	t.Setenv("DODO_PANE_UID", "pn_a")
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"claim", "--group", g.Name, "--dispatch", det.Dispatches[0].ID}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Claimed") || !strings.Contains(out.String(), "@b") {
		t.Fatalf("claim winner failed: code=%d err=%v out=%q", code, err, out.String())
	}
	t.Setenv("DODO_PANE_UID", "pn_b")
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"claim", "--group", g.Name, "--dispatch", det.Dispatches[1].ID}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Not claimed") || !strings.Contains(out.String(), "@a") {
		t.Fatalf("claim loser failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// @a passes on claimed dispatch with reason.
	t.Setenv("DODO_PANE_UID", "pn_a")
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"pass", "--group", g.Name, "--dispatch", det.Dispatches[0].ID, "--reason", "outside scope"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Passed") || !strings.Contains(out.String(), "outside scope") {
		t.Fatalf("pass failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// Toggle --agent-pass off via CLI policy.
	t.Setenv("DODO_PANE_UID", "")
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"policy", g.Name, "--agent-pass", "off"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "agentPass=false") {
		t.Fatalf("policy --agent-pass off failed: code=%d err=%v out=%q", code, err, out.String())
	}

	// Decision --supersede and decisions --all CLI flags.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decision", g.Name, "initial choice"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decision 1 failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var dec1 group.Response
	if err := json.Unmarshal(out.Bytes(), &dec1); err != nil || dec1.Message == nil {
		t.Fatalf("unmarshal dec1: %v out=%s", err, out.String())
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decision", g.Name, "--supersede", dec1.Message.Code, "final choice"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decision 2 --supersede failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var dec2 group.Response
	if err := json.Unmarshal(out.Bytes(), &dec2); err != nil || len(dec2.SupersededCodes) != 1 || dec2.SupersededCodes[0] != dec1.Message.Code {
		t.Fatalf("unexpected dec2 response: %+v out=%s", dec2, out.String())
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decisions", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decisions active failed: code=%d err=%v", code, err)
	}
	var decActive group.Response
	if err := json.Unmarshal(out.Bytes(), &decActive); err != nil || len(decActive.Messages) != 1 || decActive.Messages[0].Code != dec2.Message.Code {
		t.Fatalf("expected only active decision, got %+v out=%s", decActive, out.String())
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decisions", g.Name, "--all"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decisions --all failed: code=%d err=%v", code, err)
	}
	var decAll group.Response
	if err := json.Unmarshal(out.Bytes(), &decAll); err != nil || len(decAll.Messages) != 2 {
		t.Fatalf("expected 2 decisions with --all, got %+v out=%s", decAll, out.String())
	}

	// Repeatable/CSV --supersede and non-JSON stdout printing `supersedes <codes>`.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"decision", g.Name, "side choice"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("decision 3 failed: code=%d err=%v out=%q", code, err, out.String())
	}
	var dec3 group.Response
	if err := json.Unmarshal(out.Bytes(), &dec3); err != nil || dec3.Message == nil {
		t.Fatalf("unmarshal dec3: %v out=%s", err, out.String())
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"decision", g.Name, "--supersede", dec2.Message.Code, "--supersede", dec3.Message.Code, "consolidated choice"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "supersedes ") || !strings.Contains(out.String(), dec2.Message.Code) || !strings.Contains(out.String(), dec3.Message.Code) {
		t.Fatalf("repeatable --supersede text output unexpected: code=%d err=%v out=%q", code, err, out.String())
	}
}

func TestGroupCLIMemoryPolicy(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	sock := daemon.DaemonEndpoint(dir, cfg, "memcli")
	m := core.NewWorkspaceManager(core.ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	srv, err := daemon.NewServer("memcli", sock, filepath.Join(dir, "meta.json"), cfg, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetControlHandler(server.NewControlDispatcher(m).HandleControlRPC)
	srv.Start(0)

	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("mem", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{
		"policy", g.Name,
		"--auto-round-summary", "on",
		"--round-summary-keep-raw", "4",
		"--auto-compact", "on",
		"--compact-threshold", "0.75",
		"--compact-every-rounds", "6",
	}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("policy memory flags failed: code=%d err=%v out=%q", code, err, out.String())
	}
	wantLine := "Memory: autoRoundSummary=true keepRawRounds=4 autoCompact=true compactThreshold=0.75 compactEveryRounds=6"
	if !strings.Contains(out.String(), wantLine) {
		t.Fatalf("expected %q in policy output, got %q", wantLine, out.String())
	}

	// JSON output reflects updated fields.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"policy", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("policy --json failed: code=%d err=%v", code, err)
	}
	var polResp group.Response
	if err := json.Unmarshal(out.Bytes(), &polResp); err != nil || polResp.Group == nil {
		t.Fatalf("unmarshal policy resp: %v out=%s", err, out.String())
	}
	p := polResp.Group.Policy
	if !p.AutoRoundSummary || p.RoundSummaryKeepRawRounds != 4 || !p.AutoCompactMembers || p.MemberCompactThreshold != 0.75 || p.MemberCompactEveryRounds != 6 {
		t.Fatalf("unexpected persisted policy: %+v", p)
	}

	// Out-of-range validation errors.
	for _, badArgs := range [][]string{
		{"--round-summary-keep-raw", "0"},
		{"--round-summary-keep-raw", "25"},
		{"--compact-threshold", "0.1"},
		{"--compact-threshold", "1.2"},
		{"--compact-threshold", "NaN"},
		{"--compact-every-rounds", "1"},
		{"--compact-every-rounds", "150"},
	} {
		fs, _ := cli.NewGroupFlagSet("policy", cli.MuxGlobalOpts{})
		cli.BindRoundPolicy(fs, &group.PolicyPatch{})
		if err := fs.Parse(badArgs); err == nil {
			t.Fatalf("expected validation error for %v", badArgs)
		}
	}

	// Summaries: empty text, populated text, and --json.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"summaries", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "No round summaries recorded yet.") {
		t.Fatalf("empty summaries unexpected: code=%d err=%v out=%q", code, err, out.String())
	}

	if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    1,
		Source:      "summarize",
		SummaryText: "Consensus: ship WAL ledger.",
	}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"summaries", g.Name, "--limit", "5"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "round #1 [summarize]") || !strings.Contains(out.String(), "Consensus: ship WAL ledger.") {
		t.Fatalf("populated summaries text unexpected: code=%d err=%v out=%q", code, err, out.String())
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock, JSON: true}, []string{"summaries", g.Name}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("summaries --json failed: code=%d err=%v", code, err)
	}
	var sumResp group.Response
	if err := json.Unmarshal(out.Bytes(), &sumResp); err != nil || len(sumResp.RoundSummaries) != 1 || sumResp.RoundSummaries[0].RoundSeq != 1 {
		t.Fatalf("unexpected summaries JSON: err=%v resp=%+v out=%s", err, sumResp, out.String())
	}

	// Negative limit rejected.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sock}, []string{"summaries", g.Name, "--limit", "-1"}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err == nil || code == 0 {
		t.Fatalf("expected error for negative --limit, got code=%d err=%v", code, err)
	}
}
