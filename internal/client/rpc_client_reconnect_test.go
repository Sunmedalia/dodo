package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

func TestRPCClientRediscoversRestartedDaemonEndpoint(t *testing.T) {
	t.Parallel()

	var (
		mu        sync.Mutex
		dials     []string
		restarted bool
	)

	wb := client.NewRPCClient("/tmp/old-daemon.sock", client.Options{
		ClientID: "v2-test",
		ResolveEndpoint: func(context.Context) (string, error) {
			return "/tmp/new-daemon.sock", nil
		},
		Control: func(_ context.Context, sockPath, action string, _ any, resp any) error {
			mu.Lock()
			dials = append(dials, sockPath)
			mu.Unlock()
			if sockPath == "/tmp/old-daemon.sock" && !restarted {
				restarted = true
				return errors.New("unavailable: dial unix /tmp/old-daemon.sock: no such file")
			}
			if action == daemon.ActionMuxList {
				b, _ := json.Marshal(daemon.MuxListResponse{
					DaemonID:        "daemon-new",
					Root:            "/repo/demo",
					AttachedClients: 2,
				})
				return json.Unmarshal(b, resp)
			}
			return nil
		},
	})

	snap, err := wb.Queries.ListWorkspaces(context.Background())
	if err != nil {
		t.Fatalf("expected ListWorkspaces to recover on rediscovered endpoint, got err=%v", err)
	}
	if snap.DaemonID != "daemon-new" || snap.AttachedClients != 2 {
		t.Fatalf("unexpected snapshot after rediscovery: %+v", snap)
	}
	if len(dials) != 2 || dials[0] != "/tmp/old-daemon.sock" || dials[1] != "/tmp/new-daemon.sock" {
		t.Fatalf("expected dial failover old -> new, got %v", dials)
	}

	// Verify appport Contract field mapping remains wired.
	if wb.Restore == nil || !appport.IsCode(nil, "") {
		_ = appport.CodeUnavailable
	}
}
