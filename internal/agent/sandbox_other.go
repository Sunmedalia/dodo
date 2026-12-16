//go:build !darwin

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func buildSandboxedShellCommand(ctx context.Context, root, cwd, command string, sandbox bool, extraWriteRoots []string) (*exec.Cmd, []string, string) {
	if runtime.GOOS == "windows" {
		cmd := exec.CommandContext(ctx, "cmd.exe", "/C", command)
		cmd.Dir = cwd
		warn := ""
		if sandbox {
			warn = "Command sandboxing is not supported on Windows; command ran unsandboxed."
		}
		return cmd, nil, warn
	}

	shell := resolveUnixShell()
	if !sandbox {
		cmd := exec.CommandContext(ctx, shell, "-c", command)
		cmd.Dir = cwd
		return cmd, nil, ""
	}

	if runtime.GOOS == "linux" {
		if bwrapPath, err := exec.LookPath("bwrap"); err == nil && bwrapPath != "" {
			args := buildLinuxBwrapArgs(root, cwd, shell, command, extraWriteRoots)
			cmd := exec.CommandContext(ctx, bwrapPath, args...)
			cmd.Dir = cwd
			return cmd, sandboxCacheEnv(), ""
		}
		cmd := exec.CommandContext(ctx, shell, "-c", command)
		cmd.Dir = cwd
		return cmd, nil, "Command sandboxing requested, but bubblewrap (bwrap) was not found in PATH on Linux; command ran unsandboxed."
	}

	cmd := exec.CommandContext(ctx, shell, "-c", command)
	cmd.Dir = cwd
	return cmd, nil, fmt.Sprintf("Command sandboxing is not supported on %s; command ran unsandboxed.", runtime.GOOS)
}

func buildLinuxBwrapArgs(root, cwd, shell, command string, extraWriteRoots []string) []string {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		absRoot = root
	}
	if real, err := filepath.EvalSymlinks(absRoot); err == nil && real != "" {
		absRoot = real
	}
	absRoot = filepath.Clean(absRoot)

	tmpDir := os.TempDir()
	if real, err := filepath.EvalSymlinks(tmpDir); err == nil && real != "" {
		tmpDir = real
	}
	tmpDir = filepath.Clean(tmpDir)

	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		if real, err := filepath.EvalSymlinks(homeDir); err == nil && real != "" {
			homeDir = real
		}
		homeDir = filepath.Clean(homeDir)
	}
	cfgDir, _ := os.UserConfigDir()
	if cfgDir != "" {
		if real, err := filepath.EvalSymlinks(cfgDir); err == nil && real != "" {
			cfgDir = real
		}
		cfgDir = filepath.Clean(cfgDir)
	}

	args := []string{
		"--die-with-parent",
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", absRoot, absRoot,
		"--bind", tmpDir, tmpDir,
	}
	seen := map[string]bool{
		absRoot: true,
		tmpDir:  true,
	}
	if !seen["/tmp"] {
		if st, err := os.Stat("/tmp"); err == nil && st.IsDir() {
			seen["/tmp"] = true
			args = append(args, "--bind", "/tmp", "/tmp")
		}
	}

	// Keep .git read-only inside workspace if present.
	gitDir := filepath.Join(absRoot, ".git")
	if _, err := os.Stat(gitDir); err == nil {
		args = append(args, "--ro-bind", gitDir, gitDir)
	}

	for _, raw := range extraWriteRoots {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(p); err == nil && real != "" {
			p = filepath.Clean(real)
		}
		if p == "/" || p == "." || (homeDir != "" && p == homeDir) || isProtectedSandboxExtraPath(p, homeDir, cfgDir) {
			continue
		}
		target := p
		if info, err := os.Stat(p); err != nil || !info.IsDir() {
			parent := filepath.Dir(p)
			if parent == "/" || parent == "." || (homeDir != "" && parent == homeDir) || isProtectedSandboxExtraPath(parent, homeDir, cfgDir) {
				continue
			}
			target = parent
		}
		if seen[target] {
			continue
		}
		if _, err := os.Stat(target); err == nil {
			seen[target] = true
			args = append(args, "--bind", target, target)
			extGit := filepath.Join(target, ".git")
			if _, gerr := os.Stat(extGit); gerr == nil {
				args = append(args, "--ro-bind", extGit, extGit)
			}
		}
	}

	// Mask common user credential directories with empty tmpfs mounts.
	if homeDir != "" {
		for _, rel := range sandboxCredentialDirs {
			cand := filepath.Join(homeDir, rel)
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				args = append(args, "--tmpfs", cand)
			}
		}
	}
	if cfgDir != "" {
		dodoCfg := filepath.Join(cfgDir, "Dodo")
		if info, err := os.Stat(dodoCfg); err == nil && info.IsDir() {
			args = append(args, "--tmpfs", dodoCfg)
		}
	}

	if cwd != "" {
		args = append(args, "--chdir", cwd)
	}
	args = append(args, "--", shell, "-c", command)
	return args
}
