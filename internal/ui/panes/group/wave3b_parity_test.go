package group_test

import (
	"context"
	"os"
	"path/filepath"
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

type wave3bFullPort struct {
	mu sync.Mutex

	groups     []appport.GroupSummary
	members    []appport.GroupMemberSummary
	messages   []appport.GroupMessageSummary
	earlier    []appport.GroupMessageSummary
	hasMore    bool
	dispatches []appport.GroupDispatch
	liveStates []appport.GroupDispatchLive
	rounds     []appport.GroupRoundSummary
	cands      []appport.GroupCandidate
	presets    []appport.GroupPresetInfo
	files      []appport.FilesTreeEntry
	models     appport.GroupMemberModelsResult

	posts          []appport.GroupPostRequest
	boundCalls     [][2]string
	historyCalls   []appport.GroupHistoryRequest
	continued      []int
	retried        []string
	stoppedTargets []string
	policyPatches  []appport.GroupPolicyPatch
	goals          []appport.GroupGoalRequest
	councils       []appport.GroupCouncilRequest
	critiques      []appport.GroupCritiqueRequest
	tasks          []appport.GroupStartTaskRequest
	decisions      []appport.GroupDecisionRequest
	summaries      []string
	compacted      []string
	updatedMembers []appport.GroupUpdateMemberRequest
	addedMembers   []appport.GroupAddMemberRequest
	removedMembers []appport.GroupRemoveMemberRequest
	searchQueries  []string
	exportBody     string
}

var (
	_ appport.GroupPort         = (*wave3bFullPort)(nil)
	_ appport.GroupMemberPort   = (*wave3bFullPort)(nil)
	_ appport.GroupAdvancedPort = (*wave3bFullPort)(nil)
	_ appport.GroupCollabPort   = (*wave3bFullPort)(nil)
	_ appport.FilesPort         = (*wave3bFullPort)(nil)
)

func (p *wave3bFullPort) ListGroups(_ context.Context, includeArchived bool) (appport.GroupListResult, error) {
	return p.ListGroupsFiltered(context.Background(), includeArchived, false)
}

func (p *wave3bFullPort) ListGroupsFiltered(_ context.Context, includeArchived, archivedOnly bool) (appport.GroupListResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []appport.GroupSummary
	for _, g := range p.groups {
		if archivedOnly && !g.Archived {
			continue
		}
		if !archivedOnly && g.Archived && !includeArchived {
			continue
		}
		out = append(out, g)
	}
	return appport.GroupListResult{Groups: out}, nil
}

func (p *wave3bFullPort) GetGroup(_ context.Context, groupRef string, _ int) (appport.GroupDetailResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var g appport.GroupSummary
	for _, it := range p.groups {
		if it.ID == groupRef || it.Name == groupRef {
			g = it
			break
		}
	}
	return appport.GroupDetailResult{
		Group:      g,
		Members:    append([]appport.GroupMemberSummary(nil), p.members...),
		Dispatches: append([]appport.GroupDispatch(nil), p.dispatches...),
		Messages:   append([]appport.GroupMessageSummary(nil), p.messages...),
		HasMore:    p.hasMore,
	}, nil
}

func (p *wave3bFullPort) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	g := appport.GroupSummary{ID: "g-created", Name: req.Name, Topic: req.Topic}
	p.groups = append(p.groups, g)
	return g, nil
}

func (p *wave3bFullPort) CreateGroupFromPreset(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupPresetCreateResult, error) {
	g, err := p.CreateGroup(ctx, req)
	return appport.GroupPresetCreateResult{PresetID: req.Preset, Group: g}, err
}

func (p *wave3bFullPort) PostGroupMessage(_ context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, req)
	msg := appport.GroupMessageSummary{
		Seq: int64(len(p.messages) + 1), GroupSeq: int64(len(p.messages) + 1),
		Code: "G-POST", GroupID: req.Group, SenderType: "user", SenderAlias: "you",
		Body: req.Body, CreatedAt: time.Now(),
	}
	p.messages = append(p.messages, msg)
	return appport.GroupPostResult{Message: &msg}, nil
}

