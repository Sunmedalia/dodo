package store

import (
	"time"

	"dodo/internal/appport"
)

// ConnState describes the live connection lifecycle between the UI client and the daemon.
type ConnState string

const (
	ConnDisconnected ConnState = "disconnected"
	ConnConnecting   ConnState = "connecting"
	ConnConnected    ConnState = "connected"
	ConnReconnecting ConnState = "reconnecting"
)

// String returns the canonical string representation of ConnState.
func (s ConnState) String() string {
	if s == "" {
		return string(ConnDisconnected)
	}
	return string(s)
}

// WorkspaceSnapshotMsg carries the result of an asynchronous workspace snapshot fetch.
type WorkspaceSnapshotMsg struct {
	Snapshot appport.WorkspaceSnapshot
	Seq      uint64
	Err      error
}

// EventEnvelopeMsg delivers an ordered server event from the daemon event stream.
type EventEnvelopeMsg struct {
	Event appport.EventEnvelope
}

// TerminalFrameMsg delivers a 60fps coalesced viewport frame for a visible terminal pane.
type TerminalFrameMsg struct {
	PaneUID string
	Frame   appport.TerminalFrame
}

// AgentStreamMsg delivers an initial snapshot or incremental delta for a visible agent pane.
type AgentStreamMsg struct {
	PaneUID string
	Event   appport.AgentStreamEvent
}

// ReconnectStateMsg reports connection and exponential-backoff state transitions.
type ReconnectStateMsg struct {
	State       ConnState
	Attempt     int
	NextRetryIn time.Duration
	Err         error
}

// ActionResultMsg reports the outcome of an asynchronous workspace, tab, pane, or surface command.
type ActionResultMsg struct {
	Action string
	Notice string
	Err    error

	// Optional structured result metadata populated by commands that create or toggle targets.
	WorkspaceID int
	TabID       int
	PaneUID     string
	Zoomed      *bool
	SyncInput   *bool
	Popup       *appport.PopupResult
}

// StreamClosedMsg signals that a keyed background subscription terminated.
type StreamClosedMsg struct {
	Key string
	Err error
}
