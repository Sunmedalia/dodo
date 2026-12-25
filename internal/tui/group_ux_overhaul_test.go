package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

func TestGroupLiveCardsAndScrollAnchorStability(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 28)
	a.groupCtrl.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupCtrl.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	for _, alias := range []string{"dodo", "claude", "codex"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	// Post a prompt addressing 3 members and put them in working, queued, permission states.
	res, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@all inspect repo"})
	if err != nil || len(res.Dispatches) != 3 {
		t.Fatalf("expected 3 dispatches, got %+v err=%v", res, err)
	}
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[0].ID, group.DispatchWorking, "")
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[1].ID, group.DispatchQueued, "")
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[2].ID, group.DispatchPermission, "Approve Bash command")

	a.animFrame = 1
	a.Draw()
	txt := screenText(scr)
	for _, want := range []string{
		spinnerGlyph(1, a.ascii),
		"@dodo",
		"@claude",
		"@codex",
		"Needs approval",
		"Approve Bash command",
		"Waiting in queue",
		"Click to open @" + res.Dispatches[2].MemberAlias,
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in live cards render:\n%s", want, txt)
		}
	}

	// Test rich live body rows directly: thinking truncation (6 lines -> last 4 with ellipsis), tool summary, streaming reply.
	longThinking := "Line one analysis\nLine two inspection\nLine three lock check\nLine four edge case\nLine five verification\nLine six final thought"
	thinkRows := a.groupCtrl.buildGroupLiveBodyRows(core.GroupDispatchLive{
		MemberAlias:     "dodo",
		Phase:           "thinking",
		ThinkingPreview: longThinking,
		ToolSummary:     "Read pane_group.go · 2 files",
	}, 60)
	if len(thinkRows) != 5 { // 4 truncated thinking lines + 1 tool summary line
		t.Fatalf("expected 4 thinking lines + 1 tool row = 5, got %d: %+v", len(thinkRows), thinkRows)
	}
	if !strings.HasPrefix(thinkRows[0].text, "… ") && !strings.HasPrefix(thinkRows[0].text, ". ") {
		t.Fatalf("expected ellipsis prefix on truncated thinking line, got %q", thinkRows[0].text)
	}
	if !strings.Contains(thinkRows[3].text, "Line six final thought") {
		t.Fatalf("expected latest thinking line preserved, got %q", thinkRows[3].text)
	}
	if !strings.Contains(thinkRows[4].text, "Read pane_group.go") {
		t.Fatalf("expected tool summary row, got %q", thinkRows[4].text)
	}

	// Streaming reply preview includes optional tool summary header above streamed markdown.
	writeRows := a.groupCtrl.buildGroupLiveBodyRows(core.GroupDispatchLive{
		MemberAlias:  "dodo",
		Phase:        "writing",
		ToolSummary:  "2 files, 1 search",
		ReplyPreview: "**Summary** ready",
	}, 60)
	if len(writeRows) < 2 || !strings.Contains(writeRows[0].text, "2 files, 1 search") {
		t.Fatalf("expected tool summary above streamed reply, got %+v", writeRows)
	}

	// Scroll anchor stays pinned when user scrolled up and new live dispatch arrives.
	for i := 1; i <= 25; i++ {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: fmt.Sprintf("scroll-msg-%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	a.Draw()
	v.scrollLines = 10
	a.Draw()
	anchorBefore := v.anchorCode
	offsetBefore := v.anchorOffset
	if anchorBefore == "" {
		t.Fatal("expected anchorCode set when scrolled up")
	}
	if _, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@dodo one more live turn"}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	if v.anchorCode != anchorBefore || v.anchorOffset != offsetBefore {
		t.Fatalf("scroll anchor shifted after new live dispatch: before=(%s,%d) after=(%s,%d)", anchorBefore, offsetBefore, v.anchorCode, v.anchorOffset)
	}
}

