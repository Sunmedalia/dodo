package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestInboxToolRequiresHostHandlerAndValidatesSchema(t *testing.T) {
	tool := InboxTool{}
	var schema map[string]any
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Fatalf("invalid InboxTool schema JSON: %v", err)
	}
	props, _ := schema["properties"].(map[string]any)
	for name, rawProp := range props {
		prop, _ := rawProp.(map[string]any)
		typ, _ := prop["type"].(string)
		if typ == "" {
			t.Fatalf("schema property %q missing 'type'", name)
		}
		if typ == "array" {
			if _, ok := prop["items"].(map[string]any); !ok {
				t.Fatalf("array schema property %q missing 'items'", name)
			}
		}
	}

	// Without a host-attached InboxHandler, InboxTool reports unavailability
	// instead of pulling internal/inbox into standalone agent builds.
	out := tool.Execute(context.Background(), &ExecContext{AgentName: "dodo"}, json.RawMessage(`{"action":"list"}`))
	if !out.IsError || !strings.Contains(out.Text, "requires an attached host inbox handler") {
		t.Fatalf("expected missing host handler error, got %+v", out)
	}
}

func TestInboxToolDelegatesParsedFlexIDsToHostHandler(t *testing.T) {
	tool := InboxTool{}
	var got InboxRequest
	ec := &ExecContext{
		AgentName: "dodo",
		InboxHandler: func(_ context.Context, req InboxRequest) (string, error) {
			got = req
			return "ok", nil
		},
	}

	raw := json.RawMessage(`{"action":"ack","since_id":"0","up_to_id":"msg_a1b2c3d4e5f6","ids":["M001","msg_001122334455",42],"reply_to":"#7"}`)
	out := tool.Execute(context.Background(), ec, raw)
	if out.IsError || out.Text != "ok" {
		t.Fatalf("unexpected output: %+v", out)
	}
	if got.UpToRef != "msg_a1b2c3d4e5f6" || got.ReplyTo != 7 {
		t.Fatalf("unexpected parsed refs: %+v", got)
	}
	if len(got.IDs) != 2 || got.IDs[0] != 1 || got.IDs[1] != 42 {
		t.Fatalf("unexpected parsed numeric IDs: %+v", got.IDs)
	}
	if len(got.IDRefs) != 1 || got.IDRefs[0] != "msg_001122334455" {
		t.Fatalf("unexpected parsed code refs: %+v", got.IDRefs)
	}
}
