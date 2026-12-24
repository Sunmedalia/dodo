package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestControlLargeRunDiffReturnsCompleteReviewedPatch(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfg := filepath.Join(root, "config.json")
	sock := testDaemonEndpoint(dir, cfg, "diff0001")
	srv, err := NewServer("diff0001", sock, filepath.Join(dir, "diff0001.json"), cfg, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Repeat("界+", maxFramePayload/4) + "tail"
	srv.SetControlHandler(func(_ context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
		return json.Marshal(MuxOrchestrationResponse{RunID: "r1", TreeHash: "snapshot", Output: want})
	})
	srv.Start(0)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var got MuxOrchestrationResponse
	if err := Control(ctx, sock, ActionOrchestrate, MuxOrchestrationRequest{Op: "run.diff", ID: "r1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Output != want || got.TreeHash != "snapshot" {
		t.Fatalf("incomplete diff, received %d bytes with hash %q", len(got.Output), got.TreeHash)
	}
}

func TestControlChunksRejectIncompleteOrMalformedResults(t *testing.T) {
	for _, test := range []struct {
		typ  byte
		data string
	}{
		{FrameControlChunk, "short"},
		{FrameControlChunk, ""},
		{FrameControlChunk, "too long"},
		{FrameEvent, "wrong!"},
	} {
		var b bytes.Buffer
		if err := WriteFrame(&b, test.typ, []byte(test.data)); err != nil {
			t.Fatal(err)
		}
		if result, err := readControlChunks(&b, 6); err == nil || result != nil {
			t.Fatalf("accepted invalid chunk type=%d data=%q", test.typ, test.data)
		}
	}
}