func TestGroupFourTierClassificationFiltersAndFolding(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 34)
	a.groupCtrl.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupCtrl.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	for _, alias := range []string{"alice", "bob", "carol"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
			Admin:   alias == "alice",
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	// Round 1: human prompt, agent reply (with CLI captureSource which must be hidden), summary trigger + summary reply, decision.
	r1, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@all check auth"})
	if err != nil {
		t.Fatal(err)
	}
	// Mark 2 skipped and 1 real failed dispatch to verify folding + [Retry].
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[0].ID, group.DispatchSkipped, "already covered")
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[1].ID, group.DispatchSkipped, "busy")
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[2].ID, group.DispatchFailed, "boom")

	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:      v.groupID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		ReplyToRef:    r1.Message.Code,
		CaptureSource: group.CaptureCLIReply,
		Body:          "Auth middleware ok",
	}); err != nil {
		t.Fatal(err)
	}
	sumTrig, err := stub.Summarize(v.groupID, r1.Message.Code, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := stub.SettleReply(group.SettleInput{
		DispatchID:    sumTrig.Dispatches[0].ID,
		Body:          "Consensus: token check is solid",
		CaptureSource: group.CaptureHookStop,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderHuman,
		ReplyToRef: r1.Message.Code,
		Intent:     "decision",
		Body:       "Keep JWT expiry at 15m",
	}); err != nil {
		t.Fatal(err)
	}

	// Round 2: new round + task system event.
	r2, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "Deploy follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderSystem,
		ReplyToRef: r2.Message.Code,
		Intent:     "task",
		Body:       "Succeeded · codex · task tsk_1",
	}); err != nil {
		t.Fatal(err)
	}

	round2Label := fmt.Sprintf("Round #%d", r2.Message.GroupSeq)
	a.Draw()
	txt := screenText(scr)
	for _, want := range []string{
		round2Label,
		"summary",
		"Summary requested",
		"decision",
		"Keep JWT expiry at 15m",
		"Passed: @alice, @bob",
		"@carol failed",
		"[Retry]",
		"Succeeded · codex · task tsk_1",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in 4-tier timeline:\n%s", want, txt)
		}
	}
	// Raw capture source noise must be hidden from default agent header.
	if strings.Contains(txt, "hook stop") || strings.Contains(txt, "  CLI  ") {
		t.Fatalf("expected raw capture source hidden from timeline headers:\n%s", txt)
	}

	// Click cross-round divider to focus Round #2.
	clickGroupText(t, a, scr, round2Label)
	if v.roundRef != r2.Message.Code {
		t.Fatalf("expected clicking %s divider to focus %s, got %s", round2Label, r2.Message.Code, v.roundRef)
	}
	// Return to All messages and test filter cycle via 'f' key.
	v.roundRef = ""
	a.focus = FocusGroupLog
	a.groupCtrl.handleGroupKey(nil, "f") // All -> Key
	if v.timelineFilter != groupFilterKey {
		t.Fatalf("expected filter Key, got %v", v.timelineFilter)
	}
	a.Draw()
	keyTxt := screenText(scr)
	if !strings.Contains(keyTxt, "Keep JWT expiry at 15m") || !strings.Contains(keyTxt, "Consensus: token check is solid") {
		t.Fatalf("expected Key filter to show decision & summary:\n%s", keyTxt)
	}
	if strings.Contains(keyTxt, "Succeeded · codex · task tsk_1") {
		t.Fatalf("expected Key filter to hide task strip:\n%s", keyTxt)
	}

	a.groupCtrl.handleGroupKey(nil, "f") // Key -> Tasks
	if v.timelineFilter != groupFilterTasks {
		t.Fatalf("expected filter Tasks, got %v", v.timelineFilter)
	}
	a.Draw()
	taskTxt := screenText(scr)
	if !strings.Contains(taskTxt, "Succeeded · codex · task tsk_1") {
		t.Fatalf("expected Tasks filter to show task event:\n%s", taskTxt)
	}
	if strings.Contains(taskTxt, "Keep JWT expiry at 15m") {
		t.Fatalf("expected Tasks filter to hide decision:\n%s", taskTxt)
	}

	// Empty-filter recovery state.
	a.groupCtrl.handleGroupSlashCmd(p, v, "/round", r1.Message.Code) // r1 has no tasks
	a.Draw()
	if !strings.Contains(screenText(scr), "No task or council events yet") {
		t.Fatalf("expected empty filter state in round without tasks:\n%s", screenText(scr))
	}
	clickGroupText(t, a, scr, "[Show all messages]")
	if v.timelineFilter != groupFilterAll {
		t.Fatalf("expected Show all messages button to reset filter, got %v", v.timelineFilter)
	}
}

