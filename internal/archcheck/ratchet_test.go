package archcheck

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestCoreDaemonImportAllowlistZeroSlackAndEnforcement(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))

	// 1. Live repo must pass with zero violations and zero stale allowlist entries.
	vs, err := checkCoreDaemonImportAllowlist(repoRoot)
	if err != nil {
		t.Fatalf("checkCoreDaemonImportAllowlist: %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("unexpected live violations: %+v", vs)
	}
	fset := token.NewFileSet()
	for rel := range coreDaemonImportAllowlist {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		f, err := parser.ParseFile(fset, full, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("stale allowlist entry %q (cannot parse): %v", rel, err)
		}
		importsDaemon := false
		for _, imp := range f.Imports {
			if imp.Path == nil {
				continue
			}
			if val, uerr := strconv.Unquote(imp.Path.Value); uerr == nil && isCoreDaemonImportPath(val) {
				importsDaemon = true
				break
			}
		}
		if !importsDaemon {
			t.Fatalf("stale allowlist entry %q no longer imports dodo/internal/daemon; tighten coreDaemonImportAllowlist", rel)
		}
	}

	if len(coreDaemonImportAllowlist) != 0 {
		t.Fatalf("expected coreDaemonImportAllowlist to remain empty (0 entries), got %d: %+v", len(coreDaemonImportAllowlist), coreDaemonImportAllowlist)
	}

	// 2. Any production file in internal/core importing dodo/internal/daemon must fail.
	tmpRoot := t.TempDir()
	coreDir := filepath.Join(tmpRoot, "internal", "core")
	if err := os.MkdirAll(coreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, src string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(coreDir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Clean migrated files pass without importing daemon.
	write("diagnostics.go", "package core\nimport _ \"dodo/internal/appport\"\n")
	// Previously allowlisted file importing daemon now fails.
	write("mux_rpc.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// Non-allowlisted file importing daemon fails.
	write("review_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// Non-allowlisted file importing a daemon subpackage also fails.
	write("subpkg_bad.go", "package core\nimport _ \"dodo/internal/daemon/subpkg\"\n")
	// service_*.go file importing daemon always fails.
	write("service_session_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// Test files are exempt.
	write("review_ops_test.go", "package core\nimport _ \"dodo/internal/daemon\"\n")

	tmpVs, err := checkCoreDaemonImportAllowlist(tmpRoot)
	if err != nil {
		t.Fatalf("checkCoreDaemonImportAllowlist(tmp): %v", err)
	}
	if len(tmpVs) != 4 {
		t.Fatalf("expected 4 violations (mux_rpc.go, review_ops.go, subpkg_bad.go, service_session_ops.go), got %d: %+v", len(tmpVs), tmpVs)
	}
	seen := map[string]string{}
	for _, v := range tmpVs {
		if v.Rule != "core-no-direct-daemon-import" {
			t.Fatalf("unexpected rule %+v", v)
		}
		seen[v.File] = v.Target
	}
	if seen["internal/core/mux_rpc.go"] != "import dodo/internal/daemon" ||
		seen["internal/core/review_ops.go"] != "import dodo/internal/daemon" ||
		seen["internal/core/subpkg_bad.go"] != "import dodo/internal/daemon/subpkg" ||
		seen["internal/core/service_session_ops.go"] != "import dodo/internal/daemon" {
		t.Fatalf("unexpected violating files/targets: %+v", tmpVs)
	}
}
