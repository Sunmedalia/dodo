package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/group"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func TestGroupCodexLaunchAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" >> \"$DODO_TEST_ARGS\"\nexec sleep 30\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(dir, "args")
	t.Setenv("DODO_TEST_ARGS", path)
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl")})
	t.Cleanup(m.Close)
	res, err := m.backend.ToolResolver().Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "codex"}, DisallowBatch: true})
	if err != nil || res.Path != bin {
		t.Fatalf("test executable not selected: %v %v", res, err)
	}
	g, err := m.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	checkArgs := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; {
			data, _ := os.ReadFile(path)
			if strings.HasSuffix(strings.TrimSpace(string(data)), want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected %s in %q", want, data)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	resp, err := m.muxGroup(t.Context(), group.Request{Op: "group.add_member", Group: g.ID, AgentID: "codex", ModelOverride: "test-model"})
	if err != nil || resp.Member == nil || resp.Member.PrivilegeMode != "full" {
		t.Fatal(resp.Member, err)
	}
	checkArgs("--model test-model --sandbox danger-full-access --ask-for-approval never")
	mem := resp.Member
	if _, err = m.muxGroup(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "--bogus"}); err == nil {
		t.Fatal("accepted invalid privilege mode")
	}
	resp, err = m.muxGroup(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "read-only", Restart: true})
	if err != nil || resp.Member == nil || resp.Member.ID != mem.ID || resp.Member.PrivilegeMode != "read-only" {
		t.Fatal(resp.Member, err)
	}
	checkArgs("--model test-model --sandbox read-only --ask-for-approval on-request")
	if _, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: mem.PaneUID, PrivilegeMode: "full"}); err == nil {
		t.Fatal("attached pane accepted launch override")
	}
	if _, err = groupPrivilegeArgs("pi", "full"); err == nil {
		t.Fatal("unrelated CLI accepted override")
	}
	if args, err := groupPrivilegeArgs("codex", "default"); err != nil || len(args) != 0 {
		t.Fatal(args, err)
	}
}

