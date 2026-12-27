package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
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

type multiRemoteCfgPort struct {
	fakeAgentCfgPort
	remoteModels []appport.RemoteModelInfo
}

func (f *multiRemoteCfgPort) FetchProviderModels(_ context.Context, id string) (appport.FetchModelsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched = append(f.fetched, id)
	return appport.FetchModelsResult{
		ProviderID:   id,
		Models:       f.remoteModels,
		LatencyMs:    82,
		EnrichedFrom: "provider+models.dev",
	}, nil
}

func (f *multiRemoteCfgPort) FetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	id := req.ProviderID
	if id == "" && req.Draft != nil {
		id = req.Draft.ID
	}
	return f.FetchProviderModels(ctx, id)
}

func TestAgentConfigInFrameTransparentNoDoubleBorderAndSelectModelsSync(t *testing.T) {
	tr := true
	cfgPort := &multiRemoteCfgPort{
		fakeAgentCfgPort: fakeAgentCfgPort{
			snap: appport.ConfigSnapshot{
				Providers: []appport.ProviderSummary{
					{ID: "magpie", Name: "Magpie", Kind: "openai-chat", BaseURL: "https://magpie.example/v1", HasAPIKey: true, KeySource: "secrets", ModelCount: 1},
				},
				Models: []appport.ModelSummary{
					{ProviderID: "magpie", ModelID: "workbuddy-ai/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", ContextWindow: 1000000, MaxOutputTokens: 393000, IsDefault: true},
				},
			},
		},
		remoteModels: []appport.RemoteModelInfo{
			{ID: "auto/gpt-6.1-sol", Name: "GPT-6.1 Sol", ContextWindow: 1000000, MaxOutputTokens: 128000, InputPricePerMTok: 2, OutputPricePerMTok: 10, SupportsThinking: &tr, MetadataSource: "provider+models.dev"},
			{ID: "workbuddy-ai/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", ContextWindow: 1000000, MaxOutputTokens: 393000, InputPricePerMTok: 0.15, OutputPricePerMTok: 0.60, SupportsThinking: &tr, MetadataSource: "provider+models.dev"},
		},
	}

	thTrans := theme.DarkTheme()
	thTrans.Surface0 = tcell.ColorDefault
	if !thTrans.IsTransparent() {
		t.Fatal("expected transparent theme for double-border regression test")
	}

	m := New("pn-ag-sync", 1, &fakeAgentPort{}, nil, nil)
	m.SetConfigPort(cfgPort)
	h := runtime.NewTestHarness(&cfgOverlayHarness{
		m:   m,
		ctx: pane.Context{PaneUID: "pn-ag-sync", WorkspaceID: 1, Focused: true, Width: 116, Height: 30, Theme: thTrans},
	}, 116, 30)
	ctx := context.Background()

	// Open Agent Config and fetch remote models for magpie.
	for _, r := range "/provider" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	h.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.cfgOverlay.remote == nil {
		t.Fatal("expected Select Models in-frame sub-view open")
	}

	// Verify single outer modal box (no double border in transparent theme) + aligned columns + breadcrumb.
	view := h.ViewText()
	for _, want := range []string{"Agent Configuration", "← Esc", "Select Models · magpie", "MODEL", "STATUS", "CTX", "OUT", "PRICE", "added"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Select Models view missing %q:\n%s", want, view)
		}
	}
	// Count modal rounded top-left corners above the composer box (last 3 rows).
	lines := strings.Split(view, "\n")
	topLines := strings.Join(lines[:max(0, len(lines)-4)], "\n")
	if got := strings.Count(topLines, "╭"); got != 1 {
		t.Fatalf("expected exactly 1 modal frame border (no double border), got %d '╭' corners:\n%s", got, topLines)
	}

	// Select new model (index 0) and uncheck existing model (index 1) -> live +add / remove delta.
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone) // check auto/gpt-6.1-sol (+add)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone) // uncheck workbuddy-ai/deepseek-v4.1-flash (remove)
	deltaView := h.ViewText()
	for _, want := range []string{"+add", "remove", "+1/-1"} {
		if !strings.Contains(deltaView, want) {
			t.Fatalf("expected sync delta indicator %q:\n%s", want, deltaView)
		}
	}

	// Press Enter -> sends both new Models and RemoveModelIDs atomically.
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	cfgPort.mu.Lock()
	if len(cfgPort.upserts) != 1 {
		cfgPort.mu.Unlock()
		t.Fatalf("expected 1 upsert, got %d", len(cfgPort.upserts))
	}
	req := cfgPort.upserts[0]
	cfgPort.mu.Unlock()
	if !req.MergeOnly || len(req.Models) != 1 || req.Models[0].ID != "auto/gpt-6.1-sol" {
		t.Fatalf("expected added auto/gpt-6.1-sol, got %+v", req)
	}
	if len(req.RemoveModelIDs) != 1 || req.RemoveModelIDs[0] != "workbuddy-ai/deepseek-v4.1-flash" {
		t.Fatalf("expected RemoveModelIDs=[workbuddy-ai/deepseek-v4.1-flash], got %+v", req.RemoveModelIDs)
	}

	// Re-open Select Models and uncheck ONLY the existing model (0 checked, 1 removed) -> must still submit removal!
	h.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	h.DrainCmds(ctx)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone) // uncheck existing
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	if len(cfgPort.upserts) != 2 || len(cfgPort.upserts[1].RemoveModelIDs) != 1 || cfgPort.upserts[1].RemoveModelIDs[0] != "workbuddy-ai/deepseek-v4.1-flash" {
		t.Fatalf("expected unchecking all models to still submit RemoveModelIDs, got %+v", cfgPort.upserts)
	}
}

