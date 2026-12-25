package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dodo/internal/appport"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/tui/clientapp"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

func runWithDaemonStructured(cfgPath, root string, noSession bool, resumeID string, build cli.BuildInfo) (int, error) {
	cli.RepairStartupHooks(root)
	return runWithDaemonStructuredWith(cfgPath, root, noSession, resumeID, build, cli.ProjectSocketWithOptions, func(sockPath, cfgPath, root string) (int, error) {
		return runStructuredClient(structuredClientRequest{
			SocketPath: sockPath,
			ConfigPath: cfgPath,
			Root:       root,
			ModeLabel:  "structured/headless",
			Stderr:     os.Stderr,
		})
	})
}

func isRetryableStructuredAttachError(err error) bool {
	if err == nil {
		return false
	}
	return daemon.IsRetryableAttachError(err) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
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
		if attachErr != nil && attempt == 0 && existing && isRetryableStructuredAttachError(attachErr) {
			upgradeHint = ""
			continue
		}
		if upgradeHint != "" {
			fmt.Fprintln(os.Stderr, "dodo:", upgradeHint)
		}
		if attachErr != nil {
			return code, fmt.Errorf("structured client (%s): %w (verify daemon status with 'dodo --list-daemons' or restart via 'dodo mux start')", sock, attachErr)
		}
		return code, nil
	}
	return 1, errors.New("failed to attach structured client to daemon")
}

type structuredClientRequest struct {
	SocketPath string
	ConfigPath string
	Root       string
	RemoteHost string
	RemoteDir  string
	ModeLabel  string
	Stderr     io.Writer
}

type structuredClientDeps struct {
	openTTY        func() (tcell.Tty, error)
	newScreen      func(devTty tcell.Tty) (tcell.Screen, error)
	newClient      func(endpoint string, opts client.Options) appport.WorkbenchClient
	notifyContext  func(parent context.Context) (context.Context, context.CancelFunc)
	shutdownDaemon func(endpoint string, opts daemon.ShutdownOptions) error
	runApp         func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error)
}

func defaultStructuredClientDeps() structuredClientDeps {
	return structuredClientDeps{
		openTTY: tcell.NewDevTty,
		newScreen: func(devTty tcell.Tty) (tcell.Screen, error) {
			inputTTY := tty.NewColorTty(tty.NewInputTty(devTty, os.Getenv("TERM")))
			return tcell.NewTerminfoScreenFromTty(inputTTY)
		},
		newClient: client.NewRPCClient,
		notifyContext: func(parent context.Context) (context.Context, context.CancelFunc) {
			return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
		},
		shutdownDaemon: daemon.RequestShutdownWithOptions,
		runApp: func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
			app := clientapp.New(opts)
			err := app.Run(ctx)
			return app.ExitReason(), err
		},
	}
}

func (d structuredClientDeps) withDefaults() structuredClientDeps {
	def := defaultStructuredClientDeps()
	if d.openTTY == nil {
		d.openTTY = def.openTTY
	}
	if d.newScreen == nil {
		d.newScreen = def.newScreen
	}
	if d.newClient == nil {
		d.newClient = def.newClient
	}
	if d.notifyContext == nil {
		d.notifyContext = def.notifyContext
	}
	if d.shutdownDaemon == nil {
		d.shutdownDaemon = def.shutdownDaemon
	}
	if d.runApp == nil {
		d.runApp = def.runApp
	}
	return d
}

func runStructuredClient(req structuredClientRequest) (int, error) {
	return runStructuredClientWith(req, defaultStructuredClientDeps())
}

func runStructuredClientWith(req structuredClientRequest, deps structuredClientDeps) (int, error) {
	deps = deps.withDefaults()
	stderr := req.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	devTty, err := deps.openTTY()
	if err != nil {
		return 1, err
	}
	screen, err := deps.newScreen(devTty)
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
	if req.ConfigPath != "" || req.Root != "" {
		if cfg, cfgErr := config.LoadWithOptions(config.LoadOptions{
			GlobalPath:    req.ConfigPath,
			WorkspaceRoot: req.Root,
		}); cfgErr == nil {
			if strings.EqualFold(strings.TrimSpace(cfg.Theme.Mode), "light") {
				themeName = clientapp.ThemeLight
			}
		}
	}

	modeLabel := strings.TrimSpace(req.ModeLabel)
	if modeLabel == "" {
		if req.RemoteHost != "" || strings.HasPrefix(strings.TrimSpace(req.SocketPath), "ssh://") {
			modeLabel = "structured/ssh"
		} else {
			modeLabel = "structured/headless"
		}
	}

	ctx, stop := deps.notifyContext(context.Background())
	defer stop()
	cid := fmt.Sprintf("dodo-cli-%d", os.Getpid())
	reason, runErr := deps.runApp(ctx, clientapp.Options{
		ClientID:  cid,
		ModeLabel: modeLabel,
		Client:    deps.newClient(req.SocketPath, client.Options{ClientID: cid}),
		Screen:    screen,
		Theme:     themeName,
		OnShutdownDaemon: func(_ context.Context, force bool) error {
			return deps.shutdownDaemon(req.SocketPath, daemon.ShutdownOptions{
				Force:       force,
				IdleOnly:    !force,
				KeepSession: true,
				Timeout:     5 * time.Second,
			})
		},
	})
	if runErr != nil {
		return 1, runErr
	}
	printStructuredExitNotice(stderr, req, reason)
	return 0, nil
}

func printStructuredExitNotice(w io.Writer, req structuredClientRequest, reason clientapp.ExitReason) {
	if w == nil {
		return
	}
	switch reason {
	case clientapp.ExitShutdown:
		if req.RemoteHost != "" {
			if req.RemoteDir != "" {
				fmt.Fprintf(w, "Stopped remote dodo daemon on %s (%s).\n", req.RemoteHost, req.RemoteDir)
			} else {
				fmt.Fprintf(w, "Stopped remote dodo daemon on %s.\n", req.RemoteHost)
			}
			return
		}
		if req.Root != "" {
			fmt.Fprintf(w, "Stopped headless dodo daemon (%s).\n", req.Root)
			return
		}
		fmt.Fprintln(w, "Stopped headless dodo daemon.")
	case clientapp.ExitDetach, clientapp.ExitSignal, clientapp.ExitScreenClosed:
		if req.RemoteHost != "" {
			if req.RemoteDir != "" {
				fmt.Fprintf(w, "Detached from remote structured dodo daemon on %s (%s). Backend continues running. Reattach with: dodo --client-mode=structured --remote %s %s\n", req.RemoteHost, req.RemoteDir, req.RemoteHost, req.RemoteDir)
			} else {
				fmt.Fprintf(w, "Detached from remote structured dodo daemon on %s. Backend continues running. Reattach with: dodo --client-mode=structured --remote %s\n", req.RemoteHost, req.RemoteHost)
			}
			return
		}
		if req.Root != "" {
			fmt.Fprintf(w, "Detached from headless dodo daemon (%s). Backend continues running in background. Reattach with: dodo --client-mode=structured %s\n", req.Root, req.Root)
			return
		}
		fmt.Fprintln(w, "Detached from headless dodo daemon. Backend continues running in background.")
	}
}
