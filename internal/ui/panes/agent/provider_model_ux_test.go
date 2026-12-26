package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestProviderPresetInlineFetchAutoDetectAndModelPickerUX(t *testing.T) {
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfgPort := &fakeAgentCfgPort{
		snap: appport.ConfigSnapshot{
			ConfigPath:      cfgPath,
			DefaultProvider: "openai",
			DefaultModel:    "gpt-5.4",
			Providers: []appport.ProviderSummary{
				{ID: "openai", Name: "OpenAI", Kind: "openai-responses", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY", HasAPIKey: false, NeedsAPIKey: true, ModelCount: 1},
				{ID: "ollama", Name: "Ollama", Kind: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1", IsLocal: true, NeedsAPIKey: false, ModelCount: 1},
			},
			Models: []appport.ModelSummary{
				{
					ProviderID: "openai", ModelID: "gpt-5.4", Name: "GPT-5.4",
					EffectiveContextWindow: 1050000, EffectiveMaxInputTokens: 922000, EffectiveMaxOutputTokens: 128000,
					EffectiveSupportsThinking: true, InputPricePerMTok: 2.5, OutputPricePerMTok: 15.0, MetadataSource: "catalog", IsDefault: true,
				},
				{
					ProviderID: "ollama", ModelID: "qwen3:latest", Name: "Qwen3 Local",
					ContextWindow: 131072, MaxInputTokens: 131072, MaxOutputTokens: 32768,
					EffectiveContextWindow: 131072, EffectiveMaxInputTokens: 131072, EffectiveMaxOutputTokens: 32768,
				},
			},
		},
	}

	fa := &fakeAgentPort{}
	m := New("pn-ux", 1, fa, nil, nil)
	m.SetConfigPort(cfgPort)
	m.providerID = "openai"
	m.model = "gpt-5.4"

	ctx := context.Background()
	h := runtime.NewTestHarness(&cfgOverlayHarness{
		m:   m,
		ctx: pane.Context{PaneUID: "pn-ux", WorkspaceID: 1, Focused: true, Width: 118, Height: 32, Theme: theme.DarkTheme()},
	}, 118, 32)

	// 1. /model opens fuzzy picker with provider filter tabs, rich limits, and accurate key badges.
	for _, r := range "/model" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	if m.activePicker != pickerModel || m.picker == nil {
		t.Fatal("expected /model fuzzy picker open")
	}
	view := h.ViewText()
	if !strings.Contains(view, "OpenAI") || !strings.Contains(view, "Ollama") {
		t.Fatalf("expected provider filter tabs in /model picker:\n%s", view)
	}
	if !strings.Contains(view, "in:922k") || !strings.Contains(view, "out:128k") {
		t.Fatalf("expected rich max-input/max-output limits in /model picker:\n%s", view)
	}

	// Tab switches to OpenAI tab (1), then Ollama tab (2) — Ollama must NOT say "no API key".
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	ollamaView := h.ViewText()
	if strings.Contains(ollamaView, "no API key") {
		t.Fatalf("local Ollama model must not warn no API key:\n%s", ollamaView)
	}
	// Select Ollama model -> records MRU and persists model-mru.json.
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(m.modelMRU) == 0 || m.modelMRU[0] != "ollama/qwen3:latest" {
		t.Fatalf("expected MRU updated with ollama/qwen3:latest, got %v", m.modelMRU)
	}
	if loaded := loadModelMRU(cfgPath); len(loaded) == 0 || loaded[0] != "ollama/qwen3:latest" {
		t.Fatalf("expected persisted model-mru.json, got %v", loaded)
	}

	// 2. /provider shows "✓ local" for Ollama and opens Preset Picker on 'a'.
	for _, r := range "/provider" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	provView := h.ViewText()
	if !strings.Contains(provView, "✓ local") {
		t.Fatalf("expected local badge for Ollama on Providers tab:\n%s", provView)
	}

	// Press 'a' -> opens Preset Picker; filter "deepseek" -> Enter opens prefilled Provider Form.
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	if m.cfgOverlay.presetPicker == nil {
		t.Fatal("expected provider preset picker after 'a'")
	}
	for _, r := range "deepseek" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if m.cfgOverlay.form == nil || m.cfgOverlay.formKind != agentCfgFormProvider {
		t.Fatal("expected prefilled Provider Form after selecting DeepSeek preset")
	}
	if got := m.cfgOverlay.form.FieldValue("base_url"); got != "https://api.deepseek.com/v1" {
		t.Fatalf("preset base_url = %q, want https://api.deepseek.com/v1", got)
	}
	if m.cfgOverlay.form.FocusIdx != 5 {
		t.Fatalf("cloud preset should focus api_key (5), got %d", m.cfgOverlay.form.FocusIdx)
	}

	// 3. Inline Test (Ctrl+E) updates status without closing Provider Form.
	h.SendKey(tcell.KeyCtrlE, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if m.cfgOverlay.form == nil || !strings.Contains(m.cfgOverlay.form.Status, "Connected") {
		t.Fatalf("expected inline Connected status on Provider Form, form=%v status=%q", m.cfgOverlay.form != nil, m.cfgOverlay.form.Status)
	}

	h.SendKey(tcell.KeyCtrlF, 0, tcell.ModCtrl)
	m.cfgOverlay.form.SetFieldValue("base_url", "https://changed.example/v1")
	h.DrainCmds(ctx)
	if m.cfgOverlay.remote != nil {
		t.Fatal("stale fetch opened a picker for an edited provider")
	}
	m.cfgOverlay.form.SetFieldValue("base_url", "https://api.deepseek.com/v1")

	// 4. Inline Fetch /models (Ctrl+F) opens Remote Picker on top of Provider Form; selecting returns to form & Ctrl+S saves rich limits!
	h.SendKey(tcell.KeyCtrlF, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if m.cfgOverlay.remote == nil || !m.cfgOverlay.remote.forFormDraft {
		t.Fatal("expected draft-scoped remote model picker on Ctrl+F")
	}
	h.SendKey(tcell.KeyRune, ' ', tcell.ModNone) // select claude-sonnet-4-6 from mock
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)  // returns to form
	if m.cfgOverlay.remote != nil || m.cfgOverlay.form == nil {
		t.Fatal("expected remote picker closed and Provider Form still open")
	}
	if !strings.Contains(m.cfgOverlay.form.FieldValue("models"), "claude-sonnet-4-6") {
		t.Fatalf("expected selected model filled in form, got %q", m.cfgOverlay.form.FieldValue("models"))
	}
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	if len(cfgPort.upserts) == 0 || len(cfgPort.upserts[0].Models) != 1 || cfgPort.upserts[0].Models[0].MaxOutputTokens != 64000 {
		t.Fatalf("expected Provider Save to preserve fetched RemoteModelInfo with MaxOutputTokens, got %+v", cfgPort.upserts)
	}
	cfgPort.mu.Unlock()

	// 5. Models tab: '/' inline filter + 'a' Add Model -> Ctrl+L Auto-detect -> Ctrl+S submits LimitsSet=true & MaxInputTokens!
	h.SendKey(tcell.KeyRune, '2', tcell.ModNone) // Models tab
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "qwen" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	if len(m.cfgOverlay.rows) != 1 || m.cfgOverlay.rows[0].modelID != "qwen3:latest" {
		t.Fatalf("expected inline '/' filter to match qwen3:latest, got %+v", m.cfgOverlay.rows)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // clear filter

	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone) // Add Model form
	if m.cfgOverlay.form == nil || m.cfgOverlay.formKind != agentCfgFormModel {
		t.Fatal("expected Model Form after 'a' on Models tab")
	}
	m.cfgOverlay.form.SetFieldValue("id", "gpt-5.2")
	h.SendKey(tcell.KeyCtrlL, 0, tcell.ModCtrl) // Auto-detect
	m.cfgOverlay.form.SetFieldValue("ctx", "123456")
	h.DrainCmds(ctx)
	if m.cfgOverlay.form.FieldValue("ctx") != "123456" {
		t.Fatal("stale metadata overwrote a manual edit")
	}
	h.SendKey(tcell.KeyCtrlL, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if m.cfgOverlay.form.FieldValue("ctx") != "400000" || m.cfgOverlay.form.FieldValue("max_in") != "272000" || m.cfgOverlay.form.FieldValue("out") != "128000" {
		t.Fatalf("Ctrl+L auto-detect did not populate limits: ctx=%q in=%q out=%q",
			m.cfgOverlay.form.FieldValue("ctx"), m.cfgOverlay.form.FieldValue("max_in"), m.cfgOverlay.form.FieldValue("out"))
	}
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	cfgPort.mu.Lock()
	defer cfgPort.mu.Unlock()
	if len(cfgPort.mutations) == 0 {
		t.Fatal("expected upsert_model mutation after Model Form save")
	}
	mut := cfgPort.mutations[len(cfgPort.mutations)-1]
	if mut.Op != "upsert_model" || !mut.LimitsSet || mut.ContextWindow != 400000 || mut.MaxInputTokens != 272000 || mut.MaxOutputTokens != 128000 {
		t.Fatalf("unexpected upsert_model mutation: %+v", mut)
	}
}

func TestDraftMetadataBoundToProvider(t *testing.T) {
	req := appport.ProviderUpsertRequest{ID: "p", Kind: "openai-chat", BaseURL: "https://a.example/v1"}
	s := selectDraftModels(&req, []appport.RemoteModelInfo{{ID: "a", ContextWindow: 32000}})
	if len(s.forProvider(req)) != 1 {
		t.Fatal("lost metadata for original provider")
	}
	req.BaseURL = "https://b.example/v1"
	if len(s.forProvider(req)) != 0 {
		t.Fatal("metadata from previous endpoint carried over")
	}
}
