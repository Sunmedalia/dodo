package core

import (
	"fmt"
	"strings"

	"dodo/internal/core/muxrpc"
	"dodo/internal/inbox"
	"dodo/internal/review"
	"dodo/internal/terminal"
)

// CapturePaneDomain captures screen text, transcript, diff, or pane metadata in transport-free form.
func (mx *muxService) CapturePaneDomain(req muxrpc.CaptureRequest) (muxrpc.CaptureResult, error) {
	m := mx.m
	req.Target = mx.preResolveAgentPredicate(req.Target)
	m.termDrain.FlushTarget(req.Target)
	m.mu.RLock()
	ws, p, err := mx.resolveTargetLocked(req.Target)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.CaptureResult{}, err
	}
	info, metaSnap := mx.paneInfoLocked(ws, p)
	var extUpdatedMs int64
	if ext := p.ExternalAgentStatus(); ext != nil && !ext.UpdatedAt.IsZero() {
		extUpdatedMs = ext.UpdatedAt.UnixMilli()
	}

	// Fast unchanged path via SinceSeq before doing any screen/transcript rendering.
	if req.SinceSeq > 0 && info.FeedSeq > 0 && info.FeedSeq == req.SinceSeq {
		m.mu.RUnlock()
		return muxrpc.CaptureResult{
			DaemonID:               m.daemonID,
			WorkspaceRef:           info.WorkspaceRef,
			TabRef:                 info.TabRef,
			PaneRef:                info.Ref,
			PaneUID:                info.UID,
			WorkspaceID:            info.WorkspaceID,
			WorkspaceTitle:         info.WorkspaceTitle,
			TabID:                  info.TabID,
			PaneID:                 info.PaneID,
			Kind:                   info.Kind,
			Focused:                info.Focused,
			Width:                  info.Width,
			Height:                 info.Height,
			AltScreen:              info.AltScreen,
			CWD:                    info.CWD,
			Title:                  info.Title,
			Idle:                   info.Idle,
			Exited:                 info.Exited,
			ExitCode:               info.ExitCode,
			FeedSeq:                info.FeedSeq,
			ShellState:             info.ShellState,
			LastExitCode:           info.LastExitCode,
			AgentID:                info.AgentID,
			AgentState:             info.AgentState,
			AgentTurnActive:        info.AgentTurnActive,
			PendingPermissions:     info.PendingPermissions,
			Blocked:                info.Blocked,
			BlockSource:            info.BlockSource,
			BlockKind:              info.BlockKind,
			BlockSummary:           info.BlockSummary,
			ExternalAgent:          info.ExternalAgent,
			ExternalAgentState:     info.ExternalAgentState,
			ExternalAgentUpdatedMs: extUpdatedMs,
			State:                  info.State,
			Changed:                false,
		}, nil
	}

	var text string
	var cursor *muxrpc.CursorInfo
	var scrollbackLen int
	var altScreen, bracketedPaste bool
	var feedSeq, cmdSeq uint64
	var shellState string
	var lastExitCode *int
	var agentCap *muxrpc.AgentCapture
	detStatus := p.DetectedAgentStatus()
	shellIdle := paneShellIdle(p)

	captureInbox := false
	captureGroup := false
	captureGroupID := ""
	switch p.Kind {
	case PaneTerminal:
		if t := p.ActiveTerminal(); t != nil {
			t.VTMu.Lock()
			if t.Session != nil {
				cap := t.Session.CaptureScreen(terminal.CaptureOptions{
					ScrollbackLines: req.ScrollbackLines,
					ANSI:            req.ANSI,
					Raw:             req.Raw,
					JoinWrapped:     req.JoinWrapped,
					LastCommand:     req.LastCommand,
				})
				text = cap.Text
				cursor = &muxrpc.CursorInfo{X: cap.CursorX, Y: cap.CursorY, Visible: cap.CursorVisible}
				scrollbackLen = cap.ScrollbackLen
				altScreen = cap.AltScreen
				bracketedPaste = cap.BracketedPaste
				feedSeq = cap.FeedSeq
				shellState = cap.ShellState
				cmdSeq = cap.CmdSeq
				lastExitCode = cap.LastExitCode
				info.Width = cap.Width
				info.Height = cap.Height
				if cap.CWD != "" {
					info.CWD = cap.CWD
				}
			}
			t.VTMu.Unlock()
		}
	case PaneAgent:
		if p.Agent != nil {
			text = p.Agent.RenderPlainText()
			feedSeq = p.Agent.Revision()
			agentCap = buildAgentCapture(ws.ID, p.ID, p.Agent.Snapshot())
		}
	case PaneDiff:
		files := ws.Review.Files()
		text = renderDiffCapture(files, req.Full)
	case PaneFiles:
		fc := p.Files
		if fc == nil {
			fc = ws.Files
		}
		snap := fc.Snapshot()
		text = strings.Join(snap.Lines, "\n")
	case PaneConfig:
		text = "Native Agent Settings"
	case PaneInbox:
		captureInbox = true
	case PaneGroup:
		captureGroup = true
		captureGroupID = p.GroupID
	}
	m.mu.RUnlock()

	if captureInbox {
		text = mx.renderInboxCapture()
	}
	if captureGroup {
		text = mx.renderGroupCapture(captureGroupID)
	}

	var fg string
	var detAgent *muxrpc.AgentBadge
	inspectedLive := false
	if metaSnap != nil {
		insp := terminal.InspectSnapshot(*metaSnap)
		applyExternalAgentStaleness(&info, shellIdle, insp, detStatus)
		fg = insp.Foreground
		if insp.ShellPID > 0 || insp.ForegroundPGID > 0 || insp.Agent != "" {
			inspectedLive = true
		}
		if insp.Agent != "" {
			detAgent = detectedAgentBadge(insp.Agent, insp.AgentName, detStatus)
		}
	}
	if !inspectedLive && detAgent == nil && detStatus != nil && detStatus.Agent != "" {
		detAgent = detectedAgentBadge(detStatus.Agent, detStatus.AgentName, detStatus)
		if fg == "" {
			fg = detStatus.Foreground
		}
	}
	if inspectedLive || detAgent != nil || info.ExternalAgentStale {
		info.Foreground = fg
		info.DetectedAgent = detAgent
		info.State = computeUnifiedPaneState(info)
	}

	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	} else {
		lines = []string{}
	}
	if req.LastLines > 0 && len(lines) > req.LastLines {
		lines = lines[len(lines)-req.LastLines:]
		text = strings.Join(lines, "\n")
	}
	hash := terminal.HashScreenText(text)
	changed := req.SinceHash == "" || req.SinceHash != hash
	if !changed {
		text = ""
		lines = nil
	}
	return muxrpc.CaptureResult{
		DaemonID:               m.daemonID,
		WorkspaceRef:           info.WorkspaceRef,
		TabRef:                 info.TabRef,
		PaneRef:                info.Ref,
		PaneUID:                info.UID,
		WorkspaceID:            info.WorkspaceID,
		WorkspaceTitle:         info.WorkspaceTitle,
		TabID:                  info.TabID,
		PaneID:                 info.PaneID,
		Kind:                   info.Kind,
		Focused:                info.Focused,
		Width:                  info.Width,
		Height:                 info.Height,
		Cursor:                 cursor,
		AltScreen:              altScreen,
		BracketedPaste:         bracketedPaste,
		CWD:                    info.CWD,
		Title:                  info.Title,
		Foreground:             fg,
		DetectedAgent:          detAgent,
		Idle:                   info.Idle,
		Exited:                 info.Exited,
		ExitCode:               info.ExitCode,
		ScrollbackLen:          scrollbackLen,
		FeedSeq:                feedSeq,
		ShellState:             shellState,
		CmdSeq:                 cmdSeq,
		LastExitCode:           lastExitCode,
		AgentID:                info.AgentID,
		AgentState:             info.AgentState,
		AgentTurnActive:        info.AgentTurnActive,
		PendingPermissions:     info.PendingPermissions,
		Blocked:                info.Blocked,
		BlockSource:            info.BlockSource,
		BlockKind:              info.BlockKind,
		BlockSummary:           info.BlockSummary,
		ExternalAgent:          info.ExternalAgent,
		ExternalAgentState:     info.ExternalAgentState,
		ExternalAgentUpdatedMs: extUpdatedMs,
		State:                  info.State,
		Agent:                  agentCap,
		Hash:                   hash,
		Changed:                changed,
		Text:                   text,
		Lines:                  lines,
	}, nil
}

