package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	externalbackend "dodo/internal/agentbackend/external"
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/cli"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func buildRuntimeHooks() cli.RuntimeHooks {
	return cli.RuntimeHooks{
		RunDaemonServer: runDaemonServer,
		RunStandaloneV2: runStandaloneV2,
		AttachLocal:     runWithDaemon,
		AttachRemote:    runRemoteAttach,
		AttachMux:       attachMux,
	}
}

func runWithDaemon(req cli.AttachLocalRequest) (int, error) {
	root, file, err := daemon.ResolveTarget(req.TargetArg)
	if err != nil {
		return 1, err
	}
	build := cli.BuildInfo{Version: version, BuildID: buildID}
	return runWithDaemonV2(req.ConfigPath, root, file, req.NoSession, req.ResumeID, build)
}

func attachMux(req cli.AttachMuxRequest) (int, error) {
	modeLabel := "v2"
	if req.Remote != "" {
		modeLabel = "v2/ssh"
	}
	code, err := runV2Client(v2ClientRequest{
		SocketPath: req.SocketPath,
		ConfigPath: req.ConfigPath,
		Root:       req.TargetDir,
		RemoteHost: req.Remote,
		ModeLabel:  modeLabel,
		Stderr:     req.Stderr,
	})
	var sw *errV2ProjectSwitch
	if err != nil && errors.As(err, &sw) && req.Remote == "" && strings.TrimSpace(sw.targetRoot) != "" {
		return runWithDaemonV2(req.ConfigPath, sw.targetRoot, "", false, "", cli.BuildInfo{Version: version, BuildID: buildID})
	}
	return code, err
}

func runRemoteAttach(req cli.AttachRemoteRequest) (int, error) {
	return runV2Client(v2ClientRequest{
		SocketPath: req.Endpoint,
		ConfigPath: config.ResolveGlobalConfigPath(""),
		RemoteHost: req.Host,
		RemoteDir:  req.RemoteDir,
		ModeLabel:  "v2/ssh",
		Stderr:     os.Stderr,
	})
}

func runDaemonServer(opts cli.DaemonServeOptions) error {
	daemon.IgnoreSIGHUP()
	if opts.DaemonID == "" || opts.SocketPath == "" || opts.MetaPath == "" {
		err := errors.New("missing internal daemon arguments")
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}
	root, err := cli.ResolveRootArg(opts.TargetArg)
	if err != nil {
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}
	root = daemon.CanonicalPath(root)
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    opts.ConfigPath,
		WorkspaceRoot: root,
	})
	if err != nil {
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}

	cli.RepairStartupHooks(root)

	var hostPtr atomic.Pointer[server.DaemonHost]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  root,
		Config:                cfg,
		AgentBackend:          nativebackend.New(),
		ExternalAgentBackends: externalbackend.DefaultBackends(),
		Version:               version,
		BuildID:               buildID,
		DaemonID:              opts.DaemonID,
		DaemonSock:            opts.SocketPath,
		OnChange: func() {
			if h := hostPtr.Load(); h != nil {
				h.Notify()
			}
		},
	})
	defer mgr.Close()

	restore := server.RestoreStartupSession(context.Background(), mgr, cfg, server.StartupRestoreOptions{
		NoSession:    opts.NoSession,
		ForceRestore: opts.RestoreSession,
		Headless:     true,
		ResumeID:     opts.ResumeID,
	})
	logHeadlessRestoreSummary(os.Stderr, "dodo", restore)

	srv, err := daemon.NewServer(opts.DaemonID, opts.SocketPath, opts.MetaPath, opts.ConfigPath, version, root)
	if err != nil {
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}
	srv.SetBuildIdentity(buildID, daemon.CurrentBinaryHash())
	defer srv.Close()

	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager:                   mgr,
		Server:                    srv,
		Config:                    cfg,
		SessionAutoSave:           !opts.NoSession && cfg.SessionRestore != "off",
		PauseAutoSaveUntilRestore: restore.PauseAutoSave,
	})
	hostPtr.Store(host)
	host.InstallHandlers()
	srv.Start(0)
	daemon.SignalReady(opts.ReadyFD, nil)
	return host.RunHeadless(context.Background())
}

func logHeadlessRestoreSummary(w *os.File, prefix string, restore server.StartupRestoreResult) {
	if w == nil {
		return
	}
	if restore.StartupToast != "" {
		fmt.Fprintf(w, "%s: %s\n", prefix, restore.StartupToast)
	}
	r := restore.Report
	if r.Failed > 0 || r.NeedsVerifyWorkers > 0 || r.Skipped > 0 {
		fmt.Fprintf(w, "%s: restore report: succeeded=%d skipped=%d failed=%d needs_verify_workers=%d\n",
			prefix, r.Succeeded, r.Skipped, r.Failed, r.NeedsVerifyWorkers)
	}
	for _, opt := range restore.DisposalOptions {
		fmt.Fprintf(w, "%s: disposal option: %s\n", prefix, opt)
	}
}
