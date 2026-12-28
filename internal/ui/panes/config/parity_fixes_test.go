package config_test

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/config"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestConfigParityFixesAllP0P1P2(t *testing.T) {
	ctx := context.Background()
	fp := &fakeConfigAdvPort{
		fakeConfigPort: &fakeConfigPort{
			snap: appport.ConfigSnapshot{
				ConfigPath:         "/home/u/.config/dodo/config.jsonc",
				UserName:           "alice",
				MouseCapture:       true,
				TerminalScrollback: 10000,
				WorkspaceRoot:      "/work/org/repo",
				WorkspaceTrusted:   true,
				TrustedFolders:     []string{"/work/org"},
				ThemeName:          "dodo",
				AvailableThemes:    []string{"dodo", "tokyo-night", "github-light"},
				SettingSources:     map[string]string{"shell": "project"},
			},
		},
		eco: appport.EcosystemSnapshot{
			WorkspaceTrustDirect: false,
			WorkspaceTrustParent: "/work/org",
			TrustedFolders:       []string{"/work/org"},
			DaemonActive:         true,
			ExternalHarnesses: []appport.EcosystemExternalHarnessInfo{
				{
					ID: "claude", Name: "Claude Code", Scope: "user", Detected: true, SupportsHook: true,
					Hooked: true, NeedsRepair: false, SettingsPath: "~/.claude/settings.json",
					HookEvents: []string{"Stop", "Notification"}, UninstallRemoved: 2,
					UninstallEvents: []string{"Stop", "Notification"}, UninstallPreservedUser: true,
				},
				{
					ID: "codex", Name: "Codex", Scope: "user", Detected: true, SupportsHook: true,
					Hooked: true, NeedsRepair: true, SettingsPath: "~/.codex/config.toml",
					HookIssues: []string{"outdated binary"},
				},
				{
					ID: "aider", Name: "Aider", Scope: "user", Detected: true, SupportsHook: false,
					Note: "CLI only",
				},
			},
			Hooks: []appport.EcosystemHookInfo{
				{Index: 0, Event: "PostEdit", MatchTool: "edit_file", Command: "gofmt -w .", TimeoutSec: 30, Source: "project"},
				{Index: 1, Event: "Stop", Command: "notify-send done", TimeoutSec: 15, Source: "global"},
			},
		},
	}

	var hostActions []pane.HostAction
	var appliedThemes []string
	var closed int
	var notices []string

	m := config.New("pn-cfg-par", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID:     "pn-cfg-par",
			WorkspaceID: 1,
			Focused:     true,
			Width:       112,
			Height:      28,
			Theme:       theme.DarkTheme(),
			HostAction:  func(a pane.HostAction) { hostActions = append(hostActions, a) },
			ApplyTheme:  func(name string) { appliedThemes = append(appliedThemes, name) },
			ClosePane:   func() { closed++ },
			Notify:      func(_, text string) { notices = append(notices, text) },
		},
	}
	th := runtime.NewTestHarness(ad, 112, 28)
	th.DrainCmds(ctx)

	// 1. Header shows Modified count badge.
	if !strings.Contains(th.ViewText(), "m:Modified (") {
		t.Fatalf("expected header Modified count badge:\n%s", th.ViewText())
	}

	// 2. Bot section (7 / FocusActionMsg("section:bot")) configures Bot protocol & API key.
	th.Send(pane.FocusActionMsg{PaneUID: "pn-cfg-par", Action: "section:bot"})
	if !strings.Contains(th.ViewText(), "Bot Enabled") || !strings.Contains(th.ViewText(), "Protocol Kind") {
		t.Fatalf("expected Bot settings section rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // Protocol Kind
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)  // cycles openai-chat -> openai-responses
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if fp.snap.Bot.Kind != "openai-responses" {
		t.Fatalf("expected Bot Kind cycled to openai-responses, got %q", fp.snap.Bot.Kind)
	}
	fp.mu.Unlock()
	_ = hostActions

	// 3. Workspace inherited parent trust displays "ON (parent)" and blocks direct toggle-off.
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	wsView := th.ViewText()
	if !strings.Contains(wsView, "ON (parent)") || !strings.Contains(wsView, "/work/org") {
		t.Fatalf("expected inherited parent trust label:\n%s", wsView)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.updates) != 0 {
		t.Fatalf("toggling inherited parent trust must NOT send UpdateConfig, got %+v", fp.updates)
	}
	fp.mu.Unlock()

	// 4. Selecting theme row calls ApplyTheme WITHOUT firing duplicate patchStringSetting UpdateConfig.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	for i := 0; i < 11; i++ {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if len(appliedThemes) != 1 || appliedThemes[0] != "tokyo-night" {
		t.Fatalf("expected ApplyTheme(tokyo-night), got %v", appliedThemes)
	}
	fp.mu.Lock()
	if len(fp.updates) != 0 {
		t.Fatalf("rowTheme with ApplyTheme must not duplicate UpdateConfig write, got %+v", fp.updates)
	}
	fp.mu.Unlock()

	// 5. Inline validation keeps editForm open on invalid scrollback (<500).
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)
	for i := 0; i < 8; i++ { // terminalScrollback
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.SendKey(tcell.KeyCtrlU, 0, tcell.ModCtrl)
	for _, r := range "100" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !m.AcceptsRawKeys() || !strings.Contains(th.ViewText(), "500") {
		t.Fatalf("invalid scrollback must keep edit modal open with error:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 6. Hooks: Enter on healthy hooked CLI confirms with UninstallEvents preview; repair-needed opens Manage modal; unsupported is read-only.
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	hooksView := th.ViewText()
	if !strings.Contains(hooksView, "[project]") || !strings.Contains(hooksView, "30s") {
		t.Fatalf("expected project provenance & timeout on lifecycle hook:\n%s", hooksView)
	}
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // claude (hooked, healthy)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Uninstall External Hook") || !strings.Contains(th.ViewText(), "Stop, Notification") {
		t.Fatalf("expected uninstall confirmation preview on Enter:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)

	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // codex (needs repair)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Manage Codex Hooks") || !strings.Contains(th.ViewText(), "Repair") {
		t.Fatalf("expected repair management modal on Enter:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone) // choose Repair
	th.DrainCmds(ctx)

	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // aider (unsupported)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Verify repair ran install_ext_hook for codex and aider did NOT trigger install_ext_hook.
	fp.mu.Lock()
	if len(fp.mutations) != 1 || fp.mutations[0].Op != "install_ext_hook" || fp.mutations[0].Key != "codex" {
		t.Fatalf("expected only codex repair mutation, got %+v", fp.mutations)
	}
	fp.mu.Unlock()

	// 7. Cross-section Modified filter + multi-token Ctrl+F search + Esc cascade to ClosePane.
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	modView := th.ViewText()
	if !strings.Contains(modView, "[General]") || !strings.Contains(modView, "Default Shell") {
		t.Fatalf("expected Modified filter to include source-tagged Default Shell across sections:\n%s", modView)
	}
	// Multi-token search matches across sections (disable modifiedOnly first so unmodified Auto Dark Preset matches).
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	th.SendKey(tcell.KeyCtrlF, 0, tcell.ModCtrl)
	for _, r := range "auto dark" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Auto Dark Preset") {
		t.Fatalf("expected multi-token search to match Auto Dark Preset:\n%s", th.ViewText())
	}
	// Re-enable modifiedOnly to test full Esc cascade: Esc 1 clears search; Esc 2 clears modifiedOnly; Esc 3 clears notice; Esc 4 closes pane.
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if closed != 1 {
		t.Fatalf("expected Esc cascade to close Settings pane once, got closed=%d", closed)
	}
}

func TestConfigSnapshotParentTrustBeforeEcoLoaded(t *testing.T) {
	ctx := context.Background()
	// Plain ConfigPort (does NOT satisfy ConfigAdvancedPort, so ecoLoaded stays false),
	// using a tilde path in TrustedFolders so only ConfigSnapshot.WorkspaceTrustDirect /
	// WorkspaceTrustParent accurately report inherited parent trust.
	fp := &fakeConfigPort{
		snap: appport.ConfigSnapshot{
			ThemeName:            "dark",
			WorkspaceRoot:        "/Users/dev/org/repo",
			WorkspaceTrusted:     true,
			WorkspaceTrustDirect: false,
			WorkspaceTrustParent: "~/org",
			TrustedFolders:       []string{"~/org"},
		},
	}
	m := config.New("pn-cfg-plain", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID:     "pn-cfg-plain",
			WorkspaceID: 1,
			Focused:     true,
			Width:       100,
			Height:      24,
			Theme:       theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 100, 24)
	th.DrainCmds(ctx)

	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	view := th.ViewText()
	if !strings.Contains(view, "ON (parent)") || !strings.Contains(view, "~/org") {
		t.Fatalf("expected ON (parent) from ConfigSnapshot even before ecoLoaded:\n%s", view)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.updates) != 0 {
		t.Fatalf("toggling inherited parent trust before ecoLoaded must not call UpdateConfig, got %+v", fp.updates)
	}
}
