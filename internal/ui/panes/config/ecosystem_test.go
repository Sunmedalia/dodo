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

func (f *fakeConfigAdvPort) FetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	id := req.ProviderID
	if id == "" && req.Draft != nil {
		id = req.Draft.ID
	}
	return f.FetchProviderModels(ctx, id)
}

func (f *fakeConfigAdvPort) LookupModelMetadata(_ context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	return appport.RemoteModelInfo{ID: req.ModelID}, nil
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
