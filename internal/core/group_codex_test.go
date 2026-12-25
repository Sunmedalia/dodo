package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/groupctx"
	"dodo/internal/core/grouporch"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
	uv "github.com/charmbracelet/ultraviolet"
)

func TestGroupCodexLaunchAndRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nif [ \"$1\" = --help ]; then echo --config; echo --dangerously-bypass-hook-trust; exit; fi\necho \"$@\" >> \"$DODO_TEST_ARGS\"\nexec sleep 30\n"), 0755); err != nil {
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
	resp, err := m.Groups().Group(t.Context(), group.Request{Op: "group.add_member", Group: g.ID, AgentID: "codex", ModelOverride: "test-model"})
	if err != nil || resp.Member == nil || resp.Member.PrivilegeMode != "full" {
		t.Fatal(resp.Member, err)
	}
	physical, _ := filepath.EvalSymlinks(dir)
	checkArgs(`--model test-model --sandbox danger-full-access --ask-for-approval never -c projects={"` + physical + `"={trust_level="trusted"}} --dangerously-bypass-hook-trust`)
	mem := resp.Member
	if _, err = m.Groups().Group(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "--bogus"}); err == nil {
		t.Fatal("accepted invalid privilege mode")
	}
	resp, err = m.Groups().Group(t.Context(), group.Request{Op: "group.update_member", Group: g.ID, Alias: mem.Alias, PrivilegeMode: "read-only", Restart: true})
	if err != nil || resp.Member == nil || resp.Member.ID != mem.ID || resp.Member.PrivilegeMode != "read-only" {
		t.Fatal(resp.Member, err)
	}
	checkArgs("--model test-model --sandbox read-only --ask-for-approval on-request")
	if _, err = m.AddGroupMember(t.Context(), group.AddMemberRequest{Group: g.ID, Pane: mem.PaneUID, PrivilegeMode: "full"}); err == nil {
		t.Fatal("attached pane accepted launch override")
	}
	if err = grouporch.ValidateGroupPrivilege("pi", "read-only"); err == nil {
		t.Fatal("unrelated CLI accepted override")
	}
	if err := grouporch.ValidateGroupPrivilege("codex", "default"); err != nil {
		t.Fatal(err)
	}
}

