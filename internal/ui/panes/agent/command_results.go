package agent

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
)

func (m *Model) handleActionMsg(msg agentActionMsg, ctx pane.Context) runtime.Cmd {
	if msg.err != nil {
		if msg.queued && m.queuedCount > 0 {
			m.queuedCount--
		}
		if (msg.op == "send_prompt" || msg.op == "queue") && m.pendingSendDraft != nil {
			if m.composer != nil && m.composer.Empty() {
				m.composer.RestoreDraft(*m.pendingSendDraft)
				if len(m.pendingSendImages) > 0 {
					m.depth.pendingImages = slices.Clone(m.pendingSendImages)
				}
			}
			m.pendingSendDraft = nil
			m.pendingSendImages = nil
		}
		if msg.op == "rewind" {
			m.depth.pendingRewindPrompt = ""
		}
		m.setNotice(fmt.Sprintf("%s failed: %v", msg.op, msg.err), kit.ToneError, ctx)
		return nil
	}

	if msg.op == "send_prompt" || msg.op == "queue" {
		m.pendingSendDraft = nil
		m.pendingSendImages = nil
	}
	if msg.op == "rewind" && m.depth.pendingRewindPrompt != "" {
		if m.composer != nil {
			m.composer.SetValue(m.depth.pendingRewindPrompt)
		}
		m.depth.pendingRewindPrompt = ""
		m.jumpToLatest()
	}

	if msg.cleared {
		m.items = nil
		clear(m.itemIndexByID)
		clear(m.expandedItems)
		clear(m.toolDiffs)
		m.cards = nil
		m.cardOffsets = nil
		m.totalRows = 0
		m.scrollOffset = 0
		m.followBottom = true
		m.selectedItem = -1
		m.selectedTarget = ""
		m.mdCache.Clear()
	}

	if msg.op == "mode" {
		if msg.res.Mode != "" {
			m.mode = msg.res.Mode
		} else if msg.mode != "" {
			m.mode = msg.mode
		}
	}
	if msg.op == "model" {
		if msg.provider != "" {
			m.providerID = msg.provider
		}
		if msg.res.Model != "" {
			m.model = msg.res.Model
		} else if msg.model != "" {
			m.model = msg.model
		}
	}
	if msg.op == "cancel" {
		m.turnActive = false
	}
	var followCmd runtime.Cmd
	if msg.op == "switch" {
		m.depth.slashFetched = false
		if m.agent != nil {
			m.resyncPending = true
			followCmd = m.fetchSnapshotCmd()
		}
	}
	if msg.op == "mcp_reconnect" {
		m.depth.slashFetched = false
		if m.depth.infoKind == infoMCP {
			followCmd = m.mcpStatusCmd()
		}
	}

	noticeText := strings.TrimSpace(msg.res.Message)
	if noticeText == "" {
		noticeText = msg.fallback
	}
	if noticeText != "" {
		tone := kit.ToneSuccess
		if msg.queued {
			tone = kit.ToneInfo
		}
		m.setNotice(noticeText, tone, ctx)
	}
	return followCmd
}

func (m *Model) handleApprovalResolvedMsg(msg approvalResolvedMsg, ctx pane.Context) runtime.Cmd {
	if m.resolvingPermID != "" && m.resolvingPermID == msg.permissionID {
		m.resolvingPermID = ""
	}
	already := msg.res.AlreadyResolved || appport.IsCode(msg.err, appport.CodeAlreadyResolved)
	if !already && msg.err != nil {
		m.setNotice(fmt.Sprintf("Approval error: %v", msg.err), kit.ToneError, ctx)
		return nil
	}

	if msg.res.Applied || already {
		kept := m.permissions[:0]
		for _, p := range m.permissions {
			if p.ID != msg.permissionID {
				kept = append(kept, p)
			}
		}
		m.permissions = kept
		delete(m.permSeenAt, msg.permissionID)
		if len(m.permissions) > 0 && m.permissions[0].ID != "" {
			if m.permSeenAt == nil {
				m.permSeenAt = make(map[string]time.Time)
			}
			if _, seen := m.permSeenAt[m.permissions[0].ID]; !seen {
				m.permSeenAt[m.permissions[0].ID] = m.nowTime()
			}
		}
		if m.permDetailOpen && (len(m.permissions) == 0 || m.permissions[0].ID != m.permDetailID) {
			m.closePermissionDetails()
		}
		label := approvalDecisionLabel(msg.decision)
		if already {
			m.setNotice("Approval already resolved", kit.ToneInfo, ctx)
		} else {
			m.setNotice("Permission: "+label, kit.ToneSuccess, ctx)
		}
		return nil
	}

	reason := msg.res.Reason
	if reason == "" {
		reason = "not applied"
	}
	m.setNotice("Permission "+reason, kit.ToneWarning, ctx)
	return nil
}

func approvalDecisionLabel(decision string) string {
	switch decision {
	case "allow_once":
		return "Allowed once"
	case "allow_always":
		return "Always allowed"
	case "reject":
		return "Rejected"
	case "cancel":
		return "Cancelled"
	default:
		return decision
	}
}
