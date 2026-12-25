package app

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *WorkbenchModel) loadOpsTasksCmd() runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil {
		return func(context.Context) runtime.Msg { return opsRunsLoadedMsg{err: fmt.Errorf("tasks port unavailable")} }
	}
	return func(ctx context.Context) runtime.Msg {
		runs, err := port.ListRuns(ctx)
		return opsRunsLoadedMsg{runs: runs, err: err}
	}
}

func (m *WorkbenchModel) diffRunCmd(runID string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.DiffRun(ctx, runID)
		return opsTaskActionMsg{op: "diff", treeHash: res.TreeHash, output: res.Output, showDiff: true, err: err}
	}
}

func (m *WorkbenchModel) integrateRunCmd(runID, treeHash string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		_, err := port.IntegrateRun(ctx, runID, treeHash)
		return opsTaskActionMsg{op: "integrate", summary: "Integrated run " + runID, err: err}
	}
}

func (m *WorkbenchModel) verifyRunCmd(runID string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.VerifyRun(ctx, appport.VerifyRunRequest{RunID: runID, Confirmed: true})
		msg := "Verified run " + runID
		if res.Verification != nil && !res.Verification.Passed {
			msg = fmt.Sprintf("Verify failed (exit %d)", res.Verification.ExitCode)
		}
		return opsTaskActionMsg{op: "verify", summary: msg, err: err}
	}
}

func (m *WorkbenchModel) resolveGateCmd(gateID, choice string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || gateID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		err := port.ResolveGate(ctx, gateID, choice)
		return opsTaskActionMsg{op: "gate", summary: "Resolved gate " + gateID, err: err}
	}
}

func (m *WorkbenchModel) retryTaskCmd(runID, taskID, agent string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" || taskID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		err := port.RetryTask(ctx, runID, taskID, agent)
		return opsTaskActionMsg{op: "retry", summary: "Retried task " + taskID, err: err}
	}
}

func (m *WorkbenchModel) stopWorkerCmd(workerID string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || workerID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		err := port.StopWorker(ctx, workerID)
		return opsTaskActionMsg{op: "stop", summary: "Stopped worker " + workerID, err: err}
	}
}

func (m *WorkbenchModel) loadOpsRestoreCmd() runtime.Cmd {
	port := m.opts.Client.Restore
	if port == nil {
		return func(context.Context) runtime.Msg {
			return opsRestoreLoadedMsg{err: fmt.Errorf("restore port unavailable")}
		}
	}
	return func(ctx context.Context) runtime.Msg {
		st, err := port.RestoreReport(ctx)
		return opsRestoreLoadedMsg{status: st, err: err}
	}
}

func (m *WorkbenchModel) retryRestoreCmd() runtime.Cmd {
	port := m.opts.Client.Restore
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		st, err := port.RetryFailedRestore(ctx)
		return opsRestoreLoadedMsg{status: st, notice: "Retried failed restore items", err: err}
	}
}

func (m *WorkbenchModel) disposeSessionCmd(action string) runtime.Cmd {
	port := m.opts.Client.Restore
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.DisposeSession(ctx, action)
		if err != nil {
			return opsRestoreLoadedMsg{err: err}
		}
		st, _ := port.RestoreReport(ctx)
		return opsRestoreLoadedMsg{status: st, notice: nonEmptyStr(res.Message, "Applied "+action)}
	}
}

func (m *WorkbenchModel) loadOpsDiagnosticsCmd() runtime.Cmd {
	port := m.opts.Client.Diagnostics
	if port == nil {
		return func(context.Context) runtime.Msg {
			return opsDiagLoadedMsg{err: fmt.Errorf("diagnostics port unavailable")}
		}
	}
	return func(ctx context.Context) runtime.Msg {
		d, err := port.Diagnostics(ctx)
		return opsDiagLoadedMsg{diag: d, err: err}
	}
}

func (m *WorkbenchModel) loadOpsScriptsCmd() runtime.Cmd {
	port := m.opts.Client.Scripts
	if port == nil {
		return func(context.Context) runtime.Msg {
			return opsScriptsLoadedMsg{err: fmt.Errorf("scripts port unavailable")}
		}
	}
	wsRef := m.activeWorkspaceRef()
	return func(ctx context.Context) runtime.Msg {
		sc, err := port.ListScripts(ctx, wsRef)
		if err != nil {
			return opsScriptsLoadedMsg{err: err}
		}
		pt, _ := port.ListPorts(ctx, wsRef)
		return opsScriptsLoadedMsg{scripts: sc, ports: pt}
	}
}

func (m *WorkbenchModel) runScriptCmd(req appport.RunScriptRequest) runtime.Cmd {
	port := m.opts.Client.Scripts
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.RunScript(ctx, req)
		return opsScriptRunMsg{res: res, err: err}
	}
}

func (m *WorkbenchModel) refreshInboxUnreadCmd() runtime.Cmd {
	port := m.opts.Client.Inbox
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ListInbox(ctx, appport.InboxListRequest{AllWorkspaces: true, UnreadOnly: true, Limit: 1})
		return opsInboxUnreadMsg{unread: res.Unread, err: err}
	}
}

func (m *WorkbenchModel) sendInboxQuickCmd(req appport.InboxSendRequest) runtime.Cmd {
	port := m.opts.Client.Inbox
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		_, err := port.SendInboxMessage(ctx, req)
		return opsInboxSentMsg{err: err}
	}
}

func (m *WorkbenchModel) loadSidebarGroupsCmd() runtime.Cmd {
	port := m.opts.Client.Groups
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ListGroups(ctx, false)
		return opsGroupsLoadedMsg{groups: res.Groups, err: err}
	}
}

func (m *WorkbenchModel) createGroupQuickCmd(req appport.GroupCreateRequest) runtime.Cmd {
	port := m.opts.Client.Groups
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		g, err := port.CreateGroup(ctx, req)
		return opsGroupCreatedMsg{grp: g, err: err}
	}
}

func (m *WorkbenchModel) handleGlobalDomainEvent(msg store.EventEnvelopeMsg) runtime.Cmd {
	var cmds []runtime.Cmd
	t := msg.Event.Type
	if strings.HasPrefix(t, "inbox.") {
		cmds = append(cmds, m.refreshInboxUnreadCmd())
	}
	if strings.HasPrefix(t, "group.") {
		cmds = append(cmds, m.loadSidebarGroupsCmd())
	}
	if msg.Event.NeedsResync() ||
		strings.HasPrefix(t, "inbox.") ||
		strings.HasPrefix(t, "group.") ||
		strings.HasPrefix(t, "config.") ||
		strings.HasPrefix(t, "git.") ||
		strings.HasPrefix(t, "file.") ||
		strings.HasPrefix(t, "review.") {
		if b := m.broadcastToVisiblePanes(msg); b != nil {
			cmds = append(cmds, b)
		}
	}
	return runtime.Batch(cmds...)
}

func nonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
