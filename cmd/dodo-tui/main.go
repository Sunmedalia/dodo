package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
	"dodo/internal/tui/attach"
	"dodo/internal/tui/clientapp"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

var (
	version = "0.1.6"
	buildID = "dev"
)

type runtimeDeps struct {
	stdout            io.Writer
	stderr            io.Writer
	getwd             func() (string, error)
	listDaemons       func(configPath string) ([]daemon.Info, error)
	openTTY           func() (tcell.Tty, error)
	newScreen         func(devTty tcell.Tty) (tcell.Screen, error)
	attachWithOptions func(endpoint, ws, pane string, devTty tcell.Tty, opts attach.AttachOptions) (daemon.DetachPayload, error)
	newClient         func(endpoint string, opts client.Options) appport.WorkbenchClient
	notifyContext     func(parent context.Context) (context.Context, context.CancelFunc)
	shutdownDaemon    func(endpoint string, opts daemon.ShutdownOptions) error
	runStructured     func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error)
}

func defaultRuntimeDeps() runtimeDeps {
	return runtimeDeps{
		stdout:      os.Stdout,
		stderr:      os.Stderr,
		getwd:       os.Getwd,
		listDaemons: daemon.List,
		openTTY:     tcell.NewDevTty,
		newScreen: func(devTty tcell.Tty) (tcell.Screen, error) {
			inputTTY := tty.NewColorTty(tty.NewInputTty(devTty, os.Getenv("TERM")))
			return tcell.NewTerminfoScreenFromTty(inputTTY)
		},
		attachWithOptions: attach.AttachWithOptions,
		newClient:         client.NewRPCClient,
		notifyContext: func(parent context.Context) (context.Context, context.CancelFunc) {
			return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
		},
		shutdownDaemon: daemon.RequestShutdownWithOptions,
		runStructured: func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
			app := clientapp.New(opts)
			err := app.Run(ctx)
			return app.ExitReason(), err
		},
	}
}

func (d runtimeDeps) withDefaults() runtimeDeps {
	def := defaultRuntimeDeps()
	if d.stdout == nil {
		d.stdout = def.stdout
	}
	if d.stderr == nil {
		d.stderr = def.stderr
	}
	if d.getwd == nil {
		d.getwd = def.getwd
	}
	if d.listDaemons == nil {
		d.listDaemons = def.listDaemons
	}
	if d.openTTY == nil {
		d.openTTY = def.openTTY
	}
	if d.newScreen == nil {
		d.newScreen = def.newScreen
	}
	if d.attachWithOptions == nil {
		d.attachWithOptions = def.attachWithOptions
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
	if d.runStructured == nil {
		d.runStructured = def.runStructured
	}
	return d
}

func structuredModeLabel(endpoint string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(endpoint)), "ssh://") {
		return "structured/ssh"
	}
	return "structured"
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "dodo-tui:", err)
		if code == 0 {
			code = 1
		}
	}
	if code != 0 {
		os.Exit(code)
	}
}

func run(args []string) (int, error) {
	return runWithDeps(args, defaultRuntimeDeps())
}

