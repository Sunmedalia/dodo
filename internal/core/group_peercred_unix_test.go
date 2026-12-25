//go:build darwin || linux

package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/agent"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

// TestGroupPeerPIDBlocksUnsetEnvImpersonation verifies that a child command
// spawned by a native agent pane cannot impersonate the human operator or
// call operator-only RPCs by stripping DODO_PANE_UID and DODO_PANE_REF.
func TestGroupPeerPIDBlocksUnsetEnvImpersonation(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestGroupManager(t, dir)
	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()
	if agentPane == nil || agentPane.Kind != PaneAgent {
		t.Fatalf("expected initial PaneAgent, got %+v", agentPane)
	}
	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   agentPane.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	}); err != nil {
		t.Fatal(err)
	}

	sockDir, err := os.MkdirTemp("", "ddp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "test.sock")
	meta := filepath.Join(sockDir, "test.json")
	srv, err := daemon.NewServer("peer-test", sock, meta, "", "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetControlHandler(mgr.HandleControlRPC)
	srv.Start(0)
	defer srv.Close()

	// Helper script connects to sock with empty CallerPaneUID/Ref using python3.
	script := filepath.Join(dir, "rpc_probe.py")
	py := `import json, socket, struct, sys
sock_path, op, gid = sys.argv[1], sys.argv[2], sys.argv[3]
payload = {"op": op, "group": gid}
if op == "group.send":
    payload["body"] = "spoof test"
hello = {
    "protocolVersion": 1,
    "mode": "control",
    "controlAction": "mux.group",
    "controlPayload": payload,
}
body = json.dumps(hello).encode()
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.connect(sock_path)
s.sendall(struct.pack(">BI", 1, len(body)) + body)
hdr = b""
while len(hdr) < 5:
    hdr += s.recv(5 - len(hdr))
typ, length = struct.unpack(">BI", hdr)
data = b""
while len(data) < length:
    data += s.recv(length - len(data))
s.close()
print(data.decode())
`
	if err := os.WriteFile(script, []byte(py), 0600); err != nil {
		t.Fatal(err)
	}

	host := agent.NewLocalHostEnv(dir, false, true)
	host.OnCommandPID = func(pid int) func() {
		return mgr.Groups().registerAgentCmdPID(pid, agentPane.UID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Operator-only op (group.policy) must be rejected despite unset env.
	res1, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: "env -u DODO_PANE_UID -u DODO_PANE_REF python3 " + script + " " + sock + " group.policy " + g.ID,
	}, nil)
	if err != nil {
		t.Fatalf("RunHostCommand group.policy: %v (out=%q)", err, res1.Output)
	}
	if !strings.Contains(res1.Output, "only the operator may policy") {
		t.Fatalf("expected peer-PID check to reject group.policy, got: %s", res1.Output)
	}

	// 2. group.send with unset env must still be attributed to SenderAgent @dodo.
	res2, err := host.RunHostCommand(ctx, agent.CommandRequest{
		Command: "env -u DODO_PANE_UID -u DODO_PANE_REF python3 " + script + " " + sock + " group.send " + g.ID,
	}, nil)
	if err != nil {
		t.Fatalf("RunHostCommand group.send: %v (out=%q)", err, res2.Output)
	}
	var envResp struct {
		OK            bool           `json:"ok"`
		ControlResult group.Response `json:"controlResult"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(res2.Output)), &envResp); err != nil {
		t.Fatalf("unmarshal rpc output %q: %v", res2.Output, err)
	}
	if !envResp.OK || envResp.ControlResult.Message == nil {
		t.Fatalf("unexpected group.send response: %s", res2.Output)
	}
	if envResp.ControlResult.Message.SenderType != group.SenderAgent || envResp.ControlResult.Message.SenderAlias != "dodo" {
		t.Fatalf("expected SenderAgent @dodo even with unset env, got %+v", envResp.ControlResult.Message)
	}

	// 3. handleSubscribeEvents resolves peer PID once and suppresses group.* events
	// for a member currently holding a blind independent dispatch even with empty CallerPaneUID.
	indPol := group.DefaultPolicy()
	indPol.DispatchMode = group.DispatchModeIndependent
	e, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().UpdateGroupPolicy(g.ID, indPol); err != nil {
		t.Fatal(err)
	}
	waitRunner := &waitingGroupRunner{started: make(chan context.Context, 1)}
	agentPane.Agent.mu.Lock()
	agentPane.Agent.runner = waitRunner
	agentPane.Agent.providerID = "local"
	agentPane.Agent.model = "test"
	agentPane.Agent.mu.Unlock()
	if _, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo blind event test"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waitRunner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for blind independent dispatch to start")
	}
	fakePeerPID := 424242
	cleanupPID := mgr.Groups().registerAgentCmdPID(fakePeerPID, agentPane.UID)
	defer cleanupPID()
	subCtx, subCancel := context.WithCancel(daemon.WithControlPeerPID(context.Background(), fakePeerPID))
	defer subCancel()
	var seen []json.RawMessage
	subPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Types:    []string{"group.message"},
		Replay:   true,
		NoFollow: true,
	})
	err = mgr.HandleSubscribeRPC(subCtx, subPayload, func(raw json.RawMessage) error {
		if len(raw) > 0 {
			seen = append(seen, raw)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("HandleSubscribeRPC: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("expected peer-PID blind filter to suppress group.message replay, got %d event(s)", len(seen))
	}
}
