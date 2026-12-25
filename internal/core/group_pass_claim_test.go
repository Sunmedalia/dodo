package core

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"dodo/internal/core/grouporch"
	"dodo/internal/group"
)

func TestParseMarkedGroupPassAndPromptEcho(t *testing.T) {
	id := "gdsp_abc123"

	// Exact PASS marker.
	if reason, ok := grouporch.ParseMarkedGroupPass(id, "", "PASS-"+id); !ok || reason != "" {
		t.Fatalf("expected exact pass ok=true empty reason, got %q %v", reason, ok)
	}
	// PASS with reason and bullet prefix.
	if reason, ok := grouporch.ParseMarkedGroupPass(id, "", "• PASS-"+id+": already answered by @claude"); !ok || reason != "already answered by @claude" {
		t.Fatalf("expected bullet pass with reason, got %q %v", reason, ok)
	}
	// Prompt echo containing PASS-<id>: <short reason> inside <group_context> must NOT trigger pass.
	promptEcho := `<group_context group="#r" id="g1" you="@codex" dispatch="` + id + `">
- If you are not the right member, pass instead of BEGIN/END by outputting PASS-` + id + ` on its own line (or PASS-` + id + `: <short reason>).
</group_context>`
	if _, ok := grouporch.ParseMarkedGroupPass(id, "", promptEcho); ok {
		t.Fatal("prompt echo falsely matched as PASS")
	}
	// Collapsed Codex prompt echo without </group_context> followed by bullet PASS.
	collapsed := `dispatch="` + id + `"\n- pass instead of BEGIN/END PASS-` + id + `: <short reason>\n• PASS-` + id + `: outside my role`
	collapsed = strings.ReplaceAll(collapsed, `\n`, "\n")
	if reason, ok := grouporch.ParseMarkedGroupPass(id, "", collapsed); !ok || reason != "outside my role" {
		t.Fatalf("collapsed prompt + bullet pass failed: %q %v", reason, ok)
	}
	// Reply block takes precedence over PASS marker.
	both := "PASS-" + id + "\nBEGIN-" + id + "\n\nactual answer\n\nEND-" + id
	if _, ok := grouporch.ParseMarkedGroupPass(id, "", both); ok {
		t.Fatal("PASS should yield to BEGIN reply block")
	}
	if !grouporch.HasMarkedGroupOutcome(id, "", "PASS-"+id) {
		t.Fatal("hasMarkedGroupOutcome should return true for PASS")
	}
	// Already present in before snapshot -> ignored.
	if _, ok := grouporch.ParseMarkedGroupPass(id, "PASS-"+id, "PASS-"+id); ok {
		t.Fatal("PASS present in before snapshot must be ignored")
	}
	// Wrapped prompt echo without opening dispatch="<id>" must NOT trigger PASS.
	wrapped := `some earlier scrollback
PASS-` + id + `: <short reason>).
</group_context>
Working (esc to interrupt)`
	if _, ok := grouporch.ParseMarkedGroupPass(id, "", wrapped); ok {
		t.Fatal("wrapped prompt echo with </group_context> falsely matched as PASS")
	}
	// Even without </group_context>, trailing ")." around <short reason> must be rejected.
	wrappedNoClose := `PASS-` + id + `: <short reason>).`
	if _, ok := grouporch.ParseMarkedGroupPass(id, "", wrappedNoClose); ok {
		t.Fatal("wrapped prompt echo with <short reason>). falsely matched as PASS")
	}
	// Wrapped exact PASS-<id> followed by "on its own line" prompt echo must be rejected.
	wrappedExact := "PASS-" + id + "\non its own line (or something)"
	if _, ok := grouporch.ParseMarkedGroupPass(id, "", wrappedExact); ok {
		t.Fatal("wrapped exact PASS prompt echo falsely matched as PASS")
	}
	// Live Codex streaming output: PASS without idle prompt waits; idle prompt completes.
	streaming := "• PASS-" + id + ": outside\nWorking (esc to interrupt)\n› Ask Codex"
	if _, ok := grouporch.ParseMarkedGroupPassComplete(id, "", streaming); ok {
		t.Fatal("streaming PASS must not complete while esc to interrupt is visible")
	}
	finished := "• PASS-" + id + ": outside my role\n› Ask Codex"
	if reason, ok := grouporch.ParseMarkedGroupPassComplete(id, "", finished); !ok || reason != "outside my role" {
		t.Fatalf("expected completed PASS with reason, got %q %v", reason, ok)
	}
}

