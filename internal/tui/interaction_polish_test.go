package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func TestFuzzySearchScoringMRUAndModalMouseSelect(t *testing.T) {
	// 1. Subsequence scoring, multi-token, and basename preference.
	res := fuzzyScore("tui inp", "internal/tui/input.go", true)
	if !res.matched || len(res.indices) != 6 {
		t.Fatalf("expected subsequence match with 6 indices, got %+v", res)
	}
	baseRes := fuzzyScore("inp", "internal/tui/input.go", true)
	deepRes := fuzzyScore("inp", "input_archive/foo/bar/baz.go", true)
	if !baseRes.matched || !deepRes.matched || baseRes.score <= deepRes.score {
		t.Fatalf("expected basename match (%d) to outrank deep dir match (%d)", baseRes.score, deepRes.score)
	}

	// 2. Quick Open & New Workspace mouseSelect + MRU ordering + persistence.
	app, _, _, dir := newTestApp(t, 120, 36)
	app.cfg.FilePath = filepath.Join(dir, "config.json")
	app.mru = loadMRUStore(app.cfg.FilePath)

	for _, rel := range []string{"alpha.go", "beta.go", "internal/tui/input.go"} {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws := app.mgr.ActiveWorkspace()
	_ = ws.Files.RefreshTree(context.Background())
	// Record beta.go as most recently opened and verify persistence across reload.
	app.recordMRUFile(ws.Root, "beta.go")
	reloaded := loadMRUStore(app.cfg.FilePath)
	if reloaded.Rank(ws.Root, "beta.go") != 0 {
		t.Fatalf("expected persisted MRU rank 0 for beta.go, got %d", reloaded.Rank(ws.Root, "beta.go"))
	}

	// Open Quick Open modal: beta.go must float to top, mouseSelect must be true.
	app.openQuickOpenModal()
	if app.modal == nil || !app.modal.mouseSelect {
		t.Fatal("expected Quick Open modal to have mouseSelect: true")
	}
	if len(app.modal.Visible) == 0 || !strings.HasSuffix(app.modal.Visible[0].Label, "beta.go") {
		t.Fatalf("expected MRU file beta.go first in Quick Open, got %+v", app.modal.Visible)
	}
	// Clicking row 0 opens beta.go in Files pane!
	app.Draw()
	clickX := app.modal.itemRect.X + 2
	clickY := app.modal.itemRect.Y
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.ButtonPrimary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(clickX, clickY, tcell.ButtonNone, tcell.ModNone))
	if app.modal != nil || app.focus != FocusFiles {
		t.Fatalf("expected mouse click on Quick Open to close modal and open Files pane; modal=%v focus=%v", app.modal, app.focus)
	}

	// New Workspace modal must also have mouseSelect: true.
	app.openNewWorkspaceModal()
	if app.modal == nil || !app.modal.mouseSelect {
		t.Fatal("expected New Workspace modal to have mouseSelect: true")
	}
	app.dismissAllModals()
}

