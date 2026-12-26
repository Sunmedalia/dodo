package inbox_test

import (
	"context"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/inbox"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeInboxPort struct {
	mu         sync.Mutex
	msgs       []appport.InboxMessage
	sent       []appport.InboxSendRequest
	acked      []appport.InboxAckRequest
	deleted    []appport.InboxDeleteRequest
	cleared    int
	retried    []uint64
	deliveries map[uint64]appport.InboxDeliveryRecord
}

func (f *fakeInboxPort) ListInbox(_ context.Context, _ appport.InboxListRequest) (appport.InboxListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	unread := 0
	for _, m := range f.msgs {
		if len(m.ReadBy) == 0 {
			unread++
		}
	}
	return appport.InboxListResult{
		Messages: append([]appport.InboxMessage(nil), f.msgs...),
		Total:    len(f.msgs),
		Unread:   unread,
	}, nil
}

func (f *fakeInboxPort) GetInboxMessage(_ context.Context, id uint64, _ string) (appport.InboxMessageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.msgs {
		if m.ID == id {
			cp := m
			return appport.InboxMessageResult{Message: &cp}, nil
		}
	}
	return appport.InboxMessageResult{}, nil
}

func (f *fakeInboxPort) SendInboxMessage(_ context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req)
	msg := appport.InboxMessage{
		ID:        uint64(len(f.msgs) + 10),
		Code:      "INB-NEW",
		From:      "user",
		To:        req.To,
		Kind:      req.Kind,
		Title:     req.Title,
		Body:      req.Body,
		ReplyTo:   req.ReplyTo,
		Timestamp: time.Now(),
	}
	f.msgs = append([]appport.InboxMessage{msg}, f.msgs...)
	return appport.InboxMessageResult{Message: &msg}, nil
}

func (f *fakeInboxPort) AckInbox(_ context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked = append(f.acked, req)
	for i := range f.msgs {
		if req.AllMessages {
			f.msgs[i].ReadBy = map[string]int64{"user": 1}
		} else {
			for _, id := range req.IDs {
				if f.msgs[i].ID == id {
					if req.Unread {
						f.msgs[i].ReadBy = nil
					} else {
						f.msgs[i].ReadBy = map[string]int64{"user": 1}
					}
				}
			}
		}
	}
	return appport.InboxMutationResult{Affected: 1}, nil
}

func (f *fakeInboxPort) DeleteInbox(_ context.Context, req appport.InboxDeleteRequest) (appport.InboxMutationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, req)
	return appport.InboxMutationResult{Affected: 1}, nil
}

func (f *fakeInboxPort) ClearInbox(_ context.Context, _ int, _ bool) (appport.InboxMutationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared++
	f.msgs = nil
	return appport.InboxMutationResult{Affected: 1}, nil
}

func (f *fakeInboxPort) InboxPath(_ context.Context) (string, error) { return "/tmp/inbox.jsonl", nil }

func (f *fakeInboxPort) InboxDelivery(_ context.Context, id uint64, _ string) (appport.InboxDeliveryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.deliveries[id]; ok {
		return appport.InboxDeliveryResult{Delivery: &d}, nil
	}
	return appport.InboxDeliveryResult{}, nil
}

func (f *fakeInboxPort) PendingInboxRetries(_ context.Context) (appport.InboxPendingRetriesResult, error) {
	return appport.InboxPendingRetriesResult{}, nil
}

func (f *fakeInboxPort) RetryInboxSchedule(_ context.Context, id uint64, _ string) (appport.InboxDeliveryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retried = append(f.retried, id)
	return appport.InboxDeliveryResult{Affected: 1}, nil
}

func (f *fakeInboxPort) CompleteInboxDelivery(_ context.Context, _ uint64, _ string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{Affected: 1}, nil
}

type adapter struct {
	m       *inbox.Model
	ctx     pane.Context
	focused []string
}

func (a *adapter) Init() runtime.Cmd { return a.m.Init() }
func (a *adapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	return a, a.m.Update(msg, a.ctx)
}
func (a *adapter) View(c *render.Canvas, hm *render.HitMap) { a.m.View(c, hm, a.ctx) }
func (a *adapter) Subs() runtime.SubSet                     { return nil }