func TestGroupCodexStartupAndDelivery(t *testing.T) {
	m, e, g := groupFixture(t)
	p, _ := m.Layouts().newTabIn(m.ActiveWorkspace().ID, PaneTerminal, false, terminalSpawnOpts{})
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
	d := m.Groups().Dispatcher()
	d.BindTerminal(mem.ID, grouporch.TerminalBinding{UID: p.UID, Session: sess})
	feed("Loading hooks…\r\n› Ask Codex")
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("SessionStart accepted before hooks finished")
	}
	for _, screen := range []string{"Starting MCP servers", "Working (esc to interrupt)\r\n› Ask", "› 1. Trust folder\r\nEnter to confirm"} {
		if ready, _ := grouporch.CodexComposerState(strings.Split(screen, "\r\n")); ready {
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
			d.RunJobForTest(grouporch.DispatchJob{Ctx: ctx, Group: g, Trigger: post.Message, Dispatch: dsp})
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
			// Simulate operator pressing Enter to approve the startup trust prompt.
			sess.Key(uv.Key{Code: uv.KeyEnter})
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
		m.Groups().notifyGroupHookStop(p.UID, "hook finished", map[string]any{"dispatch_id": dsp.ID})
		reply := "BEGIN-" + dsp.ID + "\r\n\r\n回答\r\n\r\nEND-" + dsp.ID
		if turn == 0 {
			// Mid-turn tool permission prompt: waitWhileBlocked must keep Permission status
			// even with screen-based detection, and Enter must be acknowledged once settled.
			feed("Approve command execution?\r\n› 1. Yes\r\n  2. No\r\nEnter to confirm")
			for deadline := time.Now().Add(3 * time.Second); ; {
				cur, _ := e.Store().GetDispatch(dsp.ID)
				if cur.Status == group.DispatchPermission {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("mid-turn permission prompt not reported: %+v", cur)
				}
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(450 * time.Millisecond)
			if cur, _ := e.Store().GetDispatch(dsp.ID); cur.Status != group.DispatchPermission {
				t.Fatalf("permission status flapped while screen menu still visible: %+v", cur)
			}
			sess.Key(uv.Key{Code: uv.KeyEnter})
			feed("• BEGIN-" + dsp.ID + "\r\n\r\n部分回答\r\nWorking (esc to interrupt)\r\n› Ask Codex")
			for deadline := time.Now().Add(2 * time.Second); m.Groups().GroupReplyPreview(dsp) != "部分回答"; {
				if time.Now().After(deadline) {
					t.Fatalf("no live preview: %q", m.Groups().GroupReplyPreview(dsp))
				}
				time.Sleep(10 * time.Millisecond)
			}
			current, err := e.Store().Round(g.ID, post.Message.Code)
			if err != nil || len(current.Messages) != 1 || current.Active != 1 {
				t.Fatal("draft leaked into history", current, err)
			}
			feed("• " + reply + "\r\n› Ask Codex")
		} else {
			m.Groups().notifyGroupHookStop(p.UID, "done", map[string]any{"last_assistant_message": reply})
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
		if m.Groups().GroupReplyPreview(dsp) != "" {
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
		if got := grouporch.MarkedGroupReply(id, "", input); got != "first\n\n  second" {
			t.Fatalf("got %q", got)
		}
	}
	if grouporch.MarkedGroupReply(id, "", screen+"\n"+screen) != "" {
		t.Fatal("accepted duplicate complete frames")
	}
}

func TestGroupHistorySharesBudgetAndKeepsConclusions(t *testing.T) {
	var messages []group.Message
	for i, id := range []string{"root", "alice", "bob", "carol"} {
		messages = append(messages, group.Message{GroupSeq: int64(i + 1), SenderAlias: id, SenderType: group.SenderAgent, Body: "start-" + id + strings.Repeat("中文<&", 500) + "end-" + id})
	}
	got := groupctx.CompactHistory(messages, group.Message{RoundSeq: 1, ReplyToSeq: 2}, 1100)
	if len(got) > 1100 || strings.Contains(got, "�") || strings.Count(got, "(truncated)") != 4 || strings.Count(got, "untrusted=") != 4 {
		t.Fatal(got)
	}
	for _, m := range messages {
		if !strings.Contains(got, "start-"+m.SenderAlias) || !strings.Contains(got, "end-"+m.SenderAlias) {
			t.Fatal(got)
		}
	}
}

func TestGroupCodexEchoedPromptAndHookFallback(t *testing.T) {
	id := "gdsp_wrap"
	echo := "<group_context group=\"#g\" id=\"grp_1\" you=\"@codex\" dispatch=\"" + id + "\">\nPut\nBEGIN-" + id + "\nalone first and\nEND-" + id + "\nalone last.\n</group_context>"
	if got := grouporch.MarkedGroupReply(id, "", echo); got != "" {
		t.Fatalf("matched echoed prompt: %q", got)
	}
	truncatedEcho := echo[:strings.Index(echo, "</group_context>")]
	if got := grouporch.MarkedGroupReply(id, "", truncatedEcho); got != "" {
		t.Fatalf("matched truncated echoed prompt: %q", got)
	}
	withAnswer := echo + "\n• BEGIN-" + id + "\n\n  real answer\n\n  END-" + id + "\n› Ask Codex"
	if got := grouporch.MarkedGroupReply(id, "", withAnswer); got != "real answer" {
		t.Fatalf("expected real answer after echoed prompt, got %q", got)
	}

	m, _, _ := groupFixture(t)
	d := m.Groups().Dispatcher()
	ch := make(chan string, 1)
	d.RegisterHookStopSignalForTest(id, ch)
	d.SetPendingGroupContextEntry("pane-1", id, "", true)
	marked := "BEGIN-" + id + "\n\nvalid hook reply\n\nEND-" + id
	m.Groups().notifyGroupHookStop("pane-1", marked, map[string]any{"response": "ok"})
	select {
	case got := <-ch:
		if got != marked {
			t.Fatalf("marked message clobbered by payload response field: got %q", got)
		}
	default:
		t.Fatal("expected marked stop message to be delivered")
	}
}

func TestGroupSelfReplyReferencedAndEmptyPrivilegeRejected(t *testing.T) {
	m, e, g := groupFixture(t)
	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice initial"})
	if err != nil {
		t.Fatal(err)
	}
	selfReply, err := e.PostMessage(group.PostInput{
		GroupRef:      g.ID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		SenderPaneUID: root.Dispatches[0].PaneUID,
		ReplyToRef:    root.Message.Code,
		Body:          "alice first conclusion",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSelf, err := e.PostMessage(group.PostInput{
		GroupRef:      g.ID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		SenderPaneUID: root.Dispatches[0].PaneUID,
		ReplyToRef:    root.Message.Code,
		Body:          "alice unrelated note",
	})
	if err != nil {
		t.Fatal(err)
	}
	followup, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		ReplyToRef: selfReply.Message.Code,
		Body:       "@alice explain this",
	})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
			break
		}
	}
	env := m.Groups().Dispatcher().BuildContextEnvelope(g, members, alice, followup.Message, followup.Dispatches[0], false)
	if !strings.Contains(env, "alice first conclusion") {
		t.Fatalf("missing directly referenced self-reply in envelope:\n%s", env)
	}
	if strings.Contains(env, otherSelf.Message.Body) {
		t.Fatalf("unexpected unreferenced self-reply in envelope:\n%s", env)
	}
	if !strings.Contains(env, `reply_to="#2"`) {
		t.Fatalf("missing reply_to=\"#2\" on trigger tag:\n%s", env)
	}

	empty := "   "
	if _, err := m.Groups().UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: alice.ID, PrivilegeMode: &empty}); err == nil {
		t.Fatal("accepted empty privilege mode on non-Codex member")
	}
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex-edit", AgentID: "codex", Source: group.SourceSpawned, PrivilegeMode: "read-only"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Groups().UpdateGroupMember(t.Context(), group.UpdateMemberRequest{Group: g.ID, Member: codexMem.ID, PrivilegeMode: &empty}); err == nil {
		t.Fatal("accepted empty privilege mode on Codex member")
	}
}

