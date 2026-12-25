package ports

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"time"

	"dodo/internal/appport"
)

// Clock abstracts wall-clock time for deterministic domain logic and tests.
type Clock interface {
	Now() time.Time
}

// RealClock returns the current system wall-clock time.
type RealClock struct{}

// Now implements Clock.
func (RealClock) Now() time.Time { return time.Now() }

// CommandRunner abstracts subprocess execution so core services avoid raw os/exec coupling.
type CommandRunner interface {
	LookPath(name string) (string, error)
	Output(ctx context.Context, dir, name string, args ...string) ([]byte, error)
	CombinedOutput(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// ExecCommandRunner executes commands via the host OS using os/exec.
type ExecCommandRunner struct{}

// LookPath implements CommandRunner.
func (ExecCommandRunner) LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

// Output implements CommandRunner.
func (ExecCommandRunner) Output(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	return cmd.Output()
}

// CombinedOutput implements CommandRunner.
func (ExecCommandRunner) CombinedOutput(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	return cmd.CombinedOutput()
}

// ProcessInspector abstracts OS PID liveness checks for daemon/group recovery.
type ProcessInspector interface {
	Alive(pid int) bool
}

// OSProcessInspector probes OS PID liveness directly via platform syscalls.
type OSProcessInspector struct{}

// Alive implements ProcessInspector.
func (OSProcessInspector) Alive(pid int) bool {
	return processAlive(pid)
}

// ControlServer is the narrow transport port required by core.DaemonHost.
// *daemon.Server satisfies this interface directly via appport type aliases.
type ControlServer interface {
	SetControlHandler(fn func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error))
	SetSubscribeHandler(fn func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error)
	SetShutdownOptionsHandler(fn func(opts appport.DaemonShutdownOptions) error)
	UpdateState(st appport.DaemonStateSnapshot)
	ShutdownCh() <-chan struct{}
	ReloadCh() <-chan struct{}
}

// ShutdownRequest carries transport-free daemon shutdown flags for DaemonHost.
type ShutdownRequest struct {
	IdleOnly    bool
	Force       bool
	KeepSession bool
}

// ShutdownRefusedError reports that an idle-only shutdown was refused because
// clients, terminals, or agents are still active.
type ShutdownRefusedError struct {
	Message string
}

func (e *ShutdownRefusedError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// DaemonState carries transport-free live counters published to ControlServer.
type DaemonState struct {
	AgentErrors        int
	UnreadDone         int
	Root               string
	Attached           bool
	AttachedClients    int
	Terminals          int
	ActiveAgents       int
	PendingPermissions int
	PendingReviews     int
	WorkspaceMode      string
	ActiveLanes        int
	RunningLanes       int
	SessionProtected   bool
}

// SetShutdownHandler binds a transport-free shutdown callback onto srv,
// translating appport.DaemonShutdownOptions and DaemonShutdownRefusedError at the boundary.
func SetShutdownHandler(srv ControlServer, fn func(ShutdownRequest) error) {
	if srv == nil || fn == nil {
		return
	}
	srv.SetShutdownOptionsHandler(func(opts appport.DaemonShutdownOptions) error {
		err := fn(ShutdownRequest{
			IdleOnly:    opts.IdleOnly,
			Force:       opts.Force,
			KeepSession: opts.KeepSession,
		})
		var refused *ShutdownRefusedError
		if errors.As(err, &refused) && refused != nil {
			return &appport.DaemonShutdownRefusedError{Message: refused.Message}
		}
		return err
	})
}

// UpdateControlState pushes a transport-free DaemonState snapshot onto srv.
func UpdateControlState(srv ControlServer, st DaemonState) {
	if srv == nil {
		return
	}
	srv.UpdateState(appport.DaemonStateSnapshot{
		AgentErrors:        st.AgentErrors,
		UnreadDone:         st.UnreadDone,
		Root:               st.Root,
		Attached:           st.Attached,
		AttachedClients:    st.AttachedClients,
		Terminals:          st.Terminals,
		ActiveAgents:       st.ActiveAgents,
		PendingPermissions: st.PendingPermissions,
		PendingReviews:     st.PendingReviews,
		WorkspaceMode:      st.WorkspaceMode,
		ActiveLanes:        st.ActiveLanes,
		RunningLanes:       st.RunningLanes,
		SessionProtected:   st.SessionProtected,
	})
}
