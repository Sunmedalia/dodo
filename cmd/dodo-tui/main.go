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
	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/tui/attach"
	"dodo/internal/tui/clientapp"
	"dodo/internal/tui/tty"
	uiapp "dodo/internal/ui/app"
	"github.com/gdamore/tcell/v3"
)

var (
	version = "0.1.6"
	buildID = "dev"
)

type v2RunOptions struct {
	Client               appport.WorkbenchClient
	ThemeName            string
	ThemeConfig          config.Theme
	ConfigPath           string
	NoColor              bool
	ModeLabel            string
	ClientID             string
	OSC52Writer          io.Writer
	OnShutdownDaemon     func(ctx context.Context, force bool) error
	Version              string
	Keybindings          map[string]string
	DesktopNotifications string
}

type runtimeDeps struct {
	stdout            io.Writer
	stderr            io.Writer
	getenv            func(string) string
	getwd             func() (string, error)
	listDaemons       func(configPath string) ([]daemon.Info, error)
	openTTY           func() (tcell.Tty, error)
	newScreen         func(devTty tcell.Tty) (tcell.Screen, error)
	attachWithOptions func(endpoint, ws, pane string, devTty tcell.Tty, opts attach.AttachOptions) (daemon.DetachPayload, error)
	newClient         func(endpoint string, opts client.Options) appport.WorkbenchClient
	notifyContext     func(parent context.Context) (context.Context, context.CancelFunc)
	shutdownDaemon    func(endpoint string, opts daemon.ShutdownOptions) error
	runStructured     func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error)
	runV2             func(ctx context.Context, screen tcell.Screen, opts v2RunOptions) (string, error)
}

func defaultRuntimeDeps() runtimeDeps {
	return runtimeDeps{
		stdout:      os.Stdout,
		stderr:      os.Stderr,
		getenv:      os.Getenv,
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
		runV2: func(ctx context.Context, screen tcell.Screen, opts v2RunOptions) (string, error) {
			return uiapp.RunWithReason(ctx, screen, uiapp.Options{
				Client:               opts.Client,
				PaneFactory:          uiapp.DefaultPaneFactory(),
				ThemeName:            opts.ThemeName,
				ThemeConfig:          opts.ThemeConfig,
				ConfigPath:           opts.ConfigPath,
				NoColor:              opts.NoColor,
				ModeLabel:            opts.ModeLabel,
				ClientID:             opts.ClientID,
				OSC52Writer:          opts.OSC52Writer,
				ClipboardCopy:        defaultClipboardCopy,
				OnShutdownDaemon:     opts.OnShutdownDaemon,
				Version:              opts.Version,
				Keybindings:          opts.Keybindings,
				DesktopNotifications: opts.DesktopNotifications,
			})
		},
	}
}

func defaultClipboardCopy(text string) error {
	if text == "" {
		return nil
	}
	cb := &clipboard.Clipboard{}
	cb.WritePlatformOnly(text)
	return nil
}

