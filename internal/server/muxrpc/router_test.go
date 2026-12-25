package muxrpc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestRouterTypedAndUnknownAction(t *testing.T) {
	t.Parallel()
	r := NewRouter()
	HandleTyped(r, "test.echo", func(_ context.Context, req struct{ Msg string }) (struct{ Out string }, error) {
		return struct{ Out string }{Out: req.Msg + "!"}, nil
	})

	raw, err := r.Dispatch(context.Background(), "test.echo", json.RawMessage(`{"Msg":"hi"}`))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if string(raw) != `{"Out":"hi!"}` {
		t.Fatalf("got %s, want {\"Out\":\"hi!\"}", raw)
	}

	// Empty payload decodes as zero value.
	raw, err = r.Dispatch(context.Background(), "test.echo", nil)
	if err != nil || string(raw) != `{"Out":"!"}` {
		t.Fatalf("empty payload = (%s, %v)", raw, err)
	}

	// Invalid JSON returns CodeControlInvalid.
	_, err = r.Dispatch(context.Background(), "test.echo", json.RawMessage(`{bad`))
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("invalid json err = %v, want CodeControlInvalid", err)
	}

	// Unknown action returns CodeControlUnsupported.
	_, err = r.Dispatch(context.Background(), "nope", nil)
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlUnsupported {
		t.Fatalf("unknown action err = %v, want CodeControlUnsupported", err)
	}
}

func TestRouterMiddlewareOrderAndRecover(t *testing.T) {
	t.Parallel()
	var order []string
	mw := func(name string) Middleware {
		return func(next HandlerFunc) HandlerFunc {
			return func(ctx context.Context, p json.RawMessage) (json.RawMessage, error) {
				order = append(order, name+":before")
				res, err := next(ctx, p)
				order = append(order, name+":after")
				return res, err
			}
		}
	}
	r := NewRouter(RecoverMiddleware(), mw("outer"), mw("inner"))
	r.Handle("ok", func(context.Context, json.RawMessage) (json.RawMessage, error) {
		order = append(order, "handler")
		return json.RawMessage(`"done"`), nil
	})
	r.Handle("boom", func(context.Context, json.RawMessage) (json.RawMessage, error) {
		panic("kaboom")
	})

	if _, err := r.Dispatch(context.Background(), "ok", nil); err != nil {
		t.Fatalf("ok dispatch: %v", err)
	}
	want := "outer:before,inner:before,handler,inner:after,outer:after"
	if got := strings.Join(order, ","); got != want {
		t.Fatalf("order = %s, want %s", got, want)
	}

	_, err := r.Dispatch(context.Background(), "boom", nil)
	if err == nil || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("expected recovered panic error, got %v", err)
	}
}

func TestRouterBatchStopOnErrorAndNestedRejection(t *testing.T) {
	t.Parallel()
	r := NewRouter()
	calls := 0
	r.Handle("step", func(_ context.Context, p json.RawMessage) (json.RawMessage, error) {
		calls++
		if string(p) == `"fail"` {
			return nil, InvalidControl("bad step")
		}
		return json.RawMessage(`true`), nil
	})

	req, _ := json.Marshal(daemon.MuxBatchRequest{
		StopOnError: true,
		Items: []daemon.MuxBatchItem{
			{Action: "step", Payload: json.RawMessage(`"ok"`)},
			{Action: daemon.ActionMuxBatch},
			{Action: "step", Payload: json.RawMessage(`"ok"`)},
		},
	})
	raw, err := r.Dispatch(context.Background(), daemon.ActionMuxBatch, req)
	if err != nil {
		t.Fatalf("batch dispatch: %v", err)
	}
	var resp daemon.MuxBatchResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal batch resp: %v", err)
	}
	if resp.OK || calls != 1 || len(resp.Results) != 2 || resp.Results[1].Code != daemon.CodeControlInvalid {
		t.Fatalf("unexpected batch response: %+v (calls=%d)", resp, calls)
	}
}
