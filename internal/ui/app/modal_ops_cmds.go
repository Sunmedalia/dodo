package app

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

type opsRunsLoadedMsg struct {
	runs []appport.RunSummary
	err  error
}

type opsTaskActionMsg struct {
	op       string
	summary  string
	treeHash string
	output   string
	showDiff bool
	err      error
}

type opsRestoreLoadedMsg struct {
	status  appport.RestoreStatus
	notice  string
	refresh bool
	err     error
}

type startupRestoreCheckedMsg struct {
	status appport.RestoreStatus
	err    error
}

type resumeEventSubMsg struct{}

type opsDiagLoadedMsg struct {
	diag appport.DiagnosticsSummary
	err  error
}

type opsScriptsLoadedMsg struct {
	scripts appport.ScriptsListResult
	ports   appport.PortsListResult
	silent  bool
	err     error
}

type opsScriptRunMsg struct {
	res appport.RunScriptResult
	err error
}

type opsInboxUnreadMsg struct {
	unread int
	err    error
}

type opsInboxSentMsg struct {
	err error
}

type opsGroupsLoadedMsg struct {
	groups []appport.GroupSummary
	err    error
}

type opsGroupCreatedMsg struct {
	grp appport.GroupSummary
	err error
}

type opsGroupPresetsLoadedMsg struct {
	presets []appport.GroupPresetInfo
	err     error
}

type opsProjectActionMsg struct {
	notice string
	err    error
}

type opsGitStatusLoadedMsg struct {
	wsID   int
	ahead  int
	behind int
	err    error
}

type shellConfigReloadedMsg struct {
	snap appport.ConfigSnapshot
	err  error
}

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

func (m *WorkbenchModel) checkStartupRestoreCmd() runtime.Cmd {
	port := m.opts.Client.Restore
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		st, err := port.RestoreReport(ctx)
		return startupRestoreCheckedMsg{status: st, err: err}
	}
}

func (m *WorkbenchModel) restoreSessionNowCmd() runtime.Cmd {
	port := m.opts.Client.Restore
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		st, err := port.RestoreSession(ctx)
		if err != nil {
			return opsRestoreLoadedMsg{status: st, err: err}
		}
		return opsRestoreLoadedMsg{status: st, notice: "Restored saved session snapshot", refresh: true}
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

func (m *WorkbenchModel) loadOpsScriptsSilentCmd() runtime.Cmd {
	port := m.opts.Client.Scripts
	if port == nil {
		return nil
	}
	wsRef := m.activeWorkspaceRef()
	return func(ctx context.Context) runtime.Msg {
		sc, err := port.ListScripts(ctx, wsRef)
		if err != nil {
			return opsScriptsLoadedMsg{silent: true, err: err}
		}
		pt, _ := port.ListPorts(ctx, wsRef)
		return opsScriptsLoadedMsg{scripts: sc, ports: pt, silent: true}
	}
}

func (m *WorkbenchModel) loadGroupPresetsCmd() runtime.Cmd {
	type groupPresetsLister interface {
		ListGroupPresets(ctx context.Context) ([]appport.GroupPresetInfo, error)
	}
	var lister groupPresetsLister
	if p, ok := m.opts.Client.Groups.(groupPresetsLister); ok && p != nil {
		lister = p
	} else if p, ok := m.opts.Client.GroupMembers.(groupPresetsLister); ok && p != nil {
		lister = p
	}
	if lister == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		presets, err := lister.ListGroupPresets(ctx)
		return opsGroupPresetsLoadedMsg{presets: presets, err: err}
	}
}

func (m *WorkbenchModel) loadActiveWorkspaceGitStatusCmd() runtime.Cmd {
	port := m.opts.Client.Git
	ws := m.store.ActiveWorkspace()
	if port == nil || ws == nil || ws.ID <= 0 {
		return nil
	}
	wsID := ws.ID
	wsRef := m.activeWorkspaceRef()
	return func(ctx context.Context) runtime.Msg {
		st, err := port.GitStatus(ctx, appport.GitTargetRequest{Workspace: wsRef, WorkspaceID: wsID})
		return opsGitStatusLoadedMsg{wsID: wsID, ahead: st.Ahead, behind: st.Behind, err: err}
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
	includeArchived := m.ops.showArchivedGroups
	return func(ctx context.Context) runtime.Msg {
		res, err := port.ListGroups(ctx, includeArchived)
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
		if t == "inbox.message" {
			if tcmd := m.handleInboxMessageEvent(msg.Event); tcmd != nil {
				cmds = append(cmds, tcmd)
			}
		}
	}
	if strings.HasPrefix(t, "group.") {
		if gcmd := m.handleGroupDomainEvent(msg); gcmd != nil {
			cmds = append(cmds, gcmd)
		}
	}
	if strings.HasPrefix(t, "task.") && m.overlay == overlayOps && m.ops.kind == opsTasks {
		cmds = append(cmds, m.loadOpsTasksSilentCmd())
	}
	if strings.HasPrefix(t, "config.") || msg.Event.NeedsResync() {
		m.invalidateLaunchToolsCache()
		cmds = append(cmds, m.loadShellConfigCmd(), m.refreshLaunchToolsCmd())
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

func (m *WorkbenchModel) openExternalURL(rawURL string) runtime.Cmd {
	cleanURL := strings.TrimSpace(rawURL)
	if cleanURL == "" || strings.HasPrefix(cleanURL, "-") || strings.ContainsAny(cleanURL, "\x00\r\n") {
		return nil
	}
	parsed, err := url.Parse(cleanURL)
	if err != nil {
		return nil
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "mailto" {
		return runtime.Batch(
			m.copyText(cleanURL),
			m.pushToast(kit.ToastWarning, "URL", "Blocked non-HTTP(S) URL; copied to clipboard"),
		)
	}
	// Inside remote SSH sessions, local desktop launchers (open/xdg-open) target
	// the remote host; copy URL to client clipboard via OSC 52 instead.
	if os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" {
		return runtime.Batch(
			m.copyText(cleanURL),
			m.pushToast(kit.ToastInfo, "URL", "Copied URL (SSH session)"),
		)
	}
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "--", cleanURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", cleanURL)
	default:
		cmd = exec.Command("xdg-open", cleanURL)
	}
	if err := cmd.Start(); err != nil {
		return runtime.Batch(
			m.copyText(cleanURL),
			m.pushToast(kit.ToastInfo, "URL", "Copied URL (open failed)"),
		)
	}
	go func() { _ = cmd.Wait() }()
	label := cleanURL
	if len(label) > 48 {
		label = label[:45] + "..."
	}
	return m.pushToast(kit.ToastInfo, "Opened URL", label)
}
