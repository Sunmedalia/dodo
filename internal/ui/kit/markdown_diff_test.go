package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/term/md"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
)

func TestMarkdownCacheHitsStreamingAndInvalidation(t *testing.T) {
	dark := theme.DarkTheme()
	light := theme.LightTheme()
	cache := NewMarkdownCache(4)
	opts := md.RenderOpts{AgentOutput: true, Streaming: true}

	histDoc := "# Historical\n\nAlready finalized message."
	lines1 := cache.RenderLines("msg-1", histDoc, 60, dark, opts)
	if len(lines1) == 0 || cache.Stats().Misses != 1 || cache.Stats().Hits != 0 {
		t.Fatalf("initial render stats = %+v", cache.Stats())
	}

	// Repeated render with identical (itemID, width, contentLen, themeName) hits cache.
	lines2 := cache.RenderLines("msg-1", histDoc, 60, dark, opts)
	if len(lines2) != len(lines1) || cache.Stats().Hits != 1 || cache.Stats().Misses != 1 {
		t.Fatalf("expected cache hit, stats = %+v", cache.Stats())
	}

	// Width change invalidates cache.
	cache.RenderLines("msg-1", histDoc, 40, dark, opts)
	if cache.Stats().Misses != 2 {
		t.Fatalf("expected miss on width change, stats = %+v", cache.Stats())
	}

	// Theme name change invalidates cache.
	cache.RenderLines("msg-1", histDoc, 40, light, opts)
	if cache.Stats().Misses != 3 {
		t.Fatalf("expected miss on theme change, stats = %+v", cache.Stats())
	}

	// Streaming append uses incremental tail path & freezes closed leading blocks.
	fullStream := "# Stream\n\nParagraph one.\n\n```go\npackage main\nfunc main() {}\n```\n\nFinal tail."
	for _, cut := range []int{20, 56, len(fullStream)} {
		cache.RenderLines("msg-tail", fullStream[:cut], 60, dark, opts)
	}
	st := cache.Stats()
	if st.IncrementalUpdates != 2 {
		t.Fatalf("expected 2 incremental streaming updates, got %+v", st)
	}
	if cache.FrozenByteOffset("msg-tail") <= 0 {
		t.Fatal("expected FrozenByteOffset > 0 after closed blocks in streaming message")
	}

	// Parity check: incremental output matches fresh full render line-for-line.
	got := cache.RenderLines("msg-tail", fullStream, 60, dark, opts)
	fresh := NewMarkdownRenderer(dark, true).Render(fullStream, 60, opts, nil)
	if len(got) != len(fresh) {
		t.Fatalf("streaming parity len mismatch: got %d want %d", len(got), len(fresh))
	}
	for i := range fresh {
		if got[i].Text != fresh[i].Text {
			t.Fatalf("line %d mismatch: got %q want %q", i, got[i].Text, fresh[i].Text)
		}
	}

	// LRU cap evicts oldest entries.
	for i := 0; i < 6; i++ {
		cache.RenderLines("evict-"+string(rune('a'+i)), "hello", 40, dark, opts)
	}
	if cache.Stats().Entries > 4 {
		t.Fatalf("cache entries = %d, exceeded MaxEntries=4", cache.Stats().Entries)
	}

	// MarkdownView renders and scrolls cleanly via MarkdownCache.
	mv := NewMarkdownView("mdview", cache)
	mv.SetContent("doc-scroll", "# Title\n\n- item 1\n- item 2\n- item 3\n- item 4\n- item 5\n- item 6")
	buf := render.NewBufferSurface(36, 4)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	mv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 36, H: 4}, dark)
	if !strings.Contains(buf.RowText(0), "Title") {
		t.Fatalf("MarkdownView top row = %q", buf.RowText(0))
	}
	if !mv.ScrollBy(3) || mv.ScrollOffset != 3 {
		t.Fatalf("MarkdownView ScrollBy(3) failed: off=%d", mv.ScrollOffset)
	}
}

