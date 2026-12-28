package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/groupctx"
	"dodo/internal/group"
)

func setupFakeCodexInPATH(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nif [ \"$1\" = --help ]; then echo --config; exit; fi\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestWakeGroupMembersAndUserNamePropagation(t *testing.T) {
	setupFakeCodexInPATH(t)
	cfg := config.Default()
	cfg.UserName = `Alice "<Dev>"`
	m := NewWorkspaceManager(ManagerOptions{
		Root:   t.TempDir(),
		Config: cfg,
	})
	defer m.Close()

	if got := m.EffectiveUserName(); got != `Alice "<Dev>"` {
		t.Fatalf("EffectiveUserName = %q", got)
	}

	eng, disp, err := m.Groups().groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("wake-room", "test", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	// Add 1 online member, 2 offline members, 1 unavailable agent, and 1 reopening member.
	hidden := true
	online, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: g.ID, AgentID: "codex", Alias: "online", Source: group.SourceSpawned, ManagedHidden: &hidden,
	})
	if err != nil {
		t.Fatalf("AddGroupMember online: %v", err)
	}
	off1, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "off1", AgentID: "codex", Source: group.SourceSpawned, ManagedHidden: true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	off2, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "off2", AgentID: "codex", Source: group.SourceSpawned, ManagedHidden: true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "broken", AgentID: "no-such-agent-binary-xyz", Source: group.SourceSpawned, ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "busy", AgentID: "codex", Source: group.SourceSpawned, ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	members, _ := eng.Store().ListMembers(g.ID)
	var busyID string
	for _, mem := range members {
		if mem.Alias == "busy" {
			busyID = mem.ID
		}
	}
	disp.SetReopeningForTest(busyID, true)
	defer disp.SetReopeningForTest(busyID, false)

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Groups().WakeGroupMembers(cancelled, g.ID, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wake should not launch any panes: %v", err)
	}
	if _, err := m.Groups().WakeGroupMembers(t.Context(), g.ID, []string{",", ""}, nil); !errors.Is(err, group.ErrMemberNotFound) {
		t.Fatalf("empty explicit targets should not wake everyone: %v", err)
	}
	res, err := m.Groups().WakeGroupMembers(context.Background(), g.ID, nil, config.BoolPtr(true))
	if err != nil {
		t.Fatalf("WakeGroupMembers: %v", err)
	}
	if res.AlreadyOnline != 1 {
		t.Fatalf("AlreadyOnline = %d, want 1 (%+v)", res.AlreadyOnline, res)
	}
	if res.AlreadyWaking != 1 {
		t.Fatalf("AlreadyWaking = %d, want 1 (%+v)", res.AlreadyWaking, res)
	}
	if len(res.Woken) != 2 || res.Woken[0].Alias != off1.Alias || res.Woken[1].Alias != off2.Alias {
		t.Fatalf("expected [off1, off2] woken in deterministic order, got %+v", res.Woken)
	}
	if len(res.Failed) != 1 || res.Failed[0].Alias != "broken" {
		t.Fatalf("expected [broken] failure, got %+v", res.Failed)
	}
	subset, err := m.Groups().WakeGroupMembers(t.Context(), g.ID, []string{"@Online,@off1", online.ID}, nil)
	if err != nil || subset.AlreadyOnline != 2 || len(subset.Failed) != 0 || subset.AlreadyWaking != 0 {
		t.Fatalf("expected exactly two distinct selected members: %+v err=%v", subset, err)
	}

	// Unknown explicit alias returns ErrMemberNotFound.
	if _, err := m.Groups().WakeGroupMembers(context.Background(), g.ID, []string{"missing"}, nil); !errors.Is(err, group.ErrMemberNotFound) {
		t.Fatalf("expected ErrMemberNotFound, got %v", err)
	}

	// Verify XML attribute escaping for custom userName with quotes/angle brackets.
	sendResp, err := m.Groups().Group(context.Background(), group.Request{
		Op:    "group.send",
		Group: g.ID,
		Body:  "@online ping",
	})
	if err != nil {
		t.Fatalf("muxGroup send: %v", err)
	}
	if sendResp.Message == nil || sendResp.Message.SenderAlias != `Alice "<Dev>"` {
		t.Fatalf("expected SenderAlias=%q, got %+v", `Alice "<Dev>"`, sendResp.Message)
	}
	openTag, _ := groupctx.HistoryMessageTags(*sendResp.Message)
	if !strings.Contains(openTag, `from="@Alice &#34;&lt;Dev&gt;&#34;"`) {
		t.Fatalf("expected HTML-escaped from attribute, got %q", openTag)
	}

	// Archived group rejects wake.
	if _, err := m.ArchiveGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Groups().WakeGroupMembers(context.Background(), g.ID, nil, nil); !errors.Is(err, group.ErrGroupArchived) {
		t.Fatalf("expected ErrGroupArchived, got %v", err)
	}
}

func TestHideGroupSessions(t *testing.T) {
	setupFakeCodexInPATH(t)
	cfg := config.Default()
	m := NewWorkspaceManager(ManagerOptions{
		Root:   t.TempDir(),
		Config: cfg,
	})
	defer m.Close()

	eng, _, err := m.Groups().groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("hide-room", "test", 0, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	visible := false
	hidden := true
	if _, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: g.ID, AgentID: "codex", Alias: "vis1", Source: group.SourceSpawned, ManagedHidden: &visible,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: g.ID, AgentID: "codex", Alias: "vis2", Source: group.SourceSpawned, ManagedHidden: &visible,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: g.ID, AgentID: "codex", Alias: "already_bg", Source: group.SourceSpawned, ManagedHidden: &hidden,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID: g.ID, Alias: "off", AgentID: "codex", Source: group.SourceSpawned, ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}

	res, err := m.Groups().HideGroupSessions(g.ID, nil)
	if err != nil {
		t.Fatalf("HideGroupSessions: %v", err)
	}
	if len(res.Hidden) != 2 || res.Hidden[0] != "vis1" || res.Hidden[1] != "vis2" {
		t.Fatalf("expected [vis1 vis2] hidden, got %+v", res)
	}
	if res.AlreadyHidden != 1 || res.Offline != 1 || len(res.Failed) != 0 {
		t.Fatalf("unexpected counts: %+v", res)
	}

	// Second run reports all online members already hidden.
	res2, err := m.Groups().HideGroupSessions(g.ID, nil)
	if err != nil {
		t.Fatalf("second HideGroupSessions: %v", err)
	}
	if len(res2.Hidden) != 0 || res2.AlreadyHidden != 3 || res2.Offline != 1 {
		t.Fatalf("unexpected second hide result: %+v", res2)
	}

	// Members remain online (just hidden).
	members, err := m.GroupMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.Alias == "vis1" || mem.Alias == "vis2" {
			if mem.Status == "offline" || !mem.Hidden {
				t.Fatalf("expected @%s online and hidden, got %+v", mem.Alias, mem)
			}
		}
	}

	// Unknown explicit alias returns ErrMemberNotFound.
	if _, err := m.Groups().HideGroupSessions(g.ID, []string{"nope"}); !errors.Is(err, group.ErrMemberNotFound) {
		t.Fatalf("expected ErrMemberNotFound, got %v", err)
	}
}
