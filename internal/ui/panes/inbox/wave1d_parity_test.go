package inbox_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/inbox"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func newParityInboxHarness(t *testing.T, msgs []appport.InboxMessage, width, height int) (*runtime.TestHarness, *fakeInboxPort, *adapter) {
	t.Helper()
	port := &fakeInboxPort{msgs: msgs}
	m := inbox.New("inbox-parity", 1, port)
	ad := &adapter{
		m: m,
		ctx: pane.Context{
			PaneUID:     "inbox-parity",
			WorkspaceID: 1,
			Focused:     true,
			Theme:       theme.DarkTheme(),
		},
	}
	ad.ctx.FocusPane = func(uid string) {
		ad.focused = append(ad.focused, uid)
	}
	th := runtime.NewTestHarness(ad, width, height)
	th.DrainCmds(context.Background())
	return th, port, ad
}

func TestWave1DHasPaneGuardDetailBracketsReplyPrefillAndAtAgent(t *testing.T) {
	now := time.Now()
	msgs := []appport.InboxMessage{
		{
			ID:          100,
			Code:        "INB-100",
			From:        "coder",
			To:          "human",
			WorkspaceID: 1,
			Workspace:   "dodo-repo",
			Kind:        "message",
			Title:       "Second Distinct Subject",
			Body:        "Line one unique\nLine two details",
			Timestamp:   now.Add(-time.Minute),
		},
		{
			ID:             101,
			Code:           "INB-101",
			From:           "human",
			To:             "human",
			WorkspaceID:    1,
			Workspace:      "dodo-repo",
			PaneID:         9,
			PaneRef:        "p9",
			PaneTag:        "pn_9",
			ReplyTo:        99,
			ReplyToCode:    "INB-099",
			SupersedesCode: "INB-098",
			Event:          "task.done",
			FilePath:       "cmd/main.go",
			Kind:           "done",
			Title:          "Exact Same Content",
			Body:           "Exact Same Content",
			Timestamp:      now,
		},
	}

	th, port, ad := newParityInboxHarness(t, msgs, 110, 26)
	paneLive := false
	ad.ctx.HasPane = func(string) bool { return paneLive }

	// 1. Pressing 'o' when HasPane returns false must warn and abort without calling FocusPane.
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	th.DrainCmds(context.Background())
	if len(ad.focused) != 0 {
		t.Fatalf("expected FocusPane NOT called when source pane closed, got %v", ad.focused)
	}

	// Enable HasPane -> 'o' jumps to the pane.
	paneLive = true
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	th.DrainCmds(context.Background())
	if len(ad.focused) != 1 {
		t.Fatalf("expected FocusPane called once when pane is live, got %v", ad.focused)
	}

	// 2. Detail view deduplicates Title == Body while Row 2 shows metadata tags.
	view := th.ViewText()
	if !strings.Contains(view, "INB-099") || !strings.Contains(view, "cmd/main.go") || !strings.Contains(view, "task.done") {
		t.Fatalf("expected Row 2 metadata tags (ReplyToCode/FilePath/Event) in view:\n%s", view)
	}
	if !strings.Contains(view, "Exact Same Content") {
		t.Fatalf("expected title in view:\n%s", view)
	}

	// 3. Detail '[' / ']' navigate prev/next message rather than switching categories.
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone) // focus detail side
	th.SendKey(tcell.KeyRune, ']', tcell.ModNone)
	viewAfterNext := th.ViewText()
	if !strings.Contains(viewAfterNext, "Second Distinct Subject") {
		t.Fatalf("expected ']' in detail focus to advance to message #2:\n%s", viewAfterNext)
	}
	if !strings.Contains(viewAfterNext, "Exact Same Content") {
		t.Fatalf("expected list category to remain unchanged on detail ']':\n%s", viewAfterNext)
	}
	th.SendKey(tcell.KeyRune, '[', tcell.ModNone)
	if strings.Contains(th.ViewText(), "Line one unique") {
		t.Fatalf("expected '[' in detail focus to move back to message #1:\n%s", th.ViewText())
	}

	// 4. '#ID' search query filters down to #100.
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone) // back to list focus
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "#100" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	idView := th.ViewText()
	if !strings.Contains(idView, "Second Distinct Subject") || strings.Contains(idView, "Exact Same Content") {
		t.Fatalf("expected '#100' search to match only ID 100:\n%s", idView)
	}
	// Clear search.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 5. Replying to a self-authored message must forbid prefilling "human" as recipient.
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	sentAfterHumanReply := len(port.sent)
	port.mu.Unlock()
	if sentAfterHumanReply != 0 {
		t.Fatalf("expected reply on human message not to send to prefilled human recipient, sent=%+v", port.sent)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 6. '@agent <msg>' in compose body with empty To routes recipient to "agent".
	// Fields: To -> Kind -> Title -> Message *.
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.Send(runtime.PasteMsg{Text: "@coder please review"})
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	defer port.mu.Unlock()
	if len(port.sent) != 1 || port.sent[0].To != "coder" || port.sent[0].Body != "please review" {
		t.Fatalf("expected @coder parse to send To=\"coder\" Body=\"please review\", got %+v", port.sent)
	}
}

