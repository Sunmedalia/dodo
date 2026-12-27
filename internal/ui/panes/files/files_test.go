package files_test

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/files"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeFilesPort struct {
	mu          sync.Mutex
	treeReqs    []appport.FilesTreeRequest
	previewReqs []appport.FilePreviewRequest
	searchReqs  []appport.FileSearchRequest

	previews map[string]appport.FilePreviewResult
	hits     map[string][]appport.FileSearchHit

	treeErr    error
	previewErr error
	searchErr  error
}

func newFakeFilesPort() *fakeFilesPort {
	var longLines []string
	for i := 1; i <= 60; i++ {
		if i == 42 {
			longLines = append(longLines, `func targetMarker() string { return "needle" }`)
		} else {
			longLines = append(longLines, fmt.Sprintf("var line%02d = %d", i, i))
		}
	}
	return &fakeFilesPort{
		previews: map[string]appport.FilePreviewResult{
			"main.go": {
				WorkspaceID: 5,
				Root:        "/repo",
				Path:        "/repo/main.go",
				RelPath:     "main.go",
				Lines: []string{
					"package main",
					"",
					`func main() { println("hello needle") }`,
				},
				TotalLines: 3,
				StartLine:  1,
				Size:       64,
				Language:   "go",
			},
			"pkg/app.go": {
				WorkspaceID: 5,
				Root:        "/repo",
				Path:        "/repo/pkg/app.go",
				RelPath:     "pkg/app.go",
				Lines:       longLines,
				TotalLines:  len(longLines),
				StartLine:   1,
				Size:        2048,
				Language:    "go",
			},
			"assets/logo.png": {
				WorkspaceID: 5,
				Root:        "/repo",
				Path:        "/repo/assets/logo.png",
				RelPath:     "assets/logo.png",
				Lines:       nil,
				TotalLines:  0,
				StartLine:   1,
				Size:        4096,
				Binary:      true,
				Language:    "png",
			},
			"big.log": {
				WorkspaceID: 5,
				Root:        "/repo",
				Path:        "/repo/big.log",
				RelPath:     "big.log",
				Lines:       []string{"log line 1", "log line 2"},
				TotalLines:  50000,
				StartLine:   1,
				Size:        2 * 1024 * 1024,
				Truncated:   true,
				Language:    "log",
			},
		},
		hits: map[string][]appport.FileSearchHit{
			"needle": {
				{
					Path:    "/repo/main.go",
					RelPath: "main.go",
					Line:    3,
					Column:  24,
					Text:    `func main() { println("hello needle") }`,
				},
				{
					Path:    "/repo/pkg/app.go",
					RelPath: "pkg/app.go",
					Line:    42,
					Column:  38,
					Text:    `func targetMarker() string { return "needle" }`,
				},
			},
		},
	}
}

func (f *fakeFilesPort) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.treeReqs = append(f.treeReqs, req)
	if f.treeErr != nil {
		return appport.FilesTreeResult{}, f.treeErr
	}
	if q := strings.ToLower(strings.TrimSpace(req.Filter)); q != "" {
		all := []string{"main.go", "pkg/app.go", "assets/logo.png", "big.log"}
		var entries []appport.FilesTreeEntry
		for _, rel := range all {
			if strings.Contains(strings.ToLower(rel), q) {
				entries = append(entries, appport.FilesTreeEntry{
					Path:    "/repo/" + rel,
					RelPath: rel,
					Name:    rel,
					Depth:   0,
					Dir:     false,
				})
			}
		}
		return appport.FilesTreeResult{
			WorkspaceID: req.WorkspaceID,
			Root:        "/repo",
			Entries:     entries,
		}, nil
	}

	pkgExpanded := slices.Contains(req.Expanded, "pkg") || slices.Contains(req.Expanded, "/repo/pkg")
	entries := []appport.FilesTreeEntry{
		{Path: "/repo/pkg", RelPath: "pkg", Name: "pkg", Depth: 0, Dir: true, Expanded: pkgExpanded},
	}
	if pkgExpanded {
		entries = append(entries, appport.FilesTreeEntry{
			Path: "/repo/pkg/app.go", RelPath: "pkg/app.go", Name: "app.go", Depth: 1, Dir: false,
		})
	}
	entries = append(entries,
		appport.FilesTreeEntry{Path: "/repo/main.go", RelPath: "main.go", Name: "main.go", Depth: 0, Dir: false},
		appport.FilesTreeEntry{Path: "/repo/assets/logo.png", RelPath: "assets/logo.png", Name: "logo.png", Depth: 0, Dir: false},
		appport.FilesTreeEntry{Path: "/repo/big.log", RelPath: "big.log", Name: "big.log", Depth: 0, Dir: false},
	)
	return appport.FilesTreeResult{
		WorkspaceID: req.WorkspaceID,
		Root:        "/repo",
		Entries:     entries,
	}, nil
}

