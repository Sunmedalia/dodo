package hostexec

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"dodo/internal/cmdguard"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// LocalHostEnv executes workspace-scoped host commands backed by workspace.Backend.
type LocalHostEnv struct {
	Root         string
	ReadOnlyMode bool
	secretMu     sync.RWMutex
	SecretEnv    []string
	ExtraEnv     []string
	OnCommandPID func(pid int) func()
	backend      workspace.Backend
}

func NewLocalHostEnv(root string, readOnly bool) *LocalHostEnv {
	return NewLocalHostEnvWithBackend(root, readOnly, nil)
}

// NewLocalHostEnvWithBackend constructs a LocalHostEnv backed by an existing
// workspace.Backend so commands share its configured ToolResolver and cache.
func NewLocalHostEnvWithBackend(root string, readOnly bool, backend workspace.Backend) *LocalHostEnv {
	abs, err := filepath.Abs(root)
	if err == nil {
		root = abs
	}
	if backend == nil {
		backend = workspace.NewLocalBackend()
	}
	return &LocalHostEnv{
		Root:         filepath.Clean(root),
		ReadOnlyMode: readOnly,
		backend:      backend,
	}
}

func (h *LocalHostEnv) SetSecretEnv(names []string) {
	if h == nil {
		return
	}
	copied := append([]string(nil), names...)
	h.secretMu.Lock()
	h.SecretEnv = copied
	h.secretMu.Unlock()
}

func (h *LocalHostEnv) secretEnvSnapshot() []string {
	h.secretMu.RLock()
	out := append([]string(nil), h.SecretEnv...)
	h.secretMu.RUnlock()
	return out
}

func (h *LocalHostEnv) SetExtraEnv(env []string) {
	if h == nil {
		return
	}
	copied := append([]string(nil), env...)
	h.secretMu.Lock()
	h.ExtraEnv = copied
	h.secretMu.Unlock()
}

func (h *LocalHostEnv) extraEnvSnapshot() []string {
	h.secretMu.RLock()
	out := append([]string(nil), h.ExtraEnv...)
	h.secretMu.RUnlock()
	return out
}

func (h *LocalHostEnv) WorkspaceRoot() string      { return h.Root }
func (h *LocalHostEnv) IsRemote() bool             { return false }
func (h *LocalHostEnv) TargetOS() string           { return runtime.GOOS }
func (h *LocalHostEnv) ReadOnly() bool             { return h.ReadOnlyMode }
func (h *LocalHostEnv) Backend() workspace.Backend { return h.backend }

func (h *LocalHostEnv) PathGuard() cmdguard.PathGuard {
	return cmdguard.PathGuard{
		Root:     h.Root,
		IsRemote: false,
		EvalSymlinks: func(_ context.Context, p string) (string, error) {
			return filepath.EvalSymlinks(p)
		},
	}
}

func (h *LocalHostEnv) RunHostCommand(ctx context.Context, req CommandRequest, onOutput func([]byte)) (CommandResult, error) {
	if strings.TrimSpace(req.Command) == "" && strings.TrimSpace(req.Program) == "" {
		return CommandResult{}, errors.New("command is required")
	}
	if h.ReadOnlyMode {
		return CommandResult{}, errors.New("workspace is read-only")
	}
	var (
		cwd string
		err error
	)
	if req.AllowOutsideWorkspace {
		cwd, _, err = h.PathGuard().ResolveDirExternal(ctx, req.CWD)
	} else {
		cwd, err = h.PathGuard().ResolveDir(ctx, req.CWD)
	}
	if err != nil {
		return CommandResult{}, err
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	env := h.buildCommandEnv()
	return runPlatformCommand(runCtx, h.Root, cwd, req, env, onOutput, h.OnCommandPID)
}

func (h *LocalHostEnv) buildCommandEnv() []string {
	env := SanitizedCommandEnv(h.secretEnvSnapshot()...)
	if h.backend != nil {
		if r := h.backend.ToolResolver(); r != nil {
			env = toolpath.ApplyEnv(env, r.ChildEnvPATH(), r.ClientEnv(), nil)
		}
	}
	env = mergeEnvPairs(env, nonInteractiveEnvDefaults)
	if extra := h.extraEnvSnapshot(); len(extra) > 0 {
		env = mergeEnvPairs(env, extra)
	}
	return env
}

func envKeyNorm(k string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(k)
	}
	return k
}

func mergeEnvPairs(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	override := make(map[string]string, len(extra))
	order := make([]string, 0, len(extra))
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		nk := envKeyNorm(k)
		if _, exists := override[nk]; !exists {
			order = append(order, nk)
		}
		override[nk] = kv
	}
	out := make([]string, 0, len(base)+len(order))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := override[envKeyNorm(k)]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, nk := range order {
		out = append(out, override[nk])
	}
	return out
}

type callbackWriter struct {
	write func([]byte)
}

func (w *callbackWriter) Write(p []byte) (int, error) {
	w.write(p)
	return len(p), nil
}

var _ io.Writer = (*callbackWriter)(nil)

var providerSecretEnv = map[string]bool{
	"ANTHROPIC_API_KEY":    true,
	"ANTHROPIC_AUTH_TOKEN": true,
	"OPENAI_API_KEY":       true,
	"GEMINI_API_KEY":       true,
	"GOOGLE_API_KEY":       true,
	"DEEPSEEK_API_KEY":     true,
	"OPENROUTER_API_KEY":   true,
	"DASHSCOPE_API_KEY":    true,
	"MOONSHOT_API_KEY":     true,
	"XAI_API_KEY":          true,
	"GROQ_API_KEY":         true,
	"MISTRAL_API_KEY":      true,
	"AZURE_OPENAI_API_KEY": true,
}

// SanitizedCommandEnv filters Dodo-internal secrets and LLM provider API keys
// while preserving developer toolchains (PATH, GOPATH, HOME, etc.).
func SanitizedCommandEnv(extra ...string) []string {
	drop := make(map[string]bool, len(extra))
	for _, e := range extra {
		if e = strings.TrimSpace(e); e != "" {
			drop[strings.ToUpper(e)] = true
		}
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.HasPrefix(upper, "DODO_AGENT_SECRET") || strings.HasPrefix(upper, "DODO_BOT_SECRET") || providerSecretEnv[upper] || drop[upper] {
			continue
		}
		out = append(out, kv)
	}
	return out
}
