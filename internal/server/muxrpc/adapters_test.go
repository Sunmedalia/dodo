package muxrpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

type stubIOBackend struct {
	waitRes WaitResult
	waitErr error
	capRes  CaptureResult
	sendRes SendResult
	sendErr error
	execRes ExecResult
	prmRes  PromptResult
}

func (s *stubIOBackend) CapturePaneDomain(CaptureRequest) (CaptureResult, error) {
	return s.capRes, nil
}
func (s *stubIOBackend) SendToPaneDomain(context.Context, SendRequest) (SendResult, error) {
	return s.sendRes, s.sendErr
}
func (s *stubIOBackend) WaitPaneDomain(context.Context, WaitRequest) (WaitResult, error) {
	return s.waitRes, s.waitErr
}
func (s *stubIOBackend) ExecCommandDomain(context.Context, ExecRequest) (ExecResult, error) {
	return s.execRes, nil
}
func (s *stubIOBackend) PromptPaneDomain(context.Context, PromptRequest) (PromptResult, error) {
	return s.prmRes, nil
}

func TestIOHandlerWaitTimeoutPreservesStructuredPayload(t *testing.T) {
	t.Parallel()

	partial := WaitResult{
		WorkspaceID: 1,
		PaneID:      2,
		PaneRef:     "w1:t1:p2",
		PaneUID:     "pn_abcd1234",
		State:       "timeout",
		Reason:      "timeout",
		ElapsedMs:   250,
		Capture: &CaptureResult{
			PaneID: 2,
			Text:   "still running",
			Lines:  []string{"still running"},
		},
	}
	stub := &stubIOBackend{
		waitRes: partial,
		waitErr: &WaitTimeoutError{Message: "mux wait timed out", Result: partial},
	}

	r := NewRouter()
	RegisterIOHandlers(r, stub)

	rawReq, _ := json.Marshal(daemon.MuxWaitRequest{Target: "w1:t1:p2", TimeoutMs: 250})
	_, err := r.Dispatch(context.Background(), daemon.ActionMuxWait, rawReq)
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlTimeout {
		t.Fatalf("expected CodeControlTimeout, got %v", err)
	}
	if len(ce.Payload) == 0 {
		t.Fatal("expected structured WaitResponse payload in ControlError")
	}
	var decoded daemon.MuxWaitResponse
	if uerr := json.Unmarshal(ce.Payload, &decoded); uerr != nil {
		t.Fatalf("unmarshal timeout payload: %v", uerr)
	}
	if decoded.PaneRef != "w1:t1:p2" || decoded.State != "timeout" || decoded.Capture == nil || decoded.Capture.Text != "still running" {
		t.Fatalf("unexpected decoded timeout payload: %+v", decoded)
	}
}

type stubSubscribeBackend struct {
	gotPeerPID int
	gotReq     SubscribeRequest
	events     []StreamEvent
}

func (s *stubSubscribeBackend) SubscribeStream(_ context.Context, peerPID int, req SubscribeRequest, onReady func() error, emit func(StreamEvent) error) error {
	s.gotPeerPID = peerPID
	s.gotReq = req
	if onReady != nil {
		if err := onReady(); err != nil {
			return err
		}
	}
	for _, ev := range s.events {
		if err := emit(ev); err != nil {
			return err
		}
	}
	return nil
}

