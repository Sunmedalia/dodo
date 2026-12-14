package acp

import (
	"strings"
	"testing"
	"time"
)

func TestSearchSessionRecords(t *testing.T) {
	baseDir := t.TempDir()
	now := time.Now()
	if err := SaveSessionRecord(baseDir, SessionRecord{
		SessionID:    "acp-1",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		WorkspaceKey: "/repo/a",
		Title:        "Fix gRPC deadline exceeded",
		UpdatedAt:    now,
		Messages: []SessionPreviewMessage{
			{Role: "user", Text: "Why is gRPC streaming timing out?", Timestamp: now},
			{Role: "assistant", Text: "Keepalive ping interval was shorter than server minimum.", Timestamp: now},
		},
	}); err != nil {
		t.Fatalf("SaveSessionRecord: %v", err)
	}

	hits, err := SearchSessionRecords(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: "/repo/a",
		Query:        "keepalive ping",
	})
	if err != nil || len(hits) != 1 || hits[0].SessionID != "acp-1" || hits[0].MatchedRole != "assistant" {
		t.Fatalf("unexpected ACP search hits: %+v err=%v", hits, err)
	}

	noHits, err := SearchSessionRecords(SessionSearchOptions{
		BaseDir:      baseDir,
		WorkspaceKey: "/repo/other",
		Query:        "keepalive",
	})
	if err != nil || len(noHits) != 0 {
		t.Fatalf("expected 0 hits in unrelated workspace, got %+v err=%v", noHits, err)
	}

	allHits, err := SearchSessionRecords(SessionSearchOptions{
		BaseDir:       baseDir,
		AllWorkspaces: true,
		Query:         `gRPC\s+streaming`,
		Regex:         true,
		Role:          "user",
	})
	if err != nil || len(allHits) != 1 || allHits[0].SessionID != "acp-1" {
		t.Fatalf("expected regex all-workspace ACP hit, got %+v err=%v", allHits, err)
	}
}

func TestACPCenteredSnippetWithHeavyWhitespace(t *testing.T) {
	prefix := strings.Repeat("        \n\n    alpha\n", 30)
	target := "ACP_NEEDLE_99"
	suffix := strings.Repeat("   beta\n", 30)
	text := prefix + target + suffix
	idx := strings.Index(text, target)
	snippet := acpCenteredSnippet(text, idx, 120)
	if !strings.Contains(snippet, target) {
		t.Fatalf("expected snippet to contain %q, got %q", target, snippet)
	}
}
