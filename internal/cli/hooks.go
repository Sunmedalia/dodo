package cli

import (
	"io"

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

// Interactive client UI mode constants for `--client-mode`, `DODO_CLIENT_MODE`,
// and config `clientMode`.
const (
	ClientModeLegacy     = config.ClientModeLegacy
	ClientModeStructured = config.ClientModeStructured
)

// AttachLocalRequest carries parameters for interactive local daemon attach.
type AttachLocalRequest struct {
	ConfigPath string
	TargetArg  string
	NoSession  bool
	ResumeID   string
	ClientMode string
	UIVersion  string
}

// AttachRemoteRequest carries parameters for interactive remote SSH attach.
type AttachRemoteRequest struct {
	Endpoint   string
	Host       string
	RemoteDir  string
	ClientMode string
	UIVersion  string
}

// AttachMuxRequest carries parameters for `dodo mux attach`.
type AttachMuxRequest struct {
	ConfigPath string
	SocketPath string
	TargetDir  string
	Remote     string
	Structured bool
	UIVersion  string
	Stderr     io.Writer
}

// RuntimeHooks decouples the pure CLI module from core/tui/tcell interactive
// runtimes. The main binary supplies concrete implementations via constructor DI.
type RuntimeHooks struct {
	RunDaemonServer func(opts DaemonServeOptions) error
	RunStandalone   func(cfg config.Config, target, resumeID string) error
	RunStandaloneV2 func(cfg config.Config, target, resumeID string) error
	AttachLocal     func(req AttachLocalRequest) (int, error)
	AttachRemote    func(req AttachRemoteRequest) (int, error)
	AttachMux       func(req AttachMuxRequest) (int, error)
}
