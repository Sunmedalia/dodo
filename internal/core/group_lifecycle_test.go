package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"dodo/internal/config"
	"dodo/internal/group"
)

func TestGroupPresetsCreateAndPartialSkip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	root := t.TempDir()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nif [ \"$1\" = --help ]; then echo --config; exit; fi\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfg := config.Default()
	mode := "independent"
	hops := 2
	cfg.GroupPresets = map[string]config.GroupPreset{
		"mixed": {
			Description: "One valid CLI + one missing CLI",
			Topic:       "Preset topic",
			Policy: &config.GroupPresetPolicy{
				DispatchMode: &mode,
				MaxAgentHops: &hops,
			},
			Members: []config.GroupPresetMember{
				{Agent: "codex", Alias: "lead", Role: "Chair", Model: "gpt-5-codex", Effort: "high"},
				{Agent: "definitely-nonexistent-cli-xyz", Alias: "missing", Role: "Missing"},
			},
		},
	}
	m := NewWorkspaceManager(ManagerOptions{
		Root:      root,
		Config:    cfg,
		InboxPath: filepath.Join(root, "inbox", "test.jsonl"),
	})
	t.Cleanup(m.Close)

	presets := m.Groups().ListGroupPresets()
	foundMixed := false
	for _, p := range presets {
		if p.ID == "mixed" {
			foundMixed = true
		}
	}
	if !foundMixed {
		t.Fatalf("expected mixed preset in ListGroupPresets, got %+v", presets)
	}

	res, err := m.Groups().CreateGroupFromPreset(t.Context(), "preset-room", "", "mixed", 0, nil, nil)
	if err != nil {
		t.Fatalf("CreateGroupFromPreset: %v", err)
	}
	if res.Group.Topic != "Preset topic" || res.Group.Policy.DispatchMode != group.DispatchModeIndependent || res.Group.Policy.MaxAgentHops != 2 {
		t.Fatalf("unexpected group from preset: %+v", res.Group)
	}
	if len(res.Added) != 1 || res.Added[0].Alias != "lead" || res.Added[0].ModelOverride != "gpt-5-codex" || res.Added[0].ReasoningEffort != "high" {
		t.Fatalf("unexpected added members: %+v", res.Added)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Alias != "missing" || res.Skipped[0].Error == "" {
		t.Fatalf("unexpected skipped members: %+v", res.Skipped)
	}
}

func TestArchiveGroupCancelsDispatchesAndUnarchives(t *testing.T) {
	m, eng, g := groupFixture(t)
	postRes, err := eng.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@bob hello",
	})
	if err != nil || len(postRes.Dispatches) != 1 {
		t.Fatalf("expected 1 dispatch: %+v err=%v", postRes, err)
	}

	archived, err := m.ArchiveGroup(g.ID)
	if err != nil {
		t.Fatalf("ArchiveGroup: %v", err)
	}
	if !archived.Archived {
		t.Fatal("expected archived=true")
	}
	d, err := eng.Store().GetDispatch(postRes.Dispatches[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != group.DispatchCancelled {
		t.Fatalf("expected dispatch cancelled on archive, got %s", d.Status)
	}
	active, _ := m.Groups().ListGroups()
	if len(active) != 0 {
		t.Fatalf("expected 0 active groups, got %+v", active)
	}
	all, _ := m.Groups().ListGroupsWithOptions(true)
	if len(all) != 1 || !all[0].Archived {
		t.Fatalf("expected 1 archived group, got %+v", all)
	}

	unarchived, err := m.Groups().UnarchiveGroup(g.ID)
	if err != nil || unarchived.Archived {
		t.Fatalf("UnarchiveGroup failed: %+v err=%v", unarchived, err)
	}
	active, _ = m.Groups().ListGroups()
	if len(active) != 1 || active[0].ID != g.ID {
		t.Fatalf("expected group restored to active list, got %+v", active)
	}
}

func TestArchivedGroupRejectsMutationsAndEnsureDefaultSkipsArchived(t *testing.T) {
	m, eng, g := groupFixture(t)
	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatalf("ArchiveGroup: %v", err)
	}
	if _, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "nope"}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on PostMessage, got %v", err)
	}
	if _, err := eng.Store().UpdateGroupTopic(g.ID, "nope"); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on UpdateGroupTopic, got %v", err)
	}
	if _, err := m.Groups().UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: "alice", NewAlias: "al"}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived on UpdateGroupMember, got %v", err)
	}

	// Archiving #general must not cause EnsureDefaultGroup to return an archived group.
	gen, err := eng.Store().EnsureDefaultGroup(1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ArchiveGroup(gen.ID); err != nil {
		t.Fatal(err)
	}
	next, err := eng.Store().EnsureDefaultGroup(1)
	if err != nil {
		t.Fatal(err)
	}
	if next.Archived || next.ID == gen.ID {
		t.Fatalf("expected active replacement default group, got %+v", next)
	}
}

