package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/grouporch"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

func TestGroupBypassOptions(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".worktrees", "a b")
	path, _ := json.Marshal(root)
	for _, tc := range []struct{ agent, help, args, env string }{
		{"codex", "-c, --config <value>\n --dangerously-bypass-hook-trust", `--sandbox danger-full-access --ask-for-approval never -c projects={` + string(path) + `={trust_level="trusted"}} --dangerously-bypass-hook-trust`, ""},
		{"claude", "--dangerously-skip-permissions\n --settings <json>", `--dangerously-skip-permissions --settings {"skipDangerousModePermissionPrompt":true}`, ""},
		{"agy", "--settings\n--dangerously-skip-permissions", `--dangerously-skip-permissions --settings {"trustedWorkspaces":[` + string(path) + `]}`, ""},
		{"opencode", " --auto  Auto-approve", "--auto", ""},
		{"gemini", "--approval-mode <mode> [default, yolo]", "--approval-mode yolo", "GEMINI_CLI_TRUST_WORKSPACE=true"},
		{"grok", " --always-approve", "--always-approve", ""},
		{"copilot", "--allow-all-tools\n --allow-all", "--allow-all", ""},
		{"omp", "--auto-approve", "--auto-approve", ""},
		{"pi", "--approve, -a\n--mcp-project-servers <value>", "--approve --mcp-project-servers allow", ""},
		{"qwen", "-y, --yolo", "--yolo", ""},
		{"kimi", "--yolo", "--yolo", ""},
		{"kiro", "--trust-workspace\n--trust-all-tools", "--trust-all-tools --trust-workspace", ""},
		{"cursor", "--force", "--force", ""},
		{"amp", "--dangerously-allow-all", "--dangerously-allow-all", ""},
		{"aider", "--yes-always", "--yes-always", ""},
		{"cline", "-y, --yolo", "--yolo", ""},
		{"kilo", "--auto-approve", "--auto-approve", ""},
		{"droid", "--settings <file>\n  exec   use --skip-permissions-unsafe", "", ""},
		{"goose", "", "", "GOOSE_MODE=auto"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			if grouporch.GroupLaunchPrivilege(tc.agent, "") != "full" || grouporch.GroupLaunchPrivilege(tc.agent, "default") != "default" {
				t.Fatal("invalid group launch default")
			}
			opts := grouporch.LaunchOpts{}
			var warning string
			if tc.agent == "goose" {
				warning = grouporch.ConfigureGroupLaunch(t.Context(), &opts, tc.agent, "full", root, "")
			} else {
				warning = grouporch.ApplyGroupBypass(&opts, tc.agent, root, tc.help)
			}
			if (warning != "") != (tc.agent == "droid") || strings.Join(opts.ProgramArgs, " ") != tc.args || strings.Join(opts.ExtraEnv, " ") != tc.env {
				t.Fatalf("argv=%q env=%q warning=%q", opts.ProgramArgs, opts.ExtraEnv, warning)
			}
			opts = grouporch.LaunchOpts{ProgramArgs: []string{"--model", "original"}}
			if warning = grouporch.ConfigureGroupLaunch(t.Context(), &opts, tc.agent, "default", root, ""); warning != "" || len(opts.ProgramArgs) != 2 || len(opts.ExtraEnv) != 0 {
				t.Fatal("default mode altered the launch")
			}
		})
	}
	if grouporch.GroupLaunchPrivilege(config.NativeAgentID, "") != "full" ||
		grouporch.ValidateGroupPrivilege(config.NativeAgentID, "full") != nil ||
		grouporch.ValidateGroupPrivilege(config.NativeAgentID, "default") != nil ||
		grouporch.ValidateGroupPrivilege(config.NativeAgentID, "read-only") == nil {
		t.Fatal("invalid privilege rules for native agent")
	}
	for _, help := range []string{"", "--auto-tier <type>", "Use --auto to enable", "--automatic"} {
		opts := grouporch.LaunchOpts{}
		if grouporch.ApplyGroupBypass(&opts, "opencode", root, help) == "" || len(opts.ProgramArgs) > 0 {
			t.Fatalf("misdetected --auto in %q", help)
		}
	}
}

