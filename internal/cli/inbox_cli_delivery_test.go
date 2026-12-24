package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/daemon"
)

func TestInboxDeliveryAndRetryScheduleCLI(t *testing.T) {
	t.Parallel()

	var actions []string
	fc := &stubMuxControlClient{
		onControl: func(_ context.Context, _ string, action string, req, resp any) error {
			if action != daemon.ActionMuxInbox {
				t.Fatalf("unexpected action %q", action)
			}
			rawReq, _ := json.Marshal(req)
			var in daemon.MuxInboxRequest
			_ = json.Unmarshal(rawReq, &in)
			actions = append(actions, in.Action)
			switch in.Action {
			case "delivery":
				raw, _ := json.Marshal(daemon.MuxInboxResponse{
					OK:       true,
					Delivery: &daemon.MuxInboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "schedule_failed", RunID: "run_1", Attempts: 1, LastError: "busy"},
				})
				return json.Unmarshal(raw, resp)
			case "pending_retries":
				raw, _ := json.Marshal(daemon.MuxInboxResponse{
					OK: true,
					Deliveries: []daemon.MuxInboxDeliveryRecord{
						{MessageID: 1, DisplayID: "M001", State: "schedule_failed", RunID: "run_1", Attempts: 1},
					},
				})
				return json.Unmarshal(raw, resp)
			case "retry_schedule":
				raw, _ := json.Marshal(daemon.MuxInboxResponse{
					OK:       true,
					Delivery: &daemon.MuxInboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "scheduled", RunID: "run_1", Attempts: 2},
				})
				return json.Unmarshal(raw, resp)
			case "complete":
				raw, _ := json.Marshal(daemon.MuxInboxResponse{
					OK:       true,
					Delivery: &daemon.MuxInboxDeliveryRecord{MessageID: 1, DisplayID: "M001", State: "completed", RunID: "run_1", Attempts: 2},
				})
				return json.Unmarshal(raw, resp)
			}
			return nil
		},
	}

	run := func(args ...string) (int, string, error) {
		var out, errBuf bytes.Buffer
		code, err := runInboxCLIWithGlobals(muxGlobalOpts{SocketPath: "/tmp/test.sock"}, args, muxCLIEnv{
			Stdout: &out,
			Stderr: &errBuf,
			Client: fc,
		})
		return code, out.String(), err
	}

	if code, out, err := run("delivery", "1"); err != nil || code != 0 || !strings.Contains(out, "state=schedule_failed") {
		t.Fatalf("delivery failed: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := run("pending-retries"); err != nil || code != 0 || !strings.Contains(out, "M001") {
		t.Fatalf("pending-retries failed: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := run("retry-schedule", "1"); err != nil || code != 0 || !strings.Contains(out, "state=scheduled") {
		t.Fatalf("retry-schedule failed: code=%d err=%v out=%q", code, err, out)
	}
	if code, out, err := run("complete", "1"); err != nil || code != 0 || !strings.Contains(out, "state=completed") {
		t.Fatalf("complete failed: code=%d err=%v out=%q", code, err, out)
	}
	if len(actions) != 4 {
		t.Fatalf("expected 4 inbox RPC actions, got %v", actions)
	}
}
