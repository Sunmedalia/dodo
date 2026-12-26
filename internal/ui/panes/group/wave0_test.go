package group_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestWave0GroupArchiveConfirmUnarchiveCtrlEAndScrollSelection(t *testing.T) {
	ctx := context.Background()
	var msgs []appport.GroupMessageSummary
	for i := 1; i <= 15; i++ {
		msgs = append(msgs, appport.GroupMessageSummary{
			Seq:         int64(i),
			Code:        fmt.Sprintf("G-%d", i),
			GroupID:     "g1",
			SenderType:  "agent",
			SenderAlias: "claude",
			Body:        fmt.Sprintf("Line 1 of msg %d\nLine 2 of msg %d\nLine 3 of msg %d", i, i, i),
			CreatedAt:   time.Now(),
		})
	}
	port := &wave0GroupPort{
		groups: []appport.GroupSummary{
			{ID: "g1", Name: "arch", MemberCount: 1, MsgCount: len(msgs)},
			{ID: "g2", Name: "ops", MemberCount: 1, MsgCount: 0},
		},
		messages: map[string][]appport.GroupMessageSummary{"g1": msgs},
	}
	m := group.New("pn-g0", 1, port, port, nil)
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-g0", WorkspaceID: 1, Focused: true, Width: 110, Height: 22, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 110, 22)
	th.DrainCmds(ctx)

	// 1. Ctrl+E in composer must NOT collapse members rail; '@claude' stays visible and typed text inserts after Ctrl+E.
	for _, r := range "abc" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyCtrlA, 0, tcell.ModCtrl)
	th.SendKey(tcell.KeyCtrlE, 0, tcell.ModCtrl)
	th.SendKey(tcell.KeyRune, 'Z', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "abcZ") || !strings.Contains(th.ViewText(), "Members") {
		t.Fatalf("expected Ctrl+E to move to composer end without hiding Members rail:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)

	// 2. j/k in timeline keeps newly selected message visible (scroll sync across multi-line messages).
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyHome, 0, tcell.ModNone)
	th.Draw()
	for i := 0; i < 6; i++ {
		th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	}
	th.Draw()
	if !strings.Contains(th.ViewText(), "Line 3 of msg 7") {
		t.Fatalf("expected j navigation from top to keep selected G-7 message scrolled into view:\n%s", th.ViewText())
	}

	// 3. /archive opens confirmation -> confirming archives g1 -> /archived shows it -> /unarchive restores it.
	th.SendKey(tcell.KeyRune, 'i', tcell.ModNone)
	for _, r := range "/archive" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Archive Group") {
		t.Fatalf("expected /archive to open confirmation modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	if !port.archived("g1") {
		t.Fatal("expected g1 to be archived after confirmation")
	}

	for _, r := range "/archived" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	for _, r := range "/unarchive arch" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if port.archived("g1") {
		t.Fatal("expected /unarchive arch to unarchive g1")
	}
}

type wave0GroupPort struct {
	fakeGroupPorts
	mu       sync.Mutex
	groups   []appport.GroupSummary
	messages map[string][]appport.GroupMessageSummary
}

func (p *wave0GroupPort) archived(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, g := range p.groups {
		if g.ID == id {
			return g.Archived
		}
	}
	return false
}

func (p *wave0GroupPort) ListGroups(_ context.Context, includeArchived bool) (appport.GroupListResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []appport.GroupSummary
	for _, g := range p.groups {
		if g.Archived && !includeArchived {
			continue
		}
		out = append(out, g)
	}
	return appport.GroupListResult{Groups: out}, nil
}

func (p *wave0GroupPort) GetGroup(_ context.Context, ref string, _ int) (appport.GroupDetailResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, g := range p.groups {
		if g.ID == ref || g.Name == ref {
			return appport.GroupDetailResult{Group: g, Messages: append([]appport.GroupMessageSummary(nil), p.messages[g.ID]...)}, nil
		}
	}
	return appport.GroupDetailResult{}, nil
}

func (p *wave0GroupPort) ArchiveGroup(_ context.Context, ref string, archive bool) (appport.GroupSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.groups {
		if p.groups[i].ID == ref || p.groups[i].Name == ref {
			p.groups[i].Archived = archive
			return p.groups[i], nil
		}
	}
	return appport.GroupSummary{}, nil
}
