package md

import (
	"strings"
	"testing"

	"dodo/internal/syntax"

	"github.com/gdamore/tcell/v3"
)

func testCallbacks(baseFg, mutedFg tcell.Color) Callbacks {
	return Callbacks{
		SyntaxStyle: func(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
			return tcell.StyleDefault.Foreground(baseFg).Background(bg)
		},
		AgentSyntaxStyle: func(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
			return tcell.StyleDefault.Foreground(mutedFg).Background(bg)
		},
		AgentDiffRuns: func(line string, base tcell.Style) []StyledRun {
			return []StyledRun{{Text: line, Style: base}}
		},
		DotSep: " · ",
	}
}

func TestStreamingParityAndFrozenBlocks(t *testing.T) {
	doc := "# Heading\n\nParagraph one.\n\n```go\npackage main\nfunc main() {}\n```\n\nFinal tail line."
	pal := Palette{
		FG:     tcell.NewRGBColor(0xEE, 0xEE, 0xEE),
		Muted:  tcell.NewRGBColor(0x88, 0x88, 0x88),
		Accent: tcell.NewRGBColor(0x3B, 0x82, 0xF6),
		CodeBG: tcell.NewRGBColor(0x1E, 0x1E, 0x1E),
	}
	r := NewRenderer(pal, Styles{}, testCallbacks(pal.Accent, pal.Muted), true)
	var st StreamingState
	var got []RenderedLine
	for _, end := range []int{20, 48, len(doc)} {
		got = r.Render(doc[:end], 60, RenderOpts{AgentOutput: true, Streaming: true}, &st)
	}
	want := r.Render(doc, 60, RenderOpts{AgentOutput: true, Streaming: true}, nil)
	if len(got) != len(want) {
		t.Fatalf("line count mismatch: got %d want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Text != want[i].Text {
			t.Fatalf("line %d mismatch: got %q want %q", i, got[i].Text, want[i].Text)
		}
	}
	if st.FrozenByteOffset() == 0 {
		t.Fatal("expected FrozenByteOffset > 0 after closed blocks")
	}
}

func TestExtractCodeBlocksAndTableCells(t *testing.T) {
	src := "```go\nfmt.Println(1)\n```\n\ntext\n\n```sh\necho ok\n```\n"
	blocks := ExtractAllCodeBlocks(src)
	if len(blocks) != 2 || blocks[0].Lang != "go" || blocks[1].Lang != "sh" {
		t.Fatalf("unexpected blocks: %+v", blocks)
	}
	lang, code, ok := ExtractLastCodeBlock(src)
	if !ok || lang != "sh" || !strings.Contains(code, "echo ok") {
		t.Fatalf("ExtractLastCodeBlock = (%q, %q, %v)", lang, code, ok)
	}
	cells := SplitTableCells(`| a \| b | c |`)
	if len(cells) != 2 || cells[0] != "a | b" || cells[1] != "c" {
		t.Fatalf("SplitTableCells = %#v", cells)
	}
}

func TestNilCallbacksDoNotPanic(t *testing.T) {
	r := NewRenderer(Palette{}, Styles{}, Callbacks{}, true)
	doc := "```go\npackage main\nfunc main() {}\n```\n\n```diff\n+added\n context\n-removed\n```\n"
	lines := r.Render(doc, 60, RenderOpts{AgentOutput: true}, nil)
	if len(lines) == 0 {
		t.Fatal("expected rendered lines with empty Callbacks")
	}
}
