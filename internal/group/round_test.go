package group

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func discussion(t *testing.T, p GroupPolicy) (*Engine, Group) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g, err := s.CreateGroup("review", "", 1, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := s.AddMember(Member{GroupID: g.ID, Alias: alias, AgentID: alias, PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	return NewEngine(s, nil), g
}

func TestRoundHandoffsAndBudget(t *testing.T) {
	p := DefaultPolicy()
	p.MaxDispatchesPerRound = 2
	e, g := discussion(t, p)
	post := func(body string) PostResult {
		r, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: body})
		if err != nil || len(r.Dispatches) != 1 {
			t.Fatal(r, err)
		}
		return r
	}
	first := post("@alice check")
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: first.Dispatches[0].ID, Body: "I agree with @bob"}); err != nil || !ok {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, "latest")
	if err != nil || len(r.Dispatches) != 1 || r.Replied != 1 {
		t.Fatalf("plain mention routed: %+v %v", r, err)
	}
	second := post("@bob check")
	d := second.Dispatches[0]
	if _, _, ok, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "check", HandoffTo: []string{"all"}}); err == nil || ok {
		t.Fatal("agent broadcast accepted")
	}
	m, _, ok, err := e.SettleReply(SettleInput{DispatchID: d.ID, Body: "please review", HandoffTo: []string{"alice", "@alice"}})
	if err != nil || !ok || m.Intent != "handoff" {
		t.Fatal(m, err)
	}
	r, err = e.store.Round(g.ID, m.Code)
	if err != nil || r.Root != second.Message.GroupSeq || len(r.Dispatches) != 2 || r.Active != 1 {
		t.Fatal(r, err)
	}
	_, _, ok, err = e.SettleReply(SettleInput{DispatchID: r.Dispatches[1].ID, Body: "over budget", HandoffTo: []string{"bob"}})
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err = e.ContinueLoop(g.ID, 1); !errors.Is(err, ErrRoundFull) {
		t.Fatal("continue bypassed budget", err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@bob go", ReplyToRef: m.Code}); !errors.Is(err, ErrRoundFull) {
		t.Fatal("reply bypassed budget", err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@bob go"}); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentRoundAndSummary(t *testing.T) {
	p := DefaultPolicy()
	p.DispatchMode = DispatchModeIndependent
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@all review"})
	if err != nil || len(start.Dispatches) != 2 {
		t.Fatal(start, err)
	}
	for i, d := range start.Dispatches {
		if _, err := e.Summarize(g.ID, start.Message.Code, "bob"); err == nil {
			t.Fatal("summary started with outstanding reviews")
		}
		msgs, err := e.store.ContextMessages(g.ID, Member{}, start.Message, p)
		if err != nil || len(msgs) != 0 {
			t.Fatal("leaked peer context", msgs, err)
		}
		if i == 0 {
			_, err = e.PostMessage(PostInput{GroupRef: g.ID, Body: "unrelated", SenderType: SenderHuman})
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, _, _, err = e.SettleReply(SettleInput{DispatchID: d.ID, Body: "review by " + d.MemberAlias}); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := e.Summarize(g.ID, start.Message.Code, "@bob")
	if err != nil || len(sum.Dispatches) != 1 || sum.Dispatches[0].MemberAlias != "bob" {
		t.Fatal(sum, err)
	}
	msgs, err := e.store.ContextMessages(g.ID, Member{LastSeenSeq: 99}, sum.Message, p)
	if err != nil || len(msgs) != 3 {
		t.Fatal(msgs, err)
	}
	for _, m := range msgs {
		if m.Body == "unrelated" {
			t.Fatal("cross-round leak")
		}
	}
	decision, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: sum.Message.Code, Intent: "decision", Body: "@all accepted"})
	if err != nil || len(decision.Dispatches) != 0 || decision.Message.RoundSeq != start.Message.GroupSeq {
		t.Fatal(decision, err)
	}
}

func TestRoundMigrationAndExport(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	first, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "first record"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, ReplyToRef: first.Message.Code, Body: "second record"}); err != nil {
		t.Fatal(err)
	}
	s := e.Store()
	if _, err = s.db.Exec(`DROP INDEX idx_group_round; DROP INDEX idx_group_parent; ALTER TABLE group_messages DROP COLUMN round_seq; ALTER TABLE group_messages DROP COLUMN intent; PRAGMA user_version=1;`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Round(g.ID, "2")
	if err != nil || r.Root != 1 || len(r.Messages) != 2 {
		t.Fatal(r, err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		if _, err := s.appendMessageTx(tx, Message{GroupID: g.ID, SenderType: SenderHuman, Body: "entry"}); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	md, err := s.ExportMarkdown(g.ID)
	if err != nil || !strings.Contains(md, "first record") || strings.Count(md, "### ") != 502 {
		t.Fatal("export truncated", err)
	}
}

func TestRoundSummaryCannotDelegate(t *testing.T) {
	p := DefaultPolicy()
	p.AutoAgentMentions = true
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "notes"})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := e.Summarize(g.ID, start.Message.Code, "alice")
	if err != nil || len(sum.Dispatches) != 1 {
		t.Fatal(sum, err)
	}
	in := SettleInput{DispatchID: sum.Dispatches[0].ID, Body: "According to @bob", HandoffTo: []string{"bob"}}
	if _, _, ok, err := e.SettleReply(in); err == nil || ok {
		t.Fatal("summary delegated")
	}
	in.HandoffTo = nil
	if _, _, ok, err := e.SettleReply(in); err != nil || !ok {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, start.Message.Code)
	if err != nil || len(r.Dispatches) != 1 || r.Replied != 1 || len(r.Messages) != 3 {
		t.Fatal(r, err)
	}
}

func TestRoundRetryOnlyFailedMember(t *testing.T) {
	p := DefaultPolicy()
	p.MaxDispatchesPerRound = 3
	e, g := discussion(t, p)
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@all review"})
	if err != nil || len(start.Dispatches) != 2 {
		t.Fatal(start, err)
	}
	a, b := start.Dispatches[0], start.Dispatches[1]
	if _, _, _, err = e.SettleReply(SettleInput{DispatchID: a.ID, Body: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.MarkDispatchStatus(b.ID, DispatchFailed, "offline"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(a.ID); err == nil {
		t.Fatal("retried a success")
	}
	retry, err := e.Retry(b.ID)
	if err != nil || len(retry.Dispatches) != 1 || retry.Dispatches[0].MemberID != b.MemberID || retry.Message.RoundSeq != start.Message.RoundSeq || len(retry.Message.Mentions) != 1 {
		t.Fatal(retry, err)
	}
	if _, err = e.Retry(b.ID); err == nil {
		t.Fatal("retried twice")
	}
	last := retry.Dispatches[0].ID
	if _, _, err = e.MarkDispatchStatus(last, DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(last); !errors.Is(err, ErrRoundFull) {
		t.Fatal(err)
	}
	r, err := e.store.Round(g.ID, "")
	if err != nil || len(r.Dispatches) != 3 || len(r.Messages) != 3 {
		t.Fatal(r, err)
	}
}

func TestRoundDeadline(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	start, err := e.PostMessage(PostInput{GroupRef: g.ID, Body: "@alice review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("UPDATE group_messages SET created_at=1 WHERE code=?", start.Message.Code); err != nil {
		t.Fatal(err)
	}
	d := start.Dispatches[0]
	if _, _, err = e.MarkDispatchStatus(d.ID, DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Retry(d.ID); !errors.Is(err, ErrRoundExpired) {
		t.Fatal(err)
	}
	if _, err = e.Summarize(g.ID, start.Message.Code, "bob"); !errors.Is(err, ErrRoundExpired) {
		t.Fatal(err)
	}
	if _, err = e.PostMessage(PostInput{GroupRef: g.ID, ReplyToRef: start.Message.Code, Intent: "decision", Body: "@all stop"}); err != nil {
		t.Fatal(err)
	}
}
