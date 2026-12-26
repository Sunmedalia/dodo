package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeAgentCfgPort struct {
	mu           sync.Mutex
	snap         appport.ConfigSnapshot
	eco          appport.EcosystemSnapshot
	updates      []appport.ConfigUpdateRequest
	upserts      []appport.ProviderUpsertRequest
	deletedProvs []string
	fetched      []string
	mutations    []appport.EcosystemMutationRequest
}

func (f *fakeAgentCfgPort) GetConfig(_ context.Context) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap, nil
}
func (f *fakeAgentCfgPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, req)
	return f.snap, nil
}
func (f *fakeAgentCfgPort) ReloadConfig(_ context.Context) (appport.ConfigSnapshot, error) {
	return f.GetConfig(context.Background())
}
func (f *fakeAgentCfgPort) InspectEcosystem(_ context.Context) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eco, nil
}
func (f *fakeAgentCfgPort) UpsertProvider(_ context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, req)
	return f.snap, nil
}
func (f *fakeAgentCfgPort) DeleteProvider(_ context.Context, id string) (appport.ConfigSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedProvs = append(f.deletedProvs, id)
	return f.snap, nil
}
func (f *fakeAgentCfgPort) FetchProviderModels(_ context.Context, id string) (appport.FetchModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched = append(f.fetched, id)
	return appport.FetchModelsResult{
		ProviderID: id,
		Models: []appport.RemoteModelInfo{
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", ContextWindow: 200000},
		},
	}, nil
}
func (f *fakeAgentCfgPort) MutateEcosystem(_ context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mutations = append(f.mutations, req)
	return f.eco, nil
}

type cfgOverlayHarness struct {
	m   *Model
	ctx pane.Context
}

func (h *cfgOverlayHarness) Init() runtime.Cmd { return nil }
func (h *cfgOverlayHarness) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	return h, h.m.Update(msg, h.ctx)
}
func (h *cfgOverlayHarness) View(c *render.Canvas, hm *render.HitMap) { h.m.View(c, hm, h.ctx) }
func (h *cfgOverlayHarness) Subs() runtime.SubSet                     { return nil }

func TestAgentConfigOverlayProvidersModelsSkillsMCPSafety(t *testing.T) {
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			DefaultMode:     "auto",
			ReasoningEffort: "medium",
			Providers: []appport.ProviderSummary{
				{ID: "anthropic", Name: "Anthropic", Kind: "anthropic", HasAPIKey: true, KeySource: "secrets", ModelCount: 1},
			},
			Models: []appport.ModelSummary{
				{ProviderID: "anthropic", ModelID: "claude-sonnet-4-6", Name: "Claude Sonnet", ContextWindow: 200000, IsDefault: true},
			},
		},
		eco: appport.EcosystemSnapshot{
			SecretsPath:          "/home/u/.config/dodo/secrets.json",
			SecretsModeOK:        false,
			SecretsWarning:       "mode 0644 too open",
			SecretBackend:        "file",
			SandboxCommands:      false,
			RequireCmdPermission: true,
			SensitiveFilePolicy:  "confirm",
			MCPServers:           []appport.EcosystemMCPInfo{{ID: "github", Transport: "stdio", Command: "mcp-github", Source: "global", Trusted: true}},
			Skills:               []appport.EcosystemSkillInfo{{Name: "dodo", Description: "Dodo workbench", Source: "project"}},
		},
	}

	fa := &fakeAgentPort{}
	m := New("pn-ag-cfg", 1, fa, nil, nil)
	m.SetConfigPort(cfgPort)
	ad := &cfgOverlayHarness{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-ag-cfg", WorkspaceID: 1, Focused: true, Width: 112, Height: 30, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 112, 30)
	ctx := context.Background()

	// 1. Open via /provider -> fetch /models ('f') -> toggle Space -> Enter merges selected model.
	for _, r := range "/provider" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if !m.hasAgentCfgOverlay() || !strings.Contains(th.ViewText(), "Anthropic") {
		t.Fatalf("expected /provider overlay showing Anthropic:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	th.DrainCmds(ctx)
	if m.cfgOverlay.remote == nil {
		t.Fatal("expected remote models picker after 'f'")
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // already pre-checked -> merges selected
	th.DrainCmds(ctx)

	// 2. Switch to tab 3 (API Keys), move to Secrets Permissions row and Enter -> fix_secrets_perm.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // Secrets File Permissions
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 3. Switch to tab 4 (MCP), Enter toggles github MCP server.
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 4. Switch to tab 5 (Skills), move down to dodo skill and Enter toggles it.
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 5. Switch to tab 6 (Safety), move down to Sandbox Shell Commands and Enter toggles it.
	th.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	if len(cfgPort.fetched) != 1 || cfgPort.fetched[0] != "anthropic" {
		t.Fatalf("expected FetchProviderModels('anthropic'), got %v", cfgPort.fetched)
	}
	if len(cfgPort.upserts) != 1 || !cfgPort.upserts[0].MergeOnly {
		t.Fatalf("expected MergeOnly UpsertProvider, got %+v", cfgPort.upserts)
	}
	gotOps := make([]string, 0, len(cfgPort.mutations))
	for _, mut := range cfgPort.mutations {
		gotOps = append(gotOps, mut.Op)
	}
	wantOps := []string{"fix_secrets_perm", "toggle_mcp", "toggle_skill", "set_safety"}
	if strings.Join(gotOps, ",") != strings.Join(wantOps, ",") {
		t.Fatalf("agent config mutations = %v, want %v", gotOps, wantOps)
	}
}