func TestBuiltinAndRepoGroupSkillsInSync(t *testing.T) {
	a, err := os.ReadFile("../../.agents/skills/dodo-groups/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../agent/skills/builtin/dodo-groups/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatal("builtin dodo-groups SKILL.md is out of sync with .agents/skills/dodo-groups/SKILL.md")
	}
}

func TestGroupNativeToolsPassClaimAndRPC(t *testing.T) {
	m, e, g := groupFixture(t)
	race, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Any: true, Body: "@all handle this"})
	if err != nil || len(race.Dispatches) != 2 {
		t.Fatal(race, err)
	}
	aliceTools := m.Groups().groupTools("pn_alice")
	var claimTool, passTool func(json.RawMessage) string
	for _, tl := range aliceTools {
		switch tl.Name() {
		case "GroupClaim":
			tcopy := tl
			claimTool = func(raw json.RawMessage) string {
				out := tcopy.Execute(context.Background(), nil, raw)
				if out.IsError {
					t.Fatalf("GroupClaim error: %s", out.Text)
				}
				return out.Text
			}
		case "GroupPass":
			tcopy := tl
			passTool = func(raw json.RawMessage) string {
				out := tcopy.Execute(context.Background(), nil, raw)
				if out.IsError {
					t.Fatalf("GroupPass error: %s", out.Text)
				}
				return out.Text
			}
		}
	}
	if claimTool == nil || passTool == nil {
		t.Fatal("missing GroupClaim or GroupPass tool")
	}
	crRaw, _ := json.Marshal(map[string]any{"group": g.ID, "dispatch": race.Dispatches[0].ID})
	crOut := claimTool(crRaw)
	if !strings.Contains(crOut, `"claimed":true`) || !strings.Contains(crOut, `"bob"`) {
		t.Fatalf("unexpected GroupClaim output: %s", crOut)
	}
	prRaw, _ := json.Marshal(map[string]any{"group": g.ID, "dispatch": race.Dispatches[0].ID, "reason": "deferring"})
	prOut := passTool(prRaw)
	if !strings.Contains(prOut, `"status":"skipped"`) || !strings.Contains(prOut, `"all_passed":true`) {
		t.Fatalf("unexpected GroupPass output: %s", prOut)
	}

	// Verify group.claim and group.pass RPCs and group.send --any --wait OK semantics.
	doneCh := make(chan group.Response, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, rerr := m.Groups().Group(context.Background(), group.Request{
			Op:        "group.send",
			Group:     g.ID,
			Any:       true,
			Body:      "@all who is free?",
			Wait:      true,
			TimeoutMs: 2000,
		})
		if rerr != nil {
			errCh <- rerr
			return
		}
		doneCh <- resp
	}()
	// Wait for dispatches to appear, then settle alice as winner.
	var lastMsg group.Message
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		msgs, _ := e.Store().ListMessages(g.ID, 0, 20)
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Intent == group.IntentAny && msgs[i].Body == "@all who is free?" {
				lastMsg = msgs[i]
				break
			}
		}
		if lastMsg.Code != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastMsg.Code == "" {
		t.Fatal("any message not created")
	}
	ds, err := e.Store().DispatchesForTrigger(g.ID, lastMsg.Code)
	if err != nil || len(ds) != 2 {
		t.Fatal(ds, err)
	}
	claimResp, err := m.Groups().Group(context.Background(), group.Request{
		Op:            "group.claim",
		Group:         g.ID,
		DispatchID:    ds[0].ID,
		CallerPaneUID: "pn_alice",
	})
	if err != nil || !claimResp.Claimed {
		t.Fatalf("group.claim RPC failed: %+v err=%v", claimResp, err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: ds[0].ID, PaneUID: "pn_alice", Body: "I am free"}); err != nil {
		t.Fatal(err)
	}
	select {
	case rerr := <-errCh:
		t.Fatal(rerr)
	case resp := <-doneCh:
		if !resp.OK || resp.TimedOut || len(resp.Messages) != 1 {
			t.Fatalf("expected OK=true with 1 winner reply on /any --wait, got %+v", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("group.send --any --wait timed out")
	}
}

func TestGroupEnvelopePassClaimAndPeerSkipped(t *testing.T) {
	m, e, g := groupFixture(t)
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	race, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Any: true, Body: "@all help"})
	if err != nil || len(race.Dispatches) != 2 {
		t.Fatal(race, err)
	}
	// Mark alice skipped with reason.
	if _, err := e.SettlePass(group.PassInput{DispatchID: race.Dispatches[0].ID, PaneUID: "pn_alice", Reason: "busy"}); err != nil {
		t.Fatal(err)
	}
	// Native envelope for bob includes peer pass status, GroupClaim, and GroupPass.
	envNative := m.Groups().Dispatcher().BuildContextEnvelope(g, members, members[1], race.Message, race.Dispatches[1], true)
	for _, want := range []string{"Already passed on this message: @alice (busy).", "GroupClaim", "GroupPass"} {
		if !strings.Contains(envNative, want) {
			t.Fatalf("native envelope missing %q:\n%s", want, envNative)
		}
	}
	// Codex marked envelope includes PASS-<id> and single-responder guidance.
	codexMem := group.Member{ID: members[1].ID, Alias: "codex", AgentID: "codex", PaneUID: "pn_bob"}
	envCodex := m.Groups().Dispatcher().BuildContextEnvelope(g, members, codexMem, race.Message, race.Dispatches[1], false)
	if !strings.Contains(envCodex, "PASS-"+race.Dispatches[1].ID) || !strings.Contains(envCodex, "first reply wins") {
		t.Fatalf("codex envelope missing pass/any hints:\n%s", envCodex)
	}
	// External CLI envelope includes dodo group claim & dodo group pass.
	envCLI := m.Groups().Dispatcher().BuildContextEnvelope(g, members, members[1], race.Message, race.Dispatches[1], false)
	if !strings.Contains(envCLI, "dodo group claim") || !strings.Contains(envCLI, "dodo group pass") {
		t.Fatalf("cli envelope missing claim/pass commands:\n%s", envCLI)
	}
	// Independent mode omits PASS and Claim hints.
	indPol := group.DefaultPolicy()
	indPol.DispatchMode = group.DispatchModeIndependent
	envInd := m.Groups().Dispatcher().BuildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: indPol}, members, members[1], race.Message, race.Dispatches[1], true)
	if strings.Contains(envInd, "GroupPass") || strings.Contains(envInd, "Already passed") {
		t.Fatalf("independent envelope must omit pass info:\n%s", envInd)
	}
}

