package files_test

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestParityFilesLimitMaxBytesEnterMentionPasteAndFocus(t *testing.T) {
	port := newFakeFilesPort()
	port.previews["notes.md"] = appport.FilePreviewResult{
		WorkspaceID: 5,
		Root:        "/repo",
		Path:        "/repo/notes.md",
		RelPath:     "notes.md",
		Lines:       []string{"# Title", "findme paragraph"},
		TotalLines:  2,
		StartLine:   1,
		Size:        24,
		Language:    "markdown",
	}
	port.previews["huge.txt"] = appport.FilePreviewResult{
		WorkspaceID: 5,
		Root:        "/repo",
		Path:        "/repo/huge.txt",
		RelPath:     "huge.txt",
		Lines:       []string{"a", "b", "c"},
		TotalLines:  3,
		StartLine:   1,
		Size:        2 * 1024 * 1024,
		Truncated:   true,
	}

	var sentAgent []string
	m := files.New("files-parity", 5, port)
	ad := &filesAdapter{
		model: m,
		ctx: pane.Context{
			PaneID:      1,
			PaneUID:     "files-parity",
			WorkspaceID: 5,
			Title:       "Files",
			Focused:     true,
			Width:       110,
			Height:      24,
			Theme:       theme.DarkTheme(),
			SendToAgent: func(s string) { sentAgent = append(sentAgent, s) },
		},
	}
	th := runtime.NewTestHarness(ad, 110, 24)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// 1. Default tree limit bumped to 2000.
	port.mu.Lock()
	if len(port.treeReqs) == 0 || port.treeReqs[0].Limit != 2000 {
		t.Fatalf("expected default tree limit 2000, got %+v", port.treeReqs)
	}
	port.mu.Unlock()

	// 2. Wide mode Enter on a file focuses preview and requests MaxBytes == 1<<20 (1 MiB).
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // move to main.go (after pkg dir)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	port.mu.Lock()
	var gotMaxBytes int64
	for _, r := range port.previewReqs {
		if r.MaxBytes > 0 {
			gotMaxBytes = r.MaxBytes
		}
	}
	port.mu.Unlock()
	if gotMaxBytes != 1<<20 {
		t.Fatalf("expected preview request MaxBytes=1MiB (%d), got %d", 1<<20, gotMaxBytes)
	}

	// 3. Now focused in preview: Enter with no visual selection sends whole @main.go; '@' sends @main.go:L1.
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, '@', tcell.ModNone)
	if len(sentAgent) != 2 || sentAgent[0] != "@main.go" || sentAgent[1] != "@main.go:L1" {
		t.Fatalf("expected Enter->@main.go and '@'->@main.go:L1, got %v", sentAgent)
	}

	// 4. Truncation notice reflects actual loaded lines and size (not hardcoded 256 KB).
	th.Send(files.OpenFileMsg{PaneUID: "files-parity", Path: "huge.txt", Line: 1})
	th.DrainCmds(ctx)
	view := th.ViewText()
	if strings.Contains(view, "256 KB") || !strings.Contains(view, "3 lines loaded") {
		t.Fatalf("expected truncation notice to show actual loaded lines/cap, got:\n%s", view)
	}

	// 5. Paste into preview search updates markdown search highlights without crashing.
	th.Send(files.OpenFileMsg{PaneUID: "files-parity", Path: "notes.md", Line: 1})
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "findme"})
	if !strings.Contains(th.ViewText(), "FIND findme") {
		t.Fatalf("expected pasted markdown search term in FIND bar:\n%s", th.ViewText())
	}
}
