package server_test

import (
	"context"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/server"
)

func TestIdleViewerNotifiedWhenPeerAttachesAndDetaches(t *testing.T) {
	mgr, _ := newPipeTestManager(t)
	wb := server.NewLocalAppClient(mgr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, stop, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	check := func(want int) {
		t.Helper()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatal("stream closed")
				}
				if ev.Type != "workspace.clients_changed" {
					continue
				}
				snap, err := wb.Queries.ListWorkspaces(ctx)
				if err != nil || snap.AttachedClients != want {
					t.Fatalf("clients=%d want=%d err=%v", snap.AttachedClients, want, err)
				}
				return
			case <-ctx.Done():
				t.Fatal("client count change not delivered")
			}
		}
	}
	_, detach, err := wb.Events.SubscribeEvents(ctx, appport.SubscribeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	check(2)
	detach()
	check(1)
}
