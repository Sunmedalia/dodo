package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func TestLostStashDropResponseIsNotReplayed(t *testing.T) {
	calls := 0
	wb := NewRPCClient("old", Options{
		ResolveEndpoint: func(context.Context) (string, error) { return "new", nil },
		Control: func(_ context.Context, ep, action string, req, resp any) error {
			calls++
			if ep == "old" {
				return io.EOF
			}
			return nil
		},
	})
	_, err := wb.Git.(*RPCClient).GitStashAction(context.Background(), appport.GitStashRequest{Op: "drop", Ref: "stash@{0}"})
	if !errors.Is(err, io.EOF) || calls != 1 || CurrentEndpoint(wb, "") != "new" {
		t.Fatalf("drop calls=%d err=%v endpoint=%s", calls, err, CurrentEndpoint(wb, ""))
	}
}

func TestWorkspaceListPinsServingRoot(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon transport unsupported")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if runtime.GOOS != "windows" {
		// Keep the Unix socket path short on macOS.
		short, err := os.MkdirTemp("/tmp", "dodo-reconnect-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		dir = short
	}
	t.Setenv("DODO_DAEMON_DIR", dir)
	cfg := filepath.Join(root, "config.json")
	start := func(id, project string) (*daemon.Server, string) {
		ep := daemon.DaemonEndpoint(dir, cfg, id)
		srv, err := daemon.NewServer(id, ep, filepath.Join(dir, id+".json"), cfg, "test", project)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		srv.SetControlHandler(func(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
			if action != daemon.ActionMuxList {
				return nil, errors.New("unexpected action")
			}
			return json.Marshal(daemon.MuxListResponse{Root: project, DaemonID: id})
		})
		srv.Start(0)
		return srv, ep
	}
	old, ep := start("aaaaaaaa", root)
	wb := NewRPCClient(ep, Options{Root: sub, ConfigPath: cfg})
	check := func(id string) {
		t.Helper()
		snap, err := wb.Queries.ListWorkspaces(context.Background())
		if err != nil || snap.DaemonID != id {
			t.Fatalf("daemon=%q want=%q err=%v", snap.DaemonID, id, err)
		}
	}
	check("aaaaaaaa")
	old.Close()
	start("bbbbbbbb", root)
	// A daemon created later in the launch directory must not take over.
	start("cccccccc", sub)
	check("bbbbbbbb")
}
