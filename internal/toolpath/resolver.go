// Package toolpath provides unified, security-aware, multi-tier executable
// resolution and child PATH synthesis shared across local workspaces,
// background daemons, and Remote-SSH servers.
//
// Resolution tiers (strict precedence):
//  1. Explicit configuration override (absolute/tilde path or tools.<id>)
//  2. Project-local environment (.venv/bin, venv/bin, node_modules/.bin,
//     pythonPath dir, VIRTUAL_ENV, CONDA_PREFIX) — gated on Trusted && AllowProjectLocal
//  3. User extraPaths (per-request/host, then global)
//  4. Active process / attached client $PATH
//  5. Dodo managed tools bin directory (<toolsRoot>/bin)
//  6. Lazy login-shell & well-known toolchain probe (nvm, pnpm, pyenv, mise,
//     asdf, conda, uv, cargo, go, homebrew, optional mason)
package toolpath

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

// Resolver performs thread-safe layered binary resolution.
type Resolver struct {
	mu        sync.RWMutex
	gen       atomic.Uint64
	cfg       ResolverConfig
	clientEnv map[string]string

	probeMu      sync.Mutex
	probeGen     uint64
	probed       bool
	probedDirs   []ProbedDir
	probeRunning bool
	probeDone    chan struct{}

	// goos optionally overrides runtime.GOOS for cross-OS unit tests.
	goos string
}

// NewResolver constructs a Resolver with cfg.
func NewResolver(cfg ResolverConfig) *Resolver {
	r := &Resolver{}
	r.Configure(cfg)
	return r
}

// Generation returns a monotonically increasing counter bumped whenever
// resolver configuration, client env, or probes are invalidated.
func (r *Resolver) Generation() uint64 {
	if r == nil {
		return 0
	}
	return r.gen.Load()
}

// Configure updates resolver configuration atomically, invalidating cached
// probes if probe settings changed.
func (r *Resolver) Configure(cfg ResolverConfig) {
	if cfg.ShellProbeMode == "" {
		cfg.ShellProbeMode = ShellProbeLogin
	}
	if cfg.ExtraPaths != nil {
		cfg.ExtraPaths = append([]string(nil), cfg.ExtraPaths...)
	}
	if cfg.ToolOverrides != nil {
		copied := make(map[string]string, len(cfg.ToolOverrides))
		for k, v := range cfg.ToolOverrides {
			copied[k] = v
		}
		cfg.ToolOverrides = copied
	}

	r.mu.Lock()
	invalidateProbe := r.cfg.ShellProbeMode != cfg.ShellProbeMode ||
		r.cfg.DetectMason != cfg.DetectMason ||
		r.cfg.DisableSystemProbe != cfg.DisableSystemProbe ||
		r.cfg.HomeDir != cfg.HomeDir
	r.cfg = cfg
	r.gen.Add(1)
	r.mu.Unlock()

	if invalidateProbe {
		r.Refresh()
	}
}

// Config returns a defensive copy of the current ResolverConfig.
func (r *Resolver) Config() ResolverConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg := r.cfg
	if cfg.ExtraPaths != nil {
		cfg.ExtraPaths = append([]string(nil), cfg.ExtraPaths...)
	}
	if cfg.ToolOverrides != nil {
		copied := make(map[string]string, len(cfg.ToolOverrides))
		for k, v := range cfg.ToolOverrides {
			copied[k] = v
		}
		cfg.ToolOverrides = copied
	}
	return cfg
}

// SetClientEnv updates the live client environment snapshot forwarded on
// daemon attach. It compares the full snapshot and refreshes cached Tier 6
// probes whenever any forwarded environment variable changes (including PATH,
// VIRTUAL_ENV, CONDA_PREFIX, UV_TOOL_BIN_DIR, MISE_DATA_DIR, ASDF_DATA_DIR,
// XDG_DATA_HOME, GOPATH, CARGO_HOME, NVM_DIR, PNPM_HOME, HOME, etc.).
func (r *Resolver) SetClientEnv(env map[string]string) bool {
	copied := make(map[string]string, len(env))
	for k, v := range env {
		k = strings.TrimSpace(k)
		if k != "" && v != "" {
			copied[k] = v
		}
	}
	r.mu.Lock()
	changed := !maps.Equal(r.clientEnv, copied)
	r.clientEnv = copied
	r.mu.Unlock()
	if changed {
		r.gen.Add(1)
		r.Refresh()
	}
	return changed
}

