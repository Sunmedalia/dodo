package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/clipboard"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/term/tty"
	"dodo/internal/toolpath"
	uiapp "dodo/internal/ui/app"
	"github.com/gdamore/tcell/v3"
)

var (
	version = "0.2.1"
	buildID = "dev"
)

type v2RunOptions struct {
	Client                appport.WorkbenchClient
	ThemeName             string
	ThemeConfig           config.Theme
	ConfigPath            string
	NoColor               bool
	ModeLabel             string
	ClientID              string
	OSC52Writer           io.Writer
	OnShutdownDaemon      func(ctx context.Context, force bool) error
	ListProjects          func() []uiapp.ProjectEntry
	StopProject           func(ctx context.Context, root string, force bool) error
	RemoveRecentProject   func(root string) error
	ListCrossProjectTodos func(ctx context.Context) ([]appport.ProjectTodoSnapshot, error)
	ReviewDefaultViewMode string
	Version               string
	Keybindings           map[string]string
	DesktopNotifications  string
	SidebarLayout         string
	ASCII                 bool
	IconMode              string
	AutoIconMode          string
}

type runtimeDeps struct {
	stdout         io.Writer
	stderr         io.Writer
	getenv         func(string) string
	getwd          func() (string, error)
	listDaemons    func(configPath string) ([]daemon.Info, error)
	openTTY        func() (tcell.Tty, error)
	newScreen      func(devTty tcell.Tty) (tcell.Screen, error)
	newClient      func(endpoint string, opts client.Options) appport.WorkbenchClient
	notifyContext  func(parent context.Context) (context.Context, context.CancelFunc)
	shutdownDaemon func(endpoint string, opts daemon.ShutdownOptions) error
	runV2          func(ctx context.Context, screen tcell.Screen, opts v2RunOptions) (string, error)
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
		newClient: client.NewRPCClient,
		notifyContext: func(parent context.Context) (context.Context, context.CancelFunc) {
			return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
		},
		shutdownDaemon: daemon.RequestShutdownWithOptions,
		runV2: func(ctx context.Context, screen tcell.Screen, opts v2RunOptions) (string, error) {
			return uiapp.RunWithReason(ctx, screen, uiapp.Options{
				Client:                opts.Client,
				PaneFactory:           uiapp.DefaultPaneFactory(),
				ThemeName:             opts.ThemeName,
				ThemeConfig:           opts.ThemeConfig,
				ConfigPath:            opts.ConfigPath,
				NoColor:               opts.NoColor,
				ModeLabel:             opts.ModeLabel,
				ClientID:              opts.ClientID,
				OSC52Writer:           opts.OSC52Writer,
				ClipboardCopy:         defaultClipboardCopy,
				OnShutdownDaemon:      opts.OnShutdownDaemon,
				ListProjects:          opts.ListProjects,
				StopProject:           opts.StopProject,
				RemoveRecentProject:   opts.RemoveRecentProject,
				ListCrossProjectTodos: opts.ListCrossProjectTodos,
				ReviewDefaultViewMode: opts.ReviewDefaultViewMode,
				Version:               opts.Version,
				Keybindings:           opts.Keybindings,
				DesktopNotifications:  opts.DesktopNotifications,
				SidebarLayout:         opts.SidebarLayout,
				ASCII:                 opts.ASCII,
				IconMode:              opts.IconMode,
				AutoIconMode:          opts.AutoIconMode,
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
	if d.newClient == nil {
		d.newClient = def.newClient
	}
	if d.notifyContext == nil {
		d.notifyContext = def.notifyContext
	}
	if d.shutdownDaemon == nil {
		d.shutdownDaemon = def.shutdownDaemon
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
	fs.StringVar(&mode, "mode", "structured", "Client mode: structured (independent RPC workbench client) or attach (alias)")
	fs.StringVar(&uiFlag, "ui", "", "UI implementation: v2 (default; env DODO_UI)")
	fs.StringVar(&themeFlag, "theme", "auto", "Client color theme: auto, dark, light, high-contrast, or a theme preset name")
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
	case "", "v2":
	case "v1":
		return 1, fmt.Errorf("unknown %s %q: legacy v1 UI has been retired (only v2 is supported)", uiSource, rawUI)
	default:
		return 1, fmt.Errorf("unknown %s %q (expected v2)", uiSource, rawUI)
	}

	modeVal := strings.ToLower(strings.TrimSpace(mode))
	if modeVal != "structured" && modeVal != "attach" {
		return 1, fmt.Errorf("unknown --mode %q (expected structured or attach)", mode)
	}
	themeVal := strings.ToLower(strings.TrimSpace(themeFlag))
	v2ThemeName := "auto"
	if themeSet {
		if themeVal == "" || themeVal == "auto" || themeVal == "dark" || themeVal == "light" || themeVal == "high-contrast" {
			if themeVal != "" {
				v2ThemeName = themeVal
			}
		} else if _, ok := config.FindThemeInConfig(configPath, themeFlag); ok {
			v2ThemeName = strings.TrimSpace(themeFlag)
		} else {
			return 1, fmt.Errorf("unknown --theme %q (expected dark, light, high-contrast, auto, or a theme preset name)", themeFlag)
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
	v2SidebarLayout := config.SidebarLayoutStacked
	var v2Keybindings map[string]string
	v2DesktopNotify := "auto"
	var v2ThemeCfg config.Theme
	v2CfgPath := configPath
	v2ReviewDefaultViewMode := ""
	caps := toolpath.DetectIconCapabilities(deps.getenv, goruntime.GOOS)
	v2AutoIconMode := config.ResolveActivityIcons("auto", caps)
	v2IconMode := v2AutoIconMode
	v2ASCII := v2IconMode == "ascii"
	if configPath != "" || discoveredRoot != "" {
		if cfg, cfgErr := config.LoadWithOptions(config.LoadOptions{
			GlobalPath:    configPath,
			WorkspaceRoot: discoveredRoot,
		}); cfgErr == nil {
			v2MouseCapture = cfg.MouseCapture
			v2SidebarLayout = cfg.EffectiveSidebarLayout()
			v2Keybindings = cfg.Keybindings
			v2DesktopNotify = cfg.DesktopNotifications
			v2ReviewDefaultViewMode = cfg.AgentReview.EffectiveViewMode()
			v2IconMode = config.ResolveActivityIcons(cfg.ActivityIcons, caps)
			v2ASCII = v2IconMode == "ascii"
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
	if v2MouseCapture {
		screen.EnableMouse(tcell.MouseButtonEvents | tcell.MouseDragEvents | tcell.MouseMotionEvents)
	}
	screen.EnableFocus()
	screen.EnablePaste()

	var colorTTY *tty.ColorTty
	if rawTty, ok := screen.Tty(); ok {
		if ct, ok := rawTty.(*tty.ColorTty); ok {
			colorTTY = ct
			ct.RequestColors()
			ct.EnableColorSchemeNotifications()
			defer ct.DisableColorSchemeNotifications()
		}
	}

	ctx, stop := deps.notifyContext(context.Background())
	defer stop()

	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		clientID = "dodo-tui-" + rand.Text()
	}

	var oscW io.Writer
	if colorTTY != nil {
		oscW = colorTTY
	}

	for {
		isSSH := strings.HasPrefix(strings.ToLower(strings.TrimSpace(endpoint)), "ssh://")
		wbClient := deps.newClient(endpoint, client.Options{ClientID: clientID, Root: discoveredRoot, ConfigPath: configPath})
		shutdownFn := func(_ context.Context, force bool) error {
			return deps.shutdownDaemon(client.CurrentEndpoint(wbClient, endpoint), daemon.ShutdownOptions{
				Force:       force,
				IdleOnly:    !force,
				KeepSession: true,
				Timeout:     5 * time.Second,
			})
		}

		var listProjects func() []uiapp.ProjectEntry
		var stopProject func(context.Context, string, bool) error
		var removeRecentProject func(string) error
		var listCrossTodos func(context.Context) ([]appport.ProjectTodoSnapshot, error)
		if !isSSH {
			listProjects = buildTUIProjectLister(v2CfgPath, discoveredRoot)
			stopProject = buildTUIProjectStopper(v2CfgPath, deps.shutdownDaemon)
			removeRecentProject = func(targetRoot string) error {
				return daemon.UpdateRecentProject(v2CfgPath, targetRoot, true)
			}
			listCrossTodos = buildTUICrossTodosFetcher(v2CfgPath, discoveredRoot, wbClient.Tasks)
		}

		targetLabel := discoveredRoot
		if targetLabel == "" {
			targetLabel = endpoint
		}

		reason, runErr := deps.runV2(ctx, screen, v2RunOptions{
			Client:                wbClient,
			ThemeName:             v2ThemeName,
			ThemeConfig:           v2ThemeCfg,
			ConfigPath:            v2CfgPath,
			NoColor:               deps.getenv("NO_COLOR") != "",
			ModeLabel:             v2ModeLabel(endpoint),
			ClientID:              clientID,
			OSC52Writer:           oscW,
			OnShutdownDaemon:      shutdownFn,
			ListProjects:          listProjects,
			StopProject:           stopProject,
			RemoveRecentProject:   removeRecentProject,
			ListCrossProjectTodos: listCrossTodos,
			ReviewDefaultViewMode: v2ReviewDefaultViewMode,
			Version:               version,
			Keybindings:           v2Keybindings,
			DesktopNotifications:  v2DesktopNotify,
			SidebarLayout:         v2SidebarLayout,
			ASCII:                 v2ASCII,
			IconMode:              v2IconMode,
			AutoIconMode:          v2AutoIconMode,
		})
		if runErr != nil && !errors.Is(runErr, context.Canceled) {
			return 1, fmt.Errorf("v2 workbench client (%s): %w (check 'dodo --list-daemons' or start 'dodo-server')", endpoint, runErr)
		}
		if nextRoot, ok := strings.CutPrefix(reason, "switch:"); ok && strings.TrimSpace(nextRoot) != "" {
			nextRoot = filepath.Clean(strings.TrimSpace(nextRoot))
			list, lErr := deps.listDaemons(configPath)
			if lErr == nil {
				if info, found := daemon.FindBestMatch(list, nextRoot); found && info.SocketPath != "" {
					endpoint = info.SocketPath
					discoveredRoot = info.Root
					continue
				}
			}
			fmt.Fprintf(deps.stderr, "dodo-tui: no running daemon found for %s (start one with 'dodo %s')\n", nextRoot, nextRoot)
			continue
		}
		if reason == "" && errors.Is(runErr, context.Canceled) {
			reason = "context canceled"
		}
		switch reason {
		case "shutdown":
			fmt.Fprintf(deps.stderr, "Stopped dodo daemon (%s).\n", targetLabel)
		case "detach", "context canceled", "screen closed":
			fmt.Fprintf(deps.stderr, "Detached from dodo daemon (%s). Backend continues running in background. Reattach with: dodo-tui --socket %s\n", targetLabel, client.CurrentEndpoint(wbClient, endpoint))
		}
		return 0, nil
	}
}

func buildTUIProjectLister(cfgPath, activeRoot string) func() []uiapp.ProjectEntry {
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

func buildTUIProjectStopper(cfgPath string, shutdownFn func(endpoint string, opts daemon.ShutdownOptions) error) func(context.Context, string, bool) error {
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

func buildTUICrossTodosFetcher(cfgPath, activeRoot string, activeTasks appport.TaskPort) func(context.Context) ([]appport.ProjectTodoSnapshot, error) {
	canonActive := ""
	if activeRoot != "" {
		canonActive = daemon.CanonicalPath(activeRoot)
	}
	return func(ctx context.Context) ([]appport.ProjectTodoSnapshot, error) {
		now := time.Now().Format(time.RFC3339)
		var snaps []appport.ProjectTodoSnapshot
		if activeTasks != nil {
			runs, err := activeTasks.ListRuns(ctx)
			snap := appport.ProjectTodoSnapshot{
				ProjectRoot:  canonActive,
				ProjectName:  filepath.Base(canonActive),
				Online:       err == nil,
				LastSyncedAt: now,
				Runs:         runs,
			}
			if err != nil {
				snap.Error = err.Error()
			}
			snaps = append(snaps, snap)
		}
		if cfgPath == "" {
			return snaps, nil
		}
		rows, err := daemon.Projects(cfgPath)
		if err != nil {
			return snaps, nil
		}
		var others []daemon.Project
		for _, row := range rows {
			if row.Missing || row.Root == "" {
				continue
			}
			canon := daemon.CanonicalPath(row.Root)
			if canon == "" || canon == canonActive {
				continue
			}
			row.Root = canon
			others = append(others, row)
		}
		if len(others) == 0 {
			return snaps, nil
		}
		remote := make([]appport.ProjectTodoSnapshot, len(others))
		var wg sync.WaitGroup
		for i, proj := range others {
			wg.Add(1)
			go func(idx int, p daemon.Project) {
				defer wg.Done()
				name := filepath.Base(p.Root)
				if p.Socket == "" || p.Unavailable {
					remote[idx] = appport.ProjectTodoSnapshot{
						ProjectRoot:  p.Root,
						ProjectName:  name,
						Online:       false,
						Error:        "project daemon offline",
						LastSyncedAt: now,
					}
					return
				}
				cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				c := client.NewRPCClient(p.Socket, client.Options{})
				runs, rErr := c.Tasks.ListRuns(cctx)
				if rErr != nil {
					remote[idx] = appport.ProjectTodoSnapshot{
						ProjectRoot:  p.Root,
						ProjectName:  name,
						Online:       false,
						Error:        rErr.Error(),
						LastSyncedAt: now,
					}
					return
				}
				remote[idx] = appport.ProjectTodoSnapshot{
					ProjectRoot:  p.Root,
					ProjectName:  name,
					Online:       true,
					LastSyncedAt: time.Now().Format(time.RFC3339),
					Runs:         runs,
				}
			}(i, proj)
		}
		wg.Wait()
		return append(snaps, remote...), nil
	}
}
