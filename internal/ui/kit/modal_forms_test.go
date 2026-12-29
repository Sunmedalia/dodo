package kit

import (
	"fmt"
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestConfirmModalKeysAndClicks(t *testing.T) {
	cm := NewConfirmModal("confirm:test", "Close Pane?", "This pane is running a command.",
		ConfirmOption{ID: "close", Key: "c", Label: "Close", Tone: ToneError, Primary: true},
		ConfirmOption{ID: "hide", Key: "h", Label: "Hide & Keep Running", Tone: ToneNeutral},
		ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: ToneNeutral},
	)
	cm.Details = []string{"Pane: zsh", "Status: busy"}

	surf := render.NewBufferSurface(80, 24)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	cm.Render(c, hm, theme.DarkTheme())

	view := surf.String()
	for _, want := range []string{"Close Pane?", "This pane is running a command.", "[c] Close", "[h] Hide & Keep Running"} {
		if !strings.Contains(view, want) {
			t.Fatalf("ConfirmModal missing %q:\n%s", want, view)
		}
	}

	// Direct shortcut key 'h' selects Hide immediately.
	res := cm.HandleKey(tcell.NewEventKey(tcell.KeyRune, "h", tcell.ModNone))
	if !res.Handled || res.OptionID != "hide" || res.Canceled {
		t.Fatalf("HandleKey('h') = %+v, want option=hide", res)
	}

	// Right arrow + Enter selects second option.
	cm.Selected = 0
	cm.HandleKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone))
	res = cm.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if res.OptionID != "hide" {
		t.Fatalf("Right+Enter = %+v, want hide", res)
	}

	// Mouse click on Close button triggers close.
	var closeHit render.HitTarget
	for _, tgt := range hm.Targets() {
		if tgt.ID == "confirm:test:opt:close" {
			closeHit = tgt
			break
		}
	}
	if closeHit.Rect.W == 0 {
		t.Fatal("expected confirm:test:opt:close hit target")
	}
	res = cm.HandleMouse(tcell.NewEventMouse(closeHit.Rect.X+1, closeHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if res.OptionID != "close" {
		t.Fatalf("click close = %+v, want close", res)
	}

	// Esc cancels.
	res = cm.HandleKey(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if !res.Canceled {
		t.Fatalf("Esc = %+v, want canceled", res)
	}
}

func TestFormModalValidationToggleSelectAndSubmit(t *testing.T) {
	fm := NewFormModal("form:test", "New Workspace")
	fm.Open("New Workspace", "Create", []FormField{
		{ID: "title", Label: "Title", Kind: FieldText, Placeholder: "feature-x", Required: true},
		{ID: "mode", Label: "Mode", Kind: FieldSelect, Options: []string{"Shared", "Git Worktree"}},
		{ID: "amend", Label: "Amend", Kind: FieldToggle, BoolValue: false},
		{ID: "notes", Label: "Notes", Kind: FieldMultiline, Placeholder: "Optional notes"},
	}, nil)

	// Submit while required title is empty shows error.
	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if res.Submitted || fm.Error == "" {
		t.Fatalf("expected validation error on empty required field, res=%+v err=%q", res, fm.Error)
	}

	// Type title, Tab to Select -> Right -> "Git Worktree", Tab to Toggle -> Space -> true, Ctrl+S submit.
	for _, r := range "feat-auth" {
		fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	fm.HandlePaste("line 1\nline 2")

	surf := render.NewBufferSurface(80, 28)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.Render(c, hm, theme.DarkTheme())
	if !strings.Contains(surf.String(), "Git Worktree") || !strings.Contains(surf.String(), "[✓] Amend") {
		t.Fatalf("unexpected FormModal render:\n%s", surf.String())
	}

	res = fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlS, "", tcell.ModCtrl))
	if !res.Submitted || res.Values["title"] != "feat-auth" || res.Values["mode"] != "Git Worktree" || !res.Bools["amend"] || res.Values["notes"] != "line 1\nline 2" {
		t.Fatalf("unexpected form submission: %+v", res)
	}

	// Regression: pressing bare Enter inside a required FieldMultiline must submit intact text (not Clear first).
	fm2 := NewFormModal("form:multi_enter", "Send Message")
	fm2.Open("Send Message", "Send", []FormField{
		{ID: "body", Label: "Message", Kind: FieldMultiline, Required: true},
		{ID: "kind", Label: "Kind", Kind: FieldSelect, Options: []string{"a", "b", "c"}, Value: "b"},
	}, nil)
	fm2.HandlePaste("hello world")
	res2 := fm2.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !res2.Submitted || res2.Values["body"] != "hello world" || res2.Values["kind"] != "b" {
		t.Fatalf("expected FieldMultiline Enter submit to preserve text and FieldSelect Value, got %+v err=%q", res2, fm2.Error)
	}
}

func TestTabBarOverflowWindowKeepsActiveVisible(t *testing.T) {
	tb := NewTabBar("tabs:test")
	tb.ShowNewButton = true
	for i := 0; i < 12; i++ {
		tb.Items = append(tb.Items, TabItem{
			ID:       fmt.Sprintf("tab:%d", i),
			Title:    fmt.Sprintf("%d:WorkspaceTab", i+1),
			Closable: true,
		})
	}
	tb.ActiveIndex = 9 // 10:WorkspaceTab near end

	surf := render.NewBufferSurface(50, 1)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	tb.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 50, H: 1}, theme.DarkTheme())

	row := surf.String()
	if !strings.Contains(row, "10:WorkspaceTab") {
		t.Fatalf("overflow tab bar must keep active tab 10 visible, got %q", row)
	}
	if !strings.Contains(row, "▾") {
		t.Fatalf("overflow tab bar should show ▾ overflow button, got %q", row)
	}
	var ovHit render.HitTarget
	for _, tgt := range hm.Targets() {
		if tgt.ID == "tabs:test:overflow" {
			ovHit = tgt
			break
		}
	}
	if ovHit.Rect.W == 0 {
		t.Fatal("expected tabs:test:overflow hit target")
	}
	click := tb.HandleMouse(tcell.NewEventMouse(ovHit.Rect.X+1, ovHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !click.Handled || !click.Overflow {
		t.Fatalf("clicking ▾ = %+v, want Overflow=true", click)
	}
}

func TestFormModalFieldSectionSkipsFocusAndExcludesValues(t *testing.T) {
	fm := NewFormModal("form:sec", "Policy")
	fm.Open("Policy", "Save", []FormField{
		{ID: "sec1", Label: "Routing", Kind: FieldSection},
		{ID: "mode", Label: "Mode", Kind: FieldSelect, Options: []string{"parallel", "independent"}, Value: "parallel"},
		{ID: "sec2", Label: "Limits", Kind: FieldSection},
		{ID: "hops", Label: "Hops", Kind: FieldText, Value: "3"},
	}, nil)

	if fm.FocusIdx != 1 {
		t.Fatalf("initial FocusIdx = %d, want 1 (skipping leading FieldSection)", fm.FocusIdx)
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if fm.FocusIdx != 3 {
		t.Fatalf("Tab FocusIdx = %d, want 3 (skipping middle FieldSection)", fm.FocusIdx)
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyBacktab, "", tcell.ModNone))
	if fm.FocusIdx != 1 {
		t.Fatalf("Shift+Tab FocusIdx = %d, want 1", fm.FocusIdx)
	}

	surf := render.NewBufferSurface(72, 24)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.Render(c, hm, theme.DarkTheme())
	view := surf.String()
	if !strings.Contains(view, "── Routing") || !strings.Contains(view, "── Limits") {
		t.Fatalf("expected section headers in FormModal render:\n%s", view)
	}
	for _, tgt := range hm.Targets() {
		if strings.Contains(tgt.ID, ":field:sec1") || strings.Contains(tgt.ID, ":field:sec2") {
			t.Fatalf("FieldSection should not register a click hit target: %+v", tgt)
		}
	}

	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlS, "", tcell.ModCtrl))
	if !res.Submitted {
		t.Fatalf("expected submit to succeed, got %+v", res)
	}
	if _, exists := res.Values["sec1"]; exists {
		t.Fatalf("FieldSection must not appear in Values(): %+v", res.Values)
	}
	if res.Values["mode"] != "parallel" || res.Values["hops"] != "3" {
		t.Fatalf("unexpected form values: %+v", res.Values)
	}

	// Verify scrolling back up to a field beneath a leading FieldSection keeps the section visible.
	scrollFM := NewFormModal("form:sec-scroll", "Long")
	var longFields []FormField
	longFields = append(longFields, FormField{ID: "sec_top", Label: "Top Section", Kind: FieldSection})
	for i := 0; i < 12; i++ {
		longFields = append(longFields, FormField{ID: "f" + string(rune('a'+i)), Label: "Field " + string(rune('A'+i)), Kind: FieldText, Value: "v"})
	}
	scrollFM.Open("Long", "Save", longFields, nil)
	s2 := render.NewBufferSurface(72, 24)
	c2 := render.NewCanvas(s2)
	hm2 := render.NewHitMap()
	// Tab to last field to scroll down, then wrap to first focusable field (index 1).
	for i := 0; i < 11; i++ {
		scrollFM.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	}
	scrollFM.Render(c2, hm2, theme.DarkTheme())
	scrollFM.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if scrollFM.FocusIdx != 1 {
		t.Fatalf("expected wrap to FocusIdx 1, got %d", scrollFM.FocusIdx)
	}
	s3 := render.NewBufferSurface(72, 24)
	scrollFM.Render(render.NewCanvas(s3), render.NewHitMap(), theme.DarkTheme())
	if !strings.Contains(s3.String(), "── Top Section") {
		t.Fatalf("expected leading FieldSection to remain visible when wrapping back to index 1:\n%s", s3.String())
	}
}

