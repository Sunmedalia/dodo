package server_test

import (
	"context"
	"encoding/json"
	"testing"

	externalbackend "dodo/internal/agentbackend/external"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func TestWorkspaceManagerCapabilitiesRPCWithExternalCLIAdapter(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  t.TempDir(),
		Config:                config.Default(),
		ExternalAgentBackends: externalbackend.DefaultBackends(),
		SkipTermPTY:           true,
	})
	defer mgr.Close()

	caps := mgr.AgentCapabilitiesFor("codex")
	if caps.Kind != "external_cli" || caps.Name != "codex" || !caps.SupportsResume || caps.SupportsRewind {
		t.Fatalf("unexpected codex capabilities from manager: %+v", caps)
	}

	ws := mgr.ActiveWorkspace()
	termPane, _ := mgr.NewWorkspaceTabIn(ws.ID, core.PaneTerminal, false)
	if termPane == nil {
		t.Fatal("NewWorkspaceTabIn terminal returned nil")
	}
	termPane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "idle"})

	rawReq, _ := json.Marshal(daemon.MuxAgentRequest{
		Target: mgr.PaneRefByID(termPane.ID),
		Op:     "capabilities",
	})
	disp := server.NewControlDispatcher(mgr)
	rawResp, err := disp.HandleControlRPC(context.Background(), daemon.ActionMuxAgent, rawReq)
	if err != nil {
		t.Fatalf("HandleControlRPC capabilities on external CLI pane: %v", err)
	}
	var resp daemon.MuxAgentResponse
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		t.Fatalf("unmarshal MuxAgentResponse: %v", err)
	}
	if resp.Capabilities == nil || resp.Capabilities.Kind != "external_cli" || resp.Capabilities.Name != "claude" || resp.Capabilities.SupportsRewind {
		t.Fatalf("unexpected RPC capabilities response: %+v", resp)
	}
}
