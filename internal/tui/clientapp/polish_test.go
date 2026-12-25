package clientapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

func typeRunes(ctx context.Context, app *App, s string) {
	for _, r := range s {
		app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
}

func findStyledCellInRow(scr tcell.Screen, y int, want tcell.Style) (int, bool) {
	w, _ := scr.Size()
	for x := 0; x < w; x++ {
		_, st, _ := scr.Get(x, y)
		if st == want {
			return x, true
		}
	}
	return -1, false
}

func TestClientAppSearchAgentTerminalReview(t *testing.T) {
	ctx := context.Background()
	mock := newParityMockClient()
	mock.agentSnaps["pn_a1"] = appport.AgentTranscriptSnapshot{
		PaneUID: "pn_a1", Model: "gpt-5", Mode: "auto", State: "ready",
		Items: []appport.TranscriptItem{
			{ID: "u1", Kind: "user", Text: "Check Alpha pipeline"},
			{ID: "a1", Kind: "assistant", Text: "First alpha check passed.\nSecond ALPHA check ok."},
			{ID: "a2", Kind: "assistant", Text: "Unrelated line\nFinal Alpha summary"},
		},
	}
	mock.termLines = []string{
		"\x1b[32mPASS\x1b[0m unit_alpha",
		"info: waiting for build",
		"\x1b[33mPASS\x1b[0m integration_beta",
		"done",
	}
	mock.reviews[1] = []appport.ReviewFileSummary{
		{
			Path: "/repo/a.go", RelPath: "a.go", Status: "pending", Added: 2, Removed: 0, Revision: 1, ContentHash: "ha1",
			Hunks: []appport.ReviewHunk{
				{
					Index: 0, Status: "pending", Header: "@@ -1,2 +1,3 @@", Added: 1,
					Lines: []appport.ReviewDiffLine{
						{Kind: "context", OldLine: 1, NewLine: 1, Text: "package main"},
						{Kind: "add", NewLine: 2, Text: "const targetToken = \"one\""},
					},
				},
				{
					Index: 1, Status: "pending", Header: "@@ -10,2 +11,3 @@", Added: 1,
					Lines: []appport.ReviewDiffLine{
						{Kind: "add", NewLine: 12, Text: "return targetToken"},
					},
				},
			},
		},
		{
			Path: "/repo/b.go", RelPath: "b.go", Status: "pending", Added: 1, Removed: 0, Revision: 1, ContentHash: "hb1",
			Hunks: []appport.ReviewHunk{
				{
					Index: 0, Status: "pending", Header: "@@ -1,1 +1,2 @@", Added: 1,
					Lines: []appport.ReviewDiffLine{
						{Kind: "add", NewLine: 2, Text: "// TargetToken in second file"},
					},
				},
			},
		},
	}

	scr := newMockScreen(t, 120, 28)
	app := New(Options{ClientID: "search-tui", Client: mock.client(), Screen: scr})
	if err := app.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// 1. Agent view incremental search, Enter lock, n/N wrap, highlight, Esc clear.
	app.SetView(ViewAgent)
	app.Draw()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	if st := app.SearchState(); !st.Active || !st.Editing {
		t.Fatalf("expected active editing search after '/', got %+v", st)
	}
	typeRunes(ctx, app, "alpha")
	if st := app.SearchState(); len(st.Matches) != 4 || st.Current != 0 {
		t.Fatalf("expected 4 incremental Agent matches starting at 0, got %d (cur=%d)", len(st.Matches), st.Current)
	}
	app.Draw()
	dump := screenDump(scr)
	if !strings.Contains(dump, "[1/4]") || !strings.Contains(dump, "/alpha") {
		t.Fatalf("expected [1/4] counter and /alpha in search bar/header:\n%s", dump)
	}
	// Verify match highlight style actually painted on screen.
	th := app.Theme()
	foundHighlight := false
	for y := 3; y < 25; y++ {
		if _, ok := findStyledCellInRow(scr, y, th.SearchMatchCurrent); ok {
			foundHighlight = true
			break
		}
	}
	if !foundHighlight {
		t.Fatal("expected current search match highlight style in Agent view")
	}

	// Lock with Enter, jump n/N with wrap-around.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if st := app.SearchState(); !st.Locked || st.Editing {
		t.Fatalf("expected locked search after Enter, got %+v", st)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if vs := app.ViewState(); vs.SearchMatchIdx != 2 || vs.SearchMatchTotal != 4 {
		t.Fatalf("expected match [2/4] after 'n', got [%d/%d]", vs.SearchMatchIdx, vs.SearchMatchTotal)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "N", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "N", tcell.ModNone))
	if vs := app.ViewState(); vs.SearchMatchIdx != 4 {
		t.Fatalf("expected wrap to match 4 after 'N' from 1, got %d", vs.SearchMatchIdx)
	}
	app.Draw()
	if !strings.Contains(screenDump(scr), "[4/4]") {
		t.Fatalf("expected [4/4] rendered after wrap:\n%s", screenDump(scr))
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.SearchState().Active {
		t.Fatal("expected Esc to clear locked search")
	}

	// 2. Terminal view search with ANSI-stripped matching and highlight.
	app.mu.Lock()
	app.switchFocusedPaneLocked("pn_t2")
	app.mu.Unlock()
	app.SetView(ViewTerminal)
	if err := app.RefreshFocused(ctx); err != nil {
		t.Fatalf("RefreshFocused terminal: %v", err)
	}
	app.Draw()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	typeRunes(ctx, app, "pass")
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if st := app.SearchState(); len(st.Matches) != 2 || st.Matches[0].LineIdx != 0 || st.Matches[1].LineIdx != 2 {
		t.Fatalf("expected 2 ANSI-stripped terminal matches on lines 0 and 2, got %+v", st.Matches)
	}
	app.Draw()
	if !strings.Contains(screenDump(scr), "[1/2]") {
		t.Fatalf("expected [1/2] in terminal view:\n%s", screenDump(scr))
	}
	termHighlight := false
	for y := 4; y < 25; y++ {
		if _, ok := findStyledCellInRow(scr, y, th.SearchMatchCurrent); ok {
			termHighlight = true
			break
		}
	}
	if !termHighlight {
		t.Fatal("expected terminal search highlight cell on screen")
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if vs := app.ViewState(); vs.SearchMatchIdx != 2 || vs.TermSelectedLine != 2 {
		t.Fatalf("expected terminal jump to match 2 / line 2, got idx=%d line=%d", vs.SearchMatchIdx, vs.TermSelectedLine)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))

	// 3. Review view search spans hunks and files, then Esc restores hunk n/N navigation.
	app.SetView(ViewReview)
	app.Draw()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	typeRunes(ctx, app, "targettoken")
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if st := app.SearchState(); len(st.Matches) != 3 {
		t.Fatalf("expected 3 review matches across files/hunks, got %+v", st.Matches)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if vs := app.ViewState(); vs.SelectedReviewIdx != 0 || vs.SelectedHunkIdx != 1 || vs.SearchMatchIdx != 2 {
		t.Fatalf("expected review 'n' to jump to file 0 hunk 1 match 2, got %+v", vs)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if vs := app.ViewState(); vs.SelectedReviewIdx != 1 || vs.SelectedHunkIdx != 0 || vs.SearchMatchIdx != 3 {
		t.Fatalf("expected review 'n' to jump to file 1 hunk 0 match 3, got %+v", vs)
	}
	app.Draw()
	revHighlight := false
	for y := 4; y < 25; y++ {
		if _, ok := findStyledCellInRow(scr, y, th.SearchMatchCurrent); ok {
			revHighlight = true
			break
		}
	}
	if !revHighlight {
		t.Fatal("expected review search highlight cell on screen")
	}
	// No-match query shows [0/0].
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	typeRunes(ctx, app, "nonexistent_xyz")
	app.Draw()
	if !strings.Contains(screenDump(scr), "[0/0]") {
		t.Fatalf("expected [0/0] for unmatched query:\n%s", screenDump(scr))
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	// Confirm normal hunk navigation still works after search cleared.
	app.mu.Lock()
	app.view.SelectedReviewIdx = 0
	app.view.SelectedHunkIdx = 0
	app.mu.Unlock()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "n", tcell.ModNone))
	if app.ViewState().SelectedHunkIdx != 1 {
		t.Fatalf("expected normal review hunk 'n' after Esc, got hunk %d", app.ViewState().SelectedHunkIdx)
	}
}

func TestClientAppCopyAndOSC52(t *testing.T) {
	// 1. OSC 52 helper unit checks (standard, tmux passthrough, empty, oversized).
	t.Setenv("TMUX", "")
	wantStd := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("hello world")) + "\x07"
	if got := EncodeOSC52("hello world"); got != wantStd {
		t.Fatalf("EncodeOSC52 = %q, want %q", got, wantStd)
	}
	if EncodeOSC52("") != "" || EncodeOSC52(strings.Repeat("x", maxOSC52Bytes+1)) != "" {
		t.Fatal("expected empty/oversized EncodeOSC52 to return empty string")
	}
	var oscBuf bytes.Buffer
	if err := WriteOSC52(&oscBuf, "hello world"); err != nil || oscBuf.String() != wantStd {
		t.Fatalf("WriteOSC52 = (%q, %v), want (%q, nil)", oscBuf.String(), err, wantStd)
	}
	t.Setenv("TMUX", "/tmp/tmux-1000/default,123,0")
	wantTmux := "\x1bPtmux;\x1b\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte("hi")) + "\x07\x1b\\"
	if got := EncodeOSC52("hi"); got != wantTmux {
		t.Fatalf("EncodeOSC52 tmux = %q, want %q", got, wantTmux)
	}
	t.Setenv("TMUX", "")

	// 2. Injectable ClipboardCopy callback across all 4 copy targets + toast.
	ctx := context.Background()
	mock := newParityMockClient()
	mock.agentSnaps["pn_a1"] = appport.AgentTranscriptSnapshot{
		PaneUID: "pn_a1", Model: "gpt-5", Mode: "auto", State: "ready",
		Items: []appport.TranscriptItem{
			{ID: "u1", Kind: "user", Text: "explain bug"},
			{ID: "a1", Kind: "assistant", Text: "Root cause: missing nil check in handler"},
		},
	}
	mock.termLines = []string{"\x1b[32m$ go test ./...\x1b[0m", "ok  dodo/internal/tui/clientapp"}

	var copied []string
	scr := newMockScreen(t, 120, 26)
	app := New(Options{
		ClientID: "copy-tui",
		Client:   mock.client(),
		Screen:   scr,
		ClipboardCopy: func(text string) error {
			copied = append(copied, text)
			return nil
		},
	})
	if err := app.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// (a) Active agent turn copy via 'y'.
	app.SetView(ViewAgent)
	app.Draw()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if len(copied) != 1 || copied[0] != "Root cause: missing nil check in handler" {
		t.Fatalf("expected active agent turn copied, got %#v", copied)
	}
	if !strings.Contains(app.ViewState().StatusNotice, "Copied agent turn") {
		t.Fatalf("expected agent copy toast, got %q", app.ViewState().StatusNotice)
	}
	app.Draw()
	if !strings.Contains(screenDump(scr), "Copied agent turn") {
		t.Fatalf("expected copy toast rendered in footer:\n%s", screenDump(scr))
	}

	// (b) Current search match copy via 'y'.
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone))
	typeRunes(ctx, app, "nil check")
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if len(copied) != 2 || !strings.Contains(copied[1], "nil check") {
		t.Fatalf("expected search match line copied, got %#v", copied)
	}
	if !strings.Contains(app.ViewState().StatusNotice, "Copied search match") {
		t.Fatalf("expected search match copy toast, got %q", app.ViewState().StatusNotice)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))

	// (c) Active review hunk copy via 'y'.
	app.SetView(ViewReview)
	app.NextHunk()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if len(copied) != 3 || !strings.Contains(copied[2], "@@ -20,3 +21,3 @@") || !strings.Contains(copied[2], "+new") {
		t.Fatalf("expected active review hunk diff copied, got %#v", copied)
	}
	if !strings.Contains(app.ViewState().StatusNotice, "Copied review hunk") {
		t.Fatalf("expected review hunk copy toast, got %q", app.ViewState().StatusNotice)
	}

	// (d) Terminal selected line copy via Up + 'y' (ANSI stripped).
	app.mu.Lock()
	app.switchFocusedPaneLocked("pn_t2")
	app.mu.Unlock()
	app.SetView(ViewTerminal)
	if err := app.RefreshFocused(ctx); err != nil {
		t.Fatalf("RefreshFocused: %v", err)
	}
	app.Draw()
	// First Up selects last line (index 1); second Up moves to line 0 ("$ go test ./...").
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyUp, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "y", tcell.ModNone))
	if len(copied) != 4 || copied[3] != "$ go test ./..." {
		t.Fatalf("expected ANSI-stripped terminal line copied, got %#v", copied)
	}

	// (e) Fallback to OSC52Writer when ClipboardCopy is nil + error propagation check.
	var fallbackBuf bytes.Buffer
	appOSC := New(Options{ClientID: "osc", Client: mock.client(), OSC52Writer: &fallbackBuf})
	if err := appOSC.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := appOSC.CopySelection(); err != nil {
		t.Fatalf("CopySelection OSC52Writer: %v", err)
	}
	if !strings.HasPrefix(fallbackBuf.String(), "\x1b]52;c;") {
		t.Fatalf("expected OSC 52 sequence written to OSC52Writer, got %q", fallbackBuf.String())
	}

	appErr := New(Options{
		ClientID:      "err",
		Client:        mock.client(),
		ClipboardCopy: func(string) error { return errors.New("clipboard locked") },
	})
	if err := appErr.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := appErr.CopySelection(); err == nil || !strings.Contains(appErr.ViewState().StatusNotice, "Copy failed") {
		t.Fatalf("expected copy error toast, got err=%v notice=%q", err, appErr.ViewState().StatusNotice)
	}
}