func TestGroupCategorizedSlashMenuAndNoArgModals(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 30)
	a.groupCtrl.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupCtrl.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "Round one topic"})

	// Bare "/" renders 4 category section headers, starts acIdx on first command, skips headers on up/down.
	v.input = []rune("/")
	v.cursor = 1
	a.groupCtrl.updateGroupAutocomplete(ws, p, v)
	sections := 0
	for _, it := range v.acItems {
		if it.section {
			sections++
		}
	}
	if sections != 4 {
		t.Fatalf("expected 4 category headers on bare '/', got %d: %+v", sections, v.acItems)
	}
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) || v.acItems[v.acIdx].section {
		t.Fatalf("expected initial acIdx on selectable item, got %d (%+v)", v.acIdx, v.acItems)
	}
	a.groupCtrl.handleGroupKey(nil, "up")
	if v.acItems[v.acIdx].section {
		t.Fatalf("expected up arrow to skip section headers, landed on %+v", v.acItems[v.acIdx])
	}
	a.groupCtrl.handleGroupKey(nil, "down")
	if v.acItems[v.acIdx].section {
		t.Fatalf("expected down arrow to skip section headers, landed on %+v", v.acItems[v.acIdx])
	}

	// Non-empty query returns flat ranked list with NO section headers.
	v.input = []rune("/c")
	v.cursor = len(v.input)
	a.groupCtrl.updateGroupAutocomplete(ws, p, v)
	for _, it := range v.acItems {
		if it.section {
			t.Fatalf("expected no section headers for filtered query '/c', got %+v", it)
		}
	}

	// /help opens categorized searchable modal (not toast).
	a.groupCtrl.handleGroupSlashCmd(p, v, "/help", "")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Group Commands") {
		t.Fatalf("expected /help modal, got %+v", a.modal)
	}
	a.modalCtrl.dismissAllModals()

	// No-arg interactive fallbacks.
	cases := []struct {
		cmd       string
		wantTitle string
		isForm    bool
	}{
		{"/round", "Rounds", false},
		{"/topic", "Edit Topic", false},
		{"/council", "Council", true},
		{"/decision", "Decisions", false},
		{"/summarize", "Summarize", false},
		{"/remove", "Remove Member", false},
		{"/admin", "Group Admins", false},
	}
	for _, tc := range cases {
		a.modalCtrl.dismissAllModals()
		a.groupCtrl.handleGroupSlashCmd(p, v, tc.cmd, "")
		if tc.isForm {
			if a.formModal == nil || !strings.Contains(a.formModal.Title, tc.wantTitle) {
				t.Fatalf("expected %s to open form modal containing %q, got %+v", tc.cmd, tc.wantTitle, a.formModal)
			}
		} else {
			if a.modal == nil || !strings.Contains(a.modal.Title, tc.wantTitle) {
				t.Fatalf("expected %s to open modal containing %q, got %+v", tc.cmd, tc.wantTitle, a.modal)
			}
		}
	}

	// /filter command directly sets timeline filter.
	a.modalCtrl.dismissAllModals()
	a.groupCtrl.handleGroupSlashCmd(p, v, "/filter", "key")
	if v.timelineFilter != groupFilterKey {
		t.Fatalf("expected /filter key to set groupFilterKey, got %v", v.timelineFilter)
	}
	a.groupCtrl.handleGroupSlashCmd(p, v, "/filter", "all")
	if v.timelineFilter != groupFilterAll {
		t.Fatalf("expected /filter all to reset to groupFilterAll, got %v", v.timelineFilter)
	}

	// Decision modal Ctrl+N opens quick Record Decision input.
	a.groupCtrl.handleGroupSlashCmd(p, v, "/decision", "")
	if a.modal == nil || a.modal.OnKey == nil || !a.modal.OnKey(nil, "ctrl+n") {
		t.Fatal("expected Decisions modal Ctrl+N to handle quick recording")
	}
	if a.modal == nil || a.modal.Title != "Record Decision" {
		t.Fatalf("expected Record Decision modal, got %+v", a.modal)
	}
	_ = time.Now()
}