func (f *fakeFilesPort) ReadFilePreview(_ context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.previewReqs = append(f.previewReqs, req)
	if f.previewErr != nil {
		return appport.FilePreviewResult{}, f.previewErr
	}
	key := strings.TrimPrefix(req.Path, "/repo/")
	if prev, ok := f.previews[key]; ok {
		return prev, nil
	}
	return appport.FilePreviewResult{}, appport.NewError(appport.CodeNotFound, "not found: "+req.Path)
}

func (f *fakeFilesPort) SearchFiles(_ context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchReqs = append(f.searchReqs, req)
	if f.searchErr != nil {
		return appport.FileSearchResult{}, f.searchErr
	}
	return appport.FileSearchResult{
		WorkspaceID: req.WorkspaceID,
		Root:        "/repo",
		Query:       req.Query,
		Hits:        append([]appport.FileSearchHit(nil), f.hits[req.Query]...),
	}, nil
}

type filesAdapter struct {
	model   *files.Model
	ctx     pane.Context
	copied  []string
	notices []string
}

func (a *filesAdapter) Init() runtime.Cmd {
	return a.model.Init()
}

func (a *filesAdapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	if rm, ok := msg.(runtime.ResizeMsg); ok {
		a.ctx.Width = rm.Width
		a.ctx.Height = rm.Height
	}
	cmd := a.model.Update(msg, a.ctx)
	return a, cmd
}

func (a *filesAdapter) View(c *render.Canvas, hm *render.HitMap) {
	a.model.View(c, hm, a.ctx)
}

func (a *filesAdapter) Subs() runtime.SubSet {
	return nil
}

func newFilesHarness(t *testing.T, port *fakeFilesPort, w, h int) (*runtime.TestHarness, *files.Model, *filesAdapter) {
	t.Helper()
	m := files.New("files-1", 5, port)
	var a *filesAdapter
	a = &filesAdapter{
		model: m,
		ctx: pane.Context{
			PaneID:      2,
			PaneUID:     "files-1",
			WorkspaceID: 5,
			Title:       "Files",
			Focused:     true,
			Width:       w,
			Height:      h,
			Theme:       theme.DarkTheme(),
			CopyText: func(text string) {
				a.copied = append(a.copied, text)
			},
			Notify: func(kind, text string) {
				a.notices = append(a.notices, kind+":"+text)
			},
		},
	}
	th := runtime.NewTestHarness(a, w, h)
	th.DrainCmds(context.Background())
	th.Draw()
	return th, m, a
}

