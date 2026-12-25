package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestContextMenuAnchorClampHoverKeyboardAndClick(t *testing.T) {
	th := theme.DarkTheme()
	buf := render.NewBufferSurface(80, 24)
	hm := render.NewHitMap()

	menu := NewContextMenu("ctx:test")
	menu.Open("Actions", 74, 23, true, []MenuItem{
		{Header: true, Label: "SPLIT"},
		{ID: "split_v", Label: "Split Right", Icon: "◫", Shortcut: "^B v", Tone: ToneSuccess},
		{Divider: true},
		{ID: "close", Label: "Close Pane", Icon: "×", Shortcut: "^B x", Tone: ToneError},
	})

	c := render.NewCanvas(buf)
	box := menu.Render(c, hm, th)
	if box.X+box.W > 80 || box.Y+box.H > 24 || box.X < 0 || box.Y < 0 {
		t.Fatalf("ContextMenu overflowed viewport: %+v", box)
	}
	if menu.Selected != 1 {
		t.Fatalf("expected initial selection to skip Header to index 1, got %d", menu.Selected)
	}

	// Keyboard down skips Divider to index 3, Enter confirms "close".
	act := menu.HandleKey(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if !act.Handled || menu.Selected != 3 {
		t.Fatalf("down should skip divider to index 3, got act=%+v sel=%d", act, menu.Selected)
	}
	act = menu.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !act.Confirmed || act.Item.ID != "close" {
		t.Fatalf("Enter should confirm close, got %+v", act)
	}

	// Mouse hover over index 1 updates Hovered/Selected, click confirms "split_v".
	var item1 layout.Rect
	for _, tgt := range hm.Targets() {
		if tgt.ID == "ctx:test:item:split_v" {
			item1 = tgt.Rect
			break
		}
	}
	if item1.W == 0 {
		t.Fatal("expected hit target for split_v")
	}
	hoverAct := menu.HandleMouse(tcell.NewEventMouse(item1.X+1, item1.Y, tcell.ButtonNone, tcell.ModNone), hm)
	if !hoverAct.Handled || menu.Hovered != 1 || menu.Selected != 1 {
		t.Fatalf("expected mouse hover to highlight split_v, got act=%+v hovered=%d sel=%d", hoverAct, menu.Hovered, menu.Selected)
	}
	clickAct := menu.HandleMouse(tcell.NewEventMouse(item1.X+1, item1.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !clickAct.Confirmed || clickAct.Item.ID != "split_v" {
		t.Fatalf("expected mouse click to confirm split_v, got %+v", clickAct)
	}

	// Clicking outside cancels menu.
	cancelAct := menu.HandleMouse(tcell.NewEventMouse(0, 0, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !cancelAct.Canceled {
		t.Fatalf("expected backdrop click to cancel menu, got %+v", cancelAct)
	}
}

func TestTabBarNewButtonHoverAndStatusBarMinGap(t *testing.T) {
	th := theme.DarkTheme()
	buf := render.NewBufferSurface(60, 4)
	hm := render.NewHitMap()
	c := render.NewCanvas(buf)

	tb := NewTabBar("top:tabs")
	tb.ShowNewButton = true
	tb.NewButtonID = "top:tabs:new"
	tb.HoverID = "top:tabs:new"
	tb.Items = []TabItem{
		{ID: "t1", Title: "1:Code", Closable: true},
		{ID: "t2", Title: "2:Term", Closable: true},
	}
	tb.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 60, H: 1}, th)

	var plusRect layout.Rect
	for _, tgt := range hm.Targets() {
		if tgt.ID == "top:tabs:new" {
			plusRect = tgt.Rect
			break
		}
	}
	if plusRect.W == 0 {
		t.Fatal("expected '+' new-tab button hit target")
	}
	res := tb.HandleMouse(tcell.NewEventMouse(plusRect.X+1, plusRect.Y, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !res.Handled || !res.NewTab {
		t.Fatalf("expected '+' click to report NewTab=true, got %+v", res)
	}

	// StatusBar enforces breathing gap between Left and Right segments (no collision).
	sb := &StatusBar{
		ID:      "sb",
		MinGap:  2,
		HoverID: "sb:help",
		Left: []StatusSegment{
			{Text: "Enter Send  Shift+Enter Newline  Ctrl+C Clear  PgUp/Dn Scroll  Esc Browse"},
		},
		Right: []StatusSegment{
			{ID: "sb:help", Text: "^B ? Help", Interactive: true},
		},
	}
	sb.Render(c, hm, layout.Rect{X: 0, Y: 2, W: 50, H: 1}, th)
	row := buf.RowText(2)
	if !strings.Contains(row, "^B ? Help") {
		t.Fatalf("expected right segment preserved, got %q", row)
	}
	idx := strings.Index(row, "^B ? Help")
	if idx < 2 || row[idx-2:idx] != "  " {
		t.Fatalf("expected >=2 spaces gap before right segment, got %q", row)
	}
}

func TestTransparentModalPreservesCanvasBackdrop(t *testing.T) {
	th := theme.DarkTheme()
	buf := render.NewBufferSurface(60, 20)
	c := render.NewCanvas(buf)
	c.DrawText(0, 0, 20, "UNDERLYING-CONTENT", th.BaseStyle())

	hm := render.NewHitMap()
	mod := NewModal("m1", "Demo")
	mod.Render(c, hm, th, nil)

	if !strings.Contains(buf.RowText(0), "UNDERLYING-CONTENT") {
		t.Fatalf("transparent modal should not wipe underlying screen outside its box, row0=%q", buf.RowText(0))
	}
	cell, _ := buf.CellAt(0, 0)
	if cell.Style.GetBackground() != tcell.ColorDefault {
		t.Fatalf("expected transparent native background outside modal, got %v", cell.Style.GetBackground())
	}
}

func TestContextMenuMouseWheelScrollPersistsAcrossRender(t *testing.T) {
	th := theme.DarkTheme()
	cm := NewContextMenu("m-wheel")
	cm.MaxHeight = 6
	items := make([]MenuItem, 12)
	for i := range items {
		items[i] = MenuItem{ID: "i", Label: "Item"}
	}
	cm.Open("Menu", 2, 2, false, items)

	buf := render.NewBufferSurface(40, 20)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	box := cm.Render(c, hm, th)

	ev := tcell.NewEventMouse(box.X+2, box.Y+2, tcell.WheelDown, tcell.ModNone)
	cm.HandleMouse(ev, hm)
	if cm.Scroll == 0 {
		t.Fatal("expected WheelDown to advance ContextMenu.Scroll")
	}
	scrolled := cm.Scroll
	cm.Render(c, hm, th)
	if cm.Scroll != scrolled {
		t.Fatalf("Render() snapped ContextMenu.Scroll back from %d to %d", scrolled, cm.Scroll)
	}
}
