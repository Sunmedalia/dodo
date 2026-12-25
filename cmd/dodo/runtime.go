package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	externalbackend "dodo/internal/agentbackend/external"
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/tui"
	"dodo/internal/tui/attach"
	"dodo/internal/tui/clientapp"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

func buildRuntimeHooks() cli.RuntimeHooks {
	return cli.RuntimeHooks{
		RunDaemonServer: runDaemonServer,
		RunStandalone:   runStandalone,
		AttachLocal:     runWithDaemon,
		AttachRemote:    runRemoteAttach,
		AttachMux:       attachMux,
	}
}

func runStandalone(cfg config.Config, target, resumeID string) error {
	root, err := cli.ResolveRootArg(target)
	if err != nil {
		return err
	}
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return err
	}
	cli.RepairStartupHooks(root)
	inputTTY := tty.NewInputTty(devTty, os.Getenv("TERM"))
	colorTTY := tty.NewColorTty(inputTTY)
	screen, err := tcell.NewTerminfoScreenFromTty(colorTTY)
	if err != nil {
		_ = devTty.Close()
		return err
	}
	if err = screen.Init(); err != nil {
		_ = devTty.Close()
		return err
	}
	defer screen.Fini()
	defer colorTTY.DisableColorSchemeNotifications()
	if cfg.MouseCapture {
		screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents)
	}
	screen.EnablePaste()
	screen.EnableFocus()
	colorTTY.RequestColors()
	colorTTY.EnableColorSchemeNotifications()

	var appPtr atomic.Pointer[tui.App]
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  root,
		Config:                cfg,
		AgentBackend:          nativebackend.New(),
		ExternalAgentBackends: externalbackend.DefaultBackends(),
		Version:               version,
		BuildID:               buildID,
		OnChange: func() {
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
		OnTermOutput: func() {
			if a := appPtr.Load(); a != nil {
				a.NotifyTerm()
			}
		},
		OnTermClipboard: func(text string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermClipboard(text)
			}
		},
		OnTermNotify: func(title, body string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermNotification(title, body)
			}
		},
		OnTermProgress: func(info terminal.ProgressInfo) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermProgress(info)
			}
		},
	})
	defer mgr.Close()

	startupToast := core.ApplyStartupResume(mgr, resumeID)
	app := tui.New(tui.AppOptions{
		Manager:      mgr,
		Config:       cfg,
		Screen:       screen,
		ColorTTY:     colorTTY,
		Version:      version,
		StartupToast: startupToast,
	})
	appPtr.Store(app)
	return app.Run(context.Background())
}

func runWithDaemon(req cli.AttachLocalRequest) (int, error) {
	root, file, err := daemon.ResolveTarget(req.TargetArg)
	if err != nil {
		return 1, err
	}
	build := cli.BuildInfo{Version: version, BuildID: buildID}
	if req.ClientMode == cli.ClientModeStructured {
		return runWithDaemonStructured(req.ConfigPath, root, req.NoSession, req.ResumeID, build)
	}
	var notice daemon.DetachPayload
	var upgradeHint string
	for attempt := 0; attempt < 2; attempt++ {
		devTty, err := tcell.NewDevTty()
		if err != nil {
			return 1, err
		}
		if attempt == 0 {
			cli.RepairStartupHooks(root)
		}
		sock, existing, hint, err := cli.ProjectSocket(req.ConfigPath, root, req.NoSession, req.ResumeID, false, build)
		if err != nil {
			_ = devTty.Close()
			return 1, err
		}
		upgradeHint = hint
		var switched bool
		notice, switched, err = attachProjects(req.ConfigPath, sock, root, file, devTty)
		if err != nil && !switched && attempt == 0 && existing && daemon.IsRetryableAttachError(err) {
			upgradeHint = ""
			continue
		}
		if upgradeHint != "" {
			fmt.Fprintln(os.Stderr, "dodo:", upgradeHint)
		}
		if notice.Message != "" && (err == nil || notice.Message != err.Error()) {
			fmt.Fprintln(os.Stderr, notice.Message)
		}
		if err != nil {
			return 1, err
		}
		return notice.ExitCode, nil
	}
	return 1, err
}

func runWithDaemonStructured(cfgPath, root string, noSession bool, resumeID string, build cli.BuildInfo) (int, error) {
	cli.RepairStartupHooks(root)
	return runWithDaemonStructuredWith(cfgPath, root, noSession, resumeID, build, cli.ProjectSocketWithOptions, runStructuredClient)
}

