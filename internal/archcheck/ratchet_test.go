package archcheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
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

func TestTUICoreRatchetZeroVTMuAndExactCeilings(t *testing.T) {
	t.Parallel()

	// 1. Hard invariant: all 8 tracked core/terminal concrete coupling ceilings
	//    must remain pinned at 0 in tuiDirectCoreRatchetCeilings.
	for _, key := range []string{
		"dodo/internal/core.TerminalTab.VTMu",
		"dodo/internal/terminal.Session",
		"dodo/internal/core.AgentController",
		"dodo/internal/core.FilesController",
		"dodo/internal/core.ReviewController",
		"dodo/internal/core.TerminalTab",
		"dodo/internal/core.Workspace",
		"dodo/internal/core.Pane",
	} {
		ceiling, ok := tuiDirectCoreRatchetCeilings[key]
		if !ok {
			t.Fatalf("missing required ratchet key %q", key)
		}
		if ceiling != 0 {
			t.Fatalf("ratchet ceiling for %q must stay 0, got %d", key, ceiling)
		}
	}
	for key, ceiling := range tuiDirectCoreRatchetCeilings {
		if ceiling != 0 {
			t.Fatalf("every tuiDirectCoreRatchetCeilings entry must be 0, got %s=%d", key, ceiling)
		}
	}

	// 2. Any direct TerminalTab.VTMu selection in internal/tui must fail production AnalyzePackage.
	badVTMu := `package tui
import "dodo/internal/core"
func badLock(tab *core.TerminalTab) {
	_ = tab.VTMu
}
`
	vs := analyzeFixture(t, "dodo/internal/tui", "internal/tui/bad_vtmu.go", badVTMu)
	sawVTMu := false
	for _, v := range vs {
		if v.Rule == "tui-core-coupling-ratchet" && strings.Contains(v.Target, "dodo/internal/core.TerminalTab.VTMu") {
			sawVTMu = true
			break
		}
	}
	if !sawVTMu {
		t.Fatalf("expected production ratchet to reject TerminalTab.VTMu selection in internal/tui, got %v", vs)
	}

	// 3. Live repo internal/tui counts must match tuiDirectCoreRatchetCeilings with zero slack
	//    and strictly zero TerminalTab.VTMu selections.
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	if realRoot, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = realRoot
	}

	cmd := exec.Command("go", "list", "-export", "-json", "-deps", "./internal/tui")
	cmd.Dir = repoRoot
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list -export ./internal/tui failed: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}

	exportMap := make(map[string]string)
	var tuiPkg listedPackage
	dec := json.NewDecoder(&stdout)
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode go list output: %v", err)
		}
		if pkg.ImportPath != "" && pkg.Export != "" {
			exportMap[pkg.ImportPath] = pkg.Export
		}
		if pkg.ImportPath == "dodo/internal/tui" {
			tuiPkg = pkg
		}
	}

	fset := token.NewFileSet()
	gcImp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		if exp, ok := exportMap[path]; ok && exp != "" {
			return os.Open(exp)
		}
		return nil, fmt.Errorf("no export data for %s", path)
	})
	imp := fallbackImporter{primary: gcImp, fallback: importer.Default()}

	files := make([]*ast.File, 0, len(tuiPkg.GoFiles))
	for _, name := range tuiPkg.GoFiles {
		full := filepath.Join(tuiPkg.Dir, name)
		f, err := parser.ParseFile(fset, full, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", full, err)
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	if _, err := (&types.Config{Importer: imp}).Check("dodo/internal/tui", fset, files, info); err != nil {
		t.Fatalf("type-check dodo/internal/tui: %v", err)
	}

	counts := CountTUICoreSelections(fset, repoRoot, files, info)
	if got := counts["dodo/internal/core.TerminalTab.VTMu"]; got != 0 {
		t.Fatalf("expected 0 cross-layer TerminalTab.VTMu accesses in internal/tui, got %d", got)
	}
	keys := make([]string, 0, len(tuiDirectCoreRatchetCeilings))
	for k := range tuiDirectCoreRatchetCeilings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		want := tuiDirectCoreRatchetCeilings[k]
		if got := counts[k]; got != want {
			t.Errorf("ratchet ceiling mismatch for %s: live count=%d, ceiling=%d (keep zero slack)", k, got, want)
		}
	}
}
