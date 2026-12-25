package agentctrl

import (
	"time"

	"dodo/internal/acp"
)

// SetRunnerForTest installs a mock Runner and provider/model labels under a.mu
// for deterministic integration tests in sibling packages.
func (a *AgentController) SetRunnerForTest(r Runner, providerID, model string) {
	a.mu.Lock()
	a.runner = r
	if providerID != "" {
		a.providerID = providerID
	}
	if model != "" {
		a.model = model
	}
	a.mu.Unlock()
}

// SetTurnActiveForTest updates turnActive under a.mu for integration tests.
func (a *AgentController) SetTurnActiveForTest(active bool) {
	a.mu.Lock()
	a.turnActive = active
	a.mu.Unlock()
}

// SetPromptTelemetryForTest sets prompt/window telemetry fields under a.mu for integration tests.
func (a *AgentController) SetPromptTelemetryForTest(providerID, model string, lastPrompt, lastCacheRead, contextWindow int, estimated bool) {
	a.mu.Lock()
	if providerID != "" {
		a.isNative = true
		a.providerID = providerID
	}
	if model != "" {
		a.model = model
	}
	a.lastPrompt = lastPrompt
	a.lastCacheRead = lastCacheRead
	a.contextWindow = contextWindow
	a.promptEstimated = estimated
	a.mu.Unlock()
}

// SetTranscriptStateForTest updates turnActive, token counts, and transcript
// items under a.mu for integration tests.
func (a *AgentController) SetTranscriptStateForTest(turnActive bool, inTok, outTok int, items []TranscriptItem) {
	a.mu.Lock()
	a.turnActive = turnActive
	a.inputTokens = inTok
	a.outputTokens = outTok
	a.items = append([]TranscriptItem(nil), items...)
	a.markItemsDirtyLocked()
	a.mu.Unlock()
}

// SetPermissionsForTest replaces pending permissions under a.mu for integration tests.
func (a *AgentController) SetPermissionsForTest(perms []*PendingPermission) {
	a.mu.Lock()
	a.permissions = append([]*PendingPermission(nil), perms...)
	a.mu.Unlock()
}

// NewPendingPermissionForTest constructs a PendingPermission with an initialized
// response channel for cross-package integration tests.
func NewPendingPermissionForTest(id, instanceID, title string, opts []acp.PermissionOption) *PendingPermission {
	return &PendingPermission{
		ID:         id,
		InstanceID: instanceID,
		Title:      title,
		Options:    opts,
		respCh:     make(chan acp.RequestPermissionResult, 1),
	}
}

// AppendItemForTest appends a single TranscriptItem under a.mu for integration tests.
func (a *AgentController) AppendItemForTest(it TranscriptItem) {
	a.mu.Lock()
	a.appendItemLocked(it)
	a.mu.Unlock()
}

// SetLiveTurnStateForTest updates turnActive, state, turnStartedAt, items, and permissions
// under a.mu for live-activity integration tests.
func (a *AgentController) SetLiveTurnStateForTest(turnActive bool, state string, startedAt time.Time, items []TranscriptItem, perms []*PendingPermission) {
	a.mu.Lock()
	a.turnActive = turnActive
	a.state = state
	a.turnStartedAt = startedAt
	a.items = append([]TranscriptItem(nil), items...)
	a.permissions = append([]*PendingPermission(nil), perms...)
	a.markItemsDirtyLocked()
	a.mu.Unlock()
}

// SetStateForTest updates the controller state string under a.mu for race tests.
func (a *AgentController) SetStateForTest(state string) {
	a.mu.Lock()
	a.state = state
	a.mu.Unlock()
}
