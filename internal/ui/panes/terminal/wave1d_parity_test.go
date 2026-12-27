package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestWave1DTerminalParityFeatures(t *testing.T) {
	// 1. Non-DEC double-click word & triple-click line selection copy.
	h := newTermHarness(40, 8)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   40,
			Height:  8,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "alpha beta_gamma delta"}}},
				// 2. SGR 8 conceal + RGB reverse-video low-contrast safety check.
				{Y: 1, Runs: []appport.TerminalRun{
					{Text: "vis "},
					{Text: "secret", Attrs: appport.TermAttrConceal},
				}},
				{Y: 2, Runs: []appport.TerminalRun{
					{
						Text:  "REV",
						FG:    appport.TermColorTrueColor | 0x222222,
						BG:    appport.TermColorTrueColor | 0x262626,
						Attrs: appport.TermAttrReverse,
					},
				}},
				// 3. OSC 8 LinkID grouping: two adjacent segments with same URL but different IDs.
				{Y: 3, Runs: []appport.TerminalRun{
					{Text: "one", URL: "https://ex.dev", LinkID: "id-a"},
					{Text: "two", URL: "https://ex.dev", LinkID: "id-b"},
				}},
			},
		},
	})
	h.draw()

	// Concealed text must blank glyph on transparent/default BG and collapse FG==BG when solid BG is set.
	if strings.Contains(h.surface.RowText(1), "secret") {
		t.Fatalf("expected SGR 8 conceal run blanked on default-bg surface, got %q", h.surface.RowText(1))
	}
	h.m.buf.applyFrame(appport.TerminalFrame{
		PaneUID: "pn_term_1",
		Full:    true,
		Width:   40,
		Height:  8,
		Rows: []appport.TerminalDirtyRow{
			{Y: 1, Runs: []appport.TerminalRun{{Text: "vis "}, {Text: "secret", FG: appport.TermColorTrueColor | 0xFF0000, BG: appport.TermColorTrueColor | 0x112233, Attrs: appport.TermAttrConceal}}},
		},
	}, h.ctx.Theme)
	rgbSurf := render.NewBufferSurface(40, 8)
	h.m.View(render.NewCanvas(rgbSurf), h.hits, h.ctx)
	concCell, _ := rgbSurf.CellAt(4, 1)
	if concCell.Style.GetForeground() != concCell.Style.GetBackground() {
		t.Fatalf("expected SGR 8 conceal cell with solid RGB BG to match FG and BG, got fg=%v bg=%v", concCell.Style.GetForeground(), concCell.Style.GetBackground())
	}
	// Restore main test frame for mouse/OSC8 checks below.
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   40,
			Height:  8,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "alpha beta_gamma delta"}}},
				{Y: 2, Runs: []appport.TerminalRun{
					{
						Text:  "REV",
						FG:    appport.TermColorTrueColor | 0x222222,
						BG:    appport.TermColorTrueColor | 0x262626,
						Attrs: appport.TermAttrReverse,
					},
				}},
				{Y: 3, Runs: []appport.TerminalRun{
					{Text: "one", URL: "https://ex.dev", LinkID: "id-a"},
					{Text: "two", URL: "https://ex.dev", LinkID: "id-b"},
				}},
			},
		},
	})
	h.draw()
	revCell, _ := h.surface.CellAt(0, 2)
	if revCell.Style.GetForeground() == revCell.Style.GetBackground() {
		t.Fatalf("expected low-contrast reverse video cell to differentiate FG and BG, got fg=%v bg=%v", revCell.Style.GetForeground(), revCell.Style.GetBackground())
	}

	// Double-click at col 8 ("beta_gamma").
	h.sendMouse(8, 0, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(8, 0, tcell.ButtonNone, tcell.ModNone)
	h.sendMouse(8, 0, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(8, 0, tcell.ButtonNone, tcell.ModNone)
	if len(h.copied) == 0 || h.copied[len(h.copied)-1] != "beta_gamma" {
		t.Fatalf("expected double-click to select word beta_gamma, copied=%v", h.copied)
	}
	// Triple-click copies full line.
	h.sendMouse(8, 0, tcell.ButtonPrimary, tcell.ModNone)
	h.sendMouse(8, 0, tcell.ButtonNone, tcell.ModNone)
	if got := h.copied[len(h.copied)-1]; got != "alpha beta_gamma delta" {
		t.Fatalf("expected triple-click to copy full line, got %q", got)
	}

	// Hovering OSC 8 link id-a underlines id-a without bleeding into id-b.
	h.ctx.HasHover = true
	h.ctx.HoverX = 1
	h.ctx.HoverY = 3
	h.draw()
	cA, _ := h.surface.CellAt(1, 3)
	cB, _ := h.surface.CellAt(4, 3)
	if cA.Style == cB.Style {
		t.Fatalf("expected LinkID grouping so hovering id-a styles id-a differently from id-b: %+v vs %+v", cA.Style, cB.Style)
	}
	h.ctx.HasHover = false

	// 4. CursorBlink + OSC 12 CursorColor propagation to Canvas.CursorBlink().
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   40,
			Height:  8,
			CursorX: 2,
			CursorY: 0,
			Modes: appport.TerminalModes{
				CursorShape: 2,
				CursorBlink: true,
				CursorColor: appport.TermColorTrueColor | 0xFF8800,
			},
			Rows: []appport.TerminalDirtyRow{{Y: 0, Runs: []appport.TerminalRun{{Text: "prompt"}}}},
		},
	})
	canvas := render.NewCanvas(h.surface)
	h.m.View(canvas, h.hits, h.ctx)
	if !canvas.CursorBlink() {
		t.Fatal("expected CursorBlink=true on Canvas")
	}

	// 5. ExternalTool indicator & single-tab notify badge cleared on key input.
	h.m.SyncPaneInfo(appport.PaneInfo{UID: "pn_term_1", ExternalAgent: "claude", ExternalTool: "Bash(go test)", ExternalState: "busy"})
	ind := h.m.StatusIndicator()
	if !strings.Contains(ind.Label, "Bash(go test)") {
		t.Fatalf("expected StatusIndicator label to include ExternalTool, got %+v", ind)
	}
	h.ctx.Focused = false
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:     "pn_term_1",
			Full:        true,
			Width:       40,
			Height:      8,
			NotifyTitle: "Build",
			NotifyBody:  "Finished",
		},
	})
	if h.m.Badge() == "" {
		t.Fatalf("expected single-tab notify badge on unfocused NotifyTitle/NotifyBody, got empty badge")
	}
	h.ctx.Focused = true
	h.sendKey(tcell.KeyRune, "x", tcell.ModNone)
	if h.m.Badge() != "" {
		t.Fatalf("expected key input to clear single-tab notify badge, got %q", h.m.Badge())
	}
}

