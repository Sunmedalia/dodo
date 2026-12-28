package main

import (
	"bytes"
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

func TestGroupCLIPresetsEditAndArchive(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root, err := os.MkdirTemp("", "dl-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	const daemonID = "lc"
	cfgPath := filepath.Join(root, "c.json")
	sockPath := daemon.DaemonEndpoint(root, cfgPath, daemonID)
	metaPath := filepath.Join(root, "d.json")

	cfg := config.Default()
	fakeCodex := filepath.Join(root, "fake-codex")
	if err := os.WriteFile(fakeCodex, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cfg.Tools = map[string]string{"codex": fakeCodex}
	mode := "independent"
	hops := 2
	cfg.GroupPresets = map[string]config.GroupPreset{
		"solo-codex": {
			Description: "Single external CLI + missing CLI",
			Topic:       "Solo review",
			Policy:      &config.GroupPresetPolicy{DispatchMode: &mode, MaxAgentHops: &hops},
			Members: []config.GroupPresetMember{
				{Agent: "codex", Alias: "codex", Role: "Reviewer", Model: "o3", Effort: "low"},
				{Agent: "no-such-cli-preset-test", Alias: "ghost"},
			},
		},
	}

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      cfg,
		InboxPath:   filepath.Join(root, "inbox", "lc.jsonl"),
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

	runJSON := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sockPath, JSON: true}, args, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
		if err != nil || code != 0 {
			t.Fatalf("group %v failed code=%d err=%v out=%s", args, code, err, out.String())
		}
		return out.String()
	}

	// 1. presets
	raw := runJSON("presets")
	var presetsResp group.Response
	if err := json.Unmarshal([]byte(raw), &presetsResp); err != nil {
		t.Fatalf("unmarshal presets: %v", err)
	}
	found := false
	for _, p := range presetsResp.Presets {
		if p.ID == "solo-codex" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected solo-codex preset, got %+v", presetsResp.Presets)
	}

	// 2. create --preset
	raw = runJSON("create", "lc-room", "--preset", "solo-codex")
	var createResp group.Response
	if err := json.Unmarshal([]byte(raw), &createResp); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	if createResp.Group == nil || createResp.PresetResult == nil {
		t.Fatalf("expected group and presetResult: %+v", createResp)
	}
	if len(createResp.PresetResult.Added) != 1 || len(createResp.PresetResult.Skipped) != 1 {
		t.Fatalf("expected 1 added and 1 skipped: %+v", createResp.PresetResult)
	}
	gid := createResp.Group.ID

	// 3. edit member (model, effort, alias)
	raw = runJSON("edit", gid, "codex", "--as", "lead", "--role", "Chair", "--model", "o4-mini", "--effort", "high")
	var editResp group.Response
	if err := json.Unmarshal([]byte(raw), &editResp); err != nil {
		t.Fatalf("unmarshal edit: %v", err)
	}
	if editResp.Member == nil || editResp.Member.Alias != "lead" || editResp.Member.ModelOverride != "o4-mini" || editResp.Member.ReasoningEffort != "high" {
		t.Fatalf("unexpected edited member: %+v", editResp.Member)
	}

	// 4. archive & list --all / --archived
	runJSON("archive", gid)
	var activeAfterArchive group.Response
	_ = json.Unmarshal([]byte(runJSON("list")), &activeAfterArchive)
	if len(activeAfterArchive.Groups) != 0 {
		t.Fatalf("expected 0 active groups after archive, got %+v", activeAfterArchive.Groups)
	}
	var archivedList group.Response
	_ = json.Unmarshal([]byte(runJSON("list", "--archived")), &archivedList)
	if len(archivedList.Groups) != 1 || !archivedList.Groups[0].Archived {
		t.Fatalf("expected 1 archived group, got %+v", archivedList.Groups)
	}
	var allList group.Response
	_ = json.Unmarshal([]byte(runJSON("list", "--all")), &allList)
	if len(allList.Groups) != 1 {
		t.Fatalf("expected 1 group with --all, got %+v", allList.Groups)
	}

	// 5. unarchive
	var out bytes.Buffer
	code, err := cli.RunGroupWithGlobals(cli.MuxGlobalOpts{SocketPath: sockPath}, []string{"unarchive", gid}, cli.MuxCLIEnv{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Unarchived group #lc-room") {
		t.Fatalf("unarchive failed code=%d err=%v out=%s", code, err, out.String())
	}
	var restoredList group.Response
	_ = json.Unmarshal([]byte(runJSON("list")), &restoredList)
	if len(restoredList.Groups) != 1 || restoredList.Groups[0].Archived {
		t.Fatalf("expected group restored to active list, got %+v", restoredList.Groups)
	}
}
