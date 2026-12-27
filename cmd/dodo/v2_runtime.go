package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	externalbackend "dodo/internal/agentbackend/external"
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/appport"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/term/tty"
	"dodo/internal/toolpath"
	uiapp "dodo/internal/ui/app"
	"github.com/gdamore/tcell/v3"
)

type errV2ProjectSwitch struct {
	targetRoot string
}

func (e *errV2ProjectSwitch) Error() string {
	return "switch project to " + e.targetRoot
}

func isRetryableV2AttachError(err error) bool {
	if err == nil {
		return false
	}
	return daemon.IsRetryableAttachError(err) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

func runWithDaemonV2(cfgPath, root, file string, noSession bool, resumeID string, build cli.BuildInfo) (int, error) {
	cli.RepairStartupHooks(root)
	initialFile := file
	return runWithDaemonV2With(cfgPath, root, noSession, resumeID, build, cli.ProjectSocketWithOptions, func(sockPath, cfgPath, root string) (int, error) {
		f := initialFile
		initialFile = ""
		return runV2Client(v2ClientRequest{
			SocketPath:  sockPath,
			ConfigPath:  cfgPath,
			Root:        root,
			InitialFile: f,
			ModeLabel:   "v2/headless",
			Stderr:      os.Stderr,
		})
	})
}

func runWithDaemonV2With(
	cfgPath, root string,
	noSession bool,
	resumeID string,
	build cli.BuildInfo,
	resolveSocket func(cfgPath, targetDir string, opts cli.ProjectSocketOptions) (string, bool, string, error),
	runClient func(sockPath, cfgPath, root string) (int, error),
) (int, error) {
	currentRoot := root
	prevRoot := ""
	opts := cli.ProjectSocketOptions{
		NoSession: noSession,
		ResumeID:  resumeID,
		Exact:     false,
		NoTUI:     true,
		Build:     build,
	}
	for {
		var upgradeHint string
		switched := false
		for attempt := 0; attempt < 2; attempt++ {
			sock, existing, hint, err := resolveSocket(cfgPath, currentRoot, opts)
			if err != nil {
				if prevRoot != "" && prevRoot != currentRoot {
					fmt.Fprintf(os.Stderr, "dodo: failed switching to %s (%v); returning to %s\n", currentRoot, err, prevRoot)
					currentRoot = prevRoot
					prevRoot = ""
					switched = true
					break
				}
				return 1, err
			}
			upgradeHint = hint
			code, attachErr := runClient(sock, cfgPath, currentRoot)
			var sw *errV2ProjectSwitch
			if attachErr != nil && errors.As(attachErr, &sw) && strings.TrimSpace(sw.targetRoot) != "" {
				nextRoot := filepath.Clean(strings.TrimSpace(sw.targetRoot))
				if filepath.IsAbs(nextRoot) {
					prevRoot = currentRoot
					currentRoot = nextRoot
					opts.NoSession = false
					opts.ResumeID = ""
					switched = true
					break
				}
			}
			if attachErr != nil && attempt == 0 && existing && isRetryableV2AttachError(attachErr) {
				upgradeHint = ""
				continue
			}
			if upgradeHint != "" {
				fmt.Fprintln(os.Stderr, "dodo:", upgradeHint)
			}
			if attachErr != nil {
				return code, fmt.Errorf("v2 workbench client (%s): %w (verify daemon status with 'dodo --list-daemons' or restart via 'dodo mux start')", sock, attachErr)
			}
			return code, nil
		}
		if !switched {
			return 1, errors.New("failed to attach v2 workbench client to daemon")
		}
	}
}

type v2ClientRequest struct {
	SocketPath  string
	ConfigPath  string
	Root        string
	InitialFile string
	RemoteHost  string
	RemoteDir   string
	ModeLabel   string
	Stderr      io.Writer
}

type v2ClientDeps struct {
	openTTY        func() (tcell.Tty, error)
	newScreen      func(devTty tcell.Tty) (tcell.Screen, *tty.ColorTty, error)
	newClient      func(endpoint string, opts client.Options) appport.WorkbenchClient
	notifyContext  func(parent context.Context) (context.Context, context.CancelFunc)
	shutdownDaemon func(endpoint string, opts daemon.ShutdownOptions) error
	clipboardCopy  func(string) error
	runV2          func(ctx context.Context, screen tcell.Screen, opts uiapp.Options) (string, error)
}

func defaultV2ClientDeps() v2ClientDeps {
	return v2ClientDeps{
		openTTY: tcell.NewDevTty,
		newScreen: func(devTty tcell.Tty) (tcell.Screen, *tty.ColorTty, error) {
			colorTTY := tty.NewColorTty(tty.NewInputTty(devTty, os.Getenv("TERM")))
			scr, err := tcell.NewTerminfoScreenFromTty(colorTTY)
			if err != nil {
				return nil, nil, err
			}
			return scr, colorTTY, nil
		},
		newClient: client.NewRPCClient,
		notifyContext: func(parent context.Context) (context.Context, context.CancelFunc) {
			return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
		},
		shutdownDaemon: daemon.RequestShutdownWithOptions,
		clipboardCopy:  defaultClipboardCopy,
		runV2:          uiapp.RunWithReason,
	}
}

func (d v2ClientDeps) withDefaults() v2ClientDeps {
	def := defaultV2ClientDeps()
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
	if d.clipboardCopy == nil {
		d.clipboardCopy = def.clipboardCopy
	}
	if d.runV2 == nil {
		d.runV2 = def.runV2
	}
	return d
}

func defaultClipboardCopy(text string) error {
	if text == "" {
		return nil
	}
	cb := &clipboard.Clipboard{}
	cb.WritePlatformOnly(text)
	return nil
}

func resolveV2ThemeFromConfig(cfg config.Config) string {
	if cfg.Theme.IsAuto() {
		return "auto"
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Theme.Mode)) {
	case "dark":
		return "dark"
	case "light":
		return "light"
	case "high-contrast", "high_contrast", "highcontrast", "hc":
		return "high-contrast"
	}
	if name := strings.TrimSpace(cfg.Theme.Name); name != "" {
		return name
	}
	return "auto"
}