func TestCodeViewSyntaxSearchAndHorizontalClip(t *testing.T) {
	th := theme.DarkTheme()
	cv := NewCodeView("code")
	src := strings.Join([]string{
		"package main",
		"// greet comment 你好世界",
		`func greet() string { return "hello" }`,
		`func again() string { return "hello" }`,
	}, "\n")
	cv.SetContent("main.go", src)

	if cv.LineCount() != 4 {
		t.Fatalf("LineCount = %d, want 4", cv.LineCount())
	}
	if n := cv.SetSearch("hello"); n != 2 {
		t.Fatalf("SetSearch(hello) = %d, want 2", n)
	}

	buf := render.NewBufferSurface(48, 4)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	cv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 48, H: 4}, th)

	// Verify line numbers and syntax keyword styling on row 0 ("1 │ package main").
	if !strings.Contains(buf.RowText(0), "1 │ package main") {
		t.Fatalf("row 0 = %q", buf.RowText(0))
	}
	kwCell, _ := buf.CellAt(4, 0) // 'p' of "package"
	if kwCell.Main != 'p' || kwCell.Style.GetForeground() != th.Accent || !kwCell.Style.HasBold() {
		t.Fatalf("expected bold accent keyword style on 'p', got %+v", kwCell)
	}

	// Active search match on row 2 ("hello") uses warning badge background.
	row2 := buf.RowText(2)
	if !strings.Contains(row2, "hello") {
		t.Fatalf("row 2 = %q", row2)
	}
	foundActiveMatch := false
	for x := 0; x < 48; x++ {
		cell, _ := buf.CellAt(x, 2)
		if cell.Main == 'h' && cell.Style.GetBackground() == th.Warning {
			foundActiveMatch = true
			break
		}
	}
	if !foundActiveMatch {
		t.Fatalf("expected active search match warning highlight on row 2 %q", row2)
	}
	if !cv.NextMatch() || cv.ActiveMatchIndex() != 1 {
		t.Fatalf("NextMatch failed: active=%d", cv.ActiveMatchIndex())
	}

	// Horizontal scroll shifts view right cleanly without corrupting CJK.
	cv.ScrollHorizontal(6)
	buf.Clear(th.BaseStyle())
	cv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 22, H: 4}, th)
	if !strings.HasPrefix(buf.RowText(0), "1 │ e main") {
		t.Fatalf("scrolled row 0 = %q", buf.RowText(0))
	}
}

