package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestComposerMultilineEditingSubmitAndNewlines(t *testing.T) {
	mc := NewMultilineComposer("prompt")

	// Type "hello", Shift+Enter newline, "world", Alt+Enter newline, Ctrl+J newline, "end"
	for _, r := range "hello" {
		mc.HandleKey(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	act := mc.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModShift))
	if act.Submitted || !act.Changed {
		t.Fatalf("Shift+Enter should insert newline, got %+v", act)
	}
	mc.Insert("world")
	mc.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModAlt))
	mc.HandleKey(tcell.NewEventKey(tcell.KeyCtrlJ, "", tcell.ModNone))
	mc.Insert("end")

	want := "hello\nworld\n\nend"
	if got := mc.FullText(); got != want {
		t.Fatalf("FullText = %q, want %q", got, want)
	}

	// Home/End/Up/Down navigation
	mc.MoveHome()
	mc.Insert(">")
	mc.MoveUp()
	mc.MoveUp()
	mc.MoveEnd()
	mc.Insert("!")
	if got := mc.FullText(); got != "hello\nworld!\n\n>end" {
		t.Fatalf("after navigation edits FullText = %q", got)
	}

	// Plain Enter submits, pushes history, and clears buffer.
	sub := mc.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if !sub.Submitted || sub.Text != "hello\nworld!\n\n>end" || !mc.Empty() {
		t.Fatalf("submit action = %+v empty=%v", sub, mc.Empty())
	}
	if hist := mc.History(); len(hist) != 1 || hist[0] != sub.Text {
		t.Fatalf("history = %#v", hist)
	}
}

func TestComposerCJKWrappingGraphemesAndIMEAnchor(t *testing.T) {
	th := theme.DarkTheme()
	mc := NewMultilineComposer("cjk")
	mc.Prompt = "> " // width 2
	mc.Focused = true
	mc.ShowScrollbar = false

	// Editor rect width 8 -> prompt 2 cols, text area 6 cols (x in [2..7]).
	// "你好世界" is 4 CJK chars = 8 cols:
	// Row 0: "你好世" (width 6, cols 0..5)
	// Row 1: "界" (width 2, cols 0..1), cursor at col 2 -> IME X = 2 + 2 = 4, Y = 1!
	mc.SetValue("你好世界")

	buf := render.NewBufferSurface(10, 4)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	mc.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 8, H: 4}, th)

	if got := buf.RowText(0); got != "> 你好世" {
		t.Fatalf("row 0 = %q, want %q", got, "> 你好世")
	}
	if got := buf.RowText(1); got != "  界" {
		t.Fatalf("row 1 = %q, want %q", got, "  界")
	}
	x, y, ok := c.IMEAnchor()
	if !ok || x != 4 || y != 1 {
		t.Fatalf("IMEAnchor = (%d, %d, %v), want (4, 1, true)", x, y, ok)
	}

	// Combining diacritic is deleted atomically as one grapheme cluster.
	mc.SetValue("cafe\u0301!")
	mc.MoveLeft() // before '!'
	mc.Backspace()
	if got := mc.FullText(); got != "caf!" {
		t.Fatalf("grapheme Backspace = %q, want %q", got, "caf!")
	}

	// Unfocused composer must not set IME anchor.
	buf2 := render.NewBufferSurface(10, 4)
	c2 := render.NewCanvas(buf2)
	mc.Focused = false
	mc.Render(c2, hm, layout.Rect{X: 0, Y: 0, W: 8, H: 4}, th)
	if _, _, ok := c2.IMEAnchor(); ok {
		t.Fatal("unfocused composer should not set IMEAnchor")
	}
}

