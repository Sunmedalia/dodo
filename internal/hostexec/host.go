package hostexec

import (
	"context"
	"time"

	"dodo/internal/cmdguard"
	"dodo/internal/workspace"
)

// CommandRequest describes a workspace-scoped shell/command execution.
type CommandRequest struct {
	Program                string // When set, launch this executable directly without a shell.
	Args                   []string
	Command                string
	CWD                    string
	Timeout                time.Duration
	Sandbox                bool
	SandboxExtraWriteRoots []string // explicit external write targets when Sandbox is true
	AllowOutsideWorkspace  bool     // external target in bypass mode
	OutputCap              int
	SpillDir               string // optional: stream full raw output here when output exceeds OutputCap
}

// CommandResult captures bounded execution results from RunHostCommand.
type CommandResult struct {
	Output         string
	ExitCode       int
	Signal         string
	TimedOut       bool
	Truncated      bool
	TotalBytes     int64
	OmittedBytes   int64
	SpillPath      string
	SpillTruncated bool
	SandboxWarning string
	Duration       time.Duration
}

// HostEnv describes the workspace command execution host.
type HostEnv interface {
	WorkspaceRoot() string
	IsRemote() bool
	TargetOS() string
	ReadOnly() bool
	Backend() workspace.Backend
	PathGuard() cmdguard.PathGuard
	RunHostCommand(ctx context.Context, req CommandRequest, onOutput func([]byte)) (CommandResult, error)
}