func TestTreeLoadingExpandCollapseAndKeyboardMouse(t *testing.T) {
	port := newFakeFilesPort()
	th, m, _ := newFilesHarness(t, port, 100, 20)

	if m.Kind() != "files" || m.PaneUID() != "files-1" {
		t.Fatalf("pane metadata mismatch: kind=%q uid=%q", m.Kind(), m.PaneUID())
	}

	view := th.ViewText()
	if !strings.Contains(view, "▸ pkg") || !strings.Contains(view, "main.go") {
		t.Fatalf("expected collapsed folder glyph and root files:\n%s", view)
	}

	// Expand directory "pkg" via Enter -> calls ListFilesTree with Expanded=["pkg"].
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	lastReq := port.treeReqs[len(port.treeReqs)-1]
	port.mu.Unlock()
	if !slices.Contains(lastReq.Expanded, "pkg") {
		t.Fatalf("expected Expanded to include 'pkg', got %+v", lastReq.Expanded)
	}
	expandedView := th.ViewText()
	if !strings.Contains(expandedView, "▾ pkg") || !strings.Contains(expandedView, "app.go") {
		t.Fatalf("expected expanded folder glyph and child app.go:\n%s", expandedView)
	}

	// Right descends into first child (pkg/app.go); Left jumps back to parent (pkg); Left again collapses pkg.
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if m.PreviewPath() != "pkg/app.go" {
		t.Fatalf("expected auto-preview of pkg/app.go after Right into child, got %q", m.PreviewPath())
	}
	th.SendKey(tcell.KeyLeft, 0, tcell.ModNone)
	th.SendKey(tcell.KeyLeft, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	collapsedView := th.ViewText()
	if !strings.Contains(collapsedView, "▸ pkg") {
		t.Fatalf("expected pkg to collapse back to '▸ pkg' after Left:\n%s", collapsedView)
	}
	port.mu.Lock()
	afterCollapseReq := port.treeReqs[len(port.treeReqs)-1]
	port.mu.Unlock()
	if len(afterCollapseReq.Expanded) != 0 {
		t.Fatalf("expected Expanded to be empty after collapse, got %+v", afterCollapseReq.Expanded)
	}

	// Space expands directory again; clicking a file row in HitMap opens its preview.
	th.SendKey(tcell.KeyRune, ' ', tcell.ModNone)
	th.DrainCmds(context.Background())
	if !strings.Contains(th.ViewText(), "app.go") {
		t.Fatalf("expected Space to expand pkg:\n%s", th.ViewText())
	}

	// Find main.go row (index 2 after pkg and pkg/app.go) via HitMap and click it.
	th.Draw()
	var clickTarget render.HitTarget
	found := false
	for _, ht := range th.HitMap().Targets() {
		if ht.Kind == render.HitSidebarItem && ht.Index == 2 {
			clickTarget = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected HitSidebarItem target for tree index 2")
	}
	th.SendMouse(clickTarget.Rect.X+1, clickTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	th.DrainCmds(context.Background())
	if m.PreviewPath() != "main.go" {
		t.Fatalf("expected clicking index 2 to preview main.go, got %q", m.PreviewPath())
	}
}

func TestPreviewSyntaxBinaryTruncatedAndNarrowMode(t *testing.T) {
	port := newFakeFilesPort()
	th, m, adapter := newFilesHarness(t, port, 100, 20)

	// Open main.go via OpenFileMsg and verify syntax-highlighted CodeView + line numbers.
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "main.go", Line: 1})
	th.DrainCmds(context.Background())

	view := th.ViewText()
	if !strings.Contains(view, "1 │ package main") || !strings.Contains(view, "hello needle") {
		t.Fatalf("expected line-numbered code preview of main.go:\n%s", view)
	}

	// Verify syntax highlighting uses theme Accent bold on "package" keyword.
	dark := theme.DarkTheme()
	surf := th.Surface()
	foundKeyword := false
	for y := 0; y < 20; y++ {
		row := surf.RowText(y)
		if idx := strings.Index(row, "package main"); idx >= 0 {
			colX := render.MeasureWidth(row[:idx])
			cell, _ := surf.CellAt(colX, y)
			if cell.Main == 'p' && cell.Style.GetForeground() == dark.Accent && cell.Style.HasBold() {
				foundKeyword = true
			}
		}
	}
	if !foundKeyword {
		t.Fatalf("expected bold accent syntax highlight on 'package' keyword:\n%s", view)
	}

	// Binary file notice.
	th.Send(files.OpenFileMsg{Path: "assets/logo.png"})
	th.DrainCmds(context.Background())
	binView := th.ViewText()
	if !strings.Contains(binView, "Binary file") || !strings.Contains(binView, "BINARY") {
		t.Fatalf("expected binary file notice:\n%s", binView)
	}

	// Large / truncated file notice.
	th.Send(files.OpenFileMsg{Path: "big.log"})
	th.DrainCmds(context.Background())
	truncView := th.ViewText()
	if !strings.Contains(truncView, "LARGE FILE") || !strings.Contains(truncView, "truncated") {
		t.Fatalf("expected large/truncated file notice:\n%s", truncView)
	}

	// Copy selected file path via "y" -> ctx.CopyText.
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	if len(adapter.copied) == 0 || adapter.copied[len(adapter.copied)-1] != "big.log" {
		t.Fatalf("expected 'y' to copy path via ctx.CopyText, got %v", adapter.copied)
	}

	// Narrow mode (<56): cleanly switch between tree and preview with Enter / Esc.
	th.Resize(48, 18)
	th.Send(files.OpenFileMsg{Path: "main.go"})
	th.DrainCmds(context.Background())
	if !m.ShowingNarrowPreview() {
		t.Fatal("expected narrow OpenFileMsg to show preview")
	}
	if !strings.Contains(th.ViewText(), "← Files") || !strings.Contains(th.ViewText(), "package main") {
		t.Fatalf("expected narrow preview with back button:\n%s", th.ViewText())
	}
	// Esc switches cleanly back to tree.
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ShowingNarrowPreview() {
		t.Fatal("expected Esc in narrow preview to switch back to tree")
	}
	if !strings.Contains(th.ViewText(), "Files (4)") || !strings.Contains(th.ViewText(), "▸ pkg") {
		t.Fatalf("expected narrow tree after Esc:\n%s", th.ViewText())
	}
	// main.go is already highlighted after OpenFileMsg; Enter opens it in narrow preview.
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if !m.ShowingNarrowPreview() || !strings.Contains(th.ViewText(), "package main") {
		t.Fatalf("expected Enter on file in narrow mode to show preview:\n%s", th.ViewText())
	}

	// Verify narrow preview handles mouse wheel without hidden tree stealing scroll events.
	th.Send(files.OpenFileMsg{Path: "pkg/app.go", Line: 1})
	th.DrainCmds(context.Background())
	th.Draw()
	th.SendMouse(10, 6, tcell.WheelDown, tcell.ModNone)
	if m.PreviewScrollY() == 0 {
		t.Fatalf("expected WheelDown in narrow preview to scroll CodeView, got ScrollY=%d", m.PreviewScrollY())
	}
}

func TestFuzzyFilterAndWorkspaceSearchJumpToLine(t *testing.T) {
	port := newFakeFilesPort()
	th, m, _ := newFilesHarness(t, port, 100, 18)

	// Inline fuzzy filter via "f" calls ListFilesTree{Filter: "app"}.
	th.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	if !m.AcceptsRawKeys() {
		t.Fatal("expected AcceptsRawKeys() == true while filter input is active")
	}
	for _, r := range "app" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
		th.DrainCmds(context.Background())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if m.AcceptsRawKeys() {
		t.Fatal("expected AcceptsRawKeys() == false after confirming filter")
	}

	port.mu.Lock()
	var sawAppFilter bool
	for _, req := range port.treeReqs {
		if req.Filter == "app" {
			sawAppFilter = true
			break
		}
	}
	port.mu.Unlock()
	if !sawAppFilter {
		t.Fatal("expected ListFilesTree called with Filter=\"app\"")
	}
	if !strings.Contains(th.ViewText(), "pkg/app.go") {
		t.Fatalf("expected filtered tree to show pkg/app.go:\n%s", th.ViewText())
	}

	// Workspace ripgrep content search via FocusActionMsg{Action: "search"} calls SearchFiles.
	th.Send(pane.FocusActionMsg{PaneUID: "files-1", Action: "search"})
	if !m.AcceptsRawKeys() {
		t.Fatal("expected AcceptsRawKeys() == true while workspace search input is active")
	}
	for _, r := range "needle" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())

	if !m.ShowingSearch() {
		t.Fatal("expected ShowingSearch() == true after SearchFiles result")
	}
	port.mu.Lock()
	if len(port.searchReqs) != 1 || port.searchReqs[0].Query != "needle" {
		port.mu.Unlock()
		t.Fatalf("unexpected SearchFiles requests: %+v", port.searchReqs)
	}
	port.mu.Unlock()

	searchView := th.ViewText()
	if !strings.Contains(searchView, "main.go:3") || !strings.Contains(searchView, "pkg/app.go:42") {
		t.Fatalf("expected clickable search hits in view:\n%s", searchView)
	}

	// Click second search result (pkg/app.go:42) via HitMap and verify CodeView jumps straight to line 42!
	th.Draw()
	var hitTarget render.HitTarget
	found := false
	for _, ht := range th.HitMap().Targets() {
		if ht.Kind == render.HitSidebarItem && ht.Index == 1 {
			hitTarget = ht
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected HitSidebarItem target for search hit index 1")
	}
	th.SendMouse(hitTarget.Rect.X+1, hitTarget.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	th.DrainCmds(context.Background())

	if m.PreviewPath() != "pkg/app.go" {
		t.Fatalf("expected clicked search hit to open pkg/app.go, got %q", m.PreviewPath())
	}
	if m.PreviewScrollY() == 0 {
		t.Fatalf("expected CodeView to scroll down to line 42, got ScrollY=%d", m.PreviewScrollY())
	}
	jumpedView := th.ViewText()
	if !strings.Contains(jumpedView, "42 │") || !strings.Contains(jumpedView, "targetMarker") {
		t.Fatalf("expected jumped CodeView to show line 42 targetMarker:\n%s", jumpedView)
	}

	// OpenFileMsg also jumps directly to line 42 from anywhere.
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "pkg/app.go", Line: 42})
	th.DrainCmds(context.Background())
	if !strings.Contains(th.ViewText(), "pkg/app.go:42") {
		t.Fatalf("expected preview header to show pkg/app.go:42:\n%s", th.ViewText())
	}

	// First Esc returns focus from preview to search list; second Esc exits search results back to tree.
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if !m.ShowingSearch() {
		t.Fatal("expected first Esc from preview focus to return focus to search list")
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ShowingSearch() {
		t.Fatal("expected second Esc to exit search results mode back to tree")
	}
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "big"})
	th.DrainCmds(context.Background())
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.DrainCmds(context.Background())

	th.SendKey(tcell.KeyRune, 'F', tcell.ModShift)
	th.SendKey(tcell.KeyCtrlU, 0, tcell.ModCtrl)
	th.Send(runtime.PasteMsg{Text: "needle"})
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	if !m.ShowingSearch() {
		t.Fatal("expected Shift+F search to show workspace hits")
	}
}

