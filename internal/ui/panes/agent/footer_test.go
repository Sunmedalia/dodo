package agent

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeConfigPort struct {
	snap    appport.ConfigSnapshot
	updates []appport.ConfigUpdateRequest
	err     error
}

func (f *fakeConfigPort) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	return f.snap, f.err
}

func (f *fakeConfigPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	f.updates = append(f.updates, req)
	if req.ReasoningEffort != nil {
		f.snap.ReasoningEffort = *req.ReasoningEffort
	}
	return f.snap, f.err
}

func (f *fakeConfigPort) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	return f.snap, f.err
}

func TestComposerFooterParityAndDropdowns(t *testing.T) {
	ag := &fakeAgentPort{
		snapshot: appport.AgentTranscriptSnapshot{
			PaneUID:               "pn_footer",
			AgentID:               "dodo",
			IsNative:              true,
			ProviderID:            "relay",
			Model:                 "gemini-2.5-pro",
			Mode:                  "auto",
			ReasoningEffort:       "medium",
			State:                 "idle",
			InputTokens:           12000,
			OutputTokens:          3400,
			LastPromptTokens:      84000,
			ContextWindow:         200000,
			LastCacheRead:         78000,
			HasPricing:            true,
			CostUSD:               0.0412,
			OutputTokensPerSecond: 48.2,
			Revision:              1,
		},
	}
	cfg := &fakeConfigPort{
		snap: appport.ConfigSnapshot{
			ReasoningEffort: "medium",
			Models: []appport.ModelSummary{
				{ProviderID: "relay", ModelID: "gemini-2.5-pro", ContextWindow: 200000},
				{ProviderID: "relay", ModelID: "claude-sonnet", ContextWindow: 200000},
			},
		},
	}

	m := New("pn_footer", 1, ag, nil, nil)
	m.SetConfigPort(cfg)
	h, _ := newHarness(m, 100, 24, true)
	ctx := context.Background()

	h.DrainCmds(ctx)
	h.Draw()

	view := h.ViewText()
	for _, want := range []string{"gemini-2.5-pro ▾", "auto ▾", "medium ▾", "CTX 42%", "CACHE 93%", "48.2 tok/s"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected composer footer to contain %q, got:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Enter send") || strings.Contains(view, "⇧↵ newline") {
		t.Fatalf("composer box should not render Enter/newline hint text:\n%s", view)
	}
	if m.lastComposerRect.H != 3 {
		t.Fatalf("expected compact 3-row empty framed composer (1 editor line + rounded border), got H=%d", m.lastComposerRect.H)
	}

	// 1. Clicking Mode opens upward anchored Mode dropdown; micro-drag/release does not dismiss it.
	if m.lastModeRect.W == 0 {
		t.Fatal("expected lastModeRect to be recorded")
	}
	h.SendMouse(m.lastModeRect.X+1, m.lastModeRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	if m.dropdownKind != dropdownMode || m.dropdown.Title != "Mode" {
		t.Fatalf("expected Mode dropdown, got kind=%v title=%q", m.dropdownKind, m.dropdown.Title)
	}
	// Simulate trackpad micro-drag & release while still over footer button.
	h.SendMouse(m.lastModeRect.X+1, m.lastModeRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.lastModeRect.X+1, m.lastModeRect.Y, tcell.ButtonNone, tcell.ModNone)
	if m.dropdownKind != dropdownMode {
		t.Fatal("release of opening click must not dismiss Mode dropdown")
	}
	h.Draw()
	if box := m.dropdown.LastBoxRect(); box.Y+box.H > m.lastModeRect.Y {
		t.Fatalf("expected upward Mode dropdown above footer: box=%+v anchor=%+v", box, m.lastModeRect)
	}
	// Navigate down to "bypass" (auto -> plan -> ask -> bypass) and confirm.
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "bypass" {
		t.Fatalf("expected mode=bypass after dropdown selection, got %q", m.mode)
	}

	// 2. Clicking Effort opens Effort dropdown and persists via ConfigPort.UpdateConfig.
	h.Draw()
	if m.lastEffortRect.W == 0 {
		t.Fatal("expected lastEffortRect to be recorded")
	}
	h.SendMouse(m.lastEffortRect.X+1, m.lastEffortRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.lastEffortRect.X+1, m.lastEffortRect.Y, tcell.ButtonNone, tcell.ModNone)
	if m.dropdownKind != dropdownEffort || m.dropdown.Title != "Effort" {
		t.Fatalf("expected Effort dropdown, got kind=%v", m.dropdownKind)
	}
	// Checked item is "medium"; Down moves to "high".
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.reasoningEffort != "high" {
		t.Fatalf("expected reasoningEffort=high, got %q", m.reasoningEffort)
	}
	if len(cfg.updates) != 1 || cfg.updates[0].ReasoningEffort == nil || *cfg.updates[0].ReasoningEffort != "high" || !cfg.updates[0].Persist {
		t.Fatalf("expected persisted UpdateConfig for effort=high, got %+v", cfg.updates)
	}

	// 3. Clicking Model opens Model dropdown, fetches configured models with context windows, and switches model.
	h.Draw()
	h.SendMouse(m.lastModelRect.X+1, m.lastModelRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.lastModelRect.X+1, m.lastModelRect.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.dropdownKind != dropdownModel || !strings.Contains(h.ViewText(), "claude-sonnet") || !strings.Contains(h.ViewText(), "200k") {
		t.Fatalf("expected Model dropdown with claude-sonnet & 200k context window, got:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.model != "claude-sonnet" {
		t.Fatalf("expected model=claude-sonnet, got %q", m.model)
	}

	// 4. Clicking CTX/CACHE opens Session details dropdown with CTX/CACHE/Tokens/Cost/Effort.
	h.Draw()
	if m.lastUsageRect.W == 0 {
		t.Fatal("expected lastUsageRect to be recorded")
	}
	h.SendMouse(m.lastUsageRect.X+1, m.lastUsageRect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(m.lastUsageRect.X+1, m.lastUsageRect.Y, tcell.ButtonNone, tcell.ModNone)
	h.Draw()
	usageView := h.ViewText()
	for _, want := range []string{"Session", "84k/200k", "78k/84k", "$0.0412", "Change effort"} {
		if !strings.Contains(usageView, want) {
			t.Fatalf("expected Session dropdown to contain %q, got:\n%s", want, usageView)
		}
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 5. Tab cycles modes (bypass -> auto -> plan -> ask -> bypass).
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "auto" {
		t.Fatalf("Tab from bypass should return to auto, got %q", m.mode)
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "plan" {
		t.Fatalf("Tab from auto should move to plan, got %q", m.mode)
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "ask" {
		t.Fatalf("Tab from plan should move to ask, got %q", m.mode)
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "bypass" {
		t.Fatalf("Tab from ask should advance to bypass, got %q", m.mode)
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.mode != "auto" {
		t.Fatalf("Tab from bypass should wrap to auto, got %q", m.mode)
	}
}

func TestUsageHelpersAndFallbackWindowFormatting(t *testing.T) {
	if got := formatCompactTokens(0); got != "0" {
		t.Fatalf("formatCompactTokens(0) = %q", got)
	}
	if got := formatCompactTokens(84000); got != "84k" {
		t.Fatalf("formatCompactTokens(84000) = %q", got)
	}
	if got := formatCompactTokens(1_048_576); got != "1M" {
		t.Fatalf("formatCompactTokens(1MiB) = %q", got)
	}
	if got := usageGaugePercent(999_000, 1_000_000); got != 99 {
		t.Fatalf("usageGaugePercent(999k, 1M) = %d, want 99", got)
	}
	if got := usageGaugePercent(1_000_000, 1_000_000); got != 100 {
		t.Fatalf("usageGaugePercent(1M, 1M) = %d, want 100", got)
	}

	m := New("pn_est", 1, nil, nil, nil)
	m.isNative = true
	m.fallbackWindow = 200000
	m.lastPromptTokens = 84000
	m.lastCacheRead = 78000
	ctxStr, cacheStr, _ := m.agentUsageValues(resolveTheme(theme.Theme{}))
	if ctxStr != "~42%" || cacheStr != "93%" {
		t.Fatalf("fallback window usage = (%q, %q), want (~42%%, 93%%)", ctxStr, cacheStr)
	}
	m.promptEstimated = true
	ctxStr, cacheStr, _ = m.agentUsageValues(resolveTheme(theme.Theme{}))
	if ctxStr != "~42%" || cacheStr != "-" {
		t.Fatalf("estimated prompt usage = (%q, %q), want (~42%%, -)", ctxStr, cacheStr)
	}
}