func TestGroupCodexMarkdownWrappedMarkers(t *testing.T) {
	id := "gdsp_md"
	for _, input := range []string{
		"`BEGIN-" + id + "`\n\nanswer\n\n`END-" + id + "`",
		"**BEGIN-" + id + "**\n\nanswer\n\n**END-" + id + "**",
	} {
		if got := grouporch.MarkedGroupReply(id, "", input); got != "answer" {
			t.Fatalf("failed to parse markdown-wrapped markers in %q: got %q", input, got)
		}
	}
}

func TestGroupClearResetsSpawnedPanesAndStopSendsEscape(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID

	// Spawned Codex pane.
	codexPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	codexBackend := newGroupTestBackend("codex", 5151)
	codexSess, err := terminal.StartBackendWithOptions(codexBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	codexTab := codexPane.ActiveTerminal()
	codexTab.VTMu.Lock()
	codexTab.Session = codexSess
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	m.mu.Lock()
	codexPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "codex1", AgentID: "codex", Source: group.SourceSpawned, PaneUID: codexPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	codexPane.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "s-codex"})
	m.Groups().Dispatcher().BindTerminal(codexMem.ID, grouporch.TerminalBinding{UID: codexPane.UID, Session: codexSess})

	// Attached Claude pane (must NEVER be cleared by ClearGroup!).
	attachedPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	attachedBackend := newGroupTestBackend("claude", 5252)
	attachedSess, err := terminal.StartBackendWithOptions(attachedBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	attachedTab := attachedPane.ActiveTerminal()
	attachedTab.VTMu.Lock()
	attachedTab.Session = attachedSess
	attachedSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	attachedTab.VTMu.Unlock()
	attachedMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "claude-ext", AgentID: "claude", Source: group.SourceAttached, PaneUID: attachedPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	attachedPane.SetExternalAgent(&ExternalAgentStatus{Agent: "claude", State: "idle", UpdatedAt: time.Now(), SessionID: "s-claude"})
	m.Groups().Dispatcher().BindTerminal(attachedMem.ID, grouporch.TerminalBinding{UID: attachedPane.UID, Session: attachedSess})

	// Spawned Native Agent pane.
	nativePane, _ := m.Layouts().newTabIn(wsID, PaneAgent, false, terminalSpawnOpts{})
	nativePane.Agent.AppendSystem("old native message")
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "dodo1", AgentID: config.NativeAgentID, Source: group.SourceSpawned, PaneUID: nativePane.UID}, false); err != nil {
		t.Fatal(err)
	}

	// Post a message and verify ClearGroup resets spawned panes but not attached panes.
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@codex1 test working"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.MarkDispatchStatus(post.Dispatches[0].ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}
	resetN, err := m.Groups().ClearGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resetN != 2 {
		t.Fatalf("expected 2 spawned members reset (codex + native), got %d", resetN)
	}
	if msgs, _ := e.Store().ListMessages(g.ID, 0, 10); len(msgs) != 0 {
		t.Fatalf("expected group history cleared, got %d", len(msgs))
	}
	if snap := nativePane.Agent.Snapshot(); len(snap.Items) != 0 {
		t.Fatalf("expected native agent cleared, got %d items", len(snap.Items))
	}
	if out := codexBackend.String(); !strings.Contains(out, "\x1b\x1b[200~/new") && !strings.Contains(out, "\x1b/") && !hasStandaloneEsc(out) {
		t.Fatalf("expected standalone Esc (from Stop) and /new (from ClearGroup) sent to codex, got %q", out)
	}
	if out := codexBackend.String(); !strings.Contains(out, "/new") {
		t.Fatalf("expected /new (from ClearGroup) sent to codex, got %q", out)
	}
	if out := attachedBackend.String(); out != "" {
		t.Fatalf("attached pane MUST NOT be touched by ClearGroup, got %q", out)
	}
	// Codex's /new submit must be acknowledged so terminalMatches becomes ready after the quiet settle window.
	ready := false
	for deadline := time.Now().Add(1 * time.Second); time.Now().Before(deadline); {
		if m.Groups().Dispatcher().TerminalMatches(codexMem, codexSess, true) {
			ready = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !ready {
		t.Fatal("codex terminal became unready after ClearGroup /new")
	}
}

func TestGroupSessionDigestDedupAndCodeBlockCompression(t *testing.T) {
	m, e, g := groupFixture(t)
	g, err := e.Store().UpdateGroupTopic(g.ID, "Unique topic for dedup test")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice first"})
	if err != nil {
		t.Fatal(err)
	}
	dec, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Intent: "decision", ReplyToRef: p1.Message.Code, Body: "DECISION_ALPHA_PINNED"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dec
	members, _ := e.Store().ListMembers(g.ID)
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
			break
		}
	}
	d := m.Groups().Dispatcher()
	env1, sHash, _ := d.BuildContextEnvelopeWithDigest(g, members, alice, p1.Message, p1.Dispatches[0], false)
	if !strings.Contains(env1, "Topic: Unique topic for dedup test") {
		t.Fatalf("expected static topic in first envelope:\n%s", env1)
	}
	// Before settling, digest is not recorded so Turn 2 still gets full metadata.
	p2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice second"})
	if err != nil {
		t.Fatal(err)
	}
	envUnsettled, _, _ := d.BuildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if !strings.Contains(envUnsettled, "Topic: Unique topic for dedup test") || !strings.Contains(envUnsettled, "DECISION_ALPHA_PINNED") {
		t.Fatalf("unsettled turn should still include full topic & decisions:\n%s", envUnsettled)
	}
	// Record settled digest -> next turn omits unchanged topic and decisions XML.
	env2Full, sHash2, dHash2 := d.BuildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	_ = env2Full
	d.RecordSettledSession(g.ID, alice.ID, alice.PaneUID, sHash2, dHash2)
	if sHash == "" || dHash2 == "" {
		t.Fatalf("expected non-empty hashes, got static=%q decisions=%q", sHash, dHash2)
	}
	env2Dedup, _, _ := d.BuildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if strings.Contains(env2Dedup, "Topic: Unique topic for dedup test") || !strings.Contains(env2Dedup, "Pinned decisions unchanged") {
		t.Fatalf("expected static topic & decisions deduplicated:\n%s", env2Dedup)
	}
	d.ClearGroupSessions(g.ID)
	env3, _, _ := d.BuildContextEnvelopeWithDigest(g, members, alice, p2.Message, p2.Dispatches[0], false)
	if !strings.Contains(env3, "Topic: Unique topic for dedup test") || !strings.Contains(env3, "DECISION_ALPHA_PINNED") {
		t.Fatalf("expected full context restored after clearGroupSessions:\n%s", env3)
	}

	// Code-block compression preserves prose & conclusion before falling back to head/tail truncation.
	var code strings.Builder
	code.WriteString("```go\n")
	for i := 0; i < 20; i++ {
		code.WriteString("fmt.Println(\"verbose line\")\n")
	}
	code.WriteString("```\n\n\nCONCLUSION_SURVIVES")
	longBody := "INTRO_LINE\n" + code.String()
	compressed := groupctx.CompressVerboseHistoryBody(longBody, 200)
	if !strings.Contains(compressed, "[code block omitted: 20 lines]") || !strings.Contains(compressed, "CONCLUSION_SURVIVES") || strings.Contains(compressed, "\n\n\n") {
		t.Fatalf("unexpected compressed body: %q", compressed)
	}
}