func TestComposerPasteFoldingPreservesFullTextAndExpand(t *testing.T) {
	th := theme.DarkTheme()
	mc := NewMultilineComposer("paste")
	mc.Prompt = "> "

	// Small paste (6 lines) stays inline.
	small := "l1\nl2\nl3\nl4\nl5\nl6"
	mc.HandlePaste(small)
	if len(mc.Pastes()) != 0 || mc.DisplayText() != small {
		t.Fatalf("6-line paste should stay inline: pastes=%d disp=%q", len(mc.Pastes()), mc.DisplayText())
	}

	// Large paste (> 6 lines, e.g. 9 lines) folds into [Pasted 9 lines] pill.
	mc.Clear()
	mc.Insert("Fix:\n")
	large := strings.Join([]string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9"}, "\n")
	act := mc.HandlePaste(large)
	if !act.Handled || !act.Changed {
		t.Fatalf("large HandlePaste = %+v", act)
	}
	mc.Insert("\nthanks")

	if len(mc.Pastes()) != 1 || mc.Pastes()[0].Lines != 9 {
		t.Fatalf("expected 1 folded paste of 9 lines, got %+v", mc.Pastes())
	}
	if disp := mc.DisplayText(); !strings.Contains(disp, "[Pasted 9 lines]") {
		t.Fatalf("DisplayText = %q, expected [Pasted 9 lines]", disp)
	}

	// Render pill and click it via HitMap to expand.
	buf := render.NewBufferSurface(30, 8)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	mc.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 30, H: 8}, th)
	if !strings.Contains(buf.RowText(1), "[Pasted 9 lines]") {
		t.Fatalf("rendered row 1 = %q, expected pill", buf.RowText(1))
	}
	if !mc.HandleMouse(tcell.NewEventMouse(4, 1, tcell.ButtonPrimary, tcell.ModNone), hm) {
		t.Fatal("clicking paste pill should toggle expansion")
	}
	if !mc.Pastes()[0].Expanded {
		t.Fatal("expected paste pill to be expanded after click")
	}

	// Submit preserves full verbatim pasted text regardless of expand/collapse state.
	mc.TogglePaste(mc.Pastes()[0].ID) // collapse again
	submitted, ok := mc.Submit()
	wantFull := "Fix:\n" + large + "\nthanks"
	if !ok || submitted != wantFull {
		t.Fatalf("Submit full text mismatch:\ngot:  %q\nwant: %q", submitted, wantFull)
	}
}

func TestComposerHistoryAttachmentsAndTriggers(t *testing.T) {
	th := theme.DarkTheme()
	mc := NewMultilineComposer("hist")
	mc.PushHistory("first command")
	mc.PushHistory("second\nmultiline")

	mc.SetValue("unsent draft")
	// Up on first line recalls newest history.
	mc.MoveUp()
	if got := mc.FullText(); got != "second\nmultiline" {
		t.Fatalf("MoveUp history = %q", got)
	}
	// Cursor is on line 2 ("multiline"), so MoveUp moves to line 1 instead of jumping history.
	mc.MoveUp()
	if got := mc.FullText(); got != "second\nmultiline" {
		t.Fatalf("MoveUp inside multiline should stay in entry, got %q", got)
	}
	// Now on line 1: MoveUp recalls older history entry.
	mc.MoveUp()
	if got := mc.FullText(); got != "first command" {
		t.Fatalf("MoveUp from line 1 = %q, want %q", got, "first command")
	}
	// Down twice returns to saved draft.
	mc.MoveDown()
	mc.MoveDown()
	if got := mc.FullText(); got != "unsent draft" {
		t.Fatalf("MoveDown restore draft = %q, want %q", got, "unsent draft")
	}

	// Slash command trigger at index 0.
	mc.SetValue("/mod")
	tr, ok := mc.ActiveTrigger()
	if !ok || tr.Kind != '/' || tr.Query != "mod" || tr.StartRune != 0 {
		t.Fatalf("slash trigger = (%+v, %v)", tr, ok)
	}
	mc.ApplyTrigger("/model ")
	if got := mc.FullText(); got != "/model " {
		t.Fatalf("after ApplyTrigger = %q", got)
	}

	// @ file trigger after whitespace (and NOT mid-word like email).
	mc.SetValue("email user@host.com")
	if _, ok := mc.ActiveTrigger(); ok {
		t.Fatal("mid-word '@' must not trigger completion")
	}
	mc.SetValue("inspect @internal/ui/kit")
	tr, ok = mc.ActiveTrigger()
	if !ok || tr.Kind != '@' || tr.Query != "internal/ui/kit" {
		t.Fatalf("at trigger = (%+v, %v)", tr, ok)
	}
	if inline := mc.InlineAttachments(); len(inline) != 1 || inline[0] != "internal/ui/kit" {
		t.Fatalf("InlineAttachments = %#v", inline)
	}

	// Attachment pills render in top bar and click removes attachment.
	mc.AddAttachment("vlist.go")
	mc.AddAttachment("splitview.go")
	buf := render.NewBufferSurface(40, 4)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	mc.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 40, H: 4}, th)
	if !strings.Contains(buf.RowText(0), "@vlist.go") {
		t.Fatalf("attachment strip row 0 = %q", buf.RowText(0))
	}
	if !mc.HandleMouse(tcell.NewEventMouse(2, 0, tcell.ButtonPrimary, tcell.ModNone), hm) {
		t.Fatal("expected clicking attachment pill to remove it")
	}
	if len(mc.Attachments) != 1 || mc.Attachments[0] != "splitview.go" {
		t.Fatalf("Attachments after click = %#v", mc.Attachments)
	}
}