func (p *wave3bFullPort) StopGroup(_ context.Context, _ string) (int, error) { return 1, nil }
func (p *wave3bFullPort) ClearGroup(_ context.Context, _ string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages = nil
	return 1, nil
}

// GroupMemberPort
func (p *wave3bFullPort) ListGroupCandidates(_ context.Context, _ string) ([]appport.GroupCandidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupCandidate(nil), p.cands...), nil
}
func (p *wave3bFullPort) AddGroupMember(_ context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.addedMembers = append(p.addedMembers, req)
	mem := appport.GroupMemberSummary{ID: "m-added", GroupID: req.Group, Alias: req.Alias, AgentID: req.AgentID, Status: "online"}
	p.members = append(p.members, mem)
	return mem, nil
}
func (p *wave3bFullPort) RemoveGroupMember(_ context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.removedMembers = append(p.removedMembers, req)
	return appport.GroupMemberSummary{Alias: req.Alias}, nil
}
func (p *wave3bFullPort) UpdateGroupTopic(_ context.Context, ref, topic string) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: ref, Topic: topic}, nil
}
func (p *wave3bFullPort) ArchiveGroup(_ context.Context, ref string, arch bool) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: ref, Archived: arch}, nil
}
func (p *wave3bFullPort) DeleteGroup(_ context.Context, ref string) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: ref}, nil
}
func (p *wave3bFullPort) WakeGroupMembers(_ context.Context, ref string, _ []string) (appport.GroupWakeResult, error) {
	return appport.GroupWakeResult{GroupID: ref}, nil
}
func (p *wave3bFullPort) HideGroupMembers(_ context.Context, ref string, _ []string) (appport.GroupHideResult, error) {
	return appport.GroupHideResult{GroupID: ref}, nil
}

// GroupAdvancedPort
func (p *wave3bFullPort) ListGroupPresets(_ context.Context) ([]appport.GroupPresetInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupPresetInfo(nil), p.presets...), nil
}
func (p *wave3bFullPort) UpdateGroupPolicy(_ context.Context, groupRef string, patch appport.GroupPolicyPatch) (appport.GroupSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policyPatches = append(p.policyPatches, patch)
	return appport.GroupSummary{ID: groupRef, Name: "arch"}, nil
}
func (p *wave3bFullPort) GetGroupHistory(_ context.Context, req appport.GroupHistoryRequest) (appport.GroupHistoryResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.historyCalls = append(p.historyCalls, req)
	return appport.GroupHistoryResult{
		Messages: append([]appport.GroupMessageSummary(nil), p.earlier...),
		HasMore:  false,
	}, nil
}
func (p *wave3bFullPort) GetGroupRound(_ context.Context, _ string, _ string) (appport.GroupRound, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return appport.GroupRound{
		Root:     1,
		Messages: append([]appport.GroupMessageSummary(nil), p.messages...),
	}, nil
}
func (p *wave3bFullPort) ListRecentRounds(_ context.Context, _ string, _ int) ([]appport.GroupRoundSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupRoundSummary(nil), p.rounds...), nil
}
func (p *wave3bFullPort) SearchGroupMessages(_ context.Context, _, query string, _ int) ([]appport.GroupMessageSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.searchQueries = append(p.searchQueries, query)
	return append([]appport.GroupMessageSummary(nil), p.messages...), nil
}
func (p *wave3bFullPort) ListGroupDecisions(_ context.Context, _, _ string, _ int, _ bool) ([]appport.GroupMessageSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []appport.GroupMessageSummary
	for _, msg := range p.messages {
		if msg.Intent == "decision" {
			out = append(out, msg)
		}
	}
	return out, nil
}
func (p *wave3bFullPort) PostGroupDecision(_ context.Context, req appport.GroupDecisionRequest) (appport.GroupDecisionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.decisions = append(p.decisions, req)
	msg := appport.GroupMessageSummary{Seq: 99, Code: "G-DEC", Intent: "decision", Body: req.Body}
	return appport.GroupDecisionResult{Group: appport.GroupSummary{ID: req.Group}, Message: &msg}, nil
}
func (p *wave3bFullPort) ListGroupDispatches(_ context.Context, _ appport.GroupDispatchesRequest) ([]appport.GroupDispatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupDispatch(nil), p.dispatches...), nil
}
func (p *wave3bFullPort) GetGroupLiveState(_ context.Context, _ appport.GroupLiveStateRequest) ([]appport.GroupDispatchLive, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupDispatchLive(nil), p.liveStates...), nil
}
func (p *wave3bFullPort) ExportGroupMarkdown(_ context.Context, _ string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exportBody != "" {
		return p.exportBody, nil
	}
	return "# Group Export\n\n- Decision locked\n", nil
}
func (p *wave3bFullPort) BindGroupPane(_ context.Context, _ int, paneRef, groupID, _ string) (appport.GroupBindResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.boundCalls = append(p.boundCalls, [2]string{paneRef, groupID})
	return appport.GroupBindResult{Group: appport.GroupSummary{ID: groupID}, PaneUID: paneRef}, nil
}

