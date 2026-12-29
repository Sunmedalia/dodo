package bot

import (
	"strings"
	"testing"
)

func TestComputeDeltaTextHandlesAppendAndScroll(t *testing.T) {
	before := "\x1b[32m$ echo hi\x1b[0m\nhi\n$ "
	after := "\x1b[32m$ echo hi\x1b[0m\nhi\n$ ls\nfoo.go\nbar.go\n$ "
	delta := ComputeDeltaText(before, after)
	want := "ls\nfoo.go\nbar.go\n$"
	if delta != want {
		t.Fatalf("append delta = %q, want %q", delta, want)
	}

	// Scrolled buffer where line 1 scrolled off top.
	scrolledBefore := "line1\nline2\nline3\n"
	scrolledAfter := "line2\nline3\nline4\nline5\n"
	if got := ComputeDeltaText(scrolledBefore, scrolledAfter); got != "line4\nline5" {
		t.Fatalf("scrolled delta = %q, want %q", got, "line4\\nline5")
	}
}

func TestExtractHarnessReplyStripsChromeEchoAndKeepsMarkdown(t *testing.T) {
	before := "" +
		"╭────────────────────────────╮\n" +
		"│ ❯                          │\n" +
		"╰────────────────────────────╯\n" +
		"  ? for shortcuts   bypass permissions on\n"

	after := "" +
		"❯ list the workspaces cleanly\n\n" +
		"● ## Workspaces\n\n" +
		"- **w1** (`main`) — idle\n" +
		"- **w2** (`feat/bot`) — running\n\n" +
		"```bash\n" +
		"dodo mux ls\n" +
		"```\n" +
		"╭────────────────────────────╮\n" +
		"│ ›                          │\n" +
		"╰────────────────────────────╯\n" +
		"  esc to interrupt   42% context left\n"

	got := ExtractHarnessReply(before, after, "list the workspaces cleanly")
	want := "## Workspaces\n\n- **w1** (`main`) — idle\n- **w2** (`feat/bot`) — running\n\n```bash\ndodo mux ls\n```"
	if got != want {
		t.Fatalf("ExtractHarnessReply mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestExtractHarnessReplyStripsBootstrapContext(t *testing.T) {
	prompt := "<dodo_bot_context>\nBot Name: Codex\n</dodo_bot_context>\nWhat panes exist?"
	before := "Ready\n›\n"
	after := "Ready\n> <dodo_bot_context>\n> Bot Name: Codex\n> </dodo_bot_context>\n> What panes exist?\n\nOnly **w1:t1:p1** is active.\n›\n"
	got := ExtractHarnessReply(before, after, prompt)
	want := "Only **w1:t1:p1** is active."
	if got != want {
		t.Fatalf("ExtractHarnessReply context strip = %q, want %q", got, want)
	}
}

func TestExtractHarnessReplyMultiHarnessChromeAndPastes(t *testing.T) {
	cases := []struct {
		name   string
		before string
		after  string
		prompt string
		want   string
	}{
		{
			name:   "codex_context_left_footer",
			before: "╭──────────────────────╮\n│ ›                    │\n╰──────────────────────╯\n  87% context left   gpt-5.4 high · ? for help\n",
			after:  "› summarize build\n\n• Build passed cleanly with zero warnings.\n\n╭──────────────────────╮\n│ ›                    │\n╰──────────────────────╯\n  84% context left   gpt-5.4 high · ? for help\n",
			prompt: "summarize build",
			want:   "Build passed cleanly with zero warnings.",
		},
		{
			name:   "opencode_altscreen_footer",
			before: "Ask anything...\n  tab switch agent   ctrl+p commands\n",
			after:  "> explain main\n\nMain initializes the kernel and starts the mux server.\n\nAsk anything...\n  tab switch agent   ctrl+p commands\n",
			prompt: "explain main",
			want:   "Main initializes the kernel and starts the mux server.",
		},
		{
			name:   "gemini_footer",
			before: "Using: 1 GEMINI.md\n> Type your message\nno sandbox (see /docs)\n",
			after:  "Using: 1 GEMINI.md\n> check tests\n\nAll 42 unit tests passed.\n\nno sandbox (see /docs)\n",
			prompt: "check tests",
			want:   "All 42 unit tests passed.",
		},
		{
			name:   "folded_paste_pill_stripped",
			before: "› \n",
			after:  "› [Pasted text #1 +6 lines]\n\nHere is the refactored handler.\n› \n",
			prompt: "line1\nline2\nline3\nline4\nline5\nline6\nline7",
			want:   "Here is the refactored handler.",
		},
		{
			name:   "turn2_identical_short_reply",
			before: "› say ok\nok\n› \n",
			after:  "› say ok\nok\n› say ok again\nok\n› \n",
			prompt: "say ok again",
			want:   "ok",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractHarnessReply(tc.before, tc.after, tc.prompt)
			if got != tc.want {
				t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestExtractLiveActivity(t *testing.T) {
	before := "›\n  esc to interrupt\n"
	after := "›\n  Working on indexing\n  ⠋ Running grep -rn bot\n  esc to interrupt\n"
	got := ExtractLiveActivity(before, after, "")
	if got == "" {
		t.Fatal("expected non-empty live activity from busy harness screen")
	}
	if !strings.Contains(got, "Running grep") && !strings.Contains(got, "Working on indexing") {
		t.Fatalf("unexpected live activity: %q", got)
	}
}

func TestExtractHarnessReplyPreservesProseMentioningShortcuts(t *testing.T) {
	before := "›\n"
	after := "› summarize shortcuts\n\nUse Ctrl+P to open files.\nPress Shift+Tab to dedent.\nPress Ctrl+C to copy in the editor.\n\n╭──────────────────────╮\n│ ›                    │\n╰──────────────────────╯\n  tab switch agent   ctrl+p commands\n"
	got := ExtractHarnessReply(before, after, "summarize shortcuts")
	want := "Use Ctrl+P to open files.\nPress Shift+Tab to dedent.\nPress Ctrl+C to copy in the editor."
	if got != want {
		t.Fatalf("ExtractHarnessReply stripped legitimate prose:\ngot:\n%q\nwant:\n%q", got, want)
	}
}