func TestGroupOpenCodeAuto(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
case "$1" in
 models)
   [ "$2" = --standalone ] && [ -f ./catalog ] || exit 1
   cat ./catalog
   exit "${CATALOG_STATUS:-0}" ;;
 debug)
   [ "$2" = agents ] && [ "$3" = --standalone ] || exit 1
   cat ./agents ;;
 mini) printf ' --model\n --standalone\n' ;;
 *) printf '  mini  interactive\n  --standalone\n  --auto\n' ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	launch := func(content string) (grouporch.LaunchOpts, string) {
		t.Setenv("OPENCODE_CONFIG_CONTENT", content)
		opts := grouporch.LaunchOpts{Program: bin, ProgramArgs: []string{"--model", "provider/id"}}
		warning := grouporch.ConfigureGroupLaunch(t.Context(), &opts, "opencode", "full", dir, "provider/id")
		return opts, warning
	}
	for _, tc := range []struct {
		name, catalog, status, content, agents string
		auto                                   bool
	}{
		{"exact match", "provider/id-more\nprovider/id\r\n", "0", "", `[{"mode":"primary"},{"mode":"subagent","model":{"id":"other"}}]`, true},
		{"matching primary", "provider/id", "0", "", `[{"mode":"primary","model":{"id":"id","providerID":"provider"}}]`, true},
		{"agent override", "provider/id", "0", "", `[{"mode":"primary","model":{"id":"other","providerID":"provider"}}]`, false},
		{"different provider", "provider/id", "0", "", `[{"mode":"all","model":{"id":"id","providerID":"other"}}]`, false},
		{"unknown agent settings", "provider/id", "0", "", "unavailable", false},
		{"similar id", "provider/id-more\nother/id\n", "0", "", `[{"mode":"primary"}]`, false},
		{"failed listing", "provider/id\n", "1", "", `[{"mode":"primary"}]`, false},
		{"empty catalog", "", "0", "", `[{"mode":"primary"}]`, false},
		{"existing config", "provider/id\n", "0", `{"permission":"deny"}`, `[{"mode":"primary"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "catalog"), []byte(tc.catalog), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "agents"), []byte(tc.agents), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CATALOG_STATUS", tc.status)
			opts, warn := launch(tc.content)
			if tc.auto {
				if warn != "" || !slices.Equal(opts.ProgramArgs, []string{"--standalone", "--auto"}) || !slices.Equal(opts.ExtraEnv, []string{`OPENCODE_CONFIG_CONTENT={"model":"provider/id"}`}) {
					t.Fatal(warn, opts)
				}
			} else if !strings.Contains(warn, "mini") || !slices.Equal(opts.ProgramArgs, []string{"mini", "--model", "provider/id", "--standalone"}) || len(opts.ExtraEnv) != 0 {
				t.Fatal("lost explicit model or overrode user config", warn, opts)
			}
		})
	}
}

func TestGroupLoginMenuRequiresLivePrompt(t *testing.T) {
	for _, tc := range []struct {
		agent, screen string
		blocked       bool
	}{
		{"codex", "Example UX strings\nSign in to ChatGPT\nOther output\n› Ask Codex", false},
		{"agy", "Select login method:\n> 1. Continue with Google\n2. Use enterprise SSO\n↑/↓ Navigate · enter Select\n\n", true},
		{"agy", "Select login method:\n> 1. Continue with Google\n2. Use enterprise SSO\n› Ask anything", false},
		{"claude", "Please sign in to continue\n❯", false},
		{"claude", "Please sign in to continue\n\n", true},
	} {
		lines := strings.Split(tc.screen, "\n")
		if blocked := grouporch.GroupStartupBlock(tc.agent, lines) != ""; blocked != tc.blocked {
			t.Errorf("blocked = %v for %q", blocked, tc.screen)
		}
	}
}

func TestGroupUnattendedBlockedDispatch(t *testing.T) {
	for _, tc := range []struct {
		agent, screen, want string
		midTurn             bool
		completion          string
	}{
		{"agy", "Select login method:\r\n> 1. Continue with Google\r\n2. Use enterprise SSO", "authentication", false, ""},
		{"claude", "Accessing workspace:\r\n❯ No, exit\r\n  Yes, I trust this folder\r\nEnter to confirm", "startup", false, ""},
		{"codex", "Trust this folder?\r\n› 1. Trust and continue\r\nEnter to confirm", "startup", false, ""},
		{"codex", "Approve command execution?\r\n› 1. Yes\r\n2. No\r\nEnter to confirm", "approval timed out", true, ""},
		{"codex", "Approve command execution?\r\n› 1. Yes\r\n2. No\r\nEnter to confirm", "stop during approval", true, group.CaptureHookStop},
		{"codex", "Approve command execution?\r\n› 1. Yes\r\n2. No\r\nEnter to confirm", "PTY before deadline", true, group.CapturePTYCapture},
	} {
		t.Run(tc.agent+"-"+tc.want, func(t *testing.T) {
			m, e, g := groupFixture(t)
			p, _ := m.Layouts().newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
			backend := newGroupTestBackend(tc.agent, 4242)
			sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
			if err != nil {
				t.Fatal(err)
			}
			tab := p.ActiveTerminal()
			tab.VTMu.Lock()
			tab.Session = sess
			tab.VTMu.Unlock()
			feed := func(screen string) {
				tab.VTMu.Lock()
				defer tab.VTMu.Unlock()
				sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H" + screen))
			}
			p.SetExternalAgent(&ExternalAgentStatus{Agent: tc.agent, State: "idle", UpdatedAt: time.Now()})
			// Simulate a saved change that must only take effect on restart.
			mem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "tester", AgentID: tc.agent, PrivilegeMode: "default", Source: group.SourceSpawned, PaneUID: p.UID}, false)
			if err != nil {
				t.Fatal(err)
			}
			d := m.Groups().Dispatcher()
			d.BindTerminal(mem.ID, grouporch.TerminalBinding{UID: p.UID, Session: sess, ApprovalTimeout: 650 * time.Millisecond})
			if tc.midTurn {
				feed("› Ask Codex")
			} else {
				feed(tc.screen)
			}
			post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@tester hello"})
			if err != nil || len(post.Dispatches) != 1 {
				t.Fatal(post, err)
			}
			dsp := post.Dispatches[0]
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				d.RunJobForTest(grouporch.DispatchJob{Ctx: ctx, Group: g, Trigger: post.Message, Dispatch: dsp})
			}()
			waitFor := func(status string) {
				t.Helper()
				for {
					cur, _ := e.Store().GetDispatch(dsp.ID)
					if cur.Status == status {
						return
					}
					if ctx.Err() != nil || group.IsTerminalDispatchStatus(cur.Status) {
						t.Fatalf("never reached %s: %+v", status, cur)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			if tc.midTurn {
				waitFor(group.DispatchWorking)
				feed(tc.screen)
				if tc.completion != "" {
					waitFor(group.DispatchPermission)
					// Leave the menu visible to model a stale permission signal.
					reply := "BEGIN-" + dsp.ID + "\r\n\r\nfinished\r\n\r\nEND-" + dsp.ID
					if tc.completion == group.CaptureHookStop {
						m.Groups().notifyGroupHookStop(p.UID, "done", map[string]any{"last_assistant_message": reply})
					} else {
						feed(reply + "\r\n" + tc.screen)
					}
				}
			}
			<-done
			cur, err := e.Store().GetDispatch(dsp.ID)
			if tc.completion != "" {
				if err != nil || cur.Status != group.DispatchReplied || cur.CaptureSource != tc.completion {
					t.Fatal(cur, err)
				}
			} else if err != nil || cur.Status != group.DispatchFailed || !strings.Contains(cur.ErrorText, tc.want) {
				t.Fatal(cur, err)
			}
			if !tc.midTurn && backend.String() != "" {
				t.Fatal("wrote into a startup prompt")
			}
			if d.RunningSlotsForTest(g.ID) != 0 {
				t.Fatal("dispatch slot not released")
			}
		})
	}
}

func TestGroupExternalBypassLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(`#!/bin/sh
if [ "$1" = --help ]; then echo ' --model <model>'; exit; fi
exec sleep 30
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl")})
	t.Cleanup(m.Close)
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, AgentID: "claude"})
	if err != nil || mem.PrivilegeMode != "full" || mem.LaunchWarning == "" {
		t.Fatal(mem, err)
	}
	d := m.Groups().Dispatcher()
	timeout := func() time.Duration {
		return d.TerminalBindingForTest(mem.ID).ApprovalTimeout
	}
	mode := "default"
	edit := group.UpdateMemberRequest{Group: g.ID, Member: mem.ID, PrivilegeMode: &mode}
	saved, err := m.Groups().UpdateGroupMember(t.Context(), edit)
	if err != nil || saved.PaneUID != mem.PaneUID || saved.PrivilegeMode != mode || timeout() != 30*time.Second {
		t.Fatal(saved, err)
	}
	edit.Restart = true
	restarted, err := m.Groups().UpdateGroupMember(t.Context(), edit)
	if err != nil || restarted.PaneUID == mem.PaneUID || restarted.LaunchWarning != "" || timeout() != 0 {
		t.Fatal(restarted, err)
	}
}

func TestGroupNativeDodoBypassLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.NativeAgent.DefaultMode = "ask"
	cfg.GroupPresets = map[string]config.GroupPreset{
		"dodo-only": {
			Members: []config.GroupPresetMember{
				{Agent: config.NativeAgentID, Alias: "preset-dodo"},
			},
		},
	}
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: cfg, InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)

	agentMode := func(uid string) string {
		t.Helper()
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, p, err := m.Kernel().resolveTargetRLocked(uid)
		if err != nil || p == nil || p.Agent == nil {
			t.Fatalf("missing native agent pane %s: %v", uid, err)
		}
		return p.Agent.Snapshot().Mode
	}

	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}

	// Default spawn uses full -> bypass.
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, AgentID: config.NativeAgentID, Alias: "full-dodo"})
	if err != nil || mem.PrivilegeMode != "full" || agentMode(mem.PaneUID) != "bypass" {
		t.Fatalf("expected full/bypass, got mem=%+v err=%v", mem, err)
	}

	// Explicit default preserves cfg.NativeAgent.DefaultMode ("ask").
	defMem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, AgentID: config.NativeAgentID, Alias: "def-dodo", PrivilegeMode: "default"})
	if err != nil || defMem.PrivilegeMode != "default" || agentMode(defMem.PaneUID) != "ask" {
		t.Fatalf("expected default/ask, got mem=%+v err=%v", defMem, err)
	}

	// Edit without restart only updates saved preference.
	mode := "default"
	edit := group.UpdateMemberRequest{Group: g.ID, Member: mem.ID, PrivilegeMode: &mode}
	saved, err := m.Groups().UpdateGroupMember(t.Context(), edit)
	if err != nil || saved.PaneUID != mem.PaneUID || saved.PrivilegeMode != "default" || agentMode(saved.PaneUID) != "bypass" {
		t.Fatalf("unexpected non-restart edit: saved=%+v err=%v", saved, err)
	}

	// Edit with restart applies default ("ask").
	edit.Restart = true
	restartedDef, err := m.Groups().UpdateGroupMember(t.Context(), edit)
	if err != nil || restartedDef.PaneUID == mem.PaneUID || restartedDef.PrivilegeMode != "default" || agentMode(restartedDef.PaneUID) != "ask" {
		t.Fatalf("expected restart to apply default/ask: got=%+v err=%v", restartedDef, err)
	}

	// Edit with restart switches back to full ("bypass").
	fullMode := "full"
	edit.PrivilegeMode = &fullMode
	restartedFull, err := m.Groups().UpdateGroupMember(t.Context(), edit)
	if err != nil || restartedFull.PaneUID == restartedDef.PaneUID || restartedFull.PrivilegeMode != "full" || agentMode(restartedFull.PaneUID) != "bypass" {
		t.Fatalf("expected restart to apply full/bypass: got=%+v err=%v", restartedFull, err)
	}

	// Close and reopen preserves full ("bypass").
	if err := m.ClosePane(m.WorkerPaneID(restartedFull.PaneUID)); err != nil {
		t.Fatal(err)
	}
	reopened, err := m.Groups().ReopenGroupMember(t.Context(), g.ID, restartedFull.ID, nil)
	if err != nil || reopened.PrivilegeMode != "full" || agentMode(reopened.PaneUID) != "bypass" {
		t.Fatalf("expected reopened full/bypass: got=%+v err=%v", reopened, err)
	}

	// Legacy offline spawned dodo member with empty PrivilegeMode upgrades to full ("bypass").
	eng, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "legacy-dodo",
		AgentID: config.NativeAgentID,
		Source:  group.SourceSpawned,
		PaneUID: "pn_legacy_gone",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	legacyReopened, err := m.Groups().ReopenGroupMember(t.Context(), g.ID, legacy.ID, nil)
	if err != nil || legacyReopened.PrivilegeMode != "full" || agentMode(legacyReopened.PaneUID) != "bypass" {
		t.Fatalf("expected legacy reopened full/bypass: got=%+v err=%v", legacyReopened, err)
	}

	// Preset-created dodo defaults to full ("bypass").
	presetRes, err := m.Groups().CreateGroupFromPreset(t.Context(), "preset-test", "", "dodo-only", 0, nil, nil)
	if err != nil || len(presetRes.Added) != 1 || presetRes.Added[0].PrivilegeMode != "full" || agentMode(presetRes.Added[0].PaneUID) != "bypass" {
		t.Fatalf("expected preset dodo full/bypass: res=%+v err=%v", presetRes, err)
	}

	// Attaching an existing running PaneAgent rejects privilegeMode and preserves existing mode.
	existingPane := m.ActiveWorkspace().ActivePane()
	if existingPane == nil || existingPane.Kind != PaneAgent || existingPane.Agent == nil {
		t.Fatal("expected initial native agent pane")
	}
	if _, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: existingPane.UID, Alias: "att-bad", Source: group.SourceAttached, PrivilegeMode: "full"}); err == nil {
		t.Fatal("expected error attaching pane with privilegeMode")
	}
	att, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: existingPane.UID, Alias: "att-ok", Source: group.SourceAttached})
	if err != nil || att.PrivilegeMode != "" || agentMode(existingPane.UID) != "ask" {
		t.Fatalf("expected attached pane to keep ask mode: att=%+v mode=%q err=%v", att, agentMode(existingPane.UID), err)
	}
}