func runV2Client(req v2ClientRequest) (int, error) {
	return runV2ClientWith(req, defaultV2ClientDeps())
}

func runV2ClientWith(req v2ClientRequest, deps v2ClientDeps) (int, error) {
	deps = deps.withDefaults()
	stderr := req.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	devTty, err := deps.openTTY()
	if err != nil {
		return 1, err
	}
	screen, colorTTY, err := deps.newScreen(devTty)
	if err != nil {
		_ = devTty.Close()
		return 1, err
	}
	if err := screen.Init(); err != nil {
		_ = devTty.Close()
		return 1, err
	}
	defer screen.Fini()
	if colorTTY != nil {
		defer colorTTY.DisableColorSchemeNotifications()
	}

	themeName := "auto"
	var themeCfg config.Theme
	loadedCfgPath := req.ConfigPath
	mouseCapture := true
	sidebarLayout := config.SidebarLayoutStacked
	var keybindings map[string]string
	desktopNotify := "auto"
	reviewDefaultViewMode := ""
	caps := toolpath.DetectIconCapabilities(os.Getenv, goruntime.GOOS)
	iconMode := config.ResolveActivityIcons("auto", caps)
	asciiIcons := iconMode == "ascii"
	if req.ConfigPath != "" || req.Root != "" {
		if cfg, cfgErr := config.LoadWithOptions(config.LoadOptions{
			GlobalPath:    req.ConfigPath,
			WorkspaceRoot: req.Root,
		}); cfgErr == nil {
			themeName = resolveV2ThemeFromConfig(cfg)
			themeCfg = cfg.Theme.Clone()
			if cfg.FilePath != "" {
				loadedCfgPath = cfg.FilePath
			}
			mouseCapture = cfg.MouseCapture
			sidebarLayout = cfg.EffectiveSidebarLayout()
			keybindings = cfg.Keybindings
			desktopNotify = cfg.DesktopNotifications
			iconMode = config.ResolveActivityIcons(cfg.ActivityIcons, caps)
			asciiIcons = iconMode == "ascii"
			reviewDefaultViewMode = cfg.AgentReview.EffectiveViewMode()
		}
	}

	if mouseCapture {
		screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
	}
	screen.EnablePaste()
	screen.EnableFocus()
	if colorTTY != nil {
		colorTTY.RequestColors()
		colorTTY.EnableColorSchemeNotifications()
	}

	modeLabel := strings.TrimSpace(req.ModeLabel)
	if modeLabel == "" {
		if req.RemoteHost != "" || strings.HasPrefix(strings.TrimSpace(req.SocketPath), "ssh://") {
			modeLabel = "v2/ssh"
		} else {
			modeLabel = "v2/headless"
		}
	}

	var oscWriter io.Writer
	if colorTTY != nil {
		oscWriter = colorTTY
	}

	cid := "dodo-v2-" + rand.Text()
	clientOpts := client.Options{ClientID: cid}
	if req.RemoteHost == "" && !strings.HasPrefix(strings.TrimSpace(req.SocketPath), "ssh://") {
		clientOpts.Root = req.Root
		clientOpts.ConfigPath = req.ConfigPath
	}

	var listProjects func() []uiapp.ProjectEntry
	var stopProject func(context.Context, string, bool) error
	var removeRecentProject func(string) error
	var listCrossTodos func(context.Context) ([]appport.ProjectTodoSnapshot, error)
	rpcClient := deps.newClient(req.SocketPath, clientOpts)
	if req.RemoteHost == "" && !strings.HasPrefix(strings.TrimSpace(req.SocketPath), "ssh://") {
		listProjects = buildV2ProjectLister(req.ConfigPath, req.Root)
		stopProject = buildV2ProjectStopper(req.ConfigPath, deps.shutdownDaemon)
		removeRecentProject = buildV2RecentProjectRemover(req.ConfigPath)
		listCrossTodos = buildV2CrossTodosFetcher(loadedCfgPath, req.Root, rpcClient.Tasks)
	}

	ctx, stop := deps.notifyContext(context.Background())
	defer stop()
	reason, runErr := deps.runV2(ctx, screen, uiapp.Options{
		Client:                rpcClient,
		PaneFactory:           uiapp.DefaultPaneFactory(),
		ThemeName:             themeName,
		ThemeConfig:           themeCfg,
		ConfigPath:            loadedCfgPath,
		NoColor:               os.Getenv("NO_COLOR") != "",
		ModeLabel:             modeLabel,
		ClientID:              cid,
		ClipboardCopy:         deps.clipboardCopy,
		OSC52Writer:           oscWriter,
		ListProjects:          listProjects,
		StopProject:           stopProject,
		RemoveRecentProject:   removeRecentProject,
		ListCrossProjectTodos: listCrossTodos,
		ReviewDefaultViewMode: reviewDefaultViewMode,
		Version:               version,
		Keybindings:           keybindings,
		DesktopNotifications:  desktopNotify,
		SidebarLayout:         sidebarLayout,
		InitialFile:           req.InitialFile,
		ASCII:                 asciiIcons,
		IconMode:              iconMode,
		AutoIconMode:          config.ResolveActivityIcons("auto", caps),
		OnShutdownDaemon: func(_ context.Context, force bool) error {
			return deps.shutdownDaemon(client.CurrentEndpoint(rpcClient, req.SocketPath), daemon.ShutdownOptions{
				Force:       force,
				IdleOnly:    !force,
				KeepSession: true,
				Timeout:     5 * time.Second,
			})
		},
	})
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return 1, runErr
	}
	if strings.HasPrefix(reason, "switch:") {
		if nextRoot := strings.TrimSpace(strings.TrimPrefix(reason, "switch:")); nextRoot != "" {
			return 0, &errV2ProjectSwitch{targetRoot: nextRoot}
		}
	}
	if reason == "" && errors.Is(runErr, context.Canceled) {
		reason = "context canceled"
	}
	printV2ExitNotice(stderr, req, reason)
	return 0, nil
}