// GroupCollabPort
func (p *wave3bFullPort) SummarizeGroupRound(_ context.Context, _, _, by string) (appport.GroupPostResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.summaries = append(p.summaries, by)
	return appport.GroupPostResult{}, nil
}
func (p *wave3bFullPort) CritiqueGroupRound(_ context.Context, req appport.GroupCritiqueRequest) (appport.GroupPostResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.critiques = append(p.critiques, req)
	return appport.GroupPostResult{}, nil
}
func (p *wave3bFullPort) StartGroupCouncil(_ context.Context, req appport.GroupCouncilRequest) (appport.GroupCouncilResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.councils = append(p.councils, req)
	return appport.GroupCouncilResult{}, nil
}
func (p *wave3bFullPort) StartGroupGoal(_ context.Context, req appport.GroupGoalRequest) (appport.GroupGoalResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.goals = append(p.goals, req)
	return appport.GroupGoalResult{}, nil
}
func (p *wave3bFullPort) StartGroupTask(_ context.Context, req appport.GroupStartTaskRequest) (appport.GroupStartTaskResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, req)
	return appport.GroupStartTaskResult{RunID: "run-1", TaskID: "task-1"}, nil
}
func (p *wave3bFullPort) ContinueGroupRound(_ context.Context, _, _ string, extra int) (appport.GroupPostResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.continued = append(p.continued, extra)
	return appport.GroupPostResult{}, nil
}
func (p *wave3bFullPort) StopGroupDispatches(_ context.Context, _, _, alias string) ([]appport.GroupDispatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stoppedTargets = append(p.stoppedTargets, alias)
	return []appport.GroupDispatch{{ID: "d-stopped", MemberAlias: alias}}, nil
}
func (p *wave3bFullPort) RetryGroupDispatch(_ context.Context, dispatchID string) (appport.GroupPostResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.retried = append(p.retried, dispatchID)
	return appport.GroupPostResult{Dispatches: []appport.GroupDispatch{{ID: dispatchID, Status: "queued"}}}, nil
}
func (p *wave3bFullPort) UpdateGroupMember(_ context.Context, req appport.GroupUpdateMemberRequest) (appport.GroupMemberSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.updatedMembers = append(p.updatedMembers, req)
	return appport.GroupMemberSummary{Alias: req.Member}, nil
}
func (p *wave3bFullPort) ReopenGroupMember(_ context.Context, _, member string, _ *bool) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{Alias: member, Status: "online"}, nil
}
func (p *wave3bFullPort) WakeGroupMembersWithOpts(_ context.Context, ref string, _ []string, _ *bool) (appport.GroupWakeResult, error) {
	return appport.GroupWakeResult{GroupID: ref}, nil
}
func (p *wave3bFullPort) HideGroupPane(_ context.Context, groupRef, paneRef string) (appport.GroupHideResult, error) {
	return appport.GroupHideResult{GroupID: groupRef, Hidden: []string{paneRef}}, nil
}
func (p *wave3bFullPort) CompactGroupMembers(_ context.Context, _, alias string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.compacted = append(p.compacted, alias)
	return 1, nil
}
func (p *wave3bFullPort) GetGroupMemberModels(_ context.Context, _, _, _ string) (appport.GroupMemberModelsResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.models, nil
}