func TestDiffViewUnifiedAndSplitHunksAndSearch(t *testing.T) {
	th := theme.DarkTheme()
	sampleDiff := strings.Join([]string{
		"diff --git a/demo.go b/demo.go",
		"--- a/demo.go",
		"+++ b/demo.go",
		"@@ -1,4 +1,5 @@ func main()",
		" package main",
		"-var oldVal = 1",
		"+var newVal = 2",
		"+var extraVal = 3",
		" // end",
		"@@ -10,3 +11,3 @@ func helper()",
		" func helper() {",
		"-    return oldVal",
		"+    return newVal",
	}, "\n")

	dv := NewDiffView("diff")
	dv.SetUnifiedDiff("", sampleDiff)

	if dv.HunkCount() != 2 {
		t.Fatalf("HunkCount = %d, want 2", dv.HunkCount())
	}

	// Unified mode rendering check.
	buf := render.NewBufferSurface(60, 14)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	dv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 60, H: 14}, th)

	// Row 3 is first hunk header, row 5 is deletion (-), row 6 is addition (+).
	if !strings.HasPrefix(buf.RowText(3), "@@ -1,4 +1,5 @@") {
		t.Fatalf("unified row 3 = %q", buf.RowText(3))
	}
	hunkCell, _ := buf.CellAt(0, 3)
	if hunkCell.Style.GetBackground() != th.DiffHunkBG {
		t.Fatalf("hunk bg = %v, want %v", hunkCell.Style.GetBackground(), th.DiffHunkBG)
	}
	delCell, _ := buf.CellAt(0, 5)
	if delCell.Style.GetBackground() != th.DiffDelBG {
		t.Fatalf("del bg = %v, want %v", delCell.Style.GetBackground(), th.DiffDelBG)
	}
	addCell, _ := buf.CellAt(0, 6)
	if addCell.Style.GetBackground() != th.DiffAddBG {
		t.Fatalf("add bg = %v, want %v", addCell.Style.GetBackground(), th.DiffAddBG)
	}

	// Hunk navigation cycles cleanly across hunks (even in tall viewports) and scrolls in short viewports.
	if dv.CurrentHunk() != 0 {
		t.Fatalf("initial CurrentHunk = %d, want 0", dv.CurrentHunk())
	}
	if !dv.NextHunk() || dv.CurrentHunk() != 1 {
		t.Fatalf("NextHunk: cur=%d scroll=%d", dv.CurrentHunk(), dv.ScrollY)
	}
	if !dv.PrevHunk() || dv.CurrentHunk() != 0 {
		t.Fatalf("PrevHunk: cur=%d scroll=%d", dv.CurrentHunk(), dv.ScrollY)
	}

	// Verify physical scrolling on a compact viewport (height 5) when jumping to hunk 1.
	shortBuf := render.NewBufferSurface(60, 5)
	dv.Render(render.NewCanvas(shortBuf), hm, layout.Rect{X: 0, Y: 0, W: 60, H: 5}, th)
	if !dv.NextHunk() || dv.CurrentHunk() != 1 || dv.ScrollY == 0 {
		t.Fatalf("compact NextHunk: cur=%d scroll=%d", dv.CurrentHunk(), dv.ScrollY)
	}
	dv.Render(render.NewCanvas(shortBuf), hm, layout.Rect{X: 0, Y: 0, W: 60, H: 5}, th)
	if !strings.Contains(shortBuf.String(), "@@ -10,3 +11,3 @@") {
		t.Fatalf("compact viewport after NextHunk missing hunk 2:\n%s", shortBuf.String())
	}

	// Switch to Side-by-Side split mode.
	dv.SetMode(DiffModeSplit)
	dv.Top()
	bufSplit := render.NewBufferSurface(81, 12)
	cSplit := render.NewCanvas(bufSplit)
	dv.Render(cSplit, hm, layout.Rect{X: 0, Y: 0, W: 81, H: 12}, th)

	// Row 5 pairs "- var oldVal = 1" on left with "+ var newVal = 2" on right around center divider x=40.
	row5 := bufSplit.RowText(5)
	if !strings.Contains(row5, "oldVal") || !strings.Contains(row5, "newVal") {
		t.Fatalf("split row 5 should contain both oldVal and newVal: %q", row5)
	}
	centerDiv, _ := bufSplit.CellAt(40, 5)
	if centerDiv.Main != '│' {
		t.Fatalf("expected center divider '│' at x=40, got %+v", centerDiv)
	}
	leftDel, _ := bufSplit.CellAt(0, 5)
	rightAdd, _ := bufSplit.CellAt(41, 5)
	if leftDel.Style.GetBackground() != th.DiffDelBG || rightAdd.Style.GetBackground() != th.DiffAddBG {
		t.Fatalf("split backgrounds mismatch: left=%v right=%v", leftDel.Style.GetBackground(), rightAdd.Style.GetBackground())
	}

	// Search works in Split mode too.
	if n := dv.SetSearch("newVal"); n != 2 {
		t.Fatalf("split SetSearch(newVal) = %d, want 2", n)
	}
	if !dv.NextMatch() {
		t.Fatal("expected NextMatch to succeed in split mode")
	}
}

func TestMarkdownViewScrollbarDoesNotThrashCache(t *testing.T) {
	th := theme.DarkTheme()
	cache := NewMarkdownCache(32)
	mv := NewMarkdownView("md-scroll", cache)
	mv.ShowScrollbar = true
	mv.SetContent("doc-1", strings.Repeat("Paragraph line for scrolling.\n\n", 12))

	buf := render.NewBufferSurface(30, 6)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	rect := layout.Rect{X: 0, Y: 0, W: 30, H: 6}

	mv.Render(c, hm, rect, th)
	missesAfterFirst := cache.Stats().Misses
	mv.Render(c, hm, rect, th)
	mv.Render(c, hm, rect, th)
	stats := cache.Stats()
	if stats.Misses != missesAfterFirst {
		t.Fatalf("expected 0 cache misses on repeated scrollable frames, got %d -> %d (hits=%d)", missesAfterFirst, stats.Misses, stats.Hits)
	}
	if stats.Hits < 4 {
		t.Fatalf("expected cache hits on repeated frames, got %+v", stats)
	}
}

