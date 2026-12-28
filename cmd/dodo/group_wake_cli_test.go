package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/cli"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/server"
)

func TestGroupCLIWake(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := t.TempDir()
	fakeCodex := filepath.Join(dir, "fake-codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\nsleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tools = map[string]string{"codex": fakeCodex}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:   dir,
		Config: cfg,
	})
	defer mgr.Close()

	sockDir := t.TempDir()
	sockPath := daemon.DaemonEndpoint(sockDir, dir+"/config.json", "gwake01")
	srv, err := daemon.NewServer("gwake01", sockPath, sockDir+"/gwake01.json", dir+"/config.json", "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetControlHandler(server.NewControlDispatcher(mgr).HandleControlRPC)
	srv.Start(0)
	defer srv.Close()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("wake-cli", "test", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID:       g.ID,
		Alias:         "helper",
		AgentID:       "codex",
		Source:        group.SourceSpawned,
		ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true},
		[]string{"wake", g.ID},
		cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 {
		t.Fatalf("wake CLI failed code=%d err=%v out=%s", code, err, out.String())
	}
	var resp group.Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal wake response: %v (%s)", err, out.String())
	}
	if !resp.OK || resp.WakeResult == nil || len(resp.WakeResult.Woken) != 1 || resp.WakeResult.Woken[0].Alias != "helper" {
		t.Fatalf("unexpected wake response: %+v", resp)
	}

	// Non-JSON summary when already online.
	out.Reset()
	code, err = cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath},
		[]string{"wake", g.ID},
		cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 || !strings.Contains(out.String(), "1 already online") {
		t.Fatalf("second wake failed code=%d err=%v out=%s", code, err, out.String())
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "missing", AgentID: "no-such-agent-binary-xyz", Source: group.SourceSpawned,
	}, false); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	code, err = cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true},
		[]string{"wake", g.ID},
		cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	)
	resp = group.Response{}
	if err != nil || code != 1 || json.Unmarshal(out.Bytes(), &resp) != nil || resp.OK ||
		resp.WakeResult == nil || len(resp.WakeResult.Failed) != 1 || resp.WakeResult.AlreadyOnline != 1 {
		t.Fatalf("expected non-zero exit and JSON failure details, code=%d err=%v out=%s", code, err, out.String())
	}
}

func TestGroupCLIHide(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := t.TempDir()
	fakeCodex := filepath.Join(dir, "fake-codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\nsleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Tools = map[string]string{"codex": fakeCodex}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:   dir,
		Config: cfg,
	})
	defer mgr.Close()

	sockDir := t.TempDir()
	sockPath := daemon.DaemonEndpoint(sockDir, dir+"/config.json", "ghide01")
	srv, err := daemon.NewServer("ghide01", sockPath, sockDir+"/ghide01.json", dir+"/config.json", "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetControlHandler(server.NewControlDispatcher(mgr).HandleControlRPC)
	srv.Start(0)
	defer srv.Close()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("hide-cli", "test", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	visible := false
	if _, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: g.ID, AgentID: "codex", Alias: "vis", Source: group.SourceSpawned, ManagedHidden: &visible,
	}); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code, err := cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath}, []string{"hide", g.ID, ","}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	); err == nil || code == 0 {
		t.Fatalf("empty target list should not hide everyone: code=%d err=%v out=%s", code, err, out.String())
	}
	out.Reset()
	code, err := cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true},
		[]string{"hide", g.ID},
		cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 {
		t.Fatalf("hide CLI failed code=%d err=%v out=%s", code, err, out.String())
	}
	var resp group.Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal hide response: %v (%s)", err, out.String())
	}
	if !resp.OK || resp.HideResult == nil || len(resp.HideResult.Hidden) != 1 || resp.HideResult.Hidden[0] != "vis" {
		t.Fatalf("unexpected hide response: %+v", resp)
	}

	out.Reset()
	code, err = cli.RunGroupWithGlobals(
		cli.MuxGlobalOpts{SocketPath: sockPath},
		[]string{"hide", g.ID},
		cli.MuxCLIEnv{Stdout: &out, Stderr: &out},
	)
	if err != nil || code != 0 || !strings.Contains(out.String(), "1 already hidden") {
		t.Fatalf("second hide failed code=%d err=%v out=%s", code, err, out.String())
	}
}
