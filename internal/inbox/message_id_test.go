package inbox

import (
	"path/filepath"
	"testing"
)

func TestMessageIDFormatParseGetUnackDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 50)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	m1, err := st.Post(Message{From: "claude", To: "human", Kind: "message", Title: "first", PaneTag: "1a"})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := st.Post(Message{From: "codex", To: "human", Kind: "message", Title: "second", ReplyTo: m1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if m1.DisplayID() != "M001" || m2.DisplayID() != "M002" {
		t.Fatalf("unexpected display IDs: %q, %q", m1.DisplayID(), m2.DisplayID())
	}
	for _, raw := range []string{"M001", "m001", "M-001", "M1", "msg-1", "#1", "1"} {
		got, err := ParseMessageID(raw)
		if err != nil || got != 1 {
			t.Fatalf("ParseMessageID(%q) = (%d, %v), want (1, nil)", raw, got, err)
		}
	}
	if _, err := ParseMessageID("0"); err == nil {
		t.Fatal("expected error for id 0")
	}

	// Get by ID
	got, ok := st.Get(m2.ID)
	if !ok || got.ReplyTo != m1.ID || got.DisplayID() != "M002" {
		t.Fatalf("Get(2) = (%+v, %v)", got, ok)
	}

	// Ack & Unack by ID
	if n, err := st.Ack("human", 0, []uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Ack: n=%d err=%v", n, err)
	}
	if g1, _ := st.Get(m1.ID); !g1.IsReadBy("human") {
		t.Fatal("expected M001 read after Ack")
	}
	if n, err := st.Unack("human", []uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Unack: n=%d err=%v", n, err)
	}
	if g1, _ := st.Get(m1.ID); g1.IsReadBy("human") {
		t.Fatal("expected M001 unread after Unack")
	}

	// Delete single message by ID and verify persistence across reload
	if n, err := st.Delete([]uint64{m1.ID}); err != nil || n != 1 {
		t.Fatalf("Delete: n=%d err=%v", n, err)
	}
	reloaded, err := Open(path, 50)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if _, ok := reloaded.Get(m1.ID); ok {
		t.Fatal("expected M001 deleted after reload")
	}
	if g2, ok := reloaded.Get(m2.ID); !ok || g2.DisplayID() != "M002" {
		t.Fatalf("expected M002 preserved after reload, got (%+v, %v)", g2, ok)
	}
}

func TestInboxValidationTruncationNotFoundAckAndTagAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.jsonl")
	st, err := Open(path, 50)
	if err != nil {
		t.Fatal(err)
	}

	// BUG-5: invalid kind rejected; valid kinds accepted.
	if _, err := st.Post(Message{From: "claude", Kind: "bogus_kind", Title: "nope"}); err == nil {
		t.Fatal("expected invalid kind to fail")
	}
	if _, err := st.Post(Message{From: "terminal", Kind: "alert", Title: "ok alert"}); err != nil {
		t.Fatalf("expected alert kind to succeed, got %v", err)
	}

	// BUG-10: title & body truncation strictly within maxTitleBytes (160) & maxBodyBytes (4096) bytes.
	longASCII := make([]byte, 300)
	for i := range longASCII {
		longASCII[i] = 'a'
	}
	longBody := make([]byte, 5000)
	for i := range longBody {
		longBody[i] = 'b'
	}
	mLong, err := st.Post(Message{From: "claude", Title: string(longASCII), Body: string(longBody)})
	if err != nil {
		t.Fatal(err)
	}
	if len(mLong.Title) > maxTitleBytes {
		t.Fatalf("expected title bytes <= %d, got %d", maxTitleBytes, len(mLong.Title))
	}
	if len(mLong.Body) > maxBodyBytes {
		t.Fatalf("expected body bytes <= %d, got %d", maxBodyBytes, len(mLong.Body))
	}
	// Multi-byte UTF-8 boundary check.
	longZH := ""
	for i := 0; i < 80; i++ {
		longZH += "测"
	}
	mZH, err := st.Post(Message{From: "claude", Title: longZH})
	if err != nil {
		t.Fatal(err)
	}
	if len(mZH.Title) > maxTitleBytes {
		t.Fatalf("expected UTF-8 title bytes <= %d, got %d", maxTitleBytes, len(mZH.Title))
	}

	// BUG-7 & BUG-3: Ack, Unack, and Delete on non-existent ID 99999 all return not-found error.
	if _, err := st.Ack("human", 0, []uint64{99999}); err == nil {
		t.Fatal("expected Ack on non-existent ID 99999 to return error")
	}
	if _, err := st.Unack("human", []uint64{99999}); err == nil {
		t.Fatal("expected Unack on non-existent ID 99999 to return error")
	}
	if _, err := st.Delete([]uint64{99999}); err == nil {
		t.Fatal("expected Delete on non-existent ID 99999 to return error")
	}

	// BUG-4: ListWithMeta reports total & truncated accurately.
	msgs, total, truncated := st.ListWithMeta(Filter{Limit: 2})
	if len(msgs) != 2 || total < 3 || !truncated {
		t.Fatalf("expected ListWithMeta(Limit=2) truncated with total>=3, got len=%d total=%d truncated=%v", len(msgs), total, truncated)
	}

	// Req #1: DirectToAny & ToAny match pane tags like "1b" or "%3".
	mTag, err := st.Post(Message{From: "dodo", To: "@1b", Title: "for pane 1b"})
	if err != nil {
		t.Fatal(err)
	}
	matched := st.List(Filter{DirectToAny: []string{"claude", "1b", "%3"}})
	if len(matched) != 1 || matched[0].ID != mTag.ID {
		t.Fatalf("expected DirectToAny to match @1b message, got %+v", matched)
	}
}