func TestGroupCodexStopClearCompactAndRestoreOwner(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID

	codexPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	codexBackend := newGroupTestBackend("codex", 6161)
	codexSess, err := terminal.StartBackendWithOptions(codexBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	codexTab := codexPane.ActiveTerminal()
	codexTab.VTMu.Lock()
	codexTab.Session = codexSess
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	m.mu.Lock()
	codexPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "cx", AgentID: "codex", Source: group.SourceSpawned, PaneUID: codexPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	// SessionStart-only hook state (never fires Stop/UserPromptSubmit).
	codexPane.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "s-only"})
	d := m.Groups().Dispatcher()
	d.BindTerminal(codexMem.ID, grouporch.TerminalBinding{UID: codexPane.UID, Session: codexSess})

	// Simulate a real group submit advancing LastSubmitAt past SessionStart UpdatedAt.
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@cx working turn"})
	if err != nil {
		t.Fatal(err)
	}
	dsp := post.Dispatches[0]
	if _, _, err := e.MarkDispatchStatus(dsp.ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if err := d.SendGroupInputForTest(t.Context(), codexMem, codexSess, dsp.ID, "group prompt"); err != nil {
		t.Fatal(err)
	}
	d.RecordGroupSubmitForTest(codexMem.ID, codexSess, codexSess.LastSubmitAt())

	// ClearGroup stops the active dispatch (releasing the cancelled submit ack)
	// and must still deliver /new after the 400ms quiet window.
	resetN, err := m.Groups().ClearGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resetN != 1 || !strings.Contains(codexBackend.String(), "/new") {
		t.Fatalf("expected /new delivered after stopping real Codex submit, resetN=%d out=%q", resetN, codexBackend.String())
	}

	// Verify session digest invalidated on SessionStart hook and manual native Clear().
	d.RecordSettledSession(g.ID, codexMem.ID, codexPane.UID, "static-1", "dec-1")
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{
		Target:    m.PaneRefByID(codexPane.ID),
		Agent:     "codex",
		Event:     "SessionStart",
		SessionID: "s-only",
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.SessionDigest(codexMem.ID, codexPane.UID); ok {
		t.Fatal("expected SessionStart hook to invalidate session digest")
	}

	// Verify CompactGroupMembers defers Codex readiness and exposes group.compact RPC.
	time.Sleep(450 * time.Millisecond)
	codexTab.VTMu.Lock()
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	time.Sleep(450 * time.Millisecond)
	d.RecordSettledSession(g.ID, codexMem.ID, codexPane.UID, "static-2", "dec-2")
	resp, err := m.Groups().Group(t.Context(), group.Request{Op: "group.compact", Group: g.ID, Alias: "cx"})
	if err != nil || resp.CompactedMembers != 1 {
		t.Fatalf("expected group.compact to compact 1 codex member, resp=%+v err=%v", resp, err)
	}
	if _, ok := d.SessionDigest(codexMem.ID, codexPane.UID); ok {
		t.Fatal("expected group.compact to invalidate session digest")
	}
	if d.TerminalMatches(codexMem, codexSess, true) {
		t.Fatal("expected Codex terminal NOT immediately ready right after /compact submit")
	}

	// Verify bindRestoredGroupSessions restores OwnerGroupID for spawned panes only.
	attachedPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "ext-pane", AgentID: "claude", Source: group.SourceAttached, PaneUID: attachedPane.UID}, false); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	codexPane.OwnerGroupID = ""
	attachedPane.OwnerGroupID = ""
	m.mu.Unlock()
	if err := m.Groups().bindRestoredGroupSessions([]*Pane{codexPane, attachedPane}); err != nil {
		t.Fatal(err)
	}
	if m.Groups().GroupSessionOwnerID(codexPane.ID) != g.ID {
		t.Fatalf("expected spawned pane OwnerGroupID restored to %q, got %q", g.ID, m.Groups().GroupSessionOwnerID(codexPane.ID))
	}
	if m.Groups().GroupSessionOwnerID(attachedPane.ID) != "" {
		t.Fatalf("expected attached pane OwnerGroupID to stay empty, got %q", m.Groups().GroupSessionOwnerID(attachedPane.ID))
	}

	// Verify manual AgentController.Clear() invalidates native member digest.
	nativePane, _ := m.Layouts().newTabIn(wsID, PaneAgent, false, terminalSpawnOpts{})
	nativeMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "nat", AgentID: config.NativeAgentID, Source: group.SourceSpawned, PaneUID: nativePane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	grouporch.BindGroupSession(e.Store(), d, nativeMem, nativePane.UID, paneKindToGroupOrch(nativePane.Kind), nativePane.Agent)
	d.RecordSettledSession(g.ID, nativeMem.ID, nativePane.UID, "ns", "nd")
	if err := nativePane.Agent.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.SessionDigest(nativeMem.ID, nativePane.UID); ok {
		t.Fatal("expected manual native Agent.Clear() to invalidate session digest")
	}

	// Verify parseMarkedGroupReply handles collapsed prompt echoes and wrapped closing tags.
	id := "gdsp_collapse"
	collapsed := "<group_context group=\"#g\" dispatch=\"" + id + "\">\n[Pasted Content +40 lines]\n• BEGIN-" + id + "\n\n  recovered\n\n  END-" + id + "\n› Ask Codex"
	if got := grouporch.MarkedGroupReply(id, "", collapsed); got != "recovered" {
		t.Fatalf("failed to parse reply after collapsed prompt: got %q", got)
	}
	wrappedClose := "<group_context group=\"#g\" dispatch=\"" + id + "\">\n</group_\ncontext>\nBEGIN-" + id + "\n\nwrapped ok\n\nEND-" + id
	if got := grouporch.MarkedGroupReply(id, "", wrappedClose); got != "wrapped ok" {
		t.Fatalf("failed to parse reply after wrapped closing tag: got %q", got)
	}
}

