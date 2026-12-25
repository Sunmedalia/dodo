package server

import (
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/server/muxrpc"
)

func TestReviewListPagesFitDaemonFramesAndPreserveHunks(t *testing.T) {
	root := t.TempDir()
	m := newTestManager(core.ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer m.Close()
	ws := m.ActiveWorkspace()
	add := func(path, text string) {
		ws.Review.RecordAgentWrite(filepath.Join(root, path), "", false, text+"\n", "dodo")
	}
	add("a.txt", "first")
	large := strings.Repeat("x", 2200000) + "<&界"
	add("b.txt", large)
	add("c.txt", "last")
	reviewRPC := muxrpc.NewReviewHandler(m.disp)
	count := 0
	got, err := daemon.CollectReviewPages(t.Context(), ws.ID, func(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
		page, err := reviewRPC.ReviewList(req)
		if err != nil {
			return page, err
		}
		b, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if err = daemon.WriteFrame(io.Discard, daemon.FrameWelcome, b); err != nil {
			t.Fatal(err)
		}
		count++
		return page, nil
	})
	if err != nil || count < 3 || len(got.Files) != 3 {
		t.Fatalf("pages=%d files=%d err=%v", count, len(got.Files), err)
	}
	for _, f := range got.Files {
		if f.RelPath == "b.txt" && len(f.Hunks) == 1 && len(f.Hunks[0].Lines) == 1 && f.Hunks[0].Lines[0].Text == large && strings.Contains(f.Diff, large) {
			add("d.txt", "another")
			_, err = reviewRPC.ReviewList(daemon.MuxReviewListRequest{WorkspaceID: ws.ID, ExpectedStateGen: got.StateGen, FileOffset: 1})
			var ce *daemon.ControlError
			if !errors.As(err, &ce) || ce.Code != daemon.CodeControlStale {
				t.Fatalf("stale continuation: %v", err)
			}
			return
		}
	}
	t.Fatal("oversized hunk did not round trip")
}