func TestGroupBypassStaysSeparateAfterSnapshotRestore(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.NativeAgent.DefaultMode = "ask"
	opts := ManagerOptions{Root: root, Config: cfg, InboxPath: filepath.Join(root, "inbox", "test.jsonl"), SkipTermPTY: true}
	m := NewWorkspaceManager(opts)
	t.Cleanup(m.Close)
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	room := m.NewWorkspaceTabWithKind(PaneGroup)
	m.Groups().BindGroupPane(room.ID, g.ID, "#"+g.Name)
	mem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group: g.ID, AgentID: config.NativeAgentID, Alias: "reviewer", ManagedHidden: config.BoolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := m.Groups().HideGroupSessions(g.ID, nil); err != nil || len(res.Hidden) != 1 {
		t.Fatalf("hide: %+v, %v", res, err)
	}
	path := filepath.Join(root, "workbench.json")
	if _, _, err := m.SaveWorkbenchSnapshot(path, nil); err != nil {
		t.Fatal(err)
	}
	m.Close()
	snap, err := LoadWorkbenchSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	m = NewWorkspaceManager(opts)
	t.Cleanup(m.Close)
	if _, err := m.Sessions().Restore(t.Context(), snap); err != nil {
		t.Fatal(err)
	}
	member := m.Queries().PaneReferences()[m.WorkerPaneID(mem.PaneUID)]
	if member == nil || member.Agent.Snapshot().Mode != "bypass" {
		t.Fatal("restored member lost bypass")
	}
	ordinary := m.FocusKind(PaneAgent)
	if ordinary == member || ordinary.Agent.Snapshot().Mode != "ask" {
		t.Fatal("opening an ordinary agent reused the hidden bypass member")
	}
}