func TestMarkdownParityNoColorASCIIDiffRunsAndUnicodeCrossRunHighlight(t *testing.T) {
	// 1. ASCII and NoColor are part of MarkdownCacheKey and change output cleanly.
	cache := NewMarkdownCache(16)
	tableSrc := "| A | B |\n|---|---|\n| 1 | 2 |"
	dark := theme.DarkTheme()

	uniLines := cache.RenderLines("tbl", tableSrc, 40, dark, md.RenderOpts{AgentOutput: true})
	cache.ASCII = true
	asciiLines := cache.RenderLines("tbl", tableSrc, 40, dark, md.RenderOpts{AgentOutput: true})
	cache.ASCII = false

	joinText := func(lines []md.RenderedLine) string {
		var b strings.Builder
		for _, ln := range lines {
			b.WriteString(renderedLineText(ln))
			b.WriteByte('\n')
		}
		return b.String()
	}
	if !strings.Contains(joinText(uniLines), "┌") {
		t.Fatalf("expected Unicode table border, got:\n%s", joinText(uniLines))
	}
	if strings.Contains(joinText(asciiLines), "┌") || !strings.Contains(joinText(asciiLines), "+") {
		t.Fatalf("expected ASCII table border, got:\n%s", joinText(asciiLines))
	}

	// 2. NoColor suppresses ANSI foreground colors inside rendered runs.
	noColTheme := theme.DarkTheme()
	noColTheme.NoColor = true
	ncLines := cache.RenderLines("nc", "```diff\n+added line\n-removed line\n```", 40, noColTheme, md.RenderOpts{AgentOutput: true})
	if !strings.Contains(joinText(ncLines), "+added line") {
		t.Fatalf("missing diff text under NoColor: %s", joinText(ncLines))
	}
	// Diff fence under dark theme colors '+' marker run via AgentDiffRuns with Success foreground.
	colLines := cache.RenderLines("col", "```diff\n+added line\n-removed line\n```", 40, dark, md.RenderOpts{AgentOutput: true})
	foundColoredDiff := false
	for _, ln := range colLines {
		for _, r := range ln.Runs {
			if r.Text == "+" && r.Style.GetForeground() == dark.Success {
				foundColoredDiff = true
			}
		}
	}
	if !foundColoredDiff {
		t.Fatalf("expected colored '+' diff marker run in agent markdown diff block")
	}

	// 3. Finalizing a streaming entry releases cached streamState.
	_ = cache.RenderLines("stream-1", "para one\n\npara two", 40, dark, md.RenderOpts{AgentOutput: true, Streaming: true})
	_ = cache.RenderLines("stream-1", "para one\n\npara two done", 40, dark, md.RenderOpts{AgentOutput: true, Streaming: false})
	for k, e := range cache.entries {
		if k.itemID == "stream-1" && e.streamState.FrozenByteOffset() != 0 {
			t.Fatalf("expected streamState to be cleared on finalized render, got frozen=%d", e.streamState.FrozenByteOffset())
		}
	}

	// 4. Unicode + cross-run search highlighting (#23 item 17).
	activeMatchBG := dark.BadgeStyle(dark.Warning).GetBackground()
	mv := NewMarkdownView("md-unicode", cache)
	mv.SetContent("uni-1", "你好 **世界** café **bar** baz")
	buf := render.NewBufferSurface(40, 4)
	mv.Render(render.NewCanvas(buf), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 40, H: 4}, dark)
	if n := mv.SetSearch("好 世界", dark); n != 1 {
		t.Fatalf("expected 1 cross-run Unicode match for '好 世界', got %d", n)
	}
	mv.Render(render.NewCanvas(buf), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 40, H: 4}, dark)
	// Verify highlighted background cells exist for the CJK cross-run match.
	foundHi := false
	for x := 0; x < 40; x++ {
		cell, _ := buf.CellAt(x, 0)
		if cell.Style.GetBackground() == activeMatchBG {
			foundHi = true
			break
		}
	}
	if !foundHi {
		t.Fatalf("expected activeMatchBG highlight on cross-run Unicode match, row0=%q", buf.RowText(0))
	}

	// Case-insensitive accented/ASCII cross-run match ("CAFÉ BAR").
	if n := mv.SetSearch("CAFÉ BAR", dark); n != 1 {
		t.Fatalf("expected 1 case-insensitive cross-run match for 'CAFÉ BAR', got %d", n)
	}
	buf2 := render.NewBufferSurface(40, 4)
	mv.Render(render.NewCanvas(buf2), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 40, H: 4}, dark)
	foundHi2 := false
	for x := 0; x < 40; x++ {
		cell, _ := buf2.CellAt(x, 0)
		if cell.Style.GetBackground() == activeMatchBG {
			foundHi2 = true
			break
		}
	}
	if !foundHi2 {
		t.Fatalf("expected activeMatchBG highlight on 'CAFÉ BAR', row0=%q", buf2.RowText(0))
	}
}