func TestGroupReviewFixesRegressions(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 32)
	a.groupCtrl.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupCtrl.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	for _, alias := range []string{"dodo", "claude", "codex"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	// Fix 1 (P1): Tasks filter with 0 task messages and 1 active non-task dispatch
	// must show empty-filter recovery state instead of a blank timeline.
	r1, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@claude check code"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[0].ID, group.DispatchWorking, "")
	v.timelineFilter = groupFilterTasks
	a.Draw()
	tasksTxt := screenText(scr)
	if !strings.Contains(tasksTxt, "No task or council events yet") || !strings.Contains(tasksTxt, "[Show all messages]") {
		t.Fatalf("expected empty Tasks filter recovery prompt when non-task dispatch active:\n%s", tasksTxt)
	}

	// Fix 2 (P1): First frame after new decision & task shows updated Key 1 / Tasks 1 counts in scope bar immediately.
	v.timelineFilter = groupFilterAll
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderHuman,
		ReplyToRef: r1.Message.Code,
		Intent:     "decision",
		Body:       "Use Option A",
	}); err != nil {
		t.Fatal(err)
	}
	r2, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "Round two start"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderSystem,
		ReplyToRef: r1.Message.Code,
		Intent:     "task",
		Body:       "Created · codex · task tsk_9",
	}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	firstFrame := screenText(scr)
	if !strings.Contains(firstFrame, "Key 1") || !strings.Contains(firstFrame, "Tasks 1") {
		t.Fatalf("expected fresh Key 1 / Tasks 1 counts on first frame in scope bar:\n%s", firstFrame)
	}

	// Fix 5 (P2): Interleaved reply (task in Round #1 after Round #2) must NOT label divider with child intent "task".
	if strings.Contains(firstFrame, fmt.Sprintf("Round #%d · task", r1.Message.GroupSeq)) ||
		strings.Contains(firstFrame, fmt.Sprintf("Round #%d ·", r1.Message.GroupSeq)+" task") {
		t.Fatalf("expected interleaved child intent excluded from round divider:\n%s", firstFrame)
	}
	_ = r2

	// Fix 4 (P2): /help omits itself and inserts /stop into composer instead of firing immediately.
	a.groupCtrl.handleGroupSlashCmd(p, v, "/help", "")
	if a.modal == nil {
		t.Fatal("expected /help modal")
	}
	var stopItem *ModalItem
	for i := range a.modal.Items {
		it := &a.modal.Items[i]
		if it.Label == "/help" {
			t.Fatal("expected /help omitted from its own modal")
		}
		if it.Label == "/stop" {
			stopItem = it
		}
	}
	if stopItem == nil {
		t.Fatal("expected /stop entry in /help modal")
	}
	v.input = nil
	stopItem.Action()
	if string(v.input) != "/stop " {
		t.Fatalf("expected /stop from /help to insert into composer, got %q", string(v.input))
	}
	// Dispatch must still be working (not stopped).
	if d, derr := e.Store().GetDispatch(r1.Dispatches[0].ID); derr != nil || d.Status != group.DispatchWorking {
		t.Fatalf("expected /stop from /help NOT to cancel active dispatch, got %+v err=%v", d, derr)
	}
	a.modalCtrl.dismissAllModals()

	// Fix 6 (P2): Honest autocomplete footer hint.
	g, _ := e.Store().GetGroup(v.groupID)
	members, _ := e.Store().ListMembers(v.groupID)
	v.input = []rune("/s")
	v.cursor = len(v.input)
	a.groupCtrl.updateGroupAutocomplete(ws, p, v)
	if hint, _ := a.groupCtrl.groupPreview(v, g, members, 80); !strings.Contains(hint, "Tab/Enter complete") {
		t.Fatalf("expected 'Tab/Enter complete' for prefix '/s', got %q", hint)
	}
	v.input = []rune("/help")
	v.cursor = len(v.input)
	a.groupCtrl.updateGroupAutocomplete(ws, p, v)
	if hint, _ := a.groupCtrl.groupPreview(v, g, members, 80); !strings.Contains(hint, "Enter run") {
		t.Fatalf("expected 'Enter run' for exact directRun '/help', got %q", hint)
	}

	// Fix 7 (P2): /council defaults non-chair reviewers in 3-member group [dodo, claude, codex].
	a.modalCtrl.openGroupCouncilModal(v)
	if a.formModal == nil {
		t.Fatal("expected /council form modal")
	}
	var revVal, chairVal string
	for _, f := range a.formModal.Fields {
		if f.Key == "reviewers" {
			revVal = f.TextValue()
		}
		if f.Key == "chair" {
			chairVal = f.TextValue()
		}
	}
	if chairVal != "@dodo" || revVal != "@claude @codex" {
		t.Fatalf("expected chair=@dodo and reviewers='@claude @codex', got chair=%q reviewers=%q", chairVal, revVal)
	}
	a.modalCtrl.dismissAllModals()

	// Fix 7 (P2): /round picker highlights focused round via v.roundRef even when v.round is nil.
	v.roundRef = r1.Message.Code
	v.round = nil
	a.modalCtrl.openGroupRoundPickerModal(v)
	if a.modal == nil {
		t.Fatal("expected /round picker modal")
	}
	foundFocused := false
	for _, it := range a.modal.Items {
		if strings.Contains(it.Label, fmt.Sprintf("Round #%d", r1.Message.GroupSeq)) && it.Active && it.Badge == "focused" {
			foundFocused = true
		}
	}
	if !foundFocused {
		t.Fatalf("expected Round #%d highlighted as focused even when v.round==nil: %+v", r1.Message.GroupSeq, a.modal.Items)
	}
}
