package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/group"
)

// fakeGroupMemberPort implements ONLY the narrow GroupMemberPort without
// embedding the full GroupPort or requiring a WorkspaceManager.
type fakeGroupMemberPort struct {
	mu          sync.Mutex
	members     []group.Member
	candidates  []group.AgentCandidate
	listErr     error
	candErr     error
	addFn       func(ctx context.Context, req group.AddMemberRequest) (group.Member, error)
	updateFn    func(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error)
	removeByID  func(groupRef, id string, closePane bool) (group.Member, error)
	reopenFn    func(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error)
	wakeFn      func(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error)
	hideManyFn  func(groupRef string, aliases []string) (group.HideResult, error)
	hideOneFn   func(paneID int, groupID string) error
	models      []string
	addedReqs   []group.AddMemberRequest
	updatedReqs []group.UpdateMemberRequest
	removedIDs  []string
	removedClos []bool
	wakeCalls   int
	reopenCalls int
	hideCalls   int
}

var _ GroupMemberPort = (*fakeGroupMemberPort)(nil)

func (f *fakeGroupMemberPort) ListMembers(_ string) ([]group.Member, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]group.Member(nil), f.members...), nil
}

func (f *fakeGroupMemberPort) GroupMembers(ref string) ([]group.Member, error) {
	return f.ListMembers(ref)
}

func (f *fakeGroupMemberPort) ListGroupCandidates(_ string) ([]group.AgentCandidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.candErr != nil {
		return nil, f.candErr
	}
	return append([]group.AgentCandidate(nil), f.candidates...), nil
}

func (f *fakeGroupMemberPort) AddGroupMember(ctx context.Context, req group.AddMemberRequest) (group.Member, error) {
	f.mu.Lock()
	f.addedReqs = append(f.addedReqs, req)
	fn := f.addFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return group.Member{ID: "m-new", GroupID: req.Group, Alias: req.Alias, AgentID: req.AgentID}, nil
}

func (f *fakeGroupMemberPort) UpdateGroupMember(ctx context.Context, req group.UpdateMemberRequest) (group.Member, error) {
	f.mu.Lock()
	f.updatedReqs = append(f.updatedReqs, req)
	fn := f.updateFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return group.Member{ID: req.Member, GroupID: req.Group, Alias: "claude"}, nil
}

func (f *fakeGroupMemberPort) RemoveGroupMember(groupRef, alias string, closePane bool) (group.Member, error) {
	return f.RemoveGroupMemberByID(groupRef, alias, closePane)
}

func (f *fakeGroupMemberPort) RemoveGroupMemberByID(groupRef, id string, closePane bool) (group.Member, error) {
	f.mu.Lock()
	f.removedIDs = append(f.removedIDs, id)
	f.removedClos = append(f.removedClos, closePane)
	fn := f.removeByID
	f.mu.Unlock()
	if fn != nil {
		return fn(groupRef, id, closePane)
	}
	return group.Member{ID: id, GroupID: groupRef, Alias: "claude"}, nil
}

func (f *fakeGroupMemberPort) ReopenGroupMember(ctx context.Context, groupRef, memberRef string, forceHidden *bool) (group.Member, error) {
	f.mu.Lock()
	f.reopenCalls++
	fn := f.reopenFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, groupRef, memberRef, forceHidden)
	}
	return group.Member{ID: memberRef, GroupID: groupRef, Alias: "claude", SessionResumed: true}, nil
}

func (f *fakeGroupMemberPort) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string, forceHidden *bool) (group.WakeResult, error) {
	f.mu.Lock()
	f.wakeCalls++
	fn := f.wakeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, groupRef, aliases, forceHidden)
	}
	return group.WakeResult{}, nil
}

func (f *fakeGroupMemberPort) HideGroupSessions(groupRef string, aliases []string) (group.HideResult, error) {
	f.mu.Lock()
	f.hideCalls++
	fn := f.hideManyFn
	f.mu.Unlock()
	if fn != nil {
		return fn(groupRef, aliases)
	}
	return group.HideResult{}, nil
}