func TestWave1DPagedScrollbackSearchPromptRowsQuickHintsAndExitErr(t *testing.T) {
	// 6. Paged scrollback search > 4096 rows & OSC 133 PromptRows jump.
	h := newTermHarness(50, 10)
	h.stream.scrollSBLen = 4500
	h.stream.scrollHeight = 10
	h.stream.scrollWidth = 50
	h.stream.scrollRows = make([]appport.TerminalDirtyRow, 4510)
	for i := range h.stream.scrollRows {
		txt := fmt.Sprintf("scroll row %d", i)
		if i == 15 {
			txt = "oldest-unique-needle-row15"
		}
		h.stream.scrollRows[i] = appport.TerminalDirtyRow{Y: i, Runs: []appport.TerminalRun{{Text: txt}}}
	}
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:       "pn_term_1",
			Full:          true,
			Width:         50,
			Height:        10,
			ScrollbackLen: 4500,
			CursorY:       8,
			Rows: []appport.TerminalDirtyRow{
				{Y: 1, Runs: []appport.TerminalRun{{Text: "plain header row without prompt char"}}},
				{Y: 5, Runs: []appport.TerminalRun{{Text: "second osc133 prompt row"}}},
				{Y: 8, Runs: []appport.TerminalRun{{Text: "cursor bottom"}}},
			},
		},
	})
	h.draw()

	// Enter CopyMode and seed PromptRows via scrollback page helper before '[' / ']' jump test.
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "copy_mode"})
	h.m.buf.applyScrollbackPage(appport.TerminalScrollbackPage{
		PaneUID:       "pn_term_1",
		Width:         50,
		Height:        10,
		ScrollbackLen: 4500,
		TotalRows:     4510,
		PromptRows:    []int{4501, 4505},
	}, h.ctx.Theme)

	h.sendKey(tcell.KeyRune, "[", tcell.ModNone)
	if h.m.copyRow != 4505 {
		t.Fatalf("expected '[' in CopyMode to jump to PromptRow 4505, got %d", h.m.copyRow)
	}
	h.sendKey(tcell.KeyRune, "[", tcell.ModNone)
	if h.m.copyRow != 4501 {
		t.Fatalf("expected second '[' in CopyMode to jump to PromptRow 4501, got %d", h.m.copyRow)
	}

	// Search for oldest-unique-needle-row15 triggers multi-chunk scrollback fetch (>4096).
	h.sendKey(tcell.KeyRune, "/", tcell.ModNone)
	for _, r := range "oldest-unique-needle-row15" {
		h.sendKey(tcell.KeyRune, string(r), tcell.ModNone)
	}
	h.sendKey(tcell.KeyEnter, "", tcell.ModNone)
	h.stream.mu.Lock()
	reqs := len(h.stream.scrollReqs)
	h.stream.mu.Unlock()
	if reqs < 2 {
		t.Fatalf("expected paged scrollback fetch across >4096 rows, got %d requests", reqs)
	}
	if h.m.copyRow != 15 {
		t.Fatalf("expected CopyMode search to find row 15 in early scrollback, got copyRow=%d", h.m.copyRow)
	}
	h.sendKey(tcell.KeyEsc, "", tcell.ModNone)

	// 7. Quick Hints resolve cwd/~/ paths and support Shift+<label> SendToAgent + URL copy.
	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(subDir, "foo.go")
	if err := os.WriteFile(targetFile, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var sentAgent []string
	var hostActs []pane.HostAction
	closed := false
	h.ctx.SendToAgent = func(txt string) { sentAgent = append(sentAgent, txt) }
	h.ctx.HostAction = func(a pane.HostAction) { hostActs = append(hostActs, a) }
	h.ctx.ClosePane = func() { closed = true }

	h.m.SyncPaneInfo(appport.PaneInfo{UID: "pn_term_1", CWD: tmpDir})
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID: "pn_term_1",
			Full:    true,
			Width:   50,
			Height:  10,
			Rows: []appport.TerminalDirtyRow{
				{Y: 0, Runs: []appport.TerminalRun{{Text: "err pkg/foo.go:12 and https://dodo.dev/doc"}}},
			},
		},
	})
	if got, isFile := h.m.resolveHintPath("pkg/foo.go"); !isFile || got != targetFile {
		t.Fatalf("expected cwd resolution to %q, got %q (isFile=%v)", targetFile, got, isFile)
	}
	home, _ := os.UserHomeDir()
	if got, _ := h.m.resolveHintPath("~/notes.md"); home != "" && !strings.HasPrefix(got, home) {
		t.Fatalf("expected ~/ resolution under home %q, got %q", home, got)
	}
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	if len(h.m.hints) < 2 {
		t.Fatalf("expected 2 quick hints (file + url), got %+v", h.m.hints)
	}
	h.sendKey(tcell.KeyRune, strings.ToUpper(h.m.hints[0].label), tcell.ModShift)
	if len(sentAgent) != 1 || sentAgent[0] != "@pkg/foo.go:L12" {
		t.Fatalf("expected Shift+label on file hint to SendToAgent @pkg/foo.go:L12, got %v", sentAgent)
	}
	h.send(pane.FocusActionMsg{PaneUID: "pn_term_1", Action: "quick_hints"})
	h.sendKey(tcell.KeyRune, strings.ToUpper(h.m.hints[1].label), tcell.ModShift)
	if len(h.copied) == 0 || h.copied[len(h.copied)-1] != "https://dodo.dev/doc" {
		t.Fatalf("expected Shift+label on URL hint to copy URL, got %v", h.copied)
	}

	// 8. ExitErr banner + [ERROR] badge + Hide button + Ctrl+D close exited pane.
	h.ctx.Width = 80
	h.surface.Resize(80, 10)
	h.send(store.TerminalFrameMsg{
		PaneUID: "pn_term_1",
		Frame: appport.TerminalFrame{
			PaneUID:  "pn_term_1",
			Full:     true,
			Width:    80,
			Height:   10,
			Exited:   true,
			ExitCode: 127,
			ExitErr:  "spawn: command not found",
		},
	})
	h.draw()
	if h.m.Badge() != "[ERROR]" {
		t.Fatalf("expected Badge()=[ERROR] on ExitErr frame, got %q", h.m.Badge())
	}
	if !strings.Contains(h.surface.String(), "spawn: command not found") {
		t.Fatalf("expected ExitErr banner text in rendered terminal:\n%s", h.surface.String())
	}
	var hideTarget render.HitTarget
	foundHide := false
	for _, ht := range h.hits.Targets() {
		if strings.HasSuffix(ht.ID, ":hide") {
			hideTarget = ht
			foundHide = true
			break
		}
	}
	if !foundHide {
		t.Fatalf("expected :hide button hit target on exited banner; hits=%+v", h.hits.Targets())
	}
	h.sendMouse(hideTarget.Rect.X+1, hideTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	if len(hostActs) == 0 || hostActs[len(hostActs)-1].Kind != "hide_pane" {
		t.Fatalf("expected Hide button to emit HostAction{Kind: hide_pane}, got %+v", hostActs)
	}
	h.sendKey(tcell.KeyCtrlD, "", tcell.ModCtrl)
	if !closed {
		t.Fatal("expected Ctrl+D on exited terminal to call ctx.ClosePane()")
	}
}
