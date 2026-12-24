package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

// ControlClient abstracts RPC calls and event subscriptions against a Dodo daemon.
type ControlClient interface {
	Control(ctx context.Context, sockPath, action string, req, resp any) error
	Subscribe(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onEvent func(json.RawMessage) error) error
}

// DaemonRegistry abstracts daemon discovery, lifecycle control, and config notifications.
type DaemonRegistry interface {
	EndpointExists(sockPath string) bool
	Dial(ctx context.Context, sockPath string, timeout time.Duration) (net.Conn, error)
	StopWithOptions(info daemon.Info, opts daemon.ShutdownOptions) error
	ClearSessionSnapshot(cfgPath, root string)
	List(cfgPath string) ([]daemon.Info, error)
	ListInDir(runtimeDir string) ([]daemon.Info, error)
	WithRegistryLock(runtimeDir string, fn func() error) error
	ProjectForRoot(cfgPath, targetDir string) (daemon.Project, bool, error)
	Ping(sockPath string, timeout time.Duration) (daemon.WelcomeResponse, error)
	ShutdownWithOptions(sockPath string, opts daemon.ShutdownOptions) error
	SpawnAndWait(exe string, args []string, timeout time.Duration) error
	NotifyConfigChanged(ctx context.Context, cfgPath, excludeID string)
}

// DaemonClient combines RPC and registry ports injected into CLI commands.
type DaemonClient interface {
	ControlClient
	DaemonRegistry
}

type defaultDaemonClient struct{}

func (defaultDaemonClient) EndpointExists(sockPath string) bool {
	_, err := os.Stat(sockPath)
	return err == nil
}

func (defaultDaemonClient) Dial(ctx context.Context, sockPath string, timeout time.Duration) (net.Conn, error) {
	return daemon.DialDaemonContext(ctx, sockPath, timeout)
}

func (defaultDaemonClient) StopWithOptions(info daemon.Info, opts daemon.ShutdownOptions) error {
	return daemon.StopDaemonWithOptions(info, opts)
}

func (defaultDaemonClient) ClearSessionSnapshot(cfgPath, root string) {
	ClearDaemonSessionSnapshot(cfgPath, root)
}

func (defaultDaemonClient) Control(ctx context.Context, sockPath, action string, req, resp any) error {
	return daemon.Control(ctx, sockPath, action, req, resp)
}

func (defaultDaemonClient) Subscribe(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onEvent func(json.RawMessage) error) error {
	return daemon.Subscribe(ctx, sockPath, req, onEvent)
}

func (defaultDaemonClient) SubscribeWithReady(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
	return daemon.SubscribeWithReady(ctx, sockPath, req, onReady, onEvent)
}

func (defaultDaemonClient) List(cfgPath string) ([]daemon.Info, error) {
	return daemon.List(cfgPath)
}

func (defaultDaemonClient) ListInDir(runtimeDir string) ([]daemon.Info, error) {
	return daemon.ListInDir(runtimeDir)
}

func (defaultDaemonClient) WithRegistryLock(runtimeDir string, fn func() error) error {
	return daemon.WithRegistryLock(runtimeDir, fn)
}

func (defaultDaemonClient) ProjectForRoot(cfgPath, targetDir string) (daemon.Project, bool, error) {
	return daemon.ProjectForRoot(cfgPath, targetDir)
}

func (defaultDaemonClient) Ping(sockPath string, timeout time.Duration) (daemon.WelcomeResponse, error) {
	return daemon.Ping(sockPath, timeout)
}

func (defaultDaemonClient) ShutdownWithOptions(sockPath string, opts daemon.ShutdownOptions) error {
	return daemon.RequestShutdownWithOptions(sockPath, opts)
}

func (defaultDaemonClient) SpawnAndWait(exe string, args []string, timeout time.Duration) error {
	return daemon.SpawnAndWait(exe, args, timeout)
}

func (defaultDaemonClient) NotifyConfigChanged(ctx context.Context, cfgPath, excludeID string) {
	daemon.NotifyConfigChanged(ctx, cfgPath, excludeID)
}

func (e muxCLIEnv) client() DaemonClient {
	if e.Client != nil {
		return e.Client
	}
	return defaultDaemonClient{}
}

type readySubscriber interface {
	SubscribeWithReady(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

func (e muxCLIEnv) appClient(endpoint string) appport.WorkbenchClient {
	if e.AppClientFactory != nil {
		return e.AppClientFactory(endpoint)
	}
	opts := client.Options{ClientID: "dodo-cli"}
	if e.Client != nil {
		if _, isDefault := e.Client.(defaultDaemonClient); !isDefault {
			opts.Control = e.Client.Control
			if rs, ok := e.Client.(readySubscriber); ok {
				opts.Subscribe = rs.SubscribeWithReady
			} else {
				// Signal readiness only upon first received event so synchronous
				// dial/validation errors from e.Client.Subscribe propagate back
				// to SubscribeEvents/FollowPane instead of being swallowed.
				opts.Subscribe = func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
					signaled := false
					return e.Client.Subscribe(ctx, sockPath, req, func(raw json.RawMessage) error {
						if !signaled {
							signaled = true
							if onReady != nil {
								onReady()
							}
						}
						return onEvent(raw)
					})
				}
			}
		}
	}
	return client.NewRPCClient(endpoint, opts)
}

func (e muxCLIEnv) buildInfo() BuildInfo {
	return normalizeBuildInfo(e.Build)
}

func (e muxCLIEnv) runtimeHooks() RuntimeHooks {
	return e.Hooks
}

func (e muxCLIEnv) stdout() io.Writer {
	if e.Stdout != nil {
		return e.Stdout
	}
	return os.Stdout
}

func (e muxCLIEnv) stderr() io.Writer {
	if e.Stderr != nil {
		return e.Stderr
	}
	return os.Stderr
}

func (e muxCLIEnv) stdin() io.Reader {
	if e.Stdin != nil {
		return e.Stdin
	}
	return os.Stdin
}

func (e muxCLIEnv) getenv(key string) string {
	if e.Getenv != nil {
		return e.Getenv(key)
	}
	return os.Getenv(key)
}

func (e muxCLIEnv) getwd() (string, error) {
	if e.Getwd != nil {
		return e.Getwd()
	}
	return os.Getwd()
}

func (e muxCLIEnv) normalized() muxCLIEnv {
	out := e
	out.Stdout = e.stdout()
	out.Stderr = e.stderr()
	out.Stdin = e.stdin()
	out.Client = e.client()
	out.Build = e.buildInfo()
	return out
}