// ClientEnv returns a copy of the attached client environment snapshot.
func (r *Resolver) ClientEnv() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.clientEnv) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.clientEnv))
	for k, v := range r.clientEnv {
		out[k] = v
	}
	return out
}

// Refresh clears the cached Tier 6 probe so the next miss re-scans shell and
// well-known toolchain locations. Any in-flight probe from an earlier
// generation is invalidated and its result will be discarded on completion.
func (r *Resolver) Refresh() {
	r.gen.Add(1)
	r.probeMu.Lock()
	r.probeGen++
	r.probed = false
	r.probedDirs = nil
	r.probeRunning = false
	if r.probeDone != nil {
		close(r.probeDone)
		r.probeDone = nil
	}
	r.probeMu.Unlock()
}

// SearchSummary returns the directories searched for a given workspace context.
func (r *Resolver) SearchSummary(workspaceRoot string, trusted bool, reqExtraPaths []string) SearchSummary {
	cfg, clientEnv := r.snapshot()
	home := r.resolveHome(cfg, clientEnv)
	managedDir := ExpandHome(cfg.ManagedBinDir, home)
	if managedDir != "" && !filepath.IsAbs(managedDir) {
		if abs, err := filepath.Abs(managedDir); err == nil {
			managedDir = filepath.Clean(abs)
		} else {
			managedDir = ""
		}
	}
	sum := SearchSummary{
		ManagedBinDir: managedDir,
		ShellMode:     cfg.ShellProbeMode,
		ProbeDisabled: cfg.DisableSystemProbe,
	}
	for _, d := range mergeUniqueDirs(home, reqExtraPaths, cfg.ExtraPaths) {
		sum.ExtraPaths = append(sum.ExtraPaths, d)
	}
	if trusted {
		sum.ProjectDirs = projectLocalDirs(workspaceRoot, "", home, clientEnv)
	}
	if !cfg.DisableSystemProbe {
		sum.ProbedDirs = r.ProbedDirs()
	}
	return sum
}

func (r *Resolver) snapshot() (ResolverConfig, map[string]string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg, r.clientEnv
}

