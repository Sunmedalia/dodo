package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

func TestHookedAgentPickers(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 40)
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a.settingsCtrl.harnessDetectFn = func(o config.HarnessDetectOptions) []config.ExternalHarnessStatus {
		if o.ProjectDir != root {
			t.Fatalf("root %q", o.ProjectDir)
		}
		return []config.ExternalHarnessStatus{
			{ID: "pi", Name: "pi", Hooked: true, BinaryPath: path},
			{ID: "codex", Name: "codex", Hooked: o.Project, BinaryPath: path},
			{ID: "other", Name: "Other", BinaryPath: path},
			{ID: "missing", Name: "Missing", Hooked: true},
		}
	}
	anchor := core.Rect{X: 20, Y: 2, W: 3, H: 1}
	for i, open := range []func(){func() { a.modalCtrl.openNewTabDropdown(anchor) }, func() { a.modalCtrl.openSplitDropdown(core.SplitHorizontal, anchor) }, func() { a.modalCtrl.openSplitDropdown(core.SplitVertical, anchor) }} {
		_, before := a.mgr.WorkspaceTabs()
		open()
		items := a.modal.Items
		if len(items) != 9 || items[5].Label != "Group" || items[6].Label != "dodo" || items[7].Label != "pi" || items[8].Label != "codex" {
			t.Fatalf("picker %d: %+v", i, items)
		}
		for _, item := range items[6:] {
			if item.Badge != "" {
				t.Fatalf("picker %d: unexpected badge for %s: %q", i, item.Label, item.Badge)
			}
		}
		a.modal = nil
		items[7].Action()
		_, after := a.mgr.WorkspaceTabs()
		if (i == 0) != (len(before) != len(after)) {
			t.Fatalf("tab %d -> %d for picker %d", len(before), len(after), i)
		}
		p := a.mgr.ActiveWorkspace().ActivePane()
		if p.Kind != core.PaneTerminal || p.ActiveTerminal().Title != "pi" {
			t.Fatalf("wrong launch %v", p.Kind)
		}
	}
}

func TestCodexDetectedRunningHeader(t *testing.T) {
	a, s, _, _ := newTestApp(t, 130, 40)
	p, err := a.mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex", AgentName: "codex", CommandActive: true, Running: true})
	check := func(want string) {
		t.Helper()
		a.Draw()
		header := screenRegionText(s, p.Rect.X, p.Rect.Y, p.Rect.W, 1)
		if !strings.Contains(header, want) {
			t.Fatalf("want %s in %q", want, header)
		}
	}
	check("Running")
	p.SetDetectedAgent(&core.DetectedTerminalAgent{Agent: "codex", CommandActive: true, CompletedAt: time.Now()})
	check("Done")
	if state, _, _, _ := paneLiveState(p); state != "completed" {
		t.Fatalf("attention state %s", state)
	}
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "permission"})
	check("Approval")
}

func TestTokenSpeedFooter(t *testing.T) {
	a, s, _, _ := newTestApp(t, 100, 30)
	p := a.mgr.ActiveWorkspace().ActivePane()
	snap := core.AgentSnapshot{IsNative: true, Mode: "auto", Model: "test", OutputTokensPerSecond: 32.25, SpeedEstimated: true}
	for _, w := range []int{46, 90} {
		for _, enabled := range []bool{false, true} {
			a.cfg.NativeAgent.UI.ShowTokenSpeed = &enabled
			s.Clear()
			footer := agentFooterHeight(w, 20)
			a.agentCtrl.drawAgentComposer(core.Rect{Y: 12, W: w, H: 2 + footer}, p.ID, p.Agent, snap, a.agentView(p.ID), true, 0, footer)
			txt := screenText(s)
			if enabled {
				const speed = "~32.2 tok/s"
				if row := screenRegionText(s, w-1-len(speed), 12+footer+1, len(speed), 1); strings.TrimSuffix(row, "\n") != speed {
					t.Fatalf("speed at right edge = %q", row)
				}
			}
			if strings.Contains(txt, "~32.2 tok/s") != enabled || !strings.Contains(txt, "auto") {
				t.Fatal(txt)
			}
		}
	}
}

func TestHookedLaunchToolsCacheInvalidation(t *testing.T) {
	a, _, _, root := newTestApp(t, 100, 30)
	sample := []launchTool{{id: "pi", label: "pi", path: "/usr/local/bin/pi"}}
	a.modalCtrl.setHookedLaunchTools(root, sample)

	// Fresh hit for same root and config revision within TTL.
	if got, fresh := a.modalCtrl.hookedLaunchToolsFresh(root); !fresh || len(got) != 1 || got[0].id != "pi" {
		t.Fatalf("expected fresh cache hit, got fresh=%v tools=%+v", fresh, got)
	}
	// Different workspace root misses cache.
	if _, fresh := a.modalCtrl.hookedLaunchToolsFresh(root + "/other"); fresh {
		t.Fatal("expected cache miss on different workspace root")
	}
	// Config revision bump invalidates cache.
	a.bumpConfigRevision()
	if _, fresh := a.modalCtrl.hookedLaunchToolsFresh(root); fresh {
		t.Fatal("expected cache invalidation on bumpConfigRevision")
	}
	// Hook install/uninstall refresh invalidates cache.
	a.modalCtrl.setHookedLaunchTools(root, sample)
	a.settingsCtrl.refreshConfigHarnesses(nil)
	if _, fresh := a.modalCtrl.hookedLaunchToolsFresh(root); fresh {
		t.Fatal("expected cache invalidation on refreshConfigHarnesses")
	}
	// Expired TTL misses cache.
	a.modalCtrl.setHookedLaunchTools(root, sample)
	a.modalCtrl.hookedAt = time.Now().Add(-hookedLaunchToolsCacheTTL - time.Second)
	if _, fresh := a.modalCtrl.hookedLaunchToolsFresh(root); fresh {
		t.Fatal("expected cache miss after TTL expiry")
	}
}

