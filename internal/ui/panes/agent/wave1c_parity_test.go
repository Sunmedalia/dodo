package agent

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestWave1CAgentConfigExtraSafetyRemoteFilterMCPDetailsAndDeleteConfirm(t *testing.T) {
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			Providers: []appport.ProviderSummary{
				{ID: "anthropic", Name: "Anthropic", Kind: "anthropic", ModelCount: 1, ContextWindow: 200000, MaxOutputTokens: 8192},
			},
		},
		eco: appport.EcosystemSnapshot{
			NativeAgentEnabled:  true,
			CompactionThreshold: 0.78,
			MaxStepsPerTurn:     30,
			MCPServers: []appport.EcosystemMCPInfo{
				{ID: "fs", Transport: "stdio", Command: "npx", Args: []string{"-y", "fs"}, Env: map[string]string{"TOK": "${secret:tok}"}, TimeoutSec: 25, Source: "global", Trusted: true},
			},
		},
	}
	adv := &fakeAdvAgentPort{
		fakeAgentPort: &fakeAgentPort{},
		mcpServers: []appport.MCPServerStatusInfo{
			{Name: "fs", Transport: "stdio", Status: "connected", ToolCount: 5},
		},
	}

	m := New("pn-ag-1c", 1, adv, nil, nil)
	m.SetConfigPort(cfgPort)
	h := runtime.NewTestHarness(&cfgOverlayHarness{
		m:   m,
		ctx: pane.Context{PaneUID: "pn-ag-1c", WorkspaceID: 1, Focused: true, Width: 112, Height: 30, Theme: theme.DarkTheme()},
	}, 112, 30)
	ctx := context.Background()

	// 1. Open Agent Config -> Delete provider requires ConfirmModal ('n' cancels, 'y' deletes).
	for _, r := range "/provider" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if !strings.Contains(h.ViewText(), "Delete Provider") {
		t.Fatalf("expected ConfirmModal before deleting provider:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if len(cfgPort.deletedProvs) != 0 {
		t.Fatalf("cancel confirm must not delete provider")
	}
	h.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(cfgPort.deletedProvs) != 1 || cfgPort.deletedProvs[0] != "anthropic" {
		t.Fatalf("expected confirmed delete of anthropic, got %v", cfgPort.deletedProvs)
	}

	// 2. Fetch /models opens fuzzy-filterable remote picker and sends full RemoteModelInfo metadata.
	h.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.cfgOverlay.remote == nil {
		t.Fatal("expected remote models picker")
	}
	for _, r := range "sonnet" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	if len(cfgPort.upserts) != 1 || len(cfgPort.upserts[0].Models) != 1 || cfgPort.upserts[0].Models[0].ContextWindow != 200000 {
		t.Fatalf("expected RemoteModelInfo metadata preserved on submit, got %+v", cfgPort.upserts)
	}
	cfgPort.mu.Unlock()

	// 3. MCP tab shows live status ("connected (5 tools)") and editing MCP submits Env/Headers/IntVal.
	h.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	if !strings.Contains(h.ViewText(), "connected") || !strings.Contains(h.ViewText(), "5 tools") {
		t.Fatalf("expected live MCPStatus in MCP tab:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'e', tcell.ModNone)
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)

	// 4. Safety tab organizes extended fields into semantic groups ("Native Agent Enabled" in Execution & Budgets).
	h.SendKey(tcell.KeyRune, '6', tcell.ModNone)
	for i := 0; i < 17; i++ {
		h.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	view := h.ViewText()
	if !strings.Contains(view, "Native Agent Enabled") || !strings.Contains(view, "EXECUTION & BUDGETS") {
		t.Fatalf("expected grouped extended nativeAgent.* fields in Safety tab:\n%s", view)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // toggles saf:enabled
	h.DrainCmds(ctx)

	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	if len(cfgPort.mutations) < 2 || cfgPort.mutations[0].IntVal != 25 || !cfgPort.mutations[0].EnvSet || cfgPort.mutations[1].Op != "set_agent_pref" || cfgPort.mutations[1].Key != "enabled" {
		t.Fatalf("unexpected MCP/safety mutations: %+v", cfgPort.mutations)
	}
}