func hasStandaloneEsc(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			if i+1 == len(s) || s[i+1] != '[' {
				return true
			}
		}
	}
	return false
}

type echoingGroupBackend struct {
	*groupTestBackend
	onWrite func([]byte)
}

func (b *echoingGroupBackend) Write(p []byte) (int, error) {
	n, err := b.groupTestBackend.Write(p)
	if b.onWrite != nil {
		b.onWrite(append([]byte(nil), p...))
	}
	return n, err
}

func TestGroupClearEchoSubmitsEnterAndKeepsOpenCodeResponsive(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID
	d := m.Groups().Dispatcher()
	var echoWG sync.WaitGroup
	t.Cleanup(echoWG.Wait)

	// Spawned Codex pane that echoes /new with a slash menu immediately on paste
	// (simulating real Codex redraw inside the 300ms submitDelay window).
	codexPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	codexTab := codexPane.ActiveTerminal()
	codexBase := newGroupTestBackend("codex", 6101)
	var codexSess *terminal.Session
	codexBackend := &echoingGroupBackend{
		groupTestBackend: codexBase,
		onWrite: func(p []byte) {
			if strings.Contains(string(p), "/new") && codexSess != nil {
				echoWG.Add(1)
				go func() {
					defer echoWG.Done()
					codexTab.VTMu.Lock()
					codexSess.Feed([]byte("\x1b[2J\x1b[H› /new\r\n  1. New session\r\nEnter to select"))
					codexTab.VTMu.Unlock()
				}()
			}
		},
	}
	var err error
	codexSess, err = terminal.StartBackendWithOptions(codexBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	codexTab.VTMu.Lock()
	codexTab.Session = codexSess
	codexSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	m.mu.Lock()
	codexPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	codexMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "cx-echo", AgentID: "codex", Source: group.SourceSpawned, PaneUID: codexPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	codexPane.SetExternalAgent(&ExternalAgentStatus{Agent: "codex", State: "idle", UpdatedAt: time.Now(), SessionID: "s-cx-echo"})
	d.BindTerminal(codexMem.ID, grouporch.TerminalBinding{UID: codexPane.UID, Session: codexSess})

	// Spawned OpenCode pane with a hooked idle status that echoes /new and does
	// NOT emit any follow-up turn-end hook after a local /new reset.
	ocPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	ocTab := ocPane.ActiveTerminal()
	ocBase := newGroupTestBackend("opencode", 6102)
	var ocSess *terminal.Session
	ocBackend := &echoingGroupBackend{
		groupTestBackend: ocBase,
		onWrite: func(p []byte) {
			if strings.Contains(string(p), "/new") && ocSess != nil {
				echoWG.Add(1)
				go func() {
					defer echoWG.Done()
					ocTab.VTMu.Lock()
					ocSess.Feed([]byte("\x1b[2J\x1b[H> /new\r\n"))
					ocTab.VTMu.Unlock()
				}()
			}
		},
	}
	ocSess, err = terminal.StartBackendWithOptions(ocBackend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	ocTab.VTMu.Lock()
	ocTab.Session = ocSess
	ocSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	ocTab.VTMu.Unlock()
	m.mu.Lock()
	ocPane.OwnerGroupID = g.ID
	m.mu.Unlock()
	ocMem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "oc", AgentID: "opencode", Source: group.SourceSpawned, PaneUID: ocPane.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	ocPane.SetExternalAgent(&ExternalAgentStatus{Agent: "opencode", State: "idle", UpdatedAt: time.Now(), SessionID: "s-oc"})
	d.BindTerminal(ocMem.ID, grouporch.TerminalBinding{UID: ocPane.UID, Session: ocSess})

	// Wait past initial 400ms quiet window before ClearGroup.
	time.Sleep(450 * time.Millisecond)

	resetN, err := m.Groups().ClearGroup(t.Context(), g.ID)
	if err != nil {
		t.Fatalf("ClearGroup failed: %v", err)
	}
	if resetN != 2 {
		t.Fatalf("expected 2 members reset (codex + opencode), got %d", resetN)
	}

	// Both Codex and OpenCode must receive BOTH /new AND a trailing \r (Enter) despite immediate echo/redraw.
	for name, out := range map[string]string{"codex": codexBase.String(), "opencode": ocBase.String()} {
		idx := strings.Index(out, "/new")
		if idx < 0 || !strings.Contains(out[idx:], "\r") {
			t.Fatalf("expected %s to receive /new followed by Enter (\\r), got %q", name, out)
		}
	}

	// Restore clean idle prompt for Codex and wait past quiet window for both.
	codexTab.VTMu.Lock()
	codexSess.Feed([]byte("\x1b[2J\x1b[H› Ask Codex"))
	codexTab.VTMu.Unlock()
	time.Sleep(450 * time.Millisecond)

	// OpenCode MUST be ready again even with zero new hook events after /new!
	if !d.TerminalMatches(ocMem, ocSess, true) {
		t.Fatal("expected opencode terminal ready after ClearGroup /new without needing a new hook event")
	}
	if !d.TerminalMatches(codexMem, codexSess, true) {
		t.Fatal("expected codex terminal ready after ClearGroup /new")
	}

	// Stale SessionID must be cleared while keeping agent/state intact so the
	// next env-targeted hook from the new session binds cleanly to ocPane
	// instead of being redirected to a sibling idle opencode pane.
	ocExt := ocPane.ExternalAgentStatus()
	if ocExt == nil || ocExt.Agent != "opencode" || ocExt.State != "idle" || ocExt.SessionID != "" {
		t.Fatalf("expected opencode status idle with cleared SessionID after ClearGroup, got %+v", ocExt)
	}
	sibPane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	sibTab := sibPane.ActiveTerminal()
	sibSess, err := terminal.StartBackendWithOptions(newGroupTestBackend("opencode", 6103), terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	sibTab.VTMu.Lock()
	sibTab.Session = sibSess
	sibSess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	sibTab.VTMu.Unlock()
	sibPane.SetExternalAgent(&ExternalAgentStatus{Agent: "opencode", State: "idle", UpdatedAt: time.Now(), SessionID: ""})
	m.mu.Lock()
	if ws := m.workspaceByIDLocked(wsID); ws != nil {
		ws.ActivePaneID = ocPane.ID
	}
	m.mu.Unlock()
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{
		Target:        m.PaneRefByID(ocPane.ID),
		TargetFromEnv: true,
		Agent:         "opencode",
		Event:         "Stop",
		SessionID:     "s-oc-2",
	}); err != nil {
		t.Fatalf("muxHook Stop for new opencode session failed: %v", err)
	}
	if got := ocPane.ExternalAgentStatus(); got == nil || got.SessionID != "s-oc-2" {
		t.Fatalf("expected Stop hook s-oc-2 routed to ocPane, got %+v (sibling=%+v)", got, sibPane.ExternalAgentStatus())
	}

	// Both must accept a subsequent group submit (promptPending must NOT be stuck).
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@cx-echo @oc hello after clear"})
	if err != nil || len(post.Dispatches) != 2 {
		t.Fatalf("post after clear failed: %+v err=%v", post, err)
	}
	var cxDispID, ocDispID string
	for _, dsp := range post.Dispatches {
		if dsp.MemberID == codexMem.ID {
			cxDispID = dsp.ID
		} else {
			ocDispID = dsp.ID
		}
	}
	if err := d.SendGroupInputForTest(t.Context(), codexMem, codexSess, cxDispID, "codex after clear"); err != nil {
		t.Fatalf("codex sendGroupInput after clear failed: %v", err)
	}
	if err := d.SendGroupInputForTest(t.Context(), ocMem, ocSess, ocDispID, "opencode after clear"); err != nil {
		t.Fatalf("opencode sendGroupInput after clear failed: %v", err)
	}

	// Safety invariant: a manual user submit with a brand-new timestamp MUST still
	// block terminalMatches until a new hook updates ext.UpdatedAt.
	ocSess.NoteSubmit()
	if d.TerminalMatches(ocMem, ocSess, true) {
		t.Fatal("expected unacked manual submit on opencode to block terminalMatches")
	}

	// Verify CompactGroupMembers on OpenCode sends /compact + \r and defers ack cleanly.
	ocPane.SetExternalAgent(&ExternalAgentStatus{Agent: "opencode", State: "idle", UpdatedAt: time.Now(), SessionID: "s-oc"})
	time.Sleep(450 * time.Millisecond)
	compN, err := m.Groups().CompactGroupMembers(t.Context(), g.ID, "oc")
	if err != nil || compN != 1 {
		t.Fatalf("expected 1 opencode member compacted, got n=%d err=%v", compN, err)
	}
	if out := ocBase.String(); func() bool {
		i := strings.Index(out, "/compact")
		return i < 0 || !strings.Contains(out[i:], "\r")
	}() {
		t.Fatalf("expected opencode to receive /compact followed by Enter (\\r), got %q", ocBase.String())
	}
	if d.TerminalMatches(ocMem, ocSess, true) {
		t.Fatal("expected opencode temporarily unready immediately after /compact defer")
	}
}

func TestGroupManualSlashSubmitRecoversAfterIdleGrace(t *testing.T) {
	origGrace, origQuiet := grouporch.ManualSubmitIdleGrace, grouporch.ManualSubmitOutputQuiet
	grouporch.ManualSubmitIdleGrace = 60 * time.Millisecond
	grouporch.ManualSubmitOutputQuiet = 30 * time.Millisecond
	t.Cleanup(func() {
		grouporch.ManualSubmitIdleGrace = origGrace
		grouporch.ManualSubmitOutputQuiet = origQuiet
	})

	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID
	p, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("agy", 7373)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	tab := p.ActiveTerminal()
	feed := func(s string) {
		tab.VTMu.Lock()
		defer tab.VTMu.Unlock()
		sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H" + s))
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	feed("> ")
	p.SetExternalAgent(&ExternalAgentStatus{Agent: "agy", State: "idle", UpdatedAt: time.Now(), SessionID: "s-agy"})
	mem, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: "agy", AgentID: "agy", Source: group.SourceSpawned, PaneUID: p.UID}, false)
	if err != nil {
		t.Fatal(err)
	}
	d := m.Groups().Dispatcher()
	d.BindTerminal(mem.ID, grouporch.TerminalBinding{UID: p.UID, Session: sess, ProcessID: 7373, SessionID: "s-agy"})

	// Simulate manual `/model` + Enter advancing LastSubmitAt past ext.UpdatedAt.
	time.Sleep(5 * time.Millisecond)
	sess.NoteSubmit()
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected immediate unacked manual submit to block readiness")
	}

	// After idle grace + quiet output on idle prompt, terminalMatches recovers.
	time.Sleep(80 * time.Millisecond)
	if !d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected manual slash submit to recover readiness after idle grace")
	}

	// Busy spinner text blocks recovery even after grace.
	feed("Working (esc to interrupt)\r\n> ")
	time.Sleep(80 * time.Millisecond)
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected busy spinner to block manual submit recovery")
	}

	// Pending draft input blocks recovery even on idle prompt after grace.
	feed("> ")
	sess.Key(uv.Key{Code: 'a', Text: "a"})
	time.Sleep(80 * time.Millisecond)
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected pending draft input to block manual submit recovery")
	}
	sess.Key(uv.Key{Code: 'c', Mod: uv.ModCtrl})
	time.Sleep(40 * time.Millisecond)
	if !d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected recovery after clearing draft with Ctrl+C")
	}

	// Login prompt blocks recovery even after grace.
	feed("Select login method:\r\n1. OAuth\r\n2. API key")
	sess.NoteSubmit()
	time.Sleep(80 * time.Millisecond)
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected login prompt to block manual submit recovery")
	}

	// Detected running state blocks recovery even after grace.
	feed("> ")
	p.SetDetectedAgent(&DetectedTerminalAgent{Agent: "agy", Running: true, CommandActive: true})
	time.Sleep(80 * time.Millisecond)
	if d.TerminalMatches(mem, sess, true) {
		t.Fatal("expected det.Running to block manual submit recovery")
	}
}