func (mx *muxService) renderInboxCapture() string {
	m := mx.m
	msgs := m.ListInbox(inbox.Filter{Limit: 50})
	if len(msgs) == 0 {
		return "Agent Inbox (empty)"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Agent Inbox (%d messages, %d unread)\n", len(msgs), m.UnreadInboxCount("human", 0))
	for i := len(msgs) - 1; i >= 0; i-- {
		msg := msgs[i]
		mark := " "
		if !msg.IsReadBy("human") {
			mark = "*"
		}
		fmt.Fprintf(&sb, "%s %s [%s] (%s) %s\n", mark, msg.DisplayID(), msg.From, msg.Kind, msg.Summary())
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (mx *muxService) renderGroupCapture(groupID string) string {
	m := mx.m
	eng, _, gerr := m.Groups().groupEngine()
	if gerr != nil {
		return ""
	}
	g, err := eng.Store().EnsureDefaultGroup(0)
	if strings.TrimSpace(groupID) != "" {
		if g2, e2 := eng.Store().GetGroup(groupID); e2 == nil {
			g, err = g2, nil
		}
	}
	if err != nil {
		return ""
	}
	members, _ := eng.Store().ListMembers(g.ID)
	msgs, _ := eng.Store().ListMessages(g.ID, 0, 30)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Group #%s (%d members, %d messages)\n", g.Name, len(members), len(msgs))
	for _, msg := range msgs {
		fmt.Fprintf(&sb, "%s [@%s] %s\n", msg.Code, msg.SenderAlias, msg.Body)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func buildAgentCapture(wsID, paneID int, snap AgentSnapshot) *muxrpc.AgentCapture {
	ac := &muxrpc.AgentCapture{
		AgentID:      snap.AgentID,
		AgentName:    snap.AgentName,
		ProviderID:   snap.ProviderID,
		Model:        snap.Model,
		Mode:         snap.Mode,
		State:        snap.State,
		TurnActive:   snap.TurnActive,
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		CostUSD:      snap.CostUSD,
		Verification: snap.Verification,
		LastError:    snap.LastError,
		Queued:       append([]string(nil), snap.Queued...),
	}
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemAssistant:
			if strings.TrimSpace(it.Text) != "" {
				ac.LastAssistantText = it.Text
			}
		case ItemToolCall:
			ac.ToolCalls = append(ac.ToolCalls, muxrpc.AgentToolCallInfo{
				ID:         it.ID,
				Name:       it.ToolName,
				Title:      it.Title,
				Status:     it.ToolStatus,
				DurationMs: it.DurationMs,
			})
		}
	}
	for _, perm := range snap.Permissions {
		ac.Permissions = append(ac.Permissions, permissionToAppPort(wsID, paneID, perm))
	}
	return ac
}

func renderDiffCapture(files []*review.File, full bool) string {
	var b strings.Builder
	for _, f := range files {
		if !full {
			fmt.Fprintf(&b, "%s (+%d -%d)\n", f.RelPath, f.Added, f.Removed)
			continue
		}
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", f.RelPath, f.RelPath)
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.DisplayOldLo+1, max(0, h.DisplayOldHi-h.DisplayOldLo), h.DisplayNewLo+1, max(0, h.DisplayNewHi-h.DisplayNewLo))
			for _, row := range h.Rows {
				switch {
				case row.Removed && row.Added:
					fmt.Fprintf(&b, "-%s\n+%s\n", row.OldLine, row.NewLine)
				case row.Removed:
					fmt.Fprintf(&b, "-%s\n", row.OldLine)
				case row.Added:
					fmt.Fprintf(&b, "+%s\n", row.NewLine)
				default:
					fmt.Fprintf(&b, " %s\n", row.NewLine)
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
