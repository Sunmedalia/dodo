package kit

import (
	"strings"
	"testing"
	"time"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestModalOverlayBackdropHitTargetsAndDismiss(t *testing.T) {
	th := theme.DarkTheme()
	m := NewModal("confirm", "Confirm Action")
	m.Subtitle = "v1"
	m.Width = 40
	m.Height = 10
	m.FooterHints = []KeyHint{
		{Key: "Enter", Label: "Confirm"},
		{Key: "Esc", Label: "Cancel"},
	}

	buf := render.NewBufferSurface(80, 24)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()

	bodyRect := m.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, r layout.Rect) {
		body.DrawText(r.X, r.Y, r.W, "Modal Body Content", th.ElevatedStyle())
	})
	if bodyRect.W != 38 || bodyRect.H != 6 {
		t.Fatalf("bodyRect = %+v, want 38x6 (inner 38x8 minus 2 footer rows)", bodyRect)
	}

	box := m.LastBoxRect()
	if box != (layout.Rect{X: 20, Y: 7, W: 40, H: 10}) {
		t.Fatalf("centered box = %+v, want {20 7 40 10}", box)
	}
	if !strings.Contains(buf.RowText(7), "Confirm Action") {
		t.Fatalf("modal header row = %q", buf.RowText(7))
	}
	if !strings.Contains(buf.RowText(15), "Cancel") {
		t.Fatalf("modal footer row = %q", buf.RowText(15))
	}

	// HitMap Z-order: outside modal hits HitBackdrop; inside hits HitModal.
	outside, ok := hm.Hit(2, 2)
	if !ok || outside.Kind != render.HitBackdrop {
		t.Fatalf("outside hit = (%+v, %v), want HitBackdrop", outside, ok)
	}
	inside, ok := hm.Hit(30, 10)
	if !ok || inside.Kind != render.HitModal {
		t.Fatalf("inside hit = (%+v, %v), want HitModal", inside, ok)
	}

	// Backdrop click dismisses; inside click does NOT dismiss; Esc dismisses.
	if m.HandleMouse(tcell.NewEventMouse(30, 10, tcell.ButtonPrimary, tcell.ModNone), hm) {
		t.Fatal("click inside modal must not dismiss modal")
	}
	if !m.HandleMouse(tcell.NewEventMouse(2, 2, tcell.ButtonPrimary, tcell.ModNone), hm) {
		t.Fatal("click on backdrop should dismiss modal")
	}
	if !m.HandleKey(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone)) {
		t.Fatal("Esc should dismiss modal")
	}
}

