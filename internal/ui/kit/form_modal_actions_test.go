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

func TestFormModalSectionsCollapsibleAdvancedAndRenderBody(t *testing.T) {
	fm := NewFormModal("adv-form", "Provider")
	fm.Open("Provider", "Save", []FormField{
		{ID: "id", Label: "Provider ID", Section: "Connection", Kind: FieldText, Value: "openai", Required: true},
		{ID: "url", Label: "Base URL", Kind: FieldText, Value: "https://api.openai.com/v1"},
		{ID: "timeout", Label: "Timeout Seconds", Kind: FieldText, Value: "180", Advanced: true},
		{ID: "disabled", Label: "Disable Provider", Kind: FieldToggle, Advanced: true},
	}, nil)

	// Tab skips collapsed advanced fields.
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if fm.FocusIdx != 1 {
		t.Fatalf("expected focus 1 after first Tab, got %d", fm.FocusIdx)
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if fm.FocusIdx != 0 {
		t.Fatalf("expected Tab to wrap back to 0 while advanced collapsed, got %d", fm.FocusIdx)
	}

	// RenderBody draws section header and collapsed advanced toggle, hiding Timeout.
	surf := render.NewBufferSurface(80, 22)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.RenderBody(c, hm, layout.Rect{X: 0, Y: 0, W: 80, H: 22}, 10, theme.DarkTheme())
	view := surf.String()
	if !strings.Contains(view, "CONNECTION") || !strings.Contains(view, "Advanced Options") || strings.Contains(view, "Timeout Seconds") {
		t.Fatalf("unexpected collapsed RenderBody view:\n%s", view)
	}

	// Ctrl+O expands advanced fields and focuses first advanced field.
	fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlO, "", tcell.ModCtrl))
	if !fm.ShowAdvanced || fm.FocusIdx != 2 {
		t.Fatalf("expected ShowAdvanced=true FocusIdx=2 after Ctrl+O, got show=%v focus=%d", fm.ShowAdvanced, fm.FocusIdx)
	}
	surf2 := render.NewBufferSurface(80, 24)
	c2 := render.NewCanvas(surf2)
	hm2 := render.NewHitMap()
	fm.RenderBody(c2, hm2, layout.Rect{X: 0, Y: 0, W: 80, H: 24}, 10, theme.DarkTheme())
	if !strings.Contains(surf2.String(), "Timeout Seconds") {
		t.Fatalf("expected expanded advanced field rendered:\n%s", surf2.String())
	}

	// Clicking toggle_advanced collapses again and pulls focus back to visible field.
	var toggleHit render.HitTarget
	for _, tgt := range hm2.Targets() {
		if tgt.ID == "adv-form:toggle_advanced" {
			toggleHit = tgt
			break
		}
	}
	if toggleHit.Rect.W == 0 {
		t.Fatal("missing toggle_advanced HitTarget")
	}
	fm.HandleMouse(tcell.NewEventMouse(toggleHit.Rect.X+1, toggleHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hm2)
	if fm.ShowAdvanced || fm.FocusIdx >= 2 {
		t.Fatalf("expected click to collapse advanced and pull focus back, got show=%v focus=%d", fm.ShowAdvanced, fm.FocusIdx)
	}

	// Nil Modal must not panic in HandleMouse when embedded via RenderBody.
	embedded := &FormModal{SubmitLabel: "OK", CancelLabel: "Cancel"}
	embedded.Open("Embedded", "OK", []FormField{
		{ID: "name", Label: "Name", Kind: FieldText, Value: "a"},
	}, nil)
	sEmb := render.NewBufferSurface(60, 12)
	hmEmb := render.NewHitMap()
	embedded.RenderBody(render.NewCanvas(sEmb), hmEmb, layout.Rect{X: 0, Y: 0, W: 60, H: 12}, 5, theme.DarkTheme())
	resEmb := embedded.HandleMouse(tcell.NewEventMouse(2, 11, tcell.ButtonPrimary, tcell.ModNone), hmEmb)
	if !resEmb.Handled {
		t.Fatalf("expected HandleMouse with nil Modal not to panic and handle click, got %+v", resEmb)
	}

	// Clicking toggle_advanced in a scrolled form expands without snapping viewport back to row 0.
	scrollFM := NewFormModal("adv-scroll", "Long")
	var fields []FormField
	for i := 0; i < 6; i++ {
		fields = append(fields, FormField{ID: "f" + string(rune('a'+i)), Label: "Field " + string(rune('A'+i)), Kind: FieldText, Value: "v"})
	}
	fields = append(fields, FormField{ID: "timeout", Label: "Timeout Seconds", Kind: FieldText, Value: "180", Advanced: true})
	scrollFM.Open("Long", "Save", fields, nil)
	// Render first to establish maxScroll, then wheel down to reveal Advanced toggle.
	sA := render.NewBufferSurface(60, 14)
	hmA := render.NewHitMap()
	scrollFM.RenderBody(render.NewCanvas(sA), hmA, layout.Rect{X: 0, Y: 0, W: 60, H: 14}, 5, theme.DarkTheme())
	for i := 0; i < 10; i++ {
		scrollFM.HandleMouse(tcell.NewEventMouse(5, 5, tcell.WheelDown, tcell.ModNone), hmA)
	}
	sB := render.NewBufferSurface(60, 14)
	hmB := render.NewHitMap()
	scrollFM.RenderBody(render.NewCanvas(sB), hmB, layout.Rect{X: 0, Y: 0, W: 60, H: 14}, 5, theme.DarkTheme())
	var advHit render.HitTarget
	for _, tgt := range hmB.Targets() {
		if tgt.ID == "adv-scroll:toggle_advanced" {
			advHit = tgt
			break
		}
	}
	if advHit.Rect.W == 0 {
		t.Fatalf("expected toggle_advanced visible after scrolling down:\n%s", sB.String())
	}
	scrollFM.HandleMouse(tcell.NewEventMouse(advHit.Rect.X+1, advHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hmB)
	sC := render.NewBufferSurface(60, 14)
	hmC := render.NewHitMap()
	scrollFM.RenderBody(render.NewCanvas(sC), hmC, layout.Rect{X: 0, Y: 0, W: 60, H: 14}, 5, theme.DarkTheme())
	if !scrollFM.ShowAdvanced || !strings.Contains(sC.String(), "Timeout Seconds") {
		t.Fatalf("expected clicking toggle_advanced in scrolled form to reveal Timeout Seconds without snapping to top:\n%s", sC.String())
	}

	// All-advanced form starts collapsed and can expand and collapse cleanly.
	allAdv := NewFormModal("adv-only", "Only")
	allAdv.Open("Only", "Save", []FormField{
		{ID: "a1", Label: "Adv One", Kind: FieldText, Value: "1", Advanced: true},
	}, nil)
	if allAdv.ShowAdvanced || allAdv.FocusIdx != -1 {
		t.Fatalf("expected all-advanced form collapsed with FocusIdx=-1, got show=%v focus=%d", allAdv.ShowAdvanced, allAdv.FocusIdx)
	}
	allAdv.RenderBody(render.NewCanvas(render.NewBufferSurface(60, 12)), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 60, H: 12}, 5, theme.DarkTheme())
	if allAdv.ShowAdvanced {
		t.Fatalf("expected RenderBody not to force-expand an all-advanced form")
	}
	allAdv.HandleKey(tcell.NewEventKey(tcell.KeyCtrlO, "", tcell.ModCtrl))
	if !allAdv.ShowAdvanced || allAdv.FocusIdx != 0 {
		t.Fatalf("expected Ctrl+O to expand and focus 0, got show=%v focus=%d", allAdv.ShowAdvanced, allAdv.FocusIdx)
	}
	allAdv.HandleKey(tcell.NewEventKey(tcell.KeyCtrlO, "", tcell.ModCtrl))
	allAdv.RenderBody(render.NewCanvas(render.NewBufferSurface(60, 12)), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 60, H: 12}, 5, theme.DarkTheme())
	if allAdv.ShowAdvanced {
		t.Fatalf("expected all-advanced form to stay collapsed after second Ctrl+O")
	}
}