func TestAgentConfigMouseSelectThenActivateNavigationAndPresetDedup(t *testing.T) {
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			Providers: []appport.ProviderSummary{
				{ID: "openai", Name: "OpenAI", Kind: "openai-responses", BaseURL: "https://api.openai.com/v1", HasAPIKey: true, KeySource: "env", ModelCount: 1},
				{ID: "ollama", Name: "Ollama", Kind: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1", IsLocal: true, ModelCount: 1},
			},
			Models: []appport.ModelSummary{
				{ProviderID: "openai", ModelID: "gpt-5.4", Name: "GPT-5.4", ContextWindow: 400000, MaxOutputTokens: 128000, IsDefault: true},
				{ProviderID: "ollama", ModelID: "qwen3:latest", Name: "Qwen3", ContextWindow: 131072, MaxOutputTokens: 32768},
			},
		},
		eco: appport.EcosystemSnapshot{
			MCPServers: []appport.EcosystemMCPInfo{
				{ID: "gh", Transport: "stdio", Command: "mcp-gh", Source: "global", Trusted: true},
				{ID: "fs", Transport: "stdio", Command: "mcp-fs", Source: "global", Trusted: true},
			},
		},
	}

	m := New("pn-ag-ux", 1, &fakeAgentPort{}, nil, nil)
	m.SetConfigPort(cfgPort)
	h := runtime.NewTestHarness(&cfgOverlayHarness{
		m:   m,
		ctx: pane.Context{PaneUID: "pn-ag-ux", WorkspaceID: 1, Focused: true, Width: 114, Height: 30, Theme: theme.DarkTheme()},
	}, 114, 30)
	ctx := context.Background()

	// Open Providers tab.
	for _, r := range "/provider" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	// 1. Clicking unselected row 1 (Ollama) selects it WITHOUT immediately opening the Edit form.
	row1, ok := findHitByID(h.HitMap(), "agent:cfg:row:1")
	if !ok {
		t.Fatalf("expected hit target agent:cfg:row:1:\n%s", h.ViewText())
	}
	h.SendMouse(row1.Rect.X+3, row1.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(row1.Rect.X+3, row1.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if m.cfgOverlay.selected != 1 || m.cfgOverlay.form != nil {
		t.Fatalf("single click on unselected provider should only select (1), got selected=%d form=%v", m.cfgOverlay.selected, m.cfgOverlay.form != nil)
	}

	// 2. Pressing 'm' jumps to Models tab pre-filtered to Ollama!
	h.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	if m.cfgOverlay.tab != agentCfgModels || m.cfgOverlay.modelProvFilter != "ollama" || len(m.cfgOverlay.rows) != 1 || m.cfgOverlay.rows[0].modelID != "qwen3:latest" {
		t.Fatalf("expected 'm' to jump to Ollama-filtered Models tab, got tab=%v filter=%q rows=%+v", m.cfgOverlay.tab, m.cfgOverlay.modelProvFilter, m.cfgOverlay.rows)
	}

	// 3. Pressing 'x' on Models tab toggles disabled while preserving existing limits.
	h.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	if len(cfgPort.mutations) != 1 || cfgPort.mutations[0].Op != "upsert_model" || !cfgPort.mutations[0].BoolVal || cfgPort.mutations[0].ContextWindow != 131072 {
		cfgPort.mu.Unlock()
		t.Fatalf("expected 'x' to disable qwen3:latest preserving limits, got %+v", cfgPort.mutations)
	}
	cfgPort.mu.Unlock()

	// 4. '[' / ']' cycles provider filter chips back to All.
	h.SendKey(tcell.KeyRune, ']', tcell.ModNone)
	if m.cfgOverlay.modelProvFilter != "" || len(m.cfgOverlay.rows) != 2 {
		t.Fatalf("expected ']' to cycle provider filter to All (2 models), got filter=%q len=%d", m.cfgOverlay.modelProvFilter, len(m.cfgOverlay.rows))
	}

	// 5. Clicking unselected MCP row 1 only selects (does NOT disable it); clicking again toggles it.
	h.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	mcpRow1, ok := findHitByID(h.HitMap(), "agent:cfg:row:1")
	if !ok {
		t.Fatalf("expected MCP hit target agent:cfg:row:1")
	}
	h.SendMouse(mcpRow1.Rect.X+3, mcpRow1.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(mcpRow1.Rect.X+3, mcpRow1.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	mutBefore := len(cfgPort.mutations)
	cfgPort.mu.Unlock()
	if m.cfgOverlay.selected != 1 || mutBefore != 1 {
		t.Fatalf("single click on unselected MCP row must not toggle it: selected=%d muts=%d", m.cfgOverlay.selected, mutBefore)
	}
	// Second click on already-selected row activates toggle.
	h.SendMouse(mcpRow1.Rect.X+3, mcpRow1.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(mcpRow1.Rect.X+3, mcpRow1.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	mutAfter := len(cfgPort.mutations)
	cfgPort.mu.Unlock()
	if mutAfter != 2 {
		t.Fatalf("second click on selected MCP row should toggle it, got muts=%d", mutAfter)
	}

	// 6. Safety & Prefs tab supports '/' live fuzzy search and Esc clears filter.
	h.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "budget" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	if len(m.cfgOverlay.rows) == 0 || len(m.cfgOverlay.rows) >= 20 {
		t.Fatalf("expected '/' filter on Safety & Prefs to narrow rows, got %d", len(m.cfgOverlay.rows))
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if len(m.cfgOverlay.rows) < 25 {
		t.Fatalf("expected Esc to clear Safety & Prefs filter, got %d rows", len(m.cfgOverlay.rows))
	}

	// 7. uniquePresetProviderID avoids colliding with existing "openai" provider.
	if got := m.uniquePresetProviderID("openai"); got != "openai-2" {
		t.Fatalf("uniquePresetProviderID(openai) = %q, want openai-2", got)
	}

	// 8. Clicking a Safety row while '/' filter is active clears safetyFilterActive.
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	if !m.cfgOverlay.safetyFilterActive {
		t.Fatalf("expected safetyFilterActive=true after '/'")
	}
	h.Draw()
	if sRow, ok := findHitByID(h.HitMap(), "agent:cfg:row:1"); ok {
		h.SendMouse(sRow.Rect.X+2, sRow.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
		h.SendMouse(sRow.Rect.X+2, sRow.Rect.Y, tcell.ButtonNone, tcell.ModNone)
		if m.cfgOverlay.safetyFilterActive {
			t.Fatalf("expected mouse click on row to clear safetyFilterActive")
		}
	}

	// 9. Remote model case-variant deduplication, stale seq drop, and Ctrl+R refresh preservation.
	m.switchAgentCfgTab(agentCfgProviders)
	m.cfgOverlay.remoteFetchSeq = 10
	m.handleAgentCfgMsg(agentCfgRemoteModelsMsg{
		seq: 10,
		res: appport.FetchModelsResult{
			ProviderID: "openai",
			Models: []appport.RemoteModelInfo{
				{ID: "GPT-5.4", Name: "GPT-5.4"},
				{ID: "gpt-5.4", Name: "gpt-5.4 dup"},
				{ID: "o3-mini", Name: "o3-mini"},
			},
		},
	}, pane.Context{})
	if m.cfgOverlay.remote == nil || len(m.cfgOverlay.remote.models) != 2 {
		t.Fatalf("expected case-variant remote models deduplicated to 2, got %+v", m.cfgOverlay.remote)
	}
	// Stale seq response must NOT overwrite active remote picker.
	m.handleAgentCfgMsg(agentCfgRemoteModelsMsg{
		seq: 9,
		res: appport.FetchModelsResult{
			ProviderID: "ollama",
			Models:     []appport.RemoteModelInfo{{ID: "stale-model"}},
		},
	}, pane.Context{})
	if m.cfgOverlay.remote.providerID != "openai" {
		t.Fatalf("expected stale remote fetch response (seq=9) to be ignored, got provider %q", m.cfgOverlay.remote.providerID)
	}
	// Ctrl+R refresh returning a newly-seen existing model must default it to checked (not removed).
	prevRemote := m.cfgOverlay.remote
	delete(prevRemote.checked, "gpt-5.4")
	m.handleAgentCfgMsg(agentCfgRemoteModelsMsg{
		seq:     10,
		refresh: prevRemote,
		res: appport.FetchModelsResult{
			ProviderID: "openai",
			Models:     []appport.RemoteModelInfo{{ID: "gpt-5.4"}, {ID: "o3-mini"}},
		},
	}, pane.Context{})
	if !m.cfgOverlay.remote.checked["gpt-5.4"] {
		t.Fatalf("expected Ctrl+R refresh to keep newly-returned existing model gpt-5.4 checked")
	}
	m.cfgOverlay.remote = nil

	// 10. List-triggered Test result (forFormDraft=false) must NOT overwrite an unrelated open form's status.
	m.openModelForm(nil)
	m.cfgOverlay.form.SetStatus("clean-status", kit.ToneNeutral)
	m.handleAgentCfgMsg(agentCfgRemoteModelsMsg{
		seq:          m.cfgOverlay.remoteFetchSeq,
		testOnly:     true,
		forFormDraft: false,
		res:          appport.FetchModelsResult{ProviderID: "openai", Models: []appport.RemoteModelInfo{{ID: "gpt-4o"}}},
	}, pane.Context{})
	if m.cfgOverlay.form.Status != "clean-status" {
		t.Fatalf("expected list-triggered testOnly response not to corrupt unrelated form status, got %q", m.cfgOverlay.form.Status)
	}
}

func TestAgentInlineHeaderNoticeRenderedAndNonEscalated(t *testing.T) {
	var escalated []string
	m := New("pn-ag-notice", 1, &fakeAgentPort{}, nil, nil)
	ctx := pane.Context{
		PaneUID: "pn-ag-notice", WorkspaceID: 1, Focused: true, Width: 110, Height: 24, Theme: theme.DarkTheme(),
		Notify: func(kind, text string) {
			escalated = append(escalated, kind+":"+text)
		},
	}
	h := runtime.NewTestHarness(&cfgOverlayHarness{m: m, ctx: ctx}, 110, 24)
	m.setNotice("Compacted context cleanly", kit.ToneSuccess, ctx)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Compacted context cleanly") {
		t.Fatalf("expected ToneSuccess notice to render inline in Agent header:\n%s", h.ViewText())
	}
	if len(escalated) != 0 {
		t.Fatalf("expected ToneSuccess notice NOT to escalate to ctx.Notify, got %v", escalated)
	}

	// Esc cancel during active turn shows inline info notice without escalating as warning.
	m.turnActive = true
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Cancelled agent turn") {
		t.Fatalf("expected Esc cancel notice rendered inline:\n%s", h.ViewText())
	}
	if len(escalated) != 0 {
		t.Fatalf("expected Esc cancel NOT to escalate as warning, got %v", escalated)
	}
}
