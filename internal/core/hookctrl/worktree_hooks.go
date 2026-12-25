package hookctrl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const maxWorktreeHookOutputBytes = 16 * 1024

// WorktreeSetupStatus captures the latest copyFiles + setup lifecycle outcome
// for a Git worktree workspace.
type WorktreeSetupStatus struct {
	State       string    `json:"state"` // "running" | "ok" | "failed" | "skipped_untrusted"
	CopiedFiles []string  `json:"copiedFiles,omitempty"`
	Message     string    `json:"message,omitempty"`
	Output      string    `json:"output,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// WorktreeCopyResult summarizes files copied from repoRoot to wtRoot.
type WorktreeCopyResult struct {
	Copied          []string
	SkippedExisting []string
	SkippedMissing  []string
}

func canonicalDirPath(dir string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return filepath.Clean(resolved), nil
	}
	return abs, nil
}

func isPathWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

const (
	maxCopyWorktreeDepth = 32
	maxCopyWorktreeFiles = 10000
)

// CopyWorktreeFiles copies configured relative paths or globs (such as .env,
// .env.local, config/local.yaml) from repoRoot into wtRoot without overwriting
// existing files and strictly blocking path traversal or symlink escapes.
func CopyWorktreeFiles(repoRoot, wtRoot string, patterns []string) (WorktreeCopyResult, error) {
	var res WorktreeCopyResult
	if len(patterns) == 0 {
		return res, nil
	}
	canonRepo, err := canonicalDirPath(repoRoot)
	if err != nil {
		return res, fmt.Errorf("resolve repo root: %w", err)
	}
	canonWT, err := canonicalDirPath(wtRoot)
	if err != nil {
		return res, fmt.Errorf("resolve worktree root: %w", err)
	}
	if canonRepo == canonWT {
		return res, nil
	}

	seen := map[string]bool{}
	activeDirs := map[string]bool{}
	copiedCount := 0
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if filepath.IsAbs(pat) || strings.HasPrefix(pat, "/") || strings.HasPrefix(pat, "\\") {
			return res, fmt.Errorf("copyFiles pattern %q must be relative", raw)
		}
		norm := strings.ReplaceAll(pat, "\\", "/")
		for _, seg := range strings.Split(norm, "/") {
			if seg == ".." {
				return res, fmt.Errorf("copyFiles pattern %q must not contain '..'", raw)
			}
		}

		fullPattern := filepath.Join(canonRepo, filepath.FromSlash(norm))
		matches, globErr := filepath.Glob(fullPattern)
		if globErr != nil {
			return res, fmt.Errorf("invalid copyFiles glob %q: %w", raw, globErr)
		}
		if len(matches) == 0 {
			res.SkippedMissing = append(res.SkippedMissing, pat)
			continue
		}
		for _, srcPath := range matches {
			if err := copyEntrySafe(canonRepo, canonWT, srcPath, seen, activeDirs, 0, &copiedCount, &res); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func copyEntrySafe(canonRepo, canonWT, srcPath string, seen, activeDirs map[string]bool, depth int, copiedCount *int, res *WorktreeCopyResult) error {
	resolvedSrc, err := filepath.EvalSymlinks(srcPath)
	if err != nil {
		return fmt.Errorf("resolve source %s: %w", srcPath, err)
	}
	resolvedSrc = filepath.Clean(resolvedSrc)
	if !isPathWithinRoot(canonRepo, resolvedSrc) {
		return fmt.Errorf("copyFiles source %q resolves outside repository root", srcPath)
	}

	relFromRepo, err := filepath.Rel(canonRepo, filepath.Clean(srcPath))
	if err != nil || !isPathWithinRoot(canonRepo, filepath.Clean(srcPath)) {
		return fmt.Errorf("copyFiles source %q escapes repository root", srcPath)
	}
	relSlash := filepath.ToSlash(relFromRepo)
	if relSlash == "." || relSlash == ".git" || strings.HasPrefix(relSlash, ".git/") {
		return nil
	}
	if seen[relSlash] {
		return nil
	}
	seen[relSlash] = true

	st, err := os.Stat(resolvedSrc)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if depth >= maxCopyWorktreeDepth || activeDirs[resolvedSrc] {
			return nil
		}
		activeDirs[resolvedSrc] = true
		defer delete(activeDirs, resolvedSrc)

		entries, err := os.ReadDir(resolvedSrc)
		if err != nil {
			return err
		}
		for _, ent := range entries {
			if ent.Name() == ".git" {
				continue
			}
			childSrc := filepath.Join(filepath.Clean(srcPath), ent.Name())
			if err := copyEntrySafe(canonRepo, canonWT, childSrc, seen, activeDirs, depth+1, copiedCount, res); err != nil {
				return err
			}
		}
		return nil
	}
	if !st.Mode().IsRegular() {
		return nil
	}
	if *copiedCount >= maxCopyWorktreeFiles {
		return fmt.Errorf("copyFiles exceeded maximum file limit (%d)", maxCopyWorktreeFiles)
	}

	dstPath := filepath.Join(canonWT, relFromRepo)
	if !isPathWithinRoot(canonWT, dstPath) {
		return fmt.Errorf("copyFiles destination %q escapes worktree root", dstPath)
	}
	if _, err := os.Lstat(dstPath); err == nil {
		res.SkippedExisting = append(res.SkippedExisting, relSlash)
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	dstDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return fmt.Errorf("create destination dir for %s: %w", relSlash, err)
	}
	resolvedDstDir, err := filepath.EvalSymlinks(dstDir)
	if err != nil {
		return fmt.Errorf("resolve destination directory for %s: %w", relSlash, err)
	}
	if !isPathWithinRoot(canonWT, filepath.Clean(resolvedDstDir)) {
		return fmt.Errorf("copyFiles destination directory %q escapes worktree root", relSlash)
	}

	in, err := os.Open(resolvedSrc)
	if err != nil {
		return fmt.Errorf("open %s: %w", relSlash, err)
	}
	defer in.Close()

	mode := st.Mode().Perm()
	if mode == 0 {
		mode = 0o600
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			res.SkippedExisting = append(res.SkippedExisting, relSlash)
			return nil
		}
		return fmt.Errorf("create %s: %w", relSlash, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dstPath)
		return fmt.Errorf("copy %s: %w", relSlash, err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("close %s: %w", relSlash, err)
	}
	*copiedCount++
	res.Copied = append(res.Copied, relSlash)
	return nil
}

type limitedTailBuffer struct {
	limit int
	buf   bytes.Buffer
}

func (b *limitedTailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.limit <= 0 {
		return n, nil
	}
	if len(p) >= b.limit {
		b.buf.Reset()
		_, _ = b.buf.Write(p[len(p)-b.limit:])
		return n, nil
	}
	if b.buf.Len()+len(p) > b.limit {
		keep := b.buf.Bytes()[b.buf.Len()+len(p)-b.limit:]
		next := append([]byte(nil), keep...)
		b.buf.Reset()
		_, _ = b.buf.Write(next)
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func (b *limitedTailBuffer) String() string {
	return strings.TrimSpace(b.buf.String())
}

// WorktreeHookRunOpts configures setup or teardown hook shell command execution.
type WorktreeHookRunOpts struct {
	Phase        string // "setup" | "teardown"
	RepoRoot     string
	WorktreeRoot string
	Branch       string
	WorkspaceRef string
	WorkspaceUID string
	Shell        string
	Timeout      time.Duration
	Commands     []string
	ExtraEnv     []string
}

// ShellDirectCommandArgs builds shell arguments to execute a direct command string.
func ShellDirectCommandArgs(shell, cmd string) []string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(shell)), ".exe"))
	base = strings.TrimPrefix(base, "-")
	switch base {
	case "cmd":
		return []string{"/C", cmd}
	case "pwsh", "powershell":
		return []string{"-NoLogo", "-Command", cmd}
	case "fish":
		return []string{"-l", "-c", cmd}
	case "zsh", "bash":
		return []string{"-lc", cmd}
	default:
		return []string{"-c", cmd}
	}
}

// RunWorktreeLifecycleCommands runs configured worktree setup or teardown shell
// commands sequentially with bounded tail output capture.
func RunWorktreeLifecycleCommands(ctx context.Context, opts WorktreeHookRunOpts) (string, error) {
	if len(opts.Commands) == 0 {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	shell := strings.TrimSpace(opts.Shell)
	if shell == "" {
		shell = defaultFallbackShell()
	}

	baseEnv := append(os.Environ(),
		"DODO_REPO_ROOT="+opts.RepoRoot,
		"DODO_WORKTREE_ROOT="+opts.WorktreeRoot,
		"DODO_WORKTREE_BRANCH="+opts.Branch,
		"DODO_WORKTREE_PHASE="+opts.Phase,
	)
	if opts.WorkspaceRef != "" {
		baseEnv = append(baseEnv, "DODO_WORKSPACE_REF="+opts.WorkspaceRef)
	}
	if opts.WorkspaceUID != "" {
		baseEnv = append(baseEnv, "DODO_WORKSPACE_UID="+opts.WorkspaceUID)
	}
	if len(opts.ExtraEnv) > 0 {
		baseEnv = append(baseEnv, opts.ExtraEnv...)
	}

	outBuf := &limitedTailBuffer{limit: maxWorktreeHookOutputBytes}
	for i, rawCmd := range opts.Commands {
		cmdStr := strings.TrimSpace(rawCmd)
		if cmdStr == "" {
			continue
		}
		args := ShellDirectCommandArgs(shell, cmdStr)
		c := exec.CommandContext(ctx, shell, args...)
		c.Dir = opts.WorktreeRoot
		c.Env = baseEnv
		c.Stdout = outBuf
		c.Stderr = outBuf
		if err := c.Run(); err != nil {
			outText := outBuf.String()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return outText, fmt.Errorf("worktree %s[%d] (%s) timed out after %s", opts.Phase, i, cmdStr, opts.Timeout)
			}
			if outText != "" {
				return outText, fmt.Errorf("worktree %s[%d] (%s) failed: %w: %s", opts.Phase, i, cmdStr, err, firstLineSummary(outText))
			}
			return outText, fmt.Errorf("worktree %s[%d] (%s) failed: %w", opts.Phase, i, cmdStr, err)
		}
	}
	return outBuf.String(), nil
}

func firstLineSummary(s string) string {
	s = strings.TrimSpace(s)
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

func defaultFallbackShell() string {
	if runtime.GOOS == "windows" {
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			return comspec
		}
		return "cmd.exe"
	}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		return sh
	}
	return "/bin/sh"
}
