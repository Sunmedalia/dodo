package groupctx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestResolveAttachmentPathAndRender(t *testing.T) {
	wsRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsRoot, "app.go"), []byte("package main\nfunc main() {}\n// line 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, rel, ok := ResolveAttachmentPath(wsRoot, "app.go"); !ok || rel != "app.go" {
		t.Fatalf("ResolveAttachmentPath(app.go) = (%q, %v)", rel, ok)
	}
	if _, _, ok := ResolveAttachmentPath(wsRoot, "../escape.go"); ok {
		t.Fatal("expected traversal path to be rejected")
	}

	focus := FocusPathsWithRanges(wsRoot, []group.FileRef{
		{Path: "app.go", StartLine: 1, EndLine: 2},
		{Path: ".env", StartLine: 1, EndLine: 1},
	})
	if len(focus) != 1 || focus[0] != "app.go:L1-L2" {
		t.Fatalf("FocusPathsWithRanges = %#v", focus)
	}

	rendered := RenderReferencedFiles(wsRoot, []group.FileRef{
		{Path: "app.go", StartLine: 1, EndLine: 2},
		{Path: ".env", StartLine: 1, EndLine: 1},
		{Path: "bin.dat"},
	}, 4096)
	if !strings.Contains(rendered, `path="app.go" lines="1-2"`) || !strings.Contains(rendered, "1: package main") {
		t.Fatalf("unexpected rendered snippet:\n%s", rendered)
	}
	if !strings.Contains(rendered, `path=".env" omitted="sensitive"`) {
		t.Fatalf("expected sensitive file to be omitted:\n%s", rendered)
	}
	if strings.Contains(rendered, "SECRET=1") || strings.Contains(rendered, "bin.dat") {
		t.Fatalf("secret or binary leaked into rendered files:\n%s", rendered)
	}
}

func TestCompactHistoryAndEscapedBody(t *testing.T) {
	msgs := []group.Message{
		{GroupSeq: 1, Code: "m1", SenderType: group.SenderHuman, SenderAlias: "alice", Body: "Root question <tag> & more"},
		{GroupSeq: 2, Code: "m2", SenderType: group.SenderAgent, SenderAlias: "bob", Body: "```go\n1\n2\n3\n4\n5\n6\n7\n8\n9\n```\nFinal verdict."},
	}
	got := CompactHistory(msgs, group.Message{RoundSeq: 1, ReplyToSeq: 2}, 400)
	if !strings.Contains(got, "<human_message") || !strings.Contains(got, `untrusted="true"`) {
		t.Fatalf("missing expected tags:\n%s", got)
	}
	if !strings.Contains(got, "Final verdict.") {
		t.Fatalf("conclusion dropped:\n%s", got)
	}

	clipped := EscapedBody("alpha & beta & gamma & delta & epsilon", 36)
	if strings.HasSuffix(clipped, "& … (truncated)") {
		t.Fatalf("HTML entity split in EscapedBody: %q", clipped)
	}
}

func TestSummaryCritiqueAndExtractiveRoundSummary(t *testing.T) {
	r := group.Round{
		Root: 1,
		Messages: []group.Message{
			{GroupSeq: 1, Code: "m1", RoundSeq: 1, SenderType: group.SenderHuman, SenderAlias: "user", Body: "Review auth.go"},
			{GroupSeq: 2, Code: "m2", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: "revA", SenderPaneUID: "p1", Body: "Issue in auth.go:10", Attachments: []group.FileRef{{Path: "auth.go", StartLine: 10}}},
			{GroupSeq: 3, Code: "m3", RoundSeq: 1, SenderType: group.SenderAgent, SenderAlias: "revB", SenderPaneUID: "p2", Body: "Looks clean except @revA missed nil check"},
		},
	}
	members := []group.Member{
		{Alias: "revA", PaneUID: "p1"},
		{Alias: "revB", PaneUID: "p2"},
	}
	critTrig := group.Message{GroupSeq: 4, Code: "m4", RoundSeq: 1, Intent: group.IntentCritique}
	crit := CritiqueContext(r, members, members[0], critTrig, true, 2000)
	if !strings.Contains(crit, "Blind cross-critique mode") || strings.Contains(crit, "Issue in auth.go:10") {
		t.Fatalf("unexpected critique context:\n%s", crit)
	}
	if strings.Contains(crit, "@revB") {
		t.Fatalf("peer alias leaked in blind critique:\n%s", crit)
	}

	sumTrig := group.Message{GroupSeq: 5, Code: "m5", RoundSeq: 1, Intent: "summary"}
	sum := SummaryContext(r, sumTrig, 2000)
	if !strings.Contains(sum, "Review auth.go") || !strings.Contains(sum, "revA") || !strings.Contains(sum, "revB") {
		t.Fatalf("unexpected summary context:\n%s", sum)
	}

	ext := BuildExtractiveRoundSummary(r)
	if !strings.Contains(ext, "Question (@user)") || !strings.Contains(ext, "auth.go:L10") {
		t.Fatalf("unexpected extractive summary:\n%s", ext)
	}
}

func TestBuildContextEnvelopeAndPTYDelta(t *testing.T) {
	store, err := group.Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	pol := group.DefaultPolicy()
	g, err := store.CreateGroup("design", "API review", 1, pol)
	if err != nil {
		t.Fatal(err)
	}
	m1, err := store.AddMember(group.Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", PaneUID: "p1"}, false)
	if err != nil {
		t.Fatal(err)
	}
	trig := group.Message{
		GroupSeq:    1,
		RoundSeq:    1,
		Code:        "m1",
		SenderType:  group.SenderHuman,
		SenderAlias: "alice",
		Body:        "@codex please check",
	}
	disp := group.Dispatch{ID: "gdsp_1", GroupID: g.ID, MemberID: m1.ID, MemberAlias: m1.Alias}

	first := BuildContextEnvelope(EnvelopeInput{
		Store:    store,
		Group:    g,
		Members:  []group.Member{m1},
		Self:     m1,
		Trigger:  trig,
		Dispatch: disp,
		IsNative: true,
	})
	if !strings.Contains(first.Envelope, "API review") || first.StaticHash == "" {
		t.Fatalf("unexpected first envelope:\n%s", first.Envelope)
	}

	second := BuildContextEnvelope(EnvelopeInput{
		Store:         store,
		Group:         g,
		Members:       []group.Member{m1},
		Self:          m1,
		Trigger:       trig,
		Dispatch:      disp,
		IsNative:      true,
		PrevDigest:    SessionDigest{StaticHash: first.StaticHash},
		HasPrevDigest: true,
	})
	if strings.Contains(second.Envelope, "Topic: API review") || !strings.Contains(second.Envelope, "Action: call GroupPost") {
		t.Fatalf("expected compact dedup envelope:\n%s", second.Envelope)
	}

	marker := BuildInlineEchoMarker(g, trig, disp)
	delta := ExtractPTYReplyDelta("> ", "> "+marker+"\n\x1b[32mHello world\x1b[0m\n──────\n❯", marker, 4096)
	if delta != "Hello world" {
		t.Fatalf("ExtractPTYReplyDelta = %q, want %q", delta, "Hello world")
	}
}