func (d runtimeDeps) withDefaults() runtimeDeps {
	def := defaultRuntimeDeps()
	if d.stdout == nil {
		d.stdout = def.stdout
	}
	if d.stderr == nil {
		d.stderr = def.stderr
	}
	if d.getenv == nil {
		d.getenv = def.getenv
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
	if d.runV2 == nil {
		d.runV2 = def.runV2
	}
	return d
}

func v2ModeLabel(endpoint string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(endpoint)), "ssh://") {
		return "v2/ssh"
	}
	return "v2"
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
		uiFlag     string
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
	fs.StringVar(&uiFlag, "ui", "", "UI implementation: v1 (legacy clientapp) or v2 (next-gen workbench; env DODO_UI)")
	fs.StringVar(&themeFlag, "theme", "dark", "Client color theme: dark, light (or auto, high-contrast with --ui=v2)")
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

	uiSet := false
	themeSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "ui":
			uiSet = true
		case "theme":
			themeSet = true
		}
	})
	rawUI := uiFlag
	uiSource := "--ui"
	if !uiSet {
		if envUI := strings.TrimSpace(deps.getenv("DODO_UI")); envUI != "" {
			rawUI = envUI
			uiSource = "DODO_UI"
		}
	}
	uiVal := strings.ToLower(strings.TrimSpace(rawUI))
	switch uiVal {
	case "", "v1", "v2":
	default:
		return 1, fmt.Errorf("unknown %s %q (expected v1 or v2)", uiSource, rawUI)
	}

	modeVal := strings.ToLower(strings.TrimSpace(mode))
	if modeVal != "structured" && modeVal != "attach" {
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
	themeVal := strings.ToLower(strings.TrimSpace(themeFlag))
	var themeName clientapp.ThemeName
	v2ThemeName := "auto"
	if uiVal == "v2" {
		if !themeSet {
			v2ThemeName = "auto"
		} else {
			if themeVal == "" {
				v2ThemeName = "auto"
			} else if themeVal == "auto" || themeVal == "dark" || themeVal == "light" || themeVal == "high-contrast" {
				v2ThemeName = themeVal
			} else if _, ok := config.FindThemeInConfig(configPath, themeFlag); ok {
				v2ThemeName = strings.TrimSpace(themeFlag)
			} else {
				return 1, fmt.Errorf("unknown --theme %q (expected dark, light, high-contrast, auto, or a theme preset name)", themeFlag)
			}
		}
	} else {
		switch themeVal {
		case "", "dark":
			themeName = clientapp.ThemeDark
		case "light":
			themeName = clientapp.ThemeLight
		default:
			return 1, fmt.Errorf("unknown --theme %q (expected dark or light)", themeFlag)
		}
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
		v2MouseCapture := true
		var v2Keybindings map[string]string
		v2DesktopNotify := "auto"
		var v2ThemeCfg config.Theme
		v2CfgPath := configPath
		if uiVal == "v2" && (configPath != "" || discoveredRoot != "") {
			if cfg, cfgErr := config.LoadWithOptions(config.LoadOptions{
				GlobalPath:    configPath,
				WorkspaceRoot: discoveredRoot,
			}); cfgErr == nil {
				v2MouseCapture = cfg.MouseCapture
				v2Keybindings = cfg.Keybindings
				v2DesktopNotify = cfg.DesktopNotifications
				if cfg.FilePath != "" {
					v2CfgPath = cfg.FilePath
				}
				if !themeSet {
					v2ThemeCfg = cfg.Theme.Clone()
					if cfg.Theme.IsAuto() {
						v2ThemeName = "auto"
					} else if m := strings.ToLower(strings.TrimSpace(cfg.Theme.Mode)); m == "dark" || m == "light" || m == "high-contrast" {
						v2ThemeName = m
					} else if strings.TrimSpace(cfg.Theme.Name) != "" {
						v2ThemeName = strings.TrimSpace(cfg.Theme.Name)
					}
				}
			}
		}
		if uiVal == "v2" {
			if v2MouseCapture {
				screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
			}
		} else {
			screen.EnableMouse(tcell.MouseButtonEvents)
		}
		screen.EnableFocus()
		screen.EnablePaste()

		var colorTTY *tty.ColorTty
		if uiVal == "v2" {
			if rawTty, ok := screen.Tty(); ok {
				if ct, ok := rawTty.(*tty.ColorTty); ok {
					colorTTY = ct
					ct.RequestColors()
					ct.EnableColorSchemeNotifications()
					defer ct.DisableColorSchemeNotifications()
				}
			}
		}

		ctx, stop := deps.notifyContext(context.Background())
		defer stop()

		wbClient := deps.newClient(endpoint, client.Options{ClientID: clientID})
		shutdownFn := func(_ context.Context, force bool) error {
			return deps.shutdownDaemon(endpoint, daemon.ShutdownOptions{
				Force:       force,
				IdleOnly:    !force,
				KeepSession: true,
				Timeout:     5 * time.Second,
			})
		}

		targetLabel := discoveredRoot
		if targetLabel == "" {
			targetLabel = endpoint
		}

		if uiVal == "v2" {
			var oscW io.Writer
			if colorTTY != nil {
				oscW = colorTTY
			}
			reason, err := deps.runV2(ctx, screen, v2RunOptions{
				Client:               wbClient,
				ThemeName:            v2ThemeName,
				ThemeConfig:          v2ThemeCfg,
				ConfigPath:           v2CfgPath,
				NoColor:              deps.getenv("NO_COLOR") != "",
				ModeLabel:            v2ModeLabel(endpoint),
				ClientID:             clientID,
				OSC52Writer:          oscW,
				OnShutdownDaemon:     shutdownFn,
				Version:              version,
				Keybindings:          v2Keybindings,
				DesktopNotifications: v2DesktopNotify,
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				return 1, fmt.Errorf("v2 workbench client (%s): %w (check 'dodo --list-daemons' or start 'dodo-server')", endpoint, err)
			}
			if reason == "" && errors.Is(err, context.Canceled) {
				reason = "context canceled"
			}
			switch reason {
			case "shutdown":
				fmt.Fprintf(deps.stderr, "Stopped dodo daemon (%s).\n", targetLabel)
			case "detach", "context canceled", "screen closed":
				fmt.Fprintf(deps.stderr, "Detached from dodo daemon (%s). Backend continues running in background. Reattach with: dodo-tui --ui=v2 --socket %s\n", targetLabel, endpoint)
			}
			return 0, nil
		}

		reason, err := deps.runStructured(ctx, clientapp.Options{
			ClientID:         clientID,
			ModeLabel:        structuredModeLabel(endpoint),
			Client:           wbClient,
			Screen:           screen,
			Theme:            themeName,
			OnShutdownDaemon: shutdownFn,
		})
		if err != nil {
			return 1, fmt.Errorf("structured client (%s): %w (check 'dodo --list-daemons' or start 'dodo-server')", endpoint, err)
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
