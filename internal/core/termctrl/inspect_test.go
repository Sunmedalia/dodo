package termctrl

import (
	"context"
	"reflect"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/terminal"
)

func TestShellDirectCommandArgs(t *testing.T) {
	cases := []struct {
		shell string
		want  []string
	}{
		{"/bin/zsh", []string{"-lc", "echo hi"}},
		{"-bash", []string{"-lc", "echo hi"}},
		{"/usr/bin/fish", []string{"-l", "-c", "echo hi"}},
		{"cmd.exe", []string{"/C", "echo hi"}},
		{"pwsh.exe", []string{"-NoLogo", "-Command", "echo hi"}},
		{"/bin/sh", []string{"-c", "echo hi"}},
	}
	for _, tc := range cases {
		if got := ShellDirectCommandArgs(tc.shell, "echo hi"); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ShellDirectCommandArgs(%q) = %v, want %v", tc.shell, got, tc.want)
		}
	}
}

type stubStarter struct {
	called bool
}

func (s *stubStarter) StartTerminalWithOptions(_ context.Context, _ terminal.StartOptions) (*terminal.Session, error) {
	s.called = true
	return nil, nil
}

func TestStartSessionUsesCustomStarter(t *testing.T) {
	st := &stubStarter{}
	if _, err := StartSession(context.Background(), st, terminal.StartOptions{}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !st.called {
		t.Fatal("expected custom Starter to be invoked")
	}
}

func TestThemeHelpers(t *testing.T) {
	var pal [16]string
	pal[0] = "#000000"
	cfgTheme := config.Theme{
		Name:       "dark",
		Foreground: "#ffffff",
		Background: "#111111",
		ANSI:       pal,
	}
	tc := ThemeColorsFromConfig(cfgTheme)
	cloned := CloneThemeColors(tc)
	if tc.Palette != nil && cloned.Palette == tc.Palette {
		t.Fatal("CloneThemeColors must copy palette pointer")
	}
	if !ShouldResetCustomTheme(config.Theme{Name: "dracula"}) {
		t.Fatal("expected named opaque theme to reset custom colors")
	}
	if ShouldResetCustomTheme(config.Theme{Name: "terminal-default"}) {
		t.Fatal("terminal-default must not reset custom colors")
	}
	if ShouldResetCustomTheme(config.Theme{Name: "auto"}) {
		t.Fatal("auto theme must not reset custom colors")
	}
}

func TestDetectedAgentCodexAndStaleHook(t *testing.T) {
	now := time.Now()
	running := &DetectedAgent{Agent: "codex", Running: true, CommandActive: true, UpdatedAt: now}
	if !running.CodexRunning() {
		t.Fatal("expected CodexRunning() = true")
	}

	quiet := DetectedAgent{Agent: "codex", CommandActive: true, UpdatedAt: now.Add(3 * time.Second)}
	quiet.TrackCodexCompletion(running, time.Time{}, now)
	if !quiet.CodexDone() || !quiet.CompletedAt.Equal(quiet.UpdatedAt) {
		t.Fatalf("expected CodexDone() after running->quiet transition: %+v", quiet)
	}

	// Retain completion across subsequent quiet ticks.
	later := DetectedAgent{Agent: "codex", CommandActive: true, UpdatedAt: now.Add(time.Minute)}
	later.TrackCodexCompletion(&quiet, time.Time{}, now)
	if !later.CodexDone() || !later.CompletedAt.Equal(quiet.CompletedAt) {
		t.Fatalf("expected CodexDone retained: %+v", later)
	}

	// Stale external hook from another agent predating snapshot is cleared.
	if !IsStaleAgentHook("claude", "completed", now.Add(-time.Second), terminal.Inspection{Agent: "codex"}, now) {
		t.Fatal("expected stale hook from different agent to return true")
	}
	if IsStaleAgentHook("claude", "permission", now.Add(-time.Second), terminal.Inspection{Agent: "codex"}, now) {
		t.Fatal("live permission hook must not be treated as stale")
	}
}

func TestResolveBlockStatusPriority(t *testing.T) {
	native := &NativePermissionSignal{ID: "p1", Title: "Allow Bash", AgentName: "Native"}
	ext := &ExternalBlockSignal{Agent: "claude", State: "permission", Message: "Approve edit"}
	det := &DetectedAgent{
		Agent:       "codex",
		AgentName:   "Codex",
		ScreenState: &terminal.ScreenAgentState{State: "blocked", Kind: "approval", PromptLine: "Proceed? [y/n]"},
	}

	// Native beats Hook & Screen.
	st := ResolveBlockStatus(5, native, ext, det)
	if !st.Blocked || st.Source != "native" || st.PermID != "p1" {
		t.Fatalf("expected native priority, got %+v", st)
	}
	// Hook beats Screen.
	st = ResolveBlockStatus(5, nil, ext, det)
	if !st.Blocked || st.Source != "hook" || st.PermID != "ext-perm-5" {
		t.Fatalf("expected hook priority, got %+v", st)
	}
	// Screen fallback.
	st = ResolveBlockStatus(5, nil, nil, det)
	if !st.Blocked || st.Source != "screen" || st.Kind != "approval" || st.PermID != "screen-block-5" {
		t.Fatalf("expected screen fallback, got %+v", st)
	}
	// Unblocked.
	st = ResolveBlockStatus(5, nil, nil, nil)
	if st.Blocked {
		t.Fatalf("expected unblocked, got %+v", st)
	}
}

func TestEvaluateProbeIdleInterruptAndEvents(t *testing.T) {
	now := time.Now()

	// 1. Idle shell clears progress, resets auto output, clears stale ext hook, emits resumed.
	var clearedProg, resetAuto, clearedExt bool
	prevBlocked := &DetectedAgent{
		Agent:         "claude",
		CommandActive: true,
		ScreenState:   &terminal.ScreenAgentState{State: "blocked", PromptLine: "Confirm?"},
	}
	out := EvaluateProbe(ProbeInput{
		CmdRunning:       false,
		ShellIdle:        true,
		LastAutoOutputAt: now.Add(-time.Second),
		Progress:         terminal.ProgressInfo{State: terminal.ProgressIndeterminate},
		External:         &ExternalAgentSnapshot{Agent: "claude", State: "running", UpdatedAt: now.Add(-2 * time.Second)},
		PrevDetected:     prevBlocked,
	}, now, ProbeCallbacks{
		ClearProgress:   func() { clearedProg = true },
		ResetAutoOutput: func() { resetAuto = true },
		ClearExternal:   func() bool { clearedExt = true; return true },
	})
	if !clearedProg || !resetAuto || !clearedExt || !out.Changed || !out.SetDetected || out.Detected != nil || !out.EmitResumed {
		t.Fatalf("unexpected idle probe outcome: %+v (prog=%v auto=%v ext=%v)", out, clearedProg, resetAuto, clearedExt)
	}

	// 2. Interrupt settlement clears indeterminate progress and transitions running ext -> idle.
	clearedProg = false
	resetAuto = false
	idledExt := false
	extSnap := &ExternalAgentSnapshot{Agent: "claude", State: "running", UpdatedAt: now.Add(-3 * time.Second)}
	out = EvaluateProbe(ProbeInput{
		SnapshotAt:       now,
		Meta:             terminal.MetadataSnapshot{Shell: "zsh", Title: "claude"},
		CmdRunning:       true,
		LastInterrupt:    now.Add(-2 * time.Second),
		LastOutputAt:     now.Add(-2 * time.Second),
		LastAutoOutputAt: now.Add(-3 * time.Second),
		Progress:         terminal.ProgressInfo{State: terminal.ProgressIndeterminate},
		ProgressAt:       now.Add(-3 * time.Second),
		External:         extSnap,
	}, now, ProbeCallbacks{
		ClearProgress:   func() { clearedProg = true },
		ResetAutoOutput: func() { resetAuto = true },
		SetExternalIdle: func(ts time.Time) (*ExternalAgentSnapshot, bool) {
			idledExt = true
			extSnap = &ExternalAgentSnapshot{Agent: "claude", State: "idle", UpdatedAt: ts}
			return extSnap, true
		},
		ReadExternal: func() *ExternalAgentSnapshot { return extSnap },
	})
	if !clearedProg || !resetAuto || !idledExt || !out.Changed {
		t.Fatalf("expected interrupt settlement cleanup, got %+v (prog=%v auto=%v idled=%v)", out, clearedProg, resetAuto, idledExt)
	}

	// Verify event constructors produce expected types.
	if ev := PaneOutputEvent(1, 2, 3); ev.Type != "pane.output" || ev.WorkspaceID != 1 || ev.TabID != 2 || ev.PaneID != 3 {
		t.Fatalf("unexpected PaneOutputEvent: %+v", ev)
	}
	if ev := AgentBlockedEvent(1, 2, 3, "pn_1", "confirm"); ev.Type != "agent.blocked" || ev.Detail != "confirm" {
		t.Fatalf("unexpected AgentBlockedEvent: %+v", ev)
	}
	if ev := AgentResumedEvent(1, 2, 3, "pn_1", "idle"); ev.Type != "agent.resumed" || ev.Detail != "idle" {
		t.Fatalf("unexpected AgentResumedEvent: %+v", ev)
	}
}
