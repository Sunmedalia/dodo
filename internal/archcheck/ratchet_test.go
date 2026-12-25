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
			if val, uerr := strconv.Unquote(imp.Path.Value); uerr == nil && val == "dodo/internal/daemon" {
				importsDaemon = true
				break
			}
		}
		if !importsDaemon {
			t.Fatalf("stale allowlist entry %q no longer imports dodo/internal/daemon; tighten coreDaemonImportAllowlist", rel)
		}
	}

	// 2. Non-allowlisted and service_*.go files importing dodo/internal/daemon must fail.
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
	// Allowed file in allowlist passes.
	write("mux_rpc.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// Clean migrated files pass without importing daemon.
	write("diagnostics.go", "package core\nimport _ \"dodo/internal/appport\"\n")
	// Non-allowlisted file importing daemon fails.
	write("review_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// service_*.go file importing daemon always fails.
	write("service_session_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	// Test files are exempt.
	write("review_ops_test.go", "package core\nimport _ \"dodo/internal/daemon\"\n")

	tmpVs, err := checkCoreDaemonImportAllowlist(tmpRoot)
	if err != nil {
		t.Fatalf("checkCoreDaemonImportAllowlist(tmp): %v", err)
	}
	if len(tmpVs) != 2 {
		t.Fatalf("expected 2 violations (review_ops.go and service_session_ops.go), got %d: %+v", len(tmpVs), tmpVs)
	}
	seen := map[string]bool{}
	for _, v := range tmpVs {
		if v.Rule != "core-no-direct-daemon-import" {
			t.Fatalf("unexpected rule %+v", v)
		}
		seen[v.File] = true
	}
	if !seen["internal/core/review_ops.go"] || !seen["internal/core/service_session_ops.go"] {
		t.Fatalf("unexpected violating files: %+v", tmpVs)
	}
}
