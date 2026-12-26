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
	eco           appport.EcosystemSnapshot
	upserts       []appport.ProviderUpsertRequest
	deletedProvs  []string
	fetchedModels []string
	mutations     []appport.EcosystemMutationRequest
}

func (f *fakeConfigAdvPort) UpsertProvider(_ context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, req)
	return f.snap, nil
}

func (f *fakeConfigAdvPort) DeleteProvider(_ context.Context, id string) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedProvs = append(f.deletedProvs, id)
	return f.snap, nil
}

func (f *fakeConfigAdvPort) FetchProviderModels(_ context.Context, id string) (appport.FetchModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetchedModels = append(f.fetchedModels, id)
	return appport.FetchModelsResult{
		ProviderID: id,
		Models: []appport.RemoteModelInfo{
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4"},
		},
	}, nil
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
	case "toggle_mcp":
		for i := range f.eco.MCPServers {
			if f.eco.MCPServers[i].ID == req.Key {
				f.eco.MCPServers[i].Disabled = !f.eco.MCPServers[i].Disabled
			}
		}
	case "toggle_skill":
		for i := range f.eco.Skills {
			if f.eco.Skills[i].Name == req.Key {
				f.eco.Skills[i].Disabled = !f.eco.Skills[i].Disabled
			}
		}
	case "set_safety":
		if req.Key == "sandbox" {
			f.eco.SandboxCommands = req.BoolVal
		}
	case "delete_keybinding":
		delete(f.eco.Keybindings, req.Key)
	}
	return f.eco, nil
}

func TestWaveD2ConfigEcosystemProvidersHooksMCPSafetyAndKeybindings(t *testing.T) {
	fp := &fakeConfigAdvPort{
		fakeConfigPort: &fakeConfigPort{
			snap: appport.ConfigSnapshot{
				ConfigPath: "/home/u/.config/dodo/config.jsonc",
				ThemeName:  "dark",
				Providers: []appport.ProviderSummary{
					{ID: "anthropic", Name: "Anthropic", Kind: "anthropic", HasAPIKey: true, ModelCount: 2},
				},
			},
		},
		eco: appport.EcosystemSnapshot{
			SecretsPath:          "/home/u/.config/dodo/secrets.json",
			SecretsModeOK:        false,
			SecretsWarning:       "mode 0644 too open",
			ThemeAccentOverride:  "#7aa2f7",
			SandboxCommands:      false,
			RequireCmdPermission: true,
			SensitiveFilePolicy:  "confirm",
			Hooks: []appport.EcosystemHookInfo{
				{Index: 0, Event: "PostEdit", MatchTool: "edit_file", Command: "gofmt -w ."},
			},
			MCPServers: []appport.EcosystemMCPInfo{
				{ID: "github", Transport: "stdio", Command: "mcp-github", Trusted: true},
			},
			Skills: []appport.EcosystemSkillInfo{
				{Name: "dodo", Description: "Dodo workbench skill", Source: "project"},
			},
			ExtraPaths: []string{"/opt/homebrew/bin"},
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

	// Section 5 (Providers): fetch /models ('f'), then move to Secrets File Audit and fix 0600 (Enter).
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // Secrets File Audit row
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 6 (Hooks): toggle PostEdit hook.
	th.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "PostEdit") {
		t.Fatalf("expected Hooks section rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 7 (MCP & Skills): toggle MCP server, move down and toggle Skill.
	th.SendKey(tcell.KeyRune, '7', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "MCP · github") || !strings.Contains(th.ViewText(), "Skill · dodo") {
		t.Fatalf("expected MCP & Skills rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 8 (Safety & PATH): toggle Sandbox Shell Commands.
	th.SendKey(tcell.KeyRune, '8', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Section 9 (Keybindings): delete custom override via 'd'.
	th.SendKey(tcell.KeyRune, '9', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "ctrl+b>v") {
		t.Fatalf("expected keybinding row rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.fetchedModels) != 1 || fp.fetchedModels[0] != "anthropic" {
		t.Fatalf("expected FetchProviderModels('anthropic'), got %v", fp.fetchedModels)
	}
	if len(fp.upserts) != 1 || fp.upserts[0].ID != "anthropic" || !fp.upserts[0].MergeOnly {
		t.Fatalf("expected MergeOnly UpsertProvider after fetching /models, got %+v", fp.upserts)
	}
	gotOps := make([]string, 0, len(fp.mutations))
	for _, mut := range fp.mutations {
		gotOps = append(gotOps, mut.Op)
	}
	wantOps := []string{"fix_secrets_perm", "toggle_hook", "toggle_mcp", "toggle_skill", "set_safety", "delete_keybinding"}
	if strings.Join(gotOps, ",") != strings.Join(wantOps, ",") {
		t.Fatalf("ecosystem mutations = %v, want %v", gotOps, wantOps)
	}
}