func TestConcurrentRaceSafetyEventsAndZeroSiblingImports(t *testing.T) {
	// Verify files package has zero imports of sibling panes under internal/ui/panes/.
	goFiles, err := filepath.Glob("*.go")
	if err != nil || len(goFiles) == 0 {
		t.Fatalf("glob files package: %v", err)
	}
	fset := token.NewFileSet()
	for _, fn := range goFiles {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		astFile, err := parser.ParseFile(fset, fn, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", fn, err)
		}
		for _, imp := range astFile.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "dodo/internal/ui/panes/") {
				t.Fatalf("forbidden sibling pane import %q in %s", p, fn)
			}
		}
	}

	// Execute returned async commands concurrently across goroutines under -race.
	port := newFakeFilesPort()
	m := files.New("files-race", 5, port)
	ctx := pane.Context{PaneUID: "files-race", WorkspaceID: 5, Width: 100, Height: 24, Theme: theme.DarkTheme()}
	initCmd := m.Init()
	m.Update(initCmd(context.Background()), ctx)

	cmds := []runtime.Cmd{
		m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "file.edited", WorkspaceID: 5}}, ctx),
		m.Update(files.OpenFileMsg{PaneUID: "files-race", Path: "pkg/app.go", Line: 42}, ctx),
		m.OpenFile("main.go", 2),
	}
	msgs := make([]runtime.Msg, len(cmds))
	var wg sync.WaitGroup
	for i, c := range cmds {
		if c == nil {
			continue
		}
		wg.Add(1)
		go func(idx int, fn runtime.Cmd) {
			defer wg.Done()
			msgs[idx] = fn(context.Background())
		}(i, c)
	}
	wg.Wait()
	for _, rmsg := range msgs {
		if rmsg != nil {
			m.Update(rmsg, ctx)
		}
	}
}