func (f *fakeGroupMemberPort) HideGroupSession(paneID int, groupID string) error {
	f.mu.Lock()
	fn := f.hideOneFn
	f.mu.Unlock()
	if fn != nil {
		return fn(paneID, groupID)
	}
	return nil
}

func (f *fakeGroupMemberPort) MemberModels(_ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.models...), nil
}

func (f *fakeGroupMemberPort) CompactGroupMembers(_ context.Context, _, _ string) (int, error) {
	return 0, nil
}

func drainOnePost(t *testing.T, a *App) {
	t.Helper()
	select {
	case fn := <-a.postCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UI post callback")
	}
}

func TestGroupMemberManagementFlowWithStandaloneFake(t *testing.T) {
	t.Parallel()

	mp := &fakeGroupMemberPort{
		candidates: []group.AgentCandidate{
			{
				Kind:           "installed_cli",
				AgentID:        "claude",
				DisplayName:    "Claude Code",
				SuggestedAlias: "claude",
				Hooked:         true,
			},
		},
		members: []group.Member{
			{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", Source: group.SourceSpawned, Admin: false},
		},
	}

	app := New(AppOptions{GroupMembers: mp})
	defer app.Close()

	// 1. Add member modal -> candidate list -> submit form -> AddGroupMember called.
	app.modalCtrl.openGroupAddMemberModal("g1")
	if app.modal == nil || !app.modal.Loading {
		t.Fatalf("expected loading Add Agent modal, got %+v", app.modal)
	}
	drainOnePost(t, app)
	if app.modal.Loading || len(app.modal.Items) != 1 {
		t.Fatalf("expected 1 loaded candidate, got loading=%v items=%d", app.modal.Loading, len(app.modal.Items))
	}
	// Select candidate -> opens form modal.
	app.modal.Items[0].Action()
	if app.formModal == nil {
		t.Fatal("expected Add Member form modal to open")
	}
	if err := app.formModal.OnSubmit(
		map[string]string{"alias": "reviewer", "role": "Security", "worktree": "Shared workspace"},
		map[string]bool{"hidden": true, "history": true, "admin": true},
	); err != nil {
		t.Fatalf("OnSubmit failed: %v", err)
	}
	drainOnePost(t, app)
	if !strings.Contains(app.toast, "Added @reviewer") {
		t.Fatalf("expected added toast, got %q", app.toast)
	}
	mp.mu.Lock()
	if len(mp.addedReqs) != 1 || mp.addedReqs[0].Alias != "reviewer" || !mp.addedReqs[0].Admin || mp.addedReqs[0].Role != "Security" {
		t.Fatalf("unexpected AddGroupMember request: %+v", mp.addedReqs)
	}
	mp.mu.Unlock()

	// 2. Toggle admin modal via narrow GroupMemberPort.
	app.modalCtrl.openGroupAdminPickerModal(&groupPaneView{groupID: "g1"})
	if app.modal == nil || len(app.modal.Items) != 1 {
		t.Fatalf("expected Group Admins modal with 1 member, got %+v", app.modal)
	}
	app.modal.Items[0].Action()
	if !strings.Contains(app.toast, "Granted admin to @claude") {
		t.Fatalf("expected grant admin toast, got %q", app.toast)
	}
	mp.mu.Lock()
	if len(mp.updatedReqs) != 1 || mp.updatedReqs[0].Admin == nil || !*mp.updatedReqs[0].Admin {
		t.Fatalf("unexpected UpdateGroupMember request: %+v", mp.updatedReqs)
	}
	mp.mu.Unlock()

	// 3. Remove member confirms & delegates to RemoveGroupMemberByID.
	app.modalCtrl.confirmRemoveGroupMember("g1", "claude")
	if app.modal == nil || len(app.modal.Items) < 2 {
		t.Fatalf("expected confirm remove modal with Remove & Close option, got %+v", app.modal)
	}
	// Extra item ("Remove & Close pane") passes closePane=true.
	app.modal.Items[1].Action()
	if !strings.Contains(app.toast, "Removed @claude") {
		t.Fatalf("expected removed toast, got %q", app.toast)
	}
	mp.mu.Lock()
	if len(mp.removedIDs) != 1 || mp.removedIDs[0] != "m1" || !mp.removedClos[0] {
		t.Fatalf("unexpected RemoveGroupMemberByID args: ids=%v close=%v", mp.removedIDs, mp.removedClos)
	}
	mp.mu.Unlock()

	// 4. Wake members: partial failure warning + cache invalidation + error path.
	gv := &groupPaneView{groupID: "g1", cacheValid: true}
	app.groupCtrl.views[1] = gv
	mp.wakeFn = func(_ context.Context, _ string, _ []string, _ *bool) (group.WakeResult, error) {
		return group.WakeResult{
			Woken:  []group.Member{{Alias: "claude"}},
			Failed: []group.WakeMemberFailure{{Alias: "codex", Error: "binary missing"}},
		}, nil
	}
	app.groupCtrl.wakeGroupMembers("g1", nil)
	// Duplicate call while wake in flight is refused cleanly.
	app.groupCtrl.wakeGroupMembers("g1", nil)
	if !strings.Contains(app.toast, "Already waking") {
		t.Fatalf("expected already-waking guard toast, got %q", app.toast)
	}
	drainOnePost(t, app)
	if gv.cacheValid {
		t.Fatal("expected wake to invalidate groupPaneView cache")
	}
	if app.toastLevel != ToastWarn || !strings.Contains(app.toast, "Woke 1 member(s), 1 failed") {
		t.Fatalf("expected partial wake warning, got level=%v toast=%q", app.toastLevel, app.toast)
	}

	// 5. Hide members: success, partial failure, already hidden, error refusal.
	gv.cacheValid = true
	mp.hideManyFn = func(_ string, _ []string) (group.HideResult, error) {
		return group.HideResult{Hidden: []string{"claude"}}, nil
	}
	app.groupCtrl.hideGroupMembers("g1", []string{"claude"})
	if gv.cacheValid {
		t.Fatal("expected hideGroupMembers to invalidate groupPaneView cache")
	}
	if app.toastLevel != ToastSuccess || !strings.Contains(app.toast, "Hidden 1 member pane(s)") {
		t.Fatalf("expected hidden success toast, got level=%v toast=%q", app.toastLevel, app.toast)
	}

	mp.hideManyFn = func(_ string, _ []string) (group.HideResult, error) {
		return group.HideResult{}, errors.New("group locked")
	}
	app.groupCtrl.hideGroupMembers("g1", nil)
	if app.toastLevel != ToastError || !strings.Contains(app.toast, "Hide failed: group locked") {
		t.Fatalf("expected hide error toast, got level=%v toast=%q", app.toastLevel, app.toast)
	}

	// 6. Reopen member in background passes forceHidden=true and reports resumed toast.
	var gotHidden *bool
	mp.reopenFn = func(_ context.Context, _, _ string, forceHidden *bool) (group.Member, error) {
		gotHidden = forceHidden
		return group.Member{ID: "m1", GroupID: "g1", Alias: "claude", SessionResumed: true}, nil
	}
	app.groupCtrl.reopenGroupMember(group.Member{ID: "m1", GroupID: "g1", Alias: "claude"}, false)
	drainOnePost(t, app)
	if gotHidden == nil || !*gotHidden {
		t.Fatalf("expected forceHidden=true for background reopen, got %v", gotHidden)
	}
	if !strings.Contains(app.toast, "Resumed @claude") {
		t.Fatalf("expected resumed toast, got %q", app.toast)
	}
}