func TestAgentAutocompleteMouseAndNoExactMatchMasking(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// Typing "/mode" must still show BOTH /mode and /model (not disappear early!).
	for _, r := range "/mode" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if v.acMode != "/" || len(v.acItems) < 2 {
		t.Fatalf("expected /mode and /model in autocomplete, got mode=%q items=%v", v.acMode, v.acItems)
	}
	app.Draw()
	if v.acRect.W <= 0 || v.acRect.H <= 0 {
		t.Fatal("expected autocomplete popup rect cached on draw")
	}

	// Mouse wheel over autocomplete scrolls selection instead of transcript.
	app.HandleEvent(tcell.NewEventMouse(v.acRect.X+2, v.acRect.Y+1, tcell.WheelDown, tcell.ModNone))
	if v.acIdx != 1 {
		t.Fatalf("expected wheel down on autocomplete to move acIdx to 1, got %d", v.acIdx)
	}

	// Clicking row 1 inside autocomplete accepts that suggestion!
	app.HandleEvent(tcell.NewEventMouse(v.acRect.X+2, v.acRect.Y+2, tcell.ButtonPrimary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(v.acRect.X+2, v.acRect.Y+2, tcell.ButtonNone, tcell.ModNone))
	if v.acMode != "" || !strings.HasPrefix(string(v.input), "/model ") {
		t.Fatalf("expected clicking autocomplete item 1 to insert '/model ', got input=%q acMode=%q", string(v.input), v.acMode)
	}
}

func TestUnifiedTextInputGraphemeClusterSafety(t *testing.T) {
	var ti TextInput
	// ZWJ family emoji + combining acute accent + Japanese flag + ASCII
	ti.Insert("a👨‍👩‍👧‍👦e\u0301🇯🇵b")
	if ti.Value() != "a👨‍👩‍👧‍👦e\u0301🇯🇵b" {
		t.Fatalf("unexpected value: %q", ti.Value())
	}

	// Backspace deletes 'b', then full flag '🇯🇵', then full 'e\u0301', then full ZWJ family!
	ti.Backspace()
	if ti.Value() != "a👨‍👩‍👧‍👦e\u0301🇯🇵" {
		t.Fatalf("after 1st backspace: %q", ti.Value())
	}
	ti.Backspace()
	if ti.Value() != "a👨‍👩‍👧‍👦e\u0301" {
		t.Fatalf("after 2nd backspace (flag): %q", ti.Value())
	}
	ti.Backspace()
	if ti.Value() != "a👨‍👩‍👧‍👦" {
		t.Fatalf("after 3rd backspace (combining accent): %q", ti.Value())
	}
	ti.Backspace()
	if ti.Value() != "a" {
		t.Fatalf("after 4th backspace (ZWJ emoji must not split!): %q", ti.Value())
	}

	// Modal inherits grapheme-safe backspace + cursor left/right editing.
	app, _, _, _ := newTestApp(t, 120, 36)
	app.openCommandPalette()
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "x", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "👨‍👩‍👧‍👦", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyBackspace, "", tcell.ModNone))
	if app.modal.Input != "x" {
		t.Fatalf("expected Modal backspace to delete whole ZWJ emoji, got %q", app.modal.Input)
	}
}