func TestFormModalDropdownKeyMouseAndOptions(t *testing.T) {
	fm := NewFormModal("form:dd", "New Bot")
	var changes []string
	fm.Open("New Bot", "Create", []FormField{
		{ID: "name", Label: "Name", Kind: FieldText, Value: "Ops"},
		{ID: "driver", Label: "Driver", Kind: FieldSelect, Dropdown: true, Value: "harness", Options: []string{"harness", "llm"}},
		{ID: "harness", Label: "Harness", Kind: FieldSelect, Dropdown: true, Value: "codex", Options: []string{"claude", "codex", "opencode"}},
	}, nil)
	fm.OnChange = func(fieldID string, m *FormModal) {
		changes = append(changes, fieldID+"="+m.FieldValue(fieldID))
	}

	// Move to driver dropdown (idx 1), Enter opens dropdown, Down -> llm, Esc closes ONLY dropdown (not modal).
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !res.Handled || !fm.dropdownOpen || fm.dropdownFieldIdx != 1 {
		t.Fatalf("expected Enter on Dropdown field to open dropdown, open=%v idx=%d", fm.dropdownOpen, fm.dropdownFieldIdx)
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	res = fm.HandleKey(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if !res.Handled || res.Canceled || fm.dropdownOpen {
		t.Fatalf("expected Esc to close only dropdown (not cancel modal), res=%+v open=%v", res, fm.dropdownOpen)
	}
	if fm.FieldValue("driver") != "harness" {
		t.Fatalf("expected Esc not to commit uncommitted highlight, got %q", fm.FieldValue("driver"))
	}

	// Space opens dropdown, Down -> llm, Enter selects llm & triggers OnChange.
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	res = fm.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !res.Handled || res.Submitted || fm.dropdownOpen || fm.FieldValue("driver") != "llm" {
		t.Fatalf("expected Enter in dropdown to pick llm and keep modal open, val=%q res=%+v", fm.FieldValue("driver"), res)
	}
	if len(changes) == 0 || changes[len(changes)-1] != "driver=llm" {
		t.Fatalf("expected OnChange driver=llm, got %v", changes)
	}

	// Tab closes an open dropdown and advances focus to harness (idx 2).
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, " ", tcell.ModNone))
	fm.HandleKey(tcell.NewEventKey(tcell.KeyTab, "", tcell.ModNone))
	if fm.dropdownOpen || fm.FocusIdx != 2 {
		t.Fatalf("expected Tab from open dropdown to close and focus idx 2, open=%v focus=%d", fm.dropdownOpen, fm.FocusIdx)
	}

	// Render with dropdown open via mouse click on harness dropdown target, then click option 0 ("claude").
	surf := render.NewBufferSurface(80, 28)
	c := render.NewCanvas(surf)
	hm := render.NewHitMap()
	fm.Render(c, hm, theme.DarkTheme())

	var ddHit render.HitTarget
	for _, tgt := range hm.Targets() {
		if tgt.ID == "form:dd:dropdown:harness" {
			ddHit = tgt
			break
		}
	}
	if ddHit.Rect.W == 0 {
		t.Fatal("expected form:dd:dropdown:harness hit target")
	}
	fm.lastMouseBtns = 0
	fm.HandleMouse(tcell.NewEventMouse(ddHit.Rect.X+1, ddHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !fm.dropdownOpen || fm.dropdownFieldIdx != 2 {
		t.Fatalf("expected mouse click on dropdown box to open popup, open=%v idx=%d", fm.dropdownOpen, fm.dropdownFieldIdx)
	}
	surf2 := render.NewBufferSurface(80, 28)
	hm2 := render.NewHitMap()
	fm.Render(render.NewCanvas(surf2), hm2, theme.DarkTheme())
	if !strings.Contains(surf2.String(), "claude") || !strings.Contains(surf2.String(), "✓ codex") {
		t.Fatalf("expected open dropdown popup to list options with ✓ on selected item:\n%s", surf2.String())
	}
	var pickHit render.HitTarget
	for _, tgt := range hm2.Targets() {
		if tgt.ID == "form:dd:dropdown_pick:harness:0" {
			pickHit = tgt
			break
		}
	}
	if pickHit.Rect.W == 0 {
		t.Fatal("expected form:dd:dropdown_pick:harness:0 hit target")
	}
	fm.lastMouseBtns = 0
	fm.HandleMouse(tcell.NewEventMouse(pickHit.Rect.X+1, pickHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone), hm2)
	if fm.dropdownOpen || fm.FieldValue("harness") != "claude" {
		t.Fatalf("expected clicking dropdown option 0 to select claude, open=%v val=%q", fm.dropdownOpen, fm.FieldValue("harness"))
	}

	// Clicking outside an open dropdown closes it.
	fm.openDropdown(2)
	fm.dropdownSel = 0
	// Mouse wheel down/up steps dropdown selection instead of scrolling form body.
	fm.HandleMouse(tcell.NewEventMouse(0, 0, tcell.WheelDown, tcell.ModNone), hm)
	if fm.dropdownSel != 1 || fm.scrollY != 0 {
		t.Fatalf("expected wheel down to advance dropdownSel to 1 without scrolling form, sel=%d scrollY=%d", fm.dropdownSel, fm.scrollY)
	}
	fm.HandleMouse(tcell.NewEventMouse(0, 0, tcell.WheelUp, tcell.ModNone), hm)
	if fm.dropdownSel != 0 {
		t.Fatalf("expected wheel up to move dropdownSel back to 0, got %d", fm.dropdownSel)
	}

	surf3 := render.NewBufferSurface(80, 28)
	hm3 := render.NewHitMap()
	fm.Render(render.NewCanvas(surf3), hm3, theme.DarkTheme())
	fm.lastMouseBtns = 0
	fm.HandleMouse(tcell.NewEventMouse(0, 0, tcell.ButtonPrimary, tcell.ModNone), hm3)
	if fm.dropdownOpen {
		t.Fatal("expected clicking outside dropdown popup to close it")
	}

	// SetFieldOptions preserves current selection if present, else clamps to index 0.
	fm.SetFieldOptions("harness", []string{"opencode", "claude"}, true)
	if fm.FieldValue("harness") != "claude" {
		t.Fatalf("expected SetFieldOptions to preserve claude, got %q", fm.FieldValue("harness"))
	}
	fm.SetFieldOptions("harness", []string{"pi", "agy"}, false)
	if fm.FieldValue("harness") != "pi" {
		t.Fatalf("expected SetFieldOptions to reset to index 0 (pi) when previous value removed, got %q", fm.FieldValue("harness"))
	}
}
