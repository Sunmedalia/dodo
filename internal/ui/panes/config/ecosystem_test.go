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

type fakeConfigAdvPort struct {
	*fakeConfigPort
	eco       appport.EcosystemSnapshot
	mutations []appport.EcosystemMutationRequest
	botKey    string
}

func (f *fakeConfigAdvPort) GetBotConfig(_ context.Context) (appport.BotConfigInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap.Bot, nil
}

func (f *fakeConfigAdvPort) UpdateBotConfig(_ context.Context, req appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Enabled != nil {
		f.snap.Bot.Enabled = *req.Enabled
	}
	if req.Kind != nil {
		f.snap.Bot.Kind = *req.Kind
	}
	if req.BaseURL != nil {
		f.snap.Bot.BaseURL = *req.BaseURL
	}
	if req.Model != nil {
		f.snap.Bot.Model = *req.Model
	}
	if req.APIKeyEnv != nil {
		f.snap.Bot.APIKeyEnv = *req.APIKeyEnv
	}
	if req.ConfirmDestructive != nil {
		f.snap.Bot.ConfirmDestructive = *req.ConfirmDestructive
	}
	if req.MaxSteps != nil {
		f.snap.Bot.MaxSteps = *req.MaxSteps
	}
	if req.TimeoutSec != nil {
		f.snap.Bot.TimeoutSec = *req.TimeoutSec
	}
	if req.PromptCacheTTL != nil {
		f.snap.Bot.PromptCacheTTL = *req.PromptCacheTTL
	}
	if req.MessageCacheTTL != nil {
		f.snap.Bot.MessageCacheTTL = *req.MessageCacheTTL
	}
	if req.PromptCacheKey != nil {
		v := *req.PromptCacheKey
		f.snap.Bot.PromptCacheKey = &v
	}
	return f.snap.Bot, nil
}

func (f *fakeConfigAdvPort) SetBotAPIKey(_ context.Context, apiKey string) (appport.BotConfigInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.botKey = apiKey
	f.snap.Bot.HasAPIKey = apiKey != ""
	if apiKey != "" {
		f.snap.Bot.KeySource = "secret-file"
	} else {
		f.snap.Bot.KeySource = ""
	}
	return f.snap.Bot, nil
}

func (f *fakeConfigAdvPort) DeleteBotAPIKey(_ context.Context) (appport.BotConfigInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.botKey = ""
	f.snap.Bot.HasAPIKey = false
	f.snap.Bot.KeySource = ""
	return f.snap.Bot, nil
}

func (f *fakeConfigAdvPort) InspectEcosystem(_ context.Context) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eco, nil
}

func (f *fakeConfigAdvPort) MutateEcosystem(_ context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mutations = append(f.mutations, req)
	switch req.Op {
	case "fix_secrets_perm":
		f.eco.SecretsModeOK = true
		f.eco.SecretsWarning = ""
	case "toggle_hook":
		if req.Index >= 0 && req.Index < len(f.eco.Hooks) {
			f.eco.Hooks[req.Index].Disabled = !f.eco.Hooks[req.Index].Disabled
		}
	case "delete_keybinding":
		delete(f.eco.Keybindings, req.Key)
	}
	return f.eco, nil
}

func TestWaveD2ConfigWorkbenchHooksPathsAndKeybindings(t *testing.T) {
	fp := &fakeConfigAdvPort{
		fakeConfigPort: &fakeConfigPort{
			snap: appport.ConfigSnapshot{
				ConfigPath: "/home/u/.config/dodo/config.jsonc",
				ThemeName:  "dark",
			},
		},
		eco: appport.EcosystemSnapshot{
			ExternalHarnesses: []appport.EcosystemExternalHarnessInfo{
				{ID: "claude", Name: "Claude Code", Scope: "user", Detected: true, SupportsHook: true, Hooked: false, SettingsPath: "~/.claude/settings.json"},
			},
			Hooks: []appport.EcosystemHookInfo{
				{Index: 0, Event: "PostEdit", MatchTool: "edit_file", Command: "gofmt -w ."},
			},
			ExtraPaths: []string{"/opt/homebrew/bin"},
			Tools:      map[string]string{"rg": "/opt/homebrew/bin/rg"},
			Keybindings: map[string]string{
				"ctrl+b>v": "split_right_terminal",
			},
		},
	}

	m := config.New("pn-cfg-d2", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-cfg-d2", WorkspaceID: 1, Focused: true, Width: 112, Height: 26, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 112, 26)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// Section 4 (Hooks): install Claude Code external hook + toggle PostEdit lifecycle hook.
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Claude Code") || !strings.Contains(th.ViewText(), "PostEdit") {
		t.Fatalf("expected Hooks section rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // Claude Code row
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // PostEdit row
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 5 (PATH & Tools): 'd' opens confirm modal before deleting extra PATH entry.
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "/opt/homebrew/bin") {
		t.Fatalf("expected PATH & Tools rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Remove Extra PATH") {
		t.Fatalf("expected confirm modal before removing PATH:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 6 (Keybindings): 'd' confirms before deleting custom override.
	th.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "ctrl+b>v") {
		t.Fatalf("expected keybinding row rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	gotOps := make([]string, 0, len(fp.mutations))
	for _, mut := range fp.mutations {
		gotOps = append(gotOps, mut.Op)
	}
	wantOps := []string{"install_ext_hook", "toggle_hook", "remove_path", "delete_keybinding"}
	if strings.Join(gotOps, ",") != strings.Join(wantOps, ",") {
		t.Fatalf("workbench ecosystem mutations = %v, want %v", gotOps, wantOps)
	}
}

func TestBotSettingsCacheTTLToggle(t *testing.T) {
	fp := &fakeConfigAdvPort{
		fakeConfigPort: &fakeConfigPort{
			snap: appport.ConfigSnapshot{
				ConfigPath: "/home/u/.config/dodo/config.jsonc",
				ThemeName:  "dark",
				Bot: appport.BotConfigInfo{
					Enabled:         true,
					Kind:            "anthropic",
					Model:           "claude-sonnet-4-5",
					PromptCacheTTL:  "auto",
					MessageCacheTTL: "5m",
				},
			},
		},
	}

	m := config.New("pn-cfg-bot", 1, fp)
	ad := &cfgAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-cfg-bot", WorkspaceID: 1, Focused: true, Width: 112, Height: 30, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 112, 30)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// Section 7 (Bot): navigate to Prompt Cache TTL (row 11) and Message Cache TTL (row 12).
	th.SendKey(tcell.KeyRune, '7', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Prompt Cache TTL") || !strings.Contains(th.ViewText(), "Message Cache TTL") {
		t.Fatalf("expected Bot cache TTL rows in section 7:\n%s", th.ViewText())
	}
	for range 11 {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if fp.snap.Bot.PromptCacheTTL != "5m" || fp.snap.Bot.MessageCacheTTL != "1h" {
		t.Fatalf("expected PromptCacheTTL=5m and MessageCacheTTL=1h after toggling, got %+v", fp.snap.Bot)
	}
}