func TestInboxParityPolishScopeEmptyClearSearchCountAndNarrowFilter(t *testing.T) {
	now := time.Now()
	// 1. Empty inbox hides Clear button and guards 'C' shortcut.
	thEmpty, _, _ := newParityInboxHarness(t, nil, 100, 24)
	emptyView := thEmpty.ViewText()
	if strings.Contains(emptyView, "× Clear") {
		t.Fatalf("empty inbox must hide × Clear button:\n%s", emptyView)
	}
	if !strings.Contains(emptyView, "w:All WS") {
		t.Fatalf("expected workspace scope indicator in top bar:\n%s", emptyView)
	}
	thEmpty.SendKey(tcell.KeyRune, 'C', tcell.ModShift)
	if strings.Contains(thEmpty.ViewText(), "Permanently clear") {
		t.Fatalf("pressing 'C' on empty inbox must not open clear confirm modal")
	}
	thEmpty.SendKey(tcell.KeyRune, 'w', tcell.ModNone)
	thEmpty.DrainCmds(context.Background())
	if !strings.Contains(thEmpty.ViewText(), "w:This WS") {
		t.Fatalf("expected scope indicator to toggle to w:This WS:\n%s", thEmpty.ViewText())
	}

	// 2. Search bar renders match count; narrow mode exits detail on filter/search keys.
	msgs := []appport.InboxMessage{
		{ID: 1, Code: "M1", From: "claude", To: "human", Kind: "done", Title: "Alpha Done", Body: "body1", Timestamp: now},
		{ID: 2, Code: "M2", From: "codex", To: "human", Kind: "error", Title: "Beta Error", Body: "body2", Timestamp: now.Add(time.Second)},
	}
	thNarrow, _, _ := newParityInboxHarness(t, msgs, 60, 22)
	thNarrow.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // enter narrow detail
	thNarrow.DrainCmds(context.Background())
	if !strings.Contains(thNarrow.ViewText(), "← List") {
		t.Fatalf("expected narrow detail view:\n%s", thNarrow.ViewText())
	}
	// Pressing '5' (Done) exits narrow detail back to filtered list.
	thNarrow.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	thNarrow.DrainCmds(context.Background())
	if strings.Contains(thNarrow.ViewText(), "← List") {
		t.Fatalf("expected category key '5' to exit narrow detail back to list:\n%s", thNarrow.ViewText())
	}
	// Search bar shows match count.
	thNarrow.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "Alpha" {
		thNarrow.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	if !strings.Contains(thNarrow.ViewText(), "1 match") {
		t.Fatalf("expected search bar match count '1 match':\n%s", thNarrow.ViewText())
	}
}
