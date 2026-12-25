package appport

import (
	"errors"
	"time"
)

// ErrDaemonShutdownRefused indicates the daemon explicitly refused a shutdown request.
var ErrDaemonShutdownRefused = errors.New("background daemon refused shutdown")

// DaemonShutdownOptions carries parameters for daemon shutdown requests.
type DaemonShutdownOptions struct {
	Force       bool
	IdleOnly    bool
	KeepSession bool
	Timeout     time.Duration
}

// DaemonShutdownRefusedError describes any non-unsaved explicit daemon shutdown refusal.
type DaemonShutdownRefusedError struct {
	Message string
}

func (e *DaemonShutdownRefusedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return ErrDaemonShutdownRefused.Error()
}

func (e *DaemonShutdownRefusedError) Unwrap() error { return ErrDaemonShutdownRefused }

// DaemonStateSnapshot holds live workspace metadata reported to the daemon server.
type DaemonStateSnapshot struct {
	AgentErrors        int
	UnreadDone         int
	Root               string
	Attached           bool
	AttachedClients    int
	OpenDocs           int
	DirtyDocs          int
	Terminals          int
	ForwardedPorts     int
	ActiveAgents       int
	PendingPermissions int
	PendingReviews     int
	WorkspaceMode      string
	ActiveLanes        int
	RunningLanes       int
	SessionProtected   bool
}