func runWithDeps(args []string, deps runtimeDeps) (int, error) {
	deps = deps.withDefaults()

	var (
		socketPath string
		rootDir    string
		configPath string
		mode       string
		themeFlag  string
		clientID   string
		showVer    bool
	)
	fs := flag.NewFlagSet("dodo-tui", flag.ContinueOnError)
	fs.SetOutput(deps.stderr)
	fs.StringVar(&socketPath, "socket", "", "Daemon socket, named pipe, or ssh:// endpoint to connect to")
	fs.StringVar(&rootDir, "root", "", "Find running daemon matching this project directory")
	fs.StringVar(&configPath, "config", "", "Optional config path used for daemon discovery")
	fs.StringVar(&mode, "mode", "structured", "Client mode: structured (independent RPC client) or attach (remote TTY)")
	fs.StringVar(&themeFlag, "theme", "dark", "Structured client color theme: dark or light")
	fs.StringVar(&clientID, "client-id", "", "Optional client identifier for multi-client approval attribution")
	fs.BoolVar(&showVer, "version", false, "Print version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if showVer {
		fmt.Fprintf(deps.stdout, "dodo-tui %s (%s)\n", version, buildID)
		return 0, nil
	}

	modeVal := strings.ToLower(strings.TrimSpace(mode))
	if modeVal != "structured" && modeVal != "attach" {
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
	themeVal := strings.ToLower(strings.TrimSpace(themeFlag))
	var themeName clientapp.ThemeName
	switch themeVal {
	case "", "dark":
		themeName = clientapp.ThemeDark
	case "light":
		themeName = clientapp.ThemeLight
	default:
		return 1, fmt.Errorf("unknown --theme %q (expected dark or light)", themeFlag)
	}

	endpoint := strings.TrimSpace(socketPath)
	discoveredRoot := ""
	if endpoint == "" {
		target := strings.TrimSpace(rootDir)
		if target == "" && fs.NArg() > 0 {
			target = fs.Arg(0)
		}
		if target == "" {
			var err error
			target, err = deps.getwd()
			if err != nil {
				return 1, err
			}
		}
		list, err := deps.listDaemons(configPath)
		if err != nil {
			return 1, err
		}
		info, ok := daemon.FindBestMatch(list, target)
		if !ok {
			return 1, fmt.Errorf("no running dodo-server or dodo daemon found for %s (start one or pass --socket)", target)
		}
		endpoint = info.SocketPath
		discoveredRoot = info.Root
	}

	devTty, err := deps.openTTY()
	if err != nil {
		return 1, fmt.Errorf("open terminal tty: %w", err)
	}

	switch modeVal {
	case "attach":
		attached := false
		notice, err := deps.attachWithOptions(endpoint, "", "", devTty, attach.AttachOptions{
			WorkspaceMode: "ade",
			OnAttached:    func() { attached = true },
		})
		if err != nil {
			if !attached {
				_ = devTty.Close()
			}
			return 1, err
		}
		if notice.Reason == daemon.DetachError {
			msg := strings.TrimSpace(notice.Message)
			if msg == "" {
				msg = "daemon error"
			}
			code := notice.ExitCode
			if code == 0 {
				code = 1
			}
			return code, errors.New(msg)
		}
		if notice.Message != "" {
			fmt.Fprintln(deps.stderr, notice.Message)
		}
		return notice.ExitCode, nil
	case "structured":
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

		ctx, stop := deps.notifyContext(context.Background())
		defer stop()

		wbClient := deps.newClient(endpoint, client.Options{ClientID: clientID})
		reason, err := deps.runStructured(ctx, clientapp.Options{
			ClientID:  clientID,
			ModeLabel: structuredModeLabel(endpoint),
			Client:    wbClient,
			Screen:    screen,
			Theme:     themeName,
			OnShutdownDaemon: func(_ context.Context, force bool) error {
				return deps.shutdownDaemon(endpoint, daemon.ShutdownOptions{
					Force:       force,
					IdleOnly:    !force,
					KeepSession: true,
					Timeout:     5 * time.Second,
				})
			},
		})
		if err != nil {
			return 1, fmt.Errorf("structured client (%s): %w (check 'dodo --list-daemons' or start 'dodo-server')", endpoint, err)
		}
		targetLabel := discoveredRoot
		if targetLabel == "" {
			targetLabel = endpoint
		}
		switch reason {
		case clientapp.ExitShutdown:
			fmt.Fprintf(deps.stderr, "Stopped dodo daemon (%s).\n", targetLabel)
		case clientapp.ExitDetach, clientapp.ExitSignal, clientapp.ExitScreenClosed:
			fmt.Fprintf(deps.stderr, "Detached from dodo daemon (%s). Backend continues running in background. Reattach with: dodo-tui --socket %s\n", targetLabel, endpoint)
		}
		return 0, nil
	default:
		_ = devTty.Close()
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
}
