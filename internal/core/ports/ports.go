package ports

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"dodo/internal/daemon"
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

// OSProcessInspector delegates PID liveness probing to daemon.ProcessAlive.
type OSProcessInspector struct{}

// Alive implements ProcessInspector.
func (OSProcessInspector) Alive(pid int) bool {
	return daemon.ProcessAlive(pid)
}

// ControlServer is the narrow transport port required by core.DaemonHost.
// *daemon.Server satisfies this interface directly.
type ControlServer interface {
	SetControlHandler(fn func(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error))
	SetSubscribeHandler(fn func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error)
	SetShutdownOptionsHandler(fn func(opts daemon.ShutdownOptions) error)
	UpdateState(st daemon.StateSnapshot)
	ShutdownCh() <-chan struct{}
	ReloadCh() <-chan struct{}
}