func TestLateHarnessProbeCannotRepopulateCache(t *testing.T) {
	for _, scenario := range []string{"reload", "hooks", "newer picker", "welcome reload"} {
		t.Run(scenario, func(t *testing.T) {
			a, _, _, root := newTestApp(t, 120, 40)
			bin, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			release := make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			a.settingsCtrl.harnessDetectFn = func(config.HarnessDetectOptions) []config.ExternalHarnessStatus {
				<-release
				return []config.ExternalHarnessStatus{{ID: "pi", Name: "pi", Hooked: true, BinaryPath: bin}}
			}
			a.loopRunning.Store(true)
			defer a.loopRunning.Store(false)
			if scenario == "welcome reload" {
				a.discoverLaunchTools()
			} else {
				a.modalCtrl.openPaneTypePicker(&Modal{}, nil, nil)
			}
			switch scenario {
			case "newer picker":
				a.settingsCtrl.harnessDetectFn = func(config.HarnessDetectOptions) []config.ExternalHarnessStatus { return nil }
				a.modalCtrl.openPaneTypePicker(&Modal{}, nil, nil)
				drainOnePost(t, a)
			case "hooks":
				a.settingsCtrl.refreshConfigHarnesses(nil)
			default:
				a.bumpConfigRevision()
			}
			a.settingsCtrl.harnessDetectFn = nil
			close(release)
			released = true
			drainOnePost(t, a)
			tools, fresh := a.modalCtrl.hookedLaunchToolsFresh(root)
			if len(tools) > 0 || fresh != (scenario == "newer picker") || len(a.modalCtrl.launchTools) > 0 {
				t.Fatalf("late result resurrected invalid tools: fresh=%v tools=%v welcome=%v", fresh, tools, a.modalCtrl.launchTools)
			}
		})
	}
}

func TestWelcomeAndPickerConcurrentProbeWorkspaceSwitch(t *testing.T) {
	a, _, _, rootA := newTestApp(t, 120, 40)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rootB := t.TempDir()

	// Create a second workspace with rootB so we can switch workspace mid-probe.
	wsB, _ := a.mgr.CreateSharedWorkspace("ws-b", core.PaneAgent)
	wsB.Root = rootB
	// Switch back to workspace 1 (rootA).
	if !a.mgr.SwitchWorkspaceByIndex(1) {
		t.Fatal("failed to switch to workspace 1")
	}

	releaseA := make(chan struct{})
	a.settingsCtrl.harnessDetectFn = func(o config.HarnessDetectOptions) []config.ExternalHarnessStatus {
		if o.ProjectDir == rootA {
			<-releaseA
			return []config.ExternalHarnessStatus{{ID: "pi", Name: "pi-only-in-A", Hooked: true, BinaryPath: bin}}
		}
		return []config.ExternalHarnessStatus{{ID: "codex", Name: "codex-in-B", Hooked: true, BinaryPath: bin}}
	}

	a.loopRunning.Store(true)
	defer a.loopRunning.Store(false)

	// Start welcome screen & picker probes simultaneously on workspace A.
	a.discoverLaunchTools()
	pickerA := &Modal{}
	a.modalCtrl.openPaneTypePicker(pickerA, nil, nil)

	// Switch to workspace B before A's probes return, then open picker B.
	if !a.mgr.SwitchWorkspaceByIndex(2) {
		t.Fatal("failed to switch to workspace 2")
	}
	pickerB := &Modal{}
	a.modalCtrl.openPaneTypePicker(pickerB, nil, nil)
	drainOnePost(t, a)

	// Now let workspace A's late probes finish.
	close(releaseA)
	drainOnePost(t, a)
	drainOnePost(t, a)

	// Picker B and cache must reflect ONLY workspace B ("codex-in-B"), NEVER stale A ("pi-only-in-A")!
	for _, it := range pickerB.Items {
		if it.Label == "pi-only-in-A" {
			t.Fatalf("stale workspace A tool leaked into workspace B picker: %+v", pickerB.Items)
		}
	}
	foundB := false
	for _, it := range pickerB.Items {
		if it.Label == "codex-in-B" {
			foundB = true
		}
	}
	if !foundB {
		t.Fatalf("expected codex-in-B in workspace B picker, got %+v", pickerB.Items)
	}
	if a.modalCtrl.hookedRoot != rootB {
		t.Fatalf("hookedRoot = %q, want %q", a.modalCtrl.hookedRoot, rootB)
	}
}

func BenchmarkPickerLifecycle(b *testing.B) {
	for _, mode := range []string{"cold", "hit", "expired", "config_reload"} {
		b.Run(mode, func(b *testing.B) {
			a, _, _, root := newTestApp(b, 140, 42)
			// Prime once for hit/expired/config_reload modes.
			if mode != "cold" {
				a.modalCtrl.openNewTabPickerModal()
				a.modal = nil
			}
			b.ReportAllocs()
			for b.Loop() {
				switch mode {
				case "cold":
					a.modalCtrl.hookedChecked = false
					a.modalCtrl.hookedRoot = ""
				case "expired":
					a.modalCtrl.hookedAt = time.Now().Add(-hookedLaunchToolsCacheTTL - time.Second)
				case "config_reload":
					a.bumpConfigRevision()
				}
				a.modalCtrl.openNewTabPickerModal()
				a.Draw()
				a.modal = nil
				_ = root
			}
		})
	}
}