func TestWaveAFilesPreviewSearchMarkdownVisualSelectAndAgentSend(t *testing.T) {
	port := newFakeFilesPort()
	port.previews["docs/guide.md"] = appport.FilePreviewResult{
		WorkspaceID: 5,
		Path:        "/repo/docs/guide.md",
		RelPath:     "docs/guide.md",
		Language:    "markdown",
		StartLine:   1,
		TotalLines:  3,
		Lines:       []string{"# Hello Guide", "", "Some **bold** text"},
	}
	th, m, adapter := newFilesHarness(t, port, 100, 22)
	var sentToAgent []string
	adapter.ctx.SendToAgent = func(text string) {
		sentToAgent = append(sentToAgent, text)
	}

	// 1. Open markdown file -> rendered by default with [Raw] button, 'm' toggles raw source.
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "docs/guide.md"})
	th.DrainCmds(context.Background())
	mdView := th.ViewText()
	if !strings.Contains(mdView, "Raw") || !strings.Contains(mdView, "Hello Guide") {
		t.Fatalf("expected rendered Markdown view with Raw toggle:\n%s", mdView)
	}
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	rawView := th.ViewText()
	if !strings.Contains(rawView, "Preview") || !strings.Contains(rawView, "# Hello Guide") {
		t.Fatalf("expected raw Markdown source after 'm':\n%s", rawView)
	}

	// 2. Preview '/' runs in-file search without clobbering tree filter.
	th.Send(files.OpenFileMsg{PaneUID: "files-1", Path: "main.go", Line: 1})
	th.DrainCmds(context.Background())
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "needle" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "FIND") {
		t.Fatalf("expected in-file FIND bar in preview:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // clears preview search

	// 3. Visual line select ('v' + 'j') + '@' sends @main.go:L1-L2 to Agent; 'Y' copies full file.
	th.SendKey(tcell.KeyRune, 'g', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'v', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyRune, '@', tcell.ModNone)
	if len(sentToAgent) != 1 || sentToAgent[0] != "@main.go:L1-L2" {
		t.Fatalf("expected @main.go:L1-L2 sent to Agent, got %v", sentToAgent)
	}
	th.SendKey(tcell.KeyRune, 'Y', tcell.ModShift)
	if len(adapter.copied) == 0 || !strings.Contains(adapter.copied[len(adapter.copied)-1], "package main") {
		t.Fatalf("expected 'Y' to copy full file contents, got %v", adapter.copied)
	}

	// 4. 'w' toggles soft-wrap without panic.
	th.SendKey(tcell.KeyRune, 'w', tcell.ModNone)
	_ = th.ViewText()
	_ = m
}