func TestAnyAcquireBypassesSequentialLimitAndSurgicalCancel(t *testing.T) {
	m, e, g := groupFixture(t)
	g.Policy.DispatchMode = group.DispatchModeSequential
	g.Policy.MaxParallelAgents = 2
	d := m.Groups().Dispatcher()
	if !d.AcquireSlotForTest(context.Background(), g, group.IntentAny) {
		t.Fatal("first acquire failed")
	}
	if !d.AcquireSlotForTest(context.Background(), g, group.IntentAny) {
		t.Fatal("second concurrent /any acquire failed in sequential group")
	}
	d.ReleaseSlotForTest(g.ID)
	d.ReleaseSlotForTest(g.ID)

	// CancelOwnedDispatches cancels ONLY the specified dispatch ID, not siblings.
	race, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Any: true, Body: "@all race"})
	if err != nil || len(race.Dispatches) != 2 {
		t.Fatal(race, err)
	}
	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelA()
	defer cancelB()
	d.SetActiveCancelForTest(race.Dispatches[0].ID, g.ID, race.Dispatches[0].MemberID, race.Message.RoundSeq, cancelA)
	d.SetActiveCancelForTest(race.Dispatches[1].ID, g.ID, race.Dispatches[1].MemberID, race.Message.RoundSeq, cancelB)

	d.CancelOwnedDispatches([]group.Dispatch{race.Dispatches[1]}, map[string]bool{race.Dispatches[1].ID: true})
	if ctxB.Err() == nil {
		t.Fatal("expected sibling B context cancelled")
	}
	if ctxA.Err() != nil {
		t.Fatal("winner A context must NOT be cancelled")
	}
}
