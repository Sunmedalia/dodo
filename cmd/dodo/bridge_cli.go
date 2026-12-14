package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
)

func runDaemonSubcommandCLI(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("usage: dodo daemon bridge [--dir <path> | --daemon <id> | --socket <path>] [--auto-start]")
	}
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "bridge":
		return runDaemonBridgeCLI(args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "help", "-h", "--help":
		fmt.Fprintln(os.Stdout, "Usage: dodo daemon bridge [--dir <path> | --daemon <id> | --socket <path>] [--config <path>] [--auto-start]")
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown daemon subcommand %q (supported: bridge)", args[0])
	}
}

func runDaemonBridgeCLI(args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) (int, error) {
	fs := flag.NewFlagSet("daemon bridge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		cfgPath    string
		daemonID   string
		socketPath string
		dir        string
		autoStart  bool
	)
	fs.StringVar(&cfgPath, "config", config.ResolveGlobalConfigPath(""), "configuration file")
	fs.StringVar(&daemonID, "daemon", "", "target daemon ID")
	fs.StringVar(&socketPath, "socket", "", "explicit daemon socket path")
	fs.StringVar(&dir, "dir", "", "project directory managed by target daemon")
	fs.BoolVar(&autoStart, "auto-start", false, "start headless daemon if none is running for --dir")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 1, err
	}

	g := muxGlobalOpts{
		ConfigPath: cfgPath,
		DaemonID:   daemonID,
		SocketPath: socketPath,
		Dir:        dir,
	}
	rd, err := resolveMuxDaemon(g)
	if err != nil && autoStart && socketPath == "" && daemonID == "" {
		startDir := strings.TrimSpace(dir)
		if startDir == "" {
			startDir = "."
		}
		if code, serr := muxCmdStart(g, []string{startDir}, muxCLIEnv{
			Stdout: io.Discard,
			Stderr: stderr,
			Stdin:  strings.NewReader(""),
		}); serr != nil || code != 0 {
			if serr != nil {
				return 1, fmt.Errorf("auto-start remote daemon: %w", serr)
			}
			return code, errors.New("auto-start remote daemon failed")
		}
		rd, err = resolveMuxDaemon(g)
	}
	if err != nil {
		return 1, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := daemon.DialDaemonContext(ctx, rd.SocketPath, 5*time.Second)
	cancel()
	if err != nil {
		return 1, err
	}
	defer conn.Close()

	if err := bridgeStdioToConn(stdin, stdout, conn); err != nil {
		return 1, err
	}
	return 0, nil
}

// bridgeStdioToConn copies raw binary frames bidirectionally between stdin/stdout
// and conn until either direction reaches EOF or fails.
func bridgeStdioToConn(stdin io.Reader, stdout io.Writer, conn net.Conn) error {
	type closeWriter interface {
		CloseWrite() error
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := io.Copy(conn, stdin)
		if cw, ok := conn.(closeWriter); ok {
			_ = cw.CloseWrite()
		}
		errCh <- err
	}()
	go func() {
		defer wg.Done()
		_, err := io.Copy(stdout, conn)
		errCh <- err
	}()

	firstErr := <-errCh
	_ = conn.Close()
	wg.Wait()
	if firstErr != nil && !errors.Is(firstErr, net.ErrClosed) && !errors.Is(firstErr, io.EOF) {
		return firstErr
	}
	return nil
}

func runRemoteAttach(endpoint, host, remoteDir string) (int, error) {
	devTty, err := tcell.NewDevTty()
	if err != nil {
		return 1, fmt.Errorf("open terminal tty: %w", err)
	}
	detach, err := daemon.AttachWithOptions(endpoint, "", "", devTty, daemon.AttachOptions{})
	if err != nil {
		return 1, err
	}
	switch detach.Reason {
	case daemon.DetachBackground, daemon.DetachDisconnect:
		if remoteDir != "" {
			fmt.Fprintf(os.Stderr, "Detached from remote dodo on %s (%s). Reattach with: dodo --remote %s %s\n", host, remoteDir, host, remoteDir)
		} else {
			fmt.Fprintf(os.Stderr, "Detached from remote dodo on %s. Reattach with: dodo --remote %s\n", host, host)
		}
	case daemon.DetachError:
		if detach.Message != "" {
			return 1, errors.New(detach.Message)
		}
	}
	return 0, nil
}
