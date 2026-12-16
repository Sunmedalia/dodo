package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// nonInteractiveEnvDefaults keep agent-run shell commands from hanging on
// interactive credential prompts, pagers, or dpkg dialogs. Caller ExtraEnv
// still overrides these defaults when explicitly configured.
var nonInteractiveEnvDefaults = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GCM_INTERACTIVE=never",
	"PAGER=cat",
	"GIT_PAGER=cat",
	"MANPAGER=cat",
	"CI=true",
	"DEBIAN_FRONTEND=noninteractive",
}

// resolveUnixShell prefers bash so common model-written constructs such as
// `set -o pipefail`, `[[ ... ]]`, and arrays work cleanly, falling back to /bin/sh.
func resolveUnixShell() string {
	if info, err := os.Stat("/bin/bash"); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
		return "/bin/bash"
	}
	if p, err := exec.LookPath("bash"); err == nil && p != "" {
		return p
	}
	return "/bin/sh"
}

// sandboxCacheDir returns a writable per-user cache root under os.TempDir() so
// sandboxed builds (go test, npm, pip) succeed even when $HOME caches are read-only.
func sandboxCacheDir() string {
	tmp := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil && real != "" {
		tmp = real
	}
	base := filepath.Join(tmp, "dodo-sandbox-cache")
	_ = os.MkdirAll(base, 0o700)
	return base
}

// sandboxCacheEnv returns environment overrides redirecting write-heavy build
// caches into a writable sandbox temp directory while leaving read-only module
// stores (like GOMODCACHE) accessible in place.
func sandboxCacheEnv() []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	base := sandboxCacheDir()
	goBuild := filepath.Join(base, "go-build")
	goTmp := filepath.Join(base, "go-tmp")
	npmCache := filepath.Join(base, "npm")
	pipCache := filepath.Join(base, "pip")
	xdgCache := filepath.Join(base, "xdg")
	for _, dir := range []string{goBuild, goTmp, npmCache, pipCache, xdgCache} {
		_ = os.MkdirAll(dir, 0o700)
	}
	return []string{
		"GOCACHE=" + goBuild,
		"GOTMPDIR=" + goTmp,
		"npm_config_cache=" + npmCache,
		"PIP_CACHE_DIR=" + pipCache,
		"XDG_CACHE_HOME=" + xdgCache,
	}
}

func isProtectedSandboxExtraPath(target, homeDir, cfgDir string) bool {
	slash := filepath.ToSlash(target)
	for _, seg := range strings.Split(slash, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	within := func(base, cand string) bool {
		return cand == base || strings.HasPrefix(cand, base+string(filepath.Separator))
	}
	if homeDir != "" {
		for _, rel := range sandboxCredentialDirs {
			if within(filepath.Join(homeDir, rel), target) {
				return true
			}
		}
	}
	if cfgDir != "" && within(filepath.Join(cfgDir, "Dodo"), target) {
		return true
	}
	return false
}

var sandboxCredentialDirs = []string{
	".ssh",
	".aws",
	".gnupg",
	".kube",
	".docker",
	".config/gcloud",
	".config/gh",
	".netrc",
	".npmrc",
	".pypirc",
}