func (r *Resolver) resolveHome(cfg ResolverConfig, clientEnv map[string]string) string {
	if cfg.HomeDir != "" {
		return cfg.HomeDir
	}
	if h := clientEnv["HOME"]; h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// Resolve locates the first matching candidate binary across Tiers 1..6.
func (r *Resolver) Resolve(req ResolveRequest) (Resolution, error) {
	cfg, clientEnv := r.snapshot()
	home := r.resolveHome(cfg, clientEnv)

	primary := req.Primary
	primary.Command = strings.TrimSpace(primary.Command)

	overrideOrigin := ""
	if req.ToolID != "" {
		if ov := strings.TrimSpace(req.ToolOverrides[req.ToolID]); ov != "" {
			primary.Command = ov
			overrideOrigin = "host tools." + req.ToolID
		} else if ov := strings.TrimSpace(cfg.ToolOverrides[req.ToolID]); ov != "" {
			primary.Command = ov
			overrideOrigin = "tools." + req.ToolID
		}
	}

	candidates := make([]Candidate, 0, 1+len(req.Fallbacks))
	if primary.Command != "" {
		candidates = append(candidates, primary)
	}
	for _, fb := range req.Fallbacks {
		fb.Command = strings.TrimSpace(fb.Command)
		if fb.Command != "" {
			candidates = append(candidates, fb)
		}
	}
	if len(candidates) == 0 {
		return Resolution{}, &NotFoundError{Primary: req.Primary.Command}
	}

	candidateNames := make([]string, 0, len(candidates))
	for _, c := range candidates {
		candidateNames = append(candidateNames, c.Command)
	}

	var attempts []Attempt

	var absWorkspaceRoot string
	if strings.TrimSpace(req.WorkspaceRoot) != "" {
		if absRoot, err := filepath.Abs(req.WorkspaceRoot); err == nil {
			absWorkspaceRoot = filepath.Clean(absRoot)
		}
	}

	// Precompute common directory sets for child PATH construction.
	var projDirs []SearchDir
	if req.Trusted && req.AllowProjectLocal {
		projDirs = projectLocalDirs(absWorkspaceRoot, req.PythonPath, home, clientEnv)
	}
	extraDirs := mergeUniqueDirs(home, req.ExtraPaths, cfg.ExtraPaths)
	envDirs := activeEnvPATHDirs(clientEnv)
	managedDir := ExpandHome(cfg.ManagedBinDir, home)
	if managedDir != "" && !filepath.IsAbs(managedDir) {
		if abs, err := filepath.Abs(managedDir); err == nil {
			managedDir = filepath.Clean(abs)
		} else {
			managedDir = ""
		}
	}

	finish := func(idx int, c Candidate, path string, src Source, detail string, probed []ProbedDir) Resolution {
		attempts = append(attempts, Attempt{
			Command: c.Command,
			Tier:    src,
			Dir:     filepath.Dir(path),
			Detail:  detail,
			Found:   true,
		})
		if probed == nil && !cfg.DisableSystemProbe {
			// Ensure Tier 6 probed directories (nvm, pyenv, cargo, homebrew, etc.)
			// are populated in child EnvPATH even on a cold probe cache so
			// #!/usr/bin/env wrappers and sibling runtimes succeed on first launch.
			probed = r.ProbedDirs()
		}
		return Resolution{
			Command:      c.Command,
			Args:         append([]string(nil), c.Args...),
			Path:         path,
			Source:       src,
			SourceDetail: detail,
			EnvPATH:      buildChildPATH(path, projDirs, extraDirs, envDirs, managedDir, probed),
			UsedFallback: idx > 0,
			Attempts:     attempts,
		}
	}

	allowBatch := !req.DisallowBatch
	targetOS := r.goos
	if targetOS == "" {
		targetOS = runtime.GOOS
	}

	// Tier 1: Explicit path candidates (absolute, ~/, or containing path separator).
	type indexedCandidate struct {
		index int
		cand  Candidate
	}
	var bare []indexedCandidate
	for idx, c := range candidates {
		if hasPathPrefixOrSep(c.Command) {
			expanded := ExpandHome(c.Command, home)
			detail := "explicit path"
			if idx == 0 && overrideOrigin != "" {
				detail = overrideOrigin
			}
			if !filepath.IsAbs(expanded) {
				if !req.AllowProjectLocal {
					attempts = append(attempts, Attempt{
						Command: c.Command,
						Tier:    SourceExplicit,
						Dir:     filepath.Dir(expanded),
						Detail:  detail + " (relative path not allowed for this tool; use absolute or ~/path)",
					})
					continue
				}
				if !req.Trusted {
					attempts = append(attempts, Attempt{
						Command: c.Command,
						Tier:    SourceExplicit,
						Dir:     filepath.Dir(expanded),
						Detail:  detail + " (relative path skipped in untrusted workspace)",
					})
					continue
				}
				if absWorkspaceRoot == "" {
					attempts = append(attempts, Attempt{
						Command: c.Command,
						Tier:    SourceExplicit,
						Dir:     filepath.Dir(expanded),
						Detail:  detail + " (relative path requires workspace root)",
					})
					continue
				}
				expanded = filepath.Join(absWorkspaceRoot, expanded)
			}
			if found, ok := checkExecutablePathForOS(targetOS, expanded, allowBatch, os.Stat); ok {
				return finish(idx, c, found, SourceExplicit, detail, nil), nil
			}
			attempts = append(attempts, Attempt{
				Command: c.Command,
				Tier:    SourceExplicit,
				Dir:     filepath.Dir(expanded),
				Detail:  detail + " (missing)",
			})
			continue
		}
		bare = append(bare, indexedCandidate{index: idx, cand: c})
	}

	if len(bare) == 0 {
		return Resolution{}, &NotFoundError{
			Primary:    primary.Command,
			Candidates: candidateNames,
			Attempts:   attempts,
		}
	}

	// Helper to probe bare candidates in order across a tier's directory list.
	searchDirs := func(tier Source, dirs []SearchDir, probed []ProbedDir) (Resolution, bool) {
		if len(dirs) == 0 {
			return Resolution{}, false
		}
		for _, ic := range bare {
			for _, sd := range dirs {
				if found, ok := findInDirForOS(targetOS, sd.Dir, ic.cand.Command, allowBatch); ok {
					detail := sd.Detail
					if ic.index == 0 && overrideOrigin != "" {
						if detail != "" {
							detail = overrideOrigin + " via " + detail
						} else {
							detail = overrideOrigin
						}
					}
					return finish(ic.index, ic.cand, found, tier, detail, probed), true
				}
			}
			attempts = append(attempts, Attempt{
				Command: ic.cand.Command,
				Tier:    tier,
				Detail:  fmt.Sprintf("checked %d dir(s)", len(dirs)),
			})
		}
		return Resolution{}, false
	}

	// Tier 2: Project-local environment (trusted workspaces + dev tools only).
	if len(projDirs) > 0 {
		if res, ok := searchDirs(SourceProjectLocal, projDirs, nil); ok {
			return res, nil
		}
	}

	// Tier 3: User extraPaths (per-request/host then global).
	if len(extraDirs) > 0 {
		tier3 := make([]SearchDir, 0, len(extraDirs))
		for _, d := range extraDirs {
			tier3 = append(tier3, SearchDir{Dir: d, Tier: SourceExtraPath, Detail: "extraPaths"})
		}
		if res, ok := searchDirs(SourceExtraPath, tier3, nil); ok {
			return res, nil
		}
	}

	// Tier 4: Active process / attached client $PATH.
	if len(envDirs) > 0 {
		tier4 := make([]SearchDir, 0, len(envDirs))
		for _, d := range envDirs {
			tier4 = append(tier4, SearchDir{Dir: d, Tier: SourceEnvPATH, Detail: "PATH"})
		}
		if res, ok := searchDirs(SourceEnvPATH, tier4, nil); ok {
			return res, nil
		}
	}

	// Tier 5: Dodo managed tools bin directory.
	if managedDir != "" {
		tier5 := []SearchDir{{Dir: managedDir, Tier: SourceManaged, Detail: "managed"}}
		if res, ok := searchDirs(SourceManaged, tier5, nil); ok {
			return res, nil
		}
	}

	// Tier 6: Lazy login-shell & well-known toolchain probe.
	if !cfg.DisableSystemProbe {
		probed := r.ProbedDirs()
		if len(probed) > 0 {
			tier6 := make([]SearchDir, 0, len(probed))
			for _, pd := range probed {
				tier6 = append(tier6, SearchDir{Dir: pd.Dir, Tier: SourceProbed, Detail: pd.Label})
			}
			if res, ok := searchDirs(SourceProbed, tier6, probed); ok {
				return res, nil
			}
		}
	}

	return Resolution{}, &NotFoundError{
		Primary:    primary.Command,
		Candidates: candidateNames,
		Attempts:   attempts,
	}
}

// LookPath is a convenience wrapper resolving a single infrastructure/CLI
// binary without project-local probing.
func (r *Resolver) LookPath(command string) (string, error) {
	res, err := r.Resolve(ResolveRequest{
		Primary:           Candidate{Command: command},
		AllowProjectLocal: false,
	})
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

// ChildEnvPATH synthesizes an enriched PATH string incorporating configured
// ExtraPaths and active process / attached client PATH directories. It returns
// "" when neither ExtraPaths nor clientEnv PATH overrides are configured.
func (r *Resolver) ChildEnvPATH() string {
	if r == nil {
		return ""
	}
	cfg, clientEnv := r.snapshot()
	if len(cfg.ExtraPaths) == 0 && strings.TrimSpace(clientEnv["PATH"]) == "" {
		return ""
	}
	home := r.resolveHome(cfg, clientEnv)
	extraDirs := mergeUniqueDirs(home, cfg.ExtraPaths)
	envDirs := activeEnvPATHDirs(clientEnv)
	return buildChildPATH("", nil, extraDirs, envDirs, "", nil)
}

type ctxKey struct{}

// WithResolver attaches r to ctx so low-level packages (search, git, etc.)
// automatically inherit layered tool resolution.
func WithResolver(ctx context.Context, r *Resolver) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, r)
}

var fallbackPATHResolver = NewResolver(ResolverConfig{
	ShellProbeMode:     ShellProbeOff,
	DisableSystemProbe: true,
})

// HasResolver reports whether ctx already carries a configured *Resolver.
func HasResolver(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	r, ok := ctx.Value(ctxKey{}).(*Resolver)
	return ok && r != nil
}

// FromContext returns the Resolver attached to ctx, or a lightweight PATH-only
// resolver when none is attached.
func FromContext(ctx context.Context) *Resolver {
	if ctx != nil {
		if r, ok := ctx.Value(ctxKey{}).(*Resolver); ok && r != nil {
			return r
		}
	}
	return fallbackPATHResolver
}
