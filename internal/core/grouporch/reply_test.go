package grouporch

import (
	"strings"
	"testing"

	o "dodo/internal/orchestration"
)

func TestMarkedGroupReplyAndPassParsing(t *testing.T) {
	id := "gdsp_test123"

	screen := "header\n• BEGIN-" + id + "\n  first\n\n    second\n  END-" + id + "\n› Ask Codex"
	if got := MarkedGroupReply(id, "", screen); got != "first\n\n  second" {
		t.Fatalf("MarkedGroupReply = %q, want %q", got, "first\n\n  second")
	}
	// Duplicate completed replies remain ambiguous and must be rejected.
	if got := MarkedGroupReply(id, "", screen+"\n"+screen); got != "" {
		t.Fatalf("expected ambiguous double reply rejected, got %q", got)
	}

	// Prompt echo without answer must be ignored.
	echo := `<group_context dispatch="` + id + `">` + "\nDodo captures your final answer between BEGIN-" + id + " and END-" + id + "\n</group_context>\n› Ask Codex"
	if got := MarkedGroupReply(id, "", echo); got != "" {
		t.Fatalf("prompt echo leaked: %q", got)
	}

	// Pass marker parsing.
	if reason, ok := ParseMarkedGroupPass(id, "", "PASS-"+id); !ok || reason != "" {
		t.Fatalf("bare PASS = (%q, %v), want ('', true)", reason, ok)
	}
	if reason, ok := ParseMarkedGroupPass(id, "", "• PASS-"+id+": already answered by @claude"); !ok || reason != "already answered by @claude" {
		t.Fatalf("reason PASS = (%q, %v)", reason, ok)
	}
	both := "BEGIN-" + id + "\nactual reply\nEND-" + id + "\nPASS-" + id + ": ignored"
	if _, ok := ParseMarkedGroupPass(id, "", both); ok {
		t.Fatal("BEGIN/END must win over PASS in same turn")
	}
	if !hasMarkedGroupOutcome(id, "", both) {
		t.Fatal("expected hasMarkedGroupOutcome=true when BEGIN/END present")
	}
	// Duplicate pass from before screen must be ignored.
	if _, ok := ParseMarkedGroupPass(id, "PASS-"+id, "PASS-"+id); ok {
		t.Fatal("expected pre-existing PASS to be ignored")
	}
	// Complete pass requires idle Codex prompt footer.
	streaming := "• PASS-" + id + ": outside my role\nworking... esc to interrupt"
	if _, ok := ParseMarkedGroupPassComplete(id, "", streaming); ok {
		t.Fatal("expected streaming pass to wait for idle footer")
	}
	finished := "• PASS-" + id + ": outside my role\n› Ask Codex"
	if reason, ok := ParseMarkedGroupPassComplete(id, "", finished); !ok || reason != "outside my role" {
		t.Fatalf("expected finished pass = ('outside my role', true), got (%q, %v)", reason, ok)
	}
}

func TestExtractExternalLiveActivity(t *testing.T) {
	before := "› Ask Codex\n"
	after := before + `<group_context dispatch="gdsp_1">hi</group_context>` + "\n• Thinking about concurrency locks in dispatcher\n› esc to interrupt\n"
	if got := ExtractExternalLiveActivity("gdsp_1", "codex", before, after); got != "Thinking about concurrency locks in dispatcher" {
		t.Fatalf("ExtractExternalLiveActivity = %q", got)
	}
	if got := ExtractExternalLiveActivity("gdsp_1", "codex", before, before); got != "" {
		t.Fatalf("unchanged screen should yield empty activity, got %q", got)
	}
}

func TestResetCompactCommandsAndTaskFeedbackFormatting(t *testing.T) {
	if got := GroupResetCommand("codex"); got != "/new" {
		t.Fatalf("GroupResetCommand(codex) = %q, want /new", got)
	}
	if got := GroupResetCommand("claude"); got != "/clear" {
		t.Fatalf("GroupResetCommand(claude) = %q, want /clear", got)
	}
	if got := GroupCompactCommand("gemini"); got != "/compress" {
		t.Fatalf("GroupCompactCommand(gemini) = %q, want /compress", got)
	}
	if got := GroupCompactCommand("claude"); got != "/compact" {
		t.Fatalf("GroupCompactCommand(claude) = %q, want /compact", got)
	}
	if got := GroupCompactCommand("unknown"); got != "" {
		t.Fatalf("GroupCompactCommand(unknown) = %q, want empty", got)
	}

	raw := strings.Join([]string{
		" a.go | 2 +-",
		" b.go | 4 ++--",
		" c.go | 6 +++---",
		" d.go | 8 ++++----",
		" e.go | 10 +++++-----",
		" f.go | 12 ++++++------",
		" 6 files changed, 21 insertions(+), 21 deletions(-)",
	}, "\n")
	stat := TruncateDiffStat(raw, 5, 500)
	if !strings.Contains(stat, "...") || !strings.Contains(stat, "6 files changed") {
		t.Fatalf("unexpected truncated stat:\n%s", stat)
	}

	var svc *Service
	body := svc.BuildGroupTaskFeedbackBody("run_1", &o.Task{
		ID:     "task_1",
		Agent:  "codex",
		Status: "blocked",
		Reason: "permission",
	}, "")
	for _, want := range []string{"Worker blocked", "run_1", "task_1", "permission approval", "/tasks"} {
		if !strings.Contains(body, want) {
			t.Fatalf("feedback body missing %q:\n%s", want, body)
		}
	}
}