func TestFuzzyPickerFilteringHighlightKeyboardAndMouse(t *testing.T) {
	th := theme.DarkTheme()
	picker := NewFuzzyPicker("cmd", "Command Palette")
	picker.SetItems([]PickerItem{
		{ID: "theme", Title: "Switch Theme", Category: "UI", CategoryTone: ToneInfo, Shortcut: "Ctrl+T"},
		{ID: "split-h", Title: "Split Pane Right", Category: "PANE", CategoryTone: ToneAccent, Shortcut: "Ctrl+B %"},
		{ID: "files", Title: "Open File Finder", Category: "NAV", CategoryTone: ToneSuccess, Shortcut: "Ctrl+P"},
		{ID: "quit", Title: "Quit Workbench", Category: "APP", CategoryTone: ToneWarning, Shortcut: "Ctrl+Q"},
	})

	// Type "spr" -> fuzzy matches "Split Pane Right" at top!
	for _, r := range "spr" {
		act := picker.HandleKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
		if !act.Handled || !act.Changed {
			t.Fatalf("typing %q action = %+v", string(r), act)
		}
	}
	matches := picker.Filtered()
	if len(matches) == 0 || matches[0].Item.ID != "split-h" {
		t.Fatalf("filtered matches = %+v, want split-h first", matches)
	}
	if len(matches[0].TitleIndices) != 3 {
		t.Fatalf("expected 3 matched highlight indices, got %v", matches[0].TitleIndices)
	}

	// Render inside Modal and verify IME anchor, badge, shortcut, and highlighted match runes.
	buf := render.NewBufferSurface(80, 22)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	body := picker.RenderModal(c, hm, th)

	imeX, imeY, imeOK := c.IMEAnchor()
	if !imeOK || imeY != body.Y || imeX <= body.X {
		t.Fatalf("picker IMEAnchor = (%d,%d,%v), body=%+v", imeX, imeY, imeOK, body)
	}
	firstRowY := body.Y + 2
	rowStr := buf.RowText(firstRowY)
	if !strings.Contains(rowStr, "PANE") || !strings.Contains(rowStr, "Split Pane Right") || !strings.Contains(rowStr, "Ctrl+B %") {
		t.Fatalf("picker row = %q", rowStr)
	}

	// Verify matched character ('S') has underline + accent highlight style.
	sCol := strings.Index(buf.RawRowText(firstRowY), "Split")
	if sCol < 0 {
		t.Fatalf("could not locate Split in %q", buf.RawRowText(firstRowY))
	}
	// Note RawRowText has UTF-8 prefix '▎' (3 bytes, 1 cell); scan cells directly for 'S'.
	foundHighlight := false
	for x := body.X; x < body.X+body.W; x++ {
		cell, _ := buf.CellAt(x, firstRowY)
		if cell.Main == 'S' && cell.Style.GetForeground() == th.Accent && cell.Style.HasBold() {
			foundHighlight = true
			break
		}
	}
	if !foundHighlight {
		t.Fatalf("expected bold accent match highlight on 'S' in row %q", rowStr)
	}

	// Mouse click on first filtered row confirms selection.
	clickAct := picker.HandleMouse(tcell.NewEventMouse(body.X+5, firstRowY, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !clickAct.Confirmed || clickAct.Item.ID != "split-h" {
		t.Fatalf("click confirm = %+v, want split-h", clickAct)
	}

	// Clear query, navigate down to item 1, press Enter to confirm.
	picker.Reset()
	picker.HandleKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	enterAct := picker.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !enterAct.Confirmed || enterAct.Item.ID != "split-h" {
		t.Fatalf("enter confirm = %+v, want split-h", enterAct)
	}

	// Esc cancels.
	escAct := picker.HandleKey(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if !escAct.Canceled {
		t.Fatalf("Esc action = %+v, want Canceled", escAct)
	}

	// Backdrop click cancels modal picker.
	backAct := picker.HandleMouse(tcell.NewEventMouse(0, 0, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !backAct.Canceled {
		t.Fatalf("backdrop click action = %+v, want Canceled", backAct)
	}

	// IsPath mode prioritizes basename matches for file pickers.
	fp := NewFuzzyPicker("files", "Open File")
	fp.IsPath = true
	fp.SetItems([]PickerItem{
		{ID: "a", Title: "internal/vlist_helpers/notes.txt"},
		{ID: "b", Title: "internal/ui/kit/vlist.go"},
	})
	fp.SetQuery("vlist")
	if got := fp.Filtered(); len(got) != 2 || got[0].Item.ID != "b" {
		t.Fatalf("IsPath basename ranking = %+v, want 'b' first", got)
	}
}

func TestChromeTabBarStatusBarAndToastStack(t *testing.T) {
	th := theme.DarkTheme()
	buf := render.NewBufferSurface(70, 12)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()

	// TabBar
	tb := NewTabBar("main-tabs")
	tb.Items = []TabItem{
		{ID: "t1", Title: "Agent", Badge: "2", BadgeTone: ToneAccent, Closable: true},
		{ID: "t2", Title: "Diff", Dirty: true, Closable: true},
	}
	tb.ActiveIndex = 0
	tb.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 70, H: 1}, th)

	tabRow := buf.RowText(0)
	if !strings.Contains(tabRow, "Agent") || !strings.Contains(tabRow, "● Diff") {
		t.Fatalf("tabRow = %q", tabRow)
	}
	// Click second tab selects index 1.
	diffX := -1
	closeX := -1
	for x := 0; x < 70; x++ {
		cell, _ := buf.CellAt(x, 0)
		if cell.Main == 'D' && diffX < 0 {
			diffX = x
		}
		if cell.Main == '×' && closeX < 0 {
			closeX = x
		}
	}
	res := tb.HandleMouse(tcell.NewEventMouse(diffX, 0, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !res.Handled || res.Index != 1 || res.Close || tb.ActiveIndex != 1 {
		t.Fatalf("tab select click = %+v active=%d", res, tb.ActiveIndex)
	}
	closeRes := tb.HandleMouse(tcell.NewEventMouse(closeX, 0, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !closeRes.Handled || !closeRes.Close || closeRes.Index != 0 {
		t.Fatalf("tab close click = %+v", closeRes)
	}

	// StatusBar with PrefixActive + Left/Center/Right + Interactive HitStatusPill.
	sb := &StatusBar{
		ID:           "status",
		PrefixActive: true,
		PrefixLabel:  "CTRL+B",
		Left:         []StatusSegment{{ID: "ws", Badge: "WS", Text: "dodo", Tone: ToneInfo, Interactive: true}},
		Center:       []StatusSegment{{ID: "mode", Text: "NORMAL"}},
		Right:        []StatusSegment{{ID: "conn", Badge: "LIVE", Tone: ToneSuccess, Interactive: true}},
	}
	sb.Render(c, hm, layout.Rect{X: 0, Y: 11, W: 70, H: 1}, th)
	stRow := buf.RowText(11)
	if !strings.Contains(stRow, "CTRL+B") || !strings.Contains(stRow, "dodo") || !strings.Contains(stRow, "LIVE") {
		t.Fatalf("status row = %q", stRow)
	}
	pillHit, ok := hm.Hit(68, 11)
	if !ok || pillHit.Kind != render.HitStatusPill || pillHit.ID != "conn" {
		t.Fatalf("status pill hit = (%+v, %v), want conn HitStatusPill", pillHit, ok)
	}

	// ToastStack auto-expiry and click-to-dismiss.
	ts := NewToastStack("toasts")
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	id1 := ts.Push(ToastInfo, "Sync", "Connected", t0, 2*time.Second)
	id2 := ts.Push(ToastError, "Build", "Failed", t0, 5*time.Second)
	if rem, ok := ts.NextExpiry(t0.Add(500 * time.Millisecond)); !ok || rem != 1500*time.Millisecond {
		t.Fatalf("NextExpiry = (%v, %v), want 1.5s", rem, ok)
	}
	ts.Render(c, hm, layout.Rect{X: 0, Y: 1, W: 70, H: 10}, th, t0.Add(1*time.Second))
	if len(ts.Active(t0.Add(1*time.Second))) != 2 {
		t.Fatal("expected 2 active toasts at t+1s")
	}
	// Click first toast card (top-right inside bounds) dismisses id1.
	if !ts.HandleMouse(tcell.NewEventMouse(60, 3, tcell.ButtonPrimary, tcell.ModNone), hm) {
		t.Fatal("expected clicking toast card to dismiss it")
	}
	active := ts.Active(t0.Add(1 * time.Second))
	if len(active) != 1 || active[0].ID != id2 || id1 == id2 {
		t.Fatalf("active after click dismiss = %+v", active)
	}
	// At t+6s, id2 auto-expires.
	if rem := ts.Prune(t0.Add(6 * time.Second)); rem != 1 || len(ts.Active(t0.Add(6*time.Second))) != 0 {
		t.Fatalf("expected id2 to expire at t+6s, removed=%d", rem)
	}
}
