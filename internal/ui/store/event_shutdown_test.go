package store

import (
	"context"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
)

func TestResyncWorkerStopsOnPermanentSubscriptionError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := &fakeEventStreamPort{onSubscribe: func(context.Context, appport.SubscribeRequest, int) (<-chan appport.EventEnvelope, func(), error) {
		return nil, nil, appport.NewError(appport.CodeInvalidArgument, "bad request")
	}}
	sub := newEventsSub(appport.WorkbenchClient{Queries: &fakeQueryPort{}, Events: events}, StreamOptions{})
	done := make(chan struct{})
	go func() { defer close(done); sub(ctx, func(runtime.Msg) {}) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("subscription waited for parent cancellation")
	}
}
