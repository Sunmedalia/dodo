package group_test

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
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeGroupPorts struct {
	mu       sync.Mutex
	groups   []appport.GroupSummary
	members  []appport.GroupMemberSummary
	messages []appport.GroupMessageSummary
	cands    []appport.GroupCandidate
	posts    []appport.GroupPostRequest
	stopped  int
	cleared  int
	woken    int
	added    []appport.GroupAddMemberRequest
}

func (f *fakeGroupPorts) ListGroups(_ context.Context, _ bool) (appport.GroupListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GroupListResult{Groups: append([]appport.GroupSummary(nil), f.groups...)}, nil
}

func (f *fakeGroupPorts) GetGroup(_ context.Context, groupRef string, _ int) (appport.GroupDetailResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var g appport.GroupSummary
	for _, it := range f.groups {
		if it.ID == groupRef || it.Name == groupRef {
			g = it
			break
		}
	}
	return appport.GroupDetailResult{
		Group:    g,
		Members:  append([]appport.GroupMemberSummary(nil), f.members...),
		Messages: append([]appport.GroupMessageSummary(nil), f.messages...),
	}, nil
}

func (f *fakeGroupPorts) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := appport.GroupSummary{ID: "g-new", Name: req.Name, Topic: req.Topic}
	f.groups = append(f.groups, g)
	return g, nil
}

func (f *fakeGroupPorts) PostGroupMessage(_ context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posts = append(f.posts, req)
	msg := appport.GroupMessageSummary{
		Seq: int64(len(f.messages) + 1), Code: "G-NEW", SenderType: "user", SenderAlias: "you", Body: req.Body, CreatedAt: time.Now(),
	}
	f.messages = append(f.messages, msg)
	return appport.GroupPostResult{Message: &msg}, nil
}

func (f *fakeGroupPorts) StopGroup(_ context.Context, _ string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	return 1, nil
}

func (f *fakeGroupPorts) ClearGroup(_ context.Context, _ string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared++
	f.messages = nil
	return 1, nil
}

func (f *fakeGroupPorts) ListGroupCandidates(_ context.Context, _ string) ([]appport.GroupCandidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.GroupCandidate(nil), f.cands...), nil
}

func (f *fakeGroupPorts) AddGroupMember(_ context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.added = append(f.added, req)
	mem := appport.GroupMemberSummary{ID: "m-new", Alias: req.Alias, AgentID: req.AgentID, Status: "online"}
	f.members = append(f.members, mem)
	return mem, nil
}

func (f *fakeGroupPorts) RemoveGroupMember(_ context.Context, _ appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{}, nil
}
func (f *fakeGroupPorts) UpdateGroupTopic(_ context.Context, _, _ string) (appport.GroupSummary, error) {
	return appport.GroupSummary{}, nil
}
func (f *fakeGroupPorts) ArchiveGroup(_ context.Context, _ string, _ bool) (appport.GroupSummary, error) {
	return appport.GroupSummary{}, nil
}
func (f *fakeGroupPorts) DeleteGroup(_ context.Context, _ string) (appport.GroupSummary, error) {
	return appport.GroupSummary{}, nil
}
func (f *fakeGroupPorts) WakeGroupMembers(_ context.Context, _ string, _ []string) (appport.GroupWakeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.woken++
	return appport.GroupWakeResult{Woken: f.members}, nil
}
func (f *fakeGroupPorts) HideGroupMembers(_ context.Context, _ string, _ []string) (appport.GroupHideResult, error) {
	return appport.GroupHideResult{}, nil
}

type grpAdapter struct {
	m       *group.Model
	ctx     pane.Context
	focused []string
}

func (a *grpAdapter) Init() runtime.Cmd { return a.m.Init() }
func (a *grpAdapter) Update(msg runtime.Msg) (runtime.Model, runtime.Cmd) {
	return a, a.m.Update(msg, a.ctx)
}
func (a *grpAdapter) View(c *render.Canvas, hm *render.HitMap) { a.m.View(c, hm, a.ctx) }
func (a *grpAdapter) Subs() runtime.SubSet                     { return nil }

func TestGroupTimelinePostDiscussStopAndMemberJump(t *testing.T) {
	fp := &fakeGroupPorts{
		groups: []appport.GroupSummary{{ID: "g1", Name: "arch", Topic: "API design", MemberCount: 1, MsgCount: 1}},
		members: []appport.GroupMemberSummary{
			{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", DisplayName: "Claude", PaneUID: "pn_claude", Status: "online"},
		},
		messages: []appport.GroupMessageSummary{
			{Seq: 1, Code: "G-1", GroupID: "g1", SenderType: "agent", SenderAlias: "claude", Body: "Initial proposal ready", CreatedAt: time.Now()},
		},
	}
	m := group.New("pn-grp", 1, fp, fp, nil)
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-grp", WorkspaceID: 1, Focused: true, Width: 110, Height: 24, Theme: theme.DarkTheme(),
		},
	}
	ad.ctx.FocusPane = func(target string) { ad.focused = append(ad.focused, target) }

	th := runtime.NewTestHarness(ad, 110, 24)
	th.DrainCmds(context.Background())
	view := th.ViewText()
	if !strings.Contains(view, "#arch") || !strings.Contains(view, "Initial proposal ready") || !strings.Contains(view, "@claude") {
		t.Fatalf("expected group header, timeline message, and members rail:\n%s", view)
	}

	// Post @mention message from composer.
	for _, r := range "@claude review auth" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	if len(fp.posts) != 1 || len(fp.posts[0].Targets) != 1 || fp.posts[0].Targets[0] != "claude" {
		t.Fatalf("expected @claude mention target, got %+v", fp.posts)
	}
	fp.mu.Unlock()

	// /discuss sets Discuss=true.
	for _, r := range "/discuss split API" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	if len(fp.posts) != 2 || !fp.posts[1].Discuss {
		t.Fatalf("expected /discuss to set Discuss=true, got %+v", fp.posts)
	}
	fp.mu.Unlock()

	// /stop calls StopGroup.
	for _, r := range "/stop" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(context.Background())
	fp.mu.Lock()
	if fp.stopped != 1 {
		t.Fatalf("expected StopGroup called once, got %d", fp.stopped)
	}
	fp.mu.Unlock()

	// Esc -> Tab focuses members rail -> Enter jumps to @claude's pane.
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if len(ad.focused) != 1 || ad.focused[0] != "pn_claude" {
		t.Fatalf("expected member jump to focus pn_claude, got %v", ad.focused)
	}

	// Zero sibling pane imports.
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
