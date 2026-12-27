package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestFormModalExtraActionsAndStatusBanner(t *testing.T) {
	fm := NewFormModal("test-form", "Provider")
	fm.Open("Provider", "Save", []FormField{
		{ID: "id", Label: "ID", Kind: FieldText, Value: "deepseek", Required: true},
		{ID: "base_url", Label: "Base URL", Kind: FieldText, Value: "https://api.deepseek.com/v1", Required: true},
	}, nil)
	fm.ExtraActions = []FormAction{
		{ID: "test", Label: "Test (Ctrl+E)", Key: "ctrl+e", Tone: ToneInfo},
		{ID: "fetch", Label: "Fetch (Ctrl+F)", Key: "ctrl+f", Tone: ToneAccent},
	}
	fm.SetStatus("✓ Connected · 2 models", ToneSuccess)

	surf := render.NewBufferSurface(100, 30)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.Render(c, hm, theme.DarkTheme())

	view := surf.String()
	if !strings.Contains(view, "Test (Ctrl+E)") || !strings.Contains(view, "Fetch (Ctrl+F)") {
		t.Fatalf("expected ExtraActions buttons rendered:\n%s", view)
	}
	if !strings.Contains(view, "✓ Connected · 2 models") {
		t.Fatalf("expected inline Status banner rendered:\n%s", view)
	}

	// Keyboard shortcut triggers ActionID without submitting or canceling.
	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlE, "", tcell.ModCtrl))
	if !res.Handled || res.Submitted || res.Canceled || res.ActionID != "test" {
		t.Fatalf("Ctrl+E result = %+v, want ActionID=test", res)
	}
	if res.Values["id"] != "deepseek" || res.Values["base_url"] != "https://api.deepseek.com/v1" {
		t.Fatalf("Ctrl+E values missing: %+v", res.Values)
	}

	// Clicking the extra action button triggers ActionID via HitMap.
	var fetchRect layout.Rect
	for _, tgt := range hm.Targets() {
		if tgt.ID == "test-form:extra:fetch" {
			fetchRect = tgt.Rect
			break
		}
	}
	if fetchRect.W == 0 {
		t.Fatal("missing HitTarget for extra action fetch button")
	}
	mRes := fm.HandleMouse(tcell.NewEventMouse(fetchRect.X+1, fetchRect.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !mRes.Handled || mRes.ActionID != "fetch" {
		t.Fatalf("click fetch button result = %+v, want ActionID=fetch", mRes)
	}
}

func TestFuzzyPickerTabsNavigation(t *testing.T) {
	p := NewFuzzyPicker("model-picker", "Select Model")
	p.Tabs = []string{"All", "OpenAI", "Ollama"}
	p.SetItems([]PickerItem{
		{ID: "openai/gpt-5.4", Title: "GPT-5.4", Category: "★ active", CategoryTone: ToneSuccess},
	})

	surf := render.NewBufferSurface(90, 24)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	p.RenderModal(c, hm, theme.DarkTheme())
	if !strings.Contains(surf.String(), "OpenAI") || !strings.Contains(surf.String(), "Ollama") {
		t.Fatalf("expected provider tabs rendered:\n%s", surf.String())
	}

	act := p.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if !act.Handled || !act.TabChanged || act.TabIndex != 1 || p.ActiveTab != 1 {
		t.Fatalf("Tab action = %+v, ActiveTab=%d, want 1", act, p.ActiveTab)
	}
	actBack := p.HandleKey(tcell.NewEventKey(tcell.KeyBacktab, "", tcell.ModNone))
	if !actBack.Handled || !actBack.TabChanged || actBack.TabIndex != 0 || p.ActiveTab != 0 {
		t.Fatalf("Shift+Tab action = %+v, ActiveTab=%d, want 0", actBack, p.ActiveTab)
	}
}

func TestFormModalFieldComboAndValidate(t *testing.T) {
	fm := NewFormModal("combo-form", "Configure Member")
	fm.Open("Configure", "Save", []FormField{
		{ID: "model", Label: "Model", Kind: FieldCombo, Value: "Default", Options: []string{"Default"}},
		{ID: "hops", Label: "Hops", Kind: FieldText, Value: "99"},
	}, nil)
	fm.Validate = func(vals map[string]string, _ map[string]bool) string {
		if vals["hops"] == "99" {
			return "Hops must be 0..10"
		}
		return ""
	}

	// Simulate async model catalog arriving via SetFieldOptions while on "Default".
	fm.SetFieldOptions("model", []string{"Default", "gpt-5.4", "o3"}, true)
	if got := fm.FieldValue("model"); got != "Default" {
		t.Fatalf("after catalog load on Default, got %q", got)
	}
	// Right cycles to gpt-5.4.
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone))
	if got := fm.FieldValue("model"); got != "gpt-5.4" {
		t.Fatalf("after Right, got %q, want gpt-5.4", got)
	}
	// Left cycles back to Default.
	fm.HandleKey(tcell.NewEventKey(tcell.KeyLeft, "", tcell.ModNone))
	if got := fm.FieldValue("model"); got != "Default" {
		t.Fatalf("after Left, got %q, want Default", got)
	}
	// Typing directly on "Default" auto-clears "Default" and accepts custom model ID.
	for _, r := range "my-custom-model" {
		fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if got := fm.FieldValue("model"); got != "my-custom-model" {
		t.Fatalf("after custom typing, got %q, want my-custom-model", got)
	}
	// Another async catalog refresh must preserve the custom typed text!
	fm.SetFieldOptions("model", []string{"Default", "gpt-5.4", "o3", "o4-mini"}, true)
	if got := fm.FieldValue("model"); got != "my-custom-model" {
		t.Fatalf("after second catalog refresh, custom text lost: got %q", got)
	}

	// Render should show option arrows and custom value.
	surf := render.NewBufferSurface(90, 26)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.Render(c, hm, theme.DarkTheme())
	if !strings.Contains(surf.String(), "my-custom-model") {
		t.Fatalf("expected custom model rendered:\n%s", surf.String())
	}

	// Validate blocks Ctrl+S when hops == 99.
	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlS, "", tcell.ModCtrl))
	if res.Submitted || fm.Error != "Hops must be 0..10" {
		t.Fatalf("expected Validate error blocking submit, got res=%+v err=%q", res, fm.Error)
	}
	// Fix hops -> Ctrl+S succeeds with custom model ID.
	fm.SetFieldValue("hops", "4")
	res = fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlS, "", tcell.ModCtrl))
	if !res.Submitted || res.Values["model"] != "my-custom-model" || res.Values["hops"] != "4" {
		t.Fatalf("expected valid submit with custom model, got %+v", res)
	}

	// Reopening the same FormModal resets stale OnChange & Validate callbacks while preserving MultilineNewlineOnEnter.
	fm.MultilineNewlineOnEnter = true
	fm.OnChange = func(string, *FormModal) {}
	fm.Open("Fresh Form", "OK", []FormField{
		{ID: "title", Label: "Title", Kind: FieldText, Value: "hello"},
	}, nil)
	if fm.OnChange != nil || fm.Validate != nil {
		t.Fatalf("expected Open to reset stale OnChange and Validate callbacks")
	}
	if !fm.MultilineNewlineOnEnter {
		t.Fatalf("expected Open to preserve MultilineNewlineOnEnter")
	}
}