func TestStoreUpdateMemberPersistsSourceAndArchivedRejectsMembers(t *testing.T) {
	m, eng, g := groupFixture(t)
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Source = group.SourceAttached
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Promote back to spawned and re-read from SQLite.
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Source = group.SourceSpawned
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	members, err := eng.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.Alias == "alice" && mem.Source != group.SourceSpawned {
			t.Fatalf("expected source=spawned persisted in SQLite, got %q", mem.Source)
		}
	}
	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{GroupID: g.ID, Alias: "dave", AgentID: "codex"}, false); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived from Store.AddMember, got %v", err)
	}
	if _, err := eng.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.Role = "x"
		return nil
	}); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived from Store.UpdateMember, got %v", err)
	}
}

func TestGroupHistoryPerMember(t *testing.T) {
	m, _, g := groupFixture(t)
	for _, skip := range []bool{true, false} {
		_, err := m.Groups().UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: "bob", SkipHistory: &skip})
		if err != nil {
			t.Fatal(err)
		}
		for _, alias := range []string{"alice", "bob"} {
			uid := "pn_" + alias
			deny := alias == "bob" && skip
			_, err = m.Groups().Group(t.Context(), group.Request{Op: "group.history", Group: g.ID, CallerPaneUID: uid, CallerIsMCP: true})
			if (err != nil) != deny {
				t.Fatalf("%s history deny=%v err=%v", alias, deny, err)
			}
		}
	}
}

func TestDeleteGroupClosesOwnedPanesOnly(t *testing.T) {
	m, e, g := groupFixture(t)
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	attached := m.newWorkspaceTabLocked(ws, PaneTerminal)
	owned := m.newWorkspaceTabLocked(ws, PaneTerminal)
	hidden := m.newPaneWithOptsLocked(ws, ws.WorkspaceTab, PaneTerminal, terminalSpawnOpts{})
	hidden.OwnerGroupID = g.ID
	ws.WorkspaceTab.Hidden = append(ws.WorkspaceTab.Hidden, &HiddenPane{PaneID: hidden.ID, GroupManaged: true})
	owned.OwnerGroupID = g.ID
	m.mu.Unlock()
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "attached", AgentID: "pi", PaneUID: attached.UID, Source: group.SourceAttached}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Groups().DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if m.WorkerPaneID(hidden.UID) != 0 || m.WorkerPaneID(owned.UID) != 0 || m.WorkerPaneID(attached.UID) == 0 {
		t.Fatal("expected only the attached pane to survive")
	}

	// Second case: every pane in the workspace (1 visible + 1 hidden) belongs to the deleted group.
	g2, err := e.Store().CreateGroup("owned-only", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	ws2, onlyVis := m.CreateSharedWorkspace("owned-only-ws", PaneTerminal)
	m.mu.Lock()
	onlyVis.OwnerGroupID = g2.ID
	onlyHidden := m.newPaneWithOptsLocked(ws2, ws2.WorkspaceTab, PaneTerminal, terminalSpawnOpts{})
	onlyHidden.OwnerGroupID = g2.ID
	ws2.WorkspaceTab.Hidden = append(ws2.WorkspaceTab.Hidden, &HiddenPane{PaneID: onlyHidden.ID, GroupManaged: true})
	m.mu.Unlock()
	if _, err := m.Groups().DeleteGroup(g2.ID); err != nil {
		t.Fatal(err)
	}
	if m.WorkerPaneID(onlyVis.UID) != 0 || m.WorkerPaneID(onlyHidden.UID) != 0 {
		t.Fatal("expected both owned panes in workspace to be closed")
	}
	m.mu.RLock()
	remaining := len(ws2.Panes)
	hasTab := ws2.WorkspaceTab != nil
	var survivingOwner string
	for _, p := range ws2.Panes {
		survivingOwner = p.OwnerGroupID
	}
	m.mu.RUnlock()
	if remaining != 1 || !hasTab || survivingOwner != "" {
		t.Fatalf("expected valid replacement pane, got remaining=%d hasTab=%v owner=%q", remaining, hasTab, survivingOwner)
	}
}
