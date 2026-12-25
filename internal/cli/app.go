package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"dodo/internal/appport"
	"dodo/internal/config"
)

// Options configures a stateless CLI App instance via constructor injection.
type Options struct {
	Build            BuildInfo
	Hooks            RuntimeHooks
	Client           DaemonClient
	AppClientFactory func(endpoint string) appport.WorkbenchClient
	Env              MuxCLIEnv
}

type commandHandler func(args []string, env muxCLIEnv) (int, error)

// App is a stateless, concurrency-safe CLI dispatcher free of package-level
// mutable runtime globals.
type App struct {
	env      muxCLIEnv
	commands map[string]commandHandler
}

// New constructs an App with injected build info, runtime hooks, daemon client,
// and IO/environment streams.
func New(opts Options) *App {
	env := opts.Env
	if env.Build == (BuildInfo{}) {
		env.Build = opts.Build
	}
	env.Build = normalizeBuildInfo(env.Build)
	if env.Hooks.RunDaemonServer == nil && opts.Hooks.RunDaemonServer != nil {
		env.Hooks.RunDaemonServer = opts.Hooks.RunDaemonServer
	}
	if env.Hooks.RunStandalone == nil && opts.Hooks.RunStandalone != nil {
		env.Hooks.RunStandalone = opts.Hooks.RunStandalone
	}
	if env.Hooks.RunStandaloneV2 == nil && opts.Hooks.RunStandaloneV2 != nil {
		env.Hooks.RunStandaloneV2 = opts.Hooks.RunStandaloneV2
	}
	if env.Hooks.AttachLocal == nil && opts.Hooks.AttachLocal != nil {
		env.Hooks.AttachLocal = opts.Hooks.AttachLocal
	}
	if env.Hooks.AttachRemote == nil && opts.Hooks.AttachRemote != nil {
		env.Hooks.AttachRemote = opts.Hooks.AttachRemote
	}
	if env.Hooks.AttachMux == nil && opts.Hooks.AttachMux != nil {
		env.Hooks.AttachMux = opts.Hooks.AttachMux
	}
	if env.Client == nil {
		env.Client = opts.Client
	}
	if env.AppClientFactory == nil && opts.AppClientFactory != nil {
		env.AppClientFactory = opts.AppClientFactory
	}
	env = env.normalized()

	a := &App{env: env}
	orch := func(args []string, e muxCLIEnv) (int, error) {
		return orchestrationCLIWithEnv(args, e)
	}
	muxFn := func(args []string, e muxCLIEnv) (int, error) {
		return runMuxCLIWithEnv(args[1:], e)
	}
	searchFn := func(args []string, e muxCLIEnv) (int, error) {
		return runSearchSessionsCLIWithEnv(args[1:], e)
	}
	a.commands = map[string]commandHandler{
		"run":      orch,
		"task":     orch,
		"worker":   orch,
		"gate":     orch,
		"workflow": orch,
		"mux":      muxFn,
		"mx":       muxFn,
		"hook": func(args []string, e muxCLIEnv) (int, error) {
			return runHookCLIWithEnv(args[1:], e)
		},
		"inbox": func(args []string, e muxCLIEnv) (int, error) {
			return runInboxCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args[1:], e)
		},
		"group": func(args []string, e muxCLIEnv) (int, error) {
			return runGroupCLIWithGlobals(muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args[1:], e)
		},
		"mcp": func(args []string, e muxCLIEnv) (int, error) {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runMCPCLIWithContext(ctx, muxGlobalOpts{ConfigPath: config.ResolveGlobalConfigPath("")}, args[1:], e)
		},
		"config": func(args []string, e muxCLIEnv) (int, error) {
			cwd, _ := e.getwd()
			return runConfigCLIWithEnv(args[1:], configCLIEnv{
				Stdin:  e.Stdin,
				Stdout: e.Stdout,
				Stderr: e.Stderr,
				CWD:    cwd,
				Client: e.Client,
			})
		},
		"search-sessions": searchFn,
		"search":          searchFn,
		"daemon": func(args []string, e muxCLIEnv) (int, error) {
			return runDaemonSubcommandCLIWithEnv(args[1:], e)
		},
	}
	return a
}

// Run parses args and executes the matching subcommand or root flag handler.
func (a *App) Run(args []string) (int, error) {
	if a == nil {
		return New(Options{}).Run(args)
	}
	env := a.env.normalized()
	if len(args) > 0 {
		if handler, ok := a.commands[args[0]]; ok {
			return handler(args, env)
		}
	}
	return runRootFlags(args, env)
}
