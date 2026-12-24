package inbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExecuteToolRequestSendListAckAndCursors(t *testing.T) {
	inboxFile := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(inboxFile, DefaultMaxMessages)
	if err != nil {
		t.Fatal(err)
	}

	out, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{
		Action:  "send",
		To:      "claude",
		Message: "Ready for review",
	})
	if err != nil || !strings.Contains(out, "dodo -> claude") {
		t.Fatalf("send failed: %q err=%v", out, err)
	}

	listOut, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{
		Action:     "list",
		UnreadOnly: true,
	})
	if err != nil || !strings.Contains(listOut, "Ready for review") {
		t.Fatalf("list failed: %q err=%v", listOut, err)
	}

	// Ack with invalid ID 0 must fail and preserve unread state.
	if _, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "ack", IDs: []uint64{0}}); err == nil {
		t.Fatal("expected ack [0] to fail")
	}
	stillUnread, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "list", UnreadOnly: true})
	if err != nil || !strings.Contains(stillUnread, "Ready for review") {
		t.Fatalf("expected message still unread: %q err=%v", stillUnread, err)
	}

	ackOut, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "ack"})
	if err != nil || !strings.Contains(ackOut, "Marked 1 message(s)") {
		t.Fatalf("ack failed: %q err=%v", ackOut, err)
	}

	// Verify since_id, up_to_id, and message_id with generated msg_... IDs.
	out1, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	out2, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", Message: "second"})
	if err != nil {
		t.Fatal(err)
	}
	extractCode := func(text string) string {
		for _, tok := range strings.Fields(text) {
			if strings.HasPrefix(tok, "msg_") {
				return tok
			}
		}
		return ""
	}
	code1, code2 := extractCode(out1), extractCode(out2)
	if code1 == "" || code2 == "" || code1 == code2 {
		t.Fatalf("expected distinct msg_ codes, got %q and %q", code1, code2)
	}

	sinceOut, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "list", SinceRef: code1})
	if err != nil || strings.Contains(sinceOut, "first") || !strings.Contains(sinceOut, "second") {
		t.Fatalf("since_ref=%s expected only second, got %q err=%v", code1, sinceOut, err)
	}

	upToOut, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "ack", UpToRef: code1})
	if err != nil || !strings.Contains(upToOut, "Marked 1 message(s)") || !strings.Contains(upToOut, "1 remaining unread") {
		t.Fatalf("up_to_ref=%s failed: %q err=%v", code1, upToOut, err)
	}

	singleAck, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "ack", MessageRef: code2})
	if err != nil || !strings.Contains(singleAck, "Marked 1 message(s)") || !strings.Contains(singleAck, "0 remaining unread") {
		t.Fatalf("ack message_ref=%s failed: %q err=%v", code2, singleAck, err)
	}

	if _, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", ReplyToRef: "msg_000000000000", Message: "orphan"}); err == nil {
		t.Fatal("expected send with bogus reply_to to error")
	}

	// Unread list excludes broadcasts by default; include_broadcasts=true opts in.
	_, _ = ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "*", Kind: "done", Message: "turn broadcast"})
	_, _ = ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", Message: "direct task"})
	directUnread, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "list", UnreadOnly: true})
	if err != nil || !strings.Contains(directUnread, "direct task") || strings.Contains(directUnread, "turn broadcast") {
		t.Fatalf("expected unread_only to exclude broadcast by default, got %q err=%v", directUnread, err)
	}
	withBcast, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "list", UnreadOnly: true, IncludeBroadcasts: true})
	if err != nil || !strings.Contains(withBcast, "turn broadcast") || !strings.Contains(withBcast, "direct task") {
		t.Fatalf("expected include_broadcasts=true to include broadcast, got %q err=%v", withBcast, err)
	}

	// Supersedes replaces previous message in list by default.
	origOut, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", Message: "old typo"})
	if err != nil {
		t.Fatal(err)
	}
	origCode := extractCode(origOut)
	if _, err := ExecuteToolRequest(st, "dodo", 0, "", 0, ToolRequest{Action: "send", To: "claude", SupersedesRef: origCode, Message: "corrected body"}); err != nil {
		t.Fatalf("supersedes send failed: %v", err)
	}
	listed, err := ExecuteToolRequest(st, "claude", 0, "", 0, ToolRequest{Action: "list", UnreadOnly: true})
	if err != nil || strings.Contains(listed, "old typo") || !strings.Contains(listed, "corrected body") {
		t.Fatalf("expected superseded message hidden, got %q err=%v", listed, err)
	}
}
