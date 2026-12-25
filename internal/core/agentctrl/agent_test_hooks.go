package agentctrl

import (
	"time"

	"dodo/internal/acp"
)

// agentTestHooks exposes deterministic state-seeding helpers promoted onto
// AgentController for cross-package integration tests while keeping test-only
// mutation logic out of the core controller type.
type agentTestHooks struct {
	ctrl *AgentController
}

func (h *agentTestHooks) init(ctrl *AgentController) {
	h.ctrl = ctrl
}

// SetRunnerForTest installs a mock Runner and provider/model labels under a.mu
// for deterministic integration tests in sibling packages.
func (h *agentTestHooks) SetRunnerForTest(r Runner, providerID, model string) {
	a := h.ctrl
	a.mu.Lock()
	a.runner = r
	if providerID != "" {
		a.sessionConfig.providerID = providerID
	}
	if model != "" {
		a.sessionConfig.model = model
	}
	a.mu.Unlock()
}

// SetTurnActiveForTest updates turnActive under a.mu for integration tests.
func (h *agentTestHooks) SetTurnActiveForTest(active bool) {
	a := h.ctrl
	a.mu.Lock()
	a.turnTracker.turnActive = active
	a.mu.Unlock()
}

// SetPromptTelemetryForTest sets prompt/window telemetry fields under a.mu for integration tests.
func (h *agentTestHooks) SetPromptTelemetryForTest(providerID, model string, lastPrompt, lastCacheRead, contextWindow int, estimated bool) {
	a := h.ctrl
	a.mu.Lock()
	if providerID != "" {
		a.sessionConfig.isNative = true
		a.sessionConfig.providerID = providerID
	}
	if model != "" {
		a.sessionConfig.model = model
	}
	a.turnTracker.lastPrompt = lastPrompt
	a.turnTracker.lastCacheRead = lastCacheRead
	a.turnTracker.contextWindow = contextWindow
	a.turnTracker.promptEstimated = estimated
	a.mu.Unlock()
}

// SetTranscriptStateForTest updates turnActive, token counts, and transcript
// items under a.mu for integration tests.
func (h *agentTestHooks) SetTranscriptStateForTest(turnActive bool, inTok, outTok int, items []TranscriptItem) {
	a := h.ctrl
	a.mu.Lock()
	a.turnTracker.turnActive = turnActive
	a.turnTracker.inputTokens = inTok
	a.turnTracker.outputTokens = outTok
	a.transcriptStore.replaceItemsLocked(items)
	a.mu.Unlock()
}

// SetPermissionsForTest replaces pending permissions under a.mu for integration tests.
func (h *agentTestHooks) SetPermissionsForTest(perms []*PendingPermission) {
	a := h.ctrl
	a.mu.Lock()
	a.permissionBroker.replaceForTestLocked(perms)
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
func (h *agentTestHooks) AppendItemForTest(it TranscriptItem) {
	a := h.ctrl
	a.mu.Lock()
	a.transcriptStore.appendItemLocked(it)
	a.mu.Unlock()
}

// SetLiveTurnStateForTest updates turnActive, state, turnStartedAt, items, and permissions
// under a.mu for live-activity integration tests.
func (h *agentTestHooks) SetLiveTurnStateForTest(turnActive bool, state string, startedAt time.Time, items []TranscriptItem, perms []*PendingPermission) {
	a := h.ctrl
	a.mu.Lock()
	a.turnTracker.turnActive = turnActive
	a.turnTracker.state = state
	a.turnTracker.turnStartedAt = startedAt
	a.transcriptStore.replaceItemsLocked(items)
	a.permissionBroker.replaceForTestLocked(perms)
	a.mu.Unlock()
}

// SetStateForTest updates the controller state string under a.mu for race tests.
func (h *agentTestHooks) SetStateForTest(state string) {
	a := h.ctrl
	a.mu.Lock()
	a.turnTracker.state = state
	a.mu.Unlock()
}
