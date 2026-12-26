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
			{ID: 1, Code: "INB-1", From: "claude", To: "user", Kind: "permission", Title: "Approve deploy", Body: "Need approval for prod", PaneRef: "w1:t1:p2", Timestamp: time.Now()},
			{ID: 2, Code: "INB-2", From: "codex", To: "user", Kind: "done", Title: "Build passed", Body: "All 42 tests green", ReadBy: map[string]int64{"user": 1}, Timestamp: time.Now()},
		},
		deliveries: map[uint64]appport.InboxDeliveryRecord{
			1: {MessageID: 1, State: "retry_pending", Attempts: 2, LastError: "pane busy"},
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
	if !strings.Contains(view, "Approve deploy") || !strings.Contains(view, "retry_pending") {
		t.Fatalf("expected inbox message and delivery metadata:\n%s", view)
	}
	if m.Badge() != "1 unread" {
		t.Fatalf("Badge = %q, want 1 unread", m.Badge())
	}

	// 'o' jumps to sender PaneRef.
	th.SendKey(tcell.KeyRune, 'o', tcell.ModNone)
	if len(ad.focused) != 1 || ad.focused[0] != "w1:t1:p2" {
		t.Fatalf("expected 'o' to focus sender pane w1:t1:p2, got %v", ad.focused)
	}

	// 'R' retries delivery.
	th.SendKey(tcell.KeyRune, 'R', tcell.ModShift)
	th.DrainCmds(context.Background())
	port.mu.Lock()
	if len(port.retried) != 1 || port.retried[0] != 1 {
		t.Fatalf("expected RetryInboxSchedule(1), got %v", port.retried)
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