func buildV2ProjectLister(cfgPath, activeRoot string) func() []uiapp.ProjectEntry {
	return func() []uiapp.ProjectEntry {
		projects, err := daemon.Projects(cfgPath)
		if err != nil {
			return nil
		}
		canonActive := ""
		if activeRoot != "" {
			canonActive = daemon.CanonicalPath(activeRoot)
		}
		nameCounts := make(map[string]int, len(projects))
		for _, p := range projects {
			if p.Missing || p.Root == "" {
				continue
			}
			nameCounts[strings.ToLower(filepath.Base(p.Root))]++
		}
		entries := make([]uiapp.ProjectEntry, 0, len(projects))
		for _, p := range projects {
			if p.Missing || p.Root == "" {
				continue
			}
			base := filepath.Base(p.Root)
			qual := ""
			if nameCounts[strings.ToLower(base)] > 1 {
				parent := filepath.Base(filepath.Dir(filepath.Clean(p.Root)))
				if parent != "" && parent != "." && parent != string(filepath.Separator) {
					qual = parent
				}
			}
			entries = append(entries, uiapp.ProjectEntry{
				Name:               base,
				Qualifier:          qual,
				Root:               p.Root,
				Running:            p.Running(),
				Active:             canonActive != "" && daemon.CanonicalPath(p.Root) == canonActive,
				ActiveAgents:       p.Status.ActiveAgents,
				RunningLanes:       p.Status.RunningLanes,
				PendingPermissions: p.Status.PendingPermissions,
				AgentErrors:        p.Status.AgentErrors,
				UnreadDone:         p.Status.UnreadDone,
				PendingReviews:     p.Status.PendingReviews,
			})
		}
		sort.SliceStable(entries, func(i, j int) bool {
			if entries[i].Active != entries[j].Active {
				return entries[i].Active
			}
			if entries[i].Running != entries[j].Running {
				return entries[i].Running
			}
			if entries[i].Name != entries[j].Name {
				return entries[i].Name < entries[j].Name
			}
			return entries[i].Root < entries[j].Root
		})
		return entries
	}
}

