package ports

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/appport"
)

// Compile-time port conformance assertions.
var (
	_ Clock            = RealClock{}
	_ CommandRunner    = ExecCommandRunner{}
	_ ProcessInspector = OSProcessInspector{}
	_ ControlServer    = (*fakeControlServer)(nil)
)

func TestRealClockAndOSProcessInspector(t *testing.T) {
	t.Parallel()
	if (RealClock{}).Now().IsZero() {
		t.Fatal("RealClock returned zero time")
	}
	insp := OSProcessInspector{}
	if !insp.Alive(os.Getpid()) {
		t.Fatal("OSProcessInspector reported current PID as dead")
	}
	if insp.Alive(0) {
		t.Fatal("OSProcessInspector reported PID 0 as alive")
	}
	if insp.Alive(-1) {
		t.Fatal("OSProcessInspector reported invalid PID -1 as alive")
	}
}

func TestExecCommandRunner(t *testing.T) {
	t.Parallel()
	runner := ExecCommandRunner{}
	bin := "echo"
	if runtime.GOOS == "windows" {
		bin = "cmd"
	}
	if _, err := runner.LookPath(bin); err != nil {
		t.Fatalf("LookPath(%q): %v", bin, err)
	}
	var out []byte
	var err error
	if runtime.GOOS == "windows" {
		out, err = runner.Output(context.Background(), t.TempDir(), "cmd", "/c", "echo ok")
	} else {
		out, err = runner.Output(context.Background(), t.TempDir(), "echo", "ok")
	}
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "ok" {
		t.Fatalf("Output = %q, want ok", got)
	}
}

type fakeControlServer struct {
	shutdownFn func(appport.DaemonShutdownOptions) error
	lastState  appport.DaemonStateSnapshot
}

func (f *fakeControlServer) SetControlHandler(func(context.Context, string, json.RawMessage) (json.RawMessage, error)) {
}
func (f *fakeControlServer) SetSubscribeHandler(func(context.Context, json.RawMessage, func(json.RawMessage) error) error) {
}
func (f *fakeControlServer) SetShutdownOptionsHandler(fn func(appport.DaemonShutdownOptions) error) {
	f.shutdownFn = fn
}
func (f *fakeControlServer) UpdateState(st appport.DaemonStateSnapshot) { f.lastState = st }
func (f *fakeControlServer) ShutdownCh() <-chan struct{}                { return nil }
func (f *fakeControlServer) ReloadCh() <-chan struct{}                  { return nil }

func TestControlServerAdapters(t *testing.T) {
	t.Parallel()
	srv := &fakeControlServer{}
	var gotReq ShutdownRequest
	SetShutdownHandler(srv, func(req ShutdownRequest) error {
		gotReq = req
		if req.IdleOnly {
			return &ShutdownRefusedError{Message: "busy"}
		}
		return nil
	})
	err := srv.shutdownFn(appport.DaemonShutdownOptions{IdleOnly: true, KeepSession: true})
	var refused *appport.DaemonShutdownRefusedError
	if !errors.As(err, &refused) || refused.Message != "busy" {
		t.Fatalf("expected appport.DaemonShutdownRefusedError(busy), got %v", err)
	}
	if !errors.Is(err, appport.ErrDaemonShutdownRefused) {
		t.Fatalf("expected error to unwrap to appport.ErrDaemonShutdownRefused, got %v", err)
	}
	if !gotReq.IdleOnly || !gotReq.KeepSession || gotReq.Force {
		t.Fatalf("unexpected ShutdownRequest: %+v", gotReq)
	}
	UpdateControlState(srv, DaemonState{
		AgentErrors:        1,
		UnreadDone:         2,
		Root:               "/repo",
		Attached:           true,
		AttachedClients:    2,
		Terminals:          3,
		ActiveAgents:       4,
		PendingPermissions: 5,
		PendingReviews:     6,
		WorkspaceMode:      "ade",
		ActiveLanes:        7,
		RunningLanes:       8,
		SessionProtected:   true,
	})
	if srv.lastState.Root != "/repo" || !srv.lastState.Attached || srv.lastState.AttachedClients != 2 ||
		srv.lastState.Terminals != 3 || srv.lastState.RunningLanes != 8 || !srv.lastState.SessionProtected {
		t.Fatalf("unexpected StateSnapshot: %+v", srv.lastState)
	}
}