func TestGroupCodexStartupAndDelivery(t *testing.T) {
	m, e, g := groupFixture(t)
	p, _ := m.newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("codex", 4242)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	tab := p.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	feed := func(lines string) {
		tab.VTMu.Lock()
		defer tab.VTMu.Unlock()
		sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H" + lines))
	}
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "start-only"})
	mem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", Source: group.SourceSpawned, PaneUID: p.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	d := m.groups.dispatcher
	d.bindTerminal(mem.ID, groupTerminalBinding{uid: p.UID, session: sess})
	feed("Loading hooks…\r\n› Ask Codex")
	if d.terminalMatches(mem, sess, true) {
		t.Fatal("SessionStart accepted before hooks finished")
	}
	for _, screen := range []string{"Starting MCP servers", "Working (esc to interrupt)\r\n› Ask", "› 1. Trust folder\r\nEnter to confirm"} {
		if ready, _ := codexComposerState(strings.Split(screen, "\r\n")); ready {
			t.Fatalf("accepted %q", screen)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	for turn, source := range []string{group.CapturePTYCapture, group.CaptureHookStop} {
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@codex unique request"})
		if err != nil || len(post.Dispatches) != 1 {
			t.Fatal(post, err)
		}
		dsp := post.Dispatches[0]
		done := make(chan struct{})
		go func() {
			defer close(done)
			d.runJob(groupDispatchJob{ctx: ctx, g: g, trigger: post.Message, dispatch: dsp})
		}()
		if turn == 0 {
			time.Sleep(250 * time.Millisecond)
			if backend.String() != "" {
				t.Fatal("pasted during startup")
			}
			feed("Would you like to trust this folder?\r\n› 1. Yes\r\n  2. No\r\nEnter to confirm")
			for deadline := time.Now().Add(2 * time.Second); ; {
				cur, _ := e.Store().GetDispatch(dsp.ID)
				if cur.Status == group.DispatchPermission {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("unreported startup prompt", cur)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if backend.String() != "" {
				t.Fatal("submitted approval")
			}
			feed("› Ask Codex")
		}
		for {
			cur, _ := e.Store().GetDispatch(dsp.ID)
			if cur.Status == group.DispatchWorking {
				break
			}
			if ctx.Err() != nil || group.IsTerminalDispatchStatus(cur.Status) {
				t.Fatalf("turn %d stalled: %+v", turn, cur)
			}
			time.Sleep(10 * time.Millisecond)
		}
		sent := backend.String()
		if !strings.Contains(sent, "BEGIN-"+dsp.ID) || strings.Contains(sent, "dodo group reply") || strings.Contains(sent, "Read full group context") || strings.Count(sent, "unique request") != turn+1 {
			t.Fatalf("bad payload: %s", sent)
		}
		m.notifyGroupHookStop(p.UID, "hook finished", map[string]any{"dispatch_id": dsp.ID})
		reply := "BEGIN-" + dsp.ID + "\r\n\r\n回答\r\n\r\nEND-" + dsp.ID
		if turn == 0 {
			feed("• BEGIN-" + dsp.ID + "\r\n\r\n部分回答\r\nWorking (esc to interrupt)\r\n› Ask Codex")
			for deadline := time.Now().Add(2 * time.Second); m.GroupReplyPreview(dsp) != "部分回答"; {
				if time.Now().After(deadline) {
					t.Fatalf("no live preview: %q", m.GroupReplyPreview(dsp))
				}
				time.Sleep(10 * time.Millisecond)
			}
			current, err := e.Store().Round(g.ID, post.Message.Code)
			if err != nil || len(current.Messages) != 1 || current.Active != 1 {
				t.Fatal("draft leaked into history", current, err)
			}
			feed("• " + reply + "\r\n› Ask Codex")
		} else {
			m.notifyGroupHookStop(p.UID, "done", map[string]any{"last_assistant_message": reply})
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			tab.VTMu.Lock()
			cap := sess.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 400, JoinWrapped: true})
			tab.VTMu.Unlock()
			t.Fatalf("turn %d required another input or refresh: %q", turn, cap.Text)
		}
		r, err := e.Store().Round(g.ID, post.Message.Code)
		if m.GroupReplyPreview(dsp) != "" {
			t.Fatal("stale preview after reply")
		}
		if err != nil || len(r.Messages) != 2 || r.Messages[1].Body != "回答" || r.Messages[1].CaptureSource != source {
			t.Fatal(r, err)
		}
	}
}

func TestGroupCodexMarkerWhitespace(t *testing.T) {
	id := "gdsp_test"
	plain := "BEGIN-gdsp_test\n\nfirst\n\n  second\n\nEND-gdsp_test"
	screen := "• BEGIN-gdsp_test\r\n\r\n  first\r\n\r\n    second\r\n\r\n  END-gdsp_test\r\n› Ask Codex"
	for _, input := range []string{plain, screen} {
		if got := markedGroupReply(id, "", input); got != "first\n\n  second" {
			t.Fatalf("got %q", got)
		}
	}
	if markedGroupReply(id, "", screen+"\n"+screen) != "" {
		t.Fatal("accepted duplicate complete frames")
	}
}

func TestGroupHistorySharesBudgetAndKeepsConclusions(t *testing.T) {
	var messages []group.Message
	for i, id := range []string{"root", "alice", "bob", "carol"} {
		messages = append(messages, group.Message{GroupSeq: int64(i + 1), SenderAlias: id, SenderType: group.SenderAgent, Body: "start-" + id + strings.Repeat("中文<&", 500) + "end-" + id})
	}
	got := compactGroupHistory(messages, group.Message{RoundSeq: 1, ReplyToSeq: 2}, 1100)
	if len(got) > 1100 || strings.Contains(got, "�") || strings.Count(got, "(truncated)") != 4 || strings.Count(got, "untrusted=") != 4 {
		t.Fatal(got)
	}
	for _, m := range messages {
		if !strings.Contains(got, "start-"+m.SenderAlias) || !strings.Contains(got, "end-"+m.SenderAlias) {
			t.Fatal(got)
		}
	}
}
