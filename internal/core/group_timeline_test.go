package core

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/group"
)

func TestGroupRPCSearchAndHistoryBefore(t *testing.T) {
	t.Setenv("DODO_PANE_UID", "")
	t.Setenv("DODO_PANE_REF", "")
	root := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		InboxPath:   filepath.Join(root, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := eng.Store().CreateGroup("rpc-timeline", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		body := fmt.Sprintf("entry %d", i)
		if i == 2 {
			body = "special 50%_literal token"
		}
		if _, err := eng.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: body}); err != nil {
			t.Fatal(err)
		}
	}

	// group.history with default sinceSeq=0 returns hasMore=true when limited.
	hResp, err := mgr.Groups().Group(context.Background(), group.Request{
		Op:    "group.history",
		Group: g.ID,
		Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hResp.HasMore || len(hResp.Messages) != 2 || hResp.Messages[0].GroupSeq != 4 || hResp.Messages[1].GroupSeq != 5 {
		t.Fatalf("unexpected history page1: hasMore=%v msgs=%+v", hResp.HasMore, hResp.Messages)
	}

	// group.history with beforeSeq returns older page.
	hResp2, err := mgr.Groups().Group(context.Background(), group.Request{
		Op:        "group.history",
		Group:     g.ID,
		BeforeSeq: hResp.Messages[0].GroupSeq,
		Limit:     3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hResp2.HasMore || len(hResp2.Messages) != 3 || hResp2.Messages[0].GroupSeq != 1 || hResp2.Messages[2].GroupSeq != 3 {
		t.Fatalf("unexpected history page2: hasMore=%v msgs=%+v", hResp2.HasMore, hResp2.Messages)
	}

	// group.search matches escaped literal.
	sResp, err := mgr.Groups().Group(context.Background(), group.Request{
		Op:    "group.search",
		Group: g.ID,
		Query: "50%_",
		Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sResp.Messages) != 1 || sResp.Messages[0].GroupSeq != 2 {
		t.Fatalf("unexpected search response: %+v", sResp.Messages)
	}
}
