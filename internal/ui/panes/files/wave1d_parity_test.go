package files_test

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func TestWave1DFilesClickLineMarkdownSearchHScrollBadgesTruncCopyBackspaceMRU(t *testing.T) {
	port := newFakeFilesPort()
	mdLines := []string{
		"---",
		"title: Architecture Spec",
		"---",
		"# Design Overview",
		"",
		"Find the first needle here.",
		"Find the second needle later.",
		"```go",
		"func helper() int { return 42 }",
		"```",
	}
	port.previews["wide/long.go"] = appport.FilePreviewResult{
		WorkspaceID: 5,
		Root:        "/repo",
		Path:        "/repo/wide/long.go",
		RelPath:     "wide/long.go",
		Lines: []string{
			"package wide",
			"// line two",
			`func longLine() string { return "` + strings.Repeat("x", 120) + `" }`,
			"// line four",
		},
		TotalLines: 4,
		StartLine:  1,
		Size:       256,
		Language:   "go",
	}
	port.previews["docs/spec.md"] = appport.FilePreviewResult{
		WorkspaceID: 5,
		Root:        "/repo",
		Path:        "/repo/docs/spec.md",
		RelPath:     "docs/spec.md",
		Lines:       mdLines,
		TotalLines:  len(mdLines),
		StartLine:   1,
		Size:        512,
		Language:    "markdown",
	}

	th, m, adapter := newFilesHarness(t, port, 100, 22)
	var hostActs []pane.HostAction
	adapter.ctx.HostAction = func(a pane.HostAction) {
		hostActs = append(hostActs, a)
	}

	// 1. Expanding directory & activating file emits mru_file HostAction; Backspace collapses/navigates up.
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if m.PreviewPath() != "pkg/app.go" {
		t.Fatalf("expected pkg/app.go preview, got %q", m.PreviewPath())
	}
	sawMRU := false
	for _, a := range hostActs {
		if a.Kind == "mru_file" && strings.Contains(a.Target, "pkg/app.go") {
			sawMRU = true
		}
	}
	if !sawMRU {
		t.Fatalf("expected HostAction{Kind: mru_file} for pkg/app.go, got %+v", hostActs)
	}

	// Backspace in tree moves up to parent directory ("pkg").
	th.SendKey(tcell.KeyBackspace, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if !strings.Contains(th.ViewText(), "▾ pkg") {
		t.Fatalf("expected Backspace on child to jump back to parent pkg:\n%s", th.ViewText())
	}

	// 2. Click line hit target in CodeView (unwrapped and wrapped) sets CursorLine cleanly, and H/L/0 + WRAP badges render.
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "wide/long.go", Line: 1})
	th.DrainCmds(context.Background())
	th.Draw()

	var lineTargets []render.HitTarget
	for _, ht := range th.HitMap().Targets() {
		if strings.HasSuffix(ht.ID, ":line") {
			lineTargets = append(lineTargets, ht)
		}
	}
	if len(lineTargets) < 4 {
		t.Fatalf("expected clickable :line hit targets in CodeView, got %d", len(lineTargets))
	}
	// Click line target #2 (row index 2, line 3).
	th.SendMouse(lineTargets[2].Rect.X+1, lineTargets[2].Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	th.Draw()
	th.SendKey(tcell.KeyRune, 'Y', tcell.ModShift)
	if len(adapter.copied) == 0 {
		t.Fatal("expected Shift+Y after clicking line target to copy clicked line")
	}

	// Focus preview and test horizontal scroll L/H/0 and wrap 'w' badges.
	th.SendMouse(lineTargets[2].Rect.X+1, lineTargets[2].Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'L', tcell.ModShift)
	hView := th.ViewText()
	if !strings.Contains(hView, "+") {
		t.Fatalf("expected horizontal scroll +N badge after Shift+L:\n%s", hView)
	}
	th.SendKey(tcell.KeyRune, '0', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'w', tcell.ModNone)
	wrapView := th.ViewText()
	if !strings.Contains(strings.ToUpper(wrapView), "WRAP") {
		t.Fatalf("expected WRAP badge after 'w' toggle:\n%s", wrapView)
	}

	// Click line target in wrapped mode as well.
	th.Draw()
	wrappedLineTargets := 0
	for _, ht := range th.HitMap().Targets() {
		if strings.HasSuffix(ht.ID, ":line") {
			wrappedLineTargets++
			if wrappedLineTargets == 2 {
				th.SendMouse(ht.Rect.X+1, ht.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			}
		}
	}
	if wrappedLineTargets < 2 {
		t.Fatalf("expected :line targets in wrapped mode, got %d", wrappedLineTargets)
	}

	// 3. Narrow preview Backspace returns to tree.
	th.Resize(48, 18)
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "main.go", Line: 1})
	th.DrainCmds(context.Background())
	if !m.ShowingNarrowPreview() {
		t.Fatal("expected narrow preview active")
	}
	th.SendKey(tcell.KeyBackspace, 0, tcell.ModNone)
	if m.ShowingNarrowPreview() {
		t.Fatal("expected Backspace in narrow preview to return to tree")
	}

	// 4. Markdown preview renders frontmatter, fenced code line numbers, and keeps rendered Markdown during '/' search + n/N.
	th.Resize(100, 22)
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "docs/spec.md", Line: 0})
	th.DrainCmds(context.Background())
	mdView := th.ViewText()
	if !strings.Contains(mdView, "Architecture Spec") || !strings.Contains(mdView, "Design Overview") || !strings.Contains(mdView, "func helper()") {
		t.Fatalf("expected Markdown frontmatter, heading, and fenced code preview:\n%s", mdView)
	}
	// Click inside preview area (x=70, y=5) to guarantee focusPreview idempotently, then search with '/'.
	th.SendMouse(70, 5, tcell.ButtonPrimary, tcell.ModNone)
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "needle"})
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	searchMDView := th.ViewText()
	if !strings.Contains(searchMDView, "1/2") || !strings.Contains(searchMDView, "Design Overview") {
		t.Fatalf("expected rendered Markdown search 1/2 match counter:\n%s", searchMDView)
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "2/2") {
		t.Fatalf("expected 'n' to advance Markdown match counter to 2/2:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'N', tcell.ModShift)
	if !strings.Contains(th.ViewText(), "1/2") {
		t.Fatalf("expected 'N' to move Markdown match counter back to 1/2:\n%s", th.ViewText())
	}

	// 5. Large/truncated file Shift+Y emits truncated notice (preview is still focused).
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "big.log", Line: 1})
	th.DrainCmds(context.Background())
	th.SendMouse(70, 5, tcell.ButtonPrimary, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'Y', tcell.ModShift)
	if len(adapter.notices) == 0 || !strings.Contains(adapter.notices[len(adapter.notices)-1], "truncated") {
		t.Fatalf("expected Shift+Y on truncated big.log to notify truncated range, got notices=%v", adapter.notices)
	}

	// 6. Narrow filtered tree left-truncates deep parent directories cleanly.
	th.Resize(44, 18)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "app"})
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if !strings.Contains(th.ViewText(), "app.go") {
		t.Fatalf("expected filtered entry app.go in narrow view:\n%s", th.ViewText())
	}
}
