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
			t.Fatalf("stale allowlist entry %q no longer imports dodo/internal/daemon", rel)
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
	write("diagnostics.go", "package core\nimport _ \"dodo/internal/appport\"\n")
	write("mux_rpc.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	write("review_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	write("subpkg_bad.go", "package core\nimport _ \"dodo/internal/daemon/subpkg\"\n")
	write("service_session_ops.go", "package core\nimport _ \"dodo/internal/daemon\"\n")
	write("review_ops_test.go", "package core\nimport _ \"dodo/internal/daemon\"\n")

	tmpVs, err := checkCoreDaemonImportAllowlist(tmpRoot)
	if err != nil {
		t.Fatalf("checkCoreDaemonImportAllowlist(tmp): %v", err)
	}
	if len(tmpVs) != 4 {
		t.Fatalf("expected 4 violations, got %d: %+v", len(tmpVs), tmpVs)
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

func TestLegacyTUIRetiredGuardrail(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	vs, err := checkLegacyTUIRetired(repoRoot)
	if err != nil {
		t.Fatalf("checkLegacyTUIRetired(repo): %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 legacy internal/tui files in live repo, got %+v", vs)
	}

	tmpRoot := t.TempDir()
	badDir := filepath.Join(tmpRoot, "internal", "tui")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "resurrected.go"), []byte("package tui\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpVs, err := checkLegacyTUIRetired(tmpRoot)
	if err != nil {
		t.Fatalf("checkLegacyTUIRetired(tmp): %v", err)
	}
	if len(tmpVs) != 1 || tmpVs[0].Rule != "legacy-tui-retired" {
		t.Fatalf("expected legacy-tui-retired violation, got %+v", tmpVs)
	}
}

func TestNativeAgentRetiredGuardrail(t *testing.T) {
	t.Parallel()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	vs, err := checkNativeAgentRetired(repoRoot)
	if err != nil {
		t.Fatalf("checkNativeAgentRetired(repo): %v", err)
	}
	if len(vs) != 0 {
		t.Fatalf("expected 0 retired built-in coding agent files in live repo, got %+v", vs)
	}

	tmpRoot := t.TempDir()
	badDir := filepath.Join(tmpRoot, "internal", "agent", "harness")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "resurrected.go"), []byte("package harness\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpVs, err := checkNativeAgentRetired(tmpRoot)
	if err != nil {
		t.Fatalf("checkNativeAgentRetired(tmp): %v", err)
	}
	if len(tmpVs) != 1 || tmpVs[0].Rule != "native-agent-retired" {
		t.Fatalf("expected native-agent-retired violation, got %+v", tmpVs)
	}
}
