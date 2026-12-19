package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func TestGroupCLIRoundTrip(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	const daemonID = "grp"
	cfgPath := filepath.Join(root, "config.json")
	sockPath := daemon.DaemonEndpoint(root, cfgPath, daemonID)
	metaPath := filepath.Join(root, "daemon.json")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer(daemonID, sockPath, metaPath, cfgPath, "0.2.0-test", root)
	if err != nil {
		t.Fatalf("daemon.NewServer: %v", err)
	}
	defer srv.Close()
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)

	run := func(stdin string, args ...string) (int, string) {
		t.Helper()
		var out bytes.Buffer
		env := muxCLIEnv{Stdout: &out, Stderr: &out}
		if stdin != "" {
			env.Stdin = strings.NewReader(stdin)
		}
		code, err := runGroupCLIWithGlobals(muxGlobalOpts{SocketPath: sockPath, JSON: true}, args, env)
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

	// 2. Discover candidates and attach running native pane
	_, raw = run("", "candidates", "--group", gid)
	var candResp group.Response
	if err := json.Unmarshal([]byte(raw), &candResp); err != nil {
		t.Fatalf("unmarshal candidates: %v\n%s", err, raw)
	}
	paneUID := ""
	for _, c := range candResp.Candidates {
		if c.Kind == "running_pane" && c.PaneUID != "" {
			paneUID = c.PaneUID
			break
		}
	}
	if paneUID == "" {
		t.Fatalf("expected at least one running_pane candidate, got %+v", candResp.Candidates)
	}

	_, raw = run("", "add", gid, "--pane", paneUID, "--as", "dodo", "--role", "Reviewer")
	var addResp group.Response
	if err := json.Unmarshal([]byte(raw), &addResp); err != nil {
		t.Fatalf("unmarshal add: %v\n%s", err, raw)
	}
	if addResp.Member == nil || addResp.Member.Alias != "dodo" {
		t.Fatalf("unexpected member: %+v", addResp.Member)
	}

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
	prompt, err := group.NewEngine(eng.Store(), nil).PostMessage(group.PostInput{GroupRef: gid, Body: "@dodo check", ReplyToRef: sendResp.Message.Code})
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
	if !replyResp.Settled || replyResp.Message == nil || replyResp.Message.SenderAlias != "dodo" {
		t.Fatalf("unexpected reply response: %+v", replyResp)
	}

	_, raw = run("", "round", gid, sendResp.Message.Code)
	var snapshot group.Response
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil || snapshot.Round == nil || snapshot.Round.Replied != 1 || snapshot.Round.Budget != 9 {
		t.Fatalf("round %s: %v", raw, err)
	}
	// 5. History, policy update, export, delete
	_, raw = run("", "history", gid)
	var histResp group.Response
	if err := json.Unmarshal([]byte(raw), &histResp); err != nil {
		t.Fatalf("unmarshal history: %v\n%s", err, raw)
	}
	if len(histResp.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(histResp.Messages))
	}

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
	muxCode, muxErr := runMuxCLIWithEnv([]string{"--socket", sockPath, "--json", "group", "list"}, muxCLIEnv{Stdout: &muxOut, Stderr: &muxOut})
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
	srv.SetControlHandler(m.HandleControlRPC)
	srv.Start(0)
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("test", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_missing"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	exit, err := runGroupCLIWithGlobals(muxGlobalOpts{SocketPath: sock}, []string{"send", g.Name, "@alice check", "--wait", "--timeout", "2s"}, muxCLIEnv{Stdout: &out, Stderr: &out})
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
	exit, err = runGroupCLIWithGlobals(muxGlobalOpts{SocketPath: sock, JSON: true}, []string{"send", g.Name, "@alice check", "--wait", "--timeout", "2s"}, muxCLIEnv{Stdout: &out, Stderr: &out})
	var resp group.Response
	if err != nil || exit != 1 || json.Unmarshal(out.Bytes(), &resp) != nil || resp.OK || resp.TimedOut || len(resp.Dispatches) != 1 || resp.Dispatches[0].Status != group.DispatchFailed {
		t.Fatalf("JSON wait exit=%d, error=%v, output=%q", exit, err, out.String())
	}
}