func TestClientAppDarkAndLightThemes(t *testing.T) {
	ctx := context.Background()
	mock := newParityMockClient()

	scrDark := newMockScreen(t, 120, 26)
	appDark := New(Options{ClientID: "dark-tui", Client: mock.client(), Screen: scrDark})
	if appDark.Theme().Name != ThemeDark || appDark.Theme().IsLight {
		t.Fatalf("expected default ThemeDark, got %+v", appDark.Theme().Name)
	}

	scrLight := newMockScreen(t, 120, 26)
	appLight := New(Options{ClientID: "light-tui", Client: mock.client(), Screen: scrLight, Theme: ThemeLight})
	if appLight.Theme().Name != ThemeLight || !appLight.Theme().IsLight {
		t.Fatalf("expected ThemeLight, got %+v", appLight.Theme().Name)
	}

	if err := appDark.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if err := appLight.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	// Render BSP workbench to verify active vs inactive borders and distinct Dark vs Light chrome styles.
	appDark.SetView(ViewWorkbench)
	appLight.SetView(ViewWorkbench)
	appDark.Draw()
	appLight.Draw()

	_, darkHdrStyle, _ := scrDark.Get(0, 0)
	_, lightHdrStyle, _ := scrLight.Get(0, 0)
	if darkHdrStyle == lightHdrStyle {
		t.Fatalf("expected Dark and Light themes to render distinct header styles, both got %+v", darkHdrStyle)
	}
	// Active left BSP pane uses rounded corner '╭' with BorderActive, inactive right pane uses '┌' with BorderInactive.
	chActive, stActive, _ := scrDark.Get(0, 3)
	chInactive, stInactive, _ := scrDark.Get(60, 3)
	if chActive != "╭" || chInactive != "┌" || stActive == stInactive {
		t.Fatalf("expected crisp active (╭) vs inactive (┌) BSP pane borders, got (%q,%v) vs (%q,%v)", chActive, stActive, chInactive, stInactive)
	}

	// Verify contextual footer hints adapt per view and search mode.
	appLight.SetView(ViewReview)
	appLight.Draw()
	if !strings.Contains(screenDump(scrLight), "y:copy hunk") {
		t.Fatalf("expected contextual review footer hint:\n%s", screenDump(scrLight))
	}
	appLight.SetView(ViewTerminal)
	appLight.Draw()
	if !strings.Contains(screenDump(scrLight), "y:copy line") {
		t.Fatalf("expected contextual terminal footer hint:\n%s", screenDump(scrLight))
	}

	// Verify live ToggleTheme switches cleanly.
	if next := appDark.ToggleTheme(); next != ThemeLight || !appDark.Theme().IsLight {
		t.Fatalf("ToggleTheme failed: next=%q isLight=%v", next, appDark.Theme().IsLight)
	}
	if next := appDark.ToggleTheme(); next != ThemeDark || appDark.Theme().IsLight {
		t.Fatalf("second ToggleTheme failed: next=%q isLight=%v", next, appDark.Theme().IsLight)
	}
}

func TestClientAppConcurrentSearchCopyThemeDraw(t *testing.T) {
	ctx := context.Background()
	mock := newParityMockClient()
	scr := newMockScreen(t, 100, 24)
	app := New(Options{
		ClientID:      "race-polish",
		Client:        mock.client(),
		Screen:        scr,
		ClipboardCopy: func(string) error { return nil },
	})
	if err := app.Refresh(ctx); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			app.SetSearchQuery("foo")
			app.NextSearchMatch()
			app.PrevSearchMatch()
			app.ClearSearch()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			_, _ = app.CopySelection()
			app.ToggleTheme()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			_ = app.ResyncPreservingLocalState(ctx)
		}
	}()
	for i := 0; i < 30; i++ {
		app.Draw()
	}
	wg.Wait()
}