func buildV2ProjectStopper(cfgPath string, shutdownFn func(endpoint string, opts daemon.ShutdownOptions) error) func(context.Context, string, bool) error {
	if shutdownFn == nil {
		shutdownFn = daemon.RequestShutdownWithOptions
	}
	return func(_ context.Context, targetRoot string, force bool) error {
		proj, found, err := daemon.ProjectForRoot(cfgPath, targetRoot)
		if err != nil {
			return err
		}
		if !found || !proj.Running() {
			return nil
		}
		return shutdownFn(proj.Socket, daemon.ShutdownOptions{
			Force:       force,
			IdleOnly:    !force,
			KeepSession: true,
			Timeout:     5 * time.Second,
		})
	}
}

func buildV2RecentProjectRemover(cfgPath string) func(string) error {
	return func(targetRoot string) error {
		return daemon.UpdateRecentProject(cfgPath, targetRoot, true)
	}
}

func runStandaloneV2(cfg config.Config, target, resumeID string, noSession bool) error {
	root, file, err := daemon.ResolveTarget(target)
	if err != nil {
		var rErr error
		root, rErr = cli.ResolveRootArg(target)
		if rErr != nil {
			return err
		}
		file = ""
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
		screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
	}
	screen.EnablePaste()
	screen.EnableFocus()
	colorTTY.RequestColors()
	colorTTY.EnableColorSchemeNotifications()

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  root,
		Config:                cfg,
		AgentBackend:          nativebackend.New(),
		ExternalAgentBackends: externalbackend.DefaultBackends(),
		Version:               version,
		BuildID:               buildID,
	})
	defer mgr.Close()

	var (
		startupToast         string
		restoredSidebarOpen  *bool
		restoredSidebarWidth int
		uiState              core.WorkbenchUIState
	)
	if !noSession {
		restore := server.RestoreStartupSession(context.Background(), mgr, cfg, server.StartupRestoreOptions{
			Headless: false,
			ResumeID: resumeID,
		})
		startupToast = restore.StartupToast
		restoredSidebarOpen = restore.SidebarOpen
		restoredSidebarWidth = restore.SidebarWidth
		if restore.SidebarOpen != nil {
			o := *restore.SidebarOpen
			uiState.SidebarOpen = &o
		}
		if restore.SidebarWidth > 0 {
			uiState.SidebarWidth = restore.SidebarWidth
		}
		mgr.SetUIStateProvider(func() *core.WorkbenchUIState {
			cp := uiState
			if cp.SidebarOpen != nil {
				o := *cp.SidebarOpen
				cp.SidebarOpen = &o
			}
			return &cp
		})
		if cfg.SessionRestore != "off" {
			saver := startStandaloneSaver(mgr, restore.PauseAutoSave)
			defer func() { _ = saver.StopAndFlush() }()
		}
	}
	if watcher, watchErr := config.NewConfigWatcher(config.LoadOptions{
		GlobalPath:    cfg.FilePath,
		WorkspaceRoot: root,
	}); watchErr == nil {
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			for ev := range watcher.Events() {
				if ev.Err == nil {
					mgr.ReloadConfig(ev.Config)
				} else {
					mgr.Kernel().SetConfigWatchError(ev.Err.Error())
				}
			}
		}()
		defer func() {
			_ = watcher.Close()
			<-watchDone
		}()
	}

	localClient := server.NewLocalAppClient(mgr)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if reloadSigs := standaloneReloadSignals(); len(reloadSigs) > 0 {
		hupCh := make(chan os.Signal, 2)
		signal.Notify(hupCh, reloadSigs...)
		defer signal.Stop(hupCh)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-hupCh:
					config.InvalidateExternalThemeCache()
					if fresh, loadErr := config.LoadWithOptions(config.LoadOptions{
						GlobalPath:    cfg.FilePath,
						WorkspaceRoot: root,
					}); loadErr == nil {
						mgr.ReloadConfig(fresh)
					} else {
						mgr.Kernel().SetConfigWatchError(loadErr.Error())
					}
				}
			}
		}()
	}

	caps := toolpath.DetectIconCapabilities(os.Getenv, goruntime.GOOS)
	autoIconMode := config.ResolveActivityIcons("auto", caps)
	iconMode := config.ResolveActivityIcons(cfg.ActivityIcons, caps)

	err = uiapp.Run(ctx, screen, uiapp.Options{
		Client:                localClient,
		PaneFactory:           uiapp.DefaultPaneFactory(),
		ThemeName:             resolveV2ThemeFromConfig(cfg),
		ThemeConfig:           cfg.Theme.Clone(),
		ConfigPath:            cfg.FilePath,
		NoColor:               os.Getenv("NO_COLOR") != "",
		ModeLabel:             "v2/standalone",
		ClientID:              fmt.Sprintf("dodo-standalone-%d", os.Getpid()),
		ClipboardCopy:         defaultClipboardCopy,
		OSC52Writer:           colorTTY,
		ListProjects:          buildV2ProjectLister(cfg.FilePath, root),
		StopProject:           buildV2ProjectStopper(cfg.FilePath, daemon.RequestShutdownWithOptions),
		RemoveRecentProject:   buildV2RecentProjectRemover(cfg.FilePath),
		ListCrossProjectTodos: buildV2CrossTodosFetcher(cfg.FilePath, root, localClient.Tasks),
		ReviewDefaultViewMode: cfg.AgentReview.EffectiveViewMode(),
		Version:               version,
		Keybindings:           cfg.Keybindings,
		DesktopNotifications:  cfg.DesktopNotifications,
		InitialFile:           file,
		StartupToast:          startupToast,
		SidebarOpen:           restoredSidebarOpen,
		SidebarWidth:          restoredSidebarWidth,
		SidebarLayout:         cfg.EffectiveSidebarLayout(),
		OnSaveSidebarState: func(open bool, width int) {
			o := open
			uiState.SidebarOpen = &o
			uiState.SidebarWidth = width
		},
		ASCII:        iconMode == "ascii",
		IconMode:     iconMode,
		AutoIconMode: autoIconMode,
	})
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func printV2ExitNotice(w io.Writer, req v2ClientRequest, reason string) {
	if w == nil {
		return
	}
	switch reason {
	case "shutdown":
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
	case "detach", "context canceled", "screen closed":
		if req.RemoteHost != "" {
			if req.RemoteDir != "" {
				fmt.Fprintf(w, "Detached from remote dodo daemon on %s (%s). Backend continues running. Reattach with: dodo --remote %s %s\n", req.RemoteHost, req.RemoteDir, req.RemoteHost, req.RemoteDir)
			} else {
				fmt.Fprintf(w, "Detached from remote dodo daemon on %s. Backend continues running. Reattach with: dodo --remote %s\n", req.RemoteHost, req.RemoteHost)
			}
			return
		}
		if req.Root != "" {
			fmt.Fprintf(w, "Detached from headless dodo daemon (%s). Backend continues running in background. Reattach with: dodo %s\n", req.Root, req.Root)
			return
		}
		fmt.Fprintln(w, "Detached from headless dodo daemon. Backend continues running in background.")
	}
}

func startStandaloneSaver(mgr *core.WorkspaceManager, paused bool) *core.SessionAutoSaver {
	saver := core.NewSessionAutoSaver(mgr, nil)
	saver.SetPaused(paused)
	mgr.SetSessionPausedHandler(func() { saver.SetPaused(true) })
	mgr.SetSessionRestoredHandler(func() { saver.SetPaused(false); saver.MarkDirty() })
	saver.Start()
	return saver
}
