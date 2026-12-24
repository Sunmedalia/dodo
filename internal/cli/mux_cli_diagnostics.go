package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func muxCmdDiagnostics(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux diagnostics", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := env.appClient(rd.SocketPath).Diagnostics.Diagnostics(ctx)
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	printMuxDiagnostics(env.Stdout, resp)
	return 0, nil
}

func printMuxDiagnostics(w io.Writer, d appport.DiagnosticsSummary) {
	if w == nil {
		return
	}
	ver := strings.TrimSpace(d.Version)
	if ver == "" {
		ver = "unknown"
	}
	if d.BuildID != "" {
		ver += " (" + d.BuildID + ")"
	}
	fmt.Fprintf(w, "Dodo Runtime Diagnostics\n")
	fmt.Fprintf(w, "  project:    %s\n", d.ProjectName)
	fmt.Fprintf(w, "  version:    %s\n", ver)
	if d.DaemonID != "" {
		fmt.Fprintf(w, "  daemon:     %s\n", d.DaemonID)
	}
	fmt.Fprintf(w, "  workspaces: %d\n", d.Workspaces)
	fmt.Fprintf(w, "Session:\n")
	if d.Session.SnapshotPath != "" {
		fmt.Fprintf(w, "  snapshot:   %s\n", d.Session.SnapshotPath)
	}
	if !d.Session.LastSaveAt.IsZero() {
		fmt.Fprintf(w, "  last save:  %s\n", d.Session.LastSaveAt.Format(time.RFC3339))
	}
	if d.Session.LastSaveError != "" {
		fmt.Fprintf(w, "  save error: %s\n", d.Session.LastSaveError)
	}
	if d.Session.LastExitError != "" {
		fmt.Fprintf(w, "  exit error: [%s] %s\n", d.Session.LastExitOperation, d.Session.LastExitError)
	}
	fmt.Fprintf(w, "  auto-save paused: %v (disposal options: %d)\n", d.Session.PauseAutoSave, d.Session.DisposalOptionsCount)
	fmt.Fprintf(w, "  restore:    succeeded=%d skipped=%d failed=%d needs_verify_workers=%d\n",
		d.Session.RestoreSucceeded, d.Session.RestoreSkipped, d.Session.RestoreFailed, d.Session.NeedsVerifyWorkers)
	fmt.Fprintf(w, "Events:\n")
	fmt.Fprintf(w, "  seq=%d seq_gaps=%d daemon_changes=%d\n",
		d.Events.CurrentSeq, d.Events.SeqGapCount, d.Events.DaemonChangeCount)
	fmt.Fprintf(w, "Inbox:\n")
	fmt.Fprintf(w, "  total=%d unread=%d pending_schedule_retries=%d\n",
		d.Inbox.TotalMessages, d.Inbox.UnreadCount, len(d.Inbox.PendingScheduleRetries))
	if len(d.Inbox.PendingScheduleRetries) > 0 {
		fmt.Fprintf(w, "  retry ids:  %s\n", strings.Join(d.Inbox.PendingScheduleRetries, ", "))
	}
	fmt.Fprintf(w, "Orchestration:\n")
	fmt.Fprintf(w, "  active_runs=%d pending_notices=%v paused_integrations=%d blocked_tasks=%d\n",
		d.Orchestration.ActiveRuns, d.Orchestration.PendingNotices, len(d.Orchestration.PausedIntegrations), len(d.Orchestration.BlockedTasks))
	if d.Orchestration.ReadError != "" {
		fmt.Fprintf(w, "  read error: %s\n", d.Orchestration.ReadError)
	}
	for _, bt := range d.Orchestration.BlockedTasks {
		line := fmt.Sprintf("  blocked: %s/%s [%s]", bt.RunID, bt.TaskID, bt.Status)
		if bt.Agent != "" {
			line += " agent=" + bt.Agent
		}
		if bt.OpenGateID != "" {
			line += " gate=" + bt.OpenGateID
		}
		fmt.Fprintln(w, line)
	}
}

func appendLiveDoctorDiagnostics(w io.Writer, cfgPath, wsRoot string, env muxCLIEnv) {
	if !daemon.Supported() {
		return
	}
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return
	}
	daemons, err := env.client().ListInDir(runtimeDir)
	if err != nil {
		return
	}
	canonRoot := daemon.CanonicalPath(wsRoot)
	var match *daemon.Info
	for i := range daemons {
		if daemon.CanonicalPath(daemons[i].Root) == canonRoot {
			match = &daemons[i]
			break
		}
	}
	if match == nil {
		fmt.Fprintf(w, "\nRuntime Diagnostics: no active daemon for this workspace\n")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := env.appClient(match.SocketPath).Diagnostics.Diagnostics(ctx)
	if err != nil {
		fmt.Fprintf(w, "\nRuntime Diagnostics: daemon %s unreachable (%v)\n", match.ID, err)
		return
	}
	fmt.Fprintln(w)
	printMuxDiagnostics(w, resp)
}
