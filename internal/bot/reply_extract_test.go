package bot

import (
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
