package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/guiserver"
)

func runGUICLI(args []string, webMode bool) (int, error) {
	cmdName := "gui"
	defaultAddr := "127.0.0.1:0"
	defaultNoOpen := false
	if webMode {
		cmdName = "web"
		defaultAddr = "127.0.0.1:4040"
		defaultNoOpen = true
	}

	fs := flag.NewFlagSet("dodo "+cmdName, flag.ContinueOnError)
	addr := fs.String("addr", defaultAddr, "HTTP listen address (default loopback)")
	noOpen := fs.Bool("no-open", defaultNoOpen, "do not automatically open the browser")
	noDaemon := fs.Bool("no-daemon", false, "run single-process in foreground without background daemon")
	multiDirect := fs.Bool("multi-direct", false, "allow opening multiple projects in-process without background daemon")
	desktopOrigin := fs.String("desktop-origin", "", "comma-separated extra allowed origins for desktop WebView shell")
	printJSONReady := fs.Bool("json-ready", false, "print one-line JSON bootstrap metadata on stdout")
	cfgPath := fs.String("config", config.ResolveGlobalConfigPath(""), "configuration file")
	devProxy := fs.String("dev-proxy", "", "reverse-proxy frontend assets to Vite dev server URL")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}

	absCfg := *cfgPath
	if a, err := filepath.Abs(absCfg); err == nil {
		absCfg = a
	}
	targetDir, err := resolveRootArg(fs.Arg(0))
	if err != nil {
		return 1, err
	}
	targetDir = daemon.CanonicalPath(targetDir)

	var hub *guiserver.Hub
	var defaultProjectID string
	var cleanupFn func()

	if *noDaemon || !daemon.Supported() {
		makeMgr := func(root string) (*core.WorkspaceManager, error) {
			cfg, err := config.LoadWithOptions(config.LoadOptions{
				GlobalPath:    absCfg,
				WorkspaceRoot: root,
			})
			if err != nil {
				return nil, err
			}
			return core.NewWorkspaceManager(core.ManagerOptions{
				Root:   root,
				Config: cfg,
			}), nil
		}
		mgr, err := makeMgr(targetDir)
		if err != nil {
			return 1, err
		}
		hub = guiserver.NewDirectHub(targetDir, mgr)
		if *multiDirect {
			hub.SetDirectFactory(makeMgr)
			cleanupFn = hub.Close
		} else {
			cleanupFn = mgr.Close
		}
		defaultProjectID = "local"
	} else {
		spawnFn := func(ctx context.Context, root string) (string, string, error) {
			return ensureHeadlessDaemonForGUI(absCfg, root)
		}
		hub = guiserver.NewDaemonHub(absCfg, spawnFn)
		id, _, err := ensureHeadlessDaemonForGUI(absCfg, targetDir)
		if err != nil {
			return 1, err
		}
		_ = daemon.UpdateRecentProject(absCfg, targetDir, false)
		defaultProjectID = id
	}
	if cleanupFn != nil {
		defer cleanupFn()
	}

	var extraOrigins []string
	for _, raw := range strings.Split(*desktopOrigin, ",") {
		if t := strings.TrimSpace(raw); t != "" {
			extraOrigins = append(extraOrigins, t)
		}
	}
	srv, err := guiserver.New(guiserver.Options{
		ListenAddr:          *addr,
		Version:             version,
		DevProxyURL:         *devProxy,
		Hub:                 hub,
		DefaultProjectID:    defaultProjectID,
		ExtraAllowedOrigins: extraOrigins,
		AllowQueryTokenWS:   len(extraOrigins) > 0,
	})
	if err != nil {
		return 1, err
	}
	if err := srv.Start(); err != nil {
		return 1, err
	}

	boundAddr := srv.Addr()
	if h, _, splitErr := net.SplitHostPort(boundAddr); splitErr == nil {
		lh := strings.Trim(strings.ToLower(h), "[]")
		if lh != "127.0.0.1" && lh != "localhost" && lh != "::1" {
			fmt.Fprintln(os.Stderr, "WARNING: binding Dodo GUI to non-loopback address", boundAddr, "- treat the auth token URL as a sensitive credential")
		}
	}

	launchURL := srv.LaunchURL()
	if *printJSONReady {
		fmt.Printf(`{"addr":%q,"token":%q,"defaultProjectId":%q}`+"\n", boundAddr, srv.AuthToken(), defaultProjectID)
	} else {
		fmt.Printf("Dodo %s listening on http://%s\n", strings.ToUpper(cmdName), boundAddr)
		fmt.Printf("Open: %s\n", launchURL)
	}
	if !*noOpen {
		openBrowser(launchURL)
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	<-sigCh

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return 0, nil
}

func ensureHeadlessDaemonForGUI(cfgPath, targetDir string) (string, string, error) {
	runtimeDir, err := daemon.RuntimeDir(cfgPath)
	if err != nil {
		return "", "", err
	}
	canon := daemon.CanonicalPath(targetDir)
	var outID, outSock string
	err = daemon.WithRegistryLock(runtimeDir, func() error {
		if p, found, pErr := daemon.ProjectForRoot(cfgPath, canon); pErr == nil && found && p.Running() {
			outID = p.ID
			outSock = p.Socket
			return nil
		}
		list, err := daemon.ListInDir(runtimeDir)
		if err != nil {
			return err
		}
		if match, ok := daemon.FindBestMatch(list, canon); ok {
			if daemon.CanonicalPath(match.Root) == canon {
				outID = match.ID
				outSock = match.SocketPath
				return nil
			}
		}
		id, err := daemon.GenerateID()
		if err != nil {
			return err
		}
		sockPath := daemon.DaemonEndpoint(runtimeDir, cfgPath, id)
		metaPath := filepath.Join(runtimeDir, id+".json")
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		spawnArgs := []string{
			"--daemon-serve",
			"--daemon-headless",
			"--daemon-id", id,
			"--daemon-sock", sockPath,
			"--daemon-meta", metaPath,
			"--config", cfgPath,
			canon,
		}
		if err := daemon.SpawnAndWait(exe, spawnArgs, 10*time.Second); err != nil {
			return err
		}
		outID = id
		outSock = sockPath
		return nil
	})
	return outID, outSock, err
}

func openBrowser(rawURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	_ = cmd.Start()
}
