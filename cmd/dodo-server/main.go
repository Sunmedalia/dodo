package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	externalbackend "dodo/internal/agentbackend/external"
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

var (
	version = "0.2.0"
	buildID = "dev"
)

type serverFlags struct {
	root           string
	configPath     string
	daemonID       string
	socketPath     string
	metaPath       string
	readyFD        int
	noSession      bool
	restoreSession bool
	resumeID       string
	agentBackend   string
	showVersion    bool
}

func main() {
	if err := runServer(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dodo-server:", err)
		os.Exit(1)
	}
}

func runServer(ctx context.Context, args []string) error {
	var f serverFlags
	fs := flag.NewFlagSet("dodo-server", flag.ContinueOnError)
	fs.StringVar(&f.root, "root", "", "Project workspace root (default: current directory)")
	fs.StringVar(&f.configPath, "config", "", "Optional global config.json path")
	fs.StringVar(&f.daemonID, "daemon-id", "", "Daemon instance ID (auto-generated when empty)")
	fs.StringVar(&f.socketPath, "socket", "", "Control socket path (default: derived from project root)")
	fs.StringVar(&f.metaPath, "meta", "", "Daemon metadata path (default: derived from socket)")
	fs.IntVar(&f.readyFD, "ready-fd", -1, "Optional file descriptor to signal startup readiness")
	fs.BoolVar(&f.noSession, "no-session", false, "Disable restoring or auto-saving workbench session snapshots")
	fs.BoolVar(&f.restoreSession, "restore-session", false, "Force restoring saved workbench snapshot on startup")
	fs.StringVar(&f.resumeID, "resume", "", "Optional Native Agent session ID (or 'latest') to resume")
	fs.StringVar(&f.agentBackend, "agent-backend", "native", "Agent backend to assemble (native|none)")
	fs.BoolVar(&f.showVersion, "version", false, "Print version and exit")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.showVersion {
		fmt.Printf("dodo-server %s (%s)\n", version, buildID)
		return nil
	}
	if f.root == "" && fs.NArg() > 0 {
		f.root = fs.Arg(0)
	}
	var backend core.AgentBackend
	switch strings.ToLower(strings.TrimSpace(f.agentBackend)) {
	case "", "native":
		backend = nativebackend.New()
	case "none":
		backend = nil
	default:
		return fmt.Errorf("unsupported --agent-backend %q (expected native|none)", f.agentBackend)
	}
	return serveHeadless(ctx, f, backend)
}

func serveHeadless(ctx context.Context, f serverFlags, agentBackend core.AgentBackend) error {
	daemon.IgnoreSIGHUP()
	defer daemon.IgnoreSIGHUP()
	root := strings.TrimSpace(f.root)
	if root == "" {
		var err error
		root, err = os.Getwd()
		if err != nil {
			daemon.SignalReady(f.readyFD, err)
			return err
		}
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		err = fmt.Errorf("invalid project root %q", root)
		daemon.SignalReady(f.readyFD, err)
		return err
	}
	root = daemon.CanonicalPath(root)

	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    f.configPath,
		WorkspaceRoot: root,
	})
	if err != nil {
		daemon.SignalReady(f.readyFD, err)
		return err
	}

	effCfgPath := strings.TrimSpace(f.configPath)
	if effCfgPath == "" {
		effCfgPath = cfg.FilePath
	}

	daemonID := strings.TrimSpace(f.daemonID)
	if daemonID == "" {
		var genErr error
		daemonID, genErr = daemon.GenerateID()
		if genErr != nil {
			daemon.SignalReady(f.readyFD, genErr)
			return genErr
		}
	}
	socketPath := strings.TrimSpace(f.socketPath)
	metaPath := strings.TrimSpace(f.metaPath)
	if socketPath == "" {
		dir, err := daemon.RuntimeDir(effCfgPath)
		if err != nil {
			daemon.SignalReady(f.readyFD, err)
			return err
		}
		socketPath = daemon.DaemonEndpoint(dir, effCfgPath, daemonID)
		if metaPath == "" {
			metaPath = filepath.Join(dir, daemonID+".json")
		}
	}
	if metaPath == "" {
		if strings.HasSuffix(socketPath, ".sock") {
			metaPath = strings.TrimSuffix(socketPath, ".sock") + ".json"
		} else {
			dir, err := daemon.RuntimeDir(effCfgPath)
			if err != nil {
				daemon.SignalReady(f.readyFD, err)
				return err
			}
			metaPath = filepath.Join(dir, daemonID+".json")
		}
	}
	if daemonID == "" || socketPath == "" || metaPath == "" {
		err := errors.New("missing daemon identity or socket paths")
		daemon.SignalReady(f.readyFD, err)
		return err
	}

	var extBackends map[string]core.AgentBackend
	if strings.ToLower(strings.TrimSpace(f.agentBackend)) != "none" {
		extBackends = externalbackend.DefaultBackends()
	}

	var hostPtr atomic.Pointer[server.DaemonHost]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  root,
		Config:                cfg,
		AgentBackend:          agentBackend,
		ExternalAgentBackends: extBackends,
		Version:               version,
		BuildID:               buildID,
		DaemonID:              daemonID,
		DaemonSock:            socketPath,
		OnChange: func() {
			if h := hostPtr.Load(); h != nil {
				h.Notify()
			}
		},
	})
	defer mgr.Close()

	restore := server.RestoreStartupSession(ctx, mgr, cfg, server.StartupRestoreOptions{
		NoSession:    f.noSession,
		ForceRestore: f.restoreSession,
		Headless:     true,
		ResumeID:     f.resumeID,
	})
	if restore.StartupToast != "" {
		fmt.Fprintln(os.Stderr, "dodo-server:", restore.StartupToast)
	}
	if r := restore.Report; r.Failed > 0 || r.NeedsVerifyWorkers > 0 || r.Skipped > 0 {
		fmt.Fprintf(os.Stderr, "dodo-server: restore report: succeeded=%d skipped=%d failed=%d needs_verify_workers=%d\n",
			r.Succeeded, r.Skipped, r.Failed, r.NeedsVerifyWorkers)
	}
	for _, opt := range restore.DisposalOptions {
		fmt.Fprintln(os.Stderr, "dodo-server: disposal option:", opt)
	}

	srv, err := daemon.NewServer(daemonID, socketPath, metaPath, effCfgPath, version, root)
	if err != nil {
		daemon.SignalReady(f.readyFD, err)
		return err
	}
	srv.SetBuildIdentity(buildID, daemon.CurrentBinaryHash())
	defer srv.Close()

	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager:                   mgr,
		Server:                    srv,
		Config:                    cfg,
		SessionAutoSave:           !f.noSession && cfg.SessionRestore != "off",
		PauseAutoSaveUntilRestore: restore.PauseAutoSave,
	})
	hostPtr.Store(host)
	host.InstallHandlers()
	srv.Start(0)
	daemon.SignalReady(f.readyFD, nil)
	return host.RunHeadless(ctx)
}