func runWithDaemonStructuredWith(
	cfgPath, root string,
	noSession bool,
	resumeID string,
	build cli.BuildInfo,
	resolveSocket func(cfgPath, targetDir string, opts cli.ProjectSocketOptions) (string, bool, string, error),
	runClient func(sockPath, cfgPath, root string) (int, error),
) (int, error) {
	var upgradeHint string
	opts := cli.ProjectSocketOptions{
		NoSession: noSession,
		ResumeID:  resumeID,
		Exact:     false,
		NoTUI:     true,
		Build:     build,
	}
	for attempt := 0; attempt < 2; attempt++ {
		sock, existing, hint, err := resolveSocket(cfgPath, root, opts)
		if err != nil {
			return 1, err
		}
		upgradeHint = hint
		code, attachErr := runClient(sock, cfgPath, root)
		if attachErr != nil && attempt == 0 && existing && daemon.IsRetryableAttachError(attachErr) {
			upgradeHint = ""
			continue
		}
		if upgradeHint != "" {
			fmt.Fprintln(os.Stderr, "dodo:", upgradeHint)
		}
		return code, attachErr
	}
	return 1, errors.New("failed to attach structured client to daemon")
}

func runStructuredClient(sockPath, cfgPath, root string) (int, error) {
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, err
	}
	inputTTY := tty.NewColorTty(tty.NewInputTty(devTty, os.Getenv("TERM")))
	screen, err := tcell.NewTerminfoScreenFromTty(inputTTY)
	if err != nil {
		_ = devTty.Close()
		return 1, err
	}
	if err := screen.Init(); err != nil {
		_ = devTty.Close()
		return 1, err
	}
	defer screen.Fini()
	screen.EnableMouse(tcell.MouseButtonEvents)
	screen.EnableFocus()
	screen.EnablePaste()

	themeName := clientapp.ThemeDark
	if cfg, cfgErr := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: root,
	}); cfgErr == nil {
		if strings.EqualFold(strings.TrimSpace(cfg.Theme.Mode), "light") {
			themeName = clientapp.ThemeLight
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cid := fmt.Sprintf("dodo-cli-%d", os.Getpid())
	app := clientapp.New(clientapp.Options{
		ClientID: cid,
		Client:   client.NewRPCClient(sockPath, client.Options{ClientID: cid}),
		Screen:   screen,
		Theme:    themeName,
	})
	if err := app.Run(ctx); err != nil {
		return 1, err
	}
	return 0, nil
}

func attachMux(req cli.AttachMuxRequest) (int, error) {
	if req.Structured {
		return runStructuredClient(req.SocketPath, req.ConfigPath, req.TargetDir)
	}
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, err
	}
	var notice daemon.DetachPayload
	var attachErr error
	if req.Remote == "" {
		cli.RepairStartupHooks(req.TargetDir)
		notice, _, attachErr = attachProjects(req.ConfigPath, req.SocketPath, req.TargetDir, "", devTty)
	} else {
		notice, attachErr = attach.AttachWithOptions(req.SocketPath, req.TargetDir, "", devTty, attach.AttachOptions{WorkspaceMode: "ade"})
		if attachErr != nil {
			_ = devTty.Close()
		}
	}
	if notice.Message != "" && (attachErr == nil || notice.Message != attachErr.Error()) {
		if req.Stderr != nil {
			fmt.Fprintln(req.Stderr, notice.Message)
		}
	}
	if attachErr != nil {
		return 1, attachErr
	}
	return notice.ExitCode, nil
}

func runRemoteAttach(req cli.AttachRemoteRequest) (int, error) {
	if req.ClientMode == cli.ClientModeStructured {
		return runStructuredClient(req.Endpoint, "", "")
	}
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, fmt.Errorf("open terminal tty: %w", err)
	}
	detach, err := attach.AttachWithOptions(req.Endpoint, "", "", devTty, attach.AttachOptions{})
	if err != nil {
		return 1, err
	}
	switch detach.Reason {
	case daemon.DetachBackground, daemon.DetachDisconnect:
		if req.RemoteDir != "" {
			fmt.Fprintf(os.Stderr, "Detached from remote dodo on %s (%s). Reattach with: dodo --remote %s %s\n", req.Host, req.RemoteDir, req.Host, req.RemoteDir)
		} else {
			fmt.Fprintf(os.Stderr, "Detached from remote dodo on %s. Reattach with: dodo --remote %s\n", req.Host, req.Host)
		}
	case daemon.DetachError:
		if detach.Message != "" {
			return 1, errors.New(detach.Message)
		}
	}
	return 0, nil
}

