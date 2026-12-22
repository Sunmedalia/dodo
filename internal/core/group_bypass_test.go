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
			if groupLaunchPrivilege(tc.agent, "") != "full" || groupLaunchPrivilege(tc.agent, "default") != "default" {
				t.Fatal("invalid group launch default")
			}
			opts := terminalSpawnOpts{}
			var warning string
			if tc.agent == "goose" {
				warning = configureGroupLaunch(t.Context(), &opts, tc.agent, "full", root, "")
			} else {
				warning = applyGroupBypass(&opts, tc.agent, root, tc.help)
			}
			if (warning != "") != (tc.agent == "droid") || strings.Join(opts.programArgs, " ") != tc.args || strings.Join(opts.ExtraEnv, " ") != tc.env {
				t.Fatalf("argv=%q env=%q warning=%q", opts.programArgs, opts.ExtraEnv, warning)
			}
			opts = terminalSpawnOpts{programArgs: []string{"--model", "original"}}
			if warning = configureGroupLaunch(t.Context(), &opts, tc.agent, "default", root, ""); warning != "" || len(opts.programArgs) != 2 || len(opts.ExtraEnv) != 0 {
				t.Fatal("default mode altered the launch")
			}
		})
	}
	if err := validateGroupPrivilege(config.NativeAgentID, "full"); err == nil {
		t.Fatal("unexpected override for native agent")
	}
	for _, help := range []string{"", "--auto-tier <type>", "Use --auto to enable", "--automatic"} {
		opts := terminalSpawnOpts{}
		if applyGroupBypass(&opts, "opencode", root, help) == "" || len(opts.programArgs) > 0 {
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
	launch := func(content string) (terminalSpawnOpts, string) {
		t.Setenv("OPENCODE_CONFIG_CONTENT", content)
		opts := terminalSpawnOpts{program: bin, programArgs: []string{"--model", "provider/id"}}
		warning := configureGroupLaunch(t.Context(), &opts, "opencode", "full", dir, "provider/id")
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
				if warn != "" || !slices.Equal(opts.programArgs, []string{"--standalone", "--auto"}) || !slices.Equal(opts.ExtraEnv, []string{`OPENCODE_CONFIG_CONTENT={"model":"provider/id"}`}) {
					t.Fatal(warn, opts)
				}
			} else if !strings.Contains(warn, "mini") || !slices.Equal(opts.programArgs, []string{"mini", "--model", "provider/id", "--standalone"}) || len(opts.ExtraEnv) != 0 {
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
		if blocked := groupStartupBlock(tc.agent, lines) != ""; blocked != tc.blocked {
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
			p, _ := m.newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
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
			d := m.groups.dispatcher
			d.bindTerminal(mem.ID, groupTerminalBinding{uid: p.UID, session: sess, approvalTimeout: 650 * time.Millisecond})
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
				d.runJob(groupDispatchJob{ctx: ctx, g: g, trigger: post.Message, dispatch: dsp})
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
						m.notifyGroupHookStop(p.UID, "done", map[string]any{"last_assistant_message": reply})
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
			d.mu.Lock()
			running := d.running[g.ID]
			d.mu.Unlock()
			if running != 0 {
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
	d := m.groups.dispatcher
	timeout := func() time.Duration {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.terminals[mem.ID].approvalTimeout
	}
	mode := "default"
	edit := group.UpdateMemberRequest{Group: g.ID, Member: mem.ID, PrivilegeMode: &mode}
	saved, err := m.UpdateGroupMember(t.Context(), edit)
	if err != nil || saved.PaneUID != mem.PaneUID || saved.PrivilegeMode != mode || timeout() != 30*time.Second {
		t.Fatal(saved, err)
	}
	edit.Restart = true
	restarted, err := m.UpdateGroupMember(t.Context(), edit)
	if err != nil || restarted.PaneUID == mem.PaneUID || restarted.LaunchWarning != "" || timeout() != 0 {
		t.Fatal(restarted, err)
	}
}
