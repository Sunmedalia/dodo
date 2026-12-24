package cli

import (
	"io"
	"sync"

	"dodo/internal/config"
)

// BuildInfo carries version metadata injected by the main binary at startup.
type BuildInfo struct {
	Version string
	BuildID string
}

func defaultBuildInfo() BuildInfo {
	return BuildInfo{
		Version: "0.1.6",
		BuildID: "dev",
	}
}

func normalizeBuildInfo(b BuildInfo) BuildInfo {
	def := defaultBuildInfo()
	if b.Version == "" {
		b.Version = def.Version
	}
	if b.BuildID == "" {
		b.BuildID = def.BuildID
	}
	return b
}

// DaemonServeOptions holds flags passed to an internal `--daemon-serve` process.
type DaemonServeOptions struct {
	ConfigPath     string
	Headless       bool
	NoTUI          bool
	NoSession      bool
	RestoreSession bool
	ResumeID       string
	DaemonID       string
	SocketPath     string
	MetaPath       string
	ReadyFD        int
	TargetArg      string
}

// AttachMuxRequest carries parameters for `dodo mux attach`.
type AttachMuxRequest struct {
	ConfigPath string
	SocketPath string
	TargetDir  string
	Remote     string
	Stderr     io.Writer
}

// RuntimeHooks decouples the pure CLI module from core/tui/tcell interactive
// runtimes. The main binary supplies concrete implementations at startup.
type RuntimeHooks struct {
	RunDaemonServer func(opts DaemonServeOptions) error
	RunStandalone   func(cfg config.Config, target, resumeID string) error
	AttachLocal     func(cfgPath, targetArg string, noSession bool, resumeID string) (int, error)
	AttachRemote    func(endpoint, host, remoteDir string) (int, error)
	AttachMux       func(req AttachMuxRequest) (int, error)
}

var (
	runtimeMu    sync.RWMutex
	activeBuild  = defaultBuildInfo()
	runtimeHooks RuntimeHooks
)

func setRuntime(build BuildInfo, hooks RuntimeHooks) {
	runtimeMu.Lock()
	activeBuild = normalizeBuildInfo(build)
	runtimeHooks = hooks
	runtimeMu.Unlock()
}

func currentBuildInfo() BuildInfo {
	runtimeMu.RLock()
	b := activeBuild
	runtimeMu.RUnlock()
	return b
}

func currentHooks() RuntimeHooks {
	runtimeMu.RLock()
	h := runtimeHooks
	runtimeMu.RUnlock()
	return h
}
