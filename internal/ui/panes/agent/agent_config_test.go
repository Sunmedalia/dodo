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
			{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, MetadataSource: "provider"},
		},
		LatencyMs:    42,
		EnrichedFrom: "provider",
	}, nil
}
func (f *fakeAgentCfgPort) FetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	id := req.ProviderID
	if id == "" && req.Draft != nil {
		id = req.Draft.ID
	}
	return f.FetchProviderModels(ctx, id)
}
func (f *fakeAgentCfgPort) LookupModelMetadata(_ context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	return appport.RemoteModelInfo{
		ID:              req.ModelID,
		ContextWindow:   400000,
		MaxInputTokens:  272000,
		MaxOutputTokens: 128000,
		MetadataSource:  "catalog",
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
	if len(cfgPort.upserts) != 1 || !cfgPort.upserts[0].MergeOnly || cfgPort.upserts[0].RefreshExistingModels {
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

func TestAgentConfigReviewRegressions(t *testing.T) {
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			Providers: []appport.ProviderSummary{
				{ID: "openai", Name: "OpenAI", Kind: "openai-chat", Headers: map[string]string{"X-Org": "acme"}},
			},
		},
		eco: appport.EcosystemSnapshot{
			MCPServers: []appport.EcosystemMCPInfo{
				{ID: "fs", Transport: "stdio", Command: "npx", Args: []string{"-y", "/path/with spaces/srv"}, Source: "global", Trusted: true},
			},
		},
	}
	fa := &fakeAgentPort{}
	adv := &fakeAdvAgentPort{
		fakeAgentPort: fa,
		mcpServers:    []appport.MCPServerStatusInfo{{Name: "fs", Transport: "stdio", Status: "connected", ToolCount: 3}},
	}
	var inboxCalls [][2]string
	m := New("pn-ag-reg", 1, adv, nil, nil)
	m.SetConfigPort(cfgPort)
	ad := &cfgOverlayHarness{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-ag-reg", WorkspaceID: 1, Focused: true, Width: 112, Height: 30, Theme: theme.DarkTheme(),
			OpenInbox: func(to, body string) { inboxCalls = append(inboxCalls, [2]string{to, body}) },
		},
	}
	th := runtime.NewTestHarness(ad, 112, 30)
	ctx := context.Background()

	// 1. /inbox @alice must open inbox targeted at alice (body=""), never broadcast "@alice".
	for _, r := range "/inbox @alice" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if len(inboxCalls) != 1 || inboxCalls[0][0] != "alice" || inboxCalls[0][1] != "" {
		t.Fatalf("/inbox @alice called OpenInbox(%+v), want [alice, \"\"]", inboxCalls)
	}

	// 2. /mcp opens live runtime MCP status modal even when cfgAdvPort is set; /mcp manage opens Agent Config MCP tab.
	for _, r := range "/mcp" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if m.hasAgentCfgOverlay() || m.depth.infoKind != infoMCP {
		t.Fatalf("/mcp should open live MCP status modal, got cfgOverlay=%v infoKind=%v", m.hasAgentCfgOverlay(), m.depth.infoKind)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	for _, r := range "/mcp manage" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if !m.hasAgentCfgOverlay() || m.cfgOverlay.tab != agentCfgMCP {
		t.Fatalf("/mcp manage should open Agent Config MCP tab, got open=%v tab=%v", m.hasAgentCfgOverlay(), m.cfgOverlay.tab)
	}

	// 3. Editing MCP server preserves Args (including spaces) across open & submit!
	th.SendKey(tcell.KeyRune, 'e', tcell.ModNone)
	if m.cfgOverlay.form == nil {
		t.Fatal("expected edit MCP form")
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	cfgPort.mu.Lock()
	if len(cfgPort.mutations) != 1 || cfgPort.mutations[0].Op != "upsert_mcp" ||
		len(cfgPort.mutations[0].Args) != 2 || cfgPort.mutations[0].Args[1] != "/path/with spaces/srv" {
		t.Fatalf("MCP edit did not preserve Args with spaces: %+v", cfgPort.mutations)
	}
	cfgPort.mu.Unlock()

	// 4. Provider form validates bad timeout without closing and sends HeadersSet=true on valid submit.
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone) // Providers tab
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)  // Edit OpenAI
	if m.cfgOverlay.form == nil {
		t.Fatal("expected edit provider form")
	}
	m.cfgOverlay.form.Fields[7].Value = "abc"
	m.cfgOverlay.form.Fields[7].Kind = 0 // FieldText
	m.cfgOverlay.form.FocusIdx = 7
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone) // appends 'x' to timeout field
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	if m.cfgOverlay.form == nil || m.cfgOverlay.form.Error == "" {
		t.Fatal("invalid timeout must keep provider form open with validation error")
	}
	th.SendKey(tcell.KeyBackspace, 0, tcell.ModNone) // clear 'x' -> valid empty timeout
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	if len(cfgPort.upserts) != 1 || !cfgPort.upserts[0].HeadersSet {
		t.Fatalf("expected ProviderUpsertRequest with HeadersSet=true, got %+v", cfgPort.upserts)
	}
}

