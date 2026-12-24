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
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dodo-tui:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	var (
		socketPath string
		rootDir    string
		configPath string
		mode       string
		clientID   string
		showVer    bool
	)
	fs := flag.NewFlagSet("dodo-tui", flag.ContinueOnError)
	fs.StringVar(&socketPath, "socket", "", "Daemon socket or TCP/SSH endpoint to connect to")
	fs.StringVar(&rootDir, "root", "", "Find running daemon matching this project directory")
	fs.StringVar(&configPath, "config", "", "Optional config path used for daemon discovery")
	fs.StringVar(&mode, "mode", "structured", "Client mode: structured (independent RPC client) or attach (remote TTY)")
	fs.StringVar(&clientID, "client-id", "", "Optional client identifier for multi-client approval attribution")
	fs.BoolVar(&showVer, "version", false, "Print version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if showVer {
		fmt.Printf("dodo-tui %s (%s)\n", version, buildID)
		return nil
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
				return err
			}
		}
		list, err := daemon.List(configPath)
		if err != nil {
			return err
		}
		info, ok := daemon.FindBestMatch(list, target)
		if !ok {
			return fmt.Errorf("no running dodo-server or dodo daemon found for %s (start one or pass --socket)", target)
		}
		endpoint = info.SocketPath
	}

	devTty, err := tcell.NewDevTty()
	if err != nil {
		return fmt.Errorf("open terminal tty: %w", err)
	}

	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "attach":
		notice, err := attach.AttachWithOptions(endpoint, "", "", devTty, attach.AttachOptions{WorkspaceMode: "ade"})
		if err != nil {
			_ = devTty.Close()
			return err
		}
		if notice.Reason == daemon.DetachError && notice.Message != "" {
			return errors.New(notice.Message)
		}
		return nil
	case "structured":
		inputTTY := tty.NewInputTty(devTty, os.Getenv("TERM"))
		screen, err := tcell.NewTerminfoScreenFromTty(inputTTY)
		if err != nil {
			_ = devTty.Close()
			return err
		}
		if err := screen.Init(); err != nil {
			_ = devTty.Close()
			return err
		}
		defer screen.Fini()

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		wbClient := client.NewRPCClient(endpoint, client.Options{ClientID: clientID})
		app := clientapp.New(clientapp.Options{
			ClientID: clientID,
			Client:   wbClient,
			Screen:   screen,
		})
		return app.Run(ctx)
	default:
		_ = devTty.Close()
		return fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
}
