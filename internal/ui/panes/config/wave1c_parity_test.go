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

func TestWave1CConfigSessionRestoreShellArgsDarkSelectPreviewAndBulkHooks(t *testing.T) {
	var previewed []string
	fp := &fakeConfigAdvPort{
		fakeConfigPort: &fakeConfigPort{
			snap: appport.ConfigSnapshot{
				ConfigPath:      "/home/u/.config/dodo/config.jsonc",
				ThemeName:       "dark",
				ThemeDark:       "dodo",
				ShellArgs:       []string{"--init-file", "my init.sh"},
				SessionRestore:  "prompt",
				AvailableThemes: []string{"dark", "tokyonight", "auto"},
			},
		},
		eco: appport.EcosystemSnapshot{
			ExternalHarnesses: []appport.EcosystemExternalHarnessInfo{
				{ID: "claude", Name: "Claude Code", Scope: "user", Detected: true, SupportsHook: true, Hooked: true, NeedsRepair: true, SettingsPath: "~/.claude/settings.json", HookIssues: []string{"outdated binary path"}},
				{ID: "codex", Name: "Codex", Scope: "user", Detected: true, SupportsHook: true, Hooked: false, SettingsPath: "~/.codex/config.json"},
			},
			ExtraPaths: []string{"/opt/custom/bin"},
		},
	}

	m := config.New("pn-cfg-1c", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID:      "pn-cfg-1c",
			WorkspaceID:  1,
			Focused:      true,
			Width:        112,
			Height:       28,
			Theme:        theme.DarkTheme(),
			PreviewTheme: func(name string) { previewed = append(previewed, name) },
		},
	}
	th := runtime.NewTestHarness(ad, 112, 28)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// 1. FocusActionMsg("section:hooks") jumps straight to Hooks section.
	th.Send(pane.FocusActionMsg{PaneUID: "pn-cfg-1c", Action: "section:hooks"})
	if !strings.Contains(th.ViewText(), "Repair All Installed") || !strings.Contains(th.ViewText(), "Test & Diagnostics") {
		t.Fatalf("expected FocusActionMsg('section:hooks') to render bulk hook rows:\n%s", th.ViewText())
	}

	// Open Diagnostics modal on "Hooks · Test & Diagnostics", verify issue shown, then Esc closes.
	for i := 0; i < 6; i++ {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "outdated binary path") {
		t.Fatalf("expected diagnostics modal showing HookIssues:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Next row: Uninstall All opens ConfirmModal, pressing 'n' cancels with zero uninstall mutation.
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Uninstall All External Hooks") {
		t.Fatalf("expected confirm modal on Uninstall All:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)

	// 2. General section: quoted shellArgs display & editable SessionRestore cycling.
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)
	if !strings.Contains(th.ViewText(), `"my init.sh"`) {
		t.Fatalf("expected quoted shellArgs in General section:\n%s", th.ViewText())
	}
	for i := 0; i < 10; i++ { // SessionRestore row (index 10)
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 3. Themes section: Auto Dark Preset opens FieldSelect (excluding "auto") & live-previews on Right.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // themeDark
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone) // cycles select option -> "dark" -> "tokyonight"
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.updates) == 0 || fp.updates[0].SessionRestore == nil || *fp.updates[0].SessionRestore != "auto" {
		t.Fatalf("expected SessionRestore updated to auto, got %+v", fp.updates)
	}
	for _, mut := range fp.mutations {
		if mut.Op == "uninstall_all_ext_hooks" {
			t.Fatalf("canceled confirm modal must not run uninstall_all_ext_hooks")
		}
	}
	if len(previewed) == 0 {
		t.Fatalf("expected themeDark FieldSelect to invoke live PreviewTheme")
	}
}