func TestComposerWordEditingAndAtomicPasteBackspace(t *testing.T) {
	mc := NewMultilineComposer("words")
	mc.SetValue("alpha beta gamma")
	mc.HandleKey(tcell.NewEventKey(tcell.KeyCtrlW, "", tcell.ModNone))
	if got := mc.FullText(); got != "alpha beta " {
		t.Fatalf("after Ctrl+W = %q", got)
	}
	mc.MoveWordLeft()
	mc.HandleKey(tcell.NewEventKey(tcell.KeyCtrlK, "", tcell.ModNone))
	if got := mc.FullText(); got != "alpha " {
		t.Fatalf("after Ctrl+K = %q", got)
	}
	mc.Insert("delta")
	mc.HandleKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModNone))
	if got := mc.FullText(); got != "" {
		t.Fatalf("after Ctrl+U = %q", got)
	}

	// Folded paste deleted atomically with a single Backspace, or expanded inline.
	large := "1\n2\n3\n4\n5\n6\n7"
	mc.Insert("pre ")
	mc.HandlePaste(large)
	if len(mc.Pastes()) != 1 {
		t.Fatalf("expected 1 folded paste, got %d", len(mc.Pastes()))
	}
	mc.Backspace()
	if got := mc.FullText(); got != "pre " || len(mc.Pastes()) != 0 {
		t.Fatalf("atomic pill backspace: full=%q pastes=%d", got, len(mc.Pastes()))
	}

	mc.HandlePaste(large)
	id := mc.Pastes()[0].ID
	if !mc.ExpandPasteInline(id) || len(mc.Pastes()) != 0 || mc.FullText() != "pre "+large {
		t.Fatalf("ExpandPasteInline failed: full=%q pastes=%d", mc.FullText(), len(mc.Pastes()))
	}

	// Nerd Font / Devicons / Codicons in BMP PUA (U+E600..U+EBFF) must pass through uncorrupted.
	mc.Clear()
	nerd := "go \uE626 icon \uEA80 ok"
	mc.Insert(nerd)
	if got := mc.FullText(); got != nerd {
		t.Fatalf("Nerd Font runes corrupted: got %q, want %q", got, nerd)
	}
	if got := mc.DisplayText(); got != nerd {
		t.Fatalf("Nerd Font DisplayText corrupted: got %q, want %q", got, nerd)
	}

	// MoveDown must advance past an expanded paste pill instead of getting stuck.
	mc.Clear()
	mc.Insert("top\n")
	mc.HandlePaste(large)
	mc.Insert("\nbottom")
	pid := mc.Pastes()[0].ID
	mc.TogglePaste(pid)
	mc.SetCursor(4) // positioned at the expanded paste sentinel
	if !mc.MoveDown() || mc.Cursor() <= 4 {
		t.Fatalf("MoveDown stuck before expanded paste pill: cursor=%d", mc.Cursor())
	}
}