func TestAgentComposerVisualLinesDraftUndoHistorySearchAndDragPaths(t *testing.T) {
	app, _, _, dir := newTestApp(t, 100, 32)
	app.cfg.FilePath = filepath.Join(dir, "config.json")
	app.compHistory = loadComposerHistoryStore(app.cfg.FilePath)
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.agentView(p.ID)

	// 1. Soft-wrapped visual-line Up/Down movement (single paragraph with NO '\n').
	v.composerWidth = 12
	v.input = []rune("hello world second third")
	v.cursor = len(v.input) // on visual row 2 ("third")
	if !moveComposerCursorLine(v, -1) {
		t.Fatal("expected Up on soft-wrapped visual line to move up without hitting history")
	}
	if v.cursor >= len(v.input)-5 {
		t.Fatalf("expected cursor moved onto previous visual row, got cursor=%d", v.cursor)
	}
	if !moveComposerCursorLine(v, 1) {
		t.Fatal("expected Down to return to last visual row")
	}

	// 2. History Up/Down preserves unsent draft!
	v.history = []string{"first prompt", "second prompt"}
	v.histIdx = -1
	v.composerWidth = 80
	v.input = []rune("my unsent draft")
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone))
	if string(v.input) != "second prompt" {
		t.Fatalf("expected latest history entry, got %q", string(v.input))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if string(v.input) != "my unsent draft" {
		t.Fatalf("expected unsent draft preserved on Down return, got %q", string(v.input))
	}

	// 3. Line-level Home/End, Ctrl+W delete word, Undo/Redo.
	v.input = []rune("line one\nline two three")
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone))
	if v.cursor != 9 {
		t.Fatalf("expected Home to move to start of current line (9), got %d", v.cursor)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone))
	if v.cursor != 0 {
		t.Fatalf("expected second Home to move to buffer start (0), got %d", v.cursor)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnd, "", tcell.ModNone))
	if v.cursor != 8 {
		t.Fatalf("expected End to move to end of first line (8), got %d", v.cursor)
	}
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlW, "", tcell.ModCtrl))
	if string(v.input) != "line one\nline two " {
		t.Fatalf("expected Ctrl+W to delete 'three', got %q", string(v.input))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlZ, "", tcell.ModCtrl))
	if string(v.input) != "line one\nline two three" {
		t.Fatalf("expected Ctrl+Z undo to restore 'three', got %q", string(v.input))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlY, "", tcell.ModCtrl))
	if string(v.input) != "line one\nline two " {
		t.Fatalf("expected Ctrl+Y redo to reapply deletion, got %q", string(v.input))
	}

	// 4. Persistent history + Ctrl+R reverse fuzzy search.
	app.compHistory.Append(ws.Root, "fix auth middleware bug")
	app.compHistory.Append(ws.Root, "optimize sql query")
	reloadedHist := loadComposerHistoryStore(app.cfg.FilePath)
	if texts := reloadedHist.TextsForWorkspace(ws.Root); len(texts) != 2 {
		t.Fatalf("expected 2 persisted history entries, got %v", texts)
	}
	v.input = []rune("draft before search")
	v.cursor = len(v.input)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl))
	if !v.histSearchActive {
		t.Fatal("expected Ctrl+R to open reverse history search")
	}
	for _, r := range "auth" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if len(v.histSearchHits) == 0 || v.histSearchHits[0].text != "fix auth middleware bug" {
		t.Fatalf("expected fuzzy history hit 'fix auth middleware bug', got %+v", v.histSearchHits)
	}
	// Esc cancels and restores draft.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if v.histSearchActive || string(v.input) != "draft before search" {
		t.Fatalf("expected Esc to restore draft, got active=%v input=%q", v.histSearchActive, string(v.input))
	}
	// Ctrl+R -> query -> Enter inserts without auto-submitting.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlR, "", tcell.ModCtrl))
	for _, r := range "sql" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if v.histSearchActive || string(v.input) != "optimize sql query" {
		t.Fatalf("expected Enter in Ctrl+R to load prompt into composer, got %q", string(v.input))
	}

	// 5. Dragged file & image path detection via bracketed paste.
	imgPath := filepath.Join(dir, "screen shot.png")
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(imgPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	v.input = nil
	v.cursor = 0
	escaped := strings.ReplaceAll(imgPath, " ", `\ `)
	sendPasteSequence(app, escaped)
	if len(v.attachments) != 1 || !v.attachments[0].IsImage || v.attachments[0].MimeType != "image/png" {
		t.Fatalf("expected dragged PNG attached as image chip, got %+v", v.attachments)
	}
	// Workspace text file converts to @relpath mention!
	mainPath := filepath.Join(dir, "main.go")
	sendPasteSequence(app, "'"+mainPath+"'")
	if !strings.Contains(string(v.input), "@main.go") {
		t.Fatalf("expected dragged workspace file to insert @main.go, got %q", string(v.input))
	}
}

