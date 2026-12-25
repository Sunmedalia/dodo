package core

import (
	"dodo/internal/core/inboxsvc"
	"dodo/internal/core/muxrpc"
)

// Re-export InboxService, ports, and delivery tracking types from
// internal/core/inboxsvc so all internal/core and external callers remain
// 100% source-compatible.
type (
	InboxStore                 = inboxsvc.InboxStore
	InboxPaneInfo              = inboxsvc.InboxPaneInfo
	InboxPaneLocator           = inboxsvc.InboxPaneLocator
	InboxOrchestrationResolver = inboxsvc.InboxOrchestrationResolver
	InboxServiceOptions        = inboxsvc.InboxServiceOptions
	InboxService               = inboxsvc.InboxService
	InboxDeliveryState         = inboxsvc.InboxDeliveryState
	InboxDeliveryRecord        = inboxsvc.InboxDeliveryRecord
)

const (
	DeliveryStored         = inboxsvc.DeliveryStored
	DeliveryScheduled      = inboxsvc.DeliveryScheduled
	DeliveryScheduleFailed = inboxsvc.DeliveryScheduleFailed
	DeliveryAcked          = inboxsvc.DeliveryAcked
	DeliveryCompleted      = inboxsvc.DeliveryCompleted
)

var _ muxrpc.InboxBackend = (*InboxService)(nil)

// NewInboxService constructs an InboxService backed by injected ports.
func NewInboxService(opts InboxServiceOptions) *InboxService {
	return inboxsvc.NewInboxService(opts)
}
