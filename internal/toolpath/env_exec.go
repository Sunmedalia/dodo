package toolpath

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ExpandHome expands leading "~" or "~/" against home.
func ExpandHome(p, home string) string {
	p = strings.TrimSpace(p)
	if p == "" || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// ApplyEnv returns a copy of base environment variables with PATH updated to
// envPATH (when non-empty), clientEnv variables merged, and explicit overrides
// applied last.
func ApplyEnv(base []string, envPATH string, clientEnv map[string]string, overrides map[string]string) []string {
	type kv struct {
		key string
		val string
	}
	entries := make([]kv, 0, len(base)+len(clientEnv)+len(overrides)+1)
	index := make(map[string]int, len(base)+len(clientEnv)+len(overrides)+1)

	normKey := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	set := func(k, v string) {
		nk := normKey(k)
		if i, ok := index[nk]; ok {
			entries[i].val = v
			return
		}
		index[nk] = len(entries)
		entries = append(entries, kv{key: k, val: v})
	}

	for _, item := range base {
		k, v, ok := strings.Cut(item, "=")
		if !ok || k == "" {
			continue
		}
		set(k, v)
	}
	for k, v := range clientEnv {
		if k == "" || normKey(k) == "PATH" {
			continue
		}
		set(k, v)
	}
	if envPATH != "" {
		set("PATH", envPATH)
	}
	for k, v := range overrides {
		if k == "" {
			continue
		}
		set(k, v)
	}

	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.key+"="+e.val)
	}
	return out
}

func hasPathPrefixOrSep(cmd string) bool {
	if cmd == "~" || strings.HasPrefix(cmd, "~/") {
		return true
	}
	if strings.ContainsRune(cmd, '/') {
		return true
	}
	if filepath.Separator != '/' && strings.ContainsRune(cmd, filepath.Separator) {
		return true
	}
	return false
}

func projectLocalDirs(workspaceRoot, pythonPath, home string, clientEnv map[string]string) []SearchDir {
	var out []SearchDir
	seen := make(map[string]bool)
	if strings.TrimSpace(workspaceRoot) != "" {
		if absRoot, err := filepath.Abs(workspaceRoot); err == nil {
			workspaceRoot = filepath.Clean(absRoot)
		} else {
			workspaceRoot = ""
		}
	}
	add := func(dir, label string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		dir = filepath.Clean(dir)
		if seen[dir] {
			return
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return
		}
		seen[dir] = true
		out = append(out, SearchDir{Dir: dir, Tier: SourceProjectLocal, Detail: label})
	}

	if py := strings.TrimSpace(pythonPath); py != "" && hasPathPrefixOrSep(py) {
		expanded := ExpandHome(py, home)
		if !filepath.IsAbs(expanded) && workspaceRoot != "" {
			expanded = filepath.Join(workspaceRoot, expanded)
		}
		if filepath.IsAbs(expanded) {
			add(filepath.Dir(expanded), "pythonPath")
		}
	}

	binSubdir := "bin"
	if runtime.GOOS == "windows" {
		binSubdir = "Scripts"
	}

	lookupEnv := func(k string) string {
		if v := strings.TrimSpace(clientEnv[k]); v != "" {
			return v
		}
		return strings.TrimSpace(os.Getenv(k))
	}

	if venv := lookupEnv("VIRTUAL_ENV"); venv != "" && filepath.IsAbs(venv) {
		add(filepath.Join(venv, binSubdir), "VIRTUAL_ENV")
	}
	if conda := lookupEnv("CONDA_PREFIX"); conda != "" && filepath.IsAbs(conda) {
		add(filepath.Join(conda, binSubdir), "CONDA_PREFIX")
		if runtime.GOOS == "windows" {
			add(conda, "CONDA_PREFIX")
		}
	}

	if workspaceRoot != "" {
		for _, rel := range []struct {
			parts []string
			label string
		}{
			{[]string{".venv", binSubdir}, ".venv/" + binSubdir},
			{[]string{"venv", binSubdir}, "venv/" + binSubdir},
			{[]string{".virtualenv", binSubdir}, ".virtualenv/" + binSubdir},
			{[]string{"node_modules", ".bin"}, "node_modules/.bin"},
		} {
			add(filepath.Join(append([]string{workspaceRoot}, rel.parts...)...), rel.label)
		}
	}
	return out
}