func attachProjects(cfg, sock, root, file string, devTty tcell.Tty) (daemon.DetachPayload, bool, error) {
	build := cli.BuildInfo{Version: version, BuildID: buildID}
	views := map[string]daemon.DetachPayload{}
	var previous string
	var attachNotice string
	var fallbackErr error
	switched := false
	for {
		view := views[sock]
		if devTty == nil {
			var err error
			devTty, err = tcell.NewDevTty()
			if err != nil {
				if fallbackErr != nil {
					return daemon.DetachPayload{}, switched, fmt.Errorf("%w (reconnect failed: %v)", fallbackErr, err)
				}
				return daemon.DetachPayload{}, switched, err
			}
		}
		attached := false
		notice, err := attach.AttachWithOptions(sock, root, file, devTty, attach.AttachOptions{
			WorkspaceMode: "ade",
			ProjectSwitch: true,
			ProjectView:   view.ProjectView,
			ViewWorkspace: view.ViewWorkspace,
			ViewTab:       view.ViewTab,
			Notice:        attachNotice,
			OnAttached: func() {
				attached = true
				fallbackErr = nil
			},
		})
		attachNotice = ""
		if err != nil {
			_ = devTty.Close()
		}
		devTty = nil
		if notice.Reason == daemon.DetachError {
			msg := strings.TrimSpace(notice.Message)
			if msg == "" {
				msg = "daemon error"
			}
			err = errors.New(msg)
		}
		if err == nil && notice.Reason != daemon.DetachProject {
			return notice, switched, nil
		}
		if err == nil {
			switched = true
			views[sock] = notice
			previous = sock
			root, file = notice.ProjectRoot, ""
			if st, statErr := os.Stat(root); !filepath.IsAbs(root) || statErr != nil || !st.IsDir() {
				err = fmt.Errorf("invalid project directory %q", root)
			} else {
				cli.RepairStartupHooks(root)
				sock, _, _, err = cli.ProjectSocket(cfg, root, false, "", true, build)
			}
			if err == nil {
				continue
			}
			attached = false
		}
		if previous == "" {
			if fallbackErr != nil {
				return notice, switched, fmt.Errorf("%w (reconnect failed: %v)", fallbackErr, err)
			}
			return notice, switched, err
		}
		fallbackErr = err
		if attached {
			attachNotice = "Project disconnected: " + err.Error()
		} else {
			attachNotice = "Project switch failed: " + err.Error()
		}
		sock, root, file, previous = previous, "", "", ""
	}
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
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    opts.ConfigPath,
		WorkspaceRoot: root,
	})
	if err != nil {
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}

	if opts.Headless || opts.NoTUI {
		cli.RepairStartupHooks(root)
	}

	if opts.NoTUI {
		var hostPtr atomic.Pointer[core.DaemonHost]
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

		restore := core.RestoreStartupSession(context.Background(), mgr, cfg, core.StartupRestoreOptions{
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

		host := core.NewDaemonHost(core.DaemonHostOptions{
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

	var appPtr atomic.Pointer[tui.App]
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
			if a := appPtr.Load(); a != nil {
				a.Notify()
			}
		},
		OnTermOutput: func() {
			if a := appPtr.Load(); a != nil {
				a.NotifyTerm()
			}
		},
		OnTermClipboard: func(text string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermClipboard(text)
			}
		},
		OnTermNotify: func(title, body string) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermNotification(title, body)
			}
		},
		OnTermProgress: func(info terminal.ProgressInfo) {
			if a := appPtr.Load(); a != nil {
				a.HandleTermProgress(info)
			}
		},
	})
	defer mgr.Close()

	restore := core.RestoreStartupSession(context.Background(), mgr, cfg, core.StartupRestoreOptions{
		NoSession:    opts.NoSession,
		ForceRestore: opts.RestoreSession,
		Headless:     opts.Headless,
		ResumeID:     opts.ResumeID,
	})

	srv, err := daemon.NewServer(opts.DaemonID, opts.SocketPath, opts.MetaPath, opts.ConfigPath, version, root)
	if err != nil {
		daemon.SignalReady(opts.ReadyFD, err)
		return err
	}
	srv.SetBuildIdentity(buildID, daemon.CurrentBinaryHash())
	defer srv.Close()

	attachHost := attach.NewHost(srv)
	app := tui.New(tui.AppOptions{
		Manager:                   mgr,
		Config:                    cfg,
		Daemon:                    srv,
		Attach:                    attachHost,
		Headless:                  opts.Headless,
		Version:                   version,
		SessionAutoSave:           !opts.NoSession && cfg.SessionRestore != "off",
		PauseAutoSaveUntilRestore: restore.PauseAutoSave,
		StartupToast:              restore.StartupToast,
		StartupRestoreReport:      &restore.Report,
		StartupDisposalOptions:    restore.DisposalOptions,
		RestoreSidebarOpen:        restore.SidebarOpen,
		RestoreSidebarWidth:       restore.SidebarWidth,
	})
	appPtr.Store(app)

	attachTimeout := 15 * time.Second
	if opts.Headless {
		attachTimeout = 0
	}
	srv.Start(attachTimeout)
	daemon.SignalReady(opts.ReadyFD, nil)
	return app.RunDaemon(context.Background())
}

func logHeadlessRestoreSummary(w *os.File, prefix string, restore core.StartupRestoreResult) {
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