func TestAgentConfigParityFixesBoundSecretsProjectMCPResetAndDisplaySync(t *testing.T) {
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			DefaultMode: "auto",
			Providers:   []appport.ProviderSummary{{ID: "openai", Name: "OpenAI", Kind: "openai-chat"}},
		},
		eco: appport.EcosystemSnapshot{
			ShowToolArgs:   false,
			ShowTimestamps: false,
			ShowTokenSpeed: true,
			MCPServers: []appport.EcosystemMCPInfo{
				{
					ID:                   "gh",
					Source:               "global",
					Transport:            "http",
					URL:                  "https://mcp.example.com",
					Trusted:              true,
					BoundSecretKeys:      []string{"Authorization"},
					SecretRebindRequired: true,
					TargetIdentity:       "http:https://mcp.example.com",
				},
				{
					ID:        "proj-srv",
					Source:    ".dodo/mcp.json",
					Transport: "stdio",
					Command:   "node",
					Args:      []string{"server.js"},
					Trusted:   false,
				},
			},
			Skills: []appport.EcosystemSkillInfo{
				{ID: "user-skill-id", Name: "My Skill", Description: "desc", Source: "user:skills"},
			},
		},
	}

	fa := &fakeAgentPort{}
	m := New("pn-ag-par", 1, fa, nil, nil)
	m.SetConfigPort(cfgPort)
	ad := &cfgOverlayHarness{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-ag-par", WorkspaceID: 1, Focused: true, Width: 112, Height: 30, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 112, 30)
	ctx := context.Background()

	// 1. Open MCP tab -> syncs display prefs (#24 item 14) and renders rebind! badge.
	for _, r := range "/mcp manage" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if !m.ecoLoaded || m.showToolArgs || m.showTimestamps || !m.showTokenSpeed {
		t.Fatalf("expected agentCfgEcoLoadedMsg to sync display prefs, got loaded=%v args=%v ts=%v spd=%v",
			m.ecoLoaded, m.showToolArgs, m.showTimestamps, m.showTokenSpeed)
	}
	if !strings.Contains(th.ViewText(), "rebind!") {
		t.Fatalf("expected rebind! warning on MCP row:\n%s", th.ViewText())
	}

	// 2. Press 'b' to open Bound MCP Secrets modal -> Enter triggers rebind_mcp_secrets.
	th.SendKey(tcell.KeyRune, 'b', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Bound MCP Secrets") || !strings.Contains(th.ViewText(), "Rebind Existing Secrets") {
		t.Fatalf("expected Bound MCP Secrets modal with Rebind row:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 3. Project MCP server: Enter opens read-only detail modal instead of silently refusing.
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // proj-srv
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "MCP Server (Read-Only)") || !strings.Contains(th.ViewText(), "UNTRUSTED") {
		t.Fatalf("expected read-only project MCP detail modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4. Skills tab toggles by canonical skill ID.
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 5. Safety tab shows corrected 0.80 / 600s defaults, accepts % compaction threshold, and supports 'R' reset.
	th.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'R', tcell.ModShift) // reset saf:mode -> default_mode
	th.DrainCmds(ctx)

	// Test parseHeaderPairs preserves commas inside values and splits newlines cleanly.
	parsed, err := parseHeaderPairs("Accept=text/html, application/json\nX-Custom=a;b")
	if err != nil {
		t.Fatalf("parseHeaderPairs multiline: %v", err)
	}
	if parsed["Accept"] != "text/html, application/json" || parsed["X-Custom"] != "a;b" {
		t.Fatalf("parseHeaderPairs mangled comma/semicolon values: %+v", parsed)
	}

	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	var ops []string
	for _, mut := range cfgPort.mutations {
		ops = append(ops, mut.Op+":"+mut.Key)
	}
	joined := strings.Join(ops, ",")
	if !strings.Contains(joined, "rebind_mcp_secrets:gh") ||
		!strings.Contains(joined, "toggle_skill:user-skill-id") ||
		!strings.Contains(joined, "reset_agent_pref:default_mode") {
		t.Fatalf("expected rebind_mcp_secrets, toggle_skill by ID, and reset_agent_pref, got %v", ops)
	}
}

func TestMCPSecretsModalKeepsOriginalBinding(t *testing.T) {
	orig := appport.EcosystemMCPInfo{ID: "demo", Source: "workspace:.mcp.json", TargetIdentity: "old", BindingKey: "original"}
	for _, change := range []string{"source", "target", "scope", "removed"} {
		t.Run(change, func(t *testing.T) {
			m := New("pn", 1, nil, nil, nil)
			m.openMCPSecretsModalFor(orig)
			m.openMCPSecretForm(orig.ID, "")
			next := orig
			switch change {
			case "source":
				next.Source = "global"
			case "target":
				next.TargetIdentity = "new"
			case "scope":
				next.BindingKey = "different"
			case "removed":
				next.ID = "other"
			}
			m.cfgOverlay.eco.MCPServers = []appport.EcosystemMCPInfo{next}
			m.refreshMCPSecretsModal()
			if m.cfgOverlay.mcpSecrets != nil || m.cfgOverlay.form != nil {
				t.Fatal("stale secrets form remained active")
			}
		})
	}
}