func mergeUniqueDirs(home string, lists ...[]string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, list := range lists {
		for _, raw := range list {
			d := ExpandHome(raw, home)
			if d == "" || !filepath.IsAbs(d) {
				continue
			}
			d = filepath.Clean(d)
			if seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

func activeEnvPATHDirs(clientEnv map[string]string) []string {
	var out []string
	seen := make(map[string]bool)
	addList := func(raw string) {
		for _, d := range filepath.SplitList(raw) {
			d = strings.TrimSpace(d)
			// Match Go exec.LookPath semantics: reject relative PATH entries so
			// lookup and child execution with a different Cmd.Dir never diverge.
			if d == "" || !filepath.IsAbs(d) {
				continue
			}
			d = filepath.Clean(d)
			if seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	if p := clientEnv["PATH"]; p != "" {
		addList(p)
	}
	if p := os.Getenv("PATH"); p != "" {
		addList(p)
	}
	return out
}

func buildChildPATH(resolvedPath string, projDirs []SearchDir, extraDirs, envDirs []string, managedDir string, probed []ProbedDir) string {
	var parts []string
	seen := make(map[string]bool)
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || !filepath.IsAbs(d) {
			return
		}
		d = filepath.Clean(d)
		if seen[d] {
			return
		}
		seen[d] = true
		parts = append(parts, d)
	}

	if resolvedPath != "" {
		add(filepath.Dir(resolvedPath))
	}
	for _, sd := range projDirs {
		add(sd.Dir)
	}
	for _, d := range extraDirs {
		add(d)
	}
	for _, d := range envDirs {
		add(d)
	}
	if managedDir != "" {
		add(managedDir)
	}
	for _, pd := range probed {
		add(pd.Dir)
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

// IsWindowsBatch reports whether path has a Windows batch script extension
// (.cmd or .bat), which Windows CreateProcess executes indirectly via cmd.exe.
func IsWindowsBatch(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	return ext == ".cmd" || ext == ".bat"
}

func hasCmdMetachar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
		switch r {
		case '&', '|', '<', '>', '^', '%', '"':
			return true
		}
	}
	return false
}

// ValidateBatchExecForOS rejects Windows .cmd/.bat invocations whose command path or
// arguments contain cmd.exe metacharacters (&|<>^%" or control characters),
// mitigating BatBadBut argument splitting and command injection when invoking
// npm/Mason/Scoop batch shims. Go only quotes argv[0] when it contains a space,
// tab, or quote, and cmd.exe expands %VAR% even inside quotes, so both command
// and args are checked while still allowing spaces and parentheses such as
// "C:\Program Files (x86)\..." and "proj (1)".
func ValidateBatchExecForOS(goos, command string, args []string) error {
	if goos != "windows" || !IsWindowsBatch(command) {
		return nil
	}
	if hasCmdMetachar(command) {
		return fmt.Errorf("refusing to invoke Windows batch script %q: path contains cmd.exe metacharacters", filepath.Base(command))
	}
	for _, arg := range args {
		if hasCmdMetachar(arg) {
			return fmt.Errorf("refusing to invoke Windows batch script %q with cmd.exe metacharacters in arguments", filepath.Base(command))
		}
	}
	return nil
}

func findInDirForOS(goos, dir, name string, allowBatch bool) (string, bool) {
	if dir == "" || name == "" || !filepath.IsAbs(dir) {
		return "", false
	}
	return checkExecutablePathForOS(goos, filepath.Join(dir, name), allowBatch, os.Stat)
}

func checkExecutablePathForOS(goos, path string, allowBatch bool, statFn func(string) (os.FileInfo, error)) (string, bool) {
	if path == "" || !filepath.IsAbs(path) {
		return "", false
	}
	path = filepath.Clean(path)
	isExec := func(p string) bool {
		st, err := statFn(p)
		if err != nil || st == nil || st.IsDir() {
			return false
		}
		if goos == "windows" {
			return true
		}
		return st.Mode().Perm()&0111 != 0
	}
	if goos == "windows" {
		if !allowBatch && IsWindowsBatch(path) {
			return "", false
		}
		if filepath.Ext(path) == "" {
			// On Windows, prefer executable extensions ahead of an extensionless
			// file so npm/Mason/Scoop directories containing both a POSIX sh shim
			// and a Windows entry select the Windows entry. Callers that never
			// execute batch wrappers pass DisallowBatch to skip .cmd/.bat and
			// extensionless POSIX shims so later PATH directories can supply .exe.
			exts := []string{".exe", ".cmd", ".bat", ".com"}
			if !allowBatch {
				exts = []string{".exe", ".com"}
			}
			for _, ext := range exts {
				cand := path + ext
				if isExec(cand) {
					return cand, true
				}
			}
			if !allowBatch {
				return "", false
			}
		}
	}
	if isExec(path) {
		return path, true
	}
	return "", false
}