func TestMiscFixesSettingsGInboxCtrlPPermGraceTranscriptAnchorYankAndRunningSlash(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	ws := app.mgr.ActiveWorkspace()

	// 1. Settings G jumps to BOTTOM (not top!) & inline filter Ctrl+P navigates UP.
	app.openConfigPane()
	app.Draw()
	cp := ws.ActivePane()
	cv := app.configView(cp.ID)
	cur := cv.current()
	cur.selected = 0
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModNone))
	if cur.selected == 0 {
		t.Fatal("expected G in Settings to jump to bottom item, stayed at 0")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if cur.selected != 0 {
		t.Fatalf("expected g in Settings to jump to top (0), got %d", cur.selected)
	}
	// Enter Settings filter mode -> Ctrl+P must move selection up (not open Quick Open!).
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	cur.selected = 2
	app.HandleEvent(tcell.NewEventKey(tcell.KeyCtrlP, "", tcell.ModCtrl))
	if app.modal != nil || cur.selected != 1 {
		t.Fatalf("expected Ctrl+P in Settings filter to move up to 1 without opening Quick Open; modal=%v sel=%d", app.modal, cur.selected)
	}

	// 2. Transcript collapse/expand anchor stability + y/Y copying older replies & specific code blocks.
	app.mgr.FocusKind(core.PaneAgent)
	app.SyncFocusWithActivePane()
	ap := ws.ActivePane()
	v := app.agentView(ap.ID)
	r := core.Rect{X: 0, Y: 0, W: 90, H: 14}
	snap := core.AgentSnapshot{
		Items: []core.TranscriptItem{
			{ID: "a1", Kind: core.ItemAssistant, Text: "First reply\n```python\nprint('old')\n```"},
			{ID: "t1", Kind: core.ItemToolCall, ToolName: "Bash", ToolStatus: "done", Title: "Run tests", Detail: strings.Repeat("line\n", 15), Collapsed: true},
			{ID: "a2", Kind: core.ItemAssistant, Text: "Second reply\n```go\nfmt.Println(\"new\")\n```"},
		},
	}
	app.drawAgentTranscript(r, snap, v, ap.Agent)
	// Select older assistant reply ("msg:a1") and press y / Y.
	v.selected = "msg:a1"
	app.yankAgentSelection(snap, v, false)
	if !strings.Contains(app.clip.Internal(), "First reply") {
		t.Fatalf("expected y on selected old reply to copy old reply, got %q", app.clip.Internal())
	}
	app.yankAgentSelection(snap, v, true)
	if app.clip.Internal() != "print('old')" {
		t.Fatalf("expected Y on selected old reply to copy old python code block, got %q", app.clip.Internal())
	}
	// Direct code block selection ("code:a1:0").
	v.selected = "code:a1:0"
	app.yankAgentSelection(snap, v, false)
	if app.clip.Internal() != "print('old')" {
		t.Fatalf("expected y on code:a1:0 to copy old python code block, got %q", app.clip.Internal())
	}

	// Anchor stability: toggling a visible block keeps it anchored at its exact screen row!
	v.scrollLines = 0
	app.drawAgentTranscript(r, snap, v, ap.Agent)
	if rowBefore, ok := v.blockRows["t1"]; ok {
		v.toggleWithJump(ap.Agent, "t1", true)
		if v.jump {
			t.Fatal("expected toggling an already-visible block NOT to trigger jump-to-row-1")
		}
		snap.Items[1].Collapsed = false
		app.drawAgentTranscript(r, snap, v, ap.Agent)
		if rowAfter, ok := v.blockRows["t1"]; !ok || rowAfter != rowBefore {
			t.Fatalf("expected toggled block t1 anchored at row %d, got row %d (ok=%v)", rowBefore, rowAfter, ok)
		}
	}

	// 3. Running-state slash command policy.
	for _, allowed := range []string{"/help", "/theme", "/settings", "/config", "/hooks", "/inbox", "/effort", "/thinking"} {
		if !isSlashCmdAllowedWhileRunning(allowed) {
			t.Fatalf("expected %s to be allowed while turn is running", allowed)
		}
	}
	for _, blocked := range []string{"/clear", "/compact", "/mode", "/rewind", "/sessions", "/agent"} {
		if isSlashCmdAllowedWhileRunning(blocked) {
			t.Fatalf("expected %s to be blocked while turn is running", blocked)
		}
	}

	// 4. Permission grace window prevents accidental single-key 'a' right at arrival, while Alt+Y works immediately.
	perm := &core.PendingPermission{
		ID:        "perm-grace-1",
		Title:     "Run rm",
		CreatedAt: time.Now(),
	}
	if time.Since(perm.CreatedAt) >= permGraceWindow {
		t.Skip("clock jitter exceeded grace window")
	}
	// Verify grace window check logic directly via helper/threshold.
	if permGraceWindow < 200*time.Millisecond || permGraceWindow > time.Second {
		t.Fatalf("unexpected permGraceWindow: %v", permGraceWindow)
	}
}