func TestSubscribeHandlerForwardsPeerPIDAndFramesEvents(t *testing.T) {
	t.Parallel()

	ec := 7
	stub := &stubSubscribeBackend{
		events: []StreamEvent{{
			Event: events.Event{
				Seq:         42,
				Type:        "pane.exited",
				WorkspaceID: 1,
				PaneID:      3,
				PaneRef:     "w1:t1:p3",
				ExitCode:    &ec,
			},
			DaemonID: "d-test",
		}},
	}
	h := NewSubscribeHandler(stub)
	ctx := daemon.WithControlPeerPID(context.Background(), 9876)
	payload, _ := json.Marshal(daemon.MuxSubscribeRequest{Kind: "events", Target: "w1:t1:p3", Replay: true})

	var readyCalled bool
	var got []daemon.MuxEvent
	err := h.HandleSubscribeRPC(ctx, payload, func(raw json.RawMessage) error {
		if len(raw) == 0 {
			readyCalled = true
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		got = append(got, ev)
		return nil
	})
	if err != nil {
		t.Fatalf("HandleSubscribeRPC: %v", err)
	}
	if !readyCalled {
		t.Fatal("expected initial ready handshake emit(nil)")
	}
	if stub.gotPeerPID != 9876 || stub.gotReq.Target != "w1:t1:p3" || !stub.gotReq.Replay {
		t.Fatalf("unexpected backend args: peerPID=%d req=%+v", stub.gotPeerPID, stub.gotReq)
	}
	if len(got) != 1 || got[0].Seq != 42 || got[0].DaemonID != "d-test" || got[0].ExitCode == nil || *got[0].ExitCode != 7 {
		t.Fatalf("unexpected framed events: %+v", got)
	}
}

type stubScriptsPSLayoutBackend struct{}

func (stubScriptsPSLayoutBackend) ListScriptsDomain(workspace string, includeDiscovered bool) (appport.ScriptsListResult, error) {
	return appport.ScriptsListResult{
		WorkspaceRef:     "w1",
		WorkspaceID:      1,
		WorkspaceRoot:    "/repo",
		WorkspaceTrusted: includeDiscovered,
		Scripts:          []appport.ScriptInfo{{Name: "test", Cmd: "go test ./...", Mode: "once", Source: "config", Trusted: true}},
	}, nil
}

func (stubScriptsPSLayoutBackend) RunScriptDomain(_ context.Context, req RunScriptInput) (appport.RunScriptResult, error) {
	if req.Name == "" {
		return appport.RunScriptResult{}, appport.NewError(appport.CodeInvalidArgument, "missing script")
	}
	return appport.RunScriptResult{OK: true, WorkspaceID: 1, PaneID: 4, Script: appport.ScriptInfo{Name: req.Name}}, nil
}

func (stubScriptsPSLayoutBackend) WorkspacePSDomain(_ context.Context, _ PSRequest) (PSResult, error) {
	return PSResult{
		DaemonID: "d-ps",
		Root:     "/repo",
		Workspaces: []WorkspacePSInfo{{
			ID:         1,
			Ref:        "w1",
			Title:      "main",
			AgentState: "idle",
			Ports:      []appport.PortInfo{{WorkspaceID: 1, PaneID: 2, Proto: "tcp", Port: 8080}},
		}},
	}, nil
}

func (stubScriptsPSLayoutBackend) DumpLayoutSpec(string) (session.LayoutSpec, error) {
	return session.LayoutSpec{Version: 3, Workspace: "main"}, nil
}

func (stubScriptsPSLayoutBackend) ApplyLayoutSpec(_ context.Context, _ ApplyLayoutInput) (WorkspaceInfo, error) {
	return WorkspaceInfo{ID: 1, Ref: "w1", Title: "main"}, nil
}

func TestScriptsPSAndLayoutHandlersDispatch(t *testing.T) {
	t.Parallel()

	var stub stubScriptsPSLayoutBackend
	r := NewRouter()
	RegisterScriptsHandlers(r, stub)
	RegisterPSHandlers(r, stub)
	RegisterLayoutHandlers(r, stub)

	raw, err := r.Dispatch(context.Background(), daemon.ActionMuxScripts, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mux.scripts: %v", err)
	}
	var scriptsResp daemon.MuxScriptsResponse
	if err := json.Unmarshal(raw, &scriptsResp); err != nil || len(scriptsResp.Scripts) != 1 || scriptsResp.Scripts[0].Name != "test" {
		t.Fatalf("unexpected scripts resp: %+v err=%v", scriptsResp, err)
	}

	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxPS, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mux.ps: %v", err)
	}
	var psResp daemon.MuxPSResponse
	if err := json.Unmarshal(raw, &psResp); err != nil || len(psResp.Workspaces) != 1 || len(psResp.Workspaces[0].Ports) != 1 || psResp.Workspaces[0].Ports[0].Port != 8080 {
		t.Fatalf("unexpected ps resp: %+v err=%v", psResp, err)
	}

	raw, err = r.Dispatch(context.Background(), daemon.ActionMuxDumpLayout, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mux.dump_layout: %v", err)
	}
	var dumpResp daemon.MuxLayoutSpec
	if err := json.Unmarshal(raw, &dumpResp); err != nil || dumpResp.Workspace != "main" {
		t.Fatalf("unexpected dump_layout resp: %+v err=%v", dumpResp, err)
	}
}