func TestInboxFilterSearchAckReplyRetryAndJump(t *testing.T) {
	port := &fakeInboxPort{
		msgs: []appport.InboxMessage{
			{ID: 1, Code: "INB-1", From: "codex", To: "human", Kind: "done", Title: "Build passed", Body: "All 42 tests green", ReadBy: map[string]int64{"human": 1}, Timestamp: time.Now().Add(-time.Minute)},
			{ID: 2, Code: "INB-2", From: "claude", To: "human", Kind: "permission", Title: "Approve deploy", Body: "Need approval for prod", PaneRef: "w1:t1:p2", Timestamp: time.Now()},
		},
		deliveries: map[uint64]appport.InboxDeliveryRecord{
			2: {MessageID: 2, State: "schedule_failed", Attempts: 2, LastError: "pane busy"},
		},
	}
	m := inbox.New("pn-inbox", 1, port)
	ad := &adapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-inbox", WorkspaceID: 1, Focused: true, Width: 100, Height: 22, Theme: theme.DarkTheme(),
		},
	}
	ad.ctx.FocusPane = func(target string) { ad.focused = append(ad.focused, target) }

	th := runtime.NewTestHarness(ad, 100, 22)
	th.DrainCmds(context.Background())
	view := th.ViewText()
	// Newest message (ID=2, Approve deploy) must be selected first after ascending-to-descending reversal.
	if !strings.Contains(view, "Approve deploy") || !strings.Contains(view, "schedule_failed") || !strings.Contains(view, "R:Retry") {
		t.Fatalf("expected newest inbox message and schedule_failed retry button:\n%s", view)
	}
	if m.Badge() != "1 unread" {
		t.Fatalf("Badge = %q, want 1 unread", m.Badge())
	}

	// 'o' jumps to sender PaneRef and auto-acks unread message.
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	th.DrainCmds(context.Background())
	if len(ad.focused) != 1 || ad.focused[0] != "w1:t1:p2" {
		t.Fatalf("expected 'o' to focus sender pane w1:t1:p2, got %v", ad.focused)
	}

	// 'R' retries delivery.
	th.SendKey(tcell.KeyRune, 'R', tcell.ModShift)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if len(port.retried) != 1 || port.retried[0] != 2 {
		t.Fatalf("expected RetryInboxSchedule(2), got %v", port.retried)
	}
	port.mu.Unlock()

	// '3' filters to Perm category only.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	if strings.Contains(th.ViewText(), "Build passed") {
		t.Fatalf("expected Perm filter to hide non-permission messages:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)

	// 'A' marks all read.
	th.SendKey(tcell.KeyRune, 'A', tcell.ModShift)
	th.DrainCmds(context.Background())
	if m.Badge() != "" {
		t.Fatalf("expected empty badge after AckAll, got %q", m.Badge())
	}

	// 'C' opens clear confirmation modal -> 'y' confirms clear.
	th.SendKey(tcell.KeyRune, 'C', tcell.ModShift)
	if !m.AcceptsRawKeys() {
		t.Fatal("expected clear confirm modal to accept raw keys")
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if port.cleared != 1 {
		t.Fatalf("expected ClearInbox called once, got %d", port.cleared)
	}
	port.mu.Unlock()

	// Zero sibling pane imports guardrail.
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, fn := range files {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		astFile, err := parser.ParseFile(fset, fn, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range astFile.Imports {
			if strings.HasPrefix(strings.Trim(imp.Path.Value, `"`), "dodo/internal/ui/panes/") {
				t.Fatalf("forbidden sibling pane import in %s", fn)
			}
		}
	}
}

func TestInboxP0FixesHumanFromExpiredDeliveryAndCopy(t *testing.T) {
	port := &fakeInboxPort{
		msgs: []appport.InboxMessage{
			{ID: 1, Code: "INB-EXP", From: "claude", To: "human", Kind: "message", Title: "Old expired", Body: "expired body", Expired: true, Timestamp: time.Now().Add(-time.Hour)},
			{ID: 2, Code: "INB-STORED", From: "codex", To: "human", Kind: "done", Title: "Stored only", Body: "body text", Workspace: "ws-alpha", FilePath: "cmd/main.go", Timestamp: time.Now()},
		},
		deliveries: map[uint64]appport.InboxDeliveryRecord{
			2: {MessageID: 2, State: "stored", Attempts: 0},
		},
	}
	m := inbox.New("pn-inbox", 1, port)
	var copied []string
	ad := &adapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-inbox", WorkspaceID: 1, Focused: true, Width: 110, Height: 24, UserName: "alice", Theme: theme.DarkTheme(),
			CopyText: func(s string) { copied = append(copied, s) },
		},
	}
	th := runtime.NewTestHarness(ad, 110, 24)
	th.DrainCmds(context.Background())

	view := th.ViewText()
	// Stored delivery state must NOT show R:Retry!
	if strings.Contains(view, "R:Retry") {
		t.Fatalf("stored delivery must not render R:Retry:\n%s", view)
	}
	// Copy ('y') must format "[from → to] title\n\nbody" with UserName for "human".
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	if len(copied) != 1 || !strings.Contains(copied[0], "[codex → alice] Stored only") || !strings.Contains(copied[0], "body text") {
		t.Fatalf("unexpected copy format: %q", copied)
	}

	// Unread filter ('2') must exclude Expired messages!
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	if strings.Contains(th.ViewText(), "Old expired") {
		t.Fatalf("expired message must not appear in Unread filter:\n%s", th.ViewText())
	}

	// Search by Workspace / FilePath (15-field search).
	th.SendKey(tcell.KeyRune, '1', tcell.ModNone)
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "ws-alpha" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "Stored only") || strings.Contains(th.ViewText(), "Old expired") {
		t.Fatalf("expected 15-field search to match Workspace:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Compose & send -> must set From="human" and SenderPane="".
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	// Navigate to Message field (to -> kind -> title -> body = 3 Tabs) and type body.
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	for _, r := range "hello agent" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(context.Background())

	port.mu.Lock()
	defer port.mu.Unlock()
	if len(port.sent) != 1 {
		t.Fatalf("expected 1 sent inbox message, got %d", len(port.sent))
	}
	if port.sent[0].From != "human" || port.sent[0].SenderPane != "" {
		t.Fatalf("human compose must send From='human' SenderPane='', got From=%q SenderPane=%q", port.sent[0].From, port.sent[0].SenderPane)
	}
}

func TestInboxReviewRegressions(t *testing.T) {
	port := &fakeInboxPort{
		msgs: []appport.InboxMessage{
			{ID: 7, Code: "INB-OTHER-WS", From: "codex", To: "human", Kind: "message", Title: "Other WS", Body: "body", WorkspaceID: 2, Timestamp: time.Now()},
		},
		deliveries: map[uint64]appport.InboxDeliveryRecord{
			7: {MessageID: 7, State: "delivered", Attempts: 1},
		},
	}
	m := inbox.New("pn-inbox-reg", 1, port)
	ad := &adapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-inbox-reg", WorkspaceID: 1, Focused: true, Width: 100, Height: 22, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 100, 22)
	th.DrainCmds(context.Background())

	// 1. 'R' must NOT call RetryInboxSchedule on delivered message!
	th.SendKey(tcell.KeyRune, 'R', tcell.ModShift)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if len(port.retried) != 0 {
		t.Fatalf("'R' must be blocked on non-retryable delivered message, got %v", port.retried)
	}
	port.mu.Unlock()

	// 2. 'o' on message with no PaneRef/FilePath must NOT auto-ack it!
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if len(port.acked) != 0 {
		t.Fatalf("'o' with no attached pane/file must not ack message, got %+v", port.acked)
	}
	port.mu.Unlock()

	// 3. Single-message 'a' in allWorkspaces mode must send WorkspaceID=0 so cross-workspace ack succeeds!
	th.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	defer port.mu.Unlock()
	if len(port.acked) != 1 || port.acked[0].WorkspaceID != 0 || len(port.acked[0].IDs) != 1 || port.acked[0].IDs[0] != 7 {
		t.Fatalf("cross-workspace single-message ack should send WorkspaceID=0 IDs=[7], got %+v", port.acked)
	}
}
