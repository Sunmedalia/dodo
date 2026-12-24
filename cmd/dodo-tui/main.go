package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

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
	var (
		socketPath string
		rootDir    string
		configPath string
		mode       string
		clientID   string
		showVer    bool
	)
	fs := flag.NewFlagSet("dodo-tui", flag.ContinueOnError)
	fs.StringVar(&socketPath, "socket", "", "Daemon socket, named pipe, or ssh:// endpoint to connect to")
	fs.StringVar(&rootDir, "root", "", "Find running daemon matching this project directory")
	fs.StringVar(&configPath, "config", "", "Optional config path used for daemon discovery")
	fs.StringVar(&mode, "mode", "structured", "Client mode: structured (independent RPC client) or attach (remote TTY)")
	fs.StringVar(&clientID, "client-id", "", "Optional client identifier for multi-client approval attribution")
	fs.BoolVar(&showVer, "version", false, "Print version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}
	if showVer {
		fmt.Printf("dodo-tui %s (%s)\n", version, buildID)
		return 0, nil
	}

	modeVal := strings.ToLower(strings.TrimSpace(mode))
	if modeVal != "structured" && modeVal != "attach" {
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}

	endpoint := strings.TrimSpace(socketPath)
	if endpoint == "" {
		target := strings.TrimSpace(rootDir)
		if target == "" && fs.NArg() > 0 {
			target = fs.Arg(0)
		}
		if target == "" {
			var err error
			target, err = os.Getwd()
			if err != nil {
				return 1, err
			}
		}
		list, err := daemon.List(configPath)
		if err != nil {
			return 1, err
		}
		info, ok := daemon.FindBestMatch(list, target)
		if !ok {
			return 1, fmt.Errorf("no running dodo-server or dodo daemon found for %s (start one or pass --socket)", target)
		}
		endpoint = info.SocketPath
	}

	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, fmt.Errorf("open terminal tty: %w", err)
	}

	switch modeVal {
	case "attach":
		attached := false
		notice, err := attach.AttachWithOptions(endpoint, "", "", devTty, attach.AttachOptions{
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
			fmt.Fprintln(os.Stderr, notice.Message)
		}
		return notice.ExitCode, nil
	case "structured":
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

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		wbClient := client.NewRPCClient(endpoint, client.Options{ClientID: clientID})
		app := clientapp.New(clientapp.Options{
			ClientID: clientID,
			Client:   wbClient,
			Screen:   screen,
		})
		if err := app.Run(ctx); err != nil {
			return 1, err
		}
		return 0, nil
	default:
		_ = devTty.Close()
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
}
