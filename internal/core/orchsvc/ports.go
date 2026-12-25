// Package orchsvc implements the workflow orchestration application service
// behind narrow host and worker-launcher ports, completely decoupled from
// WorkspaceManager, terminal PTYs, and daemon transport types.
package orchsvc

import (
	"context"

	"dodo/internal/core/events"
	o "dodo/internal/orchestration"
)

// Re-export core orchestration domain types so callers in internal/core can
// wire OrchestrationService without importing dodo/internal/orchestration.
type (
	Engine             = o.Engine
	Request            = o.Request
	Response           = o.Response
	Run                = o.Run
	Task               = o.Task
	Dispatch           = o.Dispatch
	Location           = o.Location
	VerificationRecord = o.VerificationRecord
)

// WorkerLaunchRequest carries plain orchestration launch parameters across the
// WorkerLauncherPort boundary.
type WorkerLaunchRequest struct {
	Agent        string
	Title        string
	Prompt       string
	Coordinator  string
	WorktreeMode string
	WorktreeName string
	ExtraEnv     []string
}

// WorkerLocation describes the resolved workspace and pane binding for a
// launched worker.
type WorkerLocation struct {
	Workspace string
	Pane      string
	Root      string
	Branch    string
	Base      string
	Session   string
	Delivery  string
}

// HostPort provides the narrow workbench lifecycle, policy, and notification
// callbacks required by Service without coupling orchsvc to WorkspaceManager.
type HostPort interface {
	Root() string
	InboxPath() string
	IsClosed() bool
	IsRootTrusted(root string) bool
	NewBackgroundContext() (ctx context.Context, cancel context.CancelFunc, ok bool)
	SpawnBG(fn func(context.Context))
	PublishEvent(ev events.Event)
	EmitChange()
	SignalGroupFeedback()
	ServeGroupFeedback(ctx context.Context, eng *Engine)
	MarkRunTargetDeliveriesCompleted(runID, caller string)
}

// WorkerLauncherPort abstracts launching, inspecting, stopping, waking, and
// creating integration worktrees for worker panes using plain orchsvc DTOs.
type WorkerLauncherPort interface {
	LaunchWorker(ctx context.Context, req WorkerLaunchRequest, bind func(WorkerLocation) error) (WorkerLocation, error)
	InspectWorker(paneUID string) (alive, permission bool, session string)
	StopWorker(paneUID string)
	WakeWorker(ctx context.Context, paneUID, msg string) bool
	ForgetWorkerSession(paneUID string)
	CreateIntegrationWorktree(ctx context.Context, name, baseRef string) (root string, err error)
}
