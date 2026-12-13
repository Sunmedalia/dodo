package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/core"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

func TestTerminalCopyModeSearchQuickHintAndOSC8Link(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 110, 32)
	ws := app.mgr.ActiveWorkspace()
	// Create a real file in workspace root so Quick-Hint validates and jumps to it.
	srcPath := filepath.Join(ws.Root, "pkg", "worker.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, []byte("package pkg\n\nfunc run() {\n\t// line 4 target\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := app.mgr.FocusKind(core.PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	sess, err := terminal.StartBackendWithOptions(&dummyTermBackend{closed: make(chan struct{})}, terminal.StartOptions{
		Dir:    ws.Root,
		Width:  80,
		Height: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	tab.VTMu.Lock()
	tab.Session = sess
	sess.Feed([]byte(
		"alpha beta gamma\r\n" +
			"error at pkg/worker.go:4:2 failed\r\n" +
			"see \x1b]8;id=hl1;https://dodo.dev/docs\x1b\\DodoDocs\x1b]8;;\x1b\\ now\r\n",
	))
	tab.VTMu.Unlock()

	app.SyncFocusWithActivePane()
	app.Draw()

	// 1. Verify OSC 8 hyperlink style forwarded to rendered tcell screen cells.
	foundOSC8 := false
	w, h := scr.Size()
	for y := 0; y < h && !foundOSC8; y++ {
		for x := 0; x < w; x++ {
			_, st, _ := scr.Get(x, y)
			if id, u := st.GetUrl(); u == "https://dodo.dev/docs" && id == "hl1" {
				foundOSC8 = true
				break
			}
		}
	}
	if !foundOSC8 {
		t.Fatal("expected OSC 8 hyperlink URL and UrlId forwarded to tcell screen cell")
	}

	// 2. Enter Copy Mode, move to row 0, select line with 'V', copy with 'y'.
	app.enterTerminalCopyMode(false, false, false)
	v := app.termView(p.ID)
	if v.mode != termModeCopy {
		t.Fatalf("expected termModeCopy, got %v", v.mode)
	}
	// gg -> top row
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if v.cursorAbsRow != 0 {
		t.Fatalf("expected gg to jump to row 0, got %d", v.cursorAbsRow)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "V", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if v.mode != termModeLive {
		t.Fatalf("expected y to copy and exit Copy Mode back to live")
	}
	if got, _ := app.clip.Read(); got != "alpha beta gamma" {
		t.Fatalf("expected copied line 'alpha beta gamma', got %q", got)
	}

	// 3. Regex search scrollback with / -> matches "worker\\.go" on row 1.
	app.enterTerminalCopyMode(true, false, false)
	for _, r := range "worker\\.go" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if v.mode != termModeCopy || len(v.matches) != 1 || v.cursorAbsRow != 1 {
		t.Fatalf("expected 1 regex match on row 1, got mode=%v matches=%+v row=%d", v.mode, v.matches, v.cursorAbsRow)
	}
	v.exitToLive(tab)

	// 4. Quick-Hint extracts BOTH the OSC 8 URL and verified pkg/worker.go:4, and jumps to line 4 in Files pane!
	app.enterTerminalCopyMode(false, false, true)
	if v.mode != termModeHint || len(v.hints) < 2 {
		t.Fatalf("expected >=2 Quick-Hints (URL + file:line), got mode=%v hints=%+v", v.mode, v.hints)
	}
	var fileLabel string
	for _, h := range v.hints {
		if h.kind == termHintFile && strings.HasSuffix(h.target, filepath.Join("pkg", "worker.go")) && h.line == 4 {
			fileLabel = h.label
			break
		}
	}
	if fileLabel == "" {
		t.Fatalf("expected file hint for pkg/worker.go:4, got %+v", v.hints)
	}
	for _, r := range fileLabel {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if app.focus != FocusFiles {
		t.Fatalf("expected Quick-Hint file jump to focus Files pane, got %v", app.focus)
	}
	fp := ws.ActivePane()
	fv := app.filesView(fp.ID)
	if fv.codeLine != 3 { // 0-based line 3 == line 4
		t.Fatalf("expected Files pane jumped to 0-based line 3 (line 4), got %d", fv.codeLine)
	}
}