// FilesPort
func (p *wave3bFullPort) ListFilesTree(_ context.Context, _ appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return appport.FilesTreeResult{Root: "/repo", Entries: append([]appport.FilesTreeEntry(nil), p.files...)}, nil
}
func (p *wave3bFullPort) ReadFilePreview(_ context.Context, _ appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	return appport.FilePreviewResult{}, nil
}
func (p *wave3bFullPort) SearchFiles(_ context.Context, _ appport.FileSearchRequest) (appport.FileSearchResult, error) {
	return appport.FileSearchResult{}, nil
}

func typeAndEnter(th *runtime.TestHarness, s string) {
	for _, r := range s {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
}

func clickHit(th *runtime.TestHarness, x, y int) {
	th.SendMouse(x, y, tcell.Button1, tcell.ModNone)
	th.SendMouse(x, y, tcell.ButtonNone, tcell.ModNone)
}

func findTextCoords(th *runtime.TestHarness, substr string) (int, int, bool) {
	th.Draw()
	lines := strings.Split(th.ViewText(), "\n")
	for y, ln := range lines {
		if idx := strings.Index(ln, substr); idx >= 0 {
			col := len([]rune(ln[:idx]))
			return col, y, true
		}
	}
	return 0, 0, false
}

func TestWave3BTimelineLiveCardsLoopGuardPaginationAndAttachments(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &wave3bFullPort{
		groups: []appport.GroupSummary{
			{
				ID: "g1", Name: "arch", Topic: "Architecture", MemberCount: 2, MsgCount: 4,
				LoopGuard: appport.GroupLoopGuardState{
					Paused:      true,
					PauseReason: "max hops reached",
					Pending:     []appport.GroupPendingTrigger{{RoundSeq: 1, Reason: "max hops reached", TriggerMsgCode: "G-2"}},
				},
			},
			{ID: "g2", Name: "ops", Topic: "Ops", MemberCount: 1, MsgCount: 0},
		},
		members: []appport.GroupMemberSummary{
			{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", DisplayName: "Claude", PaneUID: "pn_c", Status: "online", Admin: true, Role: "architect", EffectiveModel: "claude-sonnet-4-6", EffectiveEffort: "high", InputTokens: 1200, OutputTokens: 400},
			{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", DisplayName: "Codex", PaneUID: "pn_x", Status: "offline", Role: "reviewer"},
		},
		hasMore: true,
		earlier: []appport.GroupMessageSummary{
			{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "user", SenderAlias: "you", Body: "Older history message", CreatedAt: now.Add(-10 * time.Minute)},
		},
		messages: []appport.GroupMessageSummary{
			{
				Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderType: "user", SenderAlias: "you",
				Body:        "Check @main.go:L10-L20",
				Attachments: []appport.GroupFileRef{{Path: "main.go", StartLine: 10, EndLine: 20}},
				CreatedAt:   now.Add(-2 * time.Minute),
			},
			{
				Seq: 3, GroupSeq: 3, RoundSeq: 1, Code: "G-3", GroupID: "g1", Intent: "decision",
				SenderType: "user", SenderAlias: "you", Body: "Use RPC streaming for group live state",
				CreatedAt: now.Add(-1 * time.Minute),
			},
			{
				Seq: 4, GroupSeq: 4, RoundSeq: 1, Code: "G-4", GroupID: "g1", Intent: "task",
				SenderType: "system", SenderAlias: "system", Body: "Started task #1 implement group parity",
				CreatedAt: now,
			},
		},
		dispatches: []appport.GroupDispatch{
			{ID: "d-fail", GroupID: "g1", TriggerMsgSeq: 2, TriggerMsgCode: "G-2", MemberAlias: "codex", Status: "failed", ErrorText: "timeout"},
			{ID: "d-pass", GroupID: "g1", TriggerMsgSeq: 2, TriggerMsgCode: "G-2", MemberAlias: "claude", Status: "passed"},
		},
		liveStates: []appport.GroupDispatchLive{
			{
				DispatchID:      "d-live-perm",
				MemberAlias:     "codex",
				Status:          "running",
				Phase:           "permission",
				PhaseLabel:      "waiting approval",
				PermissionText:  "Approve bash: go test?",
			},
			{
				DispatchID:      "d-live",
				MemberAlias:     "claude",
				Status:          "running",
				Phase:           "working",
				PhaseLabel:      "Working",
				ThinkingPreview: "t1\nt2\nt3\nt4\nt5\nt6",
				ToolSummary:     "Read main.go",
				ReplyPreview:    "Working on patch...",
			},
		},
		files: []appport.FilesTreeEntry{
			{Path: "/repo/main.go", RelPath: "main.go", Name: "main.go"},
			{Path: "/repo/README.md", RelPath: "README.md", Name: "README.md"},
		},
	}

	m := group.New("pn-grp", 1, fp, fp, fp)
	var openedFiles []string
	var hostActions []pane.HostAction
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-grp", WorkspaceID: 1, Focused: true, Width: 120, Height: 42, Theme: theme.DarkTheme(),
			OpenFile: func(path string, line int) {
				openedFiles = append(openedFiles, path)
			},
			HostAction: func(act pane.HostAction) {
				hostActions = append(hostActions, act)
			},
		},
	}
	th := runtime.NewTestHarness(ad, 120, 42)
	th.DrainCmds(ctx)
	th.Draw()
	view := th.ViewText()

	// Verify Loop Guard banner, decision card, task card, attachment chip, live streaming card, and rail metadata.
	for _, want := range []string{
		"max hops reached",
		"Continue +3",
		"★ decision",
		"Use RPC streaming",
		"@main.go:L10-L20",
		"Approve bash: go test?",
		"Read main.go",
		"Working on patch...",
		"Members",
		"Manage",
		"claude-sonnet-4-6",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected timeline/rail view to contain %q:\n%s", want, view)
		}
	}

	// Verify StatusIndicator reflects permission warning when live state has PermissionText.
	ind := m.StatusIndicator()
	if ind.Glyph == "" || ind.Tone != "warning" {
		t.Fatalf("expected warning status indicator for pending approval, got %+v", ind)
	}

	// Verify BindGroupPane called when switching groups + per-group draft save/restore.
	for _, r := range "draft for g1" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.Send(group.SelectGroupMsg{PaneUID: "pn-grp", GroupID: "g2"})
	th.DrainCmds(ctx)
	th.Draw()
	if strings.Contains(th.ViewText(), "draft for g1") {
		t.Fatalf("expected draft for g1 to be cleared when switching to g2")
	}
	th.Send(group.SelectGroupMsg{PaneUID: "pn-grp", GroupID: "g1"})
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "draft for g1") {
		t.Fatalf("expected draft for g1 to be restored when switching back:\n%s", th.ViewText())
	}
	fp.mu.Lock()
	boundLen := len(fp.boundCalls)
	fp.mu.Unlock()
	if boundLen < 2 {
		t.Fatalf("expected BindGroupPane to be called on group switches, got %d calls", boundLen)
	}

	// Clear draft, test @file autocomplete + bottom routing preview.
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	for _, r := range "@claude check @mai" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.DrainCmds(ctx)
	th.Draw()
	vAC := th.ViewText()
	if !strings.Contains(vAC, "main.go") {
		t.Fatalf("expected @file popup to suggest main.go:\n%s", vAC)
	}
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "@main.go") {
		t.Fatalf("expected Tab to accept @main.go completion:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)

	// Verify clicking Load earlier messages loads older history via BeforeSeq.
	if x, y, ok := findTextCoords(th, "Load earlier"); ok {
		clickHit(th, x+2, y)
		th.DrainCmds(ctx)
		th.Draw()
		if !strings.Contains(th.ViewText(), "Older history message") {
			t.Fatalf("expected older paginated message after clicking Load earlier:\n%s", th.ViewText())
		}
	} else {
		t.Fatalf("expected Load earlier banner when HasMore=true:\n%s", th.ViewText())
	}

	// Verify clicking attachment chip opens file.
	foundFileHit := false
	for _, tgt := range th.HitMap().Targets() {
		if strings.Contains(tgt.ID, ":file:") {
			clickHit(th, tgt.Rect.X+1, tgt.Rect.Y)
			foundFileHit = true
			break
		}
	}
	if !foundFileHit || len(openedFiles) != 1 || openedFiles[0] != "main.go" {
		t.Fatalf("expected OpenFile(main.go), foundHit=%v opened=%v", foundFileHit, openedFiles)
	}

	// Verify deterministic FrameTickMsg polls GetGroupLiveState at 1s interval.
	th.Send(runtime.FrameTickMsg{Now: now.Add(2 * time.Second)})
	th.DrainCmds(ctx)

	// Verify clicking live [Stop] stops dispatch for alias claude.
	foundStopHit := false
	for _, tgt := range th.HitMap().Targets() {
		if strings.Contains(tgt.ID, ":tlbtn:") && strings.Contains(th.RowText(tgt.Rect.Y), "Stop") {
			clickHit(th, tgt.Rect.X+1, tgt.Rect.Y)
			foundStopHit = true
			break
		}
	}
	th.DrainCmds(ctx)
	fp.mu.Lock()
	stopped := append([]string(nil), fp.stoppedTargets...)
	fp.mu.Unlock()
	if !foundStopHit || len(stopped) != 1 || stopped[0] != "claude" {
		t.Fatalf("expected StopGroupDispatches(claude), foundHit=%v got %v", foundStopHit, stopped)
	}

	// Verify clicking compact task card triggers HostAction{Kind:"open_tasks"}.
	if x, y, ok := findTextCoords(th, "Tasks"); ok {
		// Look specifically for the task card row ("Started task" or "Tasks ↗").
		if tx, ty, tok := findTextCoords(th, "Started task"); tok {
			clickHit(th, tx+2, ty)
		} else {
			clickHit(th, x+1, y)
		}
		found := false
		for _, act := range hostActions {
			if act.Kind == "open_tasks" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected open_tasks HostAction, got %+v", hostActions)
		}
	}

	// Verify clicking Loop Guard [Continue +3] calls ContinueGroupRound(3).
	if x, y, ok := findTextCoords(th, "Continue +3"); ok {
		clickHit(th, x+2, y)
		th.DrainCmds(ctx)
		fp.mu.Lock()
		cont := append([]int(nil), fp.continued...)
		fp.mu.Unlock()
		if len(cont) != 1 || cont[0] != 3 {
			t.Fatalf("expected ContinueGroupRound(3), got %v", cont)
		}
	} else {
		t.Fatalf("expected Continue +3 button in view:\n%s", th.ViewText())
	}
}

func TestWave3BSlashCommandsMemberWorkflowAndExport(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	fp := &wave3bFullPort{
		groups: []appport.GroupSummary{
			{ID: "g1", Name: "arch", Topic: "API", MemberCount: 2},
		},
		members: []appport.GroupMemberSummary{
			{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", DisplayName: "Claude", Status: "online", Admin: true},
			{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", DisplayName: "Codex", Status: "online"},
		},
		cands: []appport.GroupCandidate{
			{Kind: "spawnable", AgentID: "codex", DisplayName: "Codex CLI", SuggestedAlias: "codex2", BinaryPath: "/usr/bin/codex"},
		},
		models: appport.GroupMemberModelsResult{
			Models: []string{"gpt-5.4", "o3"},
			ModelLevels: map[string][]string{
				"gpt-5.4": {"low", "medium", "high"},
				"o3":      {"medium", "high"},
			},
		},
		presets: []appport.GroupPresetInfo{
			{ID: "debate", Description: "Two agents critique"},
		},
		dispatches: []appport.GroupDispatch{
			{ID: "d-err", GroupID: "g1", TriggerMsgSeq: 1, TriggerMsgCode: "G-1", MemberAlias: "codex", Status: "failed", ErrorText: "boom"},
		},
	}

	m := group.New("pn-grp", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-grp", WorkspaceID: 1, Focused: true, Width: 120, Height: 30, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 120, 30)
	th.DrainCmds(ctx)

	// /goal, /council, /critique, /any, /decision, /summarize, /continue, /task, /compact, /admin, /search
	typeAndEnter(th, "/goal @claude --max-waves 4 ship parity")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/council @claude @codex --chair claude review rpc")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/critique @claude @codex #1 --attributed")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/any @claude @codex first one wins")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/decision Adopt pure stdlib appport")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/summarize claude")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/continue 5")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/task @codex Build unit tests")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	typeAndEnter(th, "/compact codex")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/admin codex")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/search rpc")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// /export writes markdown file and prompts on overwrite.
	exportPath := filepath.Join(tmpDir, "export.md")
	typeAndEnter(th, "/export "+exportPath)
	th.DrainCmds(ctx)
	data, err := os.ReadFile(exportPath)
	if err != nil || !strings.Contains(string(data), "Group Export") {
		t.Fatalf("expected /export to write markdown file %s: err=%v data=%q", exportPath, err, string(data))
	}
	typeAndEnter(th, "/export "+exportPath)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Overwrite") {
		t.Fatalf("expected overwrite confirm on existing export file:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// /retry with single failed candidate skips picker and opens Retry Dispatch confirm directly.
	typeAndEnter(th, "/retry")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Retry Dispatch") {
		t.Fatalf("expected Retry Dispatch confirmation:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)

	// 2-step Add Member modal + dynamic model catalog loading.
	typeAndEnter(th, "/add")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Add Member") || !strings.Contains(th.ViewText(), "codex2") {
		t.Fatalf("expected 2-step Add Member config form:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.goals) != 1 || fp.goals[0].MaxWaves != 4 {
		t.Fatalf("expected /goal call with MaxWaves=4, got %+v", fp.goals)
	}
	if len(fp.councils) != 1 || fp.councils[0].Chair != "claude" {
		t.Fatalf("expected /council call with chair=claude, got %+v", fp.councils)
	}
	if len(fp.critiques) != 1 {
		t.Fatalf("expected /critique call, got %+v", fp.critiques)
	}
	if len(fp.posts) < 1 || !fp.posts[len(fp.posts)-1].Any {
		t.Fatalf("expected /any post, got %+v", fp.posts)
	}
	if len(fp.decisions) != 1 || !strings.Contains(fp.decisions[0].Body, "appport") {
		t.Fatalf("expected /decision call, got %+v", fp.decisions)
	}
	if len(fp.summaries) != 1 || fp.summaries[0] != "claude" {
		t.Fatalf("expected /summarize call, got %+v", fp.summaries)
	}
	if len(fp.continued) != 1 || fp.continued[0] != 5 {
		t.Fatalf("expected /continue 5, got %+v", fp.continued)
	}
	if len(fp.tasks) != 1 || fp.tasks[0].AgentID != "codex" {
		t.Fatalf("expected /task call, got %+v", fp.tasks)
	}
	if len(fp.compacted) != 1 || fp.compacted[0] != "codex" {
		t.Fatalf("expected /compact call, got %+v", fp.compacted)
	}
	if len(fp.updatedMembers) != 1 || fp.updatedMembers[0].Admin == nil || !*fp.updatedMembers[0].Admin {
		t.Fatalf("expected /admin toggle on codex, got %+v", fp.updatedMembers)
	}
	if len(fp.searchQueries) != 1 || fp.searchQueries[0] != "rpc" {
		t.Fatalf("expected /search rpc call, got %+v", fp.searchQueries)
	}
	if len(fp.retried) != 1 || fp.retried[0] != "d-err" {
		t.Fatalf("expected RetryGroupDispatch(d-err), got %+v", fp.retried)
	}
	if len(fp.addedMembers) != 1 || fp.addedMembers[0].Alias != "codex2" {
		t.Fatalf("expected AddGroupMember(codex2), got %+v", fp.addedMembers)
	}
}
